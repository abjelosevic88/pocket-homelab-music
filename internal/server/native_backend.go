package server

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/abjelosevic88/pocket-homelab-music/internal/native"
	"github.com/abjelosevic88/pocket-homelab-music/internal/store"
	"github.com/abjelosevic88/pocket-homelab-music/internal/subsonic"
)

// musicClient is the narrow seam between Pocket Music and its library backend:
// both *subsonic.Client (Navidrome / OpenSubsonic) and *nativeBackend (Pocket
// Music's built-in engine over MUSIC_DIR) implement it.
type musicClient interface {
	Ping(ctx context.Context) (string, string, error)
	ScanStatus(ctx context.Context) (*subsonic.ScanStatus, error)
	StartScan(ctx context.Context) error
	SearchAll(ctx context.Context, songOffset, songCount, albumOffset, albumCount, artistOffset, artistCount int) ([]subsonic.Song, []subsonic.Album, []subsonic.Artist, error)
	Search(ctx context.Context, q string, artists, albums, songs int) ([]subsonic.Artist, []subsonic.Album, []subsonic.Song, error)
	Artist(ctx context.Context, id string) (*subsonic.ArtistWithAlbums, error)
	ArtistInfo(ctx context.Context, id string, similar int) (*subsonic.ArtistInfo, error)
	Album(ctx context.Context, id string) (*subsonic.AlbumWithSongs, error)
	AlbumInfo(ctx context.Context, id string) (*subsonic.AlbumInfo, error)
	Song(ctx context.Context, id string) (*subsonic.Song, error)
	SimilarSongs(ctx context.Context, id string, count int) ([]subsonic.Song, error)
	TopSongs(ctx context.Context, artist string, count int) ([]subsonic.Song, error)
	Starred(ctx context.Context) ([]subsonic.Artist, []subsonic.Album, []subsonic.Song, error)
	Star(ctx context.Context, on bool, kind, id string) error
	Rate(ctx context.Context, id string, rating int) error
	Scrobble(ctx context.Context, id string, at time.Time, submission bool) error
	Lyrics(ctx context.Context, id string) ([]subsonic.Lyrics, error)
	Playlists(ctx context.Context) ([]subsonic.Playlist, error)
	Playlist(ctx context.Context, id string) (*subsonic.PlaylistWithSongs, error)
	CreatePlaylist(ctx context.Context, id, name string, songIDs []string) (*subsonic.PlaylistWithSongs, error)
	UpdatePlaylist(ctx context.Context, id string, u subsonic.PlaylistUpdate) error
	UpdatePlaylistComment(ctx context.Context, id, comment string) error
	DeletePlaylist(ctx context.Context, id string) error
	NowPlaying(ctx context.Context) ([]subsonic.NowPlayingEntry, error)
	Open(ctx context.Context, method string, params url.Values, h http.Header) (*http.Response, error)
}

var _ musicClient = (*subsonic.Client)(nil)
var _ musicClient = (*nativeBackend)(nil)

// nativeNowPlaying tracks active playback reported via Scrobble(submission=false).
type nativeNowPlaying struct {
	mu      sync.Mutex
	entries map[string]nativeNPEntry // key: uid + ":" + player
}

type nativeNPEntry struct {
	userID   int64
	username string
	player   string
	songID   string
	at       time.Time
}

func (n *nativeNowPlaying) set(uid int64, username, player, songID string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.entries == nil {
		n.entries = map[string]nativeNPEntry{}
	}
	if player == "" {
		player = subsonic.ClientName
	}
	n.entries[username+":"+player] = nativeNPEntry{userID: uid, username: username, player: player, songID: songID, at: time.Now()}
}

func (n *nativeNowPlaying) list(uid int64) []nativeNPEntry {
	n.mu.Lock()
	defer n.mu.Unlock()
	var out []nativeNPEntry
	for k, e := range n.entries {
		if time.Since(e.at) > 15*time.Minute {
			delete(n.entries, k)
			continue
		}
		if e.userID == uid {
			out = append(out, e)
		}
	}
	return out
}

// nativeBackend adapts *native.Engine + *store.Store to musicClient for one user.
type nativeBackend struct {
	s       *Server
	u       *store.User
	account string
}

func (b *nativeBackend) Ping(ctx context.Context) (string, string, error) {
	if b.s.native == nil {
		return "", "", errors.New("native library is not configured")
	}
	return "Pocket Music", Version, nil
}

func (b *nativeBackend) ScanStatus(ctx context.Context) (*subsonic.ScanStatus, error) {
	if b.s.native == nil {
		return nil, errors.New("native library is not configured")
	}
	scanning, count, lastScan, _ := b.s.native.Status()
	return &subsonic.ScanStatus{Scanning: scanning, Count: count, LastScan: lastScan}, nil
}

func (b *nativeBackend) StartScan(ctx context.Context) error {
	if b.s.native == nil {
		return errors.New("native library is not configured")
	}
	b.s.scanNativeSoon()
	return nil
}

func (b *nativeBackend) SearchAll(ctx context.Context, songOffset, songCount, albumOffset, albumCount, artistOffset, artistCount int) ([]subsonic.Song, []subsonic.Album, []subsonic.Artist, error) {
	songs, albums, artists, err := b.s.native.BuildCatalog(ctx, b.u.ID)
	if err != nil {
		return nil, nil, nil, err
	}
	var outS []subsonic.Song
	if songCount > 0 && songOffset < len(songs) {
		end := min(len(songs), songOffset+songCount)
		outS = make([]subsonic.Song, 0, end-songOffset)
		for _, so := range songs[songOffset:end] {
			outS = append(outS, storeToSubsonicSong(so))
		}
	}
	var outAl []subsonic.Album
	if albumCount > 0 && albumOffset < len(albums) {
		end := min(len(albums), albumOffset+albumCount)
		outAl = make([]subsonic.Album, 0, end-albumOffset)
		for _, al := range albums[albumOffset:end] {
			outAl = append(outAl, storeToSubsonicAlbum(al))
		}
	}
	var outAr []subsonic.Artist
	if artistCount > 0 && artistOffset < len(artists) {
		end := min(len(artists), artistOffset+artistCount)
		outAr = make([]subsonic.Artist, 0, end-artistOffset)
		for _, ar := range artists[artistOffset:end] {
			outAr = append(outAr, storeToSubsonicArtist(ar))
		}
	}
	return outS, outAl, outAr, nil
}

func (b *nativeBackend) Search(ctx context.Context, q string, artistsN, albumsN, songsN int) ([]subsonic.Artist, []subsonic.Album, []subsonic.Song, error) {
	ar, al, so := b.s.searchIndex(ctx, b.u.ID, q, max(artistsN, max(albumsN, songsN)))
	if len(ar) > artistsN {
		ar = ar[:artistsN]
	}
	if len(al) > albumsN {
		al = al[:albumsN]
	}
	if len(so) > songsN {
		so = so[:songsN]
	}
	outAr := make([]subsonic.Artist, 0, len(ar))
	for _, a := range ar {
		outAr = append(outAr, storeToSubsonicArtist(a))
	}
	outAl := make([]subsonic.Album, 0, len(al))
	for _, a := range al {
		outAl = append(outAl, storeToSubsonicAlbum(a))
	}
	outSo := make([]subsonic.Song, 0, len(so))
	for _, s := range so {
		outSo = append(outSo, storeToSubsonicSong(s))
	}
	return outAr, outAl, outSo, nil
}

func (b *nativeBackend) Artist(ctx context.Context, id string) (*subsonic.ArtistWithAlbums, error) {
	a, err := b.s.store.GetArtist(ctx, b.u.ID, id)
	if err != nil {
		return nil, &subsonic.Error{Code: 70, Message: "artist not found"}
	}
	own, _, _ := b.s.store.ArtistAlbums(ctx, b.u.ID, id)
	out := &subsonic.ArtistWithAlbums{Artist: storeToSubsonicArtist(*a), Album: make([]subsonic.Album, 0, len(own))}
	for _, al := range own {
		out.Album = append(out.Album, storeToSubsonicAlbum(al))
	}
	return out, nil
}

func (b *nativeBackend) ArtistInfo(ctx context.Context, id string, similar int) (*subsonic.ArtistInfo, error) {
	a, err := b.s.store.GetArtist(ctx, b.u.ID, id)
	if err != nil {
		return &subsonic.ArtistInfo{}, nil
	}
	// Find local artists sharing genres with this artist's songs.
	songs, _ := b.s.store.QuerySongs(ctx, b.u.ID, `artist_id = ? OR album_artist_id = ?`, ``, 200, id, id)
	genres := map[string]bool{}
	for _, so := range songs {
		for _, g := range store.SplitGenres(so.Genres) {
			genres[g] = true
		}
	}
	info := &subsonic.ArtistInfo{MusicBrainzID: a.MBID}
	if len(genres) == 0 || similar <= 0 {
		return info, nil
	}
	all, _, _ := b.s.store.ListArtists(ctx, b.u.ID, store.ArtistFilter{AlbumArtist: true, Limit: 500})
	scores := map[string]int{}
	for g := range genres {
		gSongs, _ := b.s.store.QuerySongs(ctx, b.u.ID, `genres LIKE ?`, ``, 500, "%|"+g+"|%")
		for _, so := range gSongs {
			aid := firstNonEmpty(so.AlbumArtistID, so.ArtistID)
			if aid != "" && aid != id {
				scores[aid]++
			}
		}
	}
	sort.Slice(all, func(i, j int) bool { return scores[all[i].ID] > scores[all[j].ID] })
	for _, ar := range all {
		if scores[ar.ID] == 0 {
			break
		}
		info.SimilarArtist = append(info.SimilarArtist, storeToSubsonicArtist(ar))
		if len(info.SimilarArtist) >= similar {
			break
		}
	}
	return info, nil
}

func (b *nativeBackend) Album(ctx context.Context, id string) (*subsonic.AlbumWithSongs, error) {
	al, err := b.s.store.GetAlbum(ctx, b.u.ID, id)
	if err != nil {
		return nil, &subsonic.Error{Code: 70, Message: "album not found"}
	}
	songs, _ := b.s.store.AlbumSongs(ctx, b.u.ID, id)
	out := &subsonic.AlbumWithSongs{Album: storeToSubsonicAlbum(*al), Song: make([]subsonic.Song, 0, len(songs))}
	for _, so := range songs {
		out.Song = append(out.Song, storeToSubsonicSong(so))
	}
	return out, nil
}

func (b *nativeBackend) AlbumInfo(ctx context.Context, id string) (*subsonic.AlbumInfo, error) {
	al, err := b.s.store.GetAlbum(ctx, b.u.ID, id)
	if err != nil {
		return &subsonic.AlbumInfo{}, nil
	}
	return &subsonic.AlbumInfo{MusicBrainzID: al.MBID}, nil
}

func (b *nativeBackend) Song(ctx context.Context, id string) (*subsonic.Song, error) {
	so, err := b.s.store.GetSong(ctx, b.u.ID, id)
	if err != nil {
		return nil, &subsonic.Error{Code: 70, Message: "song not found"}
	}
	res := storeToSubsonicSong(*so)
	return &res, nil
}

func (b *nativeBackend) SimilarSongs(ctx context.Context, id string, count int) ([]subsonic.Song, error) {
	if count <= 0 {
		count = 25
	}
	so, err := b.s.store.GetSong(ctx, b.u.ID, id)
	if err != nil || so.Genre == "" {
		return nil, nil
	}
	peers, _ := b.s.store.QuerySongs(ctx, b.u.ID, `genres LIKE ? AND id <> ?`, `random()`, count, "%|"+so.Genre+"|%", id)
	out := make([]subsonic.Song, 0, len(peers))
	for _, p := range peers {
		out = append(out, storeToSubsonicSong(p))
	}
	return out, nil
}

func (b *nativeBackend) TopSongs(ctx context.Context, artist string, count int) ([]subsonic.Song, error) {
	if count <= 0 {
		count = 10
	}
	songs, _ := b.s.store.QuerySongs(ctx, b.u.ID, `LOWER(artist) = LOWER(?) OR LOWER(album_artist) = LOWER(?)`, ``, 200, artist, artist)
	b.s.store.FillSongPlays(ctx, b.u.ID, songs)
	sort.SliceStable(songs, func(i, j int) bool {
		if songs[i].Plays != songs[j].Plays {
			return songs[i].Plays > songs[j].Plays
		}
		return songs[i].StarredAt > songs[j].StarredAt
	})
	if len(songs) > count {
		songs = songs[:count]
	}
	out := make([]subsonic.Song, 0, len(songs))
	for _, s := range songs {
		out = append(out, storeToSubsonicSong(s))
	}
	return out, nil
}

func (b *nativeBackend) Starred(ctx context.Context) ([]subsonic.Artist, []subsonic.Album, []subsonic.Song, error) {
	stars, err := b.s.store.NativeStars(ctx, b.u.ID)
	if err != nil {
		return nil, nil, nil, err
	}
	arIDs := mapKeys(stars["artist"])
	alIDs := mapKeys(stars["album"])
	soIDs := mapKeys(stars["song"])
	ars, _ := b.s.store.ArtistsByID(ctx, b.u.ID, arIDs)
	als, _ := b.s.store.AlbumsByID(ctx, b.u.ID, alIDs)
	sos, _ := b.s.store.SongsByID(ctx, b.u.ID, soIDs)
	outAr := make([]subsonic.Artist, 0, len(ars))
	for _, a := range ars {
		outAr = append(outAr, storeToSubsonicArtist(a))
	}
	outAl := make([]subsonic.Album, 0, len(als))
	for _, a := range als {
		outAl = append(outAl, storeToSubsonicAlbum(a))
	}
	outSo := make([]subsonic.Song, 0, len(sos))
	for _, s := range sos {
		outSo = append(outSo, storeToSubsonicSong(s))
	}
	return outAr, outAl, outSo, nil
}

func (b *nativeBackend) Star(ctx context.Context, on bool, kind, id string) error {
	if kind == "" {
		kind = nativeKindForID(id)
	}
	return b.s.store.SetNativeStar(ctx, b.u.ID, kind, id, on)
}

func (b *nativeBackend) Rate(ctx context.Context, id string, rating int) error {
	return b.s.store.SetNativeRating(ctx, b.u.ID, nativeKindForID(id), id, rating)
}

func nativeKindForID(id string) string {
	switch {
	case strings.HasPrefix(id, "na_"):
		return "album"
	case strings.HasPrefix(id, "nr_"):
		return "artist"
	default:
		return "song"
	}
}

func (b *nativeBackend) Scrobble(ctx context.Context, id string, at time.Time, submission bool) error {
	if !submission {
		b.s.nativeNP.set(b.u.ID, b.account, subsonic.ClientName, id)
	}
	return nil
}

func (b *nativeBackend) Lyrics(ctx context.Context, id string) ([]subsonic.Lyrics, error) {
	if b.s.native == nil {
		return nil, nil
	}
	tr, err := b.s.store.GetNativeTrack(ctx, id)
	if err != nil {
		return nil, nil
	}
	abs, ok := b.s.native.AbsPath(tr.RelPath)
	if !ok {
		return nil, nil
	}
	raw := native.ReadEmbeddedLyrics(abs)
	if raw == "" {
		return nil, nil
	}
	parsed, synced := parseLRC(raw)
	if len(parsed) == 0 {
		return nil, nil
	}
	out := subsonic.Lyrics{Synced: synced}
	for _, l := range parsed {
		var start *int
		if l.T >= 0 {
			v := l.T
			start = &v
		}
		out.Line = append(out.Line, struct {
			Start *int   `json:"start"`
			Value string `json:"value"`
		}{Start: start, Value: l.Text})
	}
	return []subsonic.Lyrics{out}, nil
}

func (b *nativeBackend) Playlists(ctx context.Context) ([]subsonic.Playlist, error) {
	pls, err := b.s.store.ListNativePlaylists(ctx, b.u.ID)
	if err != nil {
		return nil, err
	}
	out := make([]subsonic.Playlist, 0, len(pls))
	for _, p := range pls {
		out = append(out, nativePlaylistToSubsonic(p))
	}
	return out, nil
}

func (b *nativeBackend) Playlist(ctx context.Context, id string) (*subsonic.PlaylistWithSongs, error) {
	p, ids, err := b.s.store.GetNativePlaylist(ctx, b.u.ID, id)
	if err != nil {
		return nil, &subsonic.Error{Code: 70, Message: "playlist not found"}
	}
	songs, _ := b.s.store.SongsByID(ctx, b.u.ID, ids)
	byID := map[string]store.Song{}
	for _, so := range songs {
		byID[so.ID] = so
	}
	entries := make([]subsonic.Song, 0, len(ids))
	dur := 0
	for _, sid := range ids {
		if so, ok := byID[sid]; ok {
			entries = append(entries, storeToSubsonicSong(so))
			dur += so.Duration
			if p.CoverArt == "" {
				p.CoverArt = so.AlbumID
			}
		}
	}
	p.SongCount = len(entries)
	p.Duration = dur
	return &subsonic.PlaylistWithSongs{Playlist: nativePlaylistToSubsonic(*p), Entry: entries}, nil
}

func (b *nativeBackend) CreatePlaylist(ctx context.Context, id, name string, songIDs []string) (*subsonic.PlaylistWithSongs, error) {
	p, err := b.s.store.CreateOrReplaceNativePlaylist(ctx, b.u.ID, id, name, songIDs)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, &subsonic.Error{Code: 70, Message: "playlist not found"}
		}
		return nil, err
	}
	return b.Playlist(ctx, p.ID)
}

func (b *nativeBackend) UpdatePlaylist(ctx context.Context, id string, u subsonic.PlaylistUpdate) error {
	err := b.s.store.UpdateNativePlaylist(ctx, b.u.ID, id, u.Name, u.Comment, u.Public, u.Add, u.RemoveIndex)
	if errors.Is(err, store.ErrNotFound) {
		return &subsonic.Error{Code: 70, Message: "playlist not found"}
	}
	return err
}

func (b *nativeBackend) UpdatePlaylistComment(ctx context.Context, id, comment string) error {
	return b.UpdatePlaylist(ctx, id, subsonic.PlaylistUpdate{Comment: &comment})
}

func (b *nativeBackend) DeletePlaylist(ctx context.Context, id string) error {
	err := b.s.store.DeleteNativePlaylist(ctx, b.u.ID, id)
	if errors.Is(err, store.ErrNotFound) {
		return &subsonic.Error{Code: 70, Message: "playlist not found"}
	}
	return err
}

func (b *nativeBackend) NowPlaying(ctx context.Context) ([]subsonic.NowPlayingEntry, error) {
	es := b.s.nativeNP.list(b.u.ID)
	out := make([]subsonic.NowPlayingEntry, 0, len(es))
	for _, e := range es {
		so, err := b.s.store.GetSong(ctx, b.u.ID, e.songID)
		if err != nil {
			continue
		}
		out = append(out, subsonic.NowPlayingEntry{
			Song:       storeToSubsonicSong(*so),
			Username:   e.username,
			MinutesAgo: int(time.Since(e.at).Minutes()),
			PlayerName: e.player,
		})
	}
	return out, nil
}

func (b *nativeBackend) Open(ctx context.Context, method string, params url.Values, h http.Header) (*http.Response, error) {
	return nil, errors.New("native backend serves media directly")
}

// ---- conversion helpers ----

func nativePlaylistToSubsonic(p store.NativePlaylist) subsonic.Playlist {
	return subsonic.Playlist{
		ID:        p.ID,
		Name:      p.Name,
		Comment:   p.Comment,
		Owner:     p.Owner,
		Public:    p.Public,
		SongCount: p.SongCount,
		Duration:  p.Duration,
		Created:   p.CreatedAt,
		Changed:   p.ChangedAt,
		CoverArt:  p.CoverArt,
	}
}

func storeToSubsonicSong(so store.Song) subsonic.Song {
	var gs []subsonic.Named
	for _, g := range store.SplitGenres(so.Genres) {
		gs = append(gs, subsonic.Named{Name: g})
	}
	var rg *subsonic.ReplayGain
	if so.RGTrack != nil || so.RGAlbum != nil || so.RGPeak != nil {
		rg = &subsonic.ReplayGain{}
		if so.RGTrack != nil {
			rg.TrackGain = *so.RGTrack
		}
		if so.RGAlbum != nil {
			rg.AlbumGain = *so.RGAlbum
		}
		if so.RGPeak != nil {
			rg.TrackPeak = *so.RGPeak
		}
	}
	return subsonic.Song{
		ID:            so.ID,
		Parent:        so.AlbumID,
		Title:         so.Title,
		Album:         so.Album,
		AlbumID:       so.AlbumID,
		Artist:        so.Artist,
		ArtistID:      so.ArtistID,
		DisplayArtist: so.Artist,
		AlbumArtists:  []subsonic.Ref{{ID: so.AlbumArtistID, Name: so.AlbumArtist}},
		Genre:         so.Genre,
		Genres:        gs,
		Year:          so.Year,
		Track:         so.Track,
		DiscNumber:    so.Disc,
		Duration:      so.Duration,
		BitRate:       so.Bitrate,
		BitDepth:      so.BitDepth,
		SamplingRate:  so.SampleRate,
		Suffix:        so.Suffix,
		Size:          so.Size,
		Path:          so.Path,
		CoverArt:      so.AlbumID,
		Created:       so.AddedAt,
		Starred:       so.StarredAt,
		UserRating:    so.Rating,
		PlayCount:     so.Plays,
		MusicBrainzID: so.MBID,
		BPM:           so.BPM,
		ReplayGain:    rg,
	}
}

func storeToSubsonicAlbum(al store.Album) subsonic.Album {
	var gs []subsonic.Named
	for _, g := range store.SplitGenres(al.Genres) {
		gs = append(gs, subsonic.Named{Name: g})
	}
	return subsonic.Album{
		ID:            al.ID,
		Name:          al.Name,
		SortName:      al.SortName,
		Artist:        al.Artist,
		ArtistID:      al.ArtistID,
		DisplayArtist: al.Artist,
		CoverArt:      al.ID,
		SongCount:     al.SongCount,
		Duration:      al.Duration,
		Year:          al.Year,
		Genre:         al.Genre,
		Genres:        gs,
		Created:       al.AddedAt,
		Starred:       al.StarredAt,
		UserRating:    al.Rating,
		PlayCount:     al.Plays,
		IsCompilation: al.Compilation,
		MusicBrainzID: al.MBID,
	}
}

func storeToSubsonicArtist(ar store.Artist) subsonic.Artist {
	return subsonic.Artist{
		ID:            ar.ID,
		Name:          ar.Name,
		SortName:      ar.SortName,
		CoverArt:      ar.ID,
		AlbumCount:    ar.AlbumCount,
		Starred:       ar.StarredAt,
		UserRating:    ar.Rating,
		MusicBrainzID: ar.MBID,
	}
}

func mapKeys(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}
