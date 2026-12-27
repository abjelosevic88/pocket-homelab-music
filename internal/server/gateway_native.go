package server

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/abjelosevic88/pocket-homelab-music/internal/store"
	"github.com/abjelosevic88/pocket-homelab-music/internal/subsonic"
)

// ---- Native OpenSubsonic /rest/* implementation ----
//
// When a person uses Pocket Music's built-in Pocket library (mode "native"),
// /rest/* answers Subsonic/OpenSubsonic phone & car apps directly from Pocket
// Music's SQLite catalog and MUSIC_DIR — no Navidrome needed.

func (s *Server) handleNativeGateway(w http.ResponseWriter, r *http.Request, u *store.User, mc *musicConn, method string, q url.Values, client string) {
	ctx := r.Context()
	f := strings.ToLower(q.Get("f"))
	callback := q.Get("callback")

	okReply := func(body map[string]any) {
		writeSubsonicOK(w, f, callback, body)
	}
	fail := func(code int, msg string) {
		gatewayError(w, f, code, msg)
	}

	switch method {
	case "ping":
		okReply(nil)

	case "getLicense":
		okReply(map[string]any{"license": map[string]any{"valid": true}})

	case "getOpenSubsonicExtensions":
		okReply(map[string]any{"openSubsonicExtensions": []map[string]any{
			{"name": "transcodeOffset", "versions": []int{1}},
			{"name": "songLyrics", "versions": []int{1}},
			{"name": "formPost", "versions": []int{1}},
			{"name": "apiKeyAuthentication", "versions": []int{1}},
		}})

	case "getMusicFolders":
		okReply(map[string]any{"musicFolders": map[string]any{
			"musicFolder": []map[string]any{{"id": 1, "name": "Music"}},
		}})

	case "getScanStatus":
		st, err := mc.c.ScanStatus(ctx)
		if err != nil {
			fail(0, err.Error())
			return
		}
		okReply(map[string]any{"scanStatus": map[string]any{
			"scanning": st.Scanning,
			"count":    st.Count,
			"lastScan": st.LastScan,
		}})

	case "startScan":
		_ = mc.c.StartScan(ctx)
		st, _ := mc.c.ScanStatus(ctx)
		count := 0
		if st != nil {
			count = st.Count
		}
		okReply(map[string]any{"scanStatus": map[string]any{"scanning": true, "count": count}})

	case "getUser":
		username := firstNonEmpty(q.Get("username"), mc.account)
		okReply(map[string]any{"user": map[string]any{
			"username":            username,
			"email":               u.Email,
			"scrobblingEnabled":   true,
			"adminRole":           u.Role == "admin",
			"settingsRole":        true,
			"downloadRole":        true,
			"uploadRole":          u.Role == "admin",
			"playlistRole":        true,
			"coverArtRole":        true,
			"commentRole":         true,
			"podcastRole":         false,
			"streamRole":          true,
			"jukeboxRole":         false,
			"shareRole":           false,
			"videoConversionRole": false,
			"folder":              []int{1},
		}})

	case "getUsers":
		okReply(map[string]any{"users": map[string]any{"user": []map[string]any{{
			"username": mc.account, "email": u.Email, "adminRole": u.Role == "admin",
			"streamRole": true, "downloadRole": true, "playlistRole": true, "scrobblingEnabled": true,
		}}}})

	case "getGenres":
		gs, _ := s.store.Genres(ctx, u.ID)
		items := make([]map[string]any, 0, len(gs))
		for _, g := range gs {
			items = append(items, map[string]any{"value": g.Name, "songCount": g.Songs, "albumCount": g.Albums})
		}
		okReply(map[string]any{"genres": map[string]any{"genre": items}})

	case "getArtists", "getIndexes":
		artists, _, _ := s.store.ListArtists(ctx, u.ID, store.ArtistFilter{AlbumArtist: true, Sort: "name", Limit: 50000})
		buckets := map[string][]map[string]any{}
		for _, ar := range artists {
			letter := "#"
			for _, r := range strings.ToUpper(ar.Name) {
				if unicode.IsLetter(r) && r >= 'A' && r <= 'Z' {
					letter = string(r)
				}
				break
			}
			buckets[letter] = append(buckets[letter], subsonicArtistMap(ar))
		}
		keys := make([]string, 0, len(buckets))
		for k := range buckets {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		idx := make([]map[string]any, 0, len(keys))
		for _, k := range keys {
			idx = append(idx, map[string]any{"name": k, "artist": buckets[k]})
		}
		if method == "getIndexes" {
			okReply(map[string]any{"indexes": map[string]any{"ignoredArticles": "The El La Los Las Le Les", "index": idx}})
		} else {
			okReply(map[string]any{"artists": map[string]any{"ignoredArticles": "The El La Los Las Le Les", "index": idx}})
		}

	case "getArtist":
		id := q.Get("id")
		ar, err := s.store.GetArtist(ctx, u.ID, id)
		if err != nil {
			fail(70, "artist not found")
			return
		}
		own, _, _ := s.store.ArtistAlbums(ctx, u.ID, id)
		als := make([]map[string]any, 0, len(own))
		for _, al := range own {
			als = append(als, subsonicAlbumMap(al))
		}
		m := subsonicArtistMap(*ar)
		m["album"] = als
		okReply(map[string]any{"artist": m})

	case "getAlbum", "getMusicDirectory":
		id := q.Get("id")
		al, err := s.store.GetAlbum(ctx, u.ID, id)
		if err != nil {
			fail(70, "album not found")
			return
		}
		songs, _ := s.store.AlbumSongs(ctx, u.ID, id)
		s.store.FillSongPlays(ctx, u.ID, songs)
		ss := make([]map[string]any, 0, len(songs))
		for _, so := range songs {
			ss = append(ss, subsonicSongMap(so))
		}
		if method == "getMusicDirectory" {
			okReply(map[string]any{"directory": map[string]any{"id": al.ID, "name": al.Name, "child": ss}})
		} else {
			m := subsonicAlbumMap(*al)
			m["song"] = ss
			okReply(map[string]any{"album": m})
		}

	case "getSong":
		id := q.Get("id")
		so, err := s.store.GetSong(ctx, u.ID, id)
		if err != nil {
			fail(70, "song not found")
			return
		}
		s.store.FillSongPlays(ctx, u.ID, []store.Song{*so})
		okReply(map[string]any{"song": subsonicSongMap(*so)})

	case "getAlbumList", "getAlbumList2":
		size := clampInt(atoiDef(q.Get("size"), 10), 1, 500)
		offset := max(atoiDef(q.Get("offset"), 0), 0)
		f := store.AlbumFilter{Limit: size, Offset: offset}
		switch q.Get("type") {
		case "newest":
			f.Sort = "added"
		case "random":
			f.Sort = "random"
		case "frequent", "recent":
			f.Sort = "plays"
		case "highest":
			f.Sort = "rating"
		case "starred":
			f.Starred = true
		case "alphabeticalByName":
			f.Sort = "name"
		case "alphabeticalByArtist":
			f.Sort = "artist"
		case "byGenre":
			f.Genre = q.Get("genre")
		case "byYear":
			f.Sort = "year"
		}
		als, _, _ := s.store.ListAlbums(ctx, u.ID, f)
		items := make([]map[string]any, 0, len(als))
		for _, al := range als {
			items = append(items, subsonicAlbumMap(al))
		}
		key := "albumList2"
		if method == "getAlbumList" {
			key = "albumList"
		}
		okReply(map[string]any{key: map[string]any{"album": items}})

	case "getRandomSongs":
		size := clampInt(atoiDef(q.Get("size"), 10), 1, 500)
		var where []string
		var args []any
		if g := q.Get("genre"); g != "" {
			where = append(where, "genres LIKE ?")
			args = append(args, "%|"+g+"|%")
		}
		if fy := atoiDef(q.Get("fromYear"), 0); fy > 0 {
			where = append(where, "year >= ?")
			args = append(args, fy)
		}
		if ty := atoiDef(q.Get("toYear"), 0); ty > 0 {
			where = append(where, "year <= ?")
			args = append(args, ty)
		}
		songs, _ := s.store.QuerySongs(ctx, u.ID, strings.Join(where, " AND "), "random()", size, args...)
		items := make([]map[string]any, 0, len(songs))
		for _, so := range songs {
			items = append(items, subsonicSongMap(so))
		}
		okReply(map[string]any{"randomSongs": map[string]any{"song": items}})

	case "getSongsByGenre":
		g := q.Get("genre")
		count := clampInt(atoiDef(q.Get("count"), 10), 1, 500)
		offset := max(atoiDef(q.Get("offset"), 0), 0)
		songs, _ := s.store.QuerySongs(ctx, u.ID, "genres LIKE ?", fmt.Sprintf("album_id, disc, track LIMIT %d OFFSET %d", count, offset), 0, "%|"+g+"|%")
		items := make([]map[string]any, 0, len(songs))
		for _, so := range songs {
			items = append(items, subsonicSongMap(so))
		}
		okReply(map[string]any{"songsByGenre": map[string]any{"song": items}})

	case "search2", "search3":
		query := strings.TrimSpace(q.Get("query"))
		arC := clampInt(atoiDef(q.Get("artistCount"), 20), 0, 500)
		arO := max(atoiDef(q.Get("artistOffset"), 0), 0)
		alC := clampInt(atoiDef(q.Get("albumCount"), 20), 0, 500)
		alO := max(atoiDef(q.Get("albumOffset"), 0), 0)
		soC := clampInt(atoiDef(q.Get("songCount"), 20), 0, 500)
		soO := max(atoiDef(q.Get("songOffset"), 0), 0)
		var arOut, alOut, soOut []map[string]any
		if query == "" || query == `""` {
			if arC > 0 {
				ars, _, _ := s.store.ListArtists(ctx, u.ID, store.ArtistFilter{Limit: arC, Offset: arO})
				for _, a := range ars {
					arOut = append(arOut, subsonicArtistMap(a))
				}
			}
			if alC > 0 {
				als, _, _ := s.store.ListAlbums(ctx, u.ID, store.AlbumFilter{Limit: alC, Offset: alO})
				for _, a := range als {
					alOut = append(alOut, subsonicAlbumMap(a))
				}
			}
			if soC > 0 {
				sos, _ := s.store.QuerySongs(ctx, u.ID, "", fmt.Sprintf("album_id, disc, track LIMIT %d OFFSET %d", soC, soO), 0)
				for _, so := range sos {
					soOut = append(soOut, subsonicSongMap(so))
				}
			}
		} else {
			ars, als, sos := s.searchIndex(ctx, u.ID, query, max(arC+arO, max(alC+alO, soC+soO)))
			for _, a := range sliceRange(ars, arO, arC) {
				arOut = append(arOut, subsonicArtistMap(a))
			}
			for _, a := range sliceRange(als, alO, alC) {
				alOut = append(alOut, subsonicAlbumMap(a))
			}
			for _, so := range sliceRange(sos, soO, soC) {
				soOut = append(soOut, subsonicSongMap(so))
			}
		}
		key := "searchResult3"
		if method == "search2" {
			key = "searchResult2"
		}
		okReply(map[string]any{key: map[string]any{"artist": nn(arOut), "album": nn(alOut), "song": nn(soOut)}})

	case "getStarred", "getStarred2":
		ars, als, sos, _ := mc.c.Starred(ctx)
		arOut := make([]map[string]any, 0, len(ars))
		for _, a := range ars {
			arOut = append(arOut, map[string]any{"id": a.ID, "name": a.Name, "albumCount": a.AlbumCount, "starred": a.Starred})
		}
		alOut := make([]map[string]any, 0, len(als))
		for _, a := range als {
			alOut = append(alOut, map[string]any{"id": a.ID, "name": a.Name, "artist": a.Artist, "artistId": a.ArtistID, "coverArt": a.ID, "songCount": a.SongCount, "duration": a.Duration, "year": a.Year, "starred": a.Starred})
		}
		soOut := make([]map[string]any, 0, len(sos))
		for _, so := range sos {
			soOut = append(soOut, subsonicSongMap(indexSong(so)))
		}
		key := "starred2"
		if method == "getStarred" {
			key = "starred"
		}
		okReply(map[string]any{key: map[string]any{"artist": arOut, "album": alOut, "song": soOut}})

	case "star", "unstar":
		on := method == "star"
		for _, id := range q["id"] {
			kind := nativeKindForID(id)
			_ = mc.c.Star(ctx, on, kind, id)
			_ = s.store.SetStarred(ctx, u.ID, kind, id, on)
		}
		for _, id := range q["albumId"] {
			_ = mc.c.Star(ctx, on, "album", id)
			_ = s.store.SetStarred(ctx, u.ID, "album", id, on)
		}
		for _, id := range q["artistId"] {
			_ = mc.c.Star(ctx, on, "artist", id)
			_ = s.store.SetStarred(ctx, u.ID, "artist", id, on)
		}
		s.gatewayChanged(ctx, u, method, q)
		okReply(nil)

	case "setRating":
		rating := clampInt(atoiDef(q.Get("rating"), 0), 0, 5)
		id := q.Get("id")
		if id != "" {
			_ = mc.c.Rate(ctx, id, rating)
			s.gatewayChanged(ctx, u, method, q)
		}
		okReply(nil)

	case "getPlaylists":
		pls, _ := mc.c.Playlists(ctx)
		out := make([]map[string]any, 0, len(pls))
		for _, p := range pls {
			out = append(out, subsonicPlaylistMap(p))
		}
		okReply(map[string]any{"playlists": map[string]any{"playlist": out}})

	case "getPlaylist":
		p, err := mc.c.Playlist(ctx, q.Get("id"))
		if err != nil {
			fail(70, "playlist not found")
			return
		}
		m := subsonicPlaylistMap(p.Playlist)
		entries := make([]map[string]any, 0, len(p.Entry))
		for _, e := range p.Entry {
			entries = append(entries, subsonicSongMap(indexSong(e)))
		}
		m["entry"] = entries
		okReply(map[string]any{"playlist": m})

	case "createPlaylist":
		p, err := mc.c.CreatePlaylist(ctx, q.Get("playlistId"), q.Get("name"), q["songId"])
		if err != nil {
			fail(70, err.Error())
			return
		}
		s.gatewayChanged(ctx, u, method, q)
		m := subsonicPlaylistMap(p.Playlist)
		entries := make([]map[string]any, 0, len(p.Entry))
		for _, e := range p.Entry {
			entries = append(entries, subsonicSongMap(indexSong(e)))
		}
		m["entry"] = entries
		okReply(map[string]any{"playlist": m})

	case "updatePlaylist":
		var uPl subsonic.PlaylistUpdate
		if v := q.Get("name"); q.Has("name") {
			uPl.Name = &v
		}
		if v := q.Get("comment"); q.Has("comment") {
			uPl.Comment = &v
		}
		if q.Has("public") {
			pub := q.Get("public") == "true" || q.Get("public") == "1"
			uPl.Public = &pub
		}
		uPl.Add = q["songIdToAdd"]
		for _, sidx := range q["songIndexToRemove"] {
			if n, err := strconv.Atoi(sidx); err == nil {
				uPl.RemoveIndex = append(uPl.RemoveIndex, n)
			}
		}
		if err := mc.c.UpdatePlaylist(ctx, q.Get("playlistId"), uPl); err != nil {
			fail(70, err.Error())
			return
		}
		s.gatewayChanged(ctx, u, method, q)
		okReply(nil)

	case "deletePlaylist":
		if err := mc.c.DeletePlaylist(ctx, q.Get("id")); err != nil {
			fail(70, err.Error())
			return
		}
		s.gatewayChanged(ctx, u, method, q)
		okReply(nil)

	case "scrobble":
		s.gatewayScrobble(ctx, u, mc, q, client)
		if q.Get("submission") == "false" && len(q["id"]) > 0 {
			s.nativeNP.set(u.ID, mc.account, firstNonEmpty(client, "Subsonic app"), q["id"][0])
		}
		okReply(nil)

	case "getNowPlaying":
		es, _ := mc.c.NowPlaying(ctx)
		out := make([]map[string]any, 0, len(es))
		for _, e := range es {
			m := subsonicSongMap(indexSong(e.Song))
			m["username"] = e.Username
			m["minutesAgo"] = e.MinutesAgo
			m["playerName"] = e.PlayerName
			out = append(out, m)
		}
		okReply(map[string]any{"nowPlaying": map[string]any{"entry": out}})

	case "savePlayQueue":
		pos, _ := strconv.ParseInt(q.Get("position"), 10, 64)
		_ = s.store.SaveNativePlayQueue(ctx, u.ID, q.Get("current"), pos, q["id"], firstNonEmpty(client, "Subsonic app"))
		okReply(nil)

	case "getPlayQueue":
		pq, err := s.store.GetNativePlayQueue(ctx, u.ID)
		if err != nil {
			okReply(nil)
			return
		}
		songs, _ := s.store.SongsByID(ctx, u.ID, pq.SongIDs)
		entries := make([]map[string]any, 0, len(songs))
		for _, so := range songs {
			entries = append(entries, subsonicSongMap(so))
		}
		okReply(map[string]any{"playQueue": map[string]any{
			"current":   pq.CurrentID,
			"position":  pq.PositionMS,
			"username":  mc.account,
			"changed":   pq.ChangedAt,
			"changedBy": pq.ChangedBy,
			"entry":     entries,
		}})

	case "getLyricsBySongId":
		sets, _ := mc.c.Lyrics(ctx, q.Get("id"))
		okReply(map[string]any{"lyricsList": map[string]any{"structuredLyrics": sets}})

	case "getLyrics":
		okReply(map[string]any{"lyrics": map[string]any{"artist": q.Get("artist"), "title": q.Get("title"), "value": ""}})

	case "getArtistInfo", "getArtistInfo2":
		info, _ := mc.c.ArtistInfo(ctx, q.Get("id"), clampInt(atoiDef(q.Get("count"), 20), 0, 50))
		key := "artistInfo2"
		if method == "getArtistInfo" {
			key = "artistInfo"
		}
		sim := []map[string]any{}
		if info != nil {
			for _, a := range info.SimilarArtist {
				sim = append(sim, map[string]any{"id": a.ID, "name": a.Name, "albumCount": a.AlbumCount})
			}
		}
		okReply(map[string]any{key: map[string]any{"similarArtist": sim}})

	case "getAlbumInfo", "getAlbumInfo2":
		key := "albumInfo"
		okReply(map[string]any{key: map[string]any{}})

	case "getSimilarSongs", "getSimilarSongs2":
		ss, _ := mc.c.SimilarSongs(ctx, q.Get("id"), clampInt(atoiDef(q.Get("count"), 25), 1, 200))
		items := make([]map[string]any, 0, len(ss))
		for _, so := range ss {
			items = append(items, subsonicSongMap(indexSong(so)))
		}
		key := "similarSongs2"
		if method == "getSimilarSongs" {
			key = "similarSongs"
		}
		okReply(map[string]any{key: map[string]any{"song": items}})

	case "getTopSongs":
		ss, _ := mc.c.TopSongs(ctx, q.Get("artist"), clampInt(atoiDef(q.Get("count"), 20), 1, 100))
		items := make([]map[string]any, 0, len(ss))
		for _, so := range ss {
			items = append(items, subsonicSongMap(indexSong(so)))
		}
		okReply(map[string]any{"topSongs": map[string]any{"song": items}})

	case "stream":
		if s.native == nil {
			fail(70, "song not found")
			return
		}
		br := q.Get("maxBitRate")
		fmtStr := q.Get("format")
		if fmtStr == "raw" {
			br = ""
		}
		off := atoiDef(q.Get("timeOffset"), 0)
		if err := s.native.ServeStream(w, r, q.Get("id"), br, fmtStr, off); err != nil {
			fail(70, "song not found")
		}

	case "download":
		if s.native == nil {
			fail(70, "song not found")
			return
		}
		if err := s.native.ServeDownload(w, r, q.Get("id")); err != nil {
			fail(70, "song not found")
		}

	case "getCoverArt":
		if s.native == nil || !s.native.ServeCover(w, r, q.Get("id"), atoiDef(q.Get("size"), 0)) {
			fail(70, "cover not found")
		}

	case "getAvatar":
		fail(70, "no avatar")

	default:
		fail(0, "unsupported method: "+method)
	}
}

func subsonicSongMap(so store.Song) map[string]any {
	m := map[string]any{
		"id":           so.ID,
		"parent":       so.AlbumID,
		"isDir":        false,
		"title":        so.Title,
		"album":        so.Album,
		"albumId":      so.AlbumID,
		"artist":       so.Artist,
		"artistId":     so.ArtistID,
		"track":        so.Track,
		"discNumber":   so.Disc,
		"year":         so.Year,
		"genre":        so.Genre,
		"coverArt":     so.AlbumID,
		"size":         so.Size,
		"suffix":       so.Suffix,
		"duration":     so.Duration,
		"bitRate":      so.Bitrate,
		"bitDepth":     so.BitDepth,
		"samplingRate": so.SampleRate,
		"path":         so.Path,
		"created":      so.AddedAt,
		"type":         "music",
		"mediaType":    "song",
		"playCount":    so.Plays,
	}
	if so.StarredAt != "" {
		m["starred"] = so.StarredAt
	}
	if so.Rating > 0 {
		m["userRating"] = so.Rating
	}
	if so.MBID != "" {
		m["musicBrainzId"] = so.MBID
	}
	if so.BPM > 0 {
		m["bpm"] = so.BPM
	}
	if so.AlbumArtist != "" {
		m["albumArtists"] = []map[string]any{{"id": so.AlbumArtistID, "name": so.AlbumArtist}}
	}
	if gs := store.SplitGenres(so.Genres); len(gs) > 0 {
		arr := make([]map[string]any, 0, len(gs))
		for _, g := range gs {
			arr = append(arr, map[string]any{"name": g})
		}
		m["genres"] = arr
	}
	if so.RGTrack != nil || so.RGAlbum != nil || so.RGPeak != nil {
		rg := map[string]any{}
		if so.RGTrack != nil {
			rg["trackGain"] = *so.RGTrack
		}
		if so.RGAlbum != nil {
			rg["albumGain"] = *so.RGAlbum
		}
		if so.RGPeak != nil {
			rg["trackPeak"] = *so.RGPeak
		}
		m["replayGain"] = rg
	}
	return m
}

func subsonicAlbumMap(al store.Album) map[string]any {
	m := map[string]any{
		"id":            al.ID,
		"name":          al.Name,
		"title":         al.Name,
		"artist":        al.Artist,
		"artistId":      al.ArtistID,
		"coverArt":      al.ID,
		"songCount":     al.SongCount,
		"duration":      al.Duration,
		"year":          al.Year,
		"genre":         al.Genre,
		"created":       al.AddedAt,
		"isCompilation": al.Compilation,
		"playCount":     al.Plays,
	}
	if al.StarredAt != "" {
		m["starred"] = al.StarredAt
	}
	if al.Rating > 0 {
		m["userRating"] = al.Rating
	}
	if al.MBID != "" {
		m["musicBrainzId"] = al.MBID
	}
	return m
}

func subsonicArtistMap(ar store.Artist) map[string]any {
	m := map[string]any{
		"id":         ar.ID,
		"name":       ar.Name,
		"coverArt":   ar.ID,
		"albumCount": ar.AlbumCount,
	}
	if ar.StarredAt != "" {
		m["starred"] = ar.StarredAt
	}
	if ar.Rating > 0 {
		m["userRating"] = ar.Rating
	}
	if ar.MBID != "" {
		m["musicBrainzId"] = ar.MBID
	}
	return m
}

func subsonicPlaylistMap(p subsonic.Playlist) map[string]any {
	return map[string]any{
		"id":        p.ID,
		"name":      p.Name,
		"comment":   p.Comment,
		"owner":     p.Owner,
		"public":    p.Public,
		"songCount": p.SongCount,
		"duration":  p.Duration,
		"created":   p.Created,
		"changed":   p.Changed,
		"coverArt":  p.CoverArt,
	}
}

func writeSubsonicOK(w http.ResponseWriter, format, callback string, body map[string]any) {
	env := map[string]any{
		"status":        "ok",
		"version":       "1.16.1",
		"type":          "pocket-music",
		"serverVersion": Version,
		"openSubsonic":  true,
	}
	for k, v := range body {
		env[k] = v
	}
	if format == "json" || format == "jsonp" {
		b, _ := json.Marshal(map[string]any{"subsonic-response": env})
		if format == "jsonp" && callback != "" {
			w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
			_, _ = w.Write([]byte(callback + "("))
			_, _ = w.Write(b)
			_, _ = w.Write([]byte(");"))
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_, _ = w.Write(b)
		return
	}
	// Default: Subsonic XML
	w.Header().Set("Content-Type", "text/xml; charset=utf-8")
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>`)
	fmt.Fprintf(&b, `<subsonic-response xmlns="http://subsonic.org/restapi" status="ok" version="1.16.1" type="pocket-music" serverVersion=%q openSubsonic="true">`, Version)
	for k, v := range body {
		writeXMLNode(&b, k, v)
	}
	b.WriteString(`</subsonic-response>`)
	_, _ = w.Write([]byte(b.String()))
}

func writeXMLNode(b *strings.Builder, name string, v any) {
	switch x := v.(type) {
	case nil:
		return
	case map[string]any:
		attrs := map[string]string{}
		var children [][2]any
		var text string
		for k, val := range x {
			if k == "value" {
				text = fmt.Sprint(val)
				continue
			}
			switch val.(type) {
			case map[string]any, []map[string]any, []int, []subsonic.Lyrics:
				children = append(children, [2]any{k, val})
			default:
				if val != nil && fmt.Sprint(val) != "" {
					attrs[k] = fmt.Sprint(val)
				}
			}
		}
		b.WriteByte('<')
		b.WriteString(name)
		keys := make([]string, 0, len(attrs))
		for k := range attrs {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			b.WriteByte(' ')
			b.WriteString(k)
			b.WriteString(`="`)
			_ = xml.EscapeText(b, []byte(attrs[k]))
			b.WriteByte('"')
		}
		if len(children) == 0 && text == "" {
			b.WriteString("/>")
			return
		}
		b.WriteByte('>')
		if text != "" {
			_ = xml.EscapeText(b, []byte(text))
		}
		for _, ch := range children {
			writeXMLNode(b, ch[0].(string), ch[1])
		}
		b.WriteString("</")
		b.WriteString(name)
		b.WriteByte('>')
	case []map[string]any:
		for _, item := range x {
			writeXMLNode(b, name, item)
		}
	case []int:
		for _, n := range x {
			fmt.Fprintf(b, "<%s>%d</%s>", name, n, name)
		}
	case []subsonic.Lyrics:
		for _, l := range x {
			fmt.Fprintf(b, `<%s synced="%v">`, name, l.Synced)
			for _, ln := range l.Line {
				if ln.Start != nil {
					fmt.Fprintf(b, `<line start="%d">`, *ln.Start)
				} else {
					b.WriteString(`<line>`)
				}
				_ = xml.EscapeText(b, []byte(ln.Value))
				b.WriteString(`</line>`)
			}
			fmt.Fprintf(b, "</%s>", name)
		}
	}
}

func atoiDef(s string, def int) int {
	if s == "" {
		return def
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		return def
	}
	return n
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func sliceRange[T any](xs []T, off, n int) []T {
	if n <= 0 || off >= len(xs) {
		return nil
	}
	return xs[off:min(len(xs), off+n)]
}

func nn(xs []map[string]any) []map[string]any {
	if xs == nil {
		return []map[string]any{}
	}
	return xs
}

// Keep context imported for future extensions if needed.
var _ = context.Background
var _ = time.Now
