package client

import (
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"

	"DevStarByte/internal/state"
	apptypes "DevStarByte/internal/types"
)

// extractMessage converts a message event into an app message. It returns nil
// if the message has no displayable content.
func extractMessage(s *state.AppState, evt *events.Message) *apptypes.Message {
	content := extractMsgContent(evt.Message)
	if content == "" {
		return nil
	}
	return &apptypes.Message{
		ID:        evt.Info.ID,
		Sender:    senderName(s, evt),
		SenderJID: evt.Info.Sender,
		Content:   content,
		Timestamp: evt.Info.Timestamp,
		FromMe:    evt.Info.IsFromMe,
	}
}

func senderName(s *state.AppState, evt *events.Message) string {
	if evt.Info.IsFromMe {
		return "You"
	}
	if name := s.ContactName(evt.Info.Sender); name != "" {
		return name
	}
	if evt.Info.PushName != "" {
		return evt.Info.PushName
	}
	return evt.Info.Sender.User
}

// unwrapMessage strips wrapper layers (device-sent, ephemeral, view-once, …).
// whatsmeow already unwraps most of them, but nested combinations exist.
func unwrapMessage(m *waE2E.Message) *waE2E.Message {
	for m != nil {
		var inner *waE2E.Message
		switch {
		case m.GetDeviceSentMessage().GetMessage() != nil:
			inner = m.GetDeviceSentMessage().GetMessage()
		case m.GetEphemeralMessage().GetMessage() != nil:
			inner = m.GetEphemeralMessage().GetMessage()
		case m.GetViewOnceMessage().GetMessage() != nil:
			inner = m.GetViewOnceMessage().GetMessage()
		case m.GetViewOnceMessageV2().GetMessage() != nil:
			inner = m.GetViewOnceMessageV2().GetMessage()
		case m.GetViewOnceMessageV2Extension().GetMessage() != nil:
			inner = m.GetViewOnceMessageV2Extension().GetMessage()
		case m.GetEditedMessage().GetMessage() != nil:
			inner = m.GetEditedMessage().GetMessage()
		case m.GetDocumentWithCaptionMessage().GetMessage() != nil:
			inner = m.GetDocumentWithCaptionMessage().GetMessage()
		default:
			return m
		}
		m = inner
	}
	return nil
}

// extractMsgContent returns a plain-text representation of any message type,
// or "" if the message should not be displayed.
func extractMsgContent(m *waE2E.Message) string {
	m = unwrapMessage(m)
	if m == nil {
		return ""
	}
	switch {
	case m.GetConversation() != "":
		return m.GetConversation()
	case m.GetExtendedTextMessage() != nil:
		return m.GetExtendedTextMessage().GetText()
	case m.GetImageMessage() != nil:
		return withCaption("[Image", m.GetImageMessage().GetCaption())
	case m.GetVideoMessage().GetGifPlayback():
		return withCaption("[GIF", m.GetVideoMessage().GetCaption())
	case m.GetVideoMessage() != nil:
		return withCaption("[Video", m.GetVideoMessage().GetCaption())
	case m.GetAudioMessage() != nil:
		return "[Voice message]"
	case m.GetDocumentMessage() != nil:
		if fn := m.GetDocumentMessage().GetFileName(); fn != "" {
			return "[File: " + fn + "]"
		}
		return withCaption("[Document", m.GetDocumentMessage().GetCaption())
	case m.GetStickerMessage() != nil:
		return "[Sticker]"
	case m.GetContactMessage() != nil:
		return "[Contact: " + m.GetContactMessage().GetDisplayName() + "]"
	case m.GetLocationMessage() != nil:
		return "[Location]"
	case m.GetLiveLocationMessage() != nil:
		return "[Live Location]"
	case m.GetListMessage() != nil:
		return "[List: " + m.GetListMessage().GetTitle() + "]"
	case m.GetPollCreationMessage() != nil:
		return "[Poll: " + m.GetPollCreationMessage().GetName() + "]"
	case m.GetPollCreationMessageV2() != nil:
		return "[Poll: " + m.GetPollCreationMessageV2().GetName() + "]"
	case m.GetPollCreationMessageV3() != nil:
		return "[Poll: " + m.GetPollCreationMessageV3().GetName() + "]"
	}
	return ""
}

// contextInfo returns the reply context of a message, if it has one.
func contextInfo(m *waE2E.Message) *waE2E.ContextInfo {
	m = unwrapMessage(m)
	for _, c := range []interface{ GetContextInfo() *waE2E.ContextInfo }{
		m.GetExtendedTextMessage(), m.GetImageMessage(), m.GetVideoMessage(),
		m.GetDocumentMessage(), m.GetAudioMessage(), m.GetStickerMessage(),
	} {
		if ci := c.GetContextInfo(); ci != nil {
			return ci
		}
	}
	return nil
}

// quoteOf returns the "Sender: text" line of the message evt replies to, or "".
func quoteOf(s *state.AppState, evt *events.Message) string {
	ci := contextInfo(evt.Message)
	text := extractMsgContent(ci.GetQuotedMessage())
	if ci.GetStanzaID() == "" || text == "" {
		return ""
	}
	return participantName(s, ci.GetParticipant(), evt) + ": " + text
}

// participantName names the sender of a quoted message.
func participantName(s *state.AppState, participant string, evt *events.Message) string {
	jid, err := types.ParseJID(participant)
	if err != nil || jid.IsEmpty() {
		return senderName(s, evt) // 1:1 chats may leave it out
	}
	if s.Client != nil && s.Client.Store != nil && s.Client.Store.ID != nil &&
		(jid.User == s.Client.Store.ID.User || jid.User == s.Client.Store.LID.User) {
		return "You"
	}
	if name := s.ContactName(jid); name != "" {
		return name
	}
	return "+" + jid.User
}

func withCaption(label, caption string) string {
	if caption != "" {
		return label + ": " + caption + "]"
	}
	return label + "]"
}

// getImageMessage returns the media inside m that shows as an image: an
// image, a sticker or a GIF. Returns nil if there is none.
func getImageMessage(m *waE2E.Message) whatsmeow.DownloadableMessage {
	m = unwrapMessage(m)
	switch {
	case m.GetImageMessage() != nil:
		return m.GetImageMessage()
	case m.GetStickerMessage() != nil:
		return m.GetStickerMessage()
	case m.GetVideoMessage().GetGifPlayback():
		return m.GetVideoMessage()
	}
	return nil
}

// preview is the chat-list summary of a message.
func preview(m apptypes.Message) string {
	if m.Deleted {
		return "[deleted]"
	}
	return m.Content
}

func timeFromUnix(ts uint64) time.Time {
	return time.Unix(int64(ts), 0)
}

func truncateLog(s string, maxLen int) string {
	r := []rune(s)
	if len(r) <= maxLen {
		return s
	}
	return string(r[:maxLen]) + "..."
}
