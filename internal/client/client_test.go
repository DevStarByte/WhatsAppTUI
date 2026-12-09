package client

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/StarGames2025/Logger"
	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waHistorySync"
	"go.mau.fi/whatsmeow/proto/waWeb"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"golang.org/x/image/webp"
	"google.golang.org/protobuf/proto"

	"DevStarByte/internal/state"
	apptypes "DevStarByte/internal/types"
)

var testLogger *Logger.Logger

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "client-test")
	if err != nil {
		panic(err)
	}
	if testLogger, err = Logger.NewLogger(Logger.ERROR, filepath.Join(dir, "test.log"), false); err != nil {
		panic(err)
	}
	os.Exit(m.Run())
}

var (
	chat  = types.NewJID("491701234567", types.DefaultUserServer)
	start = time.Date(2026, 3, 4, 12, 0, 0, 0, time.UTC)
)

func event(id string, ts time.Time, m *waE2E.Message) *events.Message {
	return &events.Message{
		Info: types.MessageInfo{
			MessageSource: types.MessageSource{Chat: chat, Sender: chat},
			ID:            id,
			PushName:      "Alice",
			Timestamp:     ts,
		},
		Message: m,
	}
}

func protocol(t waE2E.ProtocolMessage_Type, target string, edited *waE2E.Message) *waE2E.Message {
	return &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{
		Type:          t.Enum(),
		Key:           &waCommon.MessageKey{ID: proto.String(target)},
		EditedMessage: edited,
	}}
}

func TestLiveEditAndRevoke(t *testing.T) {
	s := state.New(nil, nil, testLogger)
	key := chat.String()

	handleLiveMessage(s, event("A", start, &waE2E.Message{Conversation: proto.String("hello")}))
	handleLiveMessage(s, event("E1", start.Add(time.Minute),
		protocol(waE2E.ProtocolMessage_MESSAGE_EDIT, "A", &waE2E.Message{Conversation: proto.String("hello, world")})))
	// Edits may also arrive wrapped in an EditedMessage.
	handleLiveMessage(s, event("E2", start.Add(2*time.Minute), &waE2E.Message{EditedMessage: &waE2E.FutureProofMessage{
		Message: protocol(waE2E.ProtocolMessage_MESSAGE_EDIT, "A", &waE2E.Message{
			ExtendedTextMessage: &waE2E.ExtendedTextMessage{Text: proto.String("hello, everyone")},
		}),
	}}))

	msgs := s.Messages(key)
	if len(msgs) != 1 {
		t.Fatalf("protocol messages must not show up as messages: %+v", msgs)
	}
	if msgs[0].Content != "hello, everyone" || len(msgs[0].Edits) != 2 {
		t.Fatalf("edits not applied: %+v", msgs[0])
	}

	handleLiveMessage(s, event("R", start.Add(3*time.Minute), protocol(waE2E.ProtocolMessage_REVOKE, "A", nil)))
	msgs = s.Messages(key)
	if len(msgs) != 1 || !msgs[0].Deleted || msgs[0].Content != "hello, everyone" {
		t.Fatalf("revoked message must be kept and flagged: %+v", msgs)
	}

	c, ok := s.Chat(key)
	if !ok || c.Name != "Alice" || c.Unread != 1 {
		t.Fatalf("unexpected chat entry: %+v", c)
	}
}

func TestEncryptedEdit(t *testing.T) {
	s := state.New(nil, nil, testLogger)
	orig := decryptSecret
	defer func() { decryptSecret = orig }()
	decryptSecret = func(_ *state.AppState, evt *events.Message) (*waE2E.Message, error) {
		if evt.Info.Chat != chat {
			t.Errorf("decrypted with chat %s, want the chat as received", evt.Info.Chat)
		}
		return &waE2E.Message{Conversation: proto.String("fixed typo")}, nil
	}

	handleLiveMessage(s, event("A", start, &waE2E.Message{Conversation: proto.String("fixd typo")}))
	handleLiveMessage(s, event("E", start.Add(time.Minute), &waE2E.Message{SecretEncryptedMessage: &waE2E.SecretEncryptedMessage{
		TargetMessageKey: &waCommon.MessageKey{ID: proto.String("A")},
		SecretEncType:    waE2E.SecretEncryptedMessage_MESSAGE_EDIT.Enum(),
	}}))

	msgs := s.Messages(chat.String())
	if len(msgs) != 1 || msgs[0].Content != "fixed typo" || len(msgs[0].Edits) != 1 || msgs[0].Edits[0].Content != "fixd typo" {
		t.Fatalf("encrypted edit not applied: %+v", msgs)
	}
}

func TestRevokeOfUnknownMessage(t *testing.T) {
	s := state.New(nil, nil, testLogger)
	handleLiveMessage(s, event("R", start, protocol(waE2E.ProtocolMessage_REVOKE, "missing", nil)))
	msgs := s.Messages(chat.String())
	if len(msgs) != 1 || msgs[0].ID != "missing" || !msgs[0].Deleted || msgs[0].Sender != "Alice" {
		t.Fatalf("expected a deleted placeholder: %+v", msgs)
	}
}

func TestExtractMsgContent(t *testing.T) {
	cases := []struct {
		name string
		msg  *waE2E.Message
		want string
	}{
		{"text", &waE2E.Message{Conversation: proto.String("hi")}, "hi"},
		{"ephemeral image", &waE2E.Message{EphemeralMessage: &waE2E.FutureProofMessage{
			Message: &waE2E.Message{ImageMessage: &waE2E.ImageMessage{Caption: proto.String("cat")}},
		}}, "[Image: cat]"},
		{"gif", &waE2E.Message{VideoMessage: &waE2E.VideoMessage{GifPlayback: proto.Bool(true)}}, "[GIF]"},
		{"reaction", &waE2E.Message{ReactionMessage: &waE2E.ReactionMessage{Text: proto.String("👍")}}, ""},
		{"protocol", protocol(waE2E.ProtocolMessage_REVOKE, "x", nil), ""},
		{"nil", nil, ""},
	}
	for _, tc := range cases {
		if got := extractMsgContent(tc.msg); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
}

func webMsg(id string, ts time.Time, m *waE2E.Message) *waHistorySync.HistorySyncMsg {
	return &waHistorySync.HistorySyncMsg{Message: &waWeb.WebMessageInfo{
		Key:              &waCommon.MessageKey{RemoteJID: proto.String(chat.String()), ID: proto.String(id), FromMe: proto.Bool(false)},
		MessageTimestamp: proto.Uint64(uint64(ts.Unix())),
		PushName:         proto.String("Alice"),
		Message:          m,
	}}
}

func TestHistoryNewestFirstKeepsEditsAndDeletes(t *testing.T) {
	s := state.New(nil, nil, testLogger)
	conv := &waHistorySync.Conversation{
		ID: proto.String(chat.String()),
		// Newest first, like WhatsApp sends it.
		Messages: []*waHistorySync.HistorySyncMsg{
			webMsg("R", start.Add(3*time.Minute), protocol(waE2E.ProtocolMessage_REVOKE, "B", nil)),
			webMsg("E", start.Add(2*time.Minute), protocol(waE2E.ProtocolMessage_MESSAGE_EDIT, "A", &waE2E.Message{Conversation: proto.String("edited")})),
			webMsg("B", start.Add(time.Minute), &waE2E.Message{Conversation: proto.String("to be deleted")}),
			webMsg("A", start, &waE2E.Message{Conversation: proto.String("original")}),
		},
	}
	processHistoryConversation(s, conv, nil)

	msgs := s.Messages(chat.String())
	if len(msgs) != 2 {
		t.Fatalf("expected 2 messages, got %+v", msgs)
	}
	if a := msgs[0]; a.Content != "edited" || len(a.Edits) != 1 || a.Edits[0].Content != "original" {
		t.Fatalf("edit history lost: %+v", a)
	}
	if b := msgs[1]; !b.Deleted || b.Content != "to be deleted" {
		t.Fatalf("deleted message not kept: %+v", b)
	}
}

func reaction(target, emoji string) *waE2E.Message {
	return &waE2E.Message{ReactionMessage: &waE2E.ReactionMessage{
		Key: &waCommon.MessageKey{ID: proto.String(target)}, Text: proto.String(emoji),
	}}
}

func TestReactionsAttachToTheirMessage(t *testing.T) {
	s := state.New(nil, nil, testLogger)
	handleLiveMessage(s, event("A", start, &waE2E.Message{Conversation: proto.String("hello")}))
	handleLiveMessage(s, event("R1", start.Add(time.Minute), reaction("A", "👍")))
	handleLiveMessage(s, event("R2", start.Add(2*time.Minute), reaction("unknown", "🎉")))

	msgs := s.Messages(chat.String())
	if len(msgs) != 1 || msgs[0].Reactions[chat.String()] != "👍" {
		t.Fatalf("reaction should be on message A and not a message itself: %+v", msgs)
	}
	handleLiveMessage(s, event("R3", start.Add(3*time.Minute), reaction("A", "")))
	if r := s.Messages(chat.String())[0].Reactions; len(r) != 0 {
		t.Fatalf("empty reaction should remove it: %v", r)
	}
}

func TestReplyKeepsQuote(t *testing.T) {
	s := state.New(nil, nil, testLogger)
	handleLiveMessage(s, event("B", start, &waE2E.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{
		Text: proto.String("sure"),
		ContextInfo: &waE2E.ContextInfo{
			StanzaID:      proto.String("A"),
			QuotedMessage: &waE2E.Message{Conversation: proto.String("lunch?")},
		},
	}}))
	if m := s.Messages(chat.String())[0]; m.Content != "sure" || m.Quote != "Alice: lunch?" {
		t.Fatalf("quote not kept: %+v", m)
	}
}

func TestHistoryReactions(t *testing.T) {
	s := state.New(nil, nil, testLogger)
	msg := webMsg("A", start, &waE2E.Message{Conversation: proto.String("hi")})
	msg.Message.Reactions = []*waWeb.Reaction{
		{Key: &waCommon.MessageKey{FromMe: proto.Bool(true)}, Text: proto.String("❤️")},
		{Key: &waCommon.MessageKey{RemoteJID: proto.String(chat.String())}, Text: proto.String("👍")},
	}
	processHistoryConversation(s, &waHistorySync.Conversation{
		ID: proto.String(chat.String()), Messages: []*waHistorySync.HistorySyncMsg{msg},
	}, nil)
	r := s.Messages(chat.String())[0].Reactions
	if r["me"] != "❤️" || r[chat.String()] != "👍" {
		t.Fatalf("history reactions lost: %v", r)
	}
}

func init() { notifySend = "" } // no real desktop notifications from tests

func TestFirstWebPFrameDecodes(t *testing.T) {
	// Animated WebPs made by ffmpeg: lossy with alpha (ALPH+VP8), lossless (VP8L), lossy (VP8).
	for _, name := range []string{"anim_alpha.webp", "anim_ll.webp", "anim_lossy.webp"} {
		data, err := os.ReadFile(filepath.Join("testdata", name))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := webp.Decode(bytes.NewReader(data)); err == nil {
			t.Fatalf("%s: animated WebP decoded without firstWebPFrame, fixture is wrong", name)
		}
		img, err := webp.Decode(bytes.NewReader(firstWebPFrame(data)))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if b := img.Bounds(); b.Dx() != 16 || b.Dy() != 16 {
			t.Errorf("%s: size %v, want 16x16", name, b.Size())
		}
	}
	if firstWebPFrame([]byte("not a webp")) != nil {
		t.Error("non-WebP input gave a frame")
	}
}

func TestSendEditRefusesWhatWhatsAppRejects(t *testing.T) {
	s := state.New(nil, nil, testLogger)
	for name, m := range map[string]apptypes.Message{
		"not mine": {ID: "A", Timestamp: time.Now()},
		"too old":  {ID: "B", FromMe: true, Timestamp: time.Now().Add(-time.Hour)},
		"image":    {ID: "C", FromMe: true, Timestamp: time.Now(), ImagePath: "x.jpg"},
		"deleted":  {ID: "D", FromMe: true, Timestamp: time.Now(), Deleted: true},
	} {
		if err := SendEdit(s, chat, m, "new"); err == nil {
			t.Errorf("%s: edit was not refused", name)
		}
	}
}
