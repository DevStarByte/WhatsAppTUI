//! App state, backend protocol and key handling. Rendering is in ui.rs.

use std::cell::RefCell;
use std::collections::HashMap;
use std::io::{self, Write};
use std::sync::mpsc::{Receiver, RecvTimeoutError};
use std::time::{Duration, Instant};

use ratatui::DefaultTerminal;
use ratatui::crossterm::event::{
    Event as TermEvent, KeyCode, KeyEvent, KeyEventKind, KeyModifiers, MouseEventKind,
};
use ratatui_image::picker::Picker;
use ratatui_image::protocol::Protocol;
use serde::Deserialize;
use serde_json::json;

// ── Protocol (mirrors internal/ipc) ───────────────────────────────────────────

#[derive(Deserialize, Default, Debug)]
#[serde(default)]
pub struct Event {
    pub r#type: String,
    pub chats: Vec<Chat>,
    pub connected: bool,
    pub logged_out: bool,
    pub read_receipts: bool,
    pub qr: String,
    pub chat: String,
    pub messages: Vec<Message>,
    pub text: String,
}

#[derive(Deserialize, Default, Clone, Debug)]
#[serde(default)]
pub struct Chat {
    pub jid: String,
    pub name: String,
    pub search: String,
    pub time: String,
    pub unread: usize,
    pub group: bool,
    pub pinned: bool,
}

#[derive(Deserialize, Default, Clone, Debug)]
#[serde(default)]
pub struct Message {
    pub id: String,
    pub sender: String,
    pub from_me: bool,
    pub content: String,
    pub time: String,
    pub date: String,
    pub image_path: String,
    pub deleted: bool,
    pub placeholder: bool,
    pub edits: Vec<Version>,
    pub quote: String,
    pub reactions: String,
}

#[derive(Deserialize, Default, Clone, Debug)]
#[serde(default)]
pub struct Version {
    pub content: String,
    pub time: String,
}

impl Message {
    /// "Sender: text", as shown for the message being replied or reacted to.
    pub fn quote_line(&self) -> String {
        let name = if self.from_me { "You" } else { &self.sender };
        format!("{name}: {}", self.content)
    }
}

pub enum AppEvent {
    Backend(Event),
    BackendGone,
    Term(TermEvent),
}

// ── App ───────────────────────────────────────────────────────────────────────

#[derive(Clone, Copy, PartialEq, Eq, Debug)]
pub enum Focus {
    ChatList,
    Messages,
    Input,
    Search,
    Settings,
}

/// Panel sizes derived from the terminal size: the single source of truth for
/// rendering and scrolling.
///
///   header 1 line, main row inner_h + 2 (border), input 3, status 1:
///   total = inner_h + 7
pub struct Layout {
    pub chat_inner: usize,
    pub msg_inner: usize,
    pub chat_rows: usize,
    pub msg_rows: usize,
}

pub struct App {
    backend: Box<dyn Write>,
    pub backend_gone: bool,
    quit: bool,
    pub picker: Picker,
    /// Image size in pixels by path (None: unreadable).
    pub image_dims: RefCell<HashMap<String, Option<(u32, u32)>>>,
    /// Encoded images by path and size in cells (None: failed).
    pub image_cache: RefCell<HashMap<(String, u16, u16), Option<Protocol>>>,

    pub width: usize,
    pub height: usize,
    pub focus: Focus,

    // Chat list: the backend's sorted list, filtered by the search query.
    all_chats: Vec<Chat>,
    pub chats: Vec<Chat>,
    pub chat_scroll: usize,
    pub selected: usize,
    pub search: String,

    // Messages of the selected chat. msg_scroll None means "stick to the bottom".
    pub messages: Vec<Message>,
    messages_chat: String,
    pub msg_scroll: Option<usize>,
    pub show_edits: bool,
    pub sel_id: String,

    /// The message being replied or reacted to.
    pub target: Option<Message>,
    pub reacting: bool,
    /// The target is one of our messages being edited in the input.
    pub editing: bool,

    pub input: Vec<char>,
    pub cursor: usize,

    pub sync_count: usize,
    last_history: Option<Instant>,
    pub connected: bool,
    pub logged_out: bool,
    pub read_receipts: bool,
    /// QR code to scan while the backend pairs, "" otherwise.
    pub qr: String,

    pub status: String,
    pub status_time: Option<Instant>,
}

impl App {
    pub fn new(backend: Box<dyn Write>, picker: Picker) -> App {
        let mut app = App {
            backend,
            backend_gone: false,
            quit: false,
            picker,
            image_dims: RefCell::default(),
            image_cache: RefCell::default(),
            width: 0,
            height: 0,
            focus: Focus::ChatList,
            all_chats: vec![],
            chats: vec![],
            chat_scroll: 0,
            selected: 0,
            search: String::new(),
            messages: vec![],
            messages_chat: String::new(),
            msg_scroll: None,
            show_edits: false,
            sel_id: String::new(),
            target: None,
            reacting: false,
            editing: false,
            input: vec![],
            cursor: 0,
            sync_count: 0,
            last_history: None,
            connected: false,
            logged_out: false,
            read_receipts: true,
            qr: String::new(),
            status: String::new(),
            status_time: None,
        };
        app.request(json!({"cmd": "chats"}));
        app
    }

    pub fn run(
        &mut self,
        terminal: &mut DefaultTerminal,
        rx: &Receiver<AppEvent>,
    ) -> io::Result<()> {
        while !self.quit {
            let size = terminal.size()?;
            (self.width, self.height) = (size.width as usize, size.height as usize);
            terminal.draw(|f| crate::ui::draw(f, self))?;
            // The timeout redraws for the status flash and the sync indicator.
            match rx.recv_timeout(Duration::from_millis(500)) {
                Ok(e) => self.handle(e),
                Err(RecvTimeoutError::Timeout) => {}
                Err(RecvTimeoutError::Disconnected) => break,
            }
            while let Ok(e) = rx.try_recv() {
                self.handle(e);
            }
        }
        Ok(())
    }

    /// Continues with a new backend connection.
    pub fn reconnected(&mut self, backend: Box<dyn Write>) {
        self.backend = backend;
        self.backend_gone = false;
        self.quit = false;
        self.connected = false;
        self.request(json!({"cmd": "chats"}));
        self.load_messages();
    }

    /// Writes a request line to the backend. A failed write means the backend
    /// is gone, which its reader thread reports.
    fn request(&mut self, v: serde_json::Value) {
        let _ = writeln!(self.backend, "{v}").and_then(|_| self.backend.flush());
    }

    pub fn handle(&mut self, e: AppEvent) {
        match e {
            AppEvent::Backend(e) => self.backend_event(e),
            AppEvent::BackendGone => {
                self.backend_gone = true;
                self.quit = true;
            }
            AppEvent::Term(TermEvent::Key(k)) if k.kind == KeyEventKind::Press => self.key(k),
            AppEvent::Term(TermEvent::Paste(s)) => self.paste(&s),
            AppEvent::Term(TermEvent::Mouse(m)) => {
                let delta: isize = match m.kind {
                    MouseEventKind::ScrollUp => -3,
                    MouseEventKind::ScrollDown => 3,
                    _ => return,
                };
                if (m.column as usize) < self.layout().chat_inner + 2 {
                    self.select_chat(self.selected as isize + delta / 3);
                } else {
                    self.scroll_messages(delta);
                }
            }
            AppEvent::Term(TermEvent::Resize(..)) => self.ensure_chat_visible(),
            AppEvent::Term(_) => {}
        }
    }

    fn backend_event(&mut self, e: Event) {
        match e.r#type.as_str() {
            "update" => {
                self.request(json!({"cmd": "chats"}));
                self.load_messages();
            }
            "history" => {
                self.sync_count += 1;
                self.last_history = Some(Instant::now());
            }
            "chats" => {
                self.connected = e.connected;
                self.logged_out = e.logged_out;
                self.read_receipts = e.read_receipts;
                self.qr = e.qr;
                self.all_chats = e.chats;
                self.refresh_chats();
            }
            "messages" if e.chat == self.messages_chat => self.messages = e.messages,
            "status" | "error" => self.flash(&e.text),
            _ => {}
        }
    }

    /// History arrives in batches: the sync counts as done once no new batch
    /// arrived for a while.
    pub fn sync_done(&self) -> bool {
        self.last_history
            .is_some_and(|t| t.elapsed() >= Duration::from_secs(8))
    }

    pub fn flash(&mut self, text: &str) {
        self.status = text.to_string();
        self.status_time = Some(Instant::now());
    }

    pub fn layout(&self) -> Layout {
        let inner_h = self.height.saturating_sub(7).max(3);
        let chat_inner = 28;
        Layout {
            chat_inner,
            // (chat_inner + 2) + (msg_inner + 2) = width
            msg_inner: self.width.saturating_sub(chat_inner + 4).max(10),
            chat_rows: inner_h.saturating_sub(2).max(1),
            msg_rows: inner_h.saturating_sub(2).max(1),
        }
    }

    pub fn selected_chat(&self) -> Option<&Chat> {
        self.chats.get(self.selected)
    }

    fn selected_key(&self) -> String {
        self.selected_chat()
            .map(|c| c.jid.clone())
            .unwrap_or_default()
    }

    /// Re-applies the search filter to the backend's chat list, keeping the
    /// selection on the same chat even if the order changed.
    fn refresh_chats(&mut self) {
        let key = self.selected_key();
        self.chats = filter_chats(&self.all_chats, &self.search);
        self.selected = self.selected.min(self.chats.len().saturating_sub(1));
        if let Some(i) = self.chats.iter().position(|c| c.jid == key) {
            self.selected = i;
        }
        self.ensure_chat_visible();
        if matches!(self.focus, Focus::Messages | Focus::Input) {
            self.mark_selected_read();
        }
        self.load_messages();
    }

    /// Asks for the selected chat's messages, dropping those of another chat.
    fn load_messages(&mut self) {
        let key = self.selected_key();
        if key != self.messages_chat {
            self.messages.clear();
            self.messages_chat = key.clone();
        }
        if !key.is_empty() {
            self.request(json!({"cmd": "messages", "chat": key}));
        }
    }

    fn set_search(&mut self, query: String) {
        self.search = query;
        self.selected = 0;
        self.chat_scroll = 0;
        self.msg_scroll = None;
        self.clear_target();
        self.chats = filter_chats(&self.all_chats, &self.search);
        self.load_messages();
    }

    fn clear_target(&mut self) {
        self.sel_id.clear();
        self.target = None;
        self.reacting = false;
        self.editing = false;
    }

    /// Clears the open chat's unread counter; the backend sends read receipts
    /// (if turned on).
    fn mark_selected_read(&mut self) {
        let Some(c) = self.chats.get_mut(self.selected) else {
            return;
        };
        if c.unread == 0 {
            return;
        }
        c.unread = 0;
        let key = c.jid.clone();
        if let Some(c) = self.all_chats.iter_mut().find(|c| c.jid == key) {
            c.unread = 0;
        }
        self.request(json!({"cmd": "mark_read", "chat": key}));
    }

    fn ensure_chat_visible(&mut self) {
        let vis = self.layout().chat_rows;
        if self.selected < self.chat_scroll {
            self.chat_scroll = self.selected;
        } else if self.selected >= self.chat_scroll + vis {
            self.chat_scroll = self.selected + 1 - vis;
        }
        self.chat_scroll = self.chat_scroll.min(self.chats.len().saturating_sub(vis));
    }

    fn select_chat(&mut self, i: isize) {
        if i < 0 || i as usize >= self.chats.len() || i as usize == self.selected {
            return;
        }
        self.selected = i as usize;
        self.msg_scroll = None;
        self.clear_target();
        self.ensure_chat_visible();
        self.load_messages();
    }

    /// Selects the next (delta > 0) or previous message and scrolls it into
    /// view. Moving down past the last message clears the selection and
    /// follows new messages again; the first move up selects the last message.
    fn move_selection(&mut self, delta: isize) {
        let n = self.messages.len();
        let cur = self
            .messages
            .iter()
            .position(|m| m.id == self.sel_id)
            .unwrap_or(n);
        let i = (cur as isize + delta).max(0) as usize;
        if i >= n {
            self.sel_id.clear();
            self.msg_scroll = None;
            return;
        }
        self.sel_id = self.messages[i].id.clone();

        let l = self.layout();
        let (lines, _, starts) = self.message_lines(l.msg_inner);
        let start = starts[i];
        let end = starts.get(i + 1).copied().unwrap_or(lines.len());
        let max_off = lines.len().saturating_sub(l.msg_rows);
        let mut off = self.msg_scroll.map_or(max_off, |s| s.min(max_off));
        let rows = l.msg_rows.saturating_sub(1); // the last row may show "↓ more lines"
        if start < off {
            off = start;
        } else if end > off + rows {
            off = start.min(end - rows);
        }
        self.msg_scroll = (off < max_off).then_some(off);
    }

    pub fn selected_message(&self) -> Option<&Message> {
        self.messages
            .iter()
            .find(|m| !self.sel_id.is_empty() && m.id == self.sel_id)
    }

    fn max_msg_scroll(&self) -> usize {
        if self.selected_chat().is_none() {
            return 0;
        }
        let l = self.layout();
        self.message_lines(l.msg_inner)
            .0
            .len()
            .saturating_sub(l.msg_rows)
    }

    /// Moves the message view by delta lines (negative = up).
    fn scroll_messages(&mut self, delta: isize) {
        let mx = self.max_msg_scroll();
        let pos = self.msg_scroll.filter(|&p| p <= mx).unwrap_or(mx) as isize + delta;
        // Back at the bottom: follow new messages again.
        self.msg_scroll = (pos < mx as isize).then_some(pos.max(0) as usize);
    }

    // ── Keys ──────────────────────────────────────────────────────────────────

    fn key(&mut self, k: KeyEvent) {
        let name = key_name(k);
        match name.as_str() {
            "ctrl+c" => self.quit = true,
            "ctrl+f" => self.focus = Focus::Search,
            _ => match self.focus {
                Focus::Search => self.key_search(&name, k),
                Focus::ChatList => self.key_chat_list(&name),
                Focus::Messages => self.key_messages(&name),
                Focus::Input => self.key_input(&name, k),
                Focus::Settings => self.key_settings(&name),
            },
        }
    }

    fn key_chat_list(&mut self, k: &str) {
        let page = self.layout().chat_rows as isize;
        let sel = self.selected as isize;
        match k {
            "q" => self.quit = true,
            "/" => self.focus = Focus::Search,
            "s" => self.focus = Focus::Settings,
            "esc" if !self.search.is_empty() => self.set_search(String::new()),
            "j" | "down" => self.select_chat(sel + 1),
            "k" | "up" => self.select_chat(sel - 1),
            "pgdown" => self.select_chat((sel + page).min(self.chats.len() as isize - 1)),
            "pgup" => self.select_chat((sel - page).max(0)),
            "home" | "g" => self.select_chat(0),
            "end" | "G" => self.select_chat(self.chats.len() as isize - 1),
            "enter" if !self.chats.is_empty() => {
                self.focus = Focus::Input;
                self.msg_scroll = None;
                self.mark_selected_read();
            }
            "tab" if !self.chats.is_empty() => {
                self.focus = Focus::Messages;
                self.mark_selected_read();
            }
            _ => {}
        }
    }

    /// Typing in the search bar filters the list; Enter opens the selected match.
    fn key_search(&mut self, name: &str, k: KeyEvent) {
        let sel = self.selected as isize;
        match name {
            "esc" => {
                self.focus = Focus::ChatList;
                self.set_search(String::new());
            }
            "tab" => self.focus = Focus::ChatList, // keep the filter
            "enter" if !self.chats.is_empty() => {
                self.focus = Focus::Input;
                self.mark_selected_read();
            }
            "down" | "ctrl+n" | "ctrl+j" => self.select_chat(sel + 1),
            "up" | "ctrl+p" | "ctrl+k" => self.select_chat(sel - 1),
            "backspace" | "ctrl+h" => {
                let mut s = self.search.clone();
                if s.pop().is_some() {
                    self.set_search(s);
                }
            }
            "ctrl+w" | "ctrl+u" => self.set_search(String::new()),
            _ => {
                if let Some(c) = typed_char(k) {
                    self.set_search(format!("{}{c}", self.search));
                }
            }
        }
    }

    fn key_settings(&mut self, k: &str) {
        match k {
            "esc" | "q" | "s" => self.focus = Focus::ChatList,
            " " | "enter" => {
                self.read_receipts = !self.read_receipts;
                let on = self.read_receipts;
                self.request(json!({"cmd": "set_read_receipts", "on": on}));
            }
            _ => {}
        }
    }

    fn key_messages(&mut self, k: &str) {
        let page = self.layout().msg_rows as isize;
        match k {
            "esc" if !self.sel_id.is_empty() => self.sel_id.clear(),
            "esc" | "q" => self.focus = Focus::ChatList,
            "tab" | "i" => self.focus = Focus::Input,
            "j" | "down" => self.move_selection(1),
            "k" | "up" => self.move_selection(-1),
            "r" | "+" => match self.selected_message().cloned() {
                None => self.flash("Select a message with k/↑ first"),
                Some(m) => {
                    self.target = Some(m);
                    self.reacting = k == "+";
                    self.focus = Focus::Input;
                }
            },
            "pgdown" | "ctrl+d" | " " => self.scroll_messages(page),
            "pgup" | "ctrl+u" => self.scroll_messages(-page),
            "g" | "home" => self.msg_scroll = Some(0),
            "G" | "end" => {
                self.msg_scroll = None;
                self.sel_id.clear();
            }
            "e" => match self.selected_message().cloned() {
                None => self.flash("Select one of your messages with k/↑ first"),
                Some(m) if !m.from_me => self.flash("You can only edit your own messages"),
                Some(m) if m.deleted || !m.image_path.is_empty() => {
                    self.flash("Only text messages can be edited")
                }
                Some(m) => {
                    self.input = m.content.chars().collect();
                    self.cursor = self.input.len();
                    self.target = Some(m);
                    self.editing = true;
                    self.focus = Focus::Input;
                }
            },
            "h" => {
                self.show_edits = !self.show_edits;
                self.flash(if self.show_edits {
                    "Showing edit history"
                } else {
                    "Edit history hidden"
                });
            }
            _ => {}
        }
    }

    fn key_input(&mut self, name: &str, k: KeyEvent) {
        let page = self.layout().msg_rows as isize;
        let cur = self.cursor;
        match name {
            // Cancel the reply, reaction or edit first.
            "esc" if self.target.is_some() => {
                if self.editing {
                    self.input.clear();
                    self.cursor = 0;
                }
                self.target = None;
                self.reacting = false;
                self.editing = false;
            }
            "esc" => self.focus = Focus::Messages,
            "tab" => self.focus = Focus::ChatList,
            "enter" => self.submit(),
            "pgup" => self.scroll_messages(-page),
            "pgdown" => self.scroll_messages(page),
            "backspace" | "ctrl+h" if cur > 0 => {
                self.input.remove(cur - 1);
                self.cursor -= 1;
            }
            "delete" if cur < self.input.len() => {
                self.input.remove(cur);
            }
            "ctrl+w" => {
                // Delete the word before the cursor.
                let mut end = cur;
                while end > 0 && self.input[end - 1] == ' ' {
                    end -= 1;
                }
                while end > 0 && self.input[end - 1] != ' ' {
                    end -= 1;
                }
                self.input.drain(end..cur);
                self.cursor = end;
            }
            "left" => self.cursor = cur.saturating_sub(1),
            "right" => self.cursor = (cur + 1).min(self.input.len()),
            "ctrl+a" | "home" => self.cursor = 0,
            "ctrl+e" | "end" => self.cursor = self.input.len(),
            "ctrl+k" => self.input.truncate(cur),
            "ctrl+u" => {
                self.input.drain(..cur);
                self.cursor = 0;
            }
            _ => {
                if let Some(c) = typed_char(k) {
                    self.insert(&c.to_string());
                }
            }
        }
    }

    fn paste(&mut self, s: &str) {
        match self.focus {
            Focus::Input => self.insert(s),
            Focus::Search => {
                let s = s.replace('\r', "").replace('\n', " ");
                self.set_search(format!("{}{s}", self.search));
            }
            _ => {}
        }
    }

    /// Inserts text at the cursor. Newlines become spaces since the input is a
    /// single line.
    fn insert(&mut self, s: &str) {
        let clean: Vec<char> = s
            .chars()
            .filter(|&c| c != '\r')
            .map(|c| if c == '\n' || c == '\t' { ' ' } else { c })
            .collect();
        let n = clean.len();
        self.input.splice(self.cursor..self.cursor, clean);
        self.cursor += n;
    }

    /// Sends what is in the input: a reaction, an edit, a file (/file <path>),
    /// or a text message, replying to the target if one is set.
    fn submit(&mut self) {
        let text: String = self.input.iter().collect();
        let trimmed = text.trim().to_string();
        let key = self.selected_key();
        if key.is_empty() || trimmed.is_empty() && !self.reacting {
            return;
        }
        let (target, reacting, editing) = (self.target.take(), self.reacting, self.editing);
        self.input.clear();
        self.cursor = 0;
        self.clear_target();

        if editing {
            let t = target.unwrap_or_default();
            if text != t.content {
                self.request(json!({"cmd": "edit", "chat": key, "msg": t.id, "text": text}));
            }
            return;
        }
        if reacting {
            let id = target.map(|t| t.id).unwrap_or_default();
            self.request(json!({"cmd": "react", "chat": key, "msg": id, "emoji": trimmed}));
            return;
        }
        self.msg_scroll = None;
        if let Some(path) = trimmed.strip_prefix("/file ") {
            self.flash("Uploading…");
            self.request(json!({"cmd": "send_file", "chat": key, "path": path}));
            return;
        }
        let reply_to = target.map(|t| t.id).unwrap_or_default();
        self.request(json!({"cmd": "send", "chat": key, "text": text, "reply_to": reply_to}));
    }
}

/// Keeps the chats whose search text contains every word of the query.
pub fn filter_chats(chats: &[Chat], query: &str) -> Vec<Chat> {
    let query = query.to_lowercase();
    let terms: Vec<&str> = query.split_whitespace().collect();
    chats
        .iter()
        .filter(|c| terms.iter().all(|t| c.search.contains(t)))
        .cloned()
        .collect()
}

/// Names a key like "q", "G", " ", "enter", "ctrl+w" or "pgdown".
fn key_name(k: KeyEvent) -> String {
    let ctrl = k.modifiers.contains(KeyModifiers::CONTROL);
    match k.code {
        KeyCode::Char(c) if ctrl => format!("ctrl+{}", c.to_ascii_lowercase()),
        KeyCode::Char(c) => c.to_string(),
        KeyCode::Enter => "enter".into(),
        KeyCode::Esc => "esc".into(),
        KeyCode::Tab => "tab".into(),
        KeyCode::Backspace => "backspace".into(),
        KeyCode::Delete => "delete".into(),
        KeyCode::Left => "left".into(),
        KeyCode::Right => "right".into(),
        KeyCode::Up => "up".into(),
        KeyCode::Down => "down".into(),
        KeyCode::Home => "home".into(),
        KeyCode::End => "end".into(),
        KeyCode::PageUp => "pgup".into(),
        KeyCode::PageDown => "pgdown".into(),
        _ => String::new(),
    }
}

/// The character a key types, if it is plain text.
fn typed_char(k: KeyEvent) -> Option<char> {
    match k.code {
        KeyCode::Char(c)
            if !k
                .modifiers
                .intersects(KeyModifiers::CONTROL | KeyModifiers::ALT) =>
        {
            Some(c)
        }
        _ => None,
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    fn chat(jid: &str, name: &str) -> Chat {
        Chat {
            jid: jid.into(),
            name: name.into(),
            search: name.to_lowercase(),
            ..Default::default()
        }
    }

    fn msg(id: &str) -> Message {
        Message {
            id: id.into(),
            content: format!("text {id}"),
            date: "Jan 2, 2026".into(),
            ..Default::default()
        }
    }

    fn app() -> App {
        let mut a = App::new(Box::new(io::sink()), Picker::halfblocks());
        (a.width, a.height) = (120, 30);
        a
    }

    fn press(a: &mut App, keys: &[KeyCode]) {
        for &k in keys {
            a.key(KeyEvent::new(k, KeyModifiers::NONE));
        }
    }

    #[test]
    fn search_filters_by_every_word() {
        let chats = [
            chat("1", "Alice Smith"),
            chat("2", "Bob"),
            chat("3", "Alice Jones"),
        ];
        let got: Vec<_> = filter_chats(&chats, "ALICE jo")
            .into_iter()
            .map(|c| c.jid)
            .collect();
        assert_eq!(got, ["3"]);
        assert_eq!(filter_chats(&chats, "  ").len(), 3);
    }

    #[test]
    fn selection_follows_chat_on_reorder() {
        let mut a = app();
        a.backend_event(Event {
            r#type: "chats".into(),
            chats: vec![chat("1", "A"), chat("2", "B")],
            ..Default::default()
        });
        press(&mut a, &[KeyCode::Down]);
        assert_eq!(a.selected_key(), "2");
        a.backend_event(Event {
            r#type: "chats".into(),
            chats: vec![chat("2", "B"), chat("1", "A")],
            ..Default::default()
        });
        assert_eq!((a.selected, a.selected_key().as_str()), (0, "2"));
    }

    #[test]
    fn message_selection_and_scroll() {
        let mut a = app();
        a.backend_event(Event {
            r#type: "chats".into(),
            chats: vec![chat("1", "A")],
            ..Default::default()
        });
        let msgs = (0..40).map(|i| msg(&i.to_string())).collect();
        a.backend_event(Event {
            r#type: "messages".into(),
            chat: "1".into(),
            messages: msgs,
            ..Default::default()
        });
        press(&mut a, &[KeyCode::Tab, KeyCode::Up]);
        assert_eq!(a.sel_id, "39");
        assert_eq!(a.msg_scroll, None, "last message is visible at the bottom");
        press(&mut a, &[KeyCode::Char('g')]);
        assert_eq!(a.msg_scroll, Some(0));
        press(&mut a, &[KeyCode::Char('G'), KeyCode::Up, KeyCode::Down]);
        assert_eq!((a.sel_id.as_str(), a.msg_scroll), ("", None));
        // r on a selected message starts a reply in the input.
        press(&mut a, &[KeyCode::Up, KeyCode::Char('r')]);
        assert_eq!(
            (a.focus, a.target.as_ref().map(|t| t.id.as_str())),
            (Focus::Input, Some("39"))
        );
    }

    /// Collects what the app writes to the backend.
    #[derive(Clone, Default)]
    struct Sent(std::rc::Rc<RefCell<Vec<u8>>>);
    impl Write for Sent {
        fn write(&mut self, b: &[u8]) -> io::Result<usize> {
            self.0.borrow_mut().extend_from_slice(b);
            Ok(b.len())
        }
        fn flush(&mut self) -> io::Result<()> {
            Ok(())
        }
    }

    #[test]
    fn edit_own_message() {
        let sent = Sent::default();
        let mut a = App::new(Box::new(sent.clone()), Picker::halfblocks());
        (a.width, a.height) = (120, 30);
        a.backend_event(Event {
            r#type: "chats".into(),
            chats: vec![chat("1", "A")],
            ..Default::default()
        });
        let theirs = msg("t");
        let mine = Message {
            from_me: true,
            ..msg("m")
        };
        a.backend_event(Event {
            r#type: "messages".into(),
            chat: "1".into(),
            messages: vec![mine, theirs],
            ..Default::default()
        });

        press(&mut a, &[KeyCode::Tab, KeyCode::Up, KeyCode::Char('e')]);
        assert!(!a.editing, "others' messages can't be edited");
        press(&mut a, &[KeyCode::Up, KeyCode::Char('e')]);
        assert_eq!(
            (
                a.focus,
                a.editing,
                a.input.iter().collect::<String>().as_str()
            ),
            (Focus::Input, true, "text m")
        );
        press(
            &mut a,
            &[KeyCode::Backspace, KeyCode::Char('M'), KeyCode::Enter],
        );
        let out = String::from_utf8(sent.0.borrow().clone()).unwrap();
        let last: serde_json::Value = serde_json::from_str(out.lines().last().unwrap()).unwrap();
        assert_eq!(
            last,
            json!({"cmd": "edit", "chat": "1", "msg": "m", "text": "text M"})
        );
        assert!(!a.editing && a.input.is_empty());
    }

    #[test]
    fn input_editing() {
        let mut a = app();
        a.focus = Focus::Input;
        a.insert("hello\nworld");
        assert_eq!(a.input.iter().collect::<String>(), "hello world");
        a.key(KeyEvent::new(KeyCode::Char('w'), KeyModifiers::CONTROL));
        assert_eq!(
            (a.input.iter().collect::<String>().as_str(), a.cursor),
            ("hello ", 6)
        );
    }
}
