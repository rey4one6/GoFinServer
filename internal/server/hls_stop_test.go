package server

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"gofin/internal/model"
)

// Phase 2cc pins (WO: encodes die when the viewer leaves).
// The encode under test is a fake ffmpeg in the house style:
// a shell script that commits seg0 (file + ledger entry, so
// the session reaches hlsRunning), records its pid in the
// session dir, and then sleeps forever — an encode that only
// a kill ends, like a long title's run nobody is watching.

// sleepingFFmpeg is the long-running encoder: it takes the
// segment pattern from -hls_segment_filename and the
// playlist path from the final argument, the positions the
// real HLS arg lists put them in.
const sleepingFFmpeg = `#!/bin/sh
segpat=""
prev=""
playlist=""
for a in "$@"; do
  if [ "$prev" = "-hls_segment_filename" ]; then segpat="$a"; fi
  prev="$a"
  playlist="$a"
done
dir=$(dirname "$playlist")
seg0=$(printf '%s' "$segpat" | sed 's/%d/0/')
printf 'FAKESEGMENTBYTES' > "$seg0"
printf '#EXTM3U\n#EXT-X-VERSION:3\nseg0.ts\n' > "$playlist"
echo $$ > "$dir/fake.pid"
exec sleep 3600
`

// newStopTestServer builds a one-item HLS server whose
// configured ffmpeg is the sleeping fake, and registers a
// drain cleanup (the newHLSServer discipline, plus a
// process-death wait: a session's runner returns at commit
// time, so finished alone does not prove the fake is gone).
func newStopTestServer(t *testing.T, itemID string) *Server {
	t.Helper()
	store := buildHLSStore(t, itemID, "/nonexistent/film.mkv", model.TicksFromDuration(2*time.Hour), 0)
	cfg := testConfigStore(t)
	settings := cfg.Get()
	settings.FFmpegPath = fakeFFmpeg(t, sleepingFFmpeg)
	if err := cfg.Update(settings); err != nil {
		t.Fatal(err)
	}
	srv := New(store, cfg, "test")
	srv.TranscodeDir = t.TempDir()
	t.Cleanup(func() {
		srv.hlsMu.Lock()
		sessions := make([]*hlsSession, 0, len(srv.hlsSessions))
		for _, sess := range srv.hlsSessions {
			sessions = append(sessions, sess)
		}
		srv.hlsMu.Unlock()
		for _, sess := range sessions {
			sess.mu.Lock()
			sess.reaped = true
			sess.stopped = true
			cmd := sess.cmd
			sess.mu.Unlock()
			if cmd != nil && cmd.Process != nil {
				_ = cmd.Process.Kill()
			}
		}
		for _, sess := range sessions {
			select {
			case <-sess.finished:
			case <-time.After(10 * time.Second):
			}
		}
	})
	return srv
}

// getAs issues a GET under the shared test client identity
// (chromeUA, the default test RemoteAddr), so the stream
// session it registers carries the same client key the
// report posts carry — the identity Phase 2cc's
// other-viewer check compares.
func getAs(t *testing.T, srv *Server, url string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest("GET", url, nil)
	req.Header.Set("User-Agent", chromeUA)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	return rec
}

// startRunningEncode drives the master playlist request and
// waits for the session to reach hlsRunning (the fake has
// committed its first segment and settled into its sleep).
func startRunningEncode(t *testing.T, srv *Server, itemID string) *hlsSession {
	t.Helper()
	rec := getAs(t, srv, "/Videos/"+itemID+"/master.m3u8")
	if rec.Code != http.StatusOK {
		t.Fatalf("master.m3u8 status = %d (%s)", rec.Code, rec.Body.String())
	}
	sess := srv.getHLSSession(itemID)
	if sess == nil {
		t.Fatal("no HLS session after the master request")
	}
	deadline := time.Now().Add(10 * time.Second)
	for sess.getState() != hlsRunning {
		if time.Now().After(deadline) {
			t.Fatalf("session state = %v, want hlsRunning (failure: %v)", sess.getState(), sess.failure())
		}
		time.Sleep(20 * time.Millisecond)
	}
	return sess
}

// fakePID reads the pid the fake encoder recorded in the
// item's session dir.
func fakePID(t *testing.T, srv *Server, itemID string) int {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(srv.TranscodeDir, itemID, "fake.pid"))
	if err != nil {
		t.Fatalf("read fake.pid: %v", err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil {
		t.Fatalf("parse fake.pid %q: %v", data, err)
	}
	return pid
}

func processAlive(pid int) bool {
	proc, err := os.FindProcess(pid)
	if err != nil {
		return false
	}
	return proc.Signal(syscall.Signal(0)) == nil
}

func waitProcessDead(t *testing.T, pid int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for processAlive(pid) {
		if time.Now().After(deadline) {
			t.Fatalf("fake encoder pid %d still alive after 5s", pid)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func assertEncodeGone(t *testing.T, srv *Server, itemID string, pid int) {
	t.Helper()
	if sess := srv.getHLSSession(itemID); sess != nil {
		t.Errorf("HLS session for %s still in the map after the stop", itemID)
	}
	waitProcessDead(t, pid)
}

func assertEncodeAlive(t *testing.T, srv *Server, itemID string, sess *hlsSession, pid int) {
	t.Helper()
	if got := srv.getHLSSession(itemID); got != sess {
		t.Errorf("HLS session for %s = %v, want the running session still mapped", itemID, got)
	}
	if st := sess.getState(); st != hlsRunning {
		t.Errorf("session state = %v, want hlsRunning", st)
	}
	if !processAlive(pid) {
		t.Errorf("fake encoder pid %d died, want it still running", pid)
	}
}

func reportBody(itemID, playSessionID string, paused bool) string {
	body := `{"ItemId":"` + itemID + `","PlaySessionId":"` + playSessionID + `","PlayMethod":"Transcode","PositionTicks":600000000`
	if paused {
		body += `,"IsPaused":true`
	}
	return body + `}`
}

// TestStoppedReportKillsHLSEncode pins requirement 1: the
// client's Stopped report — the web player's teardown word,
// which the TV app mirrors — terminates the item's running
// encode promptly: session evicted, process dead, and the
// death filed as a stop, not an encoder failure.
func TestStoppedReportKillsHLSEncode(t *testing.T) {
	srv := newStopTestServer(t, "stop-item")
	sess := startRunningEncode(t, srv, "stop-item")
	pid := fakePID(t, srv, "stop-item")

	postReport(t, srv, "/Sessions/Playing", chromeUA, reportBody("stop-item", "cc-ps1", false))
	postReport(t, srv, "/Sessions/Playing/Stopped", chromeUA, reportBody("stop-item", "cc-ps1", false))

	assertEncodeGone(t, srv, "stop-item", pid)
	if st := sess.getState(); st != hlsFailed {
		t.Errorf("stopped session state = %v, want hlsFailed (terminal)", st)
	}
	if err := sess.failure(); !errors.Is(err, errEncodeStopped) {
		t.Errorf("stopped session failure = %v, want errEncodeStopped", err)
	}
	// The kill is a stop, not a mid-stream death: no error
	// report may be filed for it. The runner's waiter
	// settles within moments of the process death asserted
	// above; give it a breath before counting.
	time.Sleep(250 * time.Millisecond)
	if reports := srv.errorReportsSnapshot(); len(reports) != 0 {
		t.Errorf("filed %d error reports for a viewer-left stop, want 0", len(reports))
	}
}

// TestGhostWindowExpiryKillsEncode pins requirement 2's
// reported half: a viewer who reported in and then vanished
// without a Stopped report keeps the encode only inside the
// five-minute ghost window; past it, the backstop stops the
// encode.
func TestGhostWindowExpiryKillsEncode(t *testing.T) {
	srv := newStopTestServer(t, "ghost-item")
	sess := startRunningEncode(t, srv, "ghost-item")
	pid := fakePID(t, srv, "ghost-item")

	postReport(t, srv, "/Sessions/Playing", chromeUA, reportBody("ghost-item", "cc-ghost", false))

	// Inside the window the ghost still protects the encode.
	srv.stopAbandonedHLSEncodes(time.Now().Add(4 * time.Minute))
	assertEncodeAlive(t, srv, "ghost-item", sess, pid)

	// Past the window nothing is watching: the encode dies.
	srv.stopAbandonedHLSEncodes(time.Now().Add(6 * time.Minute))
	assertEncodeGone(t, srv, "ghost-item", pid)
}

// TestBackstopKillsSilentEncode pins requirement 2's
// unreported half: no reports of any kind, fetches stopped —
// once the stream window has passed, the backstop stops the
// encode rather than letting it run to the end of the file.
func TestBackstopKillsSilentEncode(t *testing.T) {
	srv := newStopTestServer(t, "silent-item")
	startRunningEncode(t, srv, "silent-item")
	pid := fakePID(t, srv, "silent-item")

	srv.stopAbandonedHLSEncodes(time.Now().Add(2 * time.Minute))
	assertEncodeGone(t, srv, "silent-item", pid)
}

// TestPausedSessionKeepsEncode pins requirement 3: a paused
// viewer is not a departed viewer. The paused client fetches
// nothing and its stream session goes stale, but its
// reported session — carrying IsPaused — is inside the
// ghost window, and that liveness alone holds the encode.
func TestPausedSessionKeepsEncode(t *testing.T) {
	srv := newStopTestServer(t, "paused-item")
	sess := startRunningEncode(t, srv, "paused-item")
	pid := fakePID(t, srv, "paused-item")

	postReport(t, srv, "/Sessions/Playing", chromeUA, reportBody("paused-item", "cc-paused", true))

	srv.stopAbandonedHLSEncodes(time.Now().Add(4 * time.Minute))
	assertEncodeAlive(t, srv, "paused-item", sess, pid)
}

// TestSecondViewerKeepsEncodeAlive pins requirement 5:
// encodes are keyed per item, so one viewer's Stopped must
// not kill the encode a second viewer is still watching —
// and the last viewer's Stopped must.
func TestSecondViewerKeepsEncodeAlive(t *testing.T) {
	srv := newStopTestServer(t, "shared-item")
	sess := startRunningEncode(t, srv, "shared-item")
	pid := fakePID(t, srv, "shared-item")

	postReport(t, srv, "/Sessions/Playing", chromeUA, reportBody("shared-item", "cc-viewer-a", false))
	postReport(t, srv, "/Sessions/Playing", chromeUA, reportBody("shared-item", "cc-viewer-b", false))

	// Viewer A leaves; viewer B is still watching.
	postReport(t, srv, "/Sessions/Playing/Stopped", chromeUA, reportBody("shared-item", "cc-viewer-a", false))
	assertEncodeAlive(t, srv, "shared-item", sess, pid)

	// Viewer B leaves; the encode dies with its last viewer.
	postReport(t, srv, "/Sessions/Playing/Stopped", chromeUA, reportBody("shared-item", "cc-viewer-b", false))
	assertEncodeGone(t, srv, "shared-item", pid)
}

// TestRestartAfterKillStartsClean pins requirement 4: after
// a stop, pressing play on the same item starts a fresh
// encode — a new session with a new id and a new process —
// and the new encode serves its segments.
func TestRestartAfterKillStartsClean(t *testing.T) {
	srv := newStopTestServer(t, "resume-item")
	first := startRunningEncode(t, srv, "resume-item")
	firstPID := fakePID(t, srv, "resume-item")

	postReport(t, srv, "/Sessions/Playing", chromeUA, reportBody("resume-item", "cc-first", false))
	postReport(t, srv, "/Sessions/Playing/Stopped", chromeUA, reportBody("resume-item", "cc-first", false))
	assertEncodeGone(t, srv, "resume-item", firstPID)

	second := startRunningEncode(t, srv, "resume-item")
	if second == first {
		t.Fatal("restart returned the killed session, want a fresh one")
	}
	if second.id == first.id {
		t.Errorf("restarted session id = %q, want a new id (the killed session was %q)", second.id, first.id)
	}
	// The fresh encode is a fresh process, not the corpse.
	deadline := time.Now().Add(5 * time.Second)
	for {
		if pid := fakePID(t, srv, "resume-item"); pid != firstPID {
			if !processAlive(pid) {
				t.Fatalf("restarted fake encoder pid %d is not alive", pid)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("fake.pid still names the killed process after the restart")
		}
		time.Sleep(20 * time.Millisecond)
	}
	// And it serves: seg0 comes back with the fake's bytes.
	rec := getAs(t, srv, "/Videos/resume-item/hls/seg0.ts")
	if rec.Code != http.StatusOK {
		t.Fatalf("seg0 after restart: status = %d (%s)", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "FAKESEGMENTBYTES") {
		t.Errorf("seg0 after restart = %q, want the fake's segment bytes", rec.Body.String())
	}
}
