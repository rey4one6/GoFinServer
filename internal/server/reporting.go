package server

import (
	"encoding/json"
	"net/http"
	"time"
)

// Client playback reporting (Phase 2d): the three POSTs
// Jellyfin clients send while playing — /Sessions/Playing,
// /Sessions/Playing/Progress, /Sessions/Playing/Stopped —
// and what they feed: the /Sessions listing (now with an
// honest IsPaused and a user name, the facts only a client
// can report) and the per-user data (resume points and
// watched state settle at stop).
//
// Bodies are parsed leniently and every report is answered
// 204, malformed or not: a TV client mid-playback should
// never be failed by its own telemetry (the design's soft-
// failure stance). Reports carry the client's PlaySessionId,
// which keys the reported session; a report without one
// falls back to (item, client) like the stream sessions.

// reportedStale bounds how long a client-reported session
// may go without a report and still be listed. Clients
// report progress every few seconds while playing and on
// pause/resume, so five minutes of silence means the
// client is gone — but a long pause still reads as paused
// well past the stream sessions' 90-second window, which
// is the honest difference between the two kinds. The
// window was a quarter hour until Phase 2bd: a player
// that walks away without its Stopped report (a closed
// tab, a navigated-away phone) sat on the /Sessions
// listing — and on the status board — for the full fifteen minutes,
// and that was ruled too long.
const reportedStale = 5 * time.Minute

// playbackReport is the shared shape of Jellyfin's
// PlaybackStartInfo / PlaybackProgressInfo /
// PlaybackStopInfo, subset to the fields GoFin records.
// Unknown fields are ignored by the decoder.
type playbackReport struct {
	ItemID        string `json:"ItemId"`
	PlaySessionID string `json:"PlaySessionId"`
	MediaSourceID string `json:"MediaSourceId"`
	PositionTicks int64  `json:"PositionTicks"`
	IsPaused      bool   `json:"IsPaused"`
	PlayMethod    string `json:"PlayMethod"`
}

func readReport(r *http.Request) playbackReport {
	var rep playbackReport
	if r.Body != nil {
		// Lenient by design: a body that does not parse is
		// an empty report, still answered 204 by the caller.
		_ = json.NewDecoder(r.Body).Decode(&rep)
	}
	return rep
}

// reportKey keys a reported session: the client's play
// session id when it sends one.
func (s *Server) reportKey(r *http.Request, rep playbackReport) string {
	if rep.PlaySessionID != "" {
		return "play:" + rep.PlaySessionID
	}
	return "anon:" + rep.ItemID + "\x00" + clientKey(r)
}

// upsertReported finds-or-creates the reported session for
// a Playing/Progress report and refreshes it: identity
// from the request's token when one is carried (the
// signed-in client/device/user), position and pause from
// the body.
func (s *Server) upsertReported(r *http.Request, rep playbackReport) *playSession {
	key := s.reportKey(r, rep)
	now := time.Now()
	_, sess, _ := s.requestUser(r)
	s.playMu.Lock()
	defer s.playMu.Unlock()
	if s.reportedSessions == nil {
		s.reportedSessions = make(map[string]*playSession)
	}
	ps := s.reportedSessions[key]
	if ps == nil {
		client, device := clientLabels(r.UserAgent())
		ps = &playSession{
			id:        newSessionID(),
			key:       key,
			itemID:    rep.ItemID,
			client:    client,
			device:    device,
			method:    "DirectPlay",
			reported:  true,
			startedAt: now,
		}
		s.reportedSessions[key] = ps
	}
	if sess != nil {
		ps.userID = sess.UserID
		ps.userName = sess.UserName
		if sess.Client != "" {
			ps.client = sess.Client
		}
		if sess.Device != "" {
			ps.device = sess.Device
		}
	}
	// Session truth (Phase 2ax): when the server holds its
	// own stream session for this client and item, the
	// server's stream decision outranks the PlayMethod the
	// client asserts. A browser whose static ask the
	// playback guard rerouted to a transcode reports
	// "DirectPlay" in good faith — from its side the
	// direct-play attempt simply worked, its fallback
	// never fired — and the listing must not draw a
	// direct-play row for a session the server is
	// transcoding. The stream stamp is refreshed by every
	// stream request, so a client that genuinely switches
	// streams (its fallback asks static=false) re-stamps
	// the session with the new decision before its next
	// report lands. Everything else the report carries —
	// position and pause, below — still lands.
	if sp := s.playSessions[rep.ItemID+"\x00"+clientKey(r)]; sp != nil && sp.method != "" {
		ps.method = sp.method
	} else if rep.PlayMethod != "" {
		ps.method = rep.PlayMethod
	}
	ps.paused = rep.IsPaused
	ps.lastActivity = now
	if rep.PositionTicks >= 0 {
		ps.positionTicks = rep.PositionTicks
	}
	return ps
}

// handlePlayingReport serves POST /Sessions/Playing.
func (s *Server) handlePlayingReport(w http.ResponseWriter, r *http.Request) {
	rep := readReport(r)
	if rep.ItemID != "" {
		s.upsertReported(r, rep)
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleProgressReport serves POST
// /Sessions/Playing/Progress: the session's position and
// pause move, and the resume point follows the position.
func (s *Server) handleProgressReport(w http.ResponseWriter, r *http.Request) {
	rep := readReport(r)
	if rep.ItemID != "" {
		s.upsertReported(r, rep)
		s.savePosition(rep.ItemID, rep.PositionTicks)
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleStoppedReport serves POST
// /Sessions/Playing/Stopped: the session leaves the
// listing, and the item's user data settles — played at
// the threshold, a resume point below it.
func (s *Server) handleStoppedReport(w http.ResponseWriter, r *http.Request) {
	rep := readReport(r)
	if rep.ItemID != "" {
		if it, ok := s.Store.Get(rep.ItemID); ok {
			s.finishPosition(rep.ItemID, rep.PositionTicks, itemRuntimeTicks(it))
		}
		key := s.reportKey(r, rep)
		s.playMu.Lock()
		delete(s.reportedSessions, key)
		s.playMu.Unlock()
		// Phase 2cc: the item's HLS encode dies with its
		// last viewer. The departed session is already
		// out of the registry above; what keeps the
		// encode alive is another watcher — a second
		// reported session for the item, or another
		// client's stream session. The departing
		// viewer's own stream session (same item, same
		// client key) is set aside: it lingers inside
		// its own staleness window and must not veto
		// the stop this Stopped report calls for.
		if sess := s.getHLSSession(rep.ItemID); sess != nil &&
			!s.itemWatchedByOther(rep.ItemID, rep.ItemID+"\x00"+clientKey(r), time.Now()) {
			s.stopHLSSession(sess)
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

// reportedSnapshot prunes stale reported sessions and
// returns the survivors, oldest first — the merge source
// for GET /Sessions beside the stream-derived sessions.
func (s *Server) reportedSnapshot() []*playSession {
	now := time.Now()
	s.playMu.Lock()
	out := make([]*playSession, 0, len(s.reportedSessions))
	ended := map[string]bool{}
	for key, ps := range s.reportedSessions {
		if now.Sub(ps.lastActivity) > reportedStale {
			delete(s.reportedSessions, key)
			ended[ps.itemID] = true
			continue
		}
		out = append(out, ps)
	}
	s.playMu.Unlock()
	// Phase 2bw: a reported session expiring is a session
	// end — its item's HLS scratch becomes eligible for
	// the reaper.
	for itemID := range ended {
		s.reapItemScratch(itemID, now)
	}
	return out
}
