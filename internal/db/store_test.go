package db

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/StarGames2025/Logger"

	"DevStarByte/internal/types"
)

// Saving and reopening keeps quotes and reactions, and a re-delivered copy
// without them does not clear them.
func TestQuoteAndReactionsSurviveReopen(t *testing.T) {
	dir, err := os.MkdirTemp("", "db-test") // logger keeps its file open
	if err != nil {
		t.Fatal(err)
	}
	logger, err := Logger.NewLogger(Logger.ERROR, filepath.Join(dir, "test.log"), false)
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(t.TempDir())

	s, err := NewStore(logger)
	if err != nil {
		t.Fatal(err)
	}
	msg := types.Message{ID: "1", Content: "sure", Timestamp: time.Unix(1700000000, 0),
		Quote: "Alice: lunch?", Reactions: map[string]string{"me": "👍"}}
	s.PersistMessage("c", msg)
	msg.Quote, msg.Reactions = "", nil
	s.PersistMessage("c", msg)
	s.Close()

	s, err = NewStore(logger)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	got := s.LoadAllMessages()["c"]
	if len(got) != 1 || got[0].Quote != "Alice: lunch?" || got[0].Reactions["me"] != "👍" {
		t.Fatalf("quote or reactions lost: %+v", got)
	}
}
