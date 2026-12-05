//go:build unix

package tui

import (
	"os"

	"golang.org/x/sys/unix"
)

// cellSize returns the terminal's character cell size in pixels, or 0, 0 if
// the terminal does not report it (then no sixel images are drawn).
func cellSize() (w, h int) {
	ws, err := unix.IoctlGetWinsize(int(os.Stdout.Fd()), unix.TIOCGWINSZ)
	if err != nil || ws.Col == 0 || ws.Row == 0 || ws.Xpixel == 0 || ws.Ypixel == 0 {
		return 0, 0
	}
	return int(ws.Xpixel) / int(ws.Col), int(ws.Ypixel) / int(ws.Row)
}
