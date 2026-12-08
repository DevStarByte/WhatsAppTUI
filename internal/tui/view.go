package tui

import (
	"fmt"
	"hash/fnv"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"github.com/charmbracelet/lipgloss"
	"go.mau.fi/whatsmeow/types"

	"DevStarByte/internal/client"
	"DevStarByte/internal/state"
	apptypes "DevStarByte/internal/types"
)

// ── Layout ────────────────────────────────────────────────────────────────────

// layout holds the panel dimensions derived from the terminal size. It is the
// single source of truth for rendering and scrolling.
//
//	header:    1 line  (no border)
//	mainRow:   innerH + 2 lines (border)
//	inputBar:  1 + 2 = 3 lines (border)
//	statusBar: 1 line  (no border)
//	total = innerH + 7
type layout struct {
	innerH    int // inner height of the chat and message panels
	chatInner int // inner width of the chat list
	msgInner  int // inner width of the message panel
	chatRows  int // visible chat list rows (minus title + divider)
	msgRows   int // visible message lines (minus title + divider)
}

func (m Model) layout() layout {
	l := layout{innerH: max(3, m.height-7), chatInner: 28}
	// (chatInner+2) + (msgInner+2) = width
	l.msgInner = max(10, m.width-l.chatInner-4)
	l.chatRows = max(1, l.innerH-2)
	l.msgRows = max(1, l.innerH-2)
	return l
}

// ── View ──────────────────────────────────────────────────────────────────────

func (m Model) View() string {
	if m.width < 40 || m.height < 10 {
		return fmt.Sprintf("Terminal too small (%dx%d). Please resize.\n", m.width, m.height)
	}
	l := m.layout()

	header := m.renderHeader()

	chatBorder := sIdle
	if m.focus == focusChatList || m.focus == focusSearch {
		chatBorder = sActive
	}
	chatBox := chatBorder.Width(l.chatInner).MaxWidth(l.chatInner + 2).Height(l.innerH).
		Render(m.renderChatList(l))

	msgBorder := sIdle
	if m.focus == focusMessages || m.focus == focusSettings {
		msgBorder = sActive
	}
	msgContent, sixels := m.renderMessages(l)
	if m.focus == focusSettings {
		msgContent, sixels = m.renderSettings(l), nil
	}
	msgBox := msgBorder.Width(l.msgInner).MaxWidth(l.msgInner + 2).Height(l.innerH).
		Render(msgContent)

	view := lipgloss.JoinVertical(lipgloss.Left,
		header,
		lipgloss.JoinHorizontal(lipgloss.Top, chatBox, msgBox),
		m.renderInput(m.width),
		m.renderStatus(),
	)
	if m.cellW == 0 {
		return view
	}
	// Message pane origin on screen (1-based): below the header, the border
	// and the pane's title and divider; right of the chat list and border.
	top := lipgloss.Height(header) + 4
	left := l.chatInner + 4
	return withSixels(view, sixels, top, left)
}

// renderHeader is the top bar: app name on the left, connection on the right.
// Every piece carries the bar's background, as inner resets would clear it.
func (m Model) renderHeader() string {
	left := sHeader.Foreground(clrGreen).Bold(true).Render(" ◉ WhatsApp")
	right := sHeader.Foreground(clrGreen).Render("● online ")
	switch {
	case m.state.LoggedOut():
		right = sHeader.Foreground(clrDeleted).Render("● logged out: restart to link again ")
	case !m.state.Connected():
		right = sHeader.Foreground(clrDeleted).Render("● offline ")
	}
	gap := max(0, m.width-lipgloss.Width(left)-lipgloss.Width(right))
	return left + sHeader.Render(strings.Repeat(" ", gap)) + right
}

// keyHints renders key/description pairs as "key desc · key desc".
func keyHints(pairs ...string) string {
	var parts []string
	for i := 0; i+1 < len(pairs); i += 2 {
		parts = append(parts, sKey.Render(pairs[i])+" "+sTime.Render(pairs[i+1]))
	}
	return strings.Join(parts, sDivider.Render(" · "))
}

// sixelOverlay is a sixel image at a row and column of the message pane.
type sixelOverlay struct {
	row, col int
	sixel    string
}

// frame alternates every render, see withSixels.
var frame atomic.Uint64

// withSixels draws the sixel images on top of the rendered view. Bubbletea
// only rewrites lines that changed, and rewriting a line erases the image
// parts in it, so every line is made to differ from the last frame (by an
// invisible, alternating reset code) and all images are drawn again after
// the text. That also clears images that scrolled away.
func withSixels(view string, sixels []sixelOverlay, top, left int) string {
	reset := "\x1b[m"
	if frame.Add(1)%2 == 0 {
		reset = "\x1b[0m"
	}
	lines := strings.Split(view, "\n")
	for i := range lines {
		lines[i] = reset + lines[i]
	}
	// Drawn at the start of the last line, which bubbletea writes last: save
	// the cursor, draw each image at its position, restore the cursor.
	var sb strings.Builder
	for _, o := range sixels {
		fmt.Fprintf(&sb, "\x1b7\x1b[%d;%dH%s\x1b8", top+o.row, left+o.col, o.sixel)
	}
	lines[len(lines)-1] = sb.String() + lines[len(lines)-1]
	return strings.Join(lines, "\n")
}

// ── Chat list rendering ───────────────────────────────────────────────────────

func (m Model) renderChatList(l layout) string {
	w := l.chatInner
	lines := []string{
		m.renderChatTitle(w),
		sDivider.Render(strings.Repeat("─", w)),
	}

	end := min(m.chatScroll+l.chatRows, len(m.chats))
	for i := m.chatScroll; i < end; i++ {
		lines = append(lines, renderChatRow(m.chats[i], w, i == m.selectedChat))
	}

	switch {
	case len(m.chats) > 0:
	case m.search != "":
		lines = append(lines, sMuted.Render("No chat matches."))
	default:
		lines = append(lines, sMuted.Render("No chats yet – waiting for messages…"))
	}

	return clampContent(strings.Join(lines, "\n"), w)
}

// renderChatRow is one chat list line: "▌ 📌 Name    3  15:04". Each piece
// carries the row background, as inner resets would clear it.
func renderChatRow(c apptypes.ChatItem, w int, selected bool) string {
	var bg lipgloss.TerminalColor = lipgloss.NoColor{}
	bar, name := " ", lipgloss.NewStyle().Foreground(clrText)
	if selected {
		bg, bar = clrSelBg, sAccent.Background(clrSelBg).Render("▌")
		name = name.Bold(true)
	}
	fill := lipgloss.NewStyle().Background(bg)
	name = name.Background(bg)

	right := ""
	if c.Unread > 0 {
		right = sUnread.Render(fmt.Sprintf(" %d ", c.Unread)) + fill.Render(" ")
	}
	if !c.LastTime.IsZero() {
		right += sTime.Background(bg).Render(chatTime(c.LastTime))
	}
	pin := ""
	if c.Pinned() {
		pin = "📌 "
	}
	right += fill.Render(" ")
	label := truncateStr(pin+displayName(c), max(1, w-3-lipgloss.Width(right)))
	gap := max(1, w-2-lipgloss.Width(label)-lipgloss.Width(right))
	return bar + fill.Render(" ") + name.Render(label) + fill.Render(strings.Repeat(" ", gap)) + right
}

// chatTime is the time for today's chats, the weekday within a week and the
// date otherwise.
func chatTime(t time.Time) string {
	now := time.Now()
	switch {
	case t.Format("2006-01-02") == now.Format("2006-01-02"):
		return t.Format("15:04")
	case now.Sub(t) < 6*24*time.Hour:
		return t.Format("Mon")
	case t.Year() == now.Year():
		return t.Format("Jan 2")
	}
	return t.Format("02.01.06")
}

// renderChatTitle shows the search bar while searching or filtering, and the
// panel title otherwise.
func (m Model) renderChatTitle(w int) string {
	if m.focus != focusSearch && m.search == "" {
		return sAccent.Bold(true).Render("Chats") + sTime.Render("  / to search")
	}
	count := sTime.Render(fmt.Sprintf(" %d", len(m.chats)))
	query := truncateStr(m.search, max(1, w-4-lipgloss.Width(count)))
	if m.focus == focusSearch {
		query += lipgloss.NewStyle().Reverse(true).Render(" ")
	}
	return sAccent.Bold(true).Render("/ ") + query + count
}

// displayName is the name shown for a chat. Chats without a known name show
// their phone number, or a label if not even that is known (LIDs are
// anonymous IDs, not phone numbers).
func displayName(c apptypes.ChatItem) string {
	switch {
	case state.HasRealName(c):
		return c.Name
	case c.IsGroup:
		return "Unnamed group"
	case c.JID.Server == types.HiddenUserServer:
		return "Unknown contact"
	case c.JID.User != "":
		return "+" + c.JID.User
	}
	return c.Name
}

// ── Message panel rendering ───────────────────────────────────────────────────

// renderMessages renders the message pane and returns the sixel images of
// the fully visible image messages, positioned relative to the first message
// line of the pane.
func (m Model) renderMessages(l layout) (string, []sixelOverlay) {
	w := l.msgInner
	key := m.selectedKey()
	title := "Select a chat"
	if key != "" {
		c := m.chats[m.selectedChat]
		title = displayName(c)
		if c.IsGroup {
			title += " (group)"
		}
	}
	header := []string{
		sAccent.Bold(true).Render(truncateStr(title, w)),
		sDivider.Render(strings.Repeat("─", w)),
	}

	if key == "" {
		hint := sMuted.Render("Use ↑/↓ to navigate the list, Enter or Tab to open a chat.")
		return strings.Join(append(header, hint), "\n"), nil
	}

	msgLines, images, _ := m.messageLines(key, w)
	total := len(msgLines)
	if total == 0 {
		hint := sMuted.Render("No messages yet. Type below and press Enter.")
		return strings.Join(append(header, hint), "\n"), nil
	}

	maxOffset := max(0, total-l.msgRows)
	offset := maxOffset // msgScroll < 0: stick to the bottom
	if m.msgScroll >= 0 {
		offset = min(m.msgScroll, maxOffset)
	}
	visible := msgLines[offset:min(offset+l.msgRows, total)]

	// Show that there is more below when scrolled up.
	end := offset + len(visible)
	if offset < maxOffset && len(visible) > 0 {
		visible[len(visible)-1] = sMuted.Render(fmt.Sprintf("  ↓ %d more lines (G to jump to bottom)", maxOffset-offset))
		end--
	}

	// Sixels can't be cut off, so partly visible images keep their text rendering.
	var sixels []sixelOverlay
	for _, img := range images {
		if img.line >= offset && img.line+len(img.blk.lines) <= end {
			sixels = append(sixels, sixelOverlay{row: img.line - offset, col: img.col, sixel: img.blk.sixel})
		}
	}

	return clampContent(strings.Join(append(header, visible...), "\n"), w), sixels
}

// renderSettings is the settings screen, shown in the message panel.
func (m Model) renderSettings(l layout) string {
	w := l.msgInner
	box := "[ ]"
	if m.state.ReadReceipts() {
		box = "[x]"
	}
	lines := []string{
		sAccent.Bold(true).Render("Settings"),
		sDivider.Render(strings.Repeat("─", w)),
		sAccent.Bold(true).Render("▶ ") + sKey.Render(box+" Send read receipts"),
		sMuted.Render("    When off, people don't see blue ticks when you read their messages."),
	}
	return clampContent(strings.Join(lines, "\n"), w)
}

// imagePlacement is where an image with a sixel rendering sits in the
// message lines.
type imagePlacement struct {
	line, col int
	blk       imageBlock
}

// messageLines renders all messages of a chat into terminal lines. starts[i]
// is the first line of message i.
func (m Model) messageLines(key string, w int) (lines []string, images []imagePlacement, starts []int) {
	var lastDate string
	for _, msg := range m.state.Messages(key) {
		// Date separator whenever the day changes.
		if dateStr := msg.Timestamp.Format("Jan 2, 2006"); dateStr != lastDate {
			lastDate = dateStr
			label := sDateBadge.Render(" " + dateStr + " ")
			side := max(0, (w-lipgloss.Width(label))/2-1)
			rule := sDivider.Render(strings.Repeat("─", side))
			lines = append(lines, rule+" "+label+" "+rule, "")
		}
		starts = append(starts, len(lines))
		msgLines, img := m.formatMsg(msg, w)
		if img != nil {
			img.line += len(lines)
			images = append(images, *img)
		}
		lines = append(lines, msgLines...)
		lines = append(lines, "")
	}
	return lines, images, starts
}

// maxMsgScroll returns the largest scroll offset for the selected chat.
func (m Model) maxMsgScroll() int {
	key := m.selectedKey()
	if key == "" {
		return 0
	}
	l := m.layout()
	lines, _, _ := m.messageLines(key, l.msgInner)
	return max(0, len(lines)-l.msgRows)
}

// formatMsg renders one message. If it has an image with a sixel rendering,
// it also returns where that image is within the returned lines.
func (m Model) formatMsg(msg apptypes.Message, w int) ([]string, *imagePlacement) {
	textW := max(1, w-6)

	// Meta line: sender, time and state tags.
	// Sender names only in groups: in a 1:1 chat the title already says who.
	var meta string
	switch {
	case msg.FromMe:
		meta = sTime.Render("You") + "  "
	case m.selectedKey() != "" && m.chats[m.selectedChat].IsGroup:
		sender := msg.Sender
		if name := m.state.ContactName(msg.SenderJID); name != "" {
			sender = name
		}
		meta = senderStyle(sender).Render(sender) + "  "
	}
	meta += sTime.Render(msg.Timestamp.Format("15:04"))
	if len(msg.Edits) > 0 {
		meta += sTime.Render(" · edited")
		if !m.showEdits {
			meta += sTime.Render(fmt.Sprintf(" (%d, e to show)", len(msg.Edits)))
		}
	}
	if msg.Deleted {
		meta += sDeletedTag.Render(" · deleted")
	}
	if msg.ID == m.selID {
		meta = sAccent.Bold(true).Render("▶ ") + meta
	}

	var body []string
	if msg.Quote != "" {
		body = append(body, sQuote.Render("▎ "+truncateStr(msg.Quote, textW-2)))
	}

	// Previous versions of an edited message, oldest first.
	if m.showEdits {
		for _, v := range msg.Edits {
			body = append(body, sEditLabel.Render("✎ "+formatVersionTime(v.Timestamp, msg.Timestamp)))
			for _, l := range blockWrap(v.Content, textW) {
				body = append(body, sEditOld.Render(l))
			}
		}
		if len(msg.Edits) > 0 {
			body = append(body, sEditLabel.Render("✎ current"))
		}
	}

	bubble := sTheirMsg
	if msg.FromMe {
		bubble = sMyMsg
	}
	content := msg.Content
	if msg.Deleted {
		bubble = bubble.Foreground(clrDeleted)
		if msg.IsPlaceholder() {
			bubble = bubble.Italic(true)
			content = "⊘ This message was deleted"
		}
	}
	// Image sits above its caption and is aligned like the rest of the bubble.
	var img *imagePlacement
	if msg.ImagePath != "" {
		// At most 2/3 of the pane high, so the whole image (and its sixel) fits on screen.
		blk := renderImageBlock(msg.ImagePath, textW, m.layout().msgRows*2/3, m.cellW, m.cellH)
		if blk.sixel != "" {
			img = &imagePlacement{line: 1 + len(body), blk: blk} // +1: meta line
		}
		body = append(body, blk.lines...)
	}
	if content != "" {
		for _, l := range blockWrap(content, textW) {
			body = append(body, bubble.Render(l))
		}
	}

	if r := reactionLine(msg.Reactions); r != "" {
		body = append(body, sTime.Render(r))
	}

	lines := []string{meta}
	lines = append(lines, body...)
	if msg.FromMe {
		// Right-align own messages.
		for i, line := range lines {
			lines[i] = strings.Repeat(" ", max(0, w-lipgloss.Width(line)-1)) + line
		}
	} else {
		for i, line := range lines {
			lines[i] = clampWidth(line, w)
		}
	}
	if img != nil {
		// Aligned image lines end at the line's width.
		img.col = lipgloss.Width(lines[img.line]) - img.blk.cols
	}
	return lines, img
}

// blockWrap word-wraps text and pads all lines to the longest one, so a
// message renders as a solid bubble instead of ragged strips.
func blockWrap(text string, w int) []string {
	lines := wordWrap(text, w)
	longest := 0
	for _, l := range lines {
		longest = max(longest, lipgloss.Width(l))
	}
	for i, l := range lines {
		lines[i] = l + strings.Repeat(" ", longest-lipgloss.Width(l))
	}
	return lines
}

// reactionLine summarises reactions as "👍 2  ❤️", most used first.
func reactionLine(reactions map[string]string) string {
	counts := map[string]int{}
	for _, e := range reactions {
		counts[e]++
	}
	emojis := make([]string, 0, len(counts))
	for e := range counts {
		emojis = append(emojis, e)
	}
	sort.Slice(emojis, func(a, b int) bool {
		if counts[emojis[a]] != counts[emojis[b]] {
			return counts[emojis[a]] > counts[emojis[b]]
		}
		return emojis[a] < emojis[b]
	})
	parts := make([]string, len(emojis))
	for i, e := range emojis {
		parts[i] = e
		if counts[e] > 1 {
			parts[i] += fmt.Sprintf(" %d", counts[e])
		}
	}
	return strings.Join(parts, "  ")
}

// senderStyle gives each sender a stable colour.
func senderStyle(name string) lipgloss.Style {
	h := fnv.New32a()
	h.Write([]byte(name))
	return sSender.Foreground(senderColors[h.Sum32()%uint32(len(senderColors))])
}

// formatVersionTime shows only the time if the version is from the same day
// as the original message, otherwise also the date.
func formatVersionTime(t, original time.Time) string {
	if t.Format("2006-01-02") == original.Format("2006-01-02") {
		return t.Format("15:04")
	}
	return t.Format("Jan 2, 15:04")
}

// ── Input bar rendering ───────────────────────────────────────────────────────

func (m Model) renderInput(totalW int) string {
	active := m.focus == focusInput
	r := []rune(m.inputText)
	hint := keyHints("Enter", "send", "Esc", "back", "Tab", "switch") + " "
	prefix := sAccent.Bold(true).Render("❯ ")
	if m.target != nil {
		label := "↩ "
		hint = keyHints("Enter", "send", "Esc", "cancel") + " "
		if m.reacting {
			label = "React to "
			hint = keyHints("Enter", "react (empty removes)", "Esc", "cancel") + " "
		}
		prefix = sQuote.Render(label+truncateStr(client.QuoteLine(*m.target), max(10, totalW/4))) + " " + prefix
	}

	// Space for the typed text (inside the border, minus prefix and hint).
	innerW := max(1, totalW-lipgloss.Width(hint)-lipgloss.Width(prefix)-2)

	var display string
	switch {
	case active:
		// Scroll the visible window so the cursor is always visible.
		startR := max(0, m.inputCursor-innerW/2)
		endR := min(len(r), startR+innerW-1)
		sub := r[startR:endR]
		curIdx := m.inputCursor - startR
		cursor := lipgloss.NewStyle().Reverse(true)
		if curIdx < len(sub) {
			display = string(sub[:curIdx]) + cursor.Render(string(sub[curIdx])) + string(sub[curIdx+1:])
		} else {
			display = string(sub) + cursor.Render(" ")
		}
	case m.inputText == "":
		display = sMuted.Render("Type a message, or /file <path> to send a file…")
	default:
		display = truncateStr(m.inputText, innerW)
	}

	content := prefix + lipgloss.NewStyle().Width(innerW).MaxHeight(1).Render(display) + hint

	border := sIdle
	if active {
		border = sActive
	}
	return border.Width(totalW - 2).Height(1).Render(content)
}

// ── Status bar rendering ──────────────────────────────────────────────────────

func (m Model) renderStatus() string {
	var syncStatus string
	switch {
	case m.syncDone:
		syncStatus = sAccent.Render(" ✓ synced")
	case m.syncCount > 0:
		syncStatus = sTime.Render(fmt.Sprintf(" syncing… %d", m.syncCount))
	default:
		syncStatus = sTime.Render(" syncing…")
	}

	flash := ""
	if m.statusMsg != "" && time.Since(m.statusTime) < 4*time.Second {
		flash = "  " + lipgloss.NewStyle().Foreground(clrText).Render(m.statusMsg)
	}
	keys := keyHints("j/k", "move", "/", "search", "g/G", "top/end", "s", "settings", "i", "type", "q", "quit")
	switch m.focus {
	case focusMessages:
		keys = keyHints("j/k", "select", "r", "reply", "+", "react", "e", "edits", "g/G", "top/end", "Esc", "back")
	case focusSettings:
		keys = keyHints("Space", "toggle", "Esc", "back")
	case focusSearch:
		keys = keyHints("type", "filter", "↑/↓", "select", "Enter", "open", "Tab", "keep", "Esc", "clear")
	}
	return sStatus.Width(m.width).MaxHeight(1).Render(syncStatus + flash + "   " + keys)
}
