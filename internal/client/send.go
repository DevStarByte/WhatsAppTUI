package client

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"

	"DevStarByte/internal/state"
	apptypes "DevStarByte/internal/types"
)

// maxFileSize is the largest file /file sends; WhatsApp's limit is higher, but
// the whole file is held in memory while it is encrypted and uploaded.
const maxFileSize = 100 << 20

// SendMessage sends a text message to a WhatsApp JID and stores it locally.
// If replyTo is set, the message quotes it.
func SendMessage(s *state.AppState, jid types.JID, text string, replyTo *apptypes.Message) error {
	s.Logger.Debug("Sending message to " + jid.String() + ": " + truncateLog(text, 80))
	out := &waE2E.Message{Conversation: &text}
	quote := ""
	if replyTo != nil {
		out = &waE2E.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{
			Text: &text,
			ContextInfo: &waE2E.ContextInfo{
				StanzaID:      proto.String(replyTo.ID),
				Participant:   proto.String(senderOf(s, jid, *replyTo).String()),
				QuotedMessage: &waE2E.Message{Conversation: proto.String(replyTo.Content)},
			},
		}}
		quote = QuoteLine(s, *replyTo)
	}
	return send(s, jid, out, apptypes.Message{Content: text, Quote: quote})
}

// SendReaction reacts to a message; an empty emoji removes the reaction.
func SendReaction(s *state.AppState, chat types.JID, target apptypes.Message, emoji string) error {
	sender := target.SenderJID
	if target.FromMe {
		sender = types.EmptyJID // whatsmeow then marks the key as our own
	} else if sender.IsEmpty() {
		sender = chat
	}
	if _, err := s.Client.SendMessage(context.Background(), chat, s.Client.BuildReaction(chat, sender, target.ID, emoji)); err != nil {
		s.Logger.Error("Failed to send reaction to " + chat.String() + ": " + err.Error())
		return err
	}
	s.SetReaction(chat.String(), target.ID, "me", emoji)
	s.Notify()
	return nil
}

// SendFile uploads a file and sends it: JPEG and PNG as an image, anything
// else as a document.
func SendFile(s *state.AppState, jid types.JID, path string) error {
	path = expandHome(strings.Trim(strings.TrimSpace(path), `"'`))
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if info.IsDir() || info.Size() > maxFileSize {
		return fmt.Errorf("%s: not a file or larger than %d MB", filepath.Base(path), maxFileSize>>20)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	mime := http.DetectContentType(data)
	isImage := mime == "image/jpeg" || mime == "image/png"
	kind := whatsmeow.MediaDocument
	if isImage {
		kind = whatsmeow.MediaImage
	}
	s.Logger.Info(fmt.Sprintf("Uploading %s (%s, %d bytes) to %s", filepath.Base(path), mime, len(data), jid))
	up, err := s.Client.Upload(context.Background(), data, kind)
	if err != nil {
		s.Logger.Error("Upload failed: " + err.Error())
		return err
	}

	var out *waE2E.Message
	local := apptypes.Message{}
	if isImage {
		out = &waE2E.Message{ImageMessage: &waE2E.ImageMessage{
			URL: &up.URL, DirectPath: &up.DirectPath, MediaKey: up.MediaKey, Mimetype: &mime,
			FileEncSHA256: up.FileEncSHA256, FileSHA256: up.FileSHA256, FileLength: &up.FileLength,
		}}
		local.Content = "[Image]"
		local.ImagePath = cacheImage(s, data, up.FileSHA256)
	} else {
		name := filepath.Base(path)
		out = &waE2E.Message{DocumentMessage: &waE2E.DocumentMessage{
			URL: &up.URL, DirectPath: &up.DirectPath, MediaKey: up.MediaKey, Mimetype: &mime,
			FileEncSHA256: up.FileEncSHA256, FileSHA256: up.FileSHA256, FileLength: &up.FileLength,
			FileName: &name, Title: &name,
		}}
		local.Content = "[File: " + name + "]"
	}
	return send(s, jid, out, local)
}

// maxEditAge is how long after sending WhatsApp accepts an edit.
const maxEditAge = 15 * time.Minute

// SendEdit replaces the text of one of our own messages.
func SendEdit(s *state.AppState, chat types.JID, target apptypes.Message, text string) error {
	switch {
	case !target.FromMe:
		return errors.New("you can only edit your own messages")
	case target.Deleted:
		return errors.New("deleted messages can't be edited")
	case target.ImagePath != "":
		return errors.New("only text messages can be edited")
	case time.Since(target.Timestamp) > maxEditAge:
		return errors.New("messages can only be edited for 15 minutes after sending")
	}
	edit := s.Client.BuildEdit(chat, target.ID, &waE2E.Message{Conversation: &text})
	if _, err := s.Client.SendMessage(context.Background(), chat, edit); err != nil {
		s.Logger.Error("Failed to edit message in " + chat.String() + ": " + err.Error())
		return err
	}
	s.EditMessage(chat.String(), target.ID, text, time.Now())
	s.Notify()
	return nil
}

// QuoteLine is how a quoted message is shown above a reply: "Sender: text".
func QuoteLine(s *state.AppState, m apptypes.Message) string {
	name := m.Sender
	if m.FromMe {
		name = "You"
	} else if contact := s.ContactName(m.SenderJID); contact != "" {
		name = contact
	}
	return name + ": " + m.Content
}

// send sends out and stores local (content, quote and image) as our own message.
func send(s *state.AppState, jid types.JID, out *waE2E.Message, local apptypes.Message) error {
	resp, err := s.Client.SendMessage(context.Background(), jid, out)
	if err != nil {
		s.Logger.Error("Failed to send message to " + jid.String() + ": " + err.Error())
		return err
	}
	s.Logger.Info("Message sent successfully, ID: " + resp.ID)

	local.ID = resp.ID
	local.Sender = "You"
	local.Timestamp = resp.Timestamp
	local.FromMe = true
	if s.Client.Store.ID != nil {
		local.SenderJID = s.Client.Store.ID.ToNonAD()
	}
	s.AddMessage(jid.String(), local)
	s.UpdateChat(state.ChatUpdate{JID: jid, LastMsg: local.Content, LastTime: resp.Timestamp})
	s.Notify()
	return nil
}

// senderOf is who wrote m, as WhatsApp's reply context expects it.
func senderOf(s *state.AppState, chat types.JID, m apptypes.Message) types.JID {
	switch {
	case m.FromMe && s.Client.Store.ID != nil:
		return s.Client.Store.ID.ToNonAD()
	case !m.SenderJID.IsEmpty():
		return m.SenderJID.ToNonAD()
	}
	return chat
}

func expandHome(path string) string {
	if rest, ok := strings.CutPrefix(path, "~/"); ok {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, rest)
		}
	}
	return path
}
