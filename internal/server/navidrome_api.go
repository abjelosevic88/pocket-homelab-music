package server

import (
	"context"
	"crypto/hmac"
	"crypto/md5"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/abjelosevic88/pocket-homelab-music/internal/store"
	"github.com/abjelosevic88/pocket-homelab-music/internal/subsonic"
)

// ---- Navidrome API compatibility layer (/auth/login, /ping, /api/*) ----
//
// Allows Navidrome-native clients (Feishin, Supersonic, Symfonium, Sonixd,
// scripts, Homepage widgets) to connect directly to Pocket Music as if it
// were a Navidrome server — using the same app username & password from
// Settings → Phone & car apps. Can be toggled on/off in Settings → Phone &
// car apps (box-wide setting navidrome_api).
//
// Media streams, covers, stars, ratings and scrobbles continue through
// /rest/* using the subsonicSalt/subsonicToken returned by POST /auth/login.

type ndClaims struct {
	Sub string `json:"sub"` // app username
	UID int64  `json:"uid"` // Pocket Music user ID
	Adm bool   `json:"adm"`
	Iss string `json:"iss"`
	Iat int64  `json:"iat"`
	Exp int64  `json:"exp"`
}

func (s *Server) navidromeAPIEnabled(ctx context.Context) bool {
	st, err := s.store.GetSettings(ctx, 0)
	if err != nil {
		return true
	}
	return st.NavidromeAPI
}

func (s *Server) signNDToken(c ndClaims) (string, error) {
	key, err := s.secretKey()
	if err != nil {
		return "", err
	}
	hdr := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"HS256","typ":"JWT"}`))
	payBytes, err := json.Marshal(c)
	if err != nil {
		return "", err
	}
	pay := base64.RawURLEncoding.EncodeToString(payBytes)
	body := hdr + "." + pay
	m := hmac.New(sha256.New, key)
	m.Write([]byte("nd-jwt:" + body))
	sig := base64.RawURLEncoding.EncodeToString(m.Sum(nil))
	return body + "." + sig, nil
}

func (s *Server) verifyNDToken(tok string) (*ndClaims, error) {
	parts := strings.Split(tok, ".")
	if len(parts) != 3 {
		return nil, errors.New("malformed token")
	}
	key, err := s.secretKey()
	if err != nil {
		return nil, err
	}
	body := parts[0] + "." + parts[1]
	m := hmac.New(sha256.New, key)
	m.Write([]byte("nd-jwt:" + body))
	want := base64.RawURLEncoding.EncodeToString(m.Sum(nil))
	if subtle.ConstantTimeCompare([]byte(want), []byte(parts[2])) != 1 {
		return nil, errors.New("bad signature")
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, err
	}
	var c ndClaims
	if err := json.Unmarshal(raw, &c); err != nil {
		return nil, err
	}
	if c.Exp > 0 && time.Now().Unix() > c.Exp {
		return nil, errors.New("token expired")
	}
	return &c, nil
}

func (s *Server) requireNavidromeEnabled(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.navidromeAPIEnabled(r.Context()) {
			writeErr(w, http.StatusNotFound, "Navidrome API is disabled in Settings → Phone & car apps")
			return
		}
		w.Header().Set("Access-Control-Expose-Headers", "X-Total-Count, X-ND-Authorization")
		next.ServeHTTP(w, r)
	})
}

func (s *Server) requireNavidromeAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw := r.Header.Get("X-ND-Authorization")
		if raw == "" {
			raw = r.Header.Get("Authorization")
		}
		tok := strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(raw, "Bearer "), "bearer "))
		if tok == "" {
			tok = strings.TrimSpace(r.URL.Query().Get("jwt"))
		}
		if tok == "" {
			writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "missing authorization token"})
			return
		}
		claims, err := s.verifyNDToken(tok)
		if err != nil {
			writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "invalid or expired token"})
			return
		}
		// Ensure the app login has not been revoked
		login, err := s.store.GetSubsonicLogin(r.Context(), claims.UID)
		if err != nil || !strings.EqualFold(login.Username, claims.Sub) {
			writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "app login was revoked"})
			return
		}
		u, err := s.store.GetUser(r.Context(), claims.UID)
		if err != nil {
			writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "user not found"})
			return
		}
		if s.touchDue(u.ID) {
			client := trim(firstNonEmpty(r.Header.Get("X-ND-Client-Unique-Id"), r.UserAgent()), 60)
			if client == "" {
				client = "Navidrome app"
			}
			go s.store.TouchSubsonicLogin(context.Background(), u.ID, client)
		}
		ctx := context.WithValue(r.Context(), userKey, u)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// handleNDPing answers Navidrome's GET /ping health check.
func (s *Server) handleNDPing(w http.ResponseWriter, r *http.Request) {
	if !s.navidromeAPIEnabled(r.Context()) {
		writeErr(w, http.StatusNotFound, "not found")
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte("ok"))
}

// handleNDLogin authenticates a Navidrome client with a Pocket Music app login
// (Settings → Phone & car apps) and returns JWT + Subsonic salt/token.
func (s *Server) handleNDLogin(w http.ResponseWriter, r *http.Request) {
	if !s.navidromeAPIEnabled(r.Context()) {
		writeErr(w, http.StatusNotFound, "Navidrome API is disabled in Settings → Phone & car apps")
		return
	}
	var in struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := decode(r, &in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid json"})
		return
	}
	name := strings.TrimSpace(in.Username)
	if name == "" || in.Password == "" {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "username and password are required"})
		return
	}
	if gatewayFailures.blocked(strings.ToLower(name)) {
		writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": "too many wrong passwords; wait 15 minutes"})
		return
	}
	ctx := r.Context()
	login, err := s.store.SubsonicLoginByName(ctx, name)
	if err != nil {
		gatewayFailures.add(strings.ToLower(name))
		time.Sleep(300 * time.Millisecond)
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "wrong username or password"})
		return
	}
	secret, err := s.open(login.Secret)
	if err != nil || subtle.ConstantTimeCompare([]byte(in.Password), []byte(secret)) != 1 {
		gatewayFailures.add(strings.ToLower(name))
		time.Sleep(300 * time.Millisecond)
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "wrong username or password"})
		return
	}
	u, err := s.store.GetUser(ctx, login.UserID)
	if err != nil {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "user not found"})
		return
	}

	now := time.Now()
	tok, err := s.signNDToken(ndClaims{
		Sub: login.Username,
		UID: u.ID,
		Adm: u.Role == "admin",
		Iss: "ND",
		Iat: now.Unix(),
		Exp: now.Add(30 * 24 * time.Hour).Unix(),
	})
	if err != nil {
		s.fail(w, err, "sign token")
		return
	}
	salt := store.RandomToken(6)
	h := md5.Sum([]byte(secret + salt))
	subTok := hex.EncodeToString(h[:])

	go s.store.TouchSubsonicLogin(context.Background(), u.ID, "Navidrome app")
	w.Header().Set("X-ND-Authorization", tok)
	writeJSON(w, http.StatusOK, map[string]any{
		"id":            strconv.FormatInt(u.ID, 10),
		"name":          firstNonEmpty(u.Name, login.Username),
		"username":      login.Username,
		"isAdmin":       u.Role == "admin",
		"token":         tok,
		"subsonicSalt":  salt,
		"subsonicToken": subTok,
	})
}

func (s *Server) handleNDKeepalive(w http.ResponseWriter, r *http.Request) {
	u := userFrom(r.Context())
	if login, err := s.store.GetSubsonicLogin(r.Context(), u.ID); err == nil {
		now := time.Now()
		if tok, err := s.signNDToken(ndClaims{
			Sub: login.Username, UID: u.ID, Adm: u.Role == "admin",
			Iss: "ND", Iat: now.Unix(), Exp: now.Add(30 * 24 * time.Hour).Unix(),
		}); err == nil {
			w.Header().Set("X-ND-Authorization", tok)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"response": "ok", "id": "1"})
}

func ndPage(r *http.Request) (start, limit int, sortField string, desc bool) {
	q := r.URL.Query()
	start = max(atoiDef(q.Get("_start"), 0), 0)
	end := atoiDef(q.Get("_end"), -1)
	if end >= start {
		limit = end - start
	} else {
		limit = 100
	}
	if limit > 5000 {
		limit = 5000
	}
	sortField = q.Get("_sort")
	desc = strings.EqualFold(q.Get("_order"), "DESC")
	return
}

func ndWriteList(w http.ResponseWriter, total int, items any) {
	w.Header().Set("X-Total-Count", strconv.Itoa(total))
	writeJSON(w, http.StatusOK, items)
}

// ---- /api/song ----

func (s *Server) handleNDSongs(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	uid := actorID(ctx)
	q := r.URL.Query()
	start, limit, sortField, desc := ndPage(r)

	var where []string
	var args []any
	if ids := q["id"]; len(ids) > 0 {
		ph := strings.Repeat("?,", len(ids))
		where = append(where, "id IN ("+ph[:len(ph)-1]+")")
		for _, id := range ids {
			args = append(args, id)
		}
	}
	if v := q.Get("album_id"); v != "" {
		where = append(where, "album_id = ?")
		args = append(args, v)
	}
	if v := q.Get("artist_id"); v != "" {
		where = append(where, "(artist_id = ? OR album_artist_id = ?)")
		args = append(args, v, v)
	}
	if v := q.Get("album_artist_id"); v != "" {
		where = append(where, "album_artist_id = ?")
		args = append(args, v)
	}
	if v := q.Get("genre_id"); v != "" {
		where = append(where, "genres LIKE ?")
		args = append(args, "%|"+v+"|%")
	}
	if q.Get("starred") == "true" {
		where = append(where, "starred_at <> ''")
	}
	if y := atoiDef(q.Get("year"), 0); y > 0 {
		where = append(where, "year = ?")
		args = append(args, y)
	}
	if v := strings.TrimSpace(q.Get("title")); v != "" {
		like := "%" + v + "%"
		where = append(where, "(title LIKE ? OR artist LIKE ? OR album LIKE ?)")
		args = append(args, like, like, like)
	}

	songs, err := s.store.QuerySongs(ctx, uid, strings.Join(where, " AND "), "album_id, disc, track", 0, args...)
	if err != nil {
		s.fail(w, err, "nd songs")
		return
	}
	s.store.FillSongPlays(ctx, uid, songs)

	sort.SliceStable(songs, func(i, j int) bool {
		a, b := songs[i], songs[j]
		var less bool
		switch sortField {
		case "title", "order_title":
			less = strings.ToLower(a.Title) < strings.ToLower(b.Title)
		case "album":
			less = strings.ToLower(a.Album) < strings.ToLower(b.Album)
		case "artist":
			less = strings.ToLower(a.Artist) < strings.ToLower(b.Artist)
		case "albumArtist", "album_artist":
			less = strings.ToLower(a.AlbumArtist) < strings.ToLower(b.AlbumArtist)
		case "year":
			less = a.Year < b.Year
		case "duration":
			less = a.Duration < b.Duration
		case "playCount", "play_count":
			less = a.Plays < b.Plays
		case "playDate", "play_date":
			less = a.LastPlayed < b.LastPlayed
		case "rating":
			less = a.Rating < b.Rating
		case "starred", "starredAt", "starred_at":
			less = a.StarredAt < b.StarredAt
		case "createdAt", "created_at", "recently_added":
			less = a.AddedAt < b.AddedAt
		case "size":
			less = a.Size < b.Size
		case "bitRate", "bit_rate":
			less = a.Bitrate < b.Bitrate
		case "trackNumber", "track":
			if a.Disc != b.Disc {
				less = a.Disc < b.Disc
			} else {
				less = a.Track < b.Track
			}
		default:
			if a.AlbumID != b.AlbumID {
				less = a.AlbumID < b.AlbumID
			} else if a.Disc != b.Disc {
				less = a.Disc < b.Disc
			} else {
				less = a.Track < b.Track
			}
		}
		if desc {
			return !less
		}
		return less
	})

	total := len(songs)
	page := sliceRange(songs, start, limit)
	out := make([]map[string]any, 0, len(page))
	for _, so := range page {
		out = append(out, ndSongMap(so))
	}
	ndWriteList(w, total, out)
}

func (s *Server) handleNDSong(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	uid := actorID(ctx)
	so, err := s.store.GetSong(ctx, uid, chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "not found")
		return
	}
	s.store.FillSongPlays(ctx, uid, []store.Song{*so})
	writeJSON(w, http.StatusOK, ndSongMap(*so))
}

// ---- /api/album ----

func (s *Server) handleNDAlbums(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	uid := actorID(ctx)
	q := r.URL.Query()
	start, limit, sortField, desc := ndPage(r)

	f := store.AlbumFilter{
		Genre:    q.Get("genre_id"),
		Year:     atoiDef(q.Get("year"), 0),
		ArtistID: firstNonEmpty(q.Get("artist_id"), q.Get("album_artist_id")),
		Starred:  q.Get("starred") == "true",
		Limit:    50000,
	}
	albums, _, err := s.store.ListAlbums(ctx, uid, f)
	if err != nil {
		s.fail(w, err, "nd albums")
		return
	}
	s.store.FillAlbumPlays(ctx, uid, albums)

	// Extra filters Navidrome clients use
	nameQ := strings.ToLower(strings.TrimSpace(q.Get("name")))
	wantIDs := map[string]bool{}
	for _, id := range q["id"] {
		wantIDs[id] = true
	}
	compOnly := q.Get("compilation") == "true"
	filtered := albums[:0]
	for _, al := range albums {
		if len(wantIDs) > 0 && !wantIDs[al.ID] {
			continue
		}
		if compOnly && !al.Compilation {
			continue
		}
		if nameQ != "" && !strings.Contains(strings.ToLower(al.Name), nameQ) && !strings.Contains(strings.ToLower(al.Artist), nameQ) {
			continue
		}
		filtered = append(filtered, al)
	}

	sort.SliceStable(filtered, func(i, j int) bool {
		a, b := filtered[i], filtered[j]
		var less bool
		switch sortField {
		case "name", "order_album_name":
			less = strings.ToLower(a.Name) < strings.ToLower(b.Name)
		case "albumArtist", "album_artist", "artist":
			less = strings.ToLower(a.Artist) < strings.ToLower(b.Artist)
		case "maxYear", "minYear", "max_year", "year":
			less = a.Year < b.Year
		case "songCount", "song_count":
			less = a.SongCount < b.SongCount
		case "duration":
			less = a.Duration < b.Duration
		case "playCount", "play_count":
			less = a.Plays < b.Plays
		case "playDate", "play_date", "recently_played":
			less = a.LastPlayed < b.LastPlayed
		case "rating":
			less = a.Rating < b.Rating
		case "starred", "starredAt", "starred_at":
			less = a.StarredAt < b.StarredAt
		case "createdAt", "created_at", "recently_added":
			less = a.AddedAt < b.AddedAt
		default:
			less = strings.ToLower(a.Name) < strings.ToLower(b.Name)
		}
		if desc {
			return !less
		}
		return less
	})

	total := len(filtered)
	page := sliceRange(filtered, start, limit)
	out := make([]map[string]any, 0, len(page))
	for _, al := range page {
		out = append(out, ndAlbumMap(al))
	}
	ndWriteList(w, total, out)
}

func (s *Server) handleNDAlbum(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	uid := actorID(ctx)
	al, err := s.store.GetAlbum(ctx, uid, chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "not found")
		return
	}
	list := []store.Album{*al}
	s.store.FillAlbumPlays(ctx, uid, list)
	writeJSON(w, http.StatusOK, ndAlbumMap(list[0]))
}

// ---- /api/artist ----

func (s *Server) handleNDArtists(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	uid := actorID(ctx)
	q := r.URL.Query()
	start, limit, sortField, desc := ndPage(r)

	f := store.ArtistFilter{
		AlbumArtist: q.Get("role") == "" || strings.EqualFold(q.Get("role"), "albumartist"),
		Starred:     q.Get("starred") == "true",
		Genre:       q.Get("genre_id"),
		Limit:       50000,
	}
	artists, _, err := s.store.ListArtists(ctx, uid, f)
	if err != nil {
		s.fail(w, err, "nd artists")
		return
	}
	nameQ := strings.ToLower(strings.TrimSpace(q.Get("name")))
	wantIDs := map[string]bool{}
	for _, id := range q["id"] {
		wantIDs[id] = true
	}
	filtered := artists[:0]
	for _, ar := range artists {
		if len(wantIDs) > 0 && !wantIDs[ar.ID] {
			continue
		}
		if nameQ != "" && !strings.Contains(strings.ToLower(ar.Name), nameQ) {
			continue
		}
		filtered = append(filtered, ar)
	}

	sort.SliceStable(filtered, func(i, j int) bool {
		a, b := filtered[i], filtered[j]
		var less bool
		switch sortField {
		case "albumCount", "album_count":
			less = a.AlbumCount < b.AlbumCount
		case "songCount", "song_count":
			less = a.SongCount < b.SongCount
		case "playCount", "play_count":
			less = a.Plays < b.Plays
		case "rating":
			less = a.Rating < b.Rating
		case "starred", "starredAt", "starred_at":
			less = a.StarredAt < b.StarredAt
		default:
			less = strings.ToLower(a.Name) < strings.ToLower(b.Name)
		}
		if desc {
			return !less
		}
		return less
	})

	total := len(filtered)
	page := sliceRange(filtered, start, limit)
	out := make([]map[string]any, 0, len(page))
	for _, ar := range page {
		out = append(out, ndArtistMap(ar))
	}
	ndWriteList(w, total, out)
}

func (s *Server) handleNDArtist(w http.ResponseWriter, r *http.Request) {
	ar, err := s.store.GetArtist(r.Context(), actorID(r.Context()), chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "not found")
		return
	}
	writeJSON(w, http.StatusOK, ndArtistMap(*ar))
}

// ---- /api/genre ----

func (s *Server) handleNDGenres(w http.ResponseWriter, r *http.Request) {
	gs, err := s.store.Genres(r.Context(), actorID(r.Context()))
	if err != nil {
		s.fail(w, err, "nd genres")
		return
	}
	start, limit, sortField, desc := ndPage(r)
	sort.SliceStable(gs, func(i, j int) bool {
		var less bool
		switch sortField {
		case "songCount":
			less = gs[i].Songs < gs[j].Songs
		case "albumCount":
			less = gs[i].Albums < gs[j].Albums
		default:
			less = strings.ToLower(gs[i].Name) < strings.ToLower(gs[j].Name)
		}
		if desc {
			return !less
		}
		return less
	})
	total := len(gs)
	page := sliceRange(gs, start, limit)
	out := make([]map[string]any, 0, len(page))
	for _, g := range page {
		out = append(out, map[string]any{"id": g.Name, "name": g.Name, "songCount": g.Songs, "albumCount": g.Albums})
	}
	ndWriteList(w, total, out)
}

// ---- /api/playlist ----

func (s *Server) handleNDPlaylists(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	mc := s.music(w, r)
	if mc == nil {
		return
	}
	pls, err := mc.c.Playlists(ctx)
	if err != nil {
		s.musicErr(w, err)
		return
	}
	start, limit, sortField, desc := ndPage(r)
	sort.SliceStable(pls, func(i, j int) bool {
		var less bool
		switch sortField {
		case "songCount":
			less = pls[i].SongCount < pls[j].SongCount
		case "duration":
			less = pls[i].Duration < pls[j].Duration
		case "updatedAt", "changed":
			less = pls[i].Changed < pls[j].Changed
		case "createdAt", "created":
			less = pls[i].Created < pls[j].Created
		default:
			less = strings.ToLower(pls[i].Name) < strings.ToLower(pls[j].Name)
		}
		if desc {
			return !less
		}
		return less
	})
	total := len(pls)
	page := sliceRange(pls, start, limit)
	out := make([]map[string]any, 0, len(page))
	for _, p := range page {
		out = append(out, ndPlaylistMap(p, userFrom(ctx).ID))
	}
	ndWriteList(w, total, out)
}

func (s *Server) handleNDPlaylist(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	mc := s.music(w, r)
	if mc == nil {
		return
	}
	p, err := mc.c.Playlist(ctx, chi.URLParam(r, "id"))
	if err != nil {
		s.musicErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, ndPlaylistMap(p.Playlist, userFrom(ctx).ID))
}

func (s *Server) handleNDCreatePlaylist(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var in struct {
		Name    string `json:"name"`
		Comment string `json:"comment"`
		Public  bool   `json:"public"`
	}
	if err := decode(r, &in); err != nil || strings.TrimSpace(in.Name) == "" {
		writeErr(w, http.StatusBadRequest, "name is required")
		return
	}
	mc := s.music(w, r)
	if mc == nil {
		return
	}
	p, err := mc.c.CreatePlaylist(ctx, "", strings.TrimSpace(in.Name), nil)
	if err != nil {
		s.musicErr(w, err)
		return
	}
	if in.Comment != "" || in.Public {
		c, pub := in.Comment, in.Public
		_ = mc.c.UpdatePlaylist(ctx, p.ID, subsonic.PlaylistUpdate{Comment: &c, Public: &pub})
		p.Comment, p.Public = in.Comment, in.Public
	}
	s.livePlaylists(actorID(ctx), "created", []string{p.ID}, 0)
	writeJSON(w, http.StatusOK, ndPlaylistMap(p.Playlist, userFrom(ctx).ID))
}

func (s *Server) handleNDUpdatePlaylist(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id := chi.URLParam(r, "id")
	var in struct {
		Name    *string `json:"name"`
		Comment *string `json:"comment"`
		Public  *bool   `json:"public"`
	}
	if err := decode(r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	mc := s.music(w, r)
	if mc == nil {
		return
	}
	if err := mc.c.UpdatePlaylist(ctx, id, subsonic.PlaylistUpdate{Name: in.Name, Comment: in.Comment, Public: in.Public}); err != nil {
		s.musicErr(w, err)
		return
	}
	s.livePlaylists(actorID(ctx), "updated", []string{id}, 0)
	p, err := mc.c.Playlist(ctx, id)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"id": id})
		return
	}
	writeJSON(w, http.StatusOK, ndPlaylistMap(p.Playlist, userFrom(ctx).ID))
}

func (s *Server) handleNDDeletePlaylist(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id := chi.URLParam(r, "id")
	mc := s.music(w, r)
	if mc == nil {
		return
	}
	if err := mc.c.DeletePlaylist(ctx, id); err != nil {
		s.musicErr(w, err)
		return
	}
	s.livePlaylists(actorID(ctx), "deleted", []string{id}, 0)
	writeJSON(w, http.StatusOK, map[string]any{"id": id})
}

func (s *Server) handleNDPlaylistTracks(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	uid := actorID(ctx)
	mc := s.music(w, r)
	if mc == nil {
		return
	}
	plID := chi.URLParam(r, "id")
	p, err := mc.c.Playlist(ctx, plID)
	if err != nil {
		s.musicErr(w, err)
		return
	}
	start, limit, _, _ := ndPage(r)
	songs := make([]store.Song, 0, len(p.Entry))
	for _, e := range p.Entry {
		songs = append(songs, indexSong(e))
	}
	s.store.FillSongPlays(ctx, uid, songs)
	total := len(songs)
	page := sliceRange(songs, start, limit)
	out := make([]map[string]any, 0, len(page))
	for i, so := range page {
		m := ndSongMap(so)
		m["playlistId"] = plID
		m["mediaFileId"] = so.ID
		m["id"] = strconv.Itoa(start + i + 1) // Navidrome playlist track index (1-based)
		out = append(out, m)
	}
	ndWriteList(w, total, out)
}

func (s *Server) handleNDPlaylistAddTracks(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	plID := chi.URLParam(r, "id")
	var in struct {
		IDs       []string `json:"ids"`
		AlbumIDs  []string `json:"albumIds"`
		ArtistIDs []string `json:"artistIds"`
	}
	if err := decode(r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	uid := actorID(ctx)
	ids := append([]string(nil), in.IDs...)
	for _, aid := range in.AlbumIDs {
		if songs, err := s.store.AlbumSongs(ctx, uid, aid); err == nil {
			for _, so := range songs {
				ids = append(ids, so.ID)
			}
		}
	}
	for _, arid := range in.ArtistIDs {
		if songs, err := s.store.QuerySongs(ctx, uid, "artist_id = ? OR album_artist_id = ?", "album_id, disc, track", 0, arid, arid); err == nil {
			for _, so := range songs {
				ids = append(ids, so.ID)
			}
		}
	}
	mc := s.music(w, r)
	if mc == nil {
		return
	}
	if len(ids) > 0 {
		if err := mc.c.UpdatePlaylist(ctx, plID, subsonic.PlaylistUpdate{Add: ids}); err != nil {
			s.musicErr(w, err)
			return
		}
		s.livePlaylists(uid, "updated", []string{plID}, 0)
	}
	writeJSON(w, http.StatusOK, map[string]any{"added": len(ids)})
}

func (s *Server) handleNDPlaylistRemoveTracks(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	plID := chi.URLParam(r, "id")
	mc := s.music(w, r)
	if mc == nil {
		return
	}
	var idxs []int
	for _, raw := range r.URL.Query()["id"] {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			idxs = append(idxs, n-1) // Navidrome track IDs are 1-based positions
		}
	}
	if len(idxs) > 0 {
		if err := mc.c.UpdatePlaylist(ctx, plID, subsonic.PlaylistUpdate{RemoveIndex: idxs}); err != nil {
			s.musicErr(w, err)
			return
		}
		s.livePlaylists(actorID(ctx), "updated", []string{plID}, 0)
	}
	writeJSON(w, http.StatusOK, map[string]any{"ids": r.URL.Query()["id"]})
}

func (s *Server) handleNDPlaylistReorderTrack(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	plID := chi.URLParam(r, "id")
	fromIdx := atoiDef(chi.URLParam(r, "trackId"), 0) - 1
	var in struct {
		InsertBefore string `json:"insert_before"`
	}
	if err := decode(r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	mc := s.music(w, r)
	if mc == nil {
		return
	}
	p, err := mc.c.Playlist(ctx, plID)
	if err != nil {
		s.musicErr(w, err)
		return
	}
	ids := make([]string, len(p.Entry))
	for i, e := range p.Entry {
		ids[i] = e.ID
	}
	if fromIdx >= 0 && fromIdx < len(ids) {
		item := ids[fromIdx]
		ids = append(ids[:fromIdx], ids[fromIdx+1:]...)
		toIdx := len(ids)
		if before := atoiDef(in.InsertBefore, 0); before > 0 {
			toIdx = min(before-1, len(ids))
			if fromIdx < before-1 && toIdx > 0 {
				toIdx--
			}
		}
		ids = append(ids[:toIdx], append([]string{item}, ids[toIdx:]...)...)
		if _, err := mc.c.CreatePlaylist(ctx, plID, "", ids); err != nil {
			s.musicErr(w, err)
			return
		}
		s.livePlaylists(actorID(ctx), "updated", []string{plID}, 0)
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": chi.URLParam(r, "trackId")})
}

// ---- /api/user, /api/library, /api/player, /api/radio, /api/tag ----

func (s *Server) handleNDUsers(w http.ResponseWriter, r *http.Request) {
	u := userFrom(r.Context())
	username := u.Email
	if l, err := s.store.GetSubsonicLogin(r.Context(), u.ID); err == nil {
		username = l.Username
	}
	rec := map[string]any{
		"id":       strconv.FormatInt(u.ID, 10),
		"userName": username,
		"name":     firstNonEmpty(u.Name, username),
		"email":    u.Email,
		"isAdmin":  u.Role == "admin",
	}
	if chi.URLParam(r, "id") != "" {
		writeJSON(w, http.StatusOK, rec)
		return
	}
	ndWriteList(w, 1, []map[string]any{rec})
}

func (s *Server) handleNDLibraries(w http.ResponseWriter, r *http.Request) {
	st := s.store.Sync(r.Context(), actorID(r.Context()))
	ndWriteList(w, 1, []map[string]any{{
		"id":              1,
		"name":            "Music",
		"path":            s.cfg.MusicDir,
		"totalSongs":      st.Songs,
		"totalAlbums":     st.Albums,
		"totalArtists":    st.Artists,
		"lastScanAt":      st.LastScan,
		"defaultNewUsers": true,
	}})
}

func (s *Server) handleNDEmptyList(w http.ResponseWriter, r *http.Request) {
	ndWriteList(w, 0, []any{})
}

// ---- JSON mappers matching Navidrome's REST API schema ----

func ndSongMap(so store.Song) map[string]any {
	gs := store.SplitGenres(so.Genres)
	genres := make([]map[string]any, 0, len(gs))
	for _, g := range gs {
		genres = append(genres, map[string]any{"id": g, "name": g})
	}
	m := map[string]any{
		"id":                   so.ID,
		"libraryId":            1,
		"path":                 so.Path,
		"title":                so.Title,
		"album":                so.Album,
		"artistId":             so.ArtistID,
		"artist":               so.Artist,
		"albumArtistId":        so.AlbumArtistID,
		"albumArtist":          so.AlbumArtist,
		"albumId":              so.AlbumID,
		"hasCoverArt":          true,
		"trackNumber":          so.Track,
		"discNumber":           so.Disc,
		"year":                 so.Year,
		"size":                 so.Size,
		"suffix":               so.Suffix,
		"duration":             float64(so.Duration),
		"bitRate":              so.Bitrate,
		"sampleRate":           so.SampleRate,
		"bitDepth":             so.BitDepth,
		"genre":                so.Genre,
		"genres":               genres,
		"orderTitle":           strings.ToLower(so.Title),
		"orderAlbumName":       strings.ToLower(so.Album),
		"orderArtistName":      strings.ToLower(so.Artist),
		"orderAlbumArtistName": strings.ToLower(so.AlbumArtist),
		"bpm":                  so.BPM,
		"playCount":            so.Plays,
		"playDate":             ndTimeOrNull(so.LastPlayed),
		"rating":               so.Rating,
		"starred":              so.StarredAt != "",
		"starredAt":            ndTimeOrNull(so.StarredAt),
		"mbzTrackId":           so.MBID,
		"createdAt":            so.AddedAt,
		"updatedAt":            so.AddedAt,
	}
	if so.RGTrack != nil {
		m["rgTrackGain"] = *so.RGTrack
	}
	if so.RGAlbum != nil {
		m["rgAlbumGain"] = *so.RGAlbum
	}
	if so.RGPeak != nil {
		m["rgTrackPeak"] = *so.RGPeak
	}
	return m
}

func ndAlbumMap(al store.Album) map[string]any {
	gs := store.SplitGenres(al.Genres)
	genres := make([]map[string]any, 0, len(gs))
	for _, g := range gs {
		genres = append(genres, map[string]any{"id": g, "name": g})
	}
	return map[string]any{
		"id":                   al.ID,
		"libraryId":            1,
		"name":                 al.Name,
		"albumArtistId":        al.ArtistID,
		"albumArtist":          al.Artist,
		"artistId":             al.ArtistID,
		"artist":               al.Artist,
		"maxYear":              al.Year,
		"minYear":              al.Year,
		"compilation":          al.Compilation,
		"songCount":            al.SongCount,
		"duration":             float64(al.Duration),
		"genre":                al.Genre,
		"genres":               genres,
		"orderAlbumName":       firstNonEmpty(al.SortName, strings.ToLower(al.Name)),
		"orderAlbumArtistName": strings.ToLower(al.Artist),
		"playCount":            al.Plays,
		"playDate":             ndTimeOrNull(al.LastPlayed),
		"rating":               al.Rating,
		"starred":              al.StarredAt != "",
		"starredAt":            ndTimeOrNull(al.StarredAt),
		"mbzAlbumId":           al.MBID,
		"createdAt":            al.AddedAt,
		"updatedAt":            al.AddedAt,
	}
}

func ndArtistMap(ar store.Artist) map[string]any {
	return map[string]any{
		"id":              ar.ID,
		"name":            ar.Name,
		"orderArtistName": firstNonEmpty(ar.SortName, strings.ToLower(ar.Name)),
		"albumCount":      ar.AlbumCount,
		"songCount":       ar.SongCount,
		"playCount":       ar.Plays,
		"rating":          ar.Rating,
		"starred":         ar.StarredAt != "",
		"starredAt":       ndTimeOrNull(ar.StarredAt),
		"mbzArtistId":     ar.MBID,
	}
}

func ndPlaylistMap(p subsonic.Playlist, uid int64) map[string]any {
	return map[string]any{
		"id":        p.ID,
		"name":      p.Name,
		"comment":   p.Comment,
		"duration":  float64(p.Duration),
		"songCount": p.SongCount,
		"ownerName": p.Owner,
		"ownerId":   strconv.FormatInt(uid, 10),
		"public":    p.Public,
		"createdAt": p.Created,
		"updatedAt": p.Changed,
	}
}

func ndTimeOrNull(s string) any {
	if s == "" {
		return nil
	}
	return s
}

var _ = fmt.Sprintf
