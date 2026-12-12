//! Directory history in one file that each write replaces atomically.
//!
//! Commits sync like bbolt's: once for the data, once for the pointer to it.
//! bbolt writes pages then its meta page. This writes a new file, renames it
//! over the old one and syncs the directory. Opening and reading never sync.
//! Readers need no lock because a rename swaps the whole file at once. Writers
//! serialize on a separate lock file, since a rename would detach a lock taken
//! on the data file itself.

use std::collections::BTreeMap;
use std::fs::{self, DirBuilder, File, OpenOptions, TryLockError};
use std::io::{BufRead, Write};
use std::os::unix::fs::{DirBuilderExt, OpenOptionsExt};
use std::path::{Path, PathBuf};
use std::thread::sleep;
use std::time::{Duration, Instant};

use crate::Result;

#[derive(Clone, Debug, PartialEq)]
pub struct Entry {
    pub path: String,
    pub rank: f64,
    pub last: i64,
}

// Layout, big endian: MAGIC, total rank (f64), entry count (u64), then per
// entry the path length (u32), path bytes, rank (f64) and last visit (i64).
// The magic carries the version for future schema migrations.
const MAGIC: &[u8; 8] = b"dragoon1";
const MAX_RANK: f64 = 10000.0;
const LOCK_TIMEOUT: Duration = Duration::from_secs(1);
// bbolt polls its file lock at the same interval.
const LOCK_POLL: Duration = Duration::from_millis(50);

/// Paths map to (rank, last visit). Sorted keys match bbolt's iteration order.
type Visits = BTreeMap<String, (f64, i64)>;

pub struct Db {
    pub path: PathBuf,
}

impl Db {
    pub fn new(path: impl Into<PathBuf>) -> Db {
        Db { path: path.into() }
    }

    pub fn default_location() -> Result<Db> {
        let dir = match std::env::var("DRAGOON_DATA_DIR") {
            Ok(dir) if !dir.is_empty() => PathBuf::from(dir),
            _ => {
                let root = match std::env::var("XDG_DATA_HOME") {
                    Ok(root) if root.starts_with('/') => PathBuf::from(root),
                    _ => crate::home_dir()?.join(".local/share"),
                };
                root.join("dragoon")
            }
        };
        if !dir.is_absolute() {
            return Err("DRAGOON_DATA_DIR must be absolute".into());
        }
        // A different name from the Go build's bbolt file keeps the formats apart.
        Ok(Db::new(dir.join("history.bin")))
    }

    fn sibling(&self, suffix: &str) -> PathBuf {
        let mut name = self.path.file_name().unwrap_or_default().to_os_string();
        name.push(suffix);
        self.path.with_file_name(name)
    }

    pub fn snapshot(&self) -> Result<Vec<Entry>> {
        let (visits, _) = self.load()?;
        Ok(visits
            .into_iter()
            .map(|(path, (rank, last))| Entry { path, rank, last })
            .collect())
    }

    fn load(&self) -> Result<(Visits, f64)> {
        match fs::read(&self.path) {
            Ok(data) => decode(&data).ok_or_else(|| format!("invalid history file {:?}", self.path).into()),
            Err(e) if e.kind() == std::io::ErrorKind::NotFound => Ok((Visits::new(), 0.0)),
            Err(e) => Err(e.into()),
        }
    }

    /// Run `f` under the writer lock and commit its changes durably.
    fn write<T>(&self, f: impl FnOnce(&mut Visits, &mut f64) -> Result<T>) -> Result<T> {
        let dir = self.path.parent().ok_or("history path has no directory")?;
        DirBuilder::new().recursive(true).mode(0o700).create(dir)?;
        let _lock = lock(&self.sibling(".lock"))?;
        let (mut visits, mut total) = self.load()?;
        let value = f(&mut visits, &mut total)?;

        let tmp = self.sibling(".tmp");
        let mut file = OpenOptions::new()
            .write(true)
            .create(true)
            .truncate(true)
            .mode(0o600)
            .open(&tmp)?;
        file.write_all(&encode(&visits, total))?;
        file.sync_data()?;
        drop(file);
        fs::rename(&tmp, &self.path)?;
        File::open(dir)?.sync_all()?;
        Ok(value)
    }

    fn change(&self, paths: &[String], update: impl Fn(&mut Entry)) -> Result<()> {
        self.write(|visits, total| {
            for path in paths {
                let mut e = match visits.get(path) {
                    Some(&(rank, last)) => decode_entry(path, rank, last)?,
                    None => Entry {
                        path: path.clone(),
                        rank: 0.0,
                        last: 0,
                    },
                };
                let before = e.rank;
                update(&mut e);
                put(visits, e.clone())?;
                *total += e.rank.max(0.0) - before;
            }
            age(visits, total);
            Ok(())
        })
    }

    pub fn visit(&self, paths: &[String], now: i64) -> Result<()> {
        self.change(paths, |e| {
            e.rank += 1.0;
            e.last = now;
        })
    }

    pub fn remove(&self, paths: &[String]) -> Result<()> {
        self.change(paths, |e| e.rank = 0.0)
    }

    /// Adjust uses the latest rank and never resurrects a removed directory.
    pub fn adjust(&self, path: &str, delta: f64) -> Result<()> {
        self.change(&[path.to_string()], |e| {
            if e.rank > 0.0 {
                e.rank += delta;
            }
        })
    }

    /// Read zoxide 0.11's tab-separated database. Parse and validate
    /// everything before taking the write lock, including paths containing tabs.
    pub fn import_zoxide(&self, reader: impl BufRead) -> Result<()> {
        let mut rows: Vec<Entry> = Vec::new();
        let mut seen = std::collections::HashSet::new();
        let mut total = 0.0;
        for line in reader.split(b'\n') {
            let line = line?;
            let line = line.strip_suffix(b"\r").unwrap_or(&line);
            let invalid = || format!("invalid or duplicate zoxide record on line {}", rows.len() + 1);
            let mut line = std::str::from_utf8(line).map_err(|_| invalid())?;
            if rows.is_empty() {
                line = line.strip_prefix('\u{feff}').unwrap_or(line);
            }
            let (stamp, rest) = line.split_once('\t').unwrap_or((line, ""));
            let (weight, path) = rest.split_once('\t').unwrap_or((rest, ""));
            let (Ok(last), Ok(rank)) = (stamp.parse::<i64>(), weight.parse::<f64>()) else {
                return Err(invalid().into());
            };
            let row = Entry {
                path: path.to_string(),
                rank,
                last,
            };
            total += rank;
            if !valid(&row) || !seen.insert(row.path.clone()) || total.is_infinite() {
                return Err(invalid().into());
            }
            rows.push(row);
        }
        self.write(|visits, stored| {
            if !visits.is_empty() {
                return Err("import requires empty history".into());
            }
            for e in rows {
                put(visits, e)?;
            }
            *stored = total;
            Ok(())
        })
    }
}

/// Take the writer lock, waiting up to a second like bbolt's open timeout.
fn lock(path: &Path) -> Result<File> {
    let file = OpenOptions::new()
        .write(true)
        .create(true)
        .truncate(false)
        .mode(0o600)
        .open(path)?;
    let deadline = Instant::now() + LOCK_TIMEOUT;
    loop {
        match file.try_lock() {
            Ok(()) => return Ok(file),
            Err(TryLockError::WouldBlock) if Instant::now() < deadline => sleep(LOCK_POLL),
            Err(TryLockError::WouldBlock) => return Err("timed out waiting for the history lock".into()),
            Err(TryLockError::Error(e)) => return Err(e.into()),
        }
    }
}

pub(crate) fn valid(e: &Entry) -> bool {
    e.path.starts_with('/') && !e.path.contains(['\0', '\r', '\n']) && e.rank > 0.0 && e.rank.is_finite() && e.last >= 0
}

fn decode_entry(path: &str, rank: f64, last: i64) -> Result<Entry> {
    let e = Entry {
        path: path.to_string(),
        rank,
        last,
    };
    if valid(&e) {
        Ok(e)
    } else {
        Err(format!("invalid history entry {path:?}").into())
    }
}

fn put(visits: &mut Visits, e: Entry) -> Result<()> {
    if e.rank <= 0.0 {
        visits.remove(&e.path);
    } else if valid(&e) {
        visits.insert(e.path, (e.rank, e.last));
    } else {
        return Err(format!("invalid history entry {:?}", e.path).into());
    }
    Ok(())
}

// Follow zoxide's aging rule: scale ranks to 90% of the limit and drop those below 1.
fn age(visits: &mut Visits, total: &mut f64) {
    if *total <= MAX_RANK {
        return;
    }
    let factor = 0.9 * MAX_RANK / *total;
    visits.retain(|_, (rank, _)| {
        *rank *= factor;
        *rank >= 1.0
    });
    *total = visits.values().map(|(rank, _)| rank).sum();
}

fn encode(visits: &Visits, total: f64) -> Vec<u8> {
    let size: usize = visits.keys().map(|p| p.len() + 20).sum();
    let mut out = Vec::with_capacity(MAGIC.len() + 16 + size);
    out.extend_from_slice(MAGIC);
    out.extend_from_slice(&total.to_be_bytes());
    out.extend_from_slice(&(visits.len() as u64).to_be_bytes());
    for (path, (rank, last)) in visits {
        out.extend_from_slice(&(path.len() as u32).to_be_bytes());
        out.extend_from_slice(path.as_bytes());
        out.extend_from_slice(&rank.to_be_bytes());
        out.extend_from_slice(&last.to_be_bytes());
    }
    out
}

fn decode(data: &[u8]) -> Option<(Visits, f64)> {
    let mut rest = data.strip_prefix(MAGIC)?;
    let mut take = |n: usize| {
        let (head, tail) = rest.split_at_checked(n)?;
        rest = tail;
        Some(head)
    };
    let mut word = || take(8).map(|b| <[u8; 8]>::try_from(b).unwrap());
    let total = f64::from_be_bytes(word()?);
    let count = u64::from_be_bytes(word()?);
    let mut visits = Visits::new();
    for _ in 0..count {
        let len = u32::from_be_bytes(take(4)?.try_into().unwrap()) as usize;
        let path = std::str::from_utf8(take(len)?).ok()?.to_string();
        let rank = f64::from_be_bytes(take(8)?.try_into().unwrap());
        let last = i64::from_be_bytes(take(8)?.try_into().unwrap());
        let e = Entry { path, rank, last };
        if !valid(&e) || visits.insert(e.path, (rank, last)).is_some() {
            return None;
        }
    }
    rest.is_empty().then_some((visits, total))
}

#[cfg(test)]
mod tests {
    use super::*;

    fn temp_db(name: &str) -> Db {
        let dir = std::env::temp_dir().join(format!("dragoon-store-{name}-{}", std::process::id()));
        let _ = fs::remove_dir_all(&dir);
        Db::new(dir.join("data/history.bin"))
    }

    fn entry(path: &str, rank: f64, last: i64) -> Entry {
        Entry {
            path: path.into(),
            rank,
            last,
        }
    }

    #[test]
    fn visits() {
        let db = temp_db("visits");
        assert!(db.snapshot().unwrap().is_empty());
        assert!(!db.path.exists(), "read created a database");
        db.visit(&["/a".into(), "/a".into()], 1234).unwrap();
        assert!(
            db.visit(&["/a".into(), "/invalid\npath".into()], 1234).is_err(),
            "accepted line break"
        );
        assert_eq!(db.snapshot().unwrap(), vec![entry("/a", 2.0, 1234)], "partial write");
        db.adjust("/a", 1.0).unwrap();
        assert_eq!(db.snapshot().unwrap(), vec![entry("/a", 3.0, 1234)]);
        db.remove(&["/a".into()]).unwrap();
        db.adjust("/a", 1.0).unwrap();
        assert!(db.snapshot().unwrap().is_empty(), "edit recreated a removed path");
    }

    #[test]
    fn import_and_age() {
        let db = temp_db("import");
        let fixture = "123\t0009999.00\t/a\tb\n124\t0000001.00\t/c\n";
        for bad in [
            format!("{fixture}broken"),
            format!("{fixture}{fixture}"),
            "0\tNaN\t/a".into(),
            "0\t1\trelative".into(),
        ] {
            assert!(db.import_zoxide(bad.as_bytes()).is_err(), "accepted {bad:?}");
            assert!(db.snapshot().unwrap().is_empty());
        }
        db.import_zoxide(fixture.as_bytes()).unwrap();
        assert!(db.import_zoxide(fixture.as_bytes()).is_err(), "overwrote history");
        let got = db.snapshot().unwrap();
        assert_eq!(got.len(), 2);
        assert_eq!(got[0], entry("/a\tb", 9999.0, 123));
        db.visit(&["/a\tb".into()], 400).unwrap();
        let got = db.snapshot().unwrap();
        assert_eq!(got.len(), 1, "aging kept {got:?}");
        assert!((8999.0..=9000.0).contains(&got[0].rank), "aging: {got:?}");
    }

    #[test]
    fn rejects_damaged_files() {
        let db = temp_db("damaged");
        db.visit(&["/a".into()], 1).unwrap();
        let data = fs::read(&db.path).unwrap();
        fs::write(&db.path, &data[..data.len() - 1]).unwrap();
        assert!(db.snapshot().is_err(), "accepted a truncated file");
        assert!(db.visit(&["/b".into()], 1).is_err(), "overwrote a damaged file");
    }

    #[test]
    fn concurrent_visits() {
        let db = temp_db("concurrent");
        let handles: Vec<_> = (0..6)
            .map(|_| {
                let path = db.path.clone();
                std::thread::spawn(move || Db::new(path).visit(&["/work".into()], 1).map_err(|e| e.to_string()))
            })
            .collect();
        for h in handles {
            h.join().unwrap().unwrap();
        }
        assert_eq!(db.snapshot().unwrap(), vec![entry("/work", 6.0, 1)]);
    }
}
