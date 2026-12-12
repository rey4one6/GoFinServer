package server

import (
	"net"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"gofin/internal/model"
)

// Playback sessions (Phase 2ag) — the server side of a status
// board's "now playing" section.
//
// The status board has always
// drawn its who's-streaming rows from the media server's own
// word: GET /Sessions, polled every 30 seconds, one row per
// session whose NowPlayingItem is set. Its reader
// (statusboard/main.go, refreshJf) decodes Jellyfin's session
// shape and consumes exactly:
//
//	NowPlayingItem.Name / .Type / .SeriesName / .RunTimeTicks
//	NowPlayingItem.MediaStreams[]: Type, BitRate, Width, Height,
//	  Codec, Profile, VideoRange, DisplayTitle, IsDefault
//	PlayState.PositionTicks / .IsPaused / .PlayMethod
//	TranscodingInfo.Bitrate / .Width / .Height (null = direct)
//	UserName / DeviceName / Client (rendered when non-empty)
//
// GoFin serves that subset at the same path, so the board's
// read code barely changes: repoint the base, and the rows it
// draws are GoFin's. An idle server answers an empty array,
// which the board renders as "idle — nobody streaming".
//
// Sessions here are stream-derived. Beside them stand the
// client-reported sessions (Phase 2d, reporting.go): a
// signed-in client reports its own playback — position,
// pause, user — and those merge into the same listing with
// the facts only a client can know. One fact is not the
// client's to name when the server has its own word for
// it: PlayMethod. Where a stream session stands for the
// same client and item, the server's stream decision is
// the method the listing carries (Phase 2ax session
// truth — reporting.go). A stream session is
// item + client/device + method + progress, keyed by
// (item, client address + user agent), and carries the
// signed-in user's name when its stream request bore a
// valid token. A stream session registers when a stream
// starts being served:
//
//   - direct play: each file request refreshes the session,
//     and the Range start estimates the position (byte offset
//     over file size, times the runtime);
//   - progressive transcode: the streaming handler itself is
//     the session — bytes written estimate the position via
//     the encode plan's total bitrate, and the session ends
//     when the handler returns. A transcode the playback
//     guard (Phase 2ax) rerouted a browser's static ask to
//     is noted like HLS instead — registered at stream
//     time, kept current by the same byte counting, and
//     left to the stale window when the handler returns —
//     so the server's Transcode word outlives the stream
//     it describes;
//   - HLS: playlist requests register the session, segment
//     requests refresh it, and the newest segment served
//     estimates the position (its start on the timeline).
//
// A session with no stream activity for playSessionStale is
// expired from the listing: playback stopped, paused past the
// window, or the client walked away — the stream cannot tell
// those apart, and a row that outlives its stream is a lie on
// the board. A stream session's IsPaused is always false:
// pause is a client-reported fact, and the stream cannot
// know it. Client-reported sessions (Phase 2d) carry their
// own IsPaused from the reports themselves — that is what
// makes the board's pause honest where a client speaks.
// The board's "% in" still advances honestly from the stream.

// playSessionStale bounds how long a session may go without
// stream activity and still be listed. The board polls every
// 30s; a playing client touches the stream far more often
// than this on every path (HLS fetches a segment per few
// seconds of media; direct play ranges continuously).
const playSessionStale = 90 * time.Second

// playSession is one anonymous playback session, guarded by
// Server.playMu.
type playSession struct {
	id     string
	key    string // item ID + client key
	itemID string

	client string // e.g. "GoFin Web", "Moonfin"
	device string // e.g. "iPhone"

	// Identity (Phase 2d): the signed-in user, when the
	// session's requests carry a valid token (always true
	// for client-reported sessions that signed in). Empty
	// for anonymous stream sessions — the board skips it.
	userID   string
	userName string

	method string // "DirectPlay" or "Transcode" (Jellyfin's PlayMethod words)
	trans  *sessionTranscodingInfo

	// paused is the client's own word, set only on
	// client-reported sessions (Phase 2d); stream sessions
	// never claim it.
	paused bool
	// reported marks a client-reported session (Phase 2d),
	// as opposed to a stream-derived one.
	reported bool

	startedAt     time.Time
	lastActivity  time.Time
	positionTicks int64
	// live is true while a handler is actively streaming
	// (the progressive transcode): such a session is listed
	// regardless of the stale window, and ends by removal
	// when the handler returns.
	live bool
}

// sessionTranscodingInfo is Jellyfin's TranscodingInfo subset
// the board reads: the output's bitrate and frame size.
type sessionTranscodingInfo struct {
	Bitrate int64 `json:"Bitrate"`
	Width   int   `json:"Width"`
	Height  int   `json:"Height"`
}

// transForPlan projects an encode plan onto the transcoding
// info a session reports: the plan's total (video + audio)
// bitrate is what crosses the wire, and the plan's dimensions
// are the output's (the recipe never scales).
func transForPlan(plan encodePlan) *sessionTranscodingInfo {
	return &sessionTranscodingInfo{
		Bitrate: int64(plan.videoBitrate + plan.audioBitrate),
		Width:   plan.width,
		Height:  plan.height,
	}
}

// --- The wire shape: Jellyfin's session DTO, the board's subset ---

// sessionStreamDTO is one MediaStreams entry: GoFin's own
// stream record, plus the VideoRange word Jellyfin carries
// and the board's codec label reads (GoFin's probe records
// the transfer function, not Jellyfin's range enum, so the
// word is derived at projection time).
type sessionStreamDTO struct {
	model.MediaStream
	VideoRange string `json:"VideoRange,omitempty"`
}

// videoRangeWord names a stream's range the way Jellyfin's
// VideoRange does, from the probed transfer: PQ is HDR10's
// transfer (the board only needs the "HDR" in it), HLG is
// its own word, anything else is SDR and stays unspoken.
func videoRangeWord(st model.MediaStream) string {
	switch strings.ToLower(st.ColorTransfer) {
	case "smpte2084":
		return "HDR10"
	case "arib-std-b67":
		return "HLG"
	}
	return ""
}

type sessionItemDTO struct {
	Name         string             `json:"Name"`
	Type         string             `json:"Type"`
	SeriesName   string             `json:"SeriesName,omitempty"`
	RunTimeTicks int64              `json:"RunTimeTicks,omitempty"`
	MediaStreams []sessionStreamDTO `json:"MediaStreams,omitempty"`
}

type sessionPlayStateDTO struct {
	PositionTicks int64  `json:"PositionTicks"`
	IsPaused      bool   `json:"IsPaused"`
	PlayMethod    string `json:"PlayMethod"`
}

type sessionDTO struct {
	Id              string                  `json:"Id"`
	UserID          string                  `json:"UserId,omitempty"`
	UserName        string                  `json:"UserName,omitempty"` // set when the session is signed in (Phase 2d); the board skips it when empty
	DeviceName      string                  `json:"DeviceName,omitempty"`
	Client          string                  `json:"Client,omitempty"`
	NowPlayingItem  *sessionItemDTO         `json:"NowPlayingItem"`
	PlayState       *sessionPlayStateDTO    `json:"PlayState"`
	TranscodingInfo *sessionTranscodingInfo `json:"TranscodingInfo,omitempty"`
}

// --- Client identity (such as it is, pre-2d) ---

// clientKey identifies the client side of a session: its
// network address plus its user agent. Two devices behind
// different agents, or one device playing two items, are
// different sessions; one device re-requesting ranges for
// one item is one session.
func clientKey(r *http.Request) string {
	addr := r.RemoteAddr
	if host, _, err := net.SplitHostPort(addr); err == nil {
		addr = host
	}
	return addr + "\x00" + r.UserAgent()
}

// clientLabels names the client and device from the user
// agent, in the board's vocabulary: a known app names
// itself; a browser is GoFin's own web UI; the device is
// the platform token. Either may be empty — the board
// renders what is non-empty.
func clientLabels(ua string) (client, device string) {
	switch {
	case strings.Contains(ua, "iPhone"):
		device = "iPhone"
	case strings.Contains(ua, "iPad"):
		device = "iPad"
	case strings.Contains(ua, "Android"):
		device = "Android"
	case strings.Contains(ua, "Macintosh"):
		device = "Mac"
	case strings.Contains(ua, "Windows"):
		device = "Windows"
	case strings.Contains(ua, "Linux"):
		device = "Linux"
	}
	switch {
	case strings.Contains(ua, "Moonfin"):
		client = "Moonfin"
	case strings.Contains(ua, "Jellyfin"):
		client = "Jellyfin"
	case strings.Contains(ua, "Kodi"):
		client = "Kodi"
	case strings.Contains(ua, "VLC"):
		client = "VLC"
	case strings.Contains(ua, "Mozilla"):
		client = "GoFin Web"
	}
	return client, device
}

// --- Registry ---

// notePlayback finds-or-creates the session for (item,
// client), refreshes its activity stamp, method and labels,
// and — when positionTicks >= 0 — records the position
// estimate. It returns the session so streaming handlers can
// hold it (mark it live, end it on return).
func (s *Server) notePlayback(r *http.Request, it *model.Item, method string, trans *sessionTranscodingInfo, positionTicks int64) *playSession {
	key := it.ID + "\x00" + clientKey(r)
	now := time.Now()
	s.playMu.Lock()
	defer s.playMu.Unlock()
	if s.playSessions == nil {
		s.playSessions = make(map[string]*playSession)
	}
	ps := s.playSessions[key]
	if ps == nil {
		client, device := clientLabels(r.UserAgent())
		ps = &playSession{
			id:        newSessionID(),
			key:       key,
			itemID:    it.ID,
			client:    client,
			device:    device,
			startedAt: now,
		}
		s.playSessions[key] = ps
	}
	ps.method = method
	ps.trans = trans
	ps.lastActivity = now
	if positionTicks >= 0 {
		ps.positionTicks = positionTicks
	}
	// A stream request bearing a valid token names its
	// user (Phase 2d): the board's row gains the name, and
	// the declared client/device outrank the UA guess.
	if _, sess, hasToken := s.requestUser(r); hasToken && sess != nil {
		ps.userID = sess.UserID
		ps.userName = sess.UserName
		if sess.Client != "" {
			ps.client = sess.Client
		}
		if sess.Device != "" {
			ps.device = sess.Device
		}
	}
	return ps
}

// touchPlayback refreshes a held session's activity stamp
// and position (positionTicks < 0 leaves the position).
func (s *Server) touchPlayback(ps *playSession, positionTicks int64) {
	if ps == nil {
		return
	}
	s.playMu.Lock()
	ps.lastActivity = time.Now()
	if positionTicks >= 0 {
		ps.positionTicks = positionTicks
	}
	s.playMu.Unlock()
}

// markLivePlayback flags a held session as actively
// streaming (see playSession.live).
func (s *Server) markLivePlayback(ps *playSession) {
	if ps == nil {
		return
	}
	s.playMu.Lock()
	ps.live = true
	s.playMu.Unlock()
}

// endPlayback removes a held session, if it is still the
// registered one for its key.
func (s *Server) endPlayback(ps *playSession) {
	if ps == nil {
		return
	}
	s.playMu.Lock()
	removed := s.playSessions[ps.key] == ps
	if removed {
		delete(s.playSessions, ps.key)
	}
	s.playMu.Unlock()
	if removed {
		// Phase 2bw: a playback session ending makes its
		// item's HLS scratch eligible for the reaper,
		// which re-checks both registries (a second
		// session for the same item vetoes the reap)
		// before removing anything.
		s.reapItemScratch(ps.itemID, time.Now())
	}
}

// itemWatchedByOther reports whether any playback session
// for the item is live, setting one stream session aside
// (selfStreamKey, "" for none): the departing viewer's own,
// whose staleness must not veto the stop their leaving
// calls for. It is the one liveness word behind the
// scratch reaper's check (itemPlaybackActive, scratch.go)
// and Phase 2cc's encode stops: a stream session still
// inside its staleness window (or flagged live by a
// streaming handler), or a client-reported session inside
// its own (the Phase 2bd ghost window).
func (s *Server) itemWatchedByOther(itemID, selfStreamKey string, now time.Time) bool {
	s.playMu.Lock()
	defer s.playMu.Unlock()
	for _, ps := range s.playSessions {
		if ps.key == selfStreamKey {
			continue
		}
		if ps.itemID == itemID && (ps.live || now.Sub(ps.lastActivity) <= playSessionStale) {
			return true
		}
	}
	for _, ps := range s.reportedSessions {
		if ps.itemID == itemID && now.Sub(ps.lastActivity) <= reportedStale {
			return true
		}
	}
	return false
}

// playbackSnapshot prunes expired sessions and renders the
// survivors as session DTOs, oldest first. A session whose
// item has left the catalog is dropped from the answer (and
// the registry).
func (s *Server) playbackSnapshot() []sessionDTO {
	now := time.Now()
	s.playMu.Lock()
	live := make([]*playSession, 0, len(s.playSessions))
	ended := map[string]bool{}
	for key, ps := range s.playSessions {
		if !ps.live && now.Sub(ps.lastActivity) > playSessionStale {
			delete(s.playSessions, key)
			ended[ps.itemID] = true
			continue
		}
		live = append(live, ps)
	}
	s.playMu.Unlock()
	// Phase 2bw: stream sessions expiring here are session
	// ends like any other — their items' HLS scratch
	// becomes eligible for the reaper.
	for itemID := range ended {
		s.reapItemScratch(itemID, now)
	}
	// Client-reported sessions (Phase 2d) merge into the
	// same listing, pruned by their own staleness window.
	live = append(live, s.reportedSnapshot()...)
	sort.Slice(live, func(i, j int) bool { return live[i].startedAt.Before(live[j].startedAt) })

	out := make([]sessionDTO, 0, len(live))
	for _, ps := range live {
		it, ok := s.Store.Get(ps.itemID)
		if !ok {
			s.endPlayback(ps)
			if ps.reported {
				s.playMu.Lock()
				if s.reportedSessions[ps.key] == ps {
					delete(s.reportedSessions, ps.key)
				}
				s.playMu.Unlock()
			}
			continue
		}
		out = append(out, s.sessionDTO(ps, it))
	}
	return out
}

// sessionDTO renders one session against the current catalog
// item: the title block and stream list are the catalog's
// word at read time; the play state is the registry's.
func (s *Server) sessionDTO(ps *playSession, it *model.Item) sessionDTO {
	run := itemRuntimeTicks(it)
	pos := ps.positionTicks
	if run > 0 && pos > run {
		pos = run
	}
	dto := sessionDTO{
		Id:         ps.id,
		UserID:     ps.userID,
		UserName:   ps.userName,
		DeviceName: ps.device,
		Client:     ps.client,
		PlayState: &sessionPlayStateDTO{
			PositionTicks: pos,
			// The client's own word on reported sessions;
			// stream sessions never claim a pause (their
			// paused flag is never set).
			IsPaused:   ps.paused,
			PlayMethod: ps.method,
		},
		TranscodingInfo: ps.trans,
	}
	item := &sessionItemDTO{
		Name:         it.Name,
		Type:         it.Type,
		SeriesName:   it.SeriesName,
		RunTimeTicks: run,
	}
	if len(it.MediaSources) > 0 {
		for _, st := range it.MediaSources[0].MediaStreams {
			item.MediaStreams = append(item.MediaStreams, sessionStreamDTO{
				MediaStream: st,
				VideoRange:  videoRangeWord(st),
			})
		}
	}
	dto.NowPlayingItem = item
	return dto
}

// handleSessions serves GET /Sessions: the board's poll.
// No auth required — the board is a house reader, and the
// listing merges stream-derived sessions with the
// client-reported ones (Phase 2d).
func (s *Server) handleSessions(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.playbackSnapshot())
}

// --- Position estimates ---

// rangePosition estimates the playhead from a Range request:
// the requested start byte's share of the file, times the
// runtime. ok is false when the position cannot be read off
// the request (no Range, a suffix range, an unparseable or
// multi-range header, or an unknown size/runtime).
func rangePosition(r *http.Request, size, runtimeTicks int64) (int64, bool) {
	if size <= 0 || runtimeTicks <= 0 {
		return 0, false
	}
	h := r.Header.Get("Range")
	if !strings.HasPrefix(h, "bytes=") {
		return 0, false
	}
	spec := strings.TrimPrefix(h, "bytes=")
	if strings.Contains(spec, ",") {
		return 0, false
	}
	startStr, _, _ := strings.Cut(spec, "-")
	if startStr == "" {
		return 0, false // suffix range: the tail, not a playhead
	}
	start, err := strconv.ParseInt(startStr, 10, 64)
	if err != nil || start < 0 || start > size {
		return 0, false
	}
	return start * runtimeTicks / size, true
}

// playbackCountingWriter wraps the progressive transcode's
// response writer to keep its session's position and
// activity current as bytes flow: bytes written, times eight,
// over the encode's total bitrate is the media time served.
// Notes are throttled — a stream writes constantly, and the
// board reads whole percents.
type playbackCountingWriter struct {
	http.ResponseWriter
	srv          *Server
	ps           *playSession
	totalBitrate int64 // bits per second; 0 = position unknowable
	bytes        int64
	lastNote     time.Time
}

func (w *playbackCountingWriter) Write(p []byte) (int, error) {
	n, err := w.ResponseWriter.Write(p)
	if n > 0 {
		w.bytes += int64(n)
		if now := time.Now(); now.Sub(w.lastNote) >= 250*time.Millisecond {
			w.lastNote = now
			pos := int64(-1)
			if w.totalBitrate > 0 {
				pos = w.bytes * 8 * 10_000_000 / w.totalBitrate
			}
			w.srv.touchPlayback(w.ps, pos)
		}
	}
	return n, err
}
