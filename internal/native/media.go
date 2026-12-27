package native

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"image"
	"image/draw"
	_ "image/gif"
	"image/jpeg"
	_ "image/png"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/dhowden/tag"
)

var audioMIME = map[string]string{
	"flac": "audio/flac",
	"mp3":  "audio/mpeg",
	"m4a":  "audio/mp4",
	"mp4":  "audio/mp4",
	"aac":  "audio/aac",
	"opus": "audio/ogg; codecs=opus",
	"ogg":  "audio/ogg",
	"oga":  "audio/ogg",
	"wav":  "audio/wav",
	"aiff": "audio/aiff",
	"aif":  "audio/aiff",
	"wv":   "audio/x-wavpack",
	"ape":  "audio/x-ape",
	"dsf":  "audio/x-dsf",
	"dff":  "audio/x-dff",
	"wma":  "audio/x-ms-wma",
}

// ServeStream serves an audio file directly with HTTP Range support, or
// transcodes on the fly with ffmpeg when bitrate/format is requested.
func (e *Engine) ServeStream(w http.ResponseWriter, r *http.Request, id, quality, format string, offsetSec int) error {
	tr, err := e.store.GetNativeTrack(r.Context(), id)
	if err != nil {
		return err
	}
	abs, ok := e.AbsPath(tr.RelPath)
	if !ok {
		return os.ErrNotExist
	}

	br, brErr := strconv.Atoi(quality)
	if brErr == nil && br >= 32 && br <= 320 && e.ffmpegPath != "" {
		return e.serveTranscode(w, r, abs, tr.Duration, br, format, offsetSec)
	}

	f, err := os.Open(abs)
	if err != nil {
		return err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return err
	}
	ct := audioMIME[tr.Suffix]
	if ct == "" {
		ct = "application/octet-stream"
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Cache-Control", "private, max-age=3600")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if tr.Duration > 0 {
		w.Header().Set("X-Content-Duration", strconv.Itoa(tr.Duration))
	}
	http.ServeContent(w, r, filepath.Base(abs), fi.ModTime(), f)
	return nil
}

func (e *Engine) serveTranscode(w http.ResponseWriter, r *http.Request, abs string, duration, br int, format string, offsetSec int) error {
	var codec, muxer, ct string
	switch strings.ToLower(format) {
	case "aac":
		codec, muxer, ct = "aac", "adts", "audio/aac"
	case "opus":
		codec, muxer, ct = "libopus", "ogg", "audio/ogg; codecs=opus"
	default:
		codec, muxer, ct = "libmp3lame", "mp3", "audio/mpeg"
	}
	args := []string{"-v", "error"}
	if offsetSec > 0 {
		args = append(args, "-ss", strconv.Itoa(offsetSec))
	}
	args = append(args, "-i", abs, "-vn", "-map", "0:a:0", "-c:a", codec, "-b:a", fmt.Sprintf("%dk", br), "-f", muxer, "pipe:1")

	cmd := exec.CommandContext(r.Context(), e.ffmpegPath, args...)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	defer func() {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		_ = cmd.Wait()
	}()

	w.Header().Set("Content-Type", ct)
	w.Header().Set("Cache-Control", "private, max-age=3600")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if duration > 0 {
		w.Header().Set("X-Content-Duration", strconv.Itoa(max(0, duration-offsetSec)))
	}
	w.WriteHeader(http.StatusOK)

	fl, _ := w.(http.Flusher)
	buf := make([]byte, 32<<10)
	for {
		n, rerr := stdout.Read(buf)
		if n > 0 {
			if _, werr := w.Write(buf[:n]); werr != nil {
				return nil
			}
			if fl != nil {
				fl.Flush()
			}
		}
		if rerr != nil {
			break
		}
	}
	return nil
}

// ServeDownload serves the original audio file as an attachment.
func (e *Engine) ServeDownload(w http.ResponseWriter, r *http.Request, id string) error {
	tr, err := e.store.GetNativeTrack(r.Context(), id)
	if err != nil {
		return err
	}
	abs, ok := e.AbsPath(tr.RelPath)
	if !ok {
		return os.ErrNotExist
	}
	f, err := os.Open(abs)
	if err != nil {
		return err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return err
	}
	name := filepath.Base(abs)
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", name))
	if ct := audioMIME[tr.Suffix]; ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	http.ServeContent(w, r, name, fi.ModTime(), f)
	return nil
}

// ServeCover serves album/track/playlist cover art, resizing & caching when requested.
func (e *Engine) ServeCover(w http.ResponseWriter, r *http.Request, id string, size int) bool {
	ctx := r.Context()
	data, ct, mtime := e.resolveCoverBytes(ctx, id)
	if len(data) == 0 {
		return false
	}
	if size > 1500 {
		size = 1500
	}
	if size > 0 {
		if resized, rct, ok := e.resizedCover(id, size, mtime, data); ok {
			data, ct = resized, rct
		}
	}
	sum := sha256.Sum256(data)
	etag := `"` + hex.EncodeToString(sum[:8]) + `"`
	if r.Header.Get("If-None-Match") == etag {
		w.WriteHeader(http.StatusNotModified)
		return true
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.Header().Set("ETag", etag)
	w.Header().Set("Cache-Control", "private, max-age=604800")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
	return true
}

func (e *Engine) resolveCoverBytes(ctx context.Context, id string) ([]byte, string, int64) {
	// Strip optional Subsonic prefixes (al-, mf-, pl-)
	clean := id
	for _, p := range []string{"al-", "mf-", "pl-", "ar-"} {
		clean = strings.TrimPrefix(clean, p)
	}

	// Track directly
	if strings.HasPrefix(clean, "nt_") {
		if tr, err := e.store.GetNativeTrack(ctx, clean); err == nil {
			if data, ct := e.trackCover(tr.RelPath, tr.CoverFile); len(data) > 0 {
				return data, ct, tr.Mtime
			}
		}
	}
	// Album directly (or fallback for any album ID)
	if tracks, err := e.store.NativeTracksByAlbum(ctx, clean); err == nil && len(tracks) > 0 {
		for _, tr := range tracks {
			if tr.HasArt || tr.CoverFile != "" {
				if data, ct := e.trackCover(tr.RelPath, tr.CoverFile); len(data) > 0 {
					return data, ct, tr.Mtime
				}
			}
		}
		if data, ct := e.trackCover(tracks[0].RelPath, tracks[0].CoverFile); len(data) > 0 {
			return data, ct, tracks[0].Mtime
		}
	}
	// Playlist cover -> first song's album cover
	if strings.HasPrefix(clean, "np_") {
		var songID string
		if err := e.store.DB.QueryRowContext(ctx, `SELECT song_id FROM native_playlist_songs WHERE playlist_id = ? ORDER BY position LIMIT 1`, clean).Scan(&songID); err == nil && songID != "" {
			if tr, err := e.store.GetNativeTrack(ctx, songID); err == nil {
				if data, ct := e.trackCover(tr.RelPath, tr.CoverFile); len(data) > 0 {
					return data, ct, tr.Mtime
				}
			}
		}
	}
	return nil, "", 0
}

func (e *Engine) trackCover(relPath, coverFile string) ([]byte, string) {
	if abs, ok := e.AbsPath(relPath); ok {
		if f, err := os.Open(abs); err == nil {
			m, merr := tag.ReadFrom(f)
			_ = f.Close()
			if merr == nil && m.Picture() != nil && len(m.Picture().Data) > 0 {
				pic := m.Picture()
				ct := pic.MIMEType
				if !strings.HasPrefix(ct, "image/") {
					ct = http.DetectContentType(pic.Data)
				}
				return pic.Data, ct
			}
		}
	}
	if coverFile != "" {
		if abs, ok := e.AbsPath(coverFile); ok {
			if b, err := os.ReadFile(abs); err == nil && len(b) > 0 {
				return b, detectImageMIME(coverFile, b)
			}
		}
	}
	return nil, ""
}

func detectImageMIME(path string, data []byte) string {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".png":
		return "image/png"
	case ".webp":
		return "image/webp"
	case ".gif":
		return "image/gif"
	}
	ct := http.DetectContentType(data)
	if strings.HasPrefix(ct, "image/") {
		return ct
	}
	return "image/jpeg"
}

func (e *Engine) resizedCover(id string, size int, mtime int64, raw []byte) ([]byte, string, bool) {
	if e.cacheDir != "" {
		dir := filepath.Join(e.cacheDir, "covers")
		key := fmt.Sprintf("%s_%d_%d.jpg", shortHash(id), size, mtime)
		dst := filepath.Join(dir, key)
		if b, err := os.ReadFile(dst); err == nil && len(b) > 0 {
			return b, "image/jpeg", true
		}
		img, _, err := image.Decode(bytes.NewReader(raw))
		if err != nil {
			return nil, "", false
		}
		b := img.Bounds()
		if b.Dx() <= size && b.Dy() <= size {
			return nil, "", false
		}
		scaled := resizeFit(img, size)
		var out bytes.Buffer
		if err := jpeg.Encode(&out, scaled, &jpeg.Options{Quality: 85}); err != nil {
			return nil, "", false
		}
		_ = os.MkdirAll(dir, 0o755)
		_ = os.WriteFile(dst, out.Bytes(), 0o644)
		return out.Bytes(), "image/jpeg", true
	}
	return nil, "", false
}

// resizeFit scales img down to fit within maxDim x maxDim using crisp bilinear sampling.
func resizeFit(src image.Image, maxDim int) image.Image {
	b := src.Bounds()
	sw, sh := b.Dx(), b.Dy()
	if sw <= 0 || sh <= 0 {
		return src
	}
	var dw, dh int
	if sw >= sh {
		dw = maxDim
		dh = max(1, sh*maxDim/sw)
	} else {
		dh = maxDim
		dw = max(1, sw*maxDim/sh)
	}
	rgba := image.NewRGBA(image.Rect(0, 0, sw, sh))
	draw.Draw(rgba, rgba.Bounds(), src, b.Min, draw.Src)
	dst := image.NewRGBA(image.Rect(0, 0, dw, dh))
	for y := 0; y < dh; y++ {
		sy := (float64(y) + 0.5) * float64(sh) / float64(dh)
		y0 := int(sy)
		y1 := min(y0+1, sh-1)
		fy := sy - float64(y0)
		for x := 0; x < dw; x++ {
			sx := (float64(x) + 0.5) * float64(sw) / float64(dw)
			x0 := int(sx)
			x1 := min(x0+1, sw-1)
			fx := sx - float64(x0)
			o00 := y0*rgba.Stride + x0*4
			o10 := y0*rgba.Stride + x1*4
			o01 := y1*rgba.Stride + x0*4
			o11 := y1*rgba.Stride + x1*4
			do := y*dst.Stride + x*4
			for c := 0; c < 4; c++ {
				top := float64(rgba.Pix[o00+c])*(1-fx) + float64(rgba.Pix[o10+c])*fx
				bot := float64(rgba.Pix[o01+c])*(1-fx) + float64(rgba.Pix[o11+c])*fx
				dst.Pix[do+c] = uint8(top*(1-fy) + bot*fy + 0.5)
			}
		}
	}
	return dst
}
