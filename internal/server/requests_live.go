package server

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/abjelosevic88/pocket-homelab-music/internal/store"
)

// A request as GET /requests answers it: what's stored, and for an open one what Lidarr is doing about it now.
type requestOut struct {
	store.Request
	Live *requestLive `json:"live,omitempty"`
}

// requestLive is an open request as Lidarr has it at this moment.
type requestLive struct {
	// searching (no copy found yet), queued, downloading, importing (into the library) or stuck (needs you)
	Phase       string  `json:"phase"`
	Progress    float64 `json:"progress,omitempty"` // 0…1 while queued or downloading
	Size        int64   `json:"size,omitempty"`     // bytes
	SecondsLeft int64   `json:"seconds_left,omitempty"`
	Client      string  `json:"client,omitempty"`  // qBittorrent, SABnzbd…
	Indexer     string  `json:"indexer,omitempty"` // where the copy came from
	Release     string  `json:"release,omitempty"` // the copy's name
	Problem     string  `json:"problem,omitempty"` // when stuck, in plain words
	LastSearch  string  `json:"last_search,omitempty"`
}

// lidarrQueueRecord is one download in Lidarr's queue.
type lidarrQueueRecord struct {
	ID                    int64   `json:"id"`
	AlbumID               int64   `json:"albumId"`
	Size                  float64 `json:"size"`
	SizeLeft              float64 `json:"sizeleft"`
	Status                string  `json:"status"`
	TrackedDownloadStatus string  `json:"trackedDownloadStatus"`
	TrackedDownloadState  string  `json:"trackedDownloadState"`
	TimeLeft              string  `json:"timeleft"`
	DownloadClient        string  `json:"downloadClient"`
	Indexer               string  `json:"indexer"`
	Title                 string  `json:"title"`
	ErrorMessage          string  `json:"errorMessage"`
	StatusMessages        []struct {
		Title    string   `json:"title"`
		Messages []string `json:"messages"`
	} `json:"statusMessages"`
}

func lidarrQueueRecords(ctx context.Context, l *lidarr) ([]lidarrQueueRecord, error) {
	var page struct {
		Records []lidarrQueueRecord `json:"records"`
	}
	err := l.do(ctx, http.MethodGet, "/queue?pageSize=200", nil, &page)
	return page.Records, err
}

// phase is what a download is at: queued, downloading, importing or stuck (with the reason).
func (q lidarrQueueRecord) phase() (string, string) {
	status, state, tracked := strings.ToLower(q.Status), strings.ToLower(q.TrackedDownloadState), strings.ToLower(q.TrackedDownloadStatus)
	switch {
	case status == "downloadclientunavailable":
		return "stuck", "Lidarr can't reach " + firstNonEmpty(q.DownloadClient, "the download client") + "."
	case q.ErrorMessage != "" || status == "failed" || status == "warning" || tracked == "warning" || tracked == "error" ||
		state == "importfailed" || state == "importblocked" || state == "failedpending" || state == "failed":
		return "stuck", q.problem()
	case state == "importpending" || state == "importing" || status == "completed":
		return "importing", ""
	case status == "queued" || status == "delay" || status == "paused":
		return "queued", ""
	}
	return "downloading", ""
}

// problem says in plain words why Lidarr is stuck on a download.
func (q lidarrQueueRecord) problem() string {
	var said []string
	for _, m := range q.StatusMessages {
		said = append(said, m.Messages...)
		if len(m.Messages) == 0 && m.Title != "" {
			said = append(said, m.Title)
		}
	}
	all := strings.ToLower(q.ErrorMessage + " " + strings.Join(said, " "))
	done := q.Size > 0 && q.SizeLeft <= 0
	switch {
	case strings.Contains(all, "similar album") || strings.Contains(all, "not imported or missing") || strings.Contains(all, "album match is not close enough"):
		return "Downloaded, but Lidarr couldn't match the files to this album (often one big file for the whole CD, or another edition). Try another copy, or import it by hand in Lidarr under Activity → Queue."
	case strings.Contains(all, "not an upgrade") || strings.Contains(all, "not a quality upgrade"):
		return "Downloaded, but your library already has it in this quality or better."
	case strings.Contains(all, "stalled") || strings.Contains(all, "no connections") || strings.Contains(all, "no seeds"):
		return "The download stalled: nobody is sharing this copy right now. Try another copy."
	case strings.Contains(all, "no files found") || strings.Contains(all, "no audio files"):
		return "Downloaded, but there was no music in it. Try another copy."
	case q.ErrorMessage != "":
		return "The download failed: " + q.ErrorMessage
	case len(said) > 0 && done:
		return "Downloaded, but Lidarr couldn't import it: " + said[0]
	case len(said) > 0:
		return said[0]
	case done:
		return "Downloaded, but Lidarr couldn't import it. Look at Activity → Queue in Lidarr."
	}
	return "Lidarr reports a problem with this download. Look at Activity → Queue in Lidarr."
}

// seconds is Lidarr's "hh:mm:ss" or "d.hh:mm:ss" as seconds.
func queueSeconds(s string) int64 {
	days := int64(0)
	if d, rest, ok := strings.Cut(s, "."); ok && !strings.Contains(d, ":") {
		days, _ = strconv.ParseInt(d, 10, 64)
		s = rest
	}
	parts := strings.Split(s, ":")
	if len(parts) != 3 {
		return 0
	}
	var n int64
	for _, p := range parts {
		v, _ := strconv.ParseFloat(p, 64)
		n = n*60 + int64(v)
	}
	return days*86400 + n
}

// liveRequests is what Lidarr is doing now about each open request (by request id): one look at the queue and one at
// the albums. Nothing when Lidarr can't be reached; the stored state stands then.
func (s *Server) liveRequestStates(ctx context.Context, l *lidarr, reqs []store.Request) map[int64]*requestLive {
	out := map[int64]*requestLive{}
	q := url.Values{}
	for _, rq := range reqs {
		if (rq.State == "requested" || rq.State == "downloading") && rq.LidarrAlbumID > 0 {
			q.Add("albumIds", strconv.FormatInt(rq.LidarrAlbumID, 10))
		}
	}
	if len(q) == 0 {
		return out
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	records, err := lidarrQueueRecords(ctx, l)
	if err != nil {
		return out
	}
	byAlbum := map[int64][]lidarrQueueRecord{}
	for _, r := range records {
		byAlbum[r.AlbumID] = append(byAlbum[r.AlbumID], r)
	}
	var albums []struct {
		ID             int64  `json:"id"`
		LastSearchTime string `json:"lastSearchTime"`
	}
	_ = l.do(ctx, http.MethodGet, "/album?"+q.Encode(), nil, &albums)
	searched := map[int64]string{}
	for _, a := range albums {
		searched[a.ID] = a.LastSearchTime
	}
	rank := map[string]int{"stuck": 4, "downloading": 3, "importing": 2, "queued": 1}
	for _, rq := range reqs {
		if rq.State != "requested" && rq.State != "downloading" {
			continue
		}
		lv := &requestLive{Phase: "searching", LastSearch: searched[rq.LidarrAlbumID]}
		var size, left float64
		for _, r := range byAlbum[rq.LidarrAlbumID] {
			size, left = size+r.Size, left+r.SizeLeft
			phase, problem := r.phase()
			if rank[phase] < rank[lv.Phase] {
				continue
			}
			lv.Phase, lv.Problem, lv.Client, lv.Release = phase, problem, r.DownloadClient, r.Title
			lv.Indexer = strings.TrimSuffix(r.Indexer, " (Prowlarr)")
			lv.SecondsLeft = max(lv.SecondsLeft, queueSeconds(r.TimeLeft))
		}
		if size > 0 {
			lv.Size, lv.Progress = int64(size), (size-left)/size
		}
		if lv.Phase != "downloading" && lv.Phase != "queued" {
			lv.SecondsLeft = 0
		}
		out[rq.ID] = lv
	}
	return out
}

func (s *Server) handleRequests(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	rs, err := s.store.Requests(ctx, actorID(ctx), false)
	if err != nil {
		s.fail(w, err, "requests")
		return
	}
	live := map[int64]*requestLive{}
	if u := userFrom(ctx); u != nil {
		st, _ := s.store.GetSettings(ctx, u.ID)
		if l, _ := s.lidarrFor(ctx, u, st); l != nil {
			live = s.liveRequestStates(ctx, l, rs)
		}
	}
	out := make([]requestOut, len(rs))
	for i, rq := range rs {
		out[i] = requestOut{Request: rq, Live: live[rq.ID]}
	}
	writeJSON(w, http.StatusOK, out)
}

// handleRetryRequest tries again: a download Lidarr is stuck on is dropped and blocklisted, so Lidarr grabs another
// copy; otherwise Lidarr searches for the album again.
func (s *Server) handleRetryRequest(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id := idParam(r, "id")
	rs, err := s.store.Requests(ctx, actorID(ctx), true)
	if err != nil {
		s.fail(w, err, "requests")
		return
	}
	var rq *store.Request
	for i := range rs {
		if rs[i].ID == id {
			rq = &rs[i]
		}
	}
	if rq == nil || rq.LidarrAlbumID == 0 {
		writeErr(w, http.StatusNotFound, "no such open request")
		return
	}
	l := s.lidarrReq(w, r)
	if l == nil {
		return
	}
	records, err := lidarrQueueRecords(ctx, l)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	dropped := 0
	for _, q := range records {
		if phase, _ := q.phase(); q.AlbumID == rq.LidarrAlbumID && phase == "stuck" {
			p := "/queue/" + strconv.FormatInt(q.ID, 10) + "?removeFromClient=true&blocklist=true&skipRedownload=false"
			if err := l.do(ctx, http.MethodDelete, p, nil, nil); err != nil {
				writeErr(w, http.StatusBadGateway, err.Error())
				return
			}
			dropped++
		}
	}
	if dropped == 0 { // Lidarr searches again by itself after dropping a blocklisted copy
		if err := l.do(ctx, http.MethodPut, "/album/monitor", map[string]any{"albumIds": []int64{rq.LidarrAlbumID}, "monitored": true}, nil); err != nil {
			writeErr(w, http.StatusBadGateway, err.Error())
			return
		}
		if err := l.do(ctx, http.MethodPost, "/command", map[string]any{"name": "AlbumSearch", "albumIds": []int64{rq.LidarrAlbumID}}, nil); err != nil {
			writeErr(w, http.StatusBadGateway, err.Error())
			return
		}
	}
	action := "searching"
	if dropped > 0 {
		action = "another_copy"
	}
	s.liveRequests(actorID(ctx), "updated", rq.ID)
	writeJSON(w, http.StatusOK, map[string]any{"action": action})
}
