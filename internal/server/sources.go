package server

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/abjelosevic88/pocket-homelab-music/internal/store"
)

// ---- Music folder sources (multiple read-in-place folders merged into one library) ----

func (s *Server) handleListSources(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	srcs, err := s.store.ListNativeSources(ctx)
	if err != nil {
		s.fail(w, err, "sources")
		return
	}
	primarySongs := s.store.NativePrimaryTrackCount(ctx)
	_, _, lastScan, lastErr := false, 0, "", ""
	if s.native != nil {
		_, _, lastScan, lastErr = s.native.Status()
	}
	writable, _ := s.musicDirWritable()
	writeJSON(w, http.StatusOK, map[string]any{
		"primary": map[string]any{
			"name":       "Main library",
			"path":       s.cfg.MusicDir,
			"songs":      primarySongs,
			"writable":   writable,
			"last_scan":  lastScan,
			"last_error": lastErr,
		},
		"sources": srcs,
	})
}

func (s *Server) handleCreateSource(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	u := userFrom(ctx)
	if u == nil || u.Role != "admin" {
		writeErr(w, http.StatusForbidden, "only admins can manage music folders")
		return
	}
	if s.native == nil {
		writeErr(w, http.StatusConflict, "the built-in Pocket library is not enabled")
		return
	}
	var in struct {
		Name string `json:"name"`
		Path string `json:"path"`
	}
	if err := decode(r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	clean, err := validateSourcePath(in.Path, s.cfg.MusicDir)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		name = filepath.Base(clean)
	}
	src, err := s.store.CreateNativeSource(ctx, name, clean)
	if err != nil {
		if errors.Is(err, store.ErrConflict) {
			writeErr(w, http.StatusConflict, "that folder is already added as a source")
			return
		}
		s.fail(w, err, "create source")
		return
	}
	s.native.RefreshSources(ctx)
	s.scanNativeSoon()
	writeJSON(w, http.StatusCreated, src)
}

func (s *Server) handleUpdateSource(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	u := userFrom(ctx)
	if u == nil || u.Role != "admin" {
		writeErr(w, http.StatusForbidden, "only admins can manage music folders")
		return
	}
	if s.native == nil {
		writeErr(w, http.StatusConflict, "the built-in Pocket library is not enabled")
		return
	}
	id := chi.URLParam(r, "id")
	var in struct {
		Name    *string `json:"name"`
		Enabled *bool   `json:"enabled"`
	}
	if err := decode(r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	src, err := s.store.UpdateNativeSource(ctx, id, in.Name, in.Enabled)
	if err != nil {
		s.fail(w, err, "update source")
		return
	}
	s.native.RefreshSources(ctx)
	if in.Enabled != nil {
		if !*in.Enabled {
			_ = s.store.DeleteNativeTracksBySource(ctx, id)
			go s.syncNativeUsers(context.Background())
		} else {
			s.scanNativeSoon()
		}
	}
	writeJSON(w, http.StatusOK, src)
}

func (s *Server) handleDeleteSource(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	u := userFrom(ctx)
	if u == nil || u.Role != "admin" {
		writeErr(w, http.StatusForbidden, "only admins can manage music folders")
		return
	}
	id := chi.URLParam(r, "id")
	if err := s.store.DeleteNativeSource(ctx, id); err != nil {
		s.fail(w, err, "delete source")
		return
	}
	if s.native != nil {
		s.native.RefreshSources(ctx)
		go s.syncNativeUsers(context.Background())
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleScanSource(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	u := userFrom(ctx)
	if u == nil || u.Role != "admin" {
		writeErr(w, http.StatusForbidden, "only admins can scan music folders")
		return
	}
	if s.native == nil {
		writeErr(w, http.StatusConflict, "the built-in Pocket library is not enabled")
		return
	}
	if _, err := s.store.GetNativeSource(ctx, chi.URLParam(r, "id")); err != nil {
		s.fail(w, err, "source")
		return
	}
	s.scanNativeSoon()
	writeJSON(w, http.StatusAccepted, map[string]any{"scanning": true})
}

func validateSourcePath(raw, primary string) (string, error) {
	p := strings.TrimSpace(raw)
	if p == "" {
		return "", errors.New("enter a folder path inside the container (e.g. /sources/vinyl)")
	}
	if !filepath.IsAbs(p) {
		return "", errors.New("folder path must be an absolute path starting with /")
	}
	clean := filepath.Clean(p)
	if primary != "" && clean == filepath.Clean(primary) {
		return "", errors.New("that is already your main music folder")
	}
	if primary != "" && strings.HasPrefix(clean, filepath.Clean(primary)+string(filepath.Separator)) {
		return "", errors.New("that folder is already inside your main music folder and scanned automatically")
	}
	fi, err := os.Stat(clean)
	if err != nil {
		return "", errors.New("folder not found inside the container (" + clean + ") — mount it in docker-compose.yml first")
	}
	if !fi.IsDir() {
		return "", errors.New("path is a file, not a folder")
	}
	f, err := os.Open(clean)
	if err != nil {
		return "", errors.New("folder cannot be read by Pocket Music: " + err.Error())
	}
	_ = f.Close()
	return clean, nil
}

// seedExtraSources seeds native_sources from EXTRA_MUSIC_DIRS once on startup.
func (s *Server) seedExtraSources(ctx context.Context) {
	if s.native == nil || len(s.cfg.ExtraMusicDirs) == 0 {
		return
	}
	existing, _ := s.store.ListNativeSources(ctx)
	have := map[string]bool{}
	for _, src := range existing {
		have[filepath.Clean(src.Path)] = true
	}
	for _, dir := range s.cfg.ExtraMusicDirs {
		clean, err := validateSourcePath(dir, s.cfg.MusicDir)
		if err != nil || have[clean] {
			continue
		}
		if _, err := s.store.CreateNativeSource(ctx, filepath.Base(clean), clean); err == nil {
			have[clean] = true
			s.log.Info("seeded extra music source from EXTRA_MUSIC_DIRS", "path", clean)
		}
	}
	s.native.RefreshSources(ctx)
}
