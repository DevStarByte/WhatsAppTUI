package client

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"image"
	_ "image/gif"
	"image/jpeg"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"

	"github.com/nfnt/resize"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	_ "golang.org/x/image/webp"

	"DevStarByte/internal/db"
	"DevStarByte/internal/state"
)

// downloadSlots limits concurrent media downloads (history syncs can contain
// hundreds of images).
var downloadSlots = make(chan struct{}, 4)

// queueImageDownload downloads and caches an image, sticker or GIF in the
// background and attaches it to the message when done. Already cached images
// are attached immediately without a download.
func queueImageDownload(s *state.AppState, chatKey, msgID string, img whatsmeow.DownloadableMessage) {
	if s.Client == nil || img == nil {
		return
	}
	if fpath := cachePathFor(img.GetFileSHA256()); fpath != "" {
		if _, err := os.Stat(fpath); err == nil {
			s.SetImagePath(chatKey, msgID, fpath)
			return
		}
	}
	go func() {
		downloadSlots <- struct{}{}
		defer func() { <-downloadSlots }()
		if fpath := downloadAndCacheImage(s, img); fpath != "" {
			s.SetImagePath(chatKey, msgID, fpath)
			s.Notify()
		}
	}()
}

// cachePathFor returns the cache file for a content hash, or "" if the hash is empty.
func cachePathFor(hash []byte) string {
	if len(hash) == 0 {
		return ""
	}
	return filepath.Join(db.MediaCacheDir, hex.EncodeToString(hash[:min(len(hash), 8)])+".jpg")
}

// downloadAndCacheImage downloads an image, sticker or GIF, shrinks it and
// stores it in the media cache. Returns the file path on success, or "" on failure.
func downloadAndCacheImage(s *state.AppState, imgMsg whatsmeow.DownloadableMessage) string {
	data, err := s.Client.Download(context.Background(), imgMsg)
	if err != nil {
		s.Logger.Warning("Failed to download image: " + err.Error())
		return ""
	}
	// shortcut: stickers and GIFs show their first frame only, animating them needs a redraw timer.
	var thumb []byte
	switch m := imgMsg.(type) {
	case *waE2E.StickerMessage:
		if still := firstWebPFrame(data); still != nil {
			data = still
		}
		thumb = m.GetPngThumbnail()
	case *waE2E.VideoMessage: // WhatsApp sends GIFs as MP4
		data = videoFirstFrame(s, data)
		thumb = m.GetJPEGThumbnail()
	}
	if fpath := cacheImage(s, data, imgMsg.GetFileSHA256()); fpath != "" || len(thumb) == 0 {
		return fpath
	}
	return cacheImage(s, thumb, imgMsg.GetFileSHA256())
}

// videoFirstFrame returns the first frame of a video as PNG, using ffmpeg(1).
// Returns nil if ffmpeg is not installed or fails.
func videoFirstFrame(s *state.AppState, video []byte) []byte {
	// A file, not stdin: MP4s often keep their index at the end, which ffmpeg can't seek to in a pipe.
	f, err := os.CreateTemp(db.MediaCacheDir, "gif-*.mp4")
	if err != nil {
		return nil
	}
	defer os.Remove(f.Name())
	_, err = f.Write(video)
	if f.Close() != nil || err != nil {
		return nil
	}
	out, err := exec.Command("ffmpeg", "-loglevel", "error", "-i", f.Name(),
		"-frames:v", "1", "-f", "image2pipe", "-c:v", "png", "-").Output()
	if err != nil {
		s.Logger.Warning("Failed to get GIF frame with ffmpeg: " + err.Error())
		return nil
	}
	return out
}

// firstWebPFrame turns an animated WebP into a still WebP of its first frame,
// which x/image/webp can decode. Returns nil if data is not an animated WebP.
func firstWebPFrame(data []byte) []byte {
	if len(data) < 12 || string(data[:4]) != "RIFF" || string(data[8:12]) != "WEBP" {
		return nil
	}
	for p := 12; p+8 <= len(data); {
		n := int(binary.LittleEndian.Uint32(data[p+4:]))
		if n < 0 || p+8+n > len(data) {
			return nil
		}
		if body := data[p+8 : p+8+n]; string(data[p:p+4]) == "ANMF" && len(body) > 16 {
			// ANMF: x, y, width-1, height-1 (3 bytes each), duration, flags, then the frame's chunks.
			out := append([]byte("RIFF\x00\x00\x00\x00WEBPVP8X\x0a\x00\x00\x00\x10\x00\x00\x00"), body[6:12]...)
			if string(body[16:20]) != "ALPH" { // the alpha flag requires an ALPH chunk
				out[20] = 0
			}
			out = append(out, body[16:]...)
			binary.LittleEndian.PutUint32(out[4:], uint32(len(out)-8))
			return out
		}
		p += 8 + n + n&1
	}
	return nil
}

// cacheImage shrinks an image and stores it as JPEG in the media cache.
// Returns the file path on success, or "" on failure.
func cacheImage(s *state.AppState, data, hash []byte) string {
	if len(hash) == 0 {
		sum := sha256.Sum256(data)
		hash = sum[:]
	}
	fpath := cachePathFor(hash)
	if _, err := os.Stat(fpath); err == nil {
		return fpath
	}

	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		s.Logger.Warning("Failed to decode image: " + err.Error())
		return ""
	}
	// Enough pixels for chafa to fill ~100 columns (8px per cell). Images
	// cached earlier stay at 320px: re-downloading old media often fails.
	const maxW = 800
	if img.Bounds().Dx() > maxW {
		img = resize.Resize(maxW, 0, img, resize.Lanczos3)
	}

	// Write to a temp file first so a crash never leaves a truncated image.
	tmp, err := os.CreateTemp(db.MediaCacheDir, "dl-*.tmp")
	if err != nil {
		s.Logger.Warning("Failed to create cache file: " + err.Error())
		return ""
	}
	var encErr error
	if o, ok := img.(interface{ Opaque() bool }); ok && !o.Opaque() {
		encErr = png.Encode(tmp, img) // keeps sticker transparency; readers sniff the format, not the .jpg name
	} else {
		encErr = jpeg.Encode(tmp, img, &jpeg.Options{Quality: 85})
	}
	closeErr := tmp.Close()
	if encErr != nil || closeErr != nil {
		s.Logger.Warning("Failed to write cached image")
		os.Remove(tmp.Name())
		return ""
	}
	if err := os.Rename(tmp.Name(), fpath); err != nil {
		s.Logger.Warning("Failed to store cached image: " + err.Error())
		os.Remove(tmp.Name())
		return ""
	}
	s.Logger.Info("Cached image: " + fpath)
	return fpath
}
