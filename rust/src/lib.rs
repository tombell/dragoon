//! A Rust port of Dragoon for comparing performance with the Go build.

pub mod cli;
mod paths;
pub mod picker;
pub mod search;
mod shell;
pub mod store;

pub type Result<T> = std::result::Result<T, Box<dyn std::error::Error>>;

/// The picker was dismissed. The process exits with status 130.
#[derive(Debug)]
pub struct Cancelled;

impl std::fmt::Display for Cancelled {
    fn fmt(&self, f: &mut std::fmt::Formatter) -> std::fmt::Result {
        f.write_str("cancelled")
    }
}

impl std::error::Error for Cancelled {}

fn home_dir() -> Result<std::path::PathBuf> {
    match std::env::var("HOME") {
        Ok(home) if !home.is_empty() => Ok(home.into()),
        _ => Err("$HOME is not defined".into()),
    }
}
