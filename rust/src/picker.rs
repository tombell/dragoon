//! Present ranked directories on the controlling terminal.

use std::fmt::Write as _;
use std::fs::{File, OpenOptions};
use std::io::Write;
use std::sync::Arc;
use std::sync::atomic::{AtomicBool, Ordering};
use std::time::Duration;

use crossterm::event::{self, Event, KeyCode, KeyEvent, KeyEventKind, KeyModifiers};
use crossterm::terminal;
use unicode_segmentation::UnicodeSegmentation;
use unicode_width::UnicodeWidthStr;

use crate::search::Row;
use crate::{Cancelled, Result};

/// History edits available from `dragoon edit`.
#[derive(Clone, Copy, Debug, PartialEq)]
pub enum Action {
    Reload,
    RankUp,
    RankDown,
    Remove,
}

/// Apply an action to the selected path and return a fresh snapshot.
pub type Edit<'a> = &'a mut dyn FnMut(Action, &str) -> Result<Vec<Row>>;

#[doc(hidden)]
#[derive(Default)]
pub struct Model {
    pub rows: Vec<Row>,
    pub visible: Vec<usize>,
    pub filter: String,
    cursor: usize,
    top: usize,
}

impl Model {
    pub fn new(rows: Vec<Row>) -> Model {
        let mut m = Model {
            rows,
            ..Default::default()
        };
        m.apply();
        m
    }

    pub fn apply(&mut self) {
        self.visible.clear();
        let filter = self.filter.to_lowercase();
        let terms: Vec<&str> = filter.split_whitespace().collect();
        for (i, r) in self.rows.iter().enumerate() {
            let path = r.path.to_lowercase();
            if terms.iter().all(|t| path.contains(t)) {
                self.visible.push(i);
            }
        }
        self.cursor = 0;
        self.top = 0;
    }

    fn selected(&self) -> Option<&Row> {
        self.visible.get(self.cursor).map(|&i| &self.rows[i])
    }

    fn handle(&mut self, key: KeyEvent) {
        let ctrl = key.modifiers.contains(KeyModifiers::CONTROL);
        match key.code {
            KeyCode::Down | KeyCode::Tab => {
                if !self.visible.is_empty() {
                    self.cursor = (self.cursor + 1) % self.visible.len();
                }
                return;
            }
            KeyCode::Up | KeyCode::BackTab => {
                let n = self.visible.len();
                if n > 0 {
                    self.cursor = (self.cursor + n - 1) % n;
                }
                return;
            }
            KeyCode::Char('u') if ctrl => self.filter.clear(),
            KeyCode::Backspace => {
                self.filter.pop();
            }
            KeyCode::Char(c) if !ctrl && !key.modifiers.contains(KeyModifiers::ALT) && !c.is_control() => {
                self.filter.push(c)
            }
            _ => return,
        }
        self.apply();
    }

    fn refresh(&mut self, rows: Vec<Row>) {
        let (path, pos) = (self.selected().map(|r| r.path.clone()), self.cursor);
        self.rows = rows;
        self.apply();
        if !self.visible.is_empty() {
            self.cursor = pos.min(self.visible.len() - 1);
        }
        if let Some(path) = path
            && let Some(i) = self.visible.iter().position(|&r| self.rows[r].path == path)
        {
            self.cursor = i;
        }
    }

    /// Render a full frame as one buffer of escape sequences.
    fn draw(&mut self, frame: &mut String, w: usize, h: usize, editing: bool) {
        frame.clear();
        frame.push_str("\x1b[?25l");
        if w < 1 || h < 1 {
            frame.push_str("\x1b[H\x1b[2J");
            return;
        }
        let mut lines = vec![String::new(); h];
        let title = format!("dragoon  {}/{}", self.visible.len(), self.rows.len());
        lines[0] = format!("\x1b[1;38;5;14m{}", head(&title, w));
        let prompt = format!("› {}", tail(&self.filter, w as isize - 3));
        if h > 1 {
            lines[1] = head(&prompt, w).to_string();
        }
        let height = h.saturating_sub(3);
        self.top = self.top.min(self.cursor).max((self.cursor + 1).saturating_sub(height));
        for i in self.top..(self.top + height).min(self.visible.len()) {
            let r = &self.rows[self.visible[i]];
            let (style, mut prefix) = if i == self.cursor {
                ("\x1b[7m", "› ".to_string())
            } else {
                ("", "  ".to_string())
            };
            if w >= 24 {
                let _ = write!(prefix, "{:7.1}  ", r.score);
            }
            let text = prefix.clone() + &tail(&r.path, w as isize - prefix.width() as isize);
            lines[i - self.top + 2] = format!("{style}{}", head(&text, w));
        }
        if self.visible.is_empty() && height > 0 {
            lines[2] = head("  No matches", w).to_string();
        }
        let hint = if editing {
            "^W +1   ^S -1   ^D remove   ^R reload   Esc done"
        } else {
            "↑↓ move   Enter jump   Esc cancel"
        };
        if h > 2 {
            lines[h - 1] = format!("\x1b[2m{}", head(hint, w));
        }
        for (y, line) in lines.iter().enumerate() {
            let _ = write!(frame, "\x1b[{};1H{line}\x1b[0m\x1b[K", y + 1);
        }
        if h > 1 {
            let _ = write!(frame, "\x1b[2;{}H\x1b[?25h", (w - 1).min(prompt.width()) + 1);
        }
    }
}

fn sanitize(text: &str) -> std::borrow::Cow<'_, str> {
    if text.chars().any(char::is_control) {
        text.chars()
            .map(|c| if c.is_control() { '\u{fffd}' } else { c })
            .collect::<String>()
            .into()
    } else {
        text.into()
    }
}

/// Clip from the left without splitting a grapheme or emitting control codes.
fn tail(text: &str, width: isize) -> String {
    if width <= 0 {
        return String::new();
    }
    let width = width as usize;
    let text = sanitize(text);
    let mut w = text.width();
    if w <= width {
        return text.into_owned();
    }
    for (start, g) in text.grapheme_indices(true) {
        w -= g.width();
        if w < width {
            return format!("…{}", &text[start + g.len()..]);
        }
    }
    String::new()
}

/// Clip from the right like a screen that ignores cells past its edge.
fn head(text: &str, width: usize) -> &str {
    let mut used = 0;
    for (start, g) in text.grapheme_indices(true) {
        used += g.width();
        if used > width {
            return &text[..start];
        }
    }
    text
}

/// Restores the terminal on every return path, including panics.
struct Screen {
    tty: File,
}

impl Drop for Screen {
    fn drop(&mut self) {
        let _ = self.tty.write_all(b"\x1b[0m\x1b[?25h\x1b[?1049l");
        let _ = self.tty.flush();
        let _ = terminal::disable_raw_mode();
    }
}

/// Run the picker. `Ok(None)` means the editor closed with Escape.
pub fn run(rows: Vec<Row>, mut edit: Option<Edit>) -> Result<Option<Row>> {
    let tty = OpenOptions::new()
        .read(true)
        .write(true)
        .open("/dev/tty")
        .map_err(|e| format!("open controlling terminal: {e}"))?;
    let stop = Arc::new(AtomicBool::new(false));
    for signal in [
        signal_hook::consts::SIGINT,
        signal_hook::consts::SIGHUP,
        signal_hook::consts::SIGTERM,
    ] {
        signal_hook::flag::register(signal, stop.clone())?;
    }
    terminal::enable_raw_mode()?;
    let mut screen = Screen { tty };
    screen.tty.write_all(b"\x1b[?1049h")?;
    let (mut w, mut h) = terminal::size().map(|(w, h)| (w as usize, h as usize))?;
    let editing = edit.is_some();
    let mut m = Model::new(rows);
    let mut frame = String::new();
    loop {
        m.draw(&mut frame, w, h, editing);
        screen.tty.write_all(frame.as_bytes())?;
        let key = loop {
            if stop.load(Ordering::Relaxed) {
                return Err(Cancelled.into());
            }
            if !event::poll(Duration::from_millis(50))? {
                continue;
            }
            match event::read()? {
                Event::Key(key) if key.kind != KeyEventKind::Release => break Some(key),
                Event::Resize(cols, rows) => {
                    (w, h) = (cols as usize, rows as usize);
                    break None;
                }
                _ => {}
            }
        };
        let Some(key) = key else { continue };
        let ctrl = key.modifiers.contains(KeyModifiers::CONTROL);
        let action = match key.code {
            KeyCode::Esc if editing => return Ok(None),
            KeyCode::Esc => return Err(Cancelled.into()),
            KeyCode::Char('c') if ctrl => return Err(Cancelled.into()),
            KeyCode::Enter => {
                if !editing && let Some(row) = m.selected() {
                    return Ok(Some(row.clone()));
                }
                continue;
            }
            KeyCode::Char('r') if ctrl => Action::Reload,
            KeyCode::Char('w') if ctrl => Action::RankUp,
            KeyCode::Char('s') if ctrl => Action::RankDown,
            KeyCode::Char('d') if ctrl => Action::Remove,
            _ => {
                m.handle(key);
                continue;
            }
        };
        let Some(edit) = edit.as_mut() else { continue };
        if action != Action::Reload && m.visible.is_empty() {
            continue;
        }
        let path = m.selected().map(|r| r.path.clone()).unwrap_or_default();
        let updated = edit(action, &path)?;
        m.refresh(updated);
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    fn row(path: &str) -> Row {
        Row {
            path: path.into(),
            score: 0.0,
        }
    }

    fn press(m: &mut Model, code: KeyCode, modifiers: KeyModifiers) {
        m.handle(KeyEvent::new(code, modifiers));
    }

    fn selected(m: &Model) -> &str {
        &m.selected().unwrap().path
    }

    #[test]
    fn filter_and_selection() {
        let mut m = Model::new(vec![row("/work/api"), row("/play/Api")]);
        press(&mut m, KeyCode::Up, KeyModifiers::NONE);
        assert_eq!(selected(&m), "/play/Api", "up should wrap");
        let swapped = vec![m.rows[1].clone(), m.rows[0].clone()];
        m.refresh(swapped);
        assert_eq!(m.cursor, 0, "refresh lost selected path");
        for c in "api WORKx".chars() {
            press(&mut m, KeyCode::Char(c), KeyModifiers::NONE);
        }
        press(&mut m, KeyCode::Tab, KeyModifiers::NONE);
        assert!(m.visible.is_empty());
        press(&mut m, KeyCode::Backspace, KeyModifiers::NONE);
        assert_eq!(
            (m.visible.len(), selected(&m)),
            (1, "/work/api"),
            "backspace did not restore match"
        );
        press(&mut m, KeyCode::Char('u'), KeyModifiers::CONTROL);
        assert_eq!((m.visible.len(), selected(&m)), (2, "/play/Api"), "reset lost ordering");
    }

    #[test]
    fn small_screen() {
        let path = "/a/very/long/directory/\x1b[31m日本語";
        let mut m = Model::new(vec![row(path)]);
        let mut frame = String::new();
        for (w, h) in [(1, 1), (6, 4), (60, 10)] {
            m.draw(&mut frame, w, h, false);
            assert_eq!(selected(&m), path, "display changed selection");
            assert!(!frame.contains("\x1b[31m"), "path emitted an escape sequence");
        }
        let got = tail(path, 7);
        assert_eq!((got.as_str(), got.width()), ("…日本語", 7));
    }
}
