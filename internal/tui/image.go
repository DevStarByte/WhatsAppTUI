package tui

import (
	"bytes"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	"image/png"
	"os"
	"os/exec"
	"strings"
	"sync"

	"github.com/nfnt/resize"
)

// imageBlock is a rendered image. lines is a text rendering (always there,
// shown when sixel is not available or the image is only partly visible);
// sixel, if set, is an image of exactly cols × len(lines) cells drawn on top.
type imageBlock struct {
	lines []string
	cols  int
	sixel string
}

// imageRenderCache caches rendered images per path, width and cell size so
// repeated View() calls don't re-render or re-exec chafa.
var imageRenderCache sync.Map

// renderImageBlock renders an image at most maxCols wide and maxRows high. With a known cell
// size in pixels (cellW, cellH > 0) it also renders a sixel image. Text
// rendering uses chafa(1) and falls back to the built-in half-block renderer.
func renderImageBlock(imgPath string, maxCols, maxRows, cellW, cellH int) imageBlock {
	cacheKey := fmt.Sprintf("%s:%dx%d:%dx%d", imgPath, maxCols, maxRows, cellW, cellH)
	if cached, ok := imageRenderCache.Load(cacheKey); ok {
		return cached.(imageBlock)
	}

	f, err := os.Open(imgPath)
	if err != nil {
		return imageBlock{}
	}
	img, _, err := image.Decode(f)
	f.Close()
	if err != nil {
		return imageBlock{}
	}

	cols, rows := fitCells(img.Bounds().Size(), max(1, maxCols), maxRows, cellW, cellH)
	var blk imageBlock
	if lines := runChafa(img, "--format", "symbols", "--symbols", "all", "--work", "9",
		"--stretch", "--size", fmt.Sprintf("%dx%d", cols, rows)); lines != "" {
		blk = imageBlock{lines: fitLines(strings.Split(lines, "\n"), cols, rows), cols: cols}
		if cellW > 0 && cellH > 0 {
			// Exactly the pixel size of the cells, so the sixel covers the text rendering.
			px := resize.Resize(uint(cols*cellW), uint(rows*cellH), img, resize.Lanczos3)
			blk.sixel = runChafa(px, "--format", "sixels", "--exact-size", "on")
		}
	} else {
		blk = renderImageHalfBlock(img, maxCols)
	}

	if len(blk.lines) > 0 {
		imageRenderCache.Store(cacheKey, blk)
	}
	return blk
}

// fitCells picks the image size in cells: as wide as allowed, but at most
// maxRows and 3/8 of the width high (compact look), keeping the aspect ratio.
func fitCells(size image.Point, maxCols, maxRows, cellW, cellH int) (cols, rows int) {
	if cellW <= 0 || cellH <= 0 {
		cellW, cellH = 1, 2 // typical font ratio
	}
	if size.X <= 0 || size.Y <= 0 {
		return maxCols, 1
	}
	cols = maxCols
	rows = max(1, (size.Y*cols*cellW+size.X*cellH/2)/(size.X*cellH))
	if maxRows = max(1, min(maxRows, maxCols*3/8)); rows > maxRows {
		rows = maxRows
		cols = min(maxCols, max(1, (size.X*rows*cellH+size.Y*cellW/2)/(size.Y*cellW)))
	}
	return cols, rows
}

// fitLines makes chafa's output exactly rows lines, so a sixel drawn on top
// lines up with it.
func fitLines(lines []string, cols, rows int) []string {
	if len(lines) > rows {
		lines = lines[:rows]
	}
	for len(lines) < rows {
		lines = append(lines, strings.Repeat(" ", cols))
	}
	return lines
}

// runChafa renders img with chafa(1) and the given options. Returns "" if
// chafa is not installed or fails.
func runChafa(img image.Image, args ...string) string {
	var in bytes.Buffer
	if err := png.Encode(&in, img); err != nil {
		return ""
	}
	// polite: no cursor hide/show codes (they left a blank line under every image)
	cmd := exec.Command("chafa", append(append([]string{"--polite", "on"}, args...), "-")...)
	cmd.Stdin = &in
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimRight(string(out), "\n\r")
}

// renderImageHalfBlock converts an image into ANSI true-color half-block
// characters (▄) as a fallback when chafa is not available.
func renderImageHalfBlock(img image.Image, maxCols int) imageBlock {
	// Compact: max 40 cols.
	targetW := min(max(maxCols, 10), 40)
	img = resize.Resize(uint(targetW), 0, img, resize.Lanczos3)

	bounds := img.Bounds()
	w := bounds.Dx()
	h := bounds.Dy()

	var lines []string
	// Process 2 rows of pixels at a time → 1 terminal row.
	for y := bounds.Min.Y; y < bounds.Min.Y+h; y += 2 {
		var sb strings.Builder
		for x := bounds.Min.X; x < bounds.Min.X+w; x++ {
			// Top pixel → background colour.
			rt, gt, bt, _ := img.At(x, y).RGBA()
			tr, tg, tb := rt>>8, gt>>8, bt>>8

			// Bottom pixel → foreground colour (may be out of bounds).
			var br, bg, bb uint32
			if y+1 < bounds.Min.Y+h {
				rb, gb, bb2, _ := img.At(x, y+1).RGBA()
				br, bg, bb = rb>>8, gb>>8, bb2>>8
			} else {
				br, bg, bb = tr, tg, tb
			}

			// \033[48;2;R;G;Bm = set background, \033[38;2;R;G;Bm = set foreground
			fmt.Fprintf(&sb, "\033[48;2;%d;%d;%dm\033[38;2;%d;%d;%dm▄",
				tr, tg, tb, br, bg, bb)
		}
		sb.WriteString("\033[0m") // reset
		lines = append(lines, sb.String())
	}
	return imageBlock{lines: lines, cols: w}
}
