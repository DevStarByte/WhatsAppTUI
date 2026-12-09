package ipc

import (
	"bufio"
	"encoding/json"
	"io"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/StarGames2025/Logger"
	"go.mau.fi/whatsmeow/types"

	"DevStarByte/internal/state"
	apptypes "DevStarByte/internal/types"
)

func TestServe(t *testing.T) {
	logger, err := Logger.NewLogger(Logger.ERROR, filepath.Join(t.TempDir(), "test.log"), false)
	if err != nil {
		t.Fatal(err)
	}
	s := state.New(nil, nil, logger)
	jid := types.NewJID("491701234567", types.DefaultUserServer)
	t0 := time.Date(2026, 5, 6, 9, 0, 0, 0, time.Local)
	s.UpdateChat(state.ChatUpdate{JID: jid, Name: "Alice", LastTime: t0, Unread: 2})
	s.AddMessage(jid.String(), apptypes.Message{ID: "m1", Sender: "Alice", Content: "hi", Timestamp: t0,
		Reactions: map[string]string{"a": "👍", "b": "👍", "c": "❤️"}})

	srv := NewServer(s)
	go srv.Run()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	go srv.Serve(inR, outW)
	events := bufio.NewScanner(outR)
	next := func(want string) Event {
		t.Helper()
		for events.Scan() {
			var e Event
			if err := json.Unmarshal(events.Bytes(), &e); err != nil {
				t.Fatal(err)
			}
			if e.Type == want {
				return e
			}
		}
		t.Fatalf("no %s event", want)
		return Event{}
	}
	send := func(r Request) {
		b, _ := json.Marshal(r)
		inW.Write(append(b, '\n'))
	}

	send(Request{Cmd: "chats"})
	e := next("chats")
	if len(e.Chats) != 1 || e.Chats[0].Name != "Alice" || e.Chats[0].Unread != 2 || e.Chats[0].JID != jid.String() {
		t.Fatalf("chats = %+v", e.Chats)
	}

	send(Request{Cmd: "messages", Chat: jid.String()})
	e = next("messages")
	if len(e.Messages) != 1 || e.Messages[0].Content != "hi" || e.Messages[0].Time != "09:00" || e.Messages[0].Reactions != "👍 2  ❤️" {
		t.Fatalf("messages = %+v", e.Messages)
	}

	send(Request{Cmd: "mark_read", Chat: jid.String()})
	send(Request{Cmd: "chats"})
	if e = next("chats"); e.Chats[0].Unread != 0 {
		t.Fatalf("unread after mark_read = %d", e.Chats[0].Unread)
	}

	send(Request{Cmd: "react", Chat: jid.String(), Msg: "missing"})
	next("error")

	// State changes reach every connected frontend.
	in2R, in2W := io.Pipe()
	out2R, out2W := io.Pipe()
	go srv.Serve(in2R, out2W)
	srv.WaitClient()
	in2W.Write([]byte(`{"cmd":"chats"}` + "\n"))
	second := bufio.NewScanner(out2R)
	second.Scan() // the chats answer: the second frontend is registered
	// Read concurrently: pipes are unbuffered and broadcast writes to the frontends one by one.
	got := make(chan string, 1)
	go func() { second.Scan(); got <- second.Text() }()
	s.SetQR("QR")
	next("update")
	if text := <-got; !strings.Contains(text, `"update"`) {
		t.Fatalf("second frontend got %q, want an update", text)
	}
	send(Request{Cmd: "chats"})
	if e = next("chats"); e.QR != "QR" {
		t.Fatalf("qr = %q", e.QR)
	}

	send(Request{Cmd: "shutdown"})
	select {
	case <-srv.Shutdown():
	case <-time.After(time.Second):
		t.Fatal("no shutdown")
	}
	inW.Close()
	in2W.Close()
}

func TestDisplayName(t *testing.T) {
	cases := []struct {
		jid, name, want string
	}{
		{"491701234567@s.whatsapp.net", "Ruth", "Ruth"},
		{"491701234567@s.whatsapp.net", "491701234567", "+491701234567"},
		{"164810914304158@lid", "164810914304158", "Unknown contact"},
		{"4915227678271-1377032213@g.us", "4915227678271-1377032213", "Unnamed group"},
	}
	for _, tc := range cases {
		jid, _ := types.ParseJID(tc.jid)
		c := apptypes.ChatItem{JID: jid, Name: tc.name, IsGroup: jid.Server == types.GroupServer}
		if got := displayName(c); got != tc.want {
			t.Errorf("displayName(%s, %q) = %q, want %q", tc.jid, tc.name, got, tc.want)
		}
	}
}
