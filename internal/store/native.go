package store

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// NativeTrack is one audio file indexed by the built-in Pocket library engine.
type NativeTrack struct {
	ID            string
	SourceID      string // "" for primary MUSIC_DIR, else native_sources.id
	RelPath       string
	Size          int64
	Mtime         int64
	Title         string
	Album         string
	AlbumID       string
	Artist        string
	ArtistID      string
	AlbumArtist   string
	AlbumArtistID string
	SortAlbum     string
	SortArtist    string
	Genre         string
	Genres        string
	Year          int
	Track         int
	Disc          int
	Duration      int
	Bitrate       int
	Suffix        string
	BitDepth      int
	SampleRate    int
	MBID          string
	AlbumMBID     string
	ArtistMBID    string
	BPM           int
	Compilation   bool
	RGTrack       *float64
	RGAlbum       *float64
	RGPeak        *float64
	HasArt        bool
	CoverFile     string
	AddedAt       string
	UpdatedAt     string
}

// NativeTrackStat is the lightweight file signature used for incremental scans.
type NativeTrackStat struct {
	ID       string
	SourceID string
	RelPath  string
	Size     int64
	Mtime    int64
	AddedAt  string
}

// NativeSource is an additional read-in-place music folder merged into the Pocket library.
type NativeSource struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Path      string `json:"path"`
	Enabled   bool   `json:"enabled"`
	Songs     int    `json:"songs"`
	LastScan  string `json:"last_scan"`
	LastError string `json:"last_error"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
}

// NativePlaylist is a playlist owned by a user in the built-in Pocket library.
type NativePlaylist struct {
	ID        string
	UserID    int64
	Owner     string
	Name      string
	Comment   string
	Public    bool
	SongCount int
	Duration  int
	CreatedAt string
	ChangedAt string
	CoverArt  string
}

// NativePlayQueue is a Subsonic play queue saved per user.
type NativePlayQueue struct {
	CurrentID  string
	PositionMS int64
	SongIDs    []string
	ChangedBy  string
	ChangedAt  string
}

const nativeTrackCols = `id, source_id, rel_path, size, mtime, title, album, album_id, artist, artist_id, album_artist, album_artist_id,
	sort_album, sort_artist, genre, genres, year, track, disc, duration, bitrate, suffix, bit_depth, sample_rate,
	mbid, album_mbid, artist_mbid, bpm, compilation, rg_track, rg_album, rg_peak, has_art, cover_file, added_at, updated_at`

func scanNativeTrack(row interface{ Scan(...any) error }) (NativeTrack, error) {
	var t NativeTrack
	var comp, art int
	err := row.Scan(
		&t.ID, &t.SourceID, &t.RelPath, &t.Size, &t.Mtime, &t.Title, &t.Album, &t.AlbumID, &t.Artist, &t.ArtistID,
		&t.AlbumArtist, &t.AlbumArtistID, &t.SortAlbum, &t.SortArtist, &t.Genre, &t.Genres, &t.Year,
		&t.Track, &t.Disc, &t.Duration, &t.Bitrate, &t.Suffix, &t.BitDepth, &t.SampleRate,
		&t.MBID, &t.AlbumMBID, &t.ArtistMBID, &t.BPM, &comp, &t.RGTrack, &t.RGAlbum, &t.RGPeak,
		&art, &t.CoverFile, &t.AddedAt, &t.UpdatedAt,
	)
	t.Compilation = comp == 1
	t.HasArt = art == 1
	return t, err
}

// NativeTrackStats returns existing indexed files keyed by rel_path.
func (s *Store) NativeTrackStats(ctx context.Context) (map[string]NativeTrackStat, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT id, source_id, rel_path, size, mtime, added_at FROM native_tracks`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]NativeTrackStat{}
	for rows.Next() {
		var st NativeTrackStat
		if err := rows.Scan(&st.ID, &st.SourceID, &st.RelPath, &st.Size, &st.Mtime, &st.AddedAt); err != nil {
			return nil, err
		}
		out[st.RelPath] = st
	}
	return out, rows.Err()
}

// ApplyNativeScan upserts updated tracks and removes deleted paths in one transaction.
func (s *Store) ApplyNativeScan(ctx context.Context, upserts []NativeTrack, deletePaths []string) error {
	if len(upserts) == 0 && len(deletePaths) == 0 {
		return nil
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if len(deletePaths) > 0 {
		del, err := tx.PrepareContext(ctx, `DELETE FROM native_tracks WHERE rel_path = ?`)
		if err != nil {
			return err
		}
		for _, p := range deletePaths {
			if _, err := del.ExecContext(ctx, p); err != nil {
				del.Close()
				return err
			}
		}
		del.Close()
	}

	if len(upserts) > 0 {
		ins, err := tx.PrepareContext(ctx, `INSERT INTO native_tracks (`+nativeTrackCols+`)
			VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
			ON CONFLICT(id) DO UPDATE SET
				source_id=excluded.source_id, rel_path=excluded.rel_path, size=excluded.size, mtime=excluded.mtime,
				title=excluded.title, album=excluded.album, album_id=excluded.album_id,
				artist=excluded.artist, artist_id=excluded.artist_id,
				album_artist=excluded.album_artist, album_artist_id=excluded.album_artist_id,
				sort_album=excluded.sort_album, sort_artist=excluded.sort_artist,
				genre=excluded.genre, genres=excluded.genres, year=excluded.year,
				track=excluded.track, disc=excluded.disc, duration=excluded.duration,
				bitrate=excluded.bitrate, suffix=excluded.suffix, bit_depth=excluded.bit_depth,
				sample_rate=excluded.sample_rate, mbid=excluded.mbid, album_mbid=excluded.album_mbid,
				artist_mbid=excluded.artist_mbid, bpm=excluded.bpm, compilation=excluded.compilation,
				rg_track=excluded.rg_track, rg_album=excluded.rg_album, rg_peak=excluded.rg_peak,
				has_art=excluded.has_art, cover_file=excluded.cover_file, updated_at=excluded.updated_at`)
		if err != nil {
			return err
		}
		now := Now()
		for _, t := range upserts {
			added := t.AddedAt
			if added == "" {
				added = now
			}
			_, err := ins.ExecContext(ctx,
				t.ID, t.SourceID, t.RelPath, t.Size, t.Mtime, t.Title, t.Album, t.AlbumID, t.Artist, t.ArtistID,
				t.AlbumArtist, t.AlbumArtistID, t.SortAlbum, t.SortArtist, t.Genre, t.Genres, t.Year,
				t.Track, t.Disc, t.Duration, t.Bitrate, t.Suffix, t.BitDepth, t.SampleRate,
				t.MBID, t.AlbumMBID, t.ArtistMBID, t.BPM, boolInt(t.Compilation),
				t.RGTrack, t.RGAlbum, t.RGPeak, boolInt(t.HasArt), t.CoverFile, added, now,
			)
			if err != nil {
				ins.Close()
				return err
			}
		}
		ins.Close()
	}

	return tx.Commit()
}

// ListNativeTracks returns all indexed native tracks ordered cleanly.
func (s *Store) ListNativeTracks(ctx context.Context) ([]NativeTrack, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT `+nativeTrackCols+` FROM native_tracks ORDER BY album_id, disc, track, title COLLATE NOCASE`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []NativeTrack{}
	for rows.Next() {
		t, err := scanNativeTrack(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// GetNativeTrack returns one native track by id.
func (s *Store) GetNativeTrack(ctx context.Context, id string) (*NativeTrack, error) {
	t, err := scanNativeTrack(s.DB.QueryRowContext(ctx, `SELECT `+nativeTrackCols+` FROM native_tracks WHERE id = ?`, id))
	if err != nil {
		return nil, notFound(err)
	}
	return &t, nil
}

// NativeTracksByAlbum returns tracks of a native album ordered by disc/track.
func (s *Store) NativeTracksByAlbum(ctx context.Context, albumID string) ([]NativeTrack, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT `+nativeTrackCols+` FROM native_tracks WHERE album_id = ? ORDER BY disc, track, title COLLATE NOCASE`, albumID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []NativeTrack{}
	for rows.Next() {
		t, err := scanNativeTrack(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// NativeTrackCount returns the number of tracks in native_tracks.
func (s *Store) NativeTrackCount(ctx context.Context) int {
	var n int
	_ = s.DB.QueryRowContext(ctx, `SELECT COUNT(1) FROM native_tracks`).Scan(&n)
	return n
}

// ---- native stars & ratings (per person) ----

// SetNativeStar sets or clears a star for one user in the native library.
func (s *Store) SetNativeStar(ctx context.Context, uid int64, kind, itemID string, on bool) error {
	if on {
		_, err := s.DB.ExecContext(ctx, `INSERT INTO native_stars (user_id, kind, item_id, starred_at) VALUES (?,?,?,?)
			ON CONFLICT(user_id, kind, item_id) DO UPDATE SET starred_at = excluded.starred_at`, uid, kind, itemID, Now())
		return err
	}
	_, err := s.DB.ExecContext(ctx, `DELETE FROM native_stars WHERE user_id = ? AND kind = ? AND item_id = ?`, uid, kind, itemID)
	return err
}

// NativeStars returns a user's starred timestamps keyed by kind -> item_id -> starred_at.
func (s *Store) NativeStars(ctx context.Context, uid int64) (map[string]map[string]string, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT kind, item_id, starred_at FROM native_stars WHERE user_id = ?`, uid)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]map[string]string{"song": {}, "album": {}, "artist": {}}
	for rows.Next() {
		var kind, id, at string
		if err := rows.Scan(&kind, &id, &at); err != nil {
			return nil, err
		}
		if out[kind] == nil {
			out[kind] = map[string]string{}
		}
		out[kind][id] = at
	}
	return out, rows.Err()
}

// SetNativeRating sets or clears (0) a rating for one user in the native library.
func (s *Store) SetNativeRating(ctx context.Context, uid int64, kind, itemID string, rating int) error {
	if rating <= 0 {
		_, err := s.DB.ExecContext(ctx, `DELETE FROM native_ratings WHERE user_id = ? AND kind = ? AND item_id = ?`, uid, kind, itemID)
		return err
	}
	_, err := s.DB.ExecContext(ctx, `INSERT INTO native_ratings (user_id, kind, item_id, rating, updated_at) VALUES (?,?,?,?,?)
		ON CONFLICT(user_id, kind, item_id) DO UPDATE SET rating = excluded.rating, updated_at = excluded.updated_at`, uid, kind, itemID, rating, Now())
	return err
}

// NativeRatings returns a user's ratings keyed by kind -> item_id -> rating.
func (s *Store) NativeRatings(ctx context.Context, uid int64) (map[string]map[string]int, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT kind, item_id, rating FROM native_ratings WHERE user_id = ?`, uid)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]map[string]int{"song": {}, "album": {}, "artist": {}}
	for rows.Next() {
		var kind, id string
		var r int
		if err := rows.Scan(&kind, &id, &r); err != nil {
			return nil, err
		}
		if out[kind] == nil {
			out[kind] = map[string]int{}
		}
		out[kind][id] = r
	}
	return out, rows.Err()
}

// ---- native playlists (per person, optional public sharing within household) ----

// ListNativePlaylists lists all playlists visible to uid (their own + public household ones).
func (s *Store) ListNativePlaylists(ctx context.Context, uid int64) ([]NativePlaylist, error) {
	rows, err := s.DB.QueryContext(ctx, `
		SELECT p.id, p.user_id, COALESCE(NULLIF(u.name,''), u.email), p.name, p.comment, p.public, p.created_at, p.changed_at,
			(SELECT COUNT(1) FROM native_playlist_songs ps WHERE ps.playlist_id = p.id),
			(SELECT COALESCE(SUM(t.duration), 0) FROM native_playlist_songs ps JOIN native_tracks t ON t.id = ps.song_id WHERE ps.playlist_id = p.id),
			COALESCE((SELECT t.album_id FROM native_playlist_songs ps JOIN native_tracks t ON t.id = ps.song_id WHERE ps.playlist_id = p.id ORDER BY ps.position LIMIT 1), '')
		FROM native_playlists p
		JOIN users u ON u.id = p.user_id
		WHERE p.user_id = ? OR p.public = 1
		ORDER BY p.changed_at DESC`, uid)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []NativePlaylist{}
	for rows.Next() {
		var p NativePlaylist
		var pub int
		if err := rows.Scan(&p.ID, &p.UserID, &p.Owner, &p.Name, &p.Comment, &pub, &p.CreatedAt, &p.ChangedAt, &p.SongCount, &p.Duration, &p.CoverArt); err != nil {
			return nil, err
		}
		p.Public = pub == 1
		out = append(out, p)
	}
	return out, rows.Err()
}

// GetNativePlaylist returns one playlist visible to uid and its ordered song IDs.
func (s *Store) GetNativePlaylist(ctx context.Context, uid int64, id string) (*NativePlaylist, []string, error) {
	var p NativePlaylist
	var pub int
	err := s.DB.QueryRowContext(ctx, `
		SELECT p.id, p.user_id, COALESCE(NULLIF(u.name,''), u.email), p.name, p.comment, p.public, p.created_at, p.changed_at
		FROM native_playlists p
		JOIN users u ON u.id = p.user_id
		WHERE p.id = ? AND (p.user_id = ? OR p.public = 1)`, id, uid).
		Scan(&p.ID, &p.UserID, &p.Owner, &p.Name, &p.Comment, &pub, &p.CreatedAt, &p.ChangedAt)
	if err != nil {
		return nil, nil, notFound(err)
	}
	p.Public = pub == 1

	rows, err := s.DB.QueryContext(ctx, `SELECT song_id FROM native_playlist_songs WHERE playlist_id = ? ORDER BY position`, id)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	ids := []string{}
	for rows.Next() {
		var sid string
		if err := rows.Scan(&sid); err != nil {
			return nil, nil, err
		}
		ids = append(ids, sid)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	p.SongCount = len(ids)
	return &p, ids, nil
}

// CreateOrReplaceNativePlaylist creates a new playlist (id == "") or replaces an existing one's tracks (owner only).
func (s *Store) CreateOrReplaceNativePlaylist(ctx context.Context, uid int64, id, name string, songIDs []string) (*NativePlaylist, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	now := Now()
	if id == "" {
		id = "np_" + RandomToken(10)
		if _, err := tx.ExecContext(ctx, `INSERT INTO native_playlists (id, user_id, name, created_at, changed_at) VALUES (?,?,?,?,?)`,
			id, uid, strings.TrimSpace(name), now, now); err != nil {
			return nil, err
		}
	} else {
		var owner int64
		if err := tx.QueryRowContext(ctx, `SELECT user_id FROM native_playlists WHERE id = ?`, id).Scan(&owner); err != nil {
			return nil, notFound(err)
		}
		if owner != uid {
			return nil, ErrNotFound
		}
		if strings.TrimSpace(name) != "" {
			if _, err := tx.ExecContext(ctx, `UPDATE native_playlists SET name = ?, changed_at = ? WHERE id = ?`, strings.TrimSpace(name), now, id); err != nil {
				return nil, err
			}
		} else {
			if _, err := tx.ExecContext(ctx, `UPDATE native_playlists SET changed_at = ? WHERE id = ?`, now, id); err != nil {
				return nil, err
			}
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM native_playlist_songs WHERE playlist_id = ?`, id); err != nil {
			return nil, err
		}
	}
	if len(songIDs) > 0 {
		ins, err := tx.PrepareContext(ctx, `INSERT INTO native_playlist_songs (playlist_id, position, song_id) VALUES (?,?,?)`)
		if err != nil {
			return nil, err
		}
		for i, sid := range songIDs {
			if _, err := ins.ExecContext(ctx, id, i, sid); err != nil {
				ins.Close()
				return nil, err
			}
		}
		ins.Close()
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	p, _, err := s.GetNativePlaylist(ctx, uid, id)
	return p, err
}

// UpdateNativePlaylist mutates metadata and/or appends/removes tracks by index (owner only).
func (s *Store) UpdateNativePlaylist(ctx context.Context, uid int64, id string, name, comment *string, public *bool, add []string, removeIdx []int) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var owner int64
	if err := tx.QueryRowContext(ctx, `SELECT user_id FROM native_playlists WHERE id = ?`, id).Scan(&owner); err != nil {
		return notFound(err)
	}
	if owner != uid {
		return ErrNotFound
	}
	sets := []string{"changed_at = ?"}
	args := []any{Now()}
	if name != nil {
		sets = append(sets, "name = ?")
		args = append(args, strings.TrimSpace(*name))
	}
	if comment != nil {
		sets = append(sets, "comment = ?")
		args = append(args, *comment)
	}
	if public != nil {
		sets = append(sets, "public = ?")
		args = append(args, boolInt(*public))
	}
	args = append(args, id)
	if _, err := tx.ExecContext(ctx, fmt.Sprintf(`UPDATE native_playlists SET %s WHERE id = ?`, strings.Join(sets, ", ")), args...); err != nil {
		return err
	}
	if len(removeIdx) > 0 || len(add) > 0 {
		rows, err := tx.QueryContext(ctx, `SELECT song_id FROM native_playlist_songs WHERE playlist_id = ? ORDER BY position`, id)
		if err != nil {
			return err
		}
		var cur []string
		for rows.Next() {
			var sid string
			if err := rows.Scan(&sid); err != nil {
				rows.Close()
				return err
			}
			cur = append(cur, sid)
		}
		rows.Close()
		if len(removeIdx) > 0 {
			rm := map[int]bool{}
			for _, idx := range removeIdx {
				rm[idx] = true
			}
			kept := cur[:0]
			for i, sid := range cur {
				if !rm[i] {
					kept = append(kept, sid)
				}
			}
			cur = kept
		}
		cur = append(cur, add...)
		if _, err := tx.ExecContext(ctx, `DELETE FROM native_playlist_songs WHERE playlist_id = ?`, id); err != nil {
			return err
		}
		if len(cur) > 0 {
			ins, err := tx.PrepareContext(ctx, `INSERT INTO native_playlist_songs (playlist_id, position, song_id) VALUES (?,?,?)`)
			if err != nil {
				return err
			}
			for i, sid := range cur {
				if _, err := ins.ExecContext(ctx, id, i, sid); err != nil {
					ins.Close()
					return err
				}
			}
			ins.Close()
		}
	}
	return tx.Commit()
}

// DeleteNativePlaylist deletes a playlist owned by uid.
func (s *Store) DeleteNativePlaylist(ctx context.Context, uid int64, id string) error {
	res, err := s.DB.ExecContext(ctx, `DELETE FROM native_playlists WHERE id = ? AND user_id = ?`, id, uid)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// ---- native play queue (per person, Subsonic savePlayQueue/getPlayQueue) ----

// SaveNativePlayQueue stores a user's Subsonic play queue.
func (s *Store) SaveNativePlayQueue(ctx context.Context, uid int64, currentID string, positionMS int64, songIDs []string, changedBy string) error {
	b, _ := json.Marshal(songIDs)
	_, err := s.DB.ExecContext(ctx, `INSERT INTO native_play_queues (user_id, current_id, position_ms, song_ids, changed_by, changed_at) VALUES (?,?,?,?,?,?)
		ON CONFLICT(user_id) DO UPDATE SET current_id=excluded.current_id, position_ms=excluded.position_ms, song_ids=excluded.song_ids, changed_by=excluded.changed_by, changed_at=excluded.changed_at`,
		uid, currentID, positionMS, string(b), changedBy, Now())
	return err
}

// GetNativePlayQueue loads a user's saved play queue.
func (s *Store) GetNativePlayQueue(ctx context.Context, uid int64) (*NativePlayQueue, error) {
	var q NativePlayQueue
	var raw string
	err := s.DB.QueryRowContext(ctx, `SELECT current_id, position_ms, song_ids, changed_by, changed_at FROM native_play_queues WHERE user_id = ?`, uid).
		Scan(&q.CurrentID, &q.PositionMS, &raw, &q.ChangedBy, &q.ChangedAt)
	if err != nil {
		return nil, notFound(err)
	}
	_ = json.Unmarshal([]byte(raw), &q.SongIDs)
	return &q, nil
}

// ---- native music sources (multiple read-in-place folders) ----

// ListNativeSources returns all configured extra music folders with their current song counts.
func (s *Store) ListNativeSources(ctx context.Context) ([]NativeSource, error) {
	rows, err := s.DB.QueryContext(ctx, `
		SELECT s.id, s.name, s.path, s.enabled, s.last_scan, s.last_error, s.created_at, s.updated_at,
			(SELECT COUNT(1) FROM native_tracks t WHERE t.source_id = s.id)
		FROM native_sources s
		ORDER BY s.created_at, s.name COLLATE NOCASE`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []NativeSource{}
	for rows.Next() {
		var src NativeSource
		var en int
		if err := rows.Scan(&src.ID, &src.Name, &src.Path, &en, &src.LastScan, &src.LastError, &src.CreatedAt, &src.UpdatedAt, &src.Songs); err != nil {
			return nil, err
		}
		src.Enabled = en == 1
		out = append(out, src)
	}
	return out, rows.Err()
}

// GetNativeSource returns one configured extra music source by ID.
func (s *Store) GetNativeSource(ctx context.Context, id string) (*NativeSource, error) {
	var src NativeSource
	var en int
	err := s.DB.QueryRowContext(ctx, `
		SELECT s.id, s.name, s.path, s.enabled, s.last_scan, s.last_error, s.created_at, s.updated_at,
			(SELECT COUNT(1) FROM native_tracks t WHERE t.source_id = s.id)
		FROM native_sources s WHERE s.id = ?`, id).
		Scan(&src.ID, &src.Name, &src.Path, &en, &src.LastScan, &src.LastError, &src.CreatedAt, &src.UpdatedAt, &src.Songs)
	if err != nil {
		return nil, notFound(err)
	}
	src.Enabled = en == 1
	return &src, nil
}

// CreateNativeSource inserts a new extra music folder source.
func (s *Store) CreateNativeSource(ctx context.Context, name, path string) (*NativeSource, error) {
	id := "src_" + RandomToken(8)
	now := Now()
	_, err := s.DB.ExecContext(ctx, `INSERT INTO native_sources (id, name, path, enabled, created_at, updated_at) VALUES (?,?,?,1,?,?)`,
		id, strings.TrimSpace(name), path, now, now)
	if err != nil {
		return nil, conflict(err)
	}
	return s.GetNativeSource(ctx, id)
}

// UpdateNativeSource updates a source's display name, path, or enabled state.
func (s *Store) UpdateNativeSource(ctx context.Context, id string, name *string, enabled *bool) (*NativeSource, error) {
	sets := []string{"updated_at = ?"}
	args := []any{Now()}
	if name != nil {
		sets = append(sets, "name = ?")
		args = append(args, strings.TrimSpace(*name))
	}
	if enabled != nil {
		sets = append(sets, "enabled = ?")
		args = append(args, boolInt(*enabled))
	}
	args = append(args, id)
	res, err := s.DB.ExecContext(ctx, fmt.Sprintf(`UPDATE native_sources SET %s WHERE id = ?`, strings.Join(sets, ", ")), args...)
	if err != nil {
		return nil, conflict(err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, ErrNotFound
	}
	return s.GetNativeSource(ctx, id)
}

// SetNativeSourceScan updates a source's last scan time and error status.
func (s *Store) SetNativeSourceScan(ctx context.Context, id, lastScan, lastErr string) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE native_sources SET last_scan = CASE WHEN ? <> '' THEN ? ELSE last_scan END, last_error = ?, updated_at = ? WHERE id = ?`,
		lastScan, lastScan, lastErr, Now(), id)
	return err
}

// DeleteNativeSource removes a source and its indexed tracks (never touching files on disk).
func (s *Store) DeleteNativeSource(ctx context.Context, id string) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `DELETE FROM native_tracks WHERE source_id = ?`, id); err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `DELETE FROM native_sources WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return tx.Commit()
}

// DeleteNativeTracksBySource removes indexed tracks belonging to a source (e.g. when disabled).
func (s *Store) DeleteNativeTracksBySource(ctx context.Context, sourceID string) error {
	_, err := s.DB.ExecContext(ctx, `DELETE FROM native_tracks WHERE source_id = ?`, sourceID)
	return err
}

// NativePrimaryTrackCount returns the number of tracks in the primary MUSIC_DIR (source_id = ”).
func (s *Store) NativePrimaryTrackCount(ctx context.Context) int {
	var n int
	_ = s.DB.QueryRowContext(ctx, `SELECT COUNT(1) FROM native_tracks WHERE source_id = ''`).Scan(&n)
	return n
}
