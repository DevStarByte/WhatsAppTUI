//go:build unix

package main

import (
	"os"
	"syscall"
)

// makePrivate keeps the session keys, chat history, log and media readable by
// this user only: new files via the umask, files from older versions via chmod.
func makePrivate() {
	syscall.Umask(0o077)
	for _, f := range []string{
		"whatsapp.db", "whatsapp.db-wal", "whatsapp.db-shm",
		"messages.db", "messages.db-wal", "messages.db-shm",
		".log", ".log.1",
	} {
		os.Chmod(f, 0o600) // missing files are fine
	}
	os.Chmod("media_cache", 0o700)
}
