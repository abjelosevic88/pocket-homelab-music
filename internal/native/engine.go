// Package native implements Pocket Music's built-in music library engine:
// incremental folder scanning, tag & audio-property extraction, cover art
// caching, byte-range streaming and optional ffmpeg transcoding.
//
// Navidrome stays optional: installs without NAVIDROME_URL or the navidrome
// compose profile run directly on this engine over MUSIC_DIR.
package native

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/abjelosevic88/pocket-homelab-music/internal/store"
)

// AudioExts are the audio file extensions recognized by the native engine.
var AudioExts = map[string]bool{
	".flac": true, ".mp3": true, ".m4a": true, ".mp4": true, ".aac": true,
	".opus": true, ".ogg": true, ".oga": true, ".wav": true, ".aiff": true,
	".aif": true, ".wv": true, ".ape": true, ".dsf": true, ".dff": true,
	".wma": true,
}

var coverNames = []string{
	"cover.jpg", "cover.jpeg", "cover.png", "cover.webp",
	"folder.jpg", "folder.jpeg", "folder.png", "folder.webp",
	"front.jpg", "front.jpeg", "front.png", "front.webp",
	"album.jpg", "album.jpeg", "album.png", "album.webp",
}

// Engine manages scanning, metadata, streaming and covers for MUSIC_DIR.
type Engine struct {
	musicDir    string
	cacheDir    string
	store       *store.Store
	log         *slog.Logger
	ffmpegPath  string
	ffprobePath string

	mu          sync.Mutex
	scanning    bool
	lastScan    string
	count       int
	lastErr     string
	sourceRoots map[string]string // source_id -> abs root path
}

// New creates a native music engine over musicDir with derived cache in cacheDir.
func New(musicDir, cacheDir string, st *store.Store, log *slog.Logger) *Engine {
	ffmpeg, _ := exec.LookPath("ffmpeg")
	ffprobe, _ := exec.LookPath("ffprobe")
	e := &Engine{
		musicDir:    filepath.Clean(musicDir),
		cacheDir:    filepath.Clean(cacheDir),
		store:       st,
		log:         log,
		ffmpegPath:  ffmpeg,
		ffprobePath: ffprobe,
		sourceRoots: map[string]string{},
	}
	if st != nil {
		e.count = st.NativeTrackCount(context.Background())
		if v, _, ok := st.CacheGet(context.Background(), "native:last_scan"); ok {
			e.lastScan = v
		}
		e.RefreshSources(context.Background())
	}
	return e
}

// RefreshSources reloads the cached source_id -> root path map from SQLite.
func (e *Engine) RefreshSources(ctx context.Context) {
	if e.store == nil {
		return
	}
	srcs, err := e.store.ListNativeSources(ctx)
	if err != nil {
		return
	}
	m := make(map[string]string, len(srcs))
	for _, src := range srcs {
		m[src.ID] = filepath.Clean(src.Path)
	}
	e.mu.Lock()
	e.sourceRoots = m
	e.mu.Unlock()
}

func (e *Engine) sourceRoot(id string) (string, bool) {
	e.mu.Lock()
	root, ok := e.sourceRoots[id]
	e.mu.Unlock()
	if ok {
		return root, true
	}
	e.RefreshSources(context.Background())
	e.mu.Lock()
	root, ok = e.sourceRoots[id]
	e.mu.Unlock()
	return root, ok
}

// MusicDir returns the configured root music directory.
func (e *Engine) MusicDir() string { return e.musicDir }

// Status returns the current scan state.
func (e *Engine) Status() (scanning bool, count int, lastScan, lastErr string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.scanning, e.count, e.lastScan, e.lastErr
}

// AbsPath maps a library-relative path (primary MUSIC_DIR or @<source_id>/<rel>)
// to an absolute path, never escaping its configured root.
func (e *Engine) AbsPath(rel string) (string, bool) {
	if rel == "" {
		return "", false
	}
	root := filepath.Clean(e.musicDir)
	sub := rel
	if strings.HasPrefix(rel, "@") {
		srcID, rest, ok := strings.Cut(rel[1:], "/")
		if !ok || srcID == "" || rest == "" {
			return "", false
		}
		r, found := e.sourceRoot(srcID)
		if !found || r == "" {
			return "", false
		}
		root = r
		sub = rest
	}
	if root == "" {
		return "", false
	}
	p := filepath.Join(root, filepath.FromSlash(filepath.Clean("/"+sub)))
	if p != root && !strings.HasPrefix(p, root+string(filepath.Separator)) {
		return "", false
	}
	return p, true
}

// TrackID returns the deterministic ID for a relative file path.
func TrackID(rel string) string { return "nt_" + shortHash(rel) }

// AlbumID returns the deterministic ID for an album grouping.
func AlbumID(albumArtist, album, dir string) string {
	aa := strings.ToLower(strings.TrimSpace(albumArtist))
	al := strings.ToLower(strings.TrimSpace(album))
	if al == "" || al == "unknown album" {
		return "na_" + shortHash(aa+"\x00"+al+"\x00"+strings.ToLower(dir))
	}
	return "na_" + shortHash(aa+"\x00"+al)
}

// ArtistID returns the deterministic ID for an artist name.
func ArtistID(name string) string {
	return "nr_" + shortHash(strings.ToLower(strings.TrimSpace(name)))
}

func shortHash(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:8])
}

// ScanResult summarizes one scan run.
type ScanResult struct {
	Total   int
	Added   int
	Updated int
	Removed int
	Changed bool
}

// Scan incrementally scans MUSIC_DIR plus all enabled extra native_sources,
// merging everything cleanly into one unified catalog. Safe to call concurrently.
func (e *Engine) Scan(ctx context.Context) (ScanResult, error) {
	if e.musicDir == "" {
		return ScanResult{}, errors.New("MUSIC_DIR is not configured")
	}
	e.mu.Lock()
	if e.scanning {
		e.mu.Unlock()
		return ScanResult{}, nil
	}
	e.scanning = true
	e.lastErr = ""
	e.mu.Unlock()

	defer func() {
		e.mu.Lock()
		e.scanning = false
		e.mu.Unlock()
	}()

	started := time.Now()
	e.RefreshSources(ctx)

	existing, err := e.store.NativeTrackStats(ctx)
	if err != nil {
		e.recordErr(err)
		return ScanResult{}, err
	}
	// Group existing tracks by source_id so per-source mount guards and deletions stay isolated.
	existingBySource := map[string]map[string]store.NativeTrackStat{}
	for rel, st := range existing {
		if existingBySource[st.SourceID] == nil {
			existingBySource[st.SourceID] = map[string]store.NativeTrackStat{}
		}
		existingBySource[st.SourceID][rel] = st
	}

	type scanRoot struct {
		id       string
		root     string
		createOK bool
	}
	roots := []scanRoot{{id: "", root: e.musicDir, createOK: true}}
	extraSources, err := e.store.ListNativeSources(ctx)
	if err != nil {
		e.recordErr(err)
		return ScanResult{}, err
	}
	enabledIDs := map[string]bool{"": true}
	for _, src := range extraSources {
		if src.Enabled {
			enabledIDs[src.ID] = true
			roots = append(roots, scanRoot{id: src.ID, root: filepath.Clean(src.Path), createOK: false})
		}
	}

	type foundFile struct {
		sourceID string
		rel      string // stored rel_path (prefixed with @<sourceID>/ for extra sources)
		plainRel string // unprefixed path relative to its own source root (for tag path fallback)
		abs      string
		dir      string
		size     int64
		mtime    int64
	}
	type todoItem struct {
		f     foundFile
		cover string
		had   bool
		prev  store.NativeTrackStat
	}

	var todo []todoItem
	var deletes []string
	var totalFiles int
	var firstErr error
	now := store.Now()

	for _, sr := range roots {
		if ctx.Err() != nil {
			return ScanResult{}, ctx.Err()
		}
		if sr.createOK {
			if err := os.MkdirAll(sr.root, 0o755); err != nil {
				if firstErr == nil {
					firstErr = fmt.Errorf("music folder %s: %w", sr.root, err)
				}
				continue
			}
		} else {
			fi, err := os.Stat(sr.root)
			if err != nil || !fi.IsDir() {
				msg := "folder not found or unreadable inside container"
				if err != nil {
					msg = err.Error()
				}
				_ = e.store.SetNativeSourceScan(ctx, sr.id, "", msg)
				e.log.Warn("native source unavailable; keeping existing index", "source", sr.id, "path", sr.root, "err", msg)
				continue
			}
		}

		prefix := ""
		if sr.id != "" {
			prefix = "@" + sr.id + "/"
		}
		var files []foundFile
		dirCovers := map[string]string{}

		var walk func(dir string) error
		walk = func(dir string) error {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			ents, err := os.ReadDir(dir)
			if err != nil {
				if os.IsPermission(err) {
					return nil
				}
				return err
			}
			lowerFiles := map[string]string{}
			for _, ent := range ents {
				name := ent.Name()
				if strings.HasPrefix(name, ".") || name == "@eaDir" || name == "#recycle" {
					continue
				}
				full := filepath.Join(dir, name)
				if ent.IsDir() {
					if err := walk(full); err != nil {
						return err
					}
					continue
				}
				lowerFiles[strings.ToLower(name)] = name
				ext := strings.ToLower(filepath.Ext(name))
				if !AudioExts[ext] {
					continue
				}
				fi, err := ent.Info()
				if err != nil || !fi.Mode().IsRegular() {
					continue
				}
				plainRel, err := filepath.Rel(sr.root, full)
				if err != nil {
					continue
				}
				plainRel = filepath.ToSlash(plainRel)
				files = append(files, foundFile{
					sourceID: sr.id,
					rel:      prefix + plainRel,
					plainRel: plainRel,
					abs:      full,
					dir:      dir,
					size:     fi.Size(),
					mtime:    fi.ModTime().Unix(),
				})
			}
			for _, want := range coverNames {
				if actual, ok := lowerFiles[want]; ok {
					if plainRel, err := filepath.Rel(sr.root, filepath.Join(dir, actual)); err == nil {
						dirCovers[dir] = prefix + filepath.ToSlash(plainRel)
						break
					}
				}
			}
			return nil
		}

		if err := walk(sr.root); err != nil {
			if sr.id != "" {
				_ = e.store.SetNativeSourceScan(ctx, sr.id, "", err.Error())
				e.log.Warn("native source walk failed; keeping existing index", "source", sr.id, "path", sr.root, "err", err)
			} else if firstErr == nil {
				firstErr = err
			}
			continue
		}

		prevMap := existingBySource[sr.id]
		// Safety guard for NFS / external mounts: if a non-trivial source suddenly
		// appears completely empty, assume the mount is offline and never purge it.
		if len(files) == 0 && len(prevMap) >= 50 {
			msg := fmt.Sprintf("folder %s appears empty (had %d tracks); skipping purge in case the mount is offline", sr.root, len(prevMap))
			if sr.id != "" {
				_ = e.store.SetNativeSourceScan(ctx, sr.id, "", msg)
			} else if firstErr == nil {
				firstErr = errors.New(msg)
			}
			e.log.Warn("native library purge skipped", "source", sr.id, "path", sr.root, "had", len(prevMap))
			totalFiles += len(prevMap)
			continue
		}

		totalFiles += len(files)
		seen := make(map[string]bool, len(files))
		for _, f := range files {
			seen[f.rel] = true
			prev, had := prevMap[f.rel]
			if had && prev.Size == f.size && prev.Mtime == f.mtime {
				continue
			}
			todo = append(todo, todoItem{f: f, cover: dirCovers[f.dir], had: had, prev: prev})
		}
		for rel := range prevMap {
			if !seen[rel] {
				deletes = append(deletes, rel)
			}
		}
		if sr.id != "" {
			_ = e.store.SetNativeSourceScan(ctx, sr.id, now, "")
		}
	}

	// Remove tracks belonging to disabled or deleted extra sources.
	for srcID, prevMap := range existingBySource {
		if !enabledIDs[srcID] {
			for rel := range prevMap {
				deletes = append(deletes, rel)
			}
		}
	}

	var res ScanResult
	res.Total = totalFiles

	upserts := make([]store.NativeTrack, len(todo))
	if len(todo) > 0 {
		workers := min(max(runtime.NumCPU(), 2), 8)
		if workers > len(todo) {
			workers = len(todo)
		}
		jobs := make(chan int, workers*2)
		var wg sync.WaitGroup
		for range workers {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for idx := range jobs {
					item := todo[idx]
					tr := e.readTrack(ctx, item.f.abs, item.f.rel, item.f.plainRel, item.f.sourceID, item.f.size, item.f.mtime, item.cover)
					if item.had {
						tr.AddedAt = item.prev.AddedAt
					} else {
						tr.AddedAt = time.Unix(item.f.mtime, 0).UTC().Format(time.RFC3339Nano)
					}
					upserts[idx] = tr
				}
			}()
		}
		for i := range todo {
			if ctx.Err() != nil {
				break
			}
			jobs <- i
		}
		close(jobs)
		wg.Wait()
		if ctx.Err() != nil {
			return res, ctx.Err()
		}
		for _, item := range todo {
			if item.had {
				res.Updated++
			} else {
				res.Added++
			}
		}
	}

	sort.Strings(deletes)
	res.Removed = len(deletes)
	res.Changed = len(upserts) > 0 || len(deletes) > 0

	if res.Changed {
		if err := e.store.ApplyNativeScan(ctx, upserts, deletes); err != nil {
			e.recordErr(err)
			return res, err
		}
	}

	e.mu.Lock()
	e.count = e.store.NativeTrackCount(ctx)
	if res.Changed || e.lastScan == "" {
		e.lastScan = now
		_ = e.store.CachePut(ctx, "native:last_scan", now)
	}
	if firstErr != nil {
		e.lastErr = firstErr.Error()
	} else {
		e.lastErr = ""
	}
	e.mu.Unlock()

	if res.Changed {
		e.log.Info("native library scanned", "tracks", e.count, "sources", len(roots), "added", res.Added, "updated", res.Updated, "removed", res.Removed, "took", time.Since(started).Round(time.Millisecond).String())
	}
	return res, firstErr
}

func (e *Engine) recordErr(err error) {
	e.mu.Lock()
	e.lastErr = err.Error()
	e.mu.Unlock()
}

// BuildCatalog aggregates native_tracks into songs, albums and artists with
// per-user stars and ratings applied.
func (e *Engine) BuildCatalog(ctx context.Context, uid int64) ([]store.Song, []store.Album, []store.Artist, error) {
	tracks, err := e.store.ListNativeTracks(ctx)
	if err != nil {
		return nil, nil, nil, err
	}
	stars, err := e.store.NativeStars(ctx, uid)
	if err != nil {
		return nil, nil, nil, err
	}
	ratings, err := e.store.NativeRatings(ctx, uid)
	if err != nil {
		return nil, nil, nil, err
	}

	songs := make([]store.Song, 0, len(tracks))
	albumMap := map[string]*store.Album{}
	albumGenres := map[string]map[string]bool{}
	artistMap := map[string]*store.Artist{}
	artistAlbums := map[string]map[string]bool{}
	artistSongs := map[string]int{}

	for _, t := range tracks {
		so := store.Song{
			ID:            t.ID,
			Title:         t.Title,
			Album:         t.Album,
			AlbumID:       t.AlbumID,
			Artist:        t.Artist,
			ArtistID:      t.ArtistID,
			AlbumArtist:   t.AlbumArtist,
			AlbumArtistID: t.AlbumArtistID,
			Genre:         t.Genre,
			Genres:        t.Genres,
			Year:          t.Year,
			Track:         t.Track,
			Disc:          t.Disc,
			Duration:      t.Duration,
			Bitrate:       t.Bitrate,
			Suffix:        t.Suffix,
			Size:          t.Size,
			BitDepth:      t.BitDepth,
			SampleRate:    t.SampleRate,
			Path:          t.RelPath,
			AddedAt:       t.AddedAt,
			MBID:          t.MBID,
			BPM:           t.BPM,
			RGTrack:       t.RGTrack,
			RGAlbum:       t.RGAlbum,
			RGPeak:        t.RGPeak,
			StarredAt:     stars["song"][t.ID],
			Rating:        ratings["song"][t.ID],
		}
		songs = append(songs, so)

		// Album aggregation
		al, ok := albumMap[t.AlbumID]
		if !ok {
			al = &store.Album{
				ID:          t.AlbumID,
				Name:        t.Album,
				SortName:    firstNonEmpty(t.SortAlbum, strings.ToLower(t.Album)),
				Artist:      t.AlbumArtist,
				ArtistID:    t.AlbumArtistID,
				Year:        t.Year,
				AddedAt:     t.AddedAt,
				Compilation: t.Compilation,
				MBID:        t.AlbumMBID,
				StarredAt:   stars["album"][t.AlbumID],
				Rating:      ratings["album"][t.AlbumID],
			}
			albumMap[t.AlbumID] = al
			albumGenres[t.AlbumID] = map[string]bool{}
		}
		al.SongCount++
		al.Duration += t.Duration
		if t.Year > 0 && (al.Year == 0 || t.Year < al.Year) {
			al.Year = t.Year
		}
		if t.AddedAt > al.AddedAt {
			al.AddedAt = t.AddedAt
		}
		if t.Compilation {
			al.Compilation = true
		}
		if al.MBID == "" && t.AlbumMBID != "" {
			al.MBID = t.AlbumMBID
		}
		for _, g := range store.SplitGenres(t.Genres) {
			albumGenres[t.AlbumID][g] = true
		}

		// Artist aggregation (both album artist and track artist)
		ensureArtist := func(id, name, sortName, mbid string) {
			if id == "" || name == "" {
				return
			}
			ar, ok := artistMap[id]
			if !ok {
				ar = &store.Artist{
					ID:        id,
					Name:      name,
					SortName:  firstNonEmpty(sortName, strings.ToLower(name)),
					MBID:      mbid,
					StarredAt: stars["artist"][id],
					Rating:    ratings["artist"][id],
				}
				artistMap[id] = ar
				artistAlbums[id] = map[string]bool{}
			}
			if ar.MBID == "" && mbid != "" {
				ar.MBID = mbid
			}
		}
		ensureArtist(t.AlbumArtistID, t.AlbumArtist, t.SortArtist, t.ArtistMBID)
		artistAlbums[t.AlbumArtistID][t.AlbumID] = true
		artistSongs[t.AlbumArtistID]++
		if t.ArtistID != t.AlbumArtistID {
			ensureArtist(t.ArtistID, t.Artist, "", "")
			artistSongs[t.ArtistID]++
		}
	}

	albums := make([]store.Album, 0, len(albumMap))
	for id, al := range albumMap {
		gs := make([]string, 0, len(albumGenres[id]))
		for g := range albumGenres[id] {
			gs = append(gs, g)
		}
		sort.Strings(gs)
		if len(gs) > 0 {
			al.Genre = gs[0]
			al.Genres = store.JoinGenres(gs)
		}
		albums = append(albums, *al)
	}
	sort.Slice(albums, func(i, j int) bool { return albums[i].SortName < albums[j].SortName })

	artists := make([]store.Artist, 0, len(artistMap))
	for id, ar := range artistMap {
		ar.AlbumCount = len(artistAlbums[id])
		ar.SongCount = artistSongs[id]
		artists = append(artists, *ar)
	}
	sort.Slice(artists, func(i, j int) bool { return artists[i].SortName < artists[j].SortName })

	return songs, albums, artists, nil
}

func firstNonEmpty(xs ...string) string {
	for _, x := range xs {
		if strings.TrimSpace(x) != "" {
			return strings.TrimSpace(x)
		}
	}
	return ""
}
