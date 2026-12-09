// Package ipc serves the app state to TUI frontends as JSON lines over a
// connection (a Unix socket): a frontend writes one request per line and
// reads events. Any number of frontends can be connected, or none.
// Values are sent ready to show (display names, formatted times), so the
// frontend holds no WhatsApp logic.
package ipc

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"
	"sync"
	"time"

	watypes "go.mau.fi/whatsmeow/types"

	"DevStarByte/internal/client"
	"DevStarByte/internal/state"
	apptypes "DevStarByte/internal/types"
)

// Request is one command from the frontend.
type Request struct {
	Cmd     string `json:"cmd"` // chats, messages, mark_read, send, react, edit, send_file, set_read_receipts, shutdown
	Chat    string `json:"chat,omitempty"`
	Text    string `json:"text,omitempty"`
	ReplyTo string `json:"reply_to,omitempty"` // message ID (send)
	Msg     string `json:"msg,omitempty"`      // message ID (react, edit)
	Emoji   string `json:"emoji,omitempty"`
	Path    string `json:"path,omitempty"`
	On      bool   `json:"on,omitempty"`
}

// Event is one line to the frontend. Type is update (state changed:
// ask for chats and messages again), history (a history sync batch was
// processed), chats, messages, status or error.
type Event struct {
	Type         string    `json:"type"`
	Chats        []Chat    `json:"chats,omitempty"`
	Connected    bool      `json:"connected,omitempty"`
	LoggedOut    bool      `json:"logged_out,omitempty"`
	ReadReceipts bool      `json:"read_receipts,omitempty"`
	QR           string    `json:"qr,omitempty"` // QR code to scan, while pairing
	Chat         string    `json:"chat,omitempty"`
	Messages     []Message `json:"messages,omitempty"`
	Text         string    `json:"text,omitempty"`
}

// Chat is a chat list entry.
type Chat struct {
	JID     string `json:"jid"`
	Name    string `json:"name"`   // display name
	Search  string `json:"search"` // lower-case text the search matches against
	Time    string `json:"time"`   // last activity, "" if unknown
	Unread  int    `json:"unread"`
	IsGroup bool   `json:"group"`
	Pinned  bool   `json:"pinned"`
}

// Message is a chat message.
type Message struct {
	ID          string    `json:"id"`
	Sender      string    `json:"sender"`
	FromMe      bool      `json:"from_me"`
	Content     string    `json:"content"`
	Time        string    `json:"time"` // 15:04
	Date        string    `json:"date"` // Jan 2, 2006
	ImagePath   string    `json:"image_path,omitempty"`
	Deleted     bool      `json:"deleted,omitempty"`
	Placeholder bool      `json:"placeholder,omitempty"`
	Edits       []Version `json:"edits,omitempty"`
	Quote       string    `json:"quote,omitempty"`
	Reactions   string    `json:"reactions,omitempty"` // "👍 2  ❤️"
}

// Version is an earlier version of an edited message.
type Version struct {
	Content string `json:"content"`
	Time    string `json:"time"`
}

// Server serves one AppState to all connected frontends.
type Server struct {
	s        *state.AppState
	mu       sync.Mutex
	clients  map[*func(Event)]struct{}
	joined   chan struct{} // signalled when a frontend connects
	shutdown chan struct{}
	stopOnce sync.Once
}

func NewServer(s *state.AppState) *Server {
	return &Server{s: s, clients: map[*func(Event)]struct{}{}, joined: make(chan struct{}, 1), shutdown: make(chan struct{})}
}

// Run forwards state changes to every connected frontend. It never returns.
func (srv *Server) Run() {
	for {
		select {
		case <-srv.s.UpdateCh:
			srv.broadcast(Event{Type: "update"})
		case <-srv.s.HistoryCh:
			srv.broadcast(Event{Type: "history"})
		}
	}
}

func (srv *Server) broadcast(e Event) {
	srv.mu.Lock()
	defer srv.mu.Unlock()
	for emit := range srv.clients {
		(*emit)(e)
	}
}

// WaitClient blocks until at least one frontend is connected.
func (srv *Server) WaitClient() {
	for {
		srv.mu.Lock()
		n := len(srv.clients)
		srv.mu.Unlock()
		if n > 0 {
			return
		}
		<-srv.joined
	}
}

// Shutdown is closed when a frontend asked the backend to stop.
func (srv *Server) Shutdown() <-chan struct{} {
	return srv.shutdown
}

// Serve answers one frontend's requests until it disconnects.
func (srv *Server) Serve(in io.Reader, out io.Writer) error {
	var mu sync.Mutex
	enc := json.NewEncoder(out)
	emit := func(e Event) {
		mu.Lock()
		defer mu.Unlock()
		enc.Encode(e) // a write error means the frontend is gone; the read loop ends then too
	}
	srv.mu.Lock()
	srv.clients[&emit] = struct{}{}
	srv.mu.Unlock()
	defer func() {
		srv.mu.Lock()
		delete(srv.clients, &emit)
		srv.mu.Unlock()
	}()
	select {
	case srv.joined <- struct{}{}:
	default:
	}

	sc := bufio.NewScanner(in)
	sc.Buffer(make([]byte, 64<<10), 16<<20)
	for sc.Scan() {
		var req Request
		if err := json.Unmarshal(sc.Bytes(), &req); err != nil {
			emit(Event{Type: "error", Text: "bad request: " + err.Error()})
			continue
		}
		if req.Cmd == "shutdown" {
			srv.stopOnce.Do(func() { close(srv.shutdown) })
			continue
		}
		handle(srv.s, req, emit)
	}
	return sc.Err()
}

func handle(s *state.AppState, req Request, emit func(Event)) {
	// Sending blocks on the network: run it in the background and report back.
	report := func(ok string, f func() error) {
		go func() {
			if err := f(); err != nil {
				emit(Event{Type: "error", Text: "Error: " + err.Error()})
				return
			}
			emit(Event{Type: "status", Text: ok})
		}()
	}
	jid, _ := watypes.ParseJID(req.Chat)

	switch req.Cmd {
	case "chats":
		emit(Event{Type: "chats", Chats: chats(s), Connected: s.Connected(), LoggedOut: s.LoggedOut(), ReadReceipts: s.ReadReceipts(), QR: s.QR()})
	case "messages":
		c, _ := s.Chat(req.Chat)
		emit(Event{Type: "messages", Chat: req.Chat, Messages: messages(s, req.Chat, c.IsGroup)})
	case "mark_read":
		client.SendReadReceipts(s, jid, s.MarkRead(req.Chat))
	case "set_read_receipts":
		s.SetReadReceipts(req.On)
	case "send":
		var replyTo *apptypes.Message
		if req.ReplyTo != "" {
			replyTo = find(s, req.Chat, req.ReplyTo)
		}
		report("Sent ✓", func() error { return client.SendMessage(s, jid, req.Text, replyTo) })
	case "react":
		target := find(s, req.Chat, req.Msg)
		if target == nil {
			emit(Event{Type: "error", Text: "Error: message not found"})
			return
		}
		report("Reacted ✓", func() error { return client.SendReaction(s, jid, *target, req.Emoji) })
	case "edit":
		target := find(s, req.Chat, req.Msg)
		if target == nil {
			emit(Event{Type: "error", Text: "Error: message not found"})
			return
		}
		report("Edited ✓", func() error { return client.SendEdit(s, jid, *target, req.Text) })
	case "send_file":
		report("Sent ✓", func() error { return client.SendFile(s, jid, req.Path) })
	default:
		emit(Event{Type: "error", Text: "unknown command " + req.Cmd})
	}
}

func find(s *state.AppState, chat, id string) *apptypes.Message {
	for _, m := range s.Messages(chat) {
		if m.ID == id {
			return &m
		}
	}
	return nil
}

func chats(s *state.AppState) []Chat {
	list := s.ChatList()
	out := make([]Chat, len(list))
	for i, c := range list {
		name := displayName(c)
		out[i] = Chat{
			JID:     c.JID.String(),
			Name:    name,
			Search:  strings.ToLower(name + " " + c.Name + " " + c.JID.User),
			Time:    chatTime(c.LastTime, time.Now()),
			Unread:  c.Unread,
			IsGroup: c.IsGroup,
			Pinned:  c.Pinned(),
		}
	}
	return out
}

func messages(s *state.AppState, chat string, group bool) []Message {
	msgs := s.Messages(chat)
	out := make([]Message, len(msgs))
	for i, m := range msgs {
		sender := m.Sender
		if group && !m.FromMe {
			if name := s.ContactName(m.SenderJID); name != "" {
				sender = name
			}
		}
		edits := make([]Version, len(m.Edits))
		for j, v := range m.Edits {
			edits[j] = Version{Content: v.Content, Time: versionTime(v.Timestamp, m.Timestamp)}
		}
		out[i] = Message{
			ID:          m.ID,
			Sender:      sender,
			FromMe:      m.FromMe,
			Content:     m.Content,
			Time:        m.Timestamp.Format("15:04"),
			Date:        m.Timestamp.Format("Jan 2, 2006"),
			ImagePath:   m.ImagePath,
			Deleted:     m.Deleted,
			Placeholder: m.IsPlaceholder(),
			Edits:       edits,
			Quote:       m.Quote,
			Reactions:   reactionLine(m.Reactions),
		}
	}
	return out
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
	case c.JID.Server == watypes.HiddenUserServer:
		return "Unknown contact"
	case c.JID.User != "":
		return "+" + c.JID.User
	}
	return c.Name
}

// chatTime is the time for today's chats, the weekday within a week and the
// date otherwise.
func chatTime(t, now time.Time) string {
	switch {
	case t.IsZero():
		return ""
	case t.Format("2006-01-02") == now.Format("2006-01-02"):
		return t.Format("15:04")
	case now.Sub(t) < 6*24*time.Hour:
		return t.Format("Mon")
	case t.Year() == now.Year():
		return t.Format("Jan 2")
	}
	return t.Format("02.01.06")
}

// versionTime shows only the time if the version is from the same day as the
// original message, otherwise also the date.
func versionTime(t, original time.Time) string {
	if t.Format("2006-01-02") == original.Format("2006-01-02") {
		return t.Format("15:04")
	}
	return t.Format("Jan 2, 15:04")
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
