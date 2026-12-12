package server

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"gofin/internal/model"
)

// Phase 2cj pins (WO 045): the seek-restart. A segment
// request decides serve / wait / restart; a restart kills
// the encode and starts a new run at the requested segment
// with an input-side -ss and -start_number, keeping every
// finished segment.

// restartTestLengths is a 40-segment layout of whole 3 s
// segments (a 2-minute runtime).
func restartTestLengths() []float64 {
	return segmentLengths(40 * hlsSegmentTicks)
}

func restartTestSession(t *testing.T, state hlsSessionState, encodeStart int, completed ...int) *hlsSession {
	t.Helper()
	sess := &hlsSession{
		itemID:     "restart-item",
		dir:        t.TempDir(),
		segCount:   40,
		segLengths: restartTestLengths(),
		state:      state,
		lastAccess: time.Now(),
		finished:   make(chan struct{}),
		completed:  make(map[int]bool),
	}
	sess.encodeStart = encodeStart
	for _, idx := range completed {
		sess.completed[idx] = true
	}
	// The frontier the runner would have tracked for this
	// run: contiguous production from the run's start.
	// Segments in the completed set that an earlier run
	// finished (below the start, or disjoint far above it)
	// do not move it — the phantom-head pin below depends
	// on the helper honouring that.
	sess.runHead = encodeStart - 1
	for idx := encodeStart; sess.completed[idx]; idx++ {
		sess.runHead = idx
	}
	return sess
}

// TestDecideForSegmentBoundaries pins the decision window
// math: the head is the current run's frontier — the
// highest segment the current run itself has produced; a
// request whose start is within 24 s of runtime ahead of
// the head waits, at or beyond 24 s it restarts,
// and a request behind the run's start that is not complete
// on disk ALWAYS restarts (the fourth case: the encode only
// moves forward, so a wait could never resolve it).
func TestDecideForSegmentBoundaries(t *testing.T) {
	cases := []struct {
		name        string
		state       hlsSessionState
		encodeStart int
		completed   []int
		idx         int
		want        segmentAction
	}{
		// Run from 0, head at segment 3 (segments 0-3 done,
		// head time = start of segment 4 = 12 s).
		{"next segment waits", hlsRunning, 0, []int{0, 1, 2, 3}, 4, segmentWait},
		{"18s ahead of head waits", hlsRunning, 0, []int{0, 1, 2, 3}, 10, segmentWait},
		{"24s ahead of head restarts", hlsRunning, 0, []int{0, 1, 2, 3}, 12, segmentRestart},
		{"far ahead restarts", hlsRunning, 0, []int{0, 1, 2, 3}, 30, segmentRestart},
		// Still starting, no head yet (head time = 0).
		{"seg0 waits on a starting session", hlsStarting, 0, nil, 0, segmentWait},
		{"18s from zero waits", hlsStarting, 0, nil, 6, segmentWait},
		{"24s from zero restarts", hlsStarting, 0, nil, 8, segmentRestart},
		// Restarted run: started at 20, head at 25 (head
		// time = start of segment 26 = 78 s).
		{"behind start restarts (fourth case)", hlsRunning, 20, []int{0, 1, 2, 3, 4, 5, 6, 7, 20, 21, 22, 23, 24, 25}, 10, segmentRestart},
		{"just behind start restarts (fourth case)", hlsRunning, 20, []int{0, 1, 2, 3, 4, 5, 6, 7, 20, 21, 22, 23, 24, 25}, 19, segmentRestart},
		{"at head waits", hlsRunning, 20, []int{0, 1, 2, 3, 4, 5, 6, 7, 20, 21, 22, 23, 24, 25}, 26, segmentWait},
		{"18s ahead of restarted head waits", hlsRunning, 20, []int{0, 1, 2, 3, 4, 5, 6, 7, 20, 21, 22, 23, 24, 25}, 32, segmentWait},
		{"24s ahead of restarted head restarts", hlsRunning, 20, []int{0, 1, 2, 3, 4, 5, 6, 7, 20, 21, 22, 23, 24, 25}, 34, segmentRestart},
		// Terminal sessions never restart from the decision.
		{"done session waits (no restart)", hlsDone, 0, []int{0, 1, 2, 3}, 30, segmentWait},
		{"failed session waits (no restart)", hlsFailed, 0, []int{0, 1, 2, 3}, 30, segmentWait},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sess := restartTestSession(t, tc.state, tc.encodeStart, tc.completed...)
			if got := sess.decideForSegment(tc.idx); got != tc.want {
				t.Errorf("decideForSegment(%d) = %v, want %v", tc.idx, got, tc.want)
			}
		})
	}
}

// TestDecideForSegmentServeWinsBehindStart pins that serve
// beats the behind-start restart: a segment behind the
// run's start that IS complete on disk (finished by an
// earlier run, vouched by the completed set) is served,
// never restarted for.
func TestDecideForSegmentServeWinsBehindStart(t *testing.T) {
	sess := restartTestSession(t, hlsRunning, 10, 0, 1, 2, 3, 10, 11, 12)
	if err := os.WriteFile(filepath.Join(sess.dir, segName(3)), []byte("ts"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := sess.decideForSegment(3); got != segmentServe {
		t.Errorf("decideForSegment(3) = %v, want segmentServe (complete beats behind-start)", got)
	}
}

// argAfter returns the argument following flag, or "".
func argAfter(args []string, flag string) string {
	i := slices.Index(args, flag)
	if i < 0 || i+1 >= len(args) {
		return ""
	}
	return args[i+1]
}

// TestHLSArgsOffsetShapes pins the restart arg shape for
// both encoder lists: input-side -ss immediately before -i
// at the segment's start, -start_number at the segment
// index; and at index 0 the At lists are byte-for-byte the
// plain lists (no -ss at all).
func TestHLSArgsOffsetShapes(t *testing.T) {
	plan := encodePlan{}
	lists := map[string]func(int, float64) []string{
		"cpu": func(start int, seek float64) []string {
			return cpuHLSArgsAt("input.mkv", "/sess/seg%d.ts", "/sess/ffmpeg.m3u8", plan, start, seek)
		},
		"vaapi": func(start int, seek float64) []string {
			return vaapiHLSArgsAt("input.mkv", "/dev/dri/renderD128", "/sess/seg%d.ts", "/sess/ffmpeg.m3u8", plan, start, seek)
		},
	}
	for name, at := range lists {
		args := at(7, 42)
		if got := argAfter(args, "-ss"); got != "42" {
			t.Errorf("%s: -ss value = %q, want %q", name, got, "42")
		}
		ssIdx := slices.Index(args, "-ss")
		iIdx := slices.Index(args, "-i")
		if ssIdx < 0 || iIdx != ssIdx+2 {
			t.Errorf("%s: -ss at %d, -i at %d — -ss must ride immediately before -i", name, ssIdx, iIdx)
		}
		if got := argAfter(args, "-start_number"); got != "7" {
			t.Errorf("%s: -start_number = %q, want %q", name, got, "7")
		}
		zero := at(0, 0)
		if slices.Contains(zero, "-ss") {
			t.Errorf("%s: offset list at index 0 carries -ss: %v", name, zero)
		}
		if got := argAfter(zero, "-start_number"); got != "0" {
			t.Errorf("%s: -start_number at index 0 = %q, want %q", name, got, "0")
		}
	}
	if got, want := cpuHLSArgs("input.mkv", "/sess/seg%d.ts", "/sess/ffmpeg.m3u8", plan), cpuHLSArgsAt("input.mkv", "/sess/seg%d.ts", "/sess/ffmpeg.m3u8", plan, 0, 0); !slices.Equal(got, want) {
		t.Errorf("cpuHLSArgs != cpuHLSArgsAt(0):\n%v\n%v", got, want)
	}
	if got, want := vaapiHLSArgs("input.mkv", "/dev/dri/renderD128", "/sess/seg%d.ts", "/sess/ffmpeg.m3u8", plan), vaapiHLSArgsAt("input.mkv", "/dev/dri/renderD128", "/sess/seg%d.ts", "/sess/ffmpeg.m3u8", plan, 0, 0); !slices.Equal(got, want) {
		t.Errorf("vaapiHLSArgs != vaapiHLSArgsAt(0):\n%v\n%v", got, want)
	}
}

// TestSegmentCompleteAcrossRestart pins the completed set:
// a segment finished by run 1 stays complete after a
// restart replaces the ledger with run 2's (which never
// lists it), while a bare file no ledger ever vouched for
// stays unservable mid-run.
func TestSegmentCompleteAcrossRestart(t *testing.T) {
	sess := restartTestSession(t, hlsRunning, 0)
	dir := sess.dir
	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// Run 1's world: seg3 finished and listed; seg4 a bare
	// file (a partial the ledger never listed).
	write(segName(3), "seg3-bytes")
	write(segName(4), "seg4-partial")
	write("ffmpeg.m3u8", "#EXTM3U\nseg3.ts\n")
	if !segmentComplete(sess, dir, 3) {
		t.Fatal("seg3 not complete under its own run's ledger")
	}
	if segmentComplete(sess, dir, 4) {
		t.Fatal("seg4 (bare file, unlisted) reported complete mid-run")
	}
	// The restart: run 2 starts at 10; its ledger lists
	// only its own segments.
	sess.setEncodeStart(10)
	write(segName(10), "seg10-bytes")
	write("ffmpeg.m3u8", "#EXTM3U\nseg10.ts\n")
	if !segmentComplete(sess, dir, 3) {
		t.Error("seg3 lost its completeness across the restart (completed set not consulted)")
	}
	if !segmentComplete(sess, dir, 10) {
		t.Error("seg10 not complete under run 2's ledger")
	}
	if segmentComplete(sess, dir, 4) {
		t.Error("seg4 (bare file, never listed) reported complete after the restart")
	}
}

// TestDeletePartialSegment pins the restart cleanup: only
// the first segment from the run's start that the completed
// set does not vouch for is removed; vouched segments are
// kept byte-for-byte.
func TestDeletePartialSegment(t *testing.T) {
	sess := restartTestSession(t, hlsRunning, 10, 10, 11)
	for _, idx := range []int{10, 11, 12} {
		if err := os.WriteFile(filepath.Join(sess.dir, segName(idx)), []byte("bytes"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	sess.deletePartialSegment()
	for _, idx := range []int{10, 11} {
		if _, err := os.Stat(filepath.Join(sess.dir, segName(idx))); err != nil {
			t.Errorf("completed seg%d was deleted: %v", idx, err)
		}
	}
	if _, err := os.Stat(filepath.Join(sess.dir, segName(12))); !os.IsNotExist(err) {
		t.Errorf("partial seg12 survived deletePartialSegment (stat err = %v)", err)
	}

	// A gap in the vouching: the first unvouched segment is
	// the partial even if a later file exists (an unlisted
	// file is unfinished by the ledger's word).
	sess2 := restartTestSession(t, hlsRunning, 10, 10, 12)
	for _, idx := range []int{10, 11, 12} {
		if err := os.WriteFile(filepath.Join(sess2.dir, segName(idx)), []byte("bytes"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	sess2.deletePartialSegment()
	if _, err := os.Stat(filepath.Join(sess2.dir, segName(11))); !os.IsNotExist(err) {
		t.Errorf("unvouched seg11 survived (stat err = %v)", err)
	}
	if _, err := os.Stat(filepath.Join(sess2.dir, segName(12))); err != nil {
		t.Errorf("seg12 past the partial was deleted: %v", err)
	}
}

// TestAwaitFirstSegmentNonZeroTarget pins the generalized
// commit: a restarted run commits on ITS first segment, and
// seg0 in the ledger does NOT commit it.
func TestAwaitFirstSegmentNonZeroTarget(t *testing.T) {
	sess := restartTestSession(t, hlsStarting, 7)

	// Ledger lists seg0 only; the run exits — the commit
	// must not fire on seg0.
	waitCh := make(chan error, 1)
	if err := os.WriteFile(filepath.Join(sess.dir, "ffmpeg.m3u8"), []byte("#EXTM3U\nseg0.ts\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	waitCh <- nil
	committed, exited, _, _, hasRestart := awaitFirstSegment(sess, nil, waitCh, 7)
	if committed || !exited || hasRestart {
		t.Errorf("seg0-only ledger: committed=%v exited=%v hasRestart=%v, want false/true/false", committed, exited, hasRestart)
	}

	// The target segment lists mid-wait: commit fires.
	waitCh2 := make(chan error, 1)
	go func() {
		time.Sleep(200 * time.Millisecond)
		_ = os.WriteFile(filepath.Join(sess.dir, "ffmpeg.m3u8"), []byte("#EXTM3U\nseg7.ts\n"), 0o644)
	}()
	committed, exited, _, _, hasRestart = awaitFirstSegment(sess, nil, waitCh2, 7)
	if !committed || exited || hasRestart {
		t.Errorf("seg7 listing: committed=%v exited=%v hasRestart=%v, want true/false/false", committed, exited, hasRestart)
	}
	if !sess.isCompleted(7) {
		t.Error("commit did not harvest seg7 into the completed set")
	}
}

// TestAwaitFirstSegmentRestartSupersedes pins that a
// restart request landing during the commit wait abandons
// the attempt for the requested target — and that a request
// for the very segment being committed is not a restart.
func TestAwaitFirstSegmentRestartSupersedes(t *testing.T) {
	sess := restartTestSession(t, hlsStarting, 0)
	if !sess.requestRestart(20) {
		t.Fatal("requestRestart refused on a starting session")
	}
	waitCh := make(chan error, 1)
	_, _, _, restart, hasRestart := awaitFirstSegment(sess, nil, waitCh, 0)
	if !hasRestart || restart != 20 {
		t.Errorf("restart during commit wait: hasRestart=%v restart=%d, want true/20", hasRestart, restart)
	}

	sess2 := restartTestSession(t, hlsStarting, 7)
	if !sess2.requestRestart(7) {
		t.Fatal("requestRestart refused on a starting session")
	}
	waitCh2 := make(chan error, 1)
	waitCh2 <- nil // the run exits; the same-target request must not surface as a restart
	_, _, _, _, hasRestart = awaitFirstSegment(sess2, nil, waitCh2, 7)
	if hasRestart {
		t.Error("a request for the commit target itself surfaced as a restart")
	}
}

// TestRequestRestartGating pins the request plumbing: only
// a live (starting/running), unstopped session accepts a
// restart; a stop discards a pending request (Phase 2cc
// wins); takeRestart consumes exactly once.
func TestRequestRestartGating(t *testing.T) {
	done := restartTestSession(t, hlsDone, 0)
	if done.requestRestart(9) {
		t.Error("requestRestart accepted on a done session")
	}
	running := restartTestSession(t, hlsRunning, 0)
	if !running.requestRestart(9) {
		t.Fatal("requestRestart refused on a running session")
	}
	if target, ok := running.takeRestart(); !ok || target != 9 {
		t.Errorf("takeRestart = %d/%v, want 9/true", target, ok)
	}
	if _, ok := running.takeRestart(); ok {
		t.Error("takeRestart returned the same request twice")
	}
	stopped := restartTestSession(t, hlsRunning, 0)
	stopped.requestRestart(9)
	stopped.mu.Lock()
	stopped.stopped = true
	stopped.mu.Unlock()
	if _, ok := stopped.takeRestart(); ok {
		t.Error("takeRestart honoured a request on a stopped session")
	}
	if stopped.requestRestart(3) {
		t.Error("requestRestart accepted on a stopped session")
	}
}

// TestSegmentWaitRetouchesSession pins the liveness rule
// (edge §5): a viewer parked in the segment wait loop keeps
// the session touched for the whole wait, so the Phase 2cc
// abandoned-encode sweep — which reads lastAccess against
// the 90 s stream window — cannot kill the encode mid-wait.
// The segment lands ~1.1 s into the wait; if only the
// handler's entry touch existed, lastAccess would still be
// that touch (≥1.1 s old) when the response is served.
func TestSegmentWaitRetouchesSession(t *testing.T) {
	const itemID = "retouch-item"
	store := buildHLSStore(t, itemID, "/nonexistent/film.mkv", model.TicksFromDuration(2*time.Hour), 0)
	srv := New(store, testConfigStore(t), "test")
	root := t.TempDir()
	srv.TranscodeDir = root
	dir := filepath.Join(root, itemID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	lengths := segmentLengths(model.TicksFromDuration(2 * time.Hour))
	sess := &hlsSession{
		itemID:     itemID,
		dir:        dir,
		segCount:   len(lengths),
		segLengths: lengths,
		state:      hlsRunning,
		lastAccess: time.Now().Add(-80 * time.Second),
		finished:   make(chan struct{}),
		completed:  make(map[int]bool),
	}
	srv.hlsMu.Lock()
	if srv.hlsSessions == nil {
		srv.hlsSessions = make(map[string]*hlsSession)
	}
	srv.hlsSessions[itemID] = sess
	srv.hlsMu.Unlock()

	// Segment 2 is within the wait window of the head (the
	// run started at 0 and nothing is complete yet), so the
	// request parks in the wait loop until the segment
	// lands at ~1.1 s.
	go func() {
		time.Sleep(1100 * time.Millisecond)
		_ = os.WriteFile(filepath.Join(dir, segName(2)), []byte("ts-bytes"), 0o644)
		_ = os.WriteFile(filepath.Join(dir, "ffmpeg.m3u8"), []byte("#EXTM3U\nseg2.ts\n"), 0o644)
	}()
	start := time.Now()
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest("GET", "/Videos/"+itemID+"/hls/seg2.ts", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("segment request = %d, want 200 (body: %s)", rec.Code, rec.Body.String())
	}
	if elapsed := time.Since(start); elapsed < time.Second {
		t.Fatalf("request resolved in %v — it never parked in the wait loop", elapsed)
	}
	sess.mu.Lock()
	lastAccess := sess.lastAccess
	sess.mu.Unlock()
	if age := time.Since(lastAccess); age > 700*time.Millisecond {
		t.Errorf("session lastAccess is %v old after a %v wait — the wait loop did not re-touch (only the entry touch fired)", age, time.Since(start))
	}
}

// TestDecideForSegmentPhantomHead pins WO 045 round 2,
// finding 1 — the proof's exact shape. An earlier run
// finished segments 0-11; a forward restart finished
// seg300; a backward restart now runs from 120 with its
// own frontier at 143. The completed set spans all three
// runs and its max is 300, but the head is the CURRENT
// run's frontier, 143: a request just past the kept seg300
// decides RESTART (the live encode is minutes from
// producing it), never WAIT against the phantom head —
// the proof measured that wait at a 60 s 504, retrying
// forever. The window math runs off 143, and the kept
// seg300 itself still serves.
func TestDecideForSegmentPhantomHead(t *testing.T) {
	completed := []int{0, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 300}
	for idx := 120; idx <= 143; idx++ {
		completed = append(completed, idx)
	}
	// A long layout (400 segments): the shared helper's
	// 40-segment one cannot even name seg300.
	lengths := segmentLengths(400 * hlsSegmentTicks)
	sess := &hlsSession{
		itemID:      "phantom-item",
		dir:         t.TempDir(),
		segCount:    len(lengths),
		segLengths:  lengths,
		state:       hlsRunning,
		lastAccess:  time.Now(),
		finished:    make(chan struct{}),
		completed:   make(map[int]bool),
		encodeStart: 120,
	}
	for _, idx := range completed {
		sess.completed[idx] = true
	}
	sess.runHead = 119
	for idx := 120; sess.completed[idx]; idx++ {
		sess.runHead = idx
	}
	sess.mu.Lock()
	head := sess.headIndexLocked()
	sess.mu.Unlock()
	if head != 143 {
		t.Fatalf("head = %d, want 143 (the current run's frontier, not the completed set's max 300)", head)
	}
	if got := sess.decideForSegment(301); got != segmentRestart {
		t.Errorf("decideForSegment(301) = %v, want segmentRestart (past the phantom head)", got)
	}
	if got := sess.decideForSegment(310); got != segmentRestart {
		t.Errorf("decideForSegment(310) = %v, want segmentRestart", got)
	}
	// The window still runs off the true frontier:
	// seg150 starts 18 s past the head's end (wait),
	// seg152 starts exactly 24 s past it (restart).
	if got := sess.decideForSegment(150); got != segmentWait {
		t.Errorf("decideForSegment(150) = %v, want segmentWait (18 s ahead of the true head)", got)
	}
	if got := sess.decideForSegment(152); got != segmentRestart {
		t.Errorf("decideForSegment(152) = %v, want segmentRestart (24 s ahead of the true head)", got)
	}
	// The kept far segment itself serves — completeness
	// is the completed set's job, and it still does it.
	if err := os.WriteFile(filepath.Join(sess.dir, segName(300)), []byte("ts"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := sess.decideForSegment(300); got != segmentServe {
		t.Errorf("decideForSegment(300) = %v, want segmentServe (kept segment)", got)
	}
}

// offsetFFmpeg is the revival fake: an encoder that starts
// where it is told. It parses -start_number, writes that
// segment plus a ledger listing it, appends its argv (one
// line) to the log file the placeholder names, and sleeps
// — an encode only a kill ends, like sleepingFFmpeg.
func offsetFFmpeg(t *testing.T, logPath string) string {
	t.Helper()
	script := `#!/bin/sh
start=0
prev=""
segpat=""
playlist=""
for a in "$@"; do
  if [ "$prev" = "-start_number" ]; then start="$a"; fi
  if [ "$prev" = "-hls_segment_filename" ]; then segpat="$a"; fi
  prev="$a"
  playlist="$a"
done
echo "$*" >> "__LOG__"
dir=$(dirname "$playlist")
seg=$(printf '%s' "$segpat" | sed "s/%d/$start/")
printf 'FAKESEGMENTBYTES-%s' "$start" > "$seg"
printf '#EXTM3U\n#EXT-X-VERSION:3\nseg%s.ts\n' "$start" > "$playlist"
echo $$ > "$dir/fake.pid"
exec sleep 3600
`
	return fakeFFmpeg(t, strings.ReplaceAll(script, "__LOG__", logPath))
}

// newRevivalTestServer builds a one-item HLS server whose
// configured ffmpeg is the given binary, with the
// newStopTestServer drain discipline.
func newRevivalTestServer(t *testing.T, itemID, ffmpegPath string) (*Server, string) {
	t.Helper()
	store := buildHLSStore(t, itemID, "/nonexistent/film.mkv", model.TicksFromDuration(2*time.Hour), 0)
	cfg := testConfigStore(t)
	settings := cfg.Get()
	settings.FFmpegPath = ffmpegPath
	if err := cfg.Update(settings); err != nil {
		t.Fatal(err)
	}
	srv := New(store, cfg, "test")
	root := t.TempDir()
	srv.TranscodeDir = root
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
	return srv, root
}

// installDoneSession plants a finished session in the
// server's map and its kept segments (files + ledger) in
// its dir: a session whose last run started at start and
// completed the kept segments before the file ended —
// with holes everywhere else, the shape a restarted run
// leaves behind.
func installDoneSession(t *testing.T, srv *Server, itemID, dir string, start int, kept ...int) *hlsSession {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	var ledger strings.Builder
	ledger.WriteString("#EXTM3U\n#EXT-X-VERSION:3\n")
	completed := make(map[int]bool)
	for _, idx := range kept {
		if err := os.WriteFile(filepath.Join(dir, segName(idx)), []byte(fmt.Sprintf("KEPTBYTES-%d", idx)), 0o644); err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(&ledger, "%s\n", segName(idx))
		completed[idx] = true
	}
	if err := os.WriteFile(filepath.Join(dir, "ffmpeg.m3u8"), []byte(ledger.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	lengths := segmentLengths(model.TicksFromDuration(2 * time.Hour))
	finished := make(chan struct{})
	close(finished) // the runner has exited; that is what done means
	sess := &hlsSession{
		id:          "done-session",
		itemID:      itemID,
		dir:         dir,
		segCount:    len(lengths),
		segLengths:  lengths,
		state:       hlsDone,
		lastAccess:  time.Now(),
		finished:    finished,
		completed:   completed,
		encodeStart: start,
	}
	sess.runHead = start - 1
	for idx := start; sess.completed[idx]; idx++ {
		sess.runHead = idx
	}
	srv.hlsMu.Lock()
	if srv.hlsSessions == nil {
		srv.hlsSessions = make(map[string]*hlsSession)
	}
	srv.hlsSessions[itemID] = sess
	srv.hlsMu.Unlock()
	return sess
}

// TestDoneSessionRevivalServesMissingSegment pins WO 045
// round 2, finding 2: a segment request that finds the
// session DONE and the segment missing — behind the
// finished run's start, in its hole — starts a fresh
// encode at that segment in the same dir and serves it,
// instead of waiting forever on a session that will
// never produce it (the round-2 fault shape: the wait
// timed out at 60 s into a 504 on every retry). The
// finished session's kept segments survive and keep
// vouching under the new session.
func TestDoneSessionRevivalServesMissingSegment(t *testing.T) {
	const itemID = "revival-item"
	logPath := filepath.Join(t.TempDir(), "ffmpeg-argv.log")
	srv, root := newRevivalTestServer(t, itemID, offsetFFmpeg(t, logPath))
	dir := filepath.Join(root, itemID)
	done := installDoneSession(t, srv, itemID, dir, 10, 10, 11, 12)

	rec := getAs(t, srv, "/Videos/"+itemID+"/hls/seg3.ts")
	if rec.Code != http.StatusOK {
		t.Fatalf("seg3 on a done session with a hole = %d, want 200 (body: %s)", rec.Code, rec.Body.String())
	}
	if body := rec.Body.String(); body != "FAKESEGMENTBYTES-3" {
		t.Errorf("seg3 body = %q, want the fresh encode's bytes", body)
	}
	argv, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("the revival spawned no ffmpeg: %v", err)
	}
	line := string(argv)
	if !strings.Contains(line, "-start_number 3") {
		t.Errorf("revival argv lacks -start_number 3: %q", line)
	}
	ss := strings.Index(line, "-ss 9")
	ii := strings.Index(line, " -i ")
	if ss < 0 || ii < 0 || ss > ii {
		t.Errorf("revival argv: -ss 9 must ride before -i: %q", line)
	}
	for _, idx := range []int{10, 11, 12} {
		data, err := os.ReadFile(filepath.Join(dir, segName(idx)))
		if err != nil || string(data) != fmt.Sprintf("KEPTBYTES-%d", idx) {
			t.Errorf("kept seg%d = %q (err %v), want its original bytes — the revival wiped the dir", idx, data, err)
		}
	}
	sess := srv.getHLSSession(itemID)
	if sess == nil || sess == done {
		t.Fatal("the done session was not replaced")
	}
	if !sess.isCompleted(10) {
		t.Error("kept seg10 does not vouch under the revived session (the seed was lost)")
	}
	if start := sess.currentEncodeStart(); start != 3 {
		t.Errorf("revived encode started at segment %d, want 3", start)
	}
}

// TestDoneSessionCompleteSegmentNoSpawn pins the other
// half of finding 2: a segment that IS complete on a done
// session serves from disk with zero ffmpeg spawns and no
// session replacement — the revival is for holes only.
func TestDoneSessionCompleteSegmentNoSpawn(t *testing.T) {
	const itemID = "done-kept-item"
	logPath := filepath.Join(t.TempDir(), "ffmpeg-argv.log")
	srv, root := newRevivalTestServer(t, itemID, offsetFFmpeg(t, logPath))
	dir := filepath.Join(root, itemID)
	done := installDoneSession(t, srv, itemID, dir, 10, 10, 11, 12)

	rec := getAs(t, srv, "/Videos/"+itemID+"/hls/seg11.ts")
	if rec.Code != http.StatusOK {
		t.Fatalf("seg11 on a done session = %d, want 200 (body: %s)", rec.Code, rec.Body.String())
	}
	if body := rec.Body.String(); body != "KEPTBYTES-11" {
		t.Errorf("seg11 body = %q, want the kept bytes", body)
	}
	if _, err := os.Stat(logPath); !os.IsNotExist(err) {
		t.Error("a complete segment on a done session spawned an ffmpeg (argv log exists)")
	}
	if sess := srv.getHLSSession(itemID); sess != done {
		t.Error("the done session was replaced for a segment it already had")
	}
}
