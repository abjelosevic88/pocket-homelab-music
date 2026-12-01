package server

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	core "github.com/abjelosevic88/pocket-homelab-core/sdk"
)

// The pocket:records contract (docs/records.md in pocket-homelab-core): Ben's
// plays, loved songs and smart playlists, cut down to the listed fields;
// never Ana's, never the device, a file path or a playlist's description or
// rules; the scope reaches this route and nothing else.
// POCKET_RECORDS_FIXTURE=<file> writes the answer (test data only) for
// Pocket Insights' fixture.
func TestRecordsContract(t *testing.T) {
	s, tok, h := moveServerOf(t)
	const secret = "SECRET-DESCRIPTION-kept-in-the-app"
	at := time.Date(2026, 11, 20, 18, 30, 0, 0, time.UTC)
	call(t, h, tok["ana"], "POST", "/api/v1/listens", map[string]any{"song_id": "s1", "played_at": at.UnixMilli(), "ms_played": 200000})
	if code, out := call(t, h, tok["ben"], "POST", "/api/v1/listens", map[string]any{"song_id": "s9", "played_at": at.UnixMilli(), "ms_played": 280000, "device": "SECRET-DEVICE"}); code >= 300 {
		t.Fatalf("listen: %d %v", code, out)
	}
	call(t, h, tok["ben"], "POST", "/api/v1/listens", map[string]any{"song_id": "s9", "played_at": at.Add(24 * time.Hour).UnixMilli(), "ms_played": 300000})
	if code, out := call(t, h, tok["ben"], "POST", "/api/v1/smart", map[string]any{"name": "Metal", "description": secret, "sort": "title", "limit_count": 10,
		"rules": map[string]any{"match": "all", "conditions": []map[string]any{{"field": "genre", "op": "is", "value": "heavy metal"}}}}); code != 200 {
		t.Fatalf("smart: %d %v", code, out)
	}
	if _, err := s.store.DB.Exec(`UPDATE songs SET starred_at = '2026-11-21T10:00:00Z', rating = 5 WHERE id = 's9'`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.store.DB.Exec(`UPDATE smart_playlists SET refreshed_at = '2026-11-21T10:05:00Z', song_count = 1, duration = 300`); err != nil {
		t.Fatal(err)
	}

	code, body := rawCall(t, h, "pcx_ben_records", "GET", core.RecordsPath, "", nil)
	if code != 200 {
		t.Fatalf("records → %d %s", code, body)
	}
	var out struct {
		Format   string `json:"format"`
		Filtered bool   `json:"filtered"`
		Meta     struct {
			App           string `json:"app"`
			SchemaVersion string `json:"schema_version"`
		} `json:"meta"`
		Changes []struct {
			Kind   string         `json:"kind"`
			Record map[string]any `json:"record"`
		} `json:"changes"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatal(err)
	}
	if out.Format != "pocket-records/1" || out.Meta.SchemaVersion != "1" || !out.Filtered || out.Meta.App != "pocket-music" {
		t.Fatalf("answer: %s", body)
	}
	seen := map[string]bool{}
	count := map[string]int{}
	for _, c := range out.Changes {
		count[c.Kind]++
		for _, p := range core.RecordPaths(c.Record) {
			seen[c.Kind+"."+p] = true
		}
	}
	if count["listen"] != 2 || count["favourite"] != 1 || count["playlist"] != 1 {
		t.Fatalf("counts %v: %s", count, body)
	}
	for _, k := range records.Kinds {
		for _, f := range k.Fields {
			if !seen[k.Kind+"."+f] {
				t.Errorf("%s.%s is listed but in no record", k.Kind, f)
			}
		}
	}
	if l := out.Changes[0].Record; l["title"] != "Iron Will" || l["artist"] != "Ben Metal" || l["ms_played"] != 280000.0 || l["duration"] != 300.0 {
		t.Fatalf("listen: %v", l)
	}
	for _, bad := range []string{secret, "SECRET-DEVICE", "Blue Hour", "Ana Band", "path", "rules", "device"} {
		if strings.Contains(string(body), bad) {
			t.Errorf("the answer carries %q", bad)
		}
	}

	// the scope reaches this route and nothing else; move:export does not reach it
	for _, c := range []struct {
		tok, method, path string
		want              int
	}{
		{"pcx_ben_records", "GET", "/api/v1/export.json", 403},
		{"pcx_ben_records", "GET", core.PortablePath, 403},
		{"pcx_ben_records", "GET", "/api/v1/history", 403},
		{"pcx_ben_export", "GET", core.RecordsPath, 403},
		{"pcx_ben_read", "GET", core.RecordsPath, 403},
	} {
		if code, b := rawCall(t, h, c.tok, c.method, c.path, "", nil); code != c.want {
			t.Errorf("%s %s %s → %d, want %d (%s)", c.tok, c.method, c.path, code, c.want, b)
		}
	}

	if p := os.Getenv("POCKET_RECORDS_FIXTURE"); p != "" {
		var pretty any
		_ = json.Unmarshal(body, &pretty)
		b, _ := json.MarshalIndent(pretty, "", " ")
		if err := os.WriteFile(p, append(b, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}
