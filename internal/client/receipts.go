package client

import (
	"context"
	"time"

	"go.mau.fi/whatsmeow/types"

	"DevStarByte/internal/state"
)

// SendReadReceipts tells the senders that the last n incoming messages of a
// chat were read (blue ticks), unless read receipts are turned off. It runs
// in the background.
func SendReadReceipts(s *state.AppState, chat types.JID, n int) {
	if n <= 0 || s.Client == nil || !s.ReadReceipts() {
		return
	}
	// WhatsApp takes one receipt per sender (it matters in groups).
	bySender := map[types.JID][]types.MessageID{}
	msgs := s.Messages(chat.String())
	for i := len(msgs) - 1; i >= 0 && n > 0; i-- {
		if m := msgs[i]; !m.FromMe && !m.IsPlaceholder() {
			bySender[m.SenderJID] = append(bySender[m.SenderJID], m.ID)
			n--
		}
	}
	go func() {
		for sender, ids := range bySender {
			if err := s.Client.MarkRead(context.Background(), ids, time.Now(), chat, sender); err != nil {
				s.Logger.Warning("Failed to send read receipt to " + chat.String() + ": " + err.Error())
			}
		}
	}()
}
