package server

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/dhowden/tag"

	"github.com/abjelosevic88/pocket-homelab-music/internal/native"
)

// ---- Upload music directly into MUSIC_DIR ----
//
// Admins can upload audio files (single songs, whole albums or folders) from
// the browser. Each file's tags determine its folder under MUSIC_DIR
// (<Artist>/<YYYY - Album>/<NN. Title.ext>), with optional Artist/Album/Year
// overrides from the upload dialog. Works with both the built-in Pocket
// library and an optional Navidrome pointed at the same MUSIC_DIR.

const maxAudioUploadBytes = 512 << 20 // 512 MiB per file

var uploadExtraExts = map[string]bool{
	".jpg": true, ".jpeg": true, ".png": true, ".webp": true, ".lrc": true,
}

func (s *Server) handleUploadStatus(w http.ResponseWriter, r *http.Request) {
	ok, detail := s.musicDirWritable()
	writeJSON(w, http.StatusOK, map[string]any{
		"ready":     ok,
		"detail":    detail,
		"music_dir": s.cfg.MusicDir,
		"native":    s.native != nil,
	})
}

func (s *Server) handleUploadMusic(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	u := userFrom(ctx)
	if u == nil || u.Role != "admin" {
		writeErr(w, http.StatusForbidden, "only admins can upload music to the library")
		return
	}
	if ok, why := s.musicDirWritable(); !ok {
		writeErr(w, http.StatusConflict, why)
		return
	}

	mr, err := r.MultipartReader()
	if err != nil {
		writeErr(w, http.StatusBadRequest, "expected multipart/form-data upload")
		return
	}

	var overrideArtist, overrideAlbum string
	var overrideYear int

	type uploadedItem struct {
		Name string `json:"name"`
		Path string `json:"path"`
	}
	var uploaded []uploadedItem
	var skipped []string
	var errs []string

	for {
		part, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			errs = append(errs, "read upload: "+err.Error())
			break
		}
		formName := part.FormName()
		if part.FileName() == "" {
			val, _ := io.ReadAll(io.LimitReader(part, 4096))
			part.Close()
			switch formName {
			case "artist":
				overrideArtist = strings.TrimSpace(string(val))
			case "album":
				overrideAlbum = strings.TrimSpace(string(val))
			case "year":
				overrideYear, _ = strconv.Atoi(strings.TrimSpace(string(val)))
			}
			continue
		}

		origName := filepath.Base(strings.ReplaceAll(part.FileName(), "\\", "/"))
		ext := strings.ToLower(filepath.Ext(origName))
		if !native.AudioExts[ext] && !uploadExtraExts[ext] {
			part.Close()
			skipped = append(skipped, origName+" (unsupported file type)")
			continue
		}

		tmp, err := os.CreateTemp(s.cfg.MusicDir, ".pocket-upload-*")
		if err != nil {
			part.Close()
			errs = append(errs, origName+": "+err.Error())
			continue
		}
		tmpName := tmp.Name()
		h := sha256.New()
		n, copyErr := io.Copy(io.MultiWriter(tmp, h), io.LimitReader(part, maxAudioUploadBytes+1))
		part.Close()
		closeErr := tmp.Close()
		if copyErr != nil || closeErr != nil || n == 0 || n > maxAudioUploadBytes {
			_ = os.Remove(tmpName)
			if n > maxAudioUploadBytes {
				errs = append(errs, origName+": file exceeds 512 MB limit")
			} else if copyErr != nil {
				errs = append(errs, origName+": "+copyErr.Error())
			} else {
				errs = append(errs, origName+": empty file")
			}
			continue
		}
		sum := hex.EncodeToString(h.Sum(nil))

		// Determine destination path from tags + overrides
		artist, album, title := overrideArtist, overrideAlbum, ""
		year, track := overrideYear, 0
		if native.AudioExts[ext] {
			if f, ferr := os.Open(tmpName); ferr == nil {
				if m, merr := tag.ReadFrom(f); merr == nil {
					if artist == "" {
						artist = firstNonEmpty(strings.TrimSpace(m.AlbumArtist()), strings.TrimSpace(m.Artist()))
					}
					if album == "" {
						album = strings.TrimSpace(m.Album())
					}
					if year == 0 {
						year = m.Year()
					}
					track, _ = m.Track()
					title = strings.TrimSpace(m.Title())
				}
				_ = f.Close()
			}
		}

		if artist == "" {
			artist = "Uploads"
		}
		if album == "" {
			album = "Singles"
		}
		albumFolder := sanitizePathPart(album)
		if year > 0 && !strings.HasPrefix(albumFolder, strconv.Itoa(year)) {
			albumFolder = fmt.Sprintf("%d - %s", year, albumFolder)
		}
		dstDir := filepath.Join(s.cfg.MusicDir, sanitizePathPart(artist), albumFolder)
		if err := os.MkdirAll(dstDir, 0o755); err != nil {
			_ = os.Remove(tmpName)
			errs = append(errs, origName+": "+err.Error())
			continue
		}

		dstFile := sanitizePathPart(origName)
		if native.AudioExts[ext] && title != "" {
			if track > 0 {
				dstFile = fmt.Sprintf("%02d. %s%s", track, sanitizePathPart(title), ext)
			} else {
				dstFile = sanitizePathPart(title) + ext
			}
		}
		dstPath := filepath.Join(dstDir, dstFile)

		// Avoid overwriting: skip exact duplicate, else pick unique suffix
		if fi, statErr := os.Stat(dstPath); statErr == nil && !fi.IsDir() {
			if fileSHA256(dstPath) == sum {
				_ = os.Remove(tmpName)
				skipped = append(skipped, origName+" (already in library)")
				continue
			}
			base := strings.TrimSuffix(dstFile, ext)
			for i := 2; i < 1000; i++ {
				cand := filepath.Join(dstDir, fmt.Sprintf("%s (%d)%s", base, i, ext))
				if _, err := os.Stat(cand); os.IsNotExist(err) {
					dstPath = cand
					break
				}
			}
		}

		if err := os.Rename(tmpName, dstPath); err != nil {
			_ = os.Remove(tmpName)
			errs = append(errs, origName+": "+err.Error())
			continue
		}
		_ = os.Chmod(dstPath, 0o644)
		uploaded = append(uploaded, uploadedItem{Name: origName, Path: s.relToMusicDir(dstPath)})
	}

	if len(uploaded) == 0 && len(skipped) == 0 && len(errs) > 0 {
		writeErr(w, http.StatusBadRequest, errs[0])
		return
	}

	scanning := false
	if len(uploaded) > 0 {
		scanning = true
		if s.native != nil {
			// Scan immediately so the uploaded tracks appear right away
			if _, err := s.native.Scan(ctx); err != nil {
				s.log.Warn("native scan after upload", "err", err)
			}
			s.syncNativeUsers(ctx)
		}
		if mc, err := s.musicFor(ctx, u); err == nil && !mc.native {
			_ = mc.c.StartScan(ctx)
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"uploaded": uploaded,
		"skipped":  skipped,
		"errors":   errs,
		"scanning": scanning,
	})
}

func sanitizePathPart(s string) string {
	s = strings.TrimSpace(s)
	repl := strings.NewReplacer("/", "-", "\\", "-", ":", "-", "*", "", "?", "", "\"", "", "<", "", ">", "", "|", "-", "\x00", "")
	s = strings.TrimSpace(repl.Replace(s))
	s = strings.Trim(s, ".")
	if s == "" {
		return "Unknown"
	}
	if len(s) > 140 {
		s = strings.TrimSpace(s[:140])
	}
	return s
}

func fileSHA256(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return ""
	}
	return hex.EncodeToString(h.Sum(nil))
}
