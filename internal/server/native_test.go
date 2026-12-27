package server

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/abjelosevic88/pocket-homelab-music/internal/native"
	"github.com/abjelosevic88/pocket-homelab-music/internal/store"
)

// makeTestWAV creates a valid 1-second 16-bit 44.1kHz mono PCM WAV file.
func makeTestWAV(seconds int) []byte {
	const (
		sr       = 44100
		channels = 1
		bps      = 16
	)
	dataLen := sr * channels * (bps / 8) * seconds
	var b bytes.Buffer
	b.WriteString("RIFF")
	_ = binary.Write(&b, binary.LittleEndian, uint32(36+dataLen))
	b.WriteString("WAVE")
	b.WriteString("fmt ")
	_ = binary.Write(&b, binary.LittleEndian, uint32(16))
	_ = binary.Write(&b, binary.LittleEndian, uint16(1))
	_ = binary.Write(&b, binary.LittleEndian, uint16(channels))
	_ = binary.Write(&b, binary.LittleEndian, uint32(sr))
	_ = binary.Write(&b, binary.LittleEndian, uint32(sr*channels*(bps/8)))
	_ = binary.Write(&b, binary.LittleEndian, uint16(channels*(bps/8)))
	_ = binary.Write(&b, binary.LittleEndian, uint16(bps))
	b.WriteString("data")
	_ = binary.Write(&b, binary.LittleEndian, uint32(dataLen))
	b.Write(make([]byte, dataLen))
	return b.Bytes()
}

// makeTestPNG creates a solid-color square PNG image.
func makeTestPNG(size int) []byte {
	img := image.NewRGBA(image.Rect(0, 0, size, size))
	c := color.RGBA{R: 180, G: 40, B: 60, A: 255}
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			img.Set(x, y, c)
		}
	}
	var b bytes.Buffer
	_ = png.Encode(&b, img)
	return b.Bytes()
}

func testNativeServer(t *testing.T) (*Server, string, map[string]string, http.Handler) {
	t.Helper()
	dir := t.TempDir()
	musicDir := filepath.Join(dir, "music")
	albumDir := filepath.Join(musicDir, "Boards of Canada", "1998 - Music Has the Right to Children")
	if err := os.MkdirAll(albumDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(albumDir, "01. Wildlife Analysis.wav"), makeTestWAV(2), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(albumDir, "02. An Eagle in Your Mind.wav"), makeTestWAV(3), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(albumDir, "cover.png"), makeTestPNG(400), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg := testConfig(dir)
	cfg.LibraryDriver = "native"
	cfg.MusicDir = musicDir
	cfg.NavidromeURL = ""
	cfg.SyncEvery = time.Hour

	st := openTestStore(t, cfg)
	s := New(cfg, st, slog.New(slog.NewTextHandler(io.Discard, nil)), nil)
	if err := s.loadSecretKey(); err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	tokens := map[string]string{}
	for _, name := range []string{"ana", "ben"} {
		u := &store.User{Email: name + "@example.com", Name: name, Role: "member"}
		if name == "ana" {
			u.Role = "admin"
		}
		if err := st.CreateUser(ctx, u); err != nil {
			t.Fatal(err)
		}
		if err := s.syncUser(ctx, u.ID, true); err != nil {
			t.Fatal(err)
		}
		tok, _, _ := st.CreateAPIToken(ctx, u.ID, "test")
		tokens[name] = tok
	}
	return s, musicDir, tokens, s.Router()
}

func TestNativeLibraryEndToEnd(t *testing.T) {
	s, _, tok, h := testNativeServer(t)

	// Connection defaults to native with zero Navidrome configuration
	code, conn := call(t, h, tok["ana"], "GET", "/api/v1/connection", nil)
	if code != 200 || conn["connected"] != true || conn["mode"] != "native" || conn["via"] != "native" {
		t.Fatalf("native connection = %d %v", code, conn)
	}

	// Browsing albums, artists, songs and search
	code, alOut := call(t, h, tok["ana"], "GET", "/api/v1/albums", nil)
	if code != 200 || alOut["total"].(float64) != 1 {
		t.Fatalf("albums = %d %v", code, alOut)
	}
	album := alOut["albums"].([]any)[0].(map[string]any)
	albumID := album["id"].(string)
	if album["name"] != "Music Has the Right to Children" || album["artist"] != "Boards of Canada" || int(album["year"].(float64)) != 1998 {
		t.Fatalf("album metadata = %v", album)
	}

	code, alDetail := call(t, h, tok["ana"], "GET", "/api/v1/albums/"+albumID, nil)
	if code != 200 {
		t.Fatalf("album detail = %d %v", code, alDetail)
	}
	songs := alDetail["songs"].([]any)
	if len(songs) != 2 {
		t.Fatalf("expected 2 songs, got %d", len(songs))
	}
	song1 := songs[0].(map[string]any)
	song1ID := song1["id"].(string)
	if song1["title"] != "Wildlife Analysis" || int(song1["duration"].(float64)) != 2 || int(song1["sample_rate"].(float64)) != 44100 || int(song1["bit_depth"].(float64)) != 16 {
		t.Fatalf("song1 metadata = %v", song1)
	}

	// Search works via FTS5
	code, searchOut := call(t, h, tok["ana"], "GET", "/api/v1/search?q=eagle", nil)
	if code != 200 || len(searchOut["songs"].([]any)) != 1 {
		t.Fatalf("search = %d %v", code, searchOut)
	}

	// Streaming supports byte ranges (206 Partial Content)
	req := httptest.NewRequest("GET", "/api/v1/stream/"+song1ID, nil)
	req.Header.Set("Authorization", "Bearer "+tok["ana"])
	req.Header.Set("Range", "bytes=0-11")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusPartialContent || string(rec.Body.Bytes()[:4]) != "RIFF" || rec.Header().Get("Content-Type") != "audio/wav" {
		t.Fatalf("stream range = %d ct=%s body=%q", rec.Code, rec.Header().Get("Content-Type"), rec.Body.Bytes())
	}

	// Download serves attachment
	req = httptest.NewRequest("GET", "/api/v1/download/"+song1ID, nil)
	req.Header.Set("Authorization", "Bearer "+tok["ana"])
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Header().Get("Content-Disposition"), "attachment") {
		t.Fatalf("download = %d disp=%q", rec.Code, rec.Header().Get("Content-Disposition"))
	}

	// Cover art serves resized JPEG and caches ETag -> 304
	req = httptest.NewRequest("GET", "/api/v1/cover/"+albumID+"?size=120", nil)
	req.Header.Set("Authorization", "Bearer "+tok["ana"])
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "image/jpeg" || rec.Header().Get("ETag") == "" {
		t.Fatalf("cover = %d ct=%s etag=%q", rec.Code, rec.Header().Get("Content-Type"), rec.Header().Get("ETag"))
	}
	etag := rec.Header().Get("ETag")
	req = httptest.NewRequest("GET", "/api/v1/cover/"+albumID+"?size=120", nil)
	req.Header.Set("Authorization", "Bearer "+tok["ana"])
	req.Header.Set("If-None-Match", etag)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotModified {
		t.Fatalf("cover 304 = %d", rec.Code)
	}

	// Stars and ratings are per person and survive rescan
	if code, _ := call(t, h, tok["ana"], "POST", "/api/v1/star", map[string]any{"kind": "song", "id": song1ID, "on": true}); code != 200 {
		t.Fatalf("star = %d", code)
	}
	if code, _ := call(t, h, tok["ana"], "POST", "/api/v1/rate", map[string]any{"kind": "song", "id": song1ID, "rating": 5}); code != 200 {
		t.Fatalf("rate = %d", code)
	}
	// Force rescan and confirm ana's star/rating persist while ben has neither
	if err := s.syncUser(context.Background(), 1, true); err != nil {
		t.Fatal(err)
	}
	_, anaSong := call(t, h, tok["ana"], "GET", "/api/v1/songs/"+song1ID, nil)
	_, benSong := call(t, h, tok["ben"], "GET", "/api/v1/songs/"+song1ID, nil)
	if anaSong["starred_at"] == "" || int(anaSong["rating"].(float64)) != 5 {
		t.Fatalf("ana star/rating lost after rescan: %v", anaSong)
	}
	if benSong["starred_at"] != "" || int(benSong["rating"].(float64)) != 0 {
		t.Fatalf("ben should not see ana's star/rating: %v", benSong)
	}

	// Native playlists (private by default -> ben cannot see; smart playlists work too)
	code, pl := call(t, h, tok["ana"], "POST", "/api/v1/playlists", map[string]any{"name": "Chill", "song_ids": []string{song1ID}})
	if code != 201 || pl["id"] == "" {
		t.Fatalf("create playlist = %d %v", code, pl)
	}
	plID := pl["id"].(string)
	_, anaPls := call(t, h, tok["ana"], "GET", "/api/v1/playlists", nil)
	_, benPls := call(t, h, tok["ben"], "GET", "/api/v1/playlists", nil)
	if len(anaPls["_list"].([]any)) != 1 || len(benPls["_list"].([]any)) != 0 {
		t.Fatalf("playlist visibility ana=%v ben=%v", anaPls, benPls)
	}
	// Make it public -> ben sees it, still cannot delete it
	if code, _ := call(t, h, tok["ana"], "PUT", "/api/v1/playlists/"+plID, map[string]any{"public": true}); code != 200 {
		t.Fatalf("make public = %d", code)
	}
	_, benPls = call(t, h, tok["ben"], "GET", "/api/v1/playlists", nil)
	if len(benPls["_list"].([]any)) != 1 {
		t.Fatalf("ben should see public playlist: %v", benPls)
	}
	if code, _ := call(t, h, tok["ben"], "DELETE", "/api/v1/playlists/"+plID, nil); code != 404 {
		t.Fatalf("ben delete ana's playlist = %d, want 404", code)
	}

	// Smart playlist writes to native_playlists cleanly
	code, sp := call(t, h, tok["ana"], "POST", "/api/v1/smart", map[string]any{
		"name":        "Loved tracks",
		"rules":       map[string]any{"match": "all", "conditions": []map[string]any{{"field": "starred", "op": "is", "value": "true"}}},
		"sort":        "title",
		"limit_count": 50,
		"refresh":     "daily",
	})
	if code != 200 || sp["playlist_id"] == "" || int(sp["song_count"].(float64)) != 1 {
		t.Fatalf("smart playlist = %d %v", code, sp)
	}
}

func TestNativeSubsonicGatewayAndUpload(t *testing.T) {
	_, musicDir, tok, h := testNativeServer(t)

	// Create Pocket Subsonic app password for ana
	code, out := call(t, h, tok["ana"], "POST", "/api/v1/subsonic/password", map[string]any{"username": "ana.native"})
	if code != 200 || out["password"] == nil {
		t.Fatalf("make app password = %d %v", code, out)
	}
	pw := out["password"].(string)

	// JSON ping, getArtists, search3, getAlbum, stream
	if _, r := gatewayCall(t, h, "ping", tokenAuth("ana.native", pw)); r["status"] != "ok" || r["openSubsonic"] != true {
		t.Fatalf("native ping = %v", r)
	}
	// XML response format works too
	q := tokenAuth("ana.native", pw)
	q.Set("v", "1.16.1")
	q.Set("c", "TestXML")
	req := httptest.NewRequest("GET", "/rest/getArtists.view?"+q.Encode(), nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `Boards of Canada`) || !strings.Contains(rec.Header().Get("Content-Type"), "text/xml") {
		t.Fatalf("xml getArtists = %d %s", rec.Code, rec.Body.String())
	}

	// search3 finds tracks
	_, sr := gatewayCall(t, h, "search3", func() url.Values { v := tokenAuth("ana.native", pw); v.Set("query", "Wildlife"); return v }())
	songs := sr["searchResult3"].(map[string]any)["song"].([]any)
	if len(songs) != 1 {
		t.Fatalf("native search3 = %v", sr)
	}
	songID := songs[0].(map[string]any)["id"].(string)

	// stream via Subsonic gateway
	rec, _ = gatewayCall(t, h, "stream", func() url.Values { v := tokenAuth("ana.native", pw); v.Set("id", songID); return v }())
	if rec.Code != 200 || string(rec.Body.Bytes()[:4]) != "RIFF" {
		t.Fatalf("native gateway stream = %d len=%d", rec.Code, rec.Body.Len())
	}

	// savePlayQueue & getPlayQueue
	pq := tokenAuth("ana.native", pw)
	pq.Set("current", songID)
	pq.Set("position", "12345")
	pq.Add("id", songID)
	if _, r := gatewayCall(t, h, "savePlayQueue", pq); r["status"] != "ok" {
		t.Fatalf("savePlayQueue = %v", r)
	}
	_, gotPQ := gatewayCall(t, h, "getPlayQueue", tokenAuth("ana.native", pw))
	if gotPQ["playQueue"].(map[string]any)["current"] != songID {
		t.Fatalf("getPlayQueue = %v", gotPQ)
	}

	// Upload music as admin (multipart) -> lands in MUSIC_DIR and is scanned immediately
	upload := func(token string) (int, map[string]any) {
		var body bytes.Buffer
		mw := multipart.NewWriter(&body)
		_ = mw.WriteField("artist", "Aphex Twin")
		_ = mw.WriteField("album", "Selected Ambient Works")
		_ = mw.WriteField("year", "1992")
		fw, _ := mw.CreateFormFile("file", "01. Xtal.wav")
		_, _ = fw.Write(makeTestWAV(1))
		_ = mw.Close()
		req := httptest.NewRequest("POST", "/api/v1/upload", &body)
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", mw.FormDataContentType())
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		var m map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &m)
		return rec.Code, m
	}

	// Non-admin rejected
	if c, _ := upload(tok["ben"]); c != 403 {
		t.Fatalf("non-admin upload = %d, want 403", c)
	}
	// Admin upload succeeds & indexes right away
	c, up := upload(tok["ana"])
	if c != 200 || len(up["uploaded"].([]any)) != 1 {
		t.Fatalf("admin upload = %d %v", c, up)
	}
	rel := up["uploaded"].([]any)[0].(map[string]any)["path"].(string)
	if _, err := os.Stat(filepath.Join(musicDir, filepath.FromSlash(rel))); err != nil {
		t.Fatalf("uploaded file missing on disk: %v", err)
	}
	// Uploading the exact same file again skips as duplicate
	c, up2 := upload(tok["ana"])
	if c != 200 || len(up2["skipped"].([]any)) != 1 {
		t.Fatalf("duplicate upload = %d %v", c, up2)
	}
	// New track is immediately searchable
	_, sOut := call(t, h, tok["ana"], "GET", "/api/v1/search?q=xtal", nil)
	if len(sOut["songs"].([]any)) != 1 {
		t.Fatalf("uploaded song not indexed immediately: %v", sOut)
	}
}

func TestNavidromeAPICompatibility(t *testing.T) {
	_, _, tok, h := testNativeServer(t)

	// Make Pocket app login for ana
	code, out := call(t, h, tok["ana"], "POST", "/api/v1/subsonic/password", map[string]any{"username": "ana.nd"})
	if code != 200 || out["password"] == nil {
		t.Fatalf("make app password = %d %v", code, out)
	}
	pw := out["password"].(string)

	// /ping health check
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/ping", nil))
	if rec.Code != 200 || rec.Body.String() != "ok" {
		t.Fatalf("/ping = %d %q", rec.Code, rec.Body.String())
	}

	// POST /auth/login returns JWT + Subsonic salt/token
	body, _ := json.Marshal(map[string]string{"username": "ana.nd", "password": pw})
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", "/auth/login", bytes.NewReader(body)))
	if rec.Code != 200 {
		t.Fatalf("/auth/login = %d %s", rec.Code, rec.Body.String())
	}
	var login map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &login)
	ndJWT, _ := login["token"].(string)
	subSalt, _ := login["subsonicSalt"].(string)
	subTok, _ := login["subsonicToken"].(string)
	if ndJWT == "" || subSalt == "" || subTok == "" || login["username"] != "ana.nd" {
		t.Fatalf("unexpected /auth/login reply: %v", login)
	}

	// Returned subsonicSalt + subsonicToken immediately work on /rest/ping.view
	if _, r := gatewayCall(t, h, "ping", url.Values{"u": {"ana.nd"}, "s": {subSalt}, "t": {subTok}}); r["status"] != "ok" {
		t.Fatalf("subsonic token from /auth/login failed: %v", r)
	}

	ndReq := func(method, path string, payload any) *httptest.ResponseRecorder {
		var rd io.Reader
		if payload != nil {
			b, _ := json.Marshal(payload)
			rd = bytes.NewReader(b)
		}
		req := httptest.NewRequest(method, path, rd)
		req.Header.Set("X-ND-Authorization", "Bearer "+ndJWT)
		r := httptest.NewRecorder()
		h.ServeHTTP(r, req)
		return r
	}

	// /api/album with X-Total-Count
	rec = ndReq("GET", "/api/album?_start=0&_end=10&_sort=name&_order=ASC", nil)
	if rec.Code != 200 || rec.Header().Get("X-Total-Count") != "1" {
		t.Fatalf("/api/album = %d total=%s body=%s", rec.Code, rec.Header().Get("X-Total-Count"), rec.Body.String())
	}

	// /api/song returns both tracks
	rec = ndReq("GET", "/api/song?_start=0&_end=10&_sort=trackNumber&_order=ASC", nil)
	if rec.Code != 200 || rec.Header().Get("X-Total-Count") != "2" {
		t.Fatalf("/api/song = %d total=%s", rec.Code, rec.Header().Get("X-Total-Count"))
	}
	var ndSongs []map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &ndSongs)
	s1 := ndSongs[0]["id"].(string)
	s2 := ndSongs[1]["id"].(string)

	// /api/artist, /api/library, /api/user, /api/keepalive/keepalive
	for _, ep := range []string{"/api/artist", "/api/library", "/api/user", "/api/keepalive/keepalive"} {
		if r := ndReq("GET", ep, nil); r.Code != 200 {
			t.Fatalf("GET %s = %d %s", ep, r.Code, r.Body.String())
		}
	}

	// Playlist CRUD + add/reorder/remove tracks via Navidrome API
	rec = ndReq("POST", "/api/playlist", map[string]any{"name": "Feishin Mix", "public": false})
	if rec.Code != 200 {
		t.Fatalf("create nd playlist = %d %s", rec.Code, rec.Body.String())
	}
	var pl map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &pl)
	plID := pl["id"].(string)

	if r := ndReq("POST", "/api/playlist/"+plID+"/tracks", map[string]any{"ids": []string{s1, s2}}); r.Code != 200 {
		t.Fatalf("add nd playlist tracks = %d %s", r.Code, r.Body.String())
	}
	if r := ndReq("GET", "/api/playlist/"+plID+"/tracks", nil); r.Code != 200 || r.Header().Get("X-Total-Count") != "2" {
		t.Fatalf("get nd playlist tracks = %d total=%s", r.Code, r.Header().Get("X-Total-Count"))
	}
	// Reorder track 2 before track 1
	if r := ndReq("PUT", "/api/playlist/"+plID+"/tracks/2", map[string]any{"insert_before": "1"}); r.Code != 200 {
		t.Fatalf("reorder nd playlist track = %d %s", r.Code, r.Body.String())
	}
	rec = ndReq("GET", "/api/playlist/"+plID+"/tracks", nil)
	var trs []map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &trs)
	if len(trs) != 2 || trs[0]["mediaFileId"] != s2 {
		t.Fatalf("expected reordered first track %s, got %v", s2, trs)
	}
	// Remove track 1
	if r := ndReq("DELETE", "/api/playlist/"+plID+"/tracks?id=1", nil); r.Code != 200 {
		t.Fatalf("delete nd playlist track = %d %s", r.Code, r.Body.String())
	}
	if r := ndReq("GET", "/api/playlist/"+plID+"/tracks", nil); r.Code != 200 || r.Header().Get("X-Total-Count") != "1" {
		t.Fatalf("after remove = %d total=%s", r.Code, r.Header().Get("X-Total-Count"))
	}
	if r := ndReq("DELETE", "/api/playlist/"+plID, nil); r.Code != 200 {
		t.Fatalf("delete nd playlist = %d", r.Code)
	}

	// Turning off navidrome_api in Settings disables /api/* and /auth/login (while /rest/* still works)
	if c, _ := call(t, h, tok["ana"], "PUT", "/api/v1/settings", map[string]any{"navidrome_api": false}); c != 200 {
		t.Fatalf("disable navidrome_api = %d", c)
	}
	if r := ndReq("GET", "/api/album", nil); r.Code != 404 {
		t.Fatalf("/api/album while disabled = %d, want 404", r.Code)
	}
	if _, r := gatewayCall(t, h, "ping", url.Values{"u": {"ana.nd"}, "s": {subSalt}, "t": {subTok}}); r["status"] != "ok" {
		t.Fatalf("Subsonic /rest/* should still work when navidrome_api is off: %v", r)
	}
	// Re-enable and revoke app login -> old JWT is immediately rejected (401)
	_, _ = call(t, h, tok["ana"], "PUT", "/api/v1/settings", map[string]any{"navidrome_api": true})
	_, _ = call(t, h, tok["ana"], "DELETE", "/api/v1/subsonic", nil)
	if r := ndReq("GET", "/api/album", nil); r.Code != 401 {
		t.Fatalf("revoked app login JWT = %d, want 401", r.Code)
	}
}

func TestNativeMultiSourceMerge(t *testing.T) {
	s, _, tok, h := testNativeServer(t)

	// Create a second music source folder outside MUSIC_DIR containing:
	// 1. A track for the SAME album as in MUSIC_DIR (should merge into 1 album of 3 tracks)
	// 2. A brand-new artist & album with cover art
	extraDir := t.TempDir()
	sameAlbumDir := filepath.Join(extraDir, "Boards of Canada", "1998 - Music Has the Right to Children")
	newAlbumDir := filepath.Join(extraDir, "Burial", "2007 - Untrue")
	if err := os.MkdirAll(sameAlbumDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(newAlbumDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sameAlbumDir, "03. Telephasic Workshop.wav"), makeTestWAV(2), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(newAlbumDir, "01. Archangel.wav"), makeTestWAV(3), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(newAlbumDir, "cover.png"), makeTestPNG(200), 0o644); err != nil {
		t.Fatal(err)
	}

	// Non-admin cannot add a source
	if c, _ := call(t, h, tok["ben"], "POST", "/api/v1/sources", map[string]any{"name": "Vinyl", "path": extraDir}); c != 403 {
		t.Fatalf("non-admin create source = %d, want 403", c)
	}

	// Admin adds the extra source
	c, src := call(t, h, tok["ana"], "POST", "/api/v1/sources", map[string]any{"name": "Extra NAS", "path": extraDir})
	if c != 201 || src["id"] == "" {
		t.Fatalf("create source = %d %v", c, src)
	}
	srcID := src["id"].(string)

	// Duplicate path rejected
	if c, _ := call(t, h, tok["ana"], "POST", "/api/v1/sources", map[string]any{"name": "Dup", "path": extraDir}); c != 409 {
		t.Fatalf("duplicate source = %d, want 409", c)
	}

	// Run synchronous scan + user sync to verify merged catalog deterministically
	if _, err := s.native.Scan(context.Background()); err != nil {
		t.Fatalf("scan with extra source: %v", err)
	}
	if err := s.syncUser(context.Background(), 1, true); err != nil {
		t.Fatalf("sync user 1: %v", err)
	}

	// Should now have 2 albums total (Boards of Canada merged to 3 songs, Burial has 1 song)
	_, alOut := call(t, h, tok["ana"], "GET", "/api/v1/albums", nil)
	if int(alOut["total"].(float64)) != 2 {
		t.Fatalf("merged albums total = %v, want 2", alOut["total"])
	}
	var bocID, burialID string
	for _, raw := range alOut["albums"].([]any) {
		al := raw.(map[string]any)
		switch al["artist"] {
		case "Boards of Canada":
			bocID = al["id"].(string)
			if int(al["song_count"].(float64)) != 3 {
				t.Fatalf("Boards of Canada merged song_count = %v, want 3", al["song_count"])
			}
		case "Burial":
			burialID = al["id"].(string)
			if int(al["song_count"].(float64)) != 1 {
				t.Fatalf("Burial song_count = %v, want 1", al["song_count"])
			}
		}
	}
	if bocID == "" || burialID == "" {
		t.Fatalf("missing merged albums: %v", alOut)
	}

	// Streaming & cover art work for tracks from the extra source
	_, burialDetail := call(t, h, tok["ana"], "GET", "/api/v1/albums/"+burialID, nil)
	archID := burialDetail["songs"].([]any)[0].(map[string]any)["id"].(string)

	req := httptest.NewRequest("GET", "/api/v1/stream/"+archID, nil)
	req.Header.Set("Authorization", "Bearer "+tok["ana"])
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 || string(rec.Body.Bytes()[:4]) != "RIFF" {
		t.Fatalf("stream from extra source = %d", rec.Code)
	}

	req = httptest.NewRequest("GET", "/api/v1/cover/"+burialID+"?size=100", nil)
	req.Header.Set("Authorization", "Bearer "+tok["ana"])
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 || rec.Header().Get("Content-Type") != "image/jpeg" {
		t.Fatalf("cover from extra source = %d ct=%s", rec.Code, rec.Header().Get("Content-Type"))
	}

	// Sources endpoint reports counts per source
	_, srcList := call(t, h, tok["ana"], "GET", "/api/v1/sources", nil)
	if int(srcList["primary"].(map[string]any)["songs"].(float64)) != 2 {
		t.Fatalf("primary songs = %v, want 2", srcList["primary"])
	}
	if int(srcList["sources"].([]any)[0].(map[string]any)["songs"].(float64)) != 2 {
		t.Fatalf("extra source songs = %v, want 2", srcList["sources"])
	}

	// Disabling the extra source removes its tracks from the library without touching files on disk
	if c, _ := call(t, h, tok["ana"], "PUT", "/api/v1/sources/"+srcID, map[string]any{"enabled": false}); c != 200 {
		t.Fatalf("disable source = %d", c)
	}
	if err := s.syncUser(context.Background(), 1, true); err != nil {
		t.Fatal(err)
	}
	_, alOut = call(t, h, tok["ana"], "GET", "/api/v1/albums", nil)
	if int(alOut["total"].(float64)) != 1 {
		t.Fatalf("after disable, albums = %v, want 1", alOut["total"])
	}
	if _, err := os.Stat(filepath.Join(newAlbumDir, "01. Archangel.wav")); err != nil {
		t.Fatalf("disabling source must never delete files on disk: %v", err)
	}

	// Removing source cleanly deletes the source row
	if c, _ := call(t, h, tok["ana"], "DELETE", "/api/v1/sources/"+srcID, nil); c != 204 {
		t.Fatalf("delete source = %d, want 204", c)
	}
}

func TestMigrateFromNavidromeToNative(t *testing.T) {
	// Set up a server connected to fakeSubsonic with a local MUSIC_DIR holding the matching WAV files.
	s, fs, tok, h := testServer(t)
	musicDir := filepath.Join(t.TempDir(), "music")
	albumDir := filepath.Join(musicDir, "Ana Band", "1986 - Night Drive")
	if err := os.MkdirAll(albumDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(albumDir, "01. Blue Hour.wav"), makeTestWAV(2), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(albumDir, "02. Neon Rain.wav"), makeTestWAV(2), 0o644); err != nil {
		t.Fatal(err)
	}
	s.cfg.MusicDir = musicDir
	s.native = native.New(musicDir, filepath.Join(s.cfg.DataDir, "cache"), s.store, s.log)

	// Add a playlist and a listen under Navidrome first
	fs.mu.Lock()
	fs.nextPlayID++
	fs.playlists["1"] = []string{"s1", "s2"}
	fs.owners["1"] = "ana"
	fs.mu.Unlock()
	_, _ = call(t, h, tok["ana"], "POST", "/api/v1/listens", map[string]any{"song_id": "s1", "played_at": time.Now().Add(-5 * time.Minute).UnixMilli(), "ms_played": 150000})

	// Preview works while connected to Navidrome
	c, prev := call(t, h, tok["ana"], "GET", "/api/v1/migrate/navidrome/preview", nil)
	if c != 200 || prev["ready"] != true || prev["connected_navidrome"] != true {
		t.Fatalf("preview = %d %v", c, prev)
	}

	// Run one-click migration using the current Navidrome connection
	c, rep := call(t, h, tok["ana"], "POST", "/api/v1/migrate/navidrome", map[string]any{})
	if c != 200 || rep["ok"] != true || int(rep["songs"].(float64)) != 2 || int(rep["listens_relinked"].(float64)) != 1 || int(rep["playlists_migrated"].(float64)) != 1 || int(rep["playlist_tracks_matched"].(float64)) != 2 {
		t.Fatalf("migrate = %d %v", c, rep)
	}

	// Connection is now native and Ana's listen now points to the native nt_* ID
	_, conn := call(t, h, tok["ana"], "GET", "/api/v1/connection", nil)
	if conn["mode"] != "native" || conn["via"] != "native" {
		t.Fatalf("connection after migrate = %v", conn)
	}
	_, hist := call(t, h, tok["ana"], "GET", "/api/v1/history", nil)
	items := hist["listens"].([]any)
	if len(items) != 1 || !strings.HasPrefix(items[0].(map[string]any)["song_id"].(string), "nt_") {
		t.Fatalf("relinked listen = %v", items)
	}
}
