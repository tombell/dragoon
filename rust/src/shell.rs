//! Emit functions that change the calling shell's directory.
//!
//! The templates are shared with the Go build. They only use `{{range .}}`,
//! `{{.}}`, `{{end}}` and `{{template "init.sh" .}}`, which this expands.

use std::io::Write;

use crate::Result;

const FISH: &str = include_str!("../../internal/shell/init.fish");
const SH: &str = include_str!("../../internal/shell/init.sh");
const BASH: &str = include_str!("../../internal/shell/init.bash");
const ZSH: &str = include_str!("../../internal/shell/init.zsh");

const USAGE: &str = "usage: dragoon init {fish|bash|zsh} [--cmd PREFIX]";

pub fn init(args: &[String], out: &mut impl Write) -> Result<()> {
    let template = match args.first().map(String::as_str) {
        Some("fish") => FISH,
        Some("bash") => BASH,
        Some("zsh") => ZSH,
        _ => return Err(USAGE.into()),
    };
    let prefixes: Vec<&str> = match &args[1..] {
        [] => vec!["d", "z"],
        [flag, name] if flag == "--cmd" => {
            if !identifier(name) || name == "dragoon" || name == "cd" {
                return Err(format!("invalid shortcut {name:?}").into());
            }
            vec![name]
        }
        _ => return Err(USAGE.into()),
    };
    out.write_all(render(template, &prefixes).as_bytes())?;
    Ok(())
}

fn identifier(name: &str) -> bool {
    let mut chars = name.chars();
    chars.next().is_some_and(|c| c.is_ascii_alphabetic() || c == '_')
        && chars.all(|c| c.is_ascii_alphanumeric() || c == '_')
}

fn render(template: &str, prefixes: &[&str]) -> String {
    let mut out = String::new();
    let mut rest = template;
    while let Some(start) = rest.find("{{") {
        out.push_str(&rest[..start]);
        let end = start + rest[start..].find("}}").expect("unterminated action") + 2;
        match &rest[start..end] {
            "{{template \"init.sh\" .}}" => {
                out.push_str(&render(SH, prefixes));
                rest = &rest[end..];
            }
            "{{range .}}" => {
                let close = rest[end..].find("{{end}}").expect("unterminated range");
                let body = &rest[end..end + close];
                for prefix in prefixes {
                    out.push_str(&body.replace("{{.}}", prefix));
                }
                rest = &rest[end + close + "{{end}}".len()..];
            }
            action => panic!("unsupported template action {action}"),
        }
    }
    out.push_str(rest);
    out
}

#[cfg(test)]
mod tests {
    use super::*;

    fn init_args(args: &[&str]) -> Result<String> {
        let mut out = Vec::new();
        init(&args.iter().map(|s| s.to_string()).collect::<Vec<_>>(), &mut out)?;
        Ok(String::from_utf8(out).unwrap())
    }

    #[test]
    fn renders_every_shell() {
        for shell in ["fish", "bash", "zsh"] {
            let script = init_args(&[shell, "--cmd", "j"]).unwrap();
            assert!(!script.contains("{{"), "{shell} left template actions");
            assert!(script.contains("ji"), "{shell} missing picker shortcut");
            assert!(!script.contains("function zi"), "{shell} ignored --cmd");
        }
    }

    #[test]
    fn rejects_unsafe_prefixes() {
        for args in [
            &["sh"][..],
            &["bash", "--cmd"],
            &["zsh", "--cmd", "cd"],
            &["fish", "--cmd", "x; echo unsafe"],
        ] {
            assert!(init_args(args).is_err(), "accepted {args:?}");
        }
    }
}
