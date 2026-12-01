package server

import (
	"net/http"
	"strconv"

	core "github.com/abjelosevic88/pocket-homelab-core/sdk"
)

// records is what a reader that only analyses (Pocket Insights) may read
// under pocket:records (docs/records.md in pocket-homelab-core): what the
// person listened to, the songs they loved and their smart playlists, cut
// down to these fields. Never the device, file paths, lyrics, playlist
// descriptions or rules.
var records = &core.Records{
	Schema: "1",
	Meta: func(r *http.Request) (map[string]any, error) {
		return map[string]any{"app": "pocket-music", "version": Version}, nil
	},
	Kinds: []core.RecordKind{
		{
			Kind: "listen",
			Fields: []string{"id", "song_id", "title", "artist", "artist_id", "album", "album_id", "genre", "duration",
				"played_at", "ms_played", "source", "created_at"},
		},
		{
			Kind:   "favourite",
			Fields: []string{"id", "title", "artist", "artist_id", "album", "album_id", "genre", "year", "duration", "starred_at", "rating"},
		},
		{
			Kind:   "playlist",
			Fields: []string{"id", "name", "song_count", "duration", "refreshed_at", "created_at", "updated_at"},
		},
	},
}

// recordsRoute is records bound to this server's store: the person's own
// listening history (as the export), loved songs and smart playlists.
func (s *Server) recordsRoute() *core.Records {
	rs := *records
	rs.Kinds = append([]core.RecordKind(nil), records.Kinds...)
	rs.Kinds[0].List = func(r *http.Request) (map[string]any, error) {
		ls, err := s.store.Listens(r.Context(), actorID(r.Context()), "", "", -1, "")
		if err != nil {
			return nil, err
		}
		out := make(map[string]any, len(ls))
		for _, l := range ls {
			out[strconv.FormatInt(l.ID, 10)] = l // cut down to Fields by the SDK
		}
		return out, nil
	}
	rs.Kinds[1].List = func(r *http.Request) (map[string]any, error) {
		songs, err := s.store.StarredSongs(r.Context(), actorID(r.Context()))
		if err != nil {
			return nil, err
		}
		out := make(map[string]any, len(songs))
		for _, so := range songs {
			out[so.ID] = so
		}
		return out, nil
	}
	rs.Kinds[2].List = func(r *http.Request) (map[string]any, error) {
		ps, err := s.store.ListSmart(r.Context(), actorID(r.Context()))
		if err != nil {
			return nil, err
		}
		out := make(map[string]any, len(ps))
		for _, p := range ps {
			out[strconv.FormatInt(p.ID, 10)] = p
		}
		return out, nil
	}
	return &rs
}
