package native

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/dhowden/tag"

	"github.com/abjelosevic88/pocket-homelab-music/internal/store"
)

var (
	leadTrackRe = regexp.MustCompile(`^(\d{1,3})\s*[-.)\s]+\s*(.+)$`)
	leadYearRe  = regexp.MustCompile(`^((?:19|20)\d{2})\s*[-–—]\s*(.+)$`)
	trailYearRe = regexp.MustCompile(`^(.+?)\s*[\(\[]\s*((?:19|20)\d{2})\s*[\)\]]$`)
	dbValRe     = regexp.MustCompile(`([+-]?\d+(?:\.\d+)?)`)
)

func (e *Engine) readTrack(ctx context.Context, absPath, relPath, plainRel, sourceID string, size, mtime int64, coverFile string) store.NativeTrack {
	ext := strings.TrimPrefix(strings.ToLower(filepath.Ext(absPath)), ".")
	tr := store.NativeTrack{
		ID:        TrackID(relPath),
		SourceID:  sourceID,
		RelPath:   relPath,
		Size:      size,
		Mtime:     mtime,
		Suffix:    ext,
		CoverFile: coverFile,
	}

	var genres []string
	if f, err := os.Open(absPath); err == nil {
		if m, err := tag.ReadFrom(f); err == nil {
			tr.Title = strings.TrimSpace(m.Title())
			tr.Artist = strings.TrimSpace(m.Artist())
			tr.AlbumArtist = strings.TrimSpace(m.AlbumArtist())
			tr.Album = strings.TrimSpace(m.Album())
			tr.Year = m.Year()
			tr.Track, _ = m.Track()
			tr.Disc, _ = m.Disc()
			if g := strings.TrimSpace(m.Genre()); g != "" {
				genres = append(genres, splitGenresRaw(g)...)
			}
			if m.Picture() != nil && len(m.Picture().Data) > 0 {
				tr.HasArt = true
			}
			raw := m.Raw()
			extractRawTags(&tr, raw, &genres)
		}
		_, _ = f.Seek(0, io.SeekStart)
		probePureGo(f, ext, size, &tr)
		_ = f.Close()
	}

	// Enrich with ffprobe when available and duration/audio props or tags are missing
	if e.ffprobePath != "" && (tr.Duration == 0 || tr.Bitrate == 0 || tr.Title == "" || ext == "opus" || ext == "wma" || ext == "wv" || ext == "ape" || ext == "dsf" || ext == "dff") {
		probeFFmpeg(ctx, e.ffprobePath, absPath, &tr, &genres)
	}

	// Fallback to folder/filename conventions: Artist/YYYY - Album/01. Title.ext
	applyPathFallback(&tr, plainRel)

	if tr.AlbumArtist == "" {
		if tr.Compilation {
			tr.AlbumArtist = "Various Artists"
		} else {
			tr.AlbumArtist = tr.Artist
		}
	}
	if tr.Artist == "" {
		tr.Artist = tr.AlbumArtist
	}
	if tr.Artist == "" {
		tr.Artist = "Unknown Artist"
	}
	if tr.AlbumArtist == "" {
		tr.AlbumArtist = tr.Artist
	}
	if tr.Album == "" {
		tr.Album = "Unknown Album"
	}
	if tr.Disc <= 0 {
		tr.Disc = 1
	}

	// Clean and deduplicate genres
	genres = dedupeGenres(genres)
	if len(genres) > 0 {
		tr.Genre = genres[0]
		tr.Genres = store.JoinGenres(genres)
	}

	dir := filepath.ToSlash(filepath.Dir(plainRel))
	tr.ArtistID = ArtistID(tr.Artist)
	tr.AlbumArtistID = ArtistID(tr.AlbumArtist)
	tr.AlbumID = AlbumID(tr.AlbumArtist, tr.Album, dir)
	if tr.SortAlbum == "" {
		tr.SortAlbum = strings.ToLower(tr.Album)
	}
	if tr.SortArtist == "" {
		tr.SortArtist = strings.ToLower(tr.AlbumArtist)
	}
	return tr
}

func extractRawTags(tr *store.NativeTrack, raw map[string]any, genres *[]string) {
	if len(raw) == 0 {
		return
	}
	getStr := func(keys ...string) string {
		for _, want := range keys {
			for k, v := range raw {
				if strings.EqualFold(k, want) {
					if s := stringifyTag(v); s != "" {
						return s
					}
				}
			}
		}
		return ""
	}
	if tr.AlbumArtist == "" {
		tr.AlbumArtist = getStr("album_artist", "albumartist", "aART", "TPE2")
	}
	tr.SortAlbum = strings.ToLower(getStr("albumsort", "TSOA", "soal"))
	tr.SortArtist = strings.ToLower(getStr("albumartistsort", "artistsort", "TSO2", "TSOP", "soaa", "soar"))
	tr.MBID = getStr("musicbrainz_trackid", "musicbrainz_releasetrackid", "UFID")
	tr.AlbumMBID = getStr("musicbrainz_albumid", "musicbrainz album id")
	tr.ArtistMBID = getStr("musicbrainz_albumartistid", "musicbrainz_artistid", "musicbrainz artist id")
	if bpm := getStr("bpm", "TBPM", "tmpo"); bpm != "" {
		if n, err := strconv.ParseFloat(strings.TrimSpace(bpm), 64); err == nil && n > 0 {
			tr.BPM = int(n + 0.5)
		}
	}
	if comp := strings.ToLower(getStr("compilation", "TCMP", "cpil")); comp == "1" || comp == "true" || comp == "yes" {
		tr.Compilation = true
	}
	if rg := parseDB(getStr("replaygain_track_gain", "TXXX:replaygain_track_gain")); rg != nil {
		tr.RGTrack = rg
	}
	if rg := parseDB(getStr("replaygain_album_gain", "TXXX:replaygain_album_gain")); rg != nil {
		tr.RGAlbum = rg
	}
	if pk := parsePeak(getStr("replaygain_track_peak", "TXXX:replaygain_track_peak")); pk != nil {
		tr.RGPeak = pk
	}
	for k, v := range raw {
		lk := strings.ToLower(k)
		if lk == "genre" || lk == "tcon" {
			*genres = append(*genres, splitGenresRaw(stringifyTag(v))...)
		}
		if lk == "metadata_block_picture" {
			tr.HasArt = true
		}
	}
}

func stringifyTag(v any) string {
	switch x := v.(type) {
	case string:
		return strings.TrimSpace(x)
	case []string:
		return strings.TrimSpace(strings.Join(x, "; "))
	case int:
		return strconv.Itoa(x)
	case int64:
		return strconv.FormatInt(x, 10)
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case bool:
		if x {
			return "1"
		}
		return "0"
	case *tag.Comm:
		return strings.TrimSpace(x.Text)
	}
	return ""
}

func parseDB(s string) *float64 {
	if s == "" {
		return nil
	}
	m := dbValRe.FindStringSubmatch(s)
	if m == nil {
		return nil
	}
	v, err := strconv.ParseFloat(m[1], 64)
	if err != nil {
		return nil
	}
	return &v
}

func parsePeak(s string) *float64 {
	if s == "" {
		return nil
	}
	v, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil || v <= 0 {
		return nil
	}
	return &v
}

func splitGenresRaw(s string) []string {
	if s == "" {
		return nil
	}
	// Split on semicolon, null byte, or slash-with-spaces
	s = strings.ReplaceAll(s, "\x00", ";")
	s = strings.ReplaceAll(s, " / ", ";")
	parts := strings.Split(s, ";")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

func dedupeGenres(in []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(in))
	for _, g := range in {
		g = strings.TrimSpace(g)
		if g == "" {
			continue
		}
		k := strings.ToLower(g)
		if seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, g)
	}
	return out
}

func applyPathFallback(tr *store.NativeTrack, relPath string) {
	base := strings.TrimSuffix(filepath.Base(relPath), filepath.Ext(relPath))
	if tr.Title == "" {
		if m := leadTrackRe.FindStringSubmatch(base); m != nil {
			if tr.Track == 0 {
				tr.Track, _ = strconv.Atoi(m[1])
			}
			tr.Title = strings.TrimSpace(m[2])
		} else {
			tr.Title = strings.TrimSpace(base)
		}
	} else if tr.Track == 0 {
		if m := leadTrackRe.FindStringSubmatch(base); m != nil {
			tr.Track, _ = strconv.Atoi(m[1])
		}
	}

	parts := strings.Split(filepath.ToSlash(filepath.Dir(relPath)), "/")
	var clean []string
	for _, p := range parts {
		if p != "" && p != "." {
			clean = append(clean, p)
		}
	}
	if len(clean) >= 1 && tr.Album == "" {
		folder := clean[len(clean)-1]
		if m := leadYearRe.FindStringSubmatch(folder); m != nil {
			if tr.Year == 0 {
				tr.Year, _ = strconv.Atoi(m[1])
			}
			tr.Album = strings.TrimSpace(m[2])
		} else if m := trailYearRe.FindStringSubmatch(folder); m != nil {
			if tr.Year == 0 {
				tr.Year, _ = strconv.Atoi(m[2])
			}
			tr.Album = strings.TrimSpace(m[1])
		} else {
			tr.Album = folder
		}
	}
	if len(clean) >= 2 && tr.Artist == "" && tr.AlbumArtist == "" {
		tr.Artist = clean[len(clean)-2]
		tr.AlbumArtist = tr.Artist
	}
}

// ---- pure-Go audio stream probing (works even without ffprobe) ----

func probePureGo(f *os.File, ext string, size int64, tr *store.NativeTrack) {
	switch ext {
	case "flac":
		probeFLAC(f, size, tr)
	case "wav":
		probeWAV(f, tr)
	case "mp3":
		probeMP3(f, size, tr)
	case "m4a", "mp4":
		probeMP4(f, size, tr)
	case "ogg", "oga", "opus":
		probeOgg(f, size, tr)
	}
}

// probeMP4 reads moov -> mvhd for duration and estimates bitrate without spawning ffprobe.
func probeMP4(f *os.File, size int64, tr *store.NativeTrack) {
	var walk func(start, end int64, depth int) bool
	walk = func(start, end int64, depth int) bool {
		if depth > 4 {
			return false
		}
		pos := start
		hdr := make([]byte, 8)
		for pos+8 <= end {
			if _, err := f.Seek(pos, io.SeekStart); err != nil {
				return false
			}
			if _, err := io.ReadFull(f, hdr); err != nil {
				return false
			}
			boxSize := int64(binary.BigEndian.Uint32(hdr[0:4]))
			boxType := string(hdr[4:8])
			hdrLen := int64(8)
			if boxSize == 1 {
				ext := make([]byte, 8)
				if _, err := io.ReadFull(f, ext); err != nil {
					return false
				}
				boxSize = int64(binary.BigEndian.Uint64(ext))
				hdrLen = 16
			} else if boxSize == 0 {
				boxSize = end - pos
			}
			if boxSize < hdrLen || pos+boxSize > end {
				return false
			}
			switch boxType {
			case "moov":
				if walk(pos+hdrLen, pos+boxSize, depth+1) {
					return true
				}
			case "mvhd":
				body := make([]byte, min(boxSize-hdrLen, int64(36)))
				if _, err := io.ReadFull(f, body); err == nil && len(body) >= 20 {
					ver := body[0]
					if ver == 0 && len(body) >= 20 {
						ts := binary.BigEndian.Uint32(body[12:16])
						dur := binary.BigEndian.Uint32(body[16:20])
						if ts > 0 && dur > 0 {
							tr.Duration = int((uint64(dur) + uint64(ts)/2) / uint64(ts))
						}
					} else if ver == 1 && len(body) >= 32 {
						ts := binary.BigEndian.Uint32(body[20:24])
						dur := binary.BigEndian.Uint64(body[24:32])
						if ts > 0 && dur > 0 {
							tr.Duration = int((dur + uint64(ts)/2) / uint64(ts))
						}
					}
					if tr.Duration > 0 && size > 0 {
						tr.Bitrate = int((size * 8) / int64(tr.Duration) / 1000)
					}
					return true
				}
			}
			pos += boxSize
		}
		return false
	}
	walk(0, size, 0)
}

func probeFLAC(f *os.File, size int64, tr *store.NativeTrack) {
	hdr := make([]byte, 4)
	if _, err := io.ReadFull(f, hdr); err != nil || string(hdr) != "fLaC" {
		return
	}
	for {
		bh := make([]byte, 4)
		if _, err := io.ReadFull(f, bh); err != nil {
			return
		}
		last := bh[0]&0x80 != 0
		btype := bh[0] & 0x7f
		blen := int(bh[1])<<16 | int(bh[2])<<8 | int(bh[3])
		if btype == 0 && blen >= 34 {
			buf := make([]byte, 34)
			if _, err := io.ReadFull(f, buf); err != nil {
				return
			}
			sr := int(buf[10])<<12 | int(buf[11])<<4 | int(buf[12]>>4)
			bps := ((int(buf[12]&0x01) << 4) | int(buf[13]>>4)) + 1
			samples := uint64(buf[13]&0x0f)<<32 | uint64(binary.BigEndian.Uint32(buf[14:18]))
			tr.SampleRate = sr
			tr.BitDepth = bps
			if sr > 0 && samples > 0 {
				tr.Duration = int((samples + uint64(sr)/2) / uint64(sr))
				if tr.Duration > 0 && size > 0 {
					tr.Bitrate = int((size * 8) / int64(tr.Duration) / 1000)
				}
			}
			if blen > 34 {
				_, _ = f.Seek(int64(blen-34), io.SeekCurrent)
			}
		} else if btype == 6 && blen > 0 {
			tr.HasArt = true
			_, _ = f.Seek(int64(blen), io.SeekCurrent)
		} else {
			_, _ = f.Seek(int64(blen), io.SeekCurrent)
		}
		if last {
			return
		}
	}
}

func probeWAV(f *os.File, tr *store.NativeTrack) {
	hdr := make([]byte, 12)
	if _, err := io.ReadFull(f, hdr); err != nil || string(hdr[:4]) != "RIFF" || string(hdr[8:12]) != "WAVE" {
		return
	}
	var byteRate uint32
	for {
		ch := make([]byte, 8)
		if _, err := io.ReadFull(f, ch); err != nil {
			return
		}
		id := string(ch[:4])
		sz := binary.LittleEndian.Uint32(ch[4:8])
		switch id {
		case "fmt ":
			if sz >= 16 {
				buf := make([]byte, 16)
				if _, err := io.ReadFull(f, buf); err != nil {
					return
				}
				tr.SampleRate = int(binary.LittleEndian.Uint32(buf[4:8]))
				byteRate = binary.LittleEndian.Uint32(buf[8:12])
				tr.BitDepth = int(binary.LittleEndian.Uint16(buf[14:16]))
				if byteRate > 0 {
					tr.Bitrate = int(byteRate * 8 / 1000)
				}
				if sz > 16 {
					_, _ = f.Seek(int64(sz-16), io.SeekCurrent)
				}
				continue
			}
		case "data":
			if byteRate > 0 {
				tr.Duration = int((uint64(sz) + uint64(byteRate)/2) / uint64(byteRate))
			}
			return
		}
		pad := int64(sz)
		if sz%2 == 1 {
			pad++
		}
		if _, err := f.Seek(pad, io.SeekCurrent); err != nil {
			return
		}
	}
}

var (
	mp3BitratesV1L3 = [16]int{0, 32, 40, 48, 56, 64, 80, 96, 112, 128, 160, 192, 224, 256, 320, 0}
	mp3BitratesV2L3 = [16]int{0, 8, 16, 24, 32, 40, 48, 56, 64, 80, 96, 112, 128, 144, 160, 0}
	mp3RatesV1      = [4]int{44100, 48000, 32000, 0}
	mp3RatesV2      = [4]int{22050, 24000, 16000, 0}
	mp3RatesV25     = [4]int{11025, 12000, 8000, 0}
)

func probeMP3(f *os.File, size int64, tr *store.NativeTrack) {
	// Skip ID3v2 header if present
	hdr := make([]byte, 10)
	if _, err := io.ReadFull(f, hdr); err != nil {
		return
	}
	var audioStart int64
	if string(hdr[:3]) == "ID3" {
		sz := int64(hdr[6]&0x7f)<<21 | int64(hdr[7]&0x7f)<<14 | int64(hdr[8]&0x7f)<<7 | int64(hdr[9]&0x7f)
		audioStart = 10 + sz
		if hdr[5]&0x10 != 0 {
			audioStart += 10
		}
		_, _ = f.Seek(audioStart, io.SeekStart)
	} else {
		_, _ = f.Seek(0, io.SeekStart)
	}
	buf := make([]byte, 8192)
	n, _ := io.ReadFull(f, buf)
	buf = buf[:n]
	for i := 0; i+4 < len(buf); i++ {
		if buf[i] != 0xff || buf[i+1]&0xe0 != 0xe0 {
			continue
		}
		ver := (buf[i+1] >> 3) & 0x03
		layer := (buf[i+1] >> 1) & 0x03
		brIdx := (buf[i+2] >> 4) & 0x0f
		srIdx := (buf[i+2] >> 2) & 0x03
		if ver == 1 || layer != 1 || brIdx == 0 || brIdx == 15 || srIdx == 3 {
			continue
		}
		var br, sr, spf int
		if ver == 3 { // MPEG1 Layer 3
			br = mp3BitratesV1L3[brIdx]
			sr = mp3RatesV1[srIdx]
			spf = 1152
		} else {
			br = mp3BitratesV2L3[brIdx]
			if ver == 2 {
				sr = mp3RatesV2[srIdx]
			} else {
				sr = mp3RatesV25[srIdx]
			}
			spf = 576
		}
		if sr == 0 || br == 0 {
			continue
		}
		tr.SampleRate = sr
		tr.Bitrate = br

		// Check Xing / Info VBR frame count
		if xIdx := bytes.Index(buf[i:min(len(buf), i+200)], []byte("Xing")); xIdx < 0 {
			xIdx = bytes.Index(buf[i:min(len(buf), i+200)], []byte("Info"))
			if xIdx >= 0 {
				parseXing(buf[i+xIdx:], sr, spf, size-audioStart, tr)
			}
		} else {
			parseXing(buf[i+xIdx:], sr, spf, size-audioStart, tr)
		}
		if tr.Duration == 0 && size > audioStart {
			tr.Duration = int((size - audioStart) * 8 / int64(br*1000))
		}
		return
	}
}

func parseXing(b []byte, sr, spf int, audioBytes int64, tr *store.NativeTrack) {
	if len(b) < 12 {
		return
	}
	flags := binary.BigEndian.Uint32(b[4:8])
	if flags&0x01 == 0 {
		return
	}
	frames := binary.BigEndian.Uint32(b[8:12])
	if frames > 0 && sr > 0 {
		tr.Duration = int((uint64(frames) * uint64(spf)) / uint64(sr))
		if tr.Duration > 0 && audioBytes > 0 {
			tr.Bitrate = int(audioBytes * 8 / int64(tr.Duration) / 1000)
		}
	}
}

func probeOgg(f *os.File, size int64, tr *store.NativeTrack) {
	head := make([]byte, 512)
	n, _ := io.ReadFull(f, head)
	head = head[:n]
	sr := 0
	if idx := bytes.Index(head, []byte("OpusHead")); idx >= 0 {
		sr = 48000 // Opus granule position is always 48 kHz
		tr.SampleRate = 48000
	} else if idx := bytes.Index(head, []byte("\x01vorbis")); idx >= 0 && idx+16 <= len(head) {
		sr = int(binary.LittleEndian.Uint32(head[idx+12 : idx+16]))
		tr.SampleRate = sr
	}
	if sr <= 0 || size < 64 {
		return
	}
	// Read tail to locate the final OggS page granule position
	tailLen := min(size, int64(65536))
	if _, err := f.Seek(size-tailLen, io.SeekStart); err != nil {
		return
	}
	tail := make([]byte, tailLen)
	m, _ := io.ReadFull(f, tail)
	tail = tail[:m]
	if idx := bytes.LastIndex(tail, []byte("OggS")); idx >= 0 && idx+14 <= len(tail) {
		granule := binary.LittleEndian.Uint64(tail[idx+6 : idx+14])
		if granule > 0 && granule != ^uint64(0) {
			tr.Duration = int(granule / uint64(sr))
			if tr.Duration > 0 {
				tr.Bitrate = int(size * 8 / int64(tr.Duration) / 1000)
			}
		}
	}
}

// ---- ffprobe fallback ----

func probeFFmpeg(ctx context.Context, ffprobe, absPath string, tr *store.NativeTrack, genres *[]string) {
	cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(cctx, ffprobe, "-v", "quiet", "-print_format", "json", "-show_format", "-show_streams", absPath).Output()
	if err != nil {
		return
	}
	var res struct {
		Streams []struct {
			CodecType     string            `json:"codec_type"`
			CodecName     string            `json:"codec_name"`
			SampleRate    string            `json:"sample_rate"`
			BitsPerRaw    string            `json:"bits_per_raw_sample"`
			BitsPerSample int               `json:"bits_per_sample"`
			BitRate       string            `json:"bit_rate"`
			Duration      string            `json:"duration"`
			Disposition   map[string]int    `json:"disposition"`
			Tags          map[string]string `json:"tags"`
		} `json:"streams"`
		Format struct {
			Duration string            `json:"duration"`
			BitRate  string            `json:"bit_rate"`
			Tags     map[string]string `json:"tags"`
		} `json:"format"`
	}
	if json.Unmarshal(out, &res) != nil {
		return
	}
	if tr.Duration == 0 && res.Format.Duration != "" {
		if d, err := strconv.ParseFloat(res.Format.Duration, 64); err == nil && d > 0 {
			tr.Duration = int(d + 0.5)
		}
	}
	if tr.Bitrate == 0 && res.Format.BitRate != "" {
		if b, err := strconv.ParseInt(res.Format.BitRate, 10, 64); err == nil && b > 0 {
			tr.Bitrate = int(b / 1000)
		}
	}
	allTags := map[string]string{}
	for k, v := range res.Format.Tags {
		allTags[strings.ToLower(k)] = strings.TrimSpace(v)
	}
	for _, st := range res.Streams {
		if st.Disposition["attached_pic"] == 1 {
			tr.HasArt = true
		}
		if st.CodecType == "audio" {
			if tr.SampleRate == 0 && st.SampleRate != "" {
				tr.SampleRate, _ = strconv.Atoi(st.SampleRate)
			}
			if tr.BitDepth == 0 {
				if st.BitsPerRaw != "" {
					tr.BitDepth, _ = strconv.Atoi(st.BitsPerRaw)
				} else if st.BitsPerSample > 0 {
					tr.BitDepth = st.BitsPerSample
				}
			}
			if tr.Bitrate == 0 && st.BitRate != "" {
				if b, err := strconv.ParseInt(st.BitRate, 10, 64); err == nil && b > 0 {
					tr.Bitrate = int(b / 1000)
				}
			}
			if tr.Duration == 0 && st.Duration != "" {
				if d, err := strconv.ParseFloat(st.Duration, 64); err == nil && d > 0 {
					tr.Duration = int(d + 0.5)
				}
			}
			for k, v := range st.Tags {
				lk := strings.ToLower(k)
				if allTags[lk] == "" {
					allTags[lk] = strings.TrimSpace(v)
				}
			}
		}
	}
	if tr.Title == "" {
		tr.Title = allTags["title"]
	}
	if tr.Artist == "" {
		tr.Artist = allTags["artist"]
	}
	if tr.AlbumArtist == "" {
		tr.AlbumArtist = firstNonEmpty(allTags["album_artist"], allTags["albumartist"])
	}
	if tr.Album == "" {
		tr.Album = allTags["album"]
	}
	if tr.Year == 0 {
		if d := firstNonEmpty(allTags["date"], allTags["year"]); len(d) >= 4 {
			tr.Year, _ = strconv.Atoi(d[:4])
		}
	}
	if tr.Track == 0 && allTags["track"] != "" {
		n, _, _ := strings.Cut(allTags["track"], "/")
		tr.Track, _ = strconv.Atoi(strings.TrimSpace(n))
	}
	if tr.Disc == 0 && allTags["disc"] != "" {
		n, _, _ := strings.Cut(allTags["disc"], "/")
		tr.Disc, _ = strconv.Atoi(strings.TrimSpace(n))
	}
	if g := allTags["genre"]; g != "" {
		*genres = append(*genres, splitGenresRaw(g)...)
	}
	if tr.RGTrack == nil {
		tr.RGTrack = parseDB(allTags["replaygain_track_gain"])
	}
	if tr.RGAlbum == nil {
		tr.RGAlbum = parseDB(allTags["replaygain_album_gain"])
	}
	if tr.RGPeak == nil {
		tr.RGPeak = parsePeak(allTags["replaygain_track_peak"])
	}
	if tr.MBID == "" {
		tr.MBID = allTags["musicbrainz_trackid"]
	}
	if tr.AlbumMBID == "" {
		tr.AlbumMBID = allTags["musicbrainz_albumid"]
	}
	if tr.ArtistMBID == "" {
		tr.ArtistMBID = firstNonEmpty(allTags["musicbrainz_albumartistid"], allTags["musicbrainz_artistid"])
	}
	if !tr.Compilation && (allTags["compilation"] == "1" || strings.EqualFold(allTags["compilation"], "true")) {
		tr.Compilation = true
	}
}

// ReadEmbeddedLyrics reads embedded lyrics text from an audio file's tags.
func ReadEmbeddedLyrics(absPath string) string {
	f, err := os.Open(absPath)
	if err != nil {
		return ""
	}
	defer f.Close()
	m, err := tag.ReadFrom(f)
	if err != nil {
		return ""
	}
	if l := strings.TrimSpace(m.Lyrics()); l != "" {
		return l
	}
	for k, v := range m.Raw() {
		lk := strings.ToLower(k)
		if lk == "lyrics" || lk == "unsyncedlyrics" || strings.HasPrefix(lk, "uslt") || lk == "©lyr" {
			if s := stringifyTag(v); s != "" {
				return s
			}
		}
	}
	return ""
}
