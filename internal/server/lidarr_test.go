package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
	"time"
)

// fakeLidarr knows one artist on MusicBrainz, Ana Band, with four albums once added. Like Lidarr it applies the
// add options a little later ("monitor": "none" unmonitors the artist and its albums, what was monitored before too):
// on the second look at the artist, or right after anything is monitored or searched before that.
type fakeLidarr struct {
	*httptest.Server
	mu        sync.Mutex
	added     map[string]any // the artist as Lidarr keeps it, nil until added
	monitored []int64
	searched  []int64
	puts      int
	looks     int // at the artist while its add options are pending
}

func (f *fakeLidarr) postAdd() {
	if f.added == nil || f.added["addOptions"] == nil {
		return
	}
	f.added["addOptions"], f.added["monitored"], f.monitored = nil, false, nil
}

func newFakeLidarr(t *testing.T) *fakeLidarr {
	f := &fakeLidarr{}
	f.Server = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.Close)
	return f
}

func (f *fakeLidarr) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	reply := func(v any) { _ = json.NewEncoder(w).Encode(v) }
	var body map[string]any
	_ = json.NewDecoder(r.Body).Decode(&body)
	ids := func(k string) (out []int64) {
		for _, v := range body[k].([]any) {
			out = append(out, int64(v.(float64)))
		}
		return
	}
	switch r.Method + " " + r.URL.Path {
	case "GET /api/v1/artist":
		if f.added == nil {
			reply([]any{})
		} else {
			reply([]any{f.added})
		}
	case "GET /api/v1/artist/lookup":
		reply([]map[string]any{{"artistName": "Ana Band", "foreignArtistId": "mb-ana"}, {"artistName": "Ana Bandits", "foreignArtistId": "mb-other"}})
	case "GET /api/v1/rootfolder":
		reply([]map[string]any{{"path": "/music", "defaultQualityProfileId": 1, "defaultMetadataProfileId": 1}})
	case "GET /api/v1/qualityprofile", "GET /api/v1/metadataprofile":
		reply([]map[string]any{{"id": 1}})
	case "POST /api/v1/artist":
		body["id"] = 7
		f.added = body
		reply(body)
	case "GET /api/v1/artist/7":
		if f.looks++; f.looks >= 2 {
			f.postAdd()
		}
		reply(f.added)
	case "PUT /api/v1/artist/7":
		f.puts++
		f.added = body
		reply(body)
	case "GET /api/v1/album":
		if f.added == nil || r.URL.Query().Get("artistId") != "7" {
			reply([]any{})
			return
		}
		reply([]map[string]any{
			{"id": 1, "title": "Night Drive", "releaseDate": "1986-01-01T00:00:00Z", "albumType": "Album", "foreignAlbumId": "mb-nd", "statistics": map[string]any{"totalTrackCount": 10}},
			{"id": 2, "title": "Second Wind", "releaseDate": "1990-01-01T00:00:00Z", "albumType": "Album", "foreignAlbumId": "mb-sw", "statistics": map[string]any{"totalTrackCount": 9}},
			{"id": 3, "title": "Live at Home", "releaseDate": "1992-01-01T00:00:00Z", "albumType": "Album", "secondaryTypes": []any{"Live"}, "foreignAlbumId": "mb-lh"},
			{"id": 4, "title": "Next One", "releaseDate": "2099-01-01T00:00:00Z", "albumType": "Album", "foreignAlbumId": "mb-no"},
		})
	case "GET /api/v1/queue":
		reply(map[string]any{"records": []any{}})
	case "PUT /api/v1/album/monitor":
		f.monitored = ids("albumIds")
		reply(map[string]any{})
		f.postAdd()
	case "POST /api/v1/command":
		if body["name"] == "AlbumSearch" {
			f.searched = ids("albumIds")
		}
		reply(map[string]any{})
		f.postAdd()
	default:
		http.Error(w, "not here: "+r.Method+" "+r.URL.Path, http.StatusNotFound)
	}
}

func TestRequestWholeArtist(t *testing.T) {
	lidarrPoll = time.Millisecond
	s, _, tok, h := testServer(t)
	fl := newFakeLidarr(t)
	ctx := context.Background()
	u, err := s.store.GetUserByEmail(ctx, "ana@example.com")
	if err != nil {
		t.Fatal(err)
	}
	st, _ := s.store.GetSettings(ctx, u.ID)
	st.LidarrMode, st.LidarrURL, st.LidarrKey = "direct", fl.URL, "key"
	if err := s.store.SaveUserSettings(ctx, u.ID, st); err != nil {
		t.Fatal(err)
	}

	// from a search, by name: the artist is added following new albums; what the library has is left alone
	code, out := call(t, h, tok["ana"], "POST", "/api/v1/requests/artist", map[string]any{"name": "Ana Band"})
	if code != 200 {
		t.Fatalf("request artist: %d %v", code, out)
	}
	if fl.added["foreignArtistId"] != "mb-ana" || fl.added["monitorNewItems"] != "all" || fl.added["monitored"] != true || fl.added["addOptions"] != nil {
		t.Fatalf("artist added as %v", fl.added)
	}
	if got := sorted(fl.monitored); len(got) != 2 || got[0] != 2 || got[1] != 4 {
		t.Errorf("monitored %v, want the missing studio album and the upcoming one [2 4]", got)
	}
	if got := fl.searched; len(got) != 1 || got[0] != 2 {
		t.Errorf("searched %v, want [2]", got)
	}
	if out["requested"] != 1.0 || out["upcoming"] != 1.0 || out["have"] != 1.0 {
		t.Errorf("answer %v", out)
	}
	_, reqs := call(t, h, tok["ana"], "GET", "/api/v1/requests", nil)
	if l := reqs["_list"].([]any); len(l) != 1 || l[0].(map[string]any)["album"] != "Second Wind" {
		t.Errorf("requests %v", reqs)
	}

	// again from the artist page, live albums too: no second artist, no new request for the same album
	puts := fl.puts
	code, out = call(t, h, tok["ana"], "POST", "/api/v1/requests/artist", map[string]any{"artist_id": "ar1", "secondary": true})
	if code != 200 {
		t.Fatalf("request artist again: %d %v", code, out)
	}
	if fl.puts != puts {
		t.Errorf("an artist already followed was changed %d times", fl.puts-puts)
	}
	if got := sorted(fl.searched); len(got) != 2 || got[0] != 2 || got[1] != 3 {
		t.Errorf("searched %v, want [2 3]", got)
	}
	_, reqs = call(t, h, tok["ana"], "GET", "/api/v1/requests", nil)
	if l := reqs["_list"].([]any); len(l) != 2 {
		t.Errorf("want 2 requests, got %v", reqs)
	}

	// an artist Lidarr keeps unmonitored is switched to following new albums
	fl.mu.Lock()
	fl.added["monitored"], fl.added["monitorNewItems"] = false, "none"
	fl.mu.Unlock()
	_ = s.store.CacheDelete(ctx, "lidarr-artists:"+fl.URL)
	if code, out = call(t, h, tok["ana"], "POST", "/api/v1/requests/artist", map[string]any{"foreign_id": "mb-ana", "name": "Ana Band"}); code != 200 {
		t.Fatalf("%d %v", code, out)
	}
	if fl.puts != puts+1 || fl.added["monitored"] != true || fl.added["monitorNewItems"] != "all" {
		t.Errorf("artist not followed: puts %d, %v", fl.puts, fl.added)
	}

	if code, _ := call(t, h, tok["ana"], "POST", "/api/v1/requests/artist", map[string]any{}); code != 400 {
		t.Errorf("no artist: %d", code)
	}
}

func sorted(xs []int64) []int64 {
	out := slices.Clone(xs)
	slices.Sort(out)
	return out
}
