//! Match ordered path fragments and rank directory visits.

use std::fs;

use crate::store::Entry;

#[derive(Clone, Debug, PartialEq)]
pub struct Row {
    pub path: String,
    pub score: f64,
}

#[derive(Default)]
pub struct Query {
    pub words: Vec<String>,
    pub base: String,
    pub exclude: String,
    pub all: bool,
    pub first: bool,
}

const SECOND: i128 = 1_000_000_000;
const HOUR: i128 = 3600 * SECOND;

/// `now` is in nanoseconds since the Unix epoch, read once per query.
fn score(e: &Entry, now: i128) -> f64 {
    let age = now - e.last as i128 * SECOND;
    if age < HOUR {
        e.rank * 4.0
    } else if age < 24 * HOUR {
        e.rank * 2.0
    } else if age < 7 * 24 * HOUR {
        e.rank / 2.0
    } else {
        e.rank / 4.0
    }
}

fn matches(path: &str, terms: &[String]) -> bool {
    if terms.is_empty() {
        return true;
    }
    let lower = path.to_lowercase();
    let mut rest = lower.as_str();
    // Search from the right so the last term can reach the final component.
    for (i, term) in terms.iter().enumerate().rev() {
        let Some(pos) = rest.rfind(term.as_str()) else {
            return false;
        };
        if i == terms.len() - 1 && rest[pos + term.len()..].contains('/') {
            return false;
        }
        rest = &rest[..pos];
    }
    true
}

impl Query {
    pub fn run(&self, entries: Vec<Entry>, now: i128) -> Vec<Row> {
        let terms: Vec<String> = self.words.iter().map(|w| w.to_lowercase()).collect();
        let prefix = format!("{}/", self.base.strip_suffix('/').unwrap_or(&self.base));
        let mut candidates: Vec<Entry> = entries
            .into_iter()
            .filter(|e| {
                e.path != self.exclude
                    && (self.base.is_empty() || e.path == self.base || e.path.starts_with(&prefix))
                    && matches(&e.path, &terms)
            })
            .map(|mut e| {
                e.rank = score(&e, now);
                e
            })
            .collect();
        candidates.sort_by(|a, b| {
            b.rank
                .total_cmp(&a.rank)
                .then(b.last.cmp(&a.last))
                .then_with(|| a.path.cmp(&b.path))
        });
        let mut out = Vec::new();
        for e in candidates {
            if !self.all && !fs::metadata(&e.path).is_ok_and(|m| m.is_dir()) {
                continue;
            }
            out.push(Row {
                path: e.path,
                score: e.rank,
            });
            if self.first {
                break;
            }
        }
        out
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    const NOW: i128 = 1_800_000_000 * SECOND;

    fn entry(path: &str, rank: f64, last: i64) -> Entry {
        Entry {
            path: path.into(),
            rank,
            last,
        }
    }

    #[test]
    fn score_boundaries() {
        let now = 1_800_000_000;
        for (age, want) in [(-3600, 8.0), (3599, 8.0), (3600, 4.0), (86400, 1.0), (7 * 86400, 0.5)] {
            assert_eq!(score(&entry("/", 2.0, now - age), NOW), want, "age {age}");
        }
    }

    #[test]
    fn ordered_words() {
        for (path, words, want) in [
            ("/Work/API", "work api", true),
            ("/work/api/tests", "work api", false),
            ("/work/api", "work/", true),
            ("/work/api/tests", "work/", false),
            ("/foo/bar", "foo o bar", false),
            ("/foo/bar", "bar foo", false),
            ("/foo/bar", "oo/ba", true),
            ("/foo/bar", "", true),
        ] {
            let terms: Vec<String> = words.split_whitespace().map(String::from).collect();
            assert_eq!(matches(path, &terms), want, "{words:?} against {path:?}");
        }
    }

    #[test]
    fn query_order_and_first_existing() {
        let existing = std::env::temp_dir();
        let existing = existing.to_str().unwrap().trim_end_matches('/');
        let rows = vec![
            entry("/workshop/a", 50.0, 0),
            entry("/work/b", 1.0, 2),
            entry("/work/a", 1.0, 2),
            entry("/work/c", 1.0, 3),
            entry("/work/d", 90.0, 0),
            entry(existing, 1.0, 0),
        ];
        let q = Query {
            base: "/work".into(),
            exclude: "/work/d".into(),
            all: true,
            ..Default::default()
        };
        let got: Vec<_> = q.run(rows, NOW).into_iter().map(|r| (r.path, r.score)).collect();
        let want = [("/work/c", 0.25), ("/work/a", 0.25), ("/work/b", 0.25)].map(|(p, s)| (p.to_string(), s));
        assert_eq!(got, want);

        let q = Query {
            first: true,
            ..Default::default()
        };
        let got = q.run(
            vec![
                entry(&format!("{existing}/missing-dragoon"), 99.0, 0),
                entry(existing, 1.0, 0),
            ],
            NOW,
        );
        assert_eq!(got.len(), 1);
        assert_eq!(got[0].path, existing);
    }
}
