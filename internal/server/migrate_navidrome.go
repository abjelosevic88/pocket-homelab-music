package server

import (
	"context"
	"net/http"
	"path/filepath"
	"strings"

	"github.com/abjelosevic88/pocket-homelab-music/internal/native"
	"github.com/abjelosevic88/pocket-homelab-music/internal/store"
	"github.com/abjelosevic88/pocket-homelab-music/internal/subsonic"
)

// ---- One-click migration from Navidrome to the built-in Pocket library ----
//
// Pulls playlists, loves (stars) and ratings over the Subsonic API from either:
//   1. the person's already-connected Navidrome account (Settings → Library), or
//   2. credentials entered once on the empty-library Home screen ("Import from Navidrome").
//
// Matches tracks against Pocket Music's native_tracks by exact relative path,
// suffix path, or normalized (artist, album, title) / (artist, title), switches
// the user to the built-in Pocket library, relinks all listens to the new native
// IDs, and refreshes smart playlists. Navidrome itself is never modified.

func (s *Server) handleMigrateNavidromePreview(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	u := userFrom(ctx)
	if !s.nativeAvailable() {
		writeJSON(w, http.StatusOK, map[string]any{"ready": false, "detail": "MUSIC_DIR is not configured on this server"})
		return
	}
	mc, err := s.musicFor(ctx, u)
	if err != nil || mc.native {
		writeJSON(w, http.StatusOK, map[string]any{"ready": true, "connected_navidrome": false, "music_dir": s.cfg.MusicDir})
		return
	}
	pls, _ := mc.c.Playlists(ctx)
	mixPls := map[string]bool{}
	for _, id := range s.mixPlaylists(ctx, u.ID) {
		mixPls[id] = true
	}
	smart, _ := s.store.ListSmart(ctx, u.ID)
	smartIDs := map[string]bool{}
	for _, sp := range smart {
		if sp.PlaylistID != "" {
			smartIDs[sp.PlaylistID] = true
		}
	}
	ownedPlaylists := 0
	for _, p := range pls {
		if mixPls[p.ID] || smartIDs[p.ID] {
			continue
		}
		if p.Owner == "" || strings.EqualFold(p.Owner, mc.account) {
			ownedPlaylists++
		}
	}
	sAr, sAl, sSo, _ := mc.c.Starred(ctx)
	var listens, rated int
	_ = s.store.DB.QueryRowContext(ctx, `SELECT COUNT(1) FROM listens WHERE user_id = ?`, u.ID).Scan(&listens)
	_ = s.store.DB.QueryRowContext(ctx, `SELECT COUNT(1) FROM songs WHERE user_id = ? AND rating > 0`, u.ID).Scan(&rated)

	writeJSON(w, http.StatusOK, map[string]any{
		"ready":               true,
		"connected_navidrome": true,
		"music_dir":           s.cfg.MusicDir,
		"playlists":           ownedPlaylists,
		"starred_songs":       len(sSo),
		"starred_albums":      len(sAl),
		"starred_artists":     len(sAr),
		"rated":               rated,
		"listens":             listens,
		"smart_playlists":     len(smart),
	})
}

func (s *Server) handleMigrateNavidrome(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	u := userFrom(ctx)
	if !s.nativeAvailable() {
		writeErr(w, http.StatusConflict, "the built-in Pocket library requires MUSIC_DIR to be configured")
		return
	}

	var in struct {
		URL      string `json:"url"`
		Username string `json:"username"`
		Password string `json:"password"`
		Scan     *bool  `json:"scan"`
	}
	_ = decode(r, &in)

	var src musicClient
	var account string
	usingCurrent := false

	in.URL = strings.TrimRight(strings.TrimSpace(in.URL), "/")
	in.Username = strings.TrimSpace(in.Username)
	if in.URL != "" || in.Username != "" || in.Password != "" {
		base := firstNonEmpty(in.URL, s.cfg.NavidromeURL)
		if base == "" {
			writeErr(w, http.StatusBadRequest, "enter your Navidrome server address")
			return
		}
		if err := validServerURL(base); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		if in.Username == "" || in.Password == "" {
			writeErr(w, http.StatusBadRequest, "enter your Navidrome username and password")
			return
		}
		cl := subsonic.New(base, in.Username, in.Password)
		if _, _, err := cl.Ping(ctx); err != nil {
			writeErr(w, http.StatusBadRequest, "could not connect to Navidrome: "+err.Error())
			return
		}
		src = cl
		account = in.Username
	} else {
		mc, err := s.musicFor(ctx, u)
		if err != nil {
			writeErr(w, http.StatusBadRequest, "no Navidrome connection: enter your Navidrome address, username and password")
			return
		}
		if mc.native {
			writeErr(w, http.StatusBadRequest, "enter your Navidrome server address, username and password to import from it")
			return
		}
		src = mc.c
		account = mc.account
		usingCurrent = true
	}

	// 1. Collect ratings from the user's current Navidrome-backed index before we overwrite it.
	type ratedSong struct {
		path, title, artist, album string
		rating                     int
	}
	var ratedSongs []ratedSong
	if usingCurrent {
		if rows, err := s.store.DB.QueryContext(ctx, `SELECT path, title, artist, album, rating FROM songs WHERE user_id = ? AND rating > 0`, u.ID); err == nil {
			for rows.Next() {
				var rs ratedSong
				if rows.Scan(&rs.path, &rs.title, &rs.artist, &rs.album, &rs.rating) == nil {
					ratedSongs = append(ratedSongs, rs)
				}
			}
			rows.Close()
		}
	}

	// 2. Pull starred items & owned playlists from Navidrome.
	starArtists, starAlbums, starSongs, err := src.Starred(ctx)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "could not read starred items from Navidrome: "+err.Error())
		return
	}

	rawPlaylists, err := src.Playlists(ctx)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "could not read playlists from Navidrome: "+err.Error())
		return
	}
	mixPls := map[string]bool{}
	for _, id := range s.mixPlaylists(ctx, u.ID) {
		mixPls[id] = true
	}
	smart, _ := s.store.ListSmart(ctx, u.ID)
	smartIDs := map[string]bool{}
	for _, sp := range smart {
		if sp.PlaylistID != "" {
			smartIDs[sp.PlaylistID] = true
		}
	}
	var fetchedPlaylists []*subsonic.PlaylistWithSongs
	for _, p := range rawPlaylists {
		if mixPls[p.ID] || smartIDs[p.ID] {
			continue
		}
		if p.Owner != "" && account != "" && !strings.EqualFold(p.Owner, account) {
			continue
		}
		if full, perr := src.Playlist(ctx, p.ID); perr == nil {
			fetchedPlaylists = append(fetchedPlaylists, full)
		}
	}

	// 3. Ensure native_tracks is scanned from MUSIC_DIR (+ any extra sources).
	doScan := s.store.NativeTrackCount(ctx) == 0
	if in.Scan != nil {
		doScan = *in.Scan
	}
	if doScan {
		if _, err := s.native.Scan(ctx); err != nil {
			writeErr(w, http.StatusInternalServerError, "scan music folder failed: "+err.Error())
			return
		}
	}

	tracks, err := s.store.ListNativeTracks(ctx)
	if err != nil {
		s.fail(w, err, "list native tracks")
		return
	}

	// Build smart matchers over native_tracks so files match even if Navidrome used a different mount path.
	byID := map[string]store.NativeTrack{}
	byPath := map[string]store.NativeTrack{}
	byBase := map[string]store.NativeTrack{}
	byFullMeta := map[string]store.NativeTrack{}
	byShortMeta := map[string]store.NativeTrack{}
	albumByKey := map[string]string{}
	artistByKey := map[string]string{}

	for _, t := range tracks {
		byID[t.ID] = t
		plain := t.RelPath
		if strings.HasPrefix(plain, "@") {
			if _, rest, ok := strings.Cut(plain[1:], "/"); ok {
				plain = rest
			}
		}
		byPath[strings.ToLower(plain)] = t
		byBase[strings.ToLower(filepath.Base(plain))] = t
		byFullMeta[metaKey(t.Artist, t.Album, t.Title)] = t
		byShortMeta[metaKey(t.Artist, "", t.Title)] = t
		albumByKey[metaKey(t.AlbumArtist, t.Album, "")] = t.AlbumID
		albumByKey[metaKey(t.Artist, t.Album, "")] = t.AlbumID
		artistByKey[store.Fold(t.AlbumArtist)] = t.AlbumArtistID
		artistByKey[store.Fold(t.Artist)] = t.ArtistID
	}

	matchSong := func(path, artist, album, title string) (store.NativeTrack, bool) {
		p := filepath.ToSlash(strings.TrimLeft(strings.TrimSpace(path), "/"))
		if p != "" {
			if t, ok := byID[native.TrackID(p)]; ok {
				return t, true
			}
			if t, ok := byPath[strings.ToLower(p)]; ok {
				return t, true
			}
		}
		if t, ok := byFullMeta[metaKey(artist, album, title)]; ok {
			return t, true
		}
		if t, ok := byShortMeta[metaKey(artist, "", title)]; ok {
			return t, true
		}
		if p != "" {
			if t, ok := byBase[strings.ToLower(filepath.Base(p))]; ok {
				return t, true
			}
		}
		return store.NativeTrack{}, false
	}

	// 4. Import stars (songs, albums, artists) & ratings.
	starsMigrated := 0
	for _, so := range starSongs {
		if t, ok := matchSong(so.Path, firstNonEmpty(so.DisplayArtist, so.Artist), so.Album, so.Title); ok {
			if err := s.store.SetNativeStar(ctx, u.ID, "song", t.ID, true); err == nil {
				starsMigrated++
			}
		}
	}
	for _, al := range starAlbums {
		if id, ok := albumByKey[metaKey(firstNonEmpty(al.DisplayArtist, al.Artist), al.Name, "")]; ok && id != "" {
			if err := s.store.SetNativeStar(ctx, u.ID, "album", id, true); err == nil {
				starsMigrated++
			}
		}
	}
	for _, ar := range starArtists {
		if id, ok := artistByKey[store.Fold(ar.Name)]; ok && id != "" {
			if err := s.store.SetNativeStar(ctx, u.ID, "artist", id, true); err == nil {
				starsMigrated++
			}
		}
	}

	ratingsMigrated := 0
	for _, rs := range ratedSongs {
		if t, ok := matchSong(rs.path, rs.artist, rs.album, rs.title); ok {
			if err := s.store.SetNativeRating(ctx, u.ID, "song", t.ID, rs.rating); err == nil {
				ratingsMigrated++
			}
		}
	}

	// 5. Import playlists (updating by name if re-run so there are no duplicates).
	existingPls, _ := s.store.ListNativePlaylists(ctx, u.ID)
	existingByName := map[string]string{}
	for _, ep := range existingPls {
		if ep.UserID == u.ID {
			existingByName[strings.ToLower(strings.TrimSpace(ep.Name))] = ep.ID
		}
	}

	playlistsMigrated := 0
	tracksMatched := 0
	tracksMissing := 0
	for _, pl := range fetchedPlaylists {
		var matchedIDs []string
		for _, e := range pl.Entry {
			if t, ok := matchSong(e.Path, firstNonEmpty(e.DisplayArtist, e.Artist), e.Album, e.Title); ok {
				matchedIDs = append(matchedIDs, t.ID)
				tracksMatched++
			} else {
				tracksMissing++
			}
		}
		targetID := existingByName[strings.ToLower(strings.TrimSpace(pl.Name))]
		saved, err := s.store.CreateOrReplaceNativePlaylist(ctx, u.ID, targetID, pl.Name, matchedIDs)
		if err != nil {
			continue
		}
		if pl.Comment != "" || pl.Public {
			c, pub := pl.Comment, pl.Public
			_ = s.store.UpdateNativePlaylist(ctx, u.ID, saved.ID, nil, &c, &pub, nil, nil)
		}
		existingByName[strings.ToLower(strings.TrimSpace(pl.Name))] = saved.ID
		playlistsMigrated++
	}

	// 6. Switch the person's connection to native and rebuild their index synchronously.
	if err := s.store.SaveConnection(ctx, &store.Connection{UserID: u.ID, Kind: "native", ServerType: "Pocket Music", ServerVersion: Version}); err != nil {
		s.fail(w, err, "save native connection")
		return
	}
	if err := s.syncUser(ctx, u.ID, true); err != nil {
		s.fail(w, err, "sync native index")
		return
	}

	// 7. Relink ALL listens (including ones still referencing old Navidrome IDs).
	listensRelinked := s.relinkAllListensToNative(ctx, u.ID, tracks)

	// 8. Refresh smart playlists directly into native_playlists.
	smartRefreshed := 0
	for i := range smart {
		smart[i].PlaylistID = "" // create fresh native playlist backing
		if err := s.refreshSmart(ctx, u, &smart[i]); err == nil {
			smartRefreshed++
		}
	}

	s.livePlaylists(u.ID, "updated", nil, 0)
	s.log.Info("migrated user from navidrome to native library",
		"user", u.Email, "songs", len(tracks), "playlists", playlistsMigrated,
		"tracks_matched", tracksMatched, "tracks_missing", tracksMissing,
		"stars", starsMigrated, "ratings", ratingsMigrated, "listens_relinked", listensRelinked)

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":                      true,
		"songs":                   len(tracks),
		"playlists_migrated":      playlistsMigrated,
		"playlist_tracks_matched": tracksMatched,
		"playlist_tracks_missing": tracksMissing,
		"stars_migrated":          starsMigrated,
		"ratings_migrated":        ratingsMigrated,
		"listens_relinked":        listensRelinked,
		"smart_refreshed":         smartRefreshed,
	})
}

func metaKey(artist, album, title string) string {
	return store.Fold(artist) + "\x00" + store.Fold(album) + "\x00" + store.Fold(title)
}

// relinkAllListensToNative updates any listen whose song_id is not a current
// native track ID by matching normalized (artist, album, title) or (artist, title).
func (s *Server) relinkAllListensToNative(ctx context.Context, uid int64, tracks []store.NativeTrack) int {
	have := make(map[string]bool, len(tracks))
	byFull := make(map[string]store.NativeTrack, len(tracks))
	byShort := make(map[string]store.NativeTrack, len(tracks))
	for _, t := range tracks {
		have[t.ID] = true
		k1 := metaKey(t.Artist, t.Album, t.Title)
		if _, ok := byFull[k1]; !ok {
			byFull[k1] = t
		}
		k2 := metaKey(t.Artist, "", t.Title)
		if _, ok := byShort[k2]; !ok {
			byShort[k2] = t
		}
	}

	type lrow struct {
		id                   int64
		sid, title, art, alb string
	}
	rows, err := s.store.DB.QueryContext(ctx, `SELECT id, song_id, title, artist, album FROM listens WHERE user_id = ?`, uid)
	if err != nil {
		return 0
	}
	var todo []lrow
	for rows.Next() {
		var r lrow
		if rows.Scan(&r.id, &r.sid, &r.title, &r.art, &r.alb) == nil && !have[r.sid] {
			todo = append(todo, r)
		}
	}
	rows.Close()
	if len(todo) == 0 {
		return 0
	}

	tx, err := s.store.DB.BeginTx(ctx, nil)
	if err != nil {
		return 0
	}
	defer func() { _ = tx.Rollback() }()
	stmt, err := tx.PrepareContext(ctx, `UPDATE listens SET song_id = ?, album_id = ?, artist_id = ? WHERE id = ?`)
	if err != nil {
		return 0
	}
	defer stmt.Close()
	relinked := 0
	for _, r := range todo {
		t, ok := byFull[metaKey(r.art, r.alb, r.title)]
		if !ok {
			t, ok = byShort[metaKey(r.art, "", r.title)]
		}
		if ok {
			if _, err := stmt.ExecContext(ctx, t.ID, t.AlbumID, firstNonEmpty(t.ArtistID, t.AlbumArtistID), r.id); err == nil {
				relinked++
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return 0
	}
	return relinked
}
