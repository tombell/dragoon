//! Dispatch subcommands, handle streams and map errors to exit codes.

use std::io::{BufReader, Write};
use std::time::{SystemTime, UNIX_EPOCH};

use crate::paths::{abs, glob};
use crate::picker::{self, Action};
use crate::search::{Query, Row};
use crate::store::Db;
use crate::{Cancelled, Result, home_dir, shell};

const HELP: &str = "Dragoon — jump to a directory

  dragoon init {fish|bash|zsh} [--cmd PREFIX]
  dragoon add [--] PATH...         Record visits
  dragoon remove [--] PATH...      Forget directories
  dragoon query [FLAGS] [--] [WORDS...]
  dragoon edit                     Manage history
  dragoon import zoxide FILE       Read a zoxide 0.11 db.txt into empty history

Query flags
  -i, --interactive    Pick a match
  -l, --list           Print all matches
  -s, --score          Include scores
  -a, --all            Include missing directories
      --base-dir DIR   Limit results to a subtree
      --exclude DIR    Skip a directory

Enable dragoon, d, di, z and zi in your shell
  Fish   dragoon init fish | source
  Bash   eval \"$(dragoon init bash)\"
  Zsh    eval \"$(dragoon init zsh)\"";

pub fn main() -> std::process::ExitCode {
    let args: Option<Vec<String>> = std::env::args_os().skip(1).map(|a| a.into_string().ok()).collect();
    let mut out = std::io::stdout().lock();
    let result = match args {
        Some(args) => run(&args, &mut out),
        None => Err("arguments must be valid UTF-8".into()),
    };
    match result.and_then(|()| Ok(out.flush()?)) {
        Ok(()) => std::process::ExitCode::SUCCESS,
        Err(e) if e.is::<Cancelled>() => std::process::ExitCode::from(130),
        Err(e) => {
            eprintln!("dragoon: {e}");
            std::process::ExitCode::FAILURE
        }
    }
}

fn now_nanos() -> i128 {
    SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .map_or(0, |d| d.as_nanos() as i128)
}

pub fn run(args: &[String], out: &mut impl Write) -> Result<()> {
    let Some((cmd, args)) = args.split_first() else {
        writeln!(out, "{HELP}")?;
        return Ok(());
    };
    match cmd.as_str() {
        "help" | "-h" | "--help" => {
            writeln!(out, "{HELP}")?;
            return Ok(());
        }
        "--version" | "-V" => {
            writeln!(out, "dragoon {} (rust)", env!("CARGO_PKG_VERSION"))?;
            return Ok(());
        }
        "init" => return shell::init(args, out),
        _ => {}
    }
    let db = Db::default_location()?;
    match cmd.as_str() {
        "add" | "remove" => {
            let args = args.strip_prefix(&["--".to_string()][..]).unwrap_or(args);
            if args.is_empty() {
                return Err(format!("{cmd} requires a directory").into());
            }
            let adding = cmd == "add";
            let paths = directories(args, adding)?;
            if paths.is_empty() {
                Ok(())
            } else if adding {
                db.visit(&paths, (now_nanos() / 1_000_000_000) as i64)
            } else {
                db.remove(&paths)
            }
        }
        "query" => query(&db, args, out),
        "edit" if args.is_empty() => edit(&db),
        "edit" => Err("usage: dragoon edit".into()),
        "import" => match args {
            [kind, file] if kind == "zoxide" => db.import_zoxide(BufReader::new(std::fs::File::open(file)?)),
            _ => Err("usage: dragoon import zoxide FILE".into()),
        },
        _ => Err(format!("unknown command {cmd:?} (for jumps, see shell setup in 'dragoon --help')").into()),
    }
}

fn resolve_symlinks() -> bool {
    std::env::var("DRAGOON_RESOLVE_SYMLINKS").is_ok_and(|v| v == "1")
}

fn canonical(path: &str) -> std::io::Result<String> {
    let resolved = std::fs::canonicalize(path)?;
    resolved
        .into_os_string()
        .into_string()
        .map_err(|_| std::io::Error::other("path is not valid UTF-8"))
}

fn directories(args: &[String], adding: bool) -> Result<Vec<String>> {
    let home = home_dir().ok();
    let custom = std::env::var_os("DRAGOON_EXCLUDE_DIRS");
    let raw = custom.as_ref().and_then(|v| v.to_str()).unwrap_or("");
    let patterns: Vec<&str> = if raw.is_empty() {
        Vec::new()
    } else {
        raw.split(':').collect()
    };
    let mut paths = Vec::new();
    'args: for arg in args {
        if arg.is_empty() {
            return Err("empty directory name".into());
        }
        let mut path = abs(arg)?;
        if adding && custom.is_none() && home.as_ref().is_some_and(|h| h.as_os_str() == path.as_str()) {
            continue;
        }
        if resolve_symlinks() {
            match canonical(&path) {
                Ok(resolved) => path = resolved,
                Err(e) if adding => return Err(format!("{path}: {e}").into()),
                Err(_) => {}
            }
        }
        if adding {
            for pattern in &patterns {
                if glob(pattern, &path)? {
                    continue 'args;
                }
            }
            let meta = std::fs::metadata(&path).map_err(|e| format!("stat {path}: {e}"))?;
            if !meta.is_dir() {
                return Err(format!("{path:?} is not a directory").into());
            }
        }
        paths.push(path);
    }
    Ok(paths)
}

#[derive(Default)]
struct Flags {
    list: bool,
    interactive: bool,
    score: bool,
    help: bool,
    query: Query,
}

/// Parse like Go's flag package: single or double dashes, `=value`, and
/// parsing stops at the first word or `--`.
fn parse_flags(args: &[String]) -> Result<Flags> {
    let mut flags = Flags::default();
    let mut i = 0;
    while i < args.len() {
        let arg = &args[i];
        i += 1;
        if arg == "--" {
            break;
        }
        if arg.len() < 2 || !arg.starts_with('-') {
            i -= 1;
            break;
        }
        let name = arg.strip_prefix("--").unwrap_or(&arg[1..]);
        if name.is_empty() || name.starts_with('-') || name.starts_with('=') {
            return Err(format!("bad flag syntax: {arg}").into());
        }
        let (name, value) = match name.split_once('=') {
            Some((name, value)) => (name, Some(value)),
            None => (name, None),
        };
        let target = match name {
            "l" | "list" => &mut flags.list,
            "i" | "interactive" => &mut flags.interactive,
            "a" | "all" => &mut flags.query.all,
            "s" | "score" => &mut flags.score,
            "h" | "help" => &mut flags.help,
            "base-dir" | "exclude" => {
                let value = match value {
                    Some(value) => value.to_string(),
                    None if i < args.len() => {
                        i += 1;
                        args[i - 1].clone()
                    }
                    None => return Err(format!("flag needs an argument: -{name}").into()),
                };
                if name == "base-dir" {
                    flags.query.base = value
                } else {
                    flags.query.exclude = value
                }
                continue;
            }
            _ => return Err(format!("flag provided but not defined: -{name}").into()),
        };
        *target = match value {
            None | Some("1" | "t" | "T" | "true" | "TRUE" | "True") => true,
            Some("0" | "f" | "F" | "false" | "FALSE" | "False") => false,
            Some(v) => return Err(format!("invalid boolean value {v:?} for -{name}").into()),
        };
    }
    flags.query.words = args[i..].to_vec();
    Ok(flags)
}

/// Accept combined short flags like -ls. Leave option values and words intact.
fn expand_flags(args: &[String]) -> Vec<String> {
    let mut expanded = Vec::new();
    let mut i = 0;
    while i < args.len() {
        let arg = &args[i];
        if arg == "--" || !arg.starts_with('-') {
            expanded.extend_from_slice(&args[i..]);
            break;
        }
        if arg.len() > 2 && arg.as_bytes()[1] != b'-' && arg[1..].chars().all(|c| "ilsa".contains(c)) {
            expanded.extend(arg[1..].chars().map(|c| format!("-{c}")));
        } else {
            expanded.push(arg.clone());
            if (arg == "--base-dir" || arg == "--exclude") && i + 1 < args.len() {
                i += 1;
                expanded.push(args[i].clone());
            }
        }
        i += 1;
    }
    expanded
}

fn query(db: &Db, args: &[String], out: &mut impl Write) -> Result<()> {
    let Flags {
        list,
        interactive,
        score,
        help,
        mut query,
    } = parse_flags(&expand_flags(args))?;
    if help {
        writeln!(out, "{HELP}")?;
        return Ok(());
    }
    if interactive && list {
        return Err("choose either --list or --interactive".into());
    }
    query.first = !list && !interactive;
    for dir in [&mut query.base, &mut query.exclude] {
        if !dir.is_empty() {
            let mut path = abs(dir)?;
            if resolve_symlinks()
                && let Ok(resolved) = canonical(&path)
            {
                path = resolved;
            }
            *dir = path;
        }
    }
    let mut rows = query.run(db.snapshot()?, now_nanos());
    if rows.is_empty() && !list {
        return Err("no match found".into());
    }
    if interactive {
        let selected = picker::run(rows, None)?.ok_or(Cancelled)?;
        rows = vec![selected];
    }
    let mut buf = std::io::BufWriter::new(out);
    for row in rows {
        if score {
            writeln!(buf, "{:6.1} {}", row.score, row.path)?;
        } else {
            writeln!(buf, "{}", row.path)?;
        }
    }
    buf.flush()?;
    Ok(())
}

fn edit(db: &Db) -> Result<()> {
    let mut reload = |action: Action, path: &str| -> Result<Vec<Row>> {
        match action {
            Action::RankUp => db.adjust(path, 1.0)?,
            Action::RankDown => db.adjust(path, -1.0)?,
            Action::Remove => db.remove(&[path.to_string()])?,
            Action::Reload => {}
        }
        let all = Query {
            all: true,
            ..Default::default()
        };
        Ok(all.run(db.snapshot()?, now_nanos()))
    };
    let rows = reload(Action::Reload, "")?;
    picker::run(rows, Some(&mut reload))?;
    Ok(())
}

#[cfg(test)]
mod tests {
    use super::*;

    fn strings(args: &[&str]) -> Vec<String> {
        args.iter().map(|s| s.to_string()).collect()
    }

    #[test]
    fn parses_query_flags_like_go() {
        let f = parse_flags(&expand_flags(&strings(&[
            "-ls",
            "--base-dir",
            "/w",
            "-exclude=/x",
            "api",
            "-i",
        ])))
        .unwrap();
        assert!(f.list && f.score && !f.interactive);
        assert_eq!((f.query.base.as_str(), f.query.exclude.as_str()), ("/w", "/x"));
        assert_eq!(f.query.words, strings(&["api", "-i"]));

        let f = parse_flags(&expand_flags(&strings(&["--all", "--", "-api"]))).unwrap();
        assert!(f.query.all);
        assert_eq!(f.query.words, strings(&["-api"]));

        for bad in [&["--unknown"][..], &["--exclude"], &["-l=maybe"]] {
            assert!(parse_flags(&expand_flags(&strings(bad))).is_err(), "accepted {bad:?}");
        }
    }
}
