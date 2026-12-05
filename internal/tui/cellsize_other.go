//go:build !unix

package tui

// cellSize is unknown on this platform: no sixel images.
func cellSize() (w, h int) { return 0, 0 }
