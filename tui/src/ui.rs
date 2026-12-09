//! Rendering: the WhatsApp dark theme in three panels.

use std::time::Duration;

use ratatui::Frame;
use ratatui::layout::{Constraint, Layout as Split, Rect, Size};
use ratatui::style::{Color, Style};
use ratatui::text::{Line, Span};
use ratatui::widgets::{Block, BorderType, Paragraph};
use ratatui_image::{Image, Resize};
use unicode_width::UnicodeWidthStr;

use crate::app::{App, Chat, Focus, Message};

// ── Colours ───────────────────────────────────────────────────────────────────

const fn rgb(hex: u32) -> Color {
    Color::Rgb((hex >> 16) as u8, (hex >> 8) as u8, hex as u8)
}

const GREEN: Color = rgb(0x25D366);
const BORDER: Color = rgb(0x2A3942);
const TEXT: Color = rgb(0xE9EDEF);
const MUTED: Color = rgb(0x8696A0);
const MY_BG: Color = rgb(0x005C4B);
const THEIR_BG: Color = rgb(0x202C33);
const HEADER_BG: Color = rgb(0x202C33);
const UNREAD: Color = rgb(0x00A884);
const DELETED: Color = rgb(0xF15C6D);
const SEL_BG: Color = rgb(0x2A3942);
const DATE_BG: Color = rgb(0x182229);

/// Group members' names are tinted, like WhatsApp does.
const SENDER_COLORS: [Color; 8] = [
    rgb(0x53BDEB),
    rgb(0xFF8F6B),
    rgb(0xA5B337),
    rgb(0xE26AB6),
    rgb(0xFFD279),
    rgb(0x7F66FF),
    rgb(0x25D366),
    rgb(0xFC9775),
];

fn muted() -> Style {
    Style::new().fg(MUTED)
}
fn hint() -> Style {
    Style::new().fg(MUTED).italic()
}
fn accent() -> Style {
    Style::new().fg(GREEN)
}
fn title() -> Style {
    Style::new().fg(GREEN).bold()
}
fn divider() -> Style {
    Style::new().fg(BORDER)
}

// ── Layout ────────────────────────────────────────────────────────────────────

pub fn draw(f: &mut Frame, app: &App) {
    let area = f.area();
    if area.width < 40 || area.height < 10 {
        let msg = format!(
            "Terminal too small ({}x{}). Please resize.",
            area.width, area.height
        );
        f.render_widget(Paragraph::new(msg), area);
        return;
    }
    if !app.qr.is_empty() {
        let mut lines = vec![
            Line::styled("Link this device", title()),
            Line::raw(""),
            Line::raw("On your phone open WhatsApp → Linked Devices → Link a Device and scan:"),
            Line::raw(""),
        ];
        lines.extend(app.qr.lines().map(|l| Line::raw(l.to_string())));
        lines.push(Line::styled("q to quit", hint()));
        f.render_widget(Paragraph::new(lines).centered(), area);
        return;
    }
    let l = app.layout();
    let [header, main, input, status] = Split::vertical([
        Constraint::Length(1),
        Constraint::Min(0),
        Constraint::Length(3),
        Constraint::Length(1),
    ])
    .areas(area);
    let [chat_area, msg_area] = Split::horizontal([
        Constraint::Length(l.chat_inner as u16 + 2),
        Constraint::Min(0),
    ])
    .areas(main);

    f.render_widget(
        Paragraph::new(header_line(app, area.width as usize)),
        header,
    );

    let chat_inner = panel(
        f,
        chat_area,
        matches!(app.focus, Focus::ChatList | Focus::Search),
    );
    f.render_widget(
        Paragraph::new(chat_list(app, l.chat_inner, l.chat_rows)),
        chat_inner,
    );

    let msg_inner = panel(
        f,
        msg_area,
        matches!(app.focus, Focus::Messages | Focus::Settings),
    );
    if app.focus == Focus::Settings {
        f.render_widget(Paragraph::new(settings(app, l.msg_inner)), msg_inner);
    } else {
        let (lines, images) = messages(app, l.msg_inner, l.msg_rows);
        f.render_widget(Paragraph::new(lines), msg_inner);
        // Below the pane's title and divider.
        let origin = Rect {
            y: msg_inner.y + 2,
            height: msg_inner.height.saturating_sub(2),
            ..msg_inner
        };
        for (row, img) in images {
            let rect = Rect::new(
                origin.x + img.col as u16,
                origin.y + row as u16,
                img.cols,
                img.rows,
            )
            .intersection(origin);
            render_image(f, app, &img.path, img.cols, img.rows, rect);
        }
    }

    let input_inner = panel(f, input, app.focus == Focus::Input);
    f.render_widget(
        Paragraph::new(input_line(app, area.width as usize)),
        input_inner,
    );
    f.render_widget(Paragraph::new(status_line(app)), status);
}

/// Draws a rounded panel border, green when focused, and returns the inside.
fn panel(f: &mut Frame, area: Rect, active: bool) -> Rect {
    let block = Block::bordered()
        .border_type(BorderType::Rounded)
        .border_style(Style::new().fg(if active { GREEN } else { BORDER }));
    let inner = block.inner(area);
    f.render_widget(block, area);
    inner
}

/// "key desc · key desc"
fn key_hints(pairs: &[&str]) -> Vec<Span<'static>> {
    let mut out = vec![];
    for (i, p) in pairs.chunks(2).enumerate() {
        if i > 0 {
            out.push(Span::styled(" · ", divider()));
        }
        out.push(Span::styled(p[0].to_string(), Style::new().fg(TEXT).bold()));
        out.push(Span::styled(format!(" {}", p[1]), muted()));
    }
    out
}

/// App name on the left, connection on the right.
fn header_line(app: &App, w: usize) -> Line<'static> {
    let bg = Style::new().bg(HEADER_BG);
    let (right, color) = match () {
        _ if app.logged_out => ("● logged out: restart to link again ", DELETED),
        _ if !app.connected => ("● offline ", DELETED),
        _ => ("● online ", GREEN),
    };
    let left = " ◉ WhatsApp";
    let gap = w.saturating_sub(width(left) + width(right));
    Line::from(vec![
        Span::styled(left, bg.fg(GREEN).bold()),
        Span::styled(" ".repeat(gap), bg),
        Span::styled(right, bg.fg(color)),
    ])
}

// ── Chat list ─────────────────────────────────────────────────────────────────

fn chat_list(app: &App, w: usize, rows: usize) -> Vec<Line<'static>> {
    let mut lines = vec![chat_title(app, w), Line::styled("─".repeat(w), divider())];
    let end = (app.chat_scroll + rows).min(app.chats.len());
    for i in app.chat_scroll..end {
        lines.push(chat_row(&app.chats[i], w, i == app.selected));
    }
    if app.chats.is_empty() {
        let text = if app.search.is_empty() {
            "No chats yet – waiting for messages…"
        } else {
            "No chat matches."
        };
        lines.push(Line::styled(text, hint()));
    }
    lines
}

/// The search bar while searching or filtering, the panel title otherwise.
fn chat_title(app: &App, w: usize) -> Line<'static> {
    if app.focus != Focus::Search && app.search.is_empty() {
        return Line::from(vec![
            Span::styled("Chats", title()),
            Span::styled("  / to search", muted()),
        ]);
    }
    let count = format!(" {}", app.chats.len());
    let mut spans = vec![
        Span::styled("/ ", title()),
        Span::raw(truncate(
            &app.search,
            w.saturating_sub(4 + width(&count)).max(1),
        )),
    ];
    if app.focus == Focus::Search {
        spans.push(Span::styled(" ", Style::new().reversed()));
    }
    spans.push(Span::styled(count, muted()));
    Line::from(spans)
}

/// One chat list line: "▌ 📌 Name    3  15:04".
fn chat_row(c: &Chat, w: usize, selected: bool) -> Line<'static> {
    let bg = if selected { SEL_BG } else { Color::Reset };
    let fill = Style::new().bg(bg);
    let mut right = vec![];
    if c.unread > 0 {
        right.push(Span::styled(
            format!(" {} ", c.unread),
            Style::new().fg(rgb(0x111B21)).bg(UNREAD).bold(),
        ));
        right.push(Span::styled(" ", fill));
    }
    right.push(Span::styled(c.time.clone(), fill.fg(MUTED)));
    right.push(Span::styled(" ", fill));
    let right_w: usize = right.iter().map(|s| s.width()).sum();

    let pin = if c.pinned { "📌 " } else { "" };
    let label = truncate(
        &format!("{pin}{}", c.name),
        w.saturating_sub(3 + right_w).max(1),
    );
    let gap = w.saturating_sub(2 + width(&label) + right_w).max(1);
    let name = if selected {
        fill.fg(TEXT).bold()
    } else {
        fill.fg(TEXT)
    };
    let bar = if selected {
        Span::styled("▌", fill.fg(GREEN))
    } else {
        Span::raw(" ")
    };
    let mut spans = vec![
        bar,
        Span::styled(" ", fill),
        Span::styled(label, name),
        Span::styled(" ".repeat(gap), fill),
    ];
    spans.extend(right);
    Line::from(spans)
}

// ── Messages ──────────────────────────────────────────────────────────────────

/// Where an image sits in the message lines.
pub struct ImagePlacement {
    pub line: usize,
    pub col: usize,
    pub cols: u16,
    pub rows: u16,
    pub path: String,
}

/// The message pane, and the fully visible images with their row in it.
fn messages(
    app: &App,
    w: usize,
    rows: usize,
) -> (Vec<Line<'static>>, Vec<(usize, ImagePlacement)>) {
    let title_text = match app.selected_chat() {
        None => "Select a chat".to_string(),
        Some(c) if c.group => format!("{} (group)", c.name),
        Some(c) => c.name.clone(),
    };
    let mut out = vec![
        Line::styled(truncate(&title_text, w), title()),
        Line::styled("─".repeat(w), divider()),
    ];
    if app.selected_chat().is_none() {
        out.push(Line::styled(
            "Use ↑/↓ to navigate the list, Enter or Tab to open a chat.",
            hint(),
        ));
        return (out, vec![]);
    }
    let (lines, images, _) = app.message_lines(w);
    if lines.is_empty() {
        out.push(Line::styled(
            "No messages yet. Type below and press Enter.",
            hint(),
        ));
        return (out, vec![]);
    }

    let total = lines.len();
    let max_off = total.saturating_sub(rows);
    let off = app.msg_scroll.map_or(max_off, |s| s.min(max_off));
    let mut end = (off + rows).min(total);
    out.extend(lines.into_iter().skip(off).take(end - off));
    // Show that there is more below when scrolled up.
    if off < max_off {
        out.pop();
        out.push(Line::styled(
            format!("  ↓ {} more lines (G to jump to bottom)", max_off - off),
            hint(),
        ));
        end -= 1;
    }
    // Images can't be cut off: partly visible ones keep their placeholder.
    let visible = images
        .into_iter()
        .filter(|i| i.line >= off && i.line + i.rows as usize <= end)
        .map(|i| (i.line - off, i))
        .collect();
    (out, visible)
}

fn settings(app: &App, w: usize) -> Vec<Line<'static>> {
    let mark = if app.read_receipts { "[x]" } else { "[ ]" };
    vec![
        Line::styled("Settings", title()),
        Line::styled("─".repeat(w), divider()),
        Line::from(vec![
            Span::styled("▶ ", title()),
            Span::styled(
                format!("{mark} Send read receipts"),
                Style::new().fg(TEXT).bold(),
            ),
        ]),
        Line::styled(
            "    When off, people don't see blue ticks when you read their messages.",
            hint(),
        ),
    ]
}

impl App {
    /// Renders all messages of the selected chat into lines. starts[i] is the
    /// first line of message i.
    pub fn message_lines(&self, w: usize) -> (Vec<Line<'static>>, Vec<ImagePlacement>, Vec<usize>) {
        let (mut lines, mut images, mut starts) = (vec![], vec![], vec![]);
        let mut last_date = "";
        for m in &self.messages {
            // Date separator whenever the day changes.
            if m.date != last_date {
                last_date = &m.date;
                let label = format!(" {} ", m.date);
                let side = "─".repeat((w.saturating_sub(width(&label)) / 2).saturating_sub(1));
                lines.push(Line::from(vec![
                    Span::styled(side.clone(), divider()),
                    Span::raw(" "),
                    Span::styled(label, Style::new().fg(MUTED).bg(DATE_BG).bold()),
                    Span::raw(" "),
                    Span::styled(side, divider()),
                ]));
                lines.push(Line::default());
            }
            starts.push(lines.len());
            let (msg_lines, img) = self.format_msg(m, w);
            if let Some(mut img) = img {
                img.line += lines.len();
                images.push(img);
            }
            lines.extend(msg_lines);
            lines.push(Line::default());
        }
        (lines, images, starts)
    }

    /// Renders one message, and where its image is within the lines.
    fn format_msg(&self, m: &Message, w: usize) -> (Vec<Line<'static>>, Option<ImagePlacement>) {
        let text_w = w.saturating_sub(6).max(1);
        let group = self.selected_chat().is_some_and(|c| c.group);

        // Meta line: sender (only in groups: in a 1:1 chat the title says who), time, tags.
        let mut meta = vec![];
        if m.id == self.sel_id {
            meta.push(Span::styled("▶ ", title()));
        }
        if m.from_me {
            meta.push(Span::styled("You  ", muted()));
        } else if group {
            meta.push(Span::styled(
                m.sender.clone(),
                Style::new().fg(sender_color(&m.sender)).bold(),
            ));
            meta.push(Span::raw("  "));
        }
        meta.push(Span::styled(m.time.clone(), muted()));
        if !m.edits.is_empty() {
            meta.push(Span::styled(" · edited", muted()));
            if !self.show_edits {
                meta.push(Span::styled(
                    format!(" ({}, h to show)", m.edits.len()),
                    muted(),
                ));
            }
        }
        if m.deleted {
            meta.push(Span::styled(" · deleted", Style::new().fg(DELETED).bold()));
        }

        let mut lines = vec![Line::from(meta)];
        if !m.quote.is_empty() {
            lines.push(Line::styled(
                format!("▎ {}", truncate(&m.quote, text_w.saturating_sub(2))),
                hint(),
            ));
        }
        // Earlier versions of an edited message, oldest first.
        if self.show_edits && !m.edits.is_empty() {
            for v in &m.edits {
                lines.push(Line::styled(format!("✎ {}", v.time), hint()));
                for l in block_wrap(&v.content, text_w) {
                    lines.push(Line::styled(format!(" {l} "), muted().crossed_out()));
                }
            }
            lines.push(Line::styled("✎ current", hint()));
        }

        // The image sits above its caption and is aligned like the rest of the bubble.
        let mut img = None;
        if !m.image_path.is_empty() {
            // At most 2/3 of the pane high, so the whole image fits on screen.
            if let Some((cols, rows)) =
                self.image_cells(&m.image_path, text_w, self.layout().msg_rows * 2 / 3)
            {
                img = Some(ImagePlacement {
                    line: lines.len(),
                    col: 0,
                    cols,
                    rows,
                    path: m.image_path.clone(),
                });
                for r in 0..rows {
                    let label = if r == 0 {
                        truncate("🖼 image", cols as usize)
                    } else {
                        String::new()
                    };
                    let pad = (cols as usize).saturating_sub(width(&label));
                    lines.push(Line::styled(format!("{label}{}", " ".repeat(pad)), hint()));
                }
            }
        }

        let mut bubble = Style::new()
            .fg(TEXT)
            .bg(if m.from_me { MY_BG } else { THEIR_BG });
        let mut content = m.content.as_str();
        if m.deleted {
            bubble = bubble.fg(DELETED);
            if m.placeholder {
                bubble = bubble.italic();
                content = "⊘ This message was deleted";
            }
        }
        if !content.is_empty() {
            for l in block_wrap(content, text_w) {
                lines.push(Line::styled(format!(" {l} "), bubble));
            }
        }
        if !m.reactions.is_empty() {
            lines.push(Line::styled(m.reactions.clone(), muted()));
        }

        if m.from_me {
            // Right-align own messages.
            for l in &mut lines {
                let pad = w.saturating_sub(l.width() + 1);
                l.spans.insert(0, Span::raw(" ".repeat(pad)));
            }
            if let Some(i) = img.as_mut() {
                i.col = lines[i.line].width() - i.cols as usize;
            }
        }
        (lines, img)
    }

    /// The size in cells to show an image at: as wide as allowed, but at most
    /// max_rows and 3/8 of the width high, keeping the aspect ratio.
    fn image_cells(&self, path: &str, max_cols: usize, max_rows: usize) -> Option<(u16, u16)> {
        let dims = *self
            .image_dims
            .borrow_mut()
            .entry(path.to_string())
            .or_insert_with(|| image::image_dimensions(path).ok());
        let fs = self.picker.font_size();
        Some(fit_cells(
            dims?,
            max_cols,
            max_rows,
            fs.width as usize,
            fs.height as usize,
        ))
    }
}

fn fit_cells(
    (iw, ih): (u32, u32),
    max_cols: usize,
    max_rows: usize,
    cw: usize,
    ch: usize,
) -> (u16, u16) {
    let (iw, ih) = (iw as usize, ih as usize);
    let (cw, ch) = if cw == 0 || ch == 0 { (1, 2) } else { (cw, ch) };
    let max_cols = max_cols.max(1);
    if iw == 0 || ih == 0 {
        return (max_cols as u16, 1);
    }
    let mut cols = max_cols;
    let mut rows = ((ih * cols * cw + iw * ch / 2) / (iw * ch)).max(1);
    let max_rows = max_rows.min(max_cols * 3 / 8).max(1);
    if rows > max_rows {
        rows = max_rows;
        cols = max_cols.min(((iw * rows * ch + ih * cw / 2) / (ih * cw)).max(1));
    }
    (cols as u16, rows as u16)
}

/// Draws an image, encoding it for the terminal on first use.
fn render_image(f: &mut Frame, app: &App, path: &str, cols: u16, rows: u16, rect: Rect) {
    let mut cache = app.image_cache.borrow_mut();
    let proto = cache
        .entry((path.to_string(), cols, rows))
        .or_insert_with(|| {
            let img = image::open(path).ok()?;
            app.picker
                .new_protocol(img, Size::new(cols, rows), Resize::Fit(None))
                .ok()
        });
    if let Some(p) = proto {
        f.render_widget(Image::new(p), rect);
    }
}

fn sender_color(name: &str) -> Color {
    // FNV-1a: a stable colour per sender.
    let h = name
        .bytes()
        .fold(2166136261u32, |h, b| (h ^ b as u32).wrapping_mul(16777619));
    SENDER_COLORS[h as usize % SENDER_COLORS.len()]
}

// ── Input and status bars ─────────────────────────────────────────────────────

fn input_line(app: &App, total_w: usize) -> Line<'static> {
    let active = app.focus == Focus::Input;
    let mut hints = key_hints(&["Enter", "send", "Esc", "back", "Tab", "switch"]);
    let mut prefix = vec![];
    if let Some(t) = &app.target {
        let label = match () {
            _ if app.editing => "✎ Edit ",
            _ if app.reacting => "React to ",
            _ => "↩ ",
        };
        hints = match () {
            _ if app.editing => key_hints(&["Enter", "save", "Esc", "cancel"]),
            _ if app.reacting => key_hints(&["Enter", "react (empty removes)", "Esc", "cancel"]),
            _ => key_hints(&["Enter", "send", "Esc", "cancel"]),
        };
        prefix.push(Span::styled(
            format!(
                "{label}{} ",
                truncate(&t.quote_line(), (total_w / 4).max(10))
            ),
            hint(),
        ));
    }
    hints.push(Span::raw(" "));
    prefix.push(Span::styled("❯ ", title()));
    let used: usize = hints.iter().chain(&prefix).map(|s| s.width()).sum();
    // Space for the typed text inside the border.
    let inner_w = total_w.saturating_sub(used + 2).max(1);

    let mut spans = prefix;
    let shown_w: usize;
    if active {
        // Scroll the visible window so the cursor is always visible.
        let start = app.cursor.saturating_sub(inner_w / 2);
        let end = app.input.len().min(start + inner_w.saturating_sub(1));
        let sub = &app.input[start..end.max(start)];
        let at = app.cursor - start;
        let before: String = sub[..at.min(sub.len())].iter().collect();
        let under = sub.get(at).map_or(" ".to_string(), |c| c.to_string());
        let after: String = sub
            .get(at + 1..)
            .map_or(String::new(), |s| s.iter().collect());
        shown_w = width(&before) + width(&under) + width(&after);
        spans.extend([
            Span::raw(before),
            Span::styled(under, Style::new().reversed()),
            Span::raw(after),
        ]);
    } else if app.input.is_empty() {
        let text = truncate("Type a message, or /file <path> to send a file…", inner_w);
        shown_w = width(&text);
        spans.push(Span::styled(text, hint()));
    } else {
        let text = truncate(&app.input.iter().collect::<String>(), inner_w);
        shown_w = width(&text);
        spans.push(Span::raw(text));
    }
    spans.push(Span::raw(" ".repeat(inner_w.saturating_sub(shown_w))));
    spans.extend(hints);
    Line::from(spans)
}

fn status_line(app: &App) -> Line<'static> {
    let mut spans = vec![match () {
        _ if app.sync_done() => Span::styled(" ✓ synced", accent()),
        _ if app.sync_count > 0 => Span::styled(format!(" syncing… {}", app.sync_count), muted()),
        _ => Span::styled(" syncing…", muted()),
    }];
    if app
        .status_time
        .is_some_and(|t| t.elapsed() < Duration::from_secs(4))
    {
        spans.push(Span::styled(
            format!("  {}", app.status),
            Style::new().fg(TEXT),
        ));
    }
    spans.push(Span::raw("   "));
    spans.extend(key_hints(match app.focus {
        Focus::Messages => &[
            "j/k", "select", "r", "reply", "+", "react", "e", "edit", "h", "history", "g/G",
            "top/end", "Esc", "back",
        ],
        Focus::Settings => &["Space", "toggle", "Esc", "back"],
        Focus::Search => &[
            "type", "filter", "↑/↓", "select", "Enter", "open", "Tab", "keep", "Esc", "clear",
        ],
        _ => &[
            "j/k", "move", "/", "search", "g/G", "top/end", "s", "settings", "i", "type", "q",
            "quit",
        ],
    }));
    Line::from(spans).style(muted())
}

// ── Text ──────────────────────────────────────────────────────────────────────

fn width(s: &str) -> usize {
    UnicodeWidthStr::width(s)
}

/// Cuts s to max_w display columns, ending in "…" if it was cut.
fn truncate(s: &str, max_w: usize) -> String {
    if width(s) <= max_w {
        return s.to_string();
    }
    if max_w <= 1 {
        return "…".into();
    }
    let mut out = String::new();
    for c in s.chars() {
        if width(&out) + c.to_string().width() + 1 > max_w {
            break;
        }
        out.push(c);
    }
    out + "…"
}

/// Splits text into lines of at most w display columns, breaking at spaces
/// where possible and at embedded newlines.
fn word_wrap(text: &str, w: usize) -> Vec<String> {
    let mut out = vec![];
    for para in text.split('\n') {
        let mut r: Vec<char> = para.chars().collect();
        if r.is_empty() {
            out.push(String::new());
        }
        while !r.is_empty() {
            let s: String = r.iter().collect();
            if width(&s) <= w {
                out.push(s);
                break;
            }
            // The longest prefix that fits, at least one character.
            let (mut cut, mut cw) = (0, 0);
            while cut < r.len() && cw + r[cut].to_string().width() <= w {
                cw += r[cut].to_string().width();
                cut += 1;
            }
            let cut = match r[..cut.max(1)].iter().rposition(|&c| c == ' ') {
                _ if r.get(cut) == Some(&' ') => cut, // breaks right at a space
                Some(sp) if sp > 0 => sp + 1,
                _ => cut.max(1),
            };
            out.push(r[..cut].iter().collect::<String>().trim_end().to_string());
            r.drain(..cut);
            while r.first() == Some(&' ') {
                r.remove(0);
            }
        }
    }
    out
}

/// Word-wraps and pads all lines to the longest, so a message renders as a
/// solid bubble instead of ragged strips.
fn block_wrap(text: &str, w: usize) -> Vec<String> {
    let lines = word_wrap(text, w);
    let longest = lines.iter().map(|l| width(l)).max().unwrap_or(0);
    lines
        .into_iter()
        .map(|l| format!("{l}{}", " ".repeat(longest - width(&l))))
        .collect()
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn wrap_and_truncate() {
        assert_eq!(word_wrap("hello big world", 9), ["hello big", "world"]);
        assert_eq!(word_wrap("abcdefghij", 4), ["abcd", "efgh", "ij"]);
        assert_eq!(word_wrap("a\n\nb", 4), ["a", "", "b"]);
        assert_eq!(block_wrap("ab cd", 3), ["ab", "cd"]);
        assert_eq!(block_wrap("abc d", 3), ["abc", "d  "]);
        assert_eq!(truncate("hello", 4), "hel…");
        assert_eq!(truncate("hi", 4), "hi");
        assert_eq!(truncate("日本語", 4), "日…");
    }

    #[test]
    fn image_fits_width_and_height() {
        // Wide image: full width, 3/8 cap not reached.
        assert_eq!(fit_cells((800, 200), 80, 100, 10, 20), (80, 10));
        // Tall image: capped at 3/8 of the width, narrower to keep the ratio.
        assert_eq!(fit_cells((200, 800), 80, 100, 10, 20), (15, 30));
    }
}

#[cfg(test)]
mod render_tests {
    use crate::app::{App, Chat, Event, Message};
    use ratatui::{Terminal, backend::TestBackend};
    use ratatui_image::picker::Picker;

    #[test]
    fn draws_chats_and_messages() {
        let mut app = App::new(Box::new(std::io::sink()), Picker::halfblocks());
        (app.width, app.height) = (100, 20);
        app.handle(crate::app::AppEvent::Backend(Event {
            r#type: "chats".into(),
            connected: true,
            chats: vec![Chat {
                jid: "1".into(),
                name: "Alice".into(),
                unread: 3,
                time: "09:00".into(),
                ..Default::default()
            }],
            ..Default::default()
        }));
        let msg = |id: &str, from_me, content: &str| Message {
            id: id.into(),
            from_me,
            content: content.into(),
            time: "09:00".into(),
            date: "May 6, 2026".into(),
            ..Default::default()
        };
        app.handle(crate::app::AppEvent::Backend(Event {
            r#type: "messages".into(),
            chat: "1".into(),
            messages: vec![
                msg("a", false, "hi there"),
                Message {
                    deleted: true,
                    placeholder: true,
                    ..msg("b", false, "")
                },
                msg("c", true, "mine"),
            ],
            ..Default::default()
        }));
        let mut term = Terminal::new(TestBackend::new(100, 20)).unwrap();
        term.draw(|f| super::draw(f, &app)).unwrap();
        let screen: String = term
            .backend()
            .buffer()
            .content()
            .iter()
            .map(|c| c.symbol())
            .collect::<Vec<_>>()
            .chunks(100)
            .map(|r| r.concat() + "\n")
            .collect();
        for want in [
            "◉ WhatsApp",
            "● online",
            "Alice",
            " 3 ",
            "hi there",
            "This message was deleted",
            "May 6, 2026",
        ] {
            assert!(screen.contains(want), "missing {want:?} in\n{screen}");
        }
        // Own messages are right-aligned: "mine" ends one column before the pane's border.
        let row = screen.lines().find(|l| l.contains("mine")).unwrap();
        assert!(row.trim_end().ends_with("mine  │"), "{row:?}");
    }
}
