package server

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"gofin/internal/model"
)

// Phase 2bw: the transcode scratch reaper. These tests
// plant scratch dirs and sessions directly (the house
// style for the HLS lifecycle) and pin the reap engine's
// safety checks: an idle, quiet dir is reaped; a running
// encoder, an active session, and recent writes each
// block the reap on their own; and the session-end path
// fires when an item's last playback session ends.

// plantScratch creates an item's scratch dir under root
// with n segment files and a scratch playlist, all with
// modification times aged by age.
func plantScratch(t *testing.T, root, itemID string, n int, age time.Duration) string {
	t.Helper()
	dir := filepath.Join(root, itemID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	when := time.Now().Add(-age)
	for i := 0; i < n; i++ {
		p := filepath.Join(dir, segName(i))
		if err := os.WriteFile(p, []byte("segment-bytes"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, when, when); err != nil {
			t.Fatal(err)
		}
	}
	pl := filepath.Join(dir, "ffmpeg.m3u8")
	if err := os.WriteFile(pl, []byte("#EXTM3U\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(pl, when, when); err != nil {
		t.Fatal(err)
	}
	return dir
}

func newScratchServer(t *testing.T, itemID string) (*Server, string) {
	t.Helper()
	store := buildHLSStore(t, itemID, "/nonexistent/film.mkv", model.TicksFromDuration(2*time.Hour), 0)
	srv := New(store, testConfigStore(t), "test")
	root := t.TempDir()
	srv.TranscodeDir = root
	return srv, root
}

// plantHLSSession registers a session for itemID in the
// server's map with the given state and last-access age.
func plantHLSSession(t *testing.T, srv *Server, itemID, dir string, state hlsSessionState, accessAge time.Duration) *hlsSession {
	t.Helper()
	sess := &hlsSession{
		id:         "test-session-" + itemID,
		itemID:     itemID,
		dir:        dir,
		state:      state,
		lastAccess: time.Now().Add(-accessAge),
		finished:   make(chan struct{}),
	}
	srv.hlsMu.Lock()
	srv.hlsSessions[itemID] = sess
	srv.hlsMu.Unlock()
	return sess
}

func assertDirGone(t *testing.T, dir string) {
	t.Helper()
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("scratch dir %s still present (stat err = %v)", dir, err)
	}
}

func assertDirPresent(t *testing.T, dir string) {
	t.Helper()
	if _, err := os.Stat(dir); err != nil {
		t.Errorf("scratch dir %s missing: %v", dir, err)
	}
}

// TestScratchSweepReapsIdleQuietItem pins (a): the
// periodic sweep removes an item dir that no session owns
// and nothing has written to within the grace window —
// and clears a leftover tombstone on sight.
func TestScratchSweepReapsIdleQuietItem(t *testing.T) {
	srv, root := newScratchServer(t, "idle-item")
	dir := plantScratch(t, root, "idle-item", 3, 2*time.Hour)

	// A tombstone left behind by a crash between rename
	// and remove: fully vetted before its rename, so the
	// sweep deletes it whatever its timestamps say.
	tomb := filepath.Join(root, "ghost-item"+scratchTombstoneMark+"123")
	if err := os.MkdirAll(tomb, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tomb, "seg0.ts"), []byte("segment-bytes"), 0o644); err != nil {
		t.Fatal(err)
	}

	if removed := srv.sweepTranscodeScratch(); removed != 2 {
		t.Errorf("sweep removed %d directories, want 2 (the idle item + the tombstone)", removed)
	}
	assertDirGone(t, dir)
	assertDirGone(t, tomb)
	if removed := srv.sweepTranscodeScratch(); removed != 0 {
		t.Errorf("second sweep removed %d, want 0", removed)
	}
}

// TestScratchSweepLeavesActiveSessionAlone pins (b): a
// session whose encoder is running keeps its scratch
// regardless of timestamps, and a finished session a
// client still touches keeps its too.
func TestScratchSweepLeavesActiveSessionAlone(t *testing.T) {
	srv, root := newScratchServer(t, "encoding-item")

	// Encoder running, everything else ancient: the
	// running encoder alone blocks the reap.
	encDir := plantScratch(t, root, "encoding-item", 3, 2*time.Hour)
	plantHLSSession(t, srv, "encoding-item", encDir, hlsRunning, 2*time.Hour)

	// Encode finished two hours ago, but a client fetched
	// a segment just now: the fresh touch blocks it.
	watchDir := plantScratch(t, root, "watched-item", 3, 2*time.Hour)
	plantHLSSession(t, srv, "watched-item", watchDir, hlsDone, 0)

	if srv.reapItemScratch("encoding-item", time.Now()) {
		t.Error("reapItemScratch removed the scratch of a running encoder")
	}
	if removed := srv.sweepTranscodeScratch(); removed != 0 {
		t.Errorf("sweep removed %d directories, want 0 (both sessions are active)", removed)
	}
	assertDirPresent(t, encDir)
	assertDirPresent(t, watchDir)
	if srv.getHLSSession("encoding-item") == nil || srv.getHLSSession("watched-item") == nil {
		t.Error("sweep evicted a session it had no business touching")
	}
}

// TestScratchSweepLeavesRecentWritesAlone pins (c): one
// fresh file in the dir is enough — activity is the
// safety signal, for orphan dirs and for dirs whose
// session can no longer speak for them.
func TestScratchSweepLeavesRecentWritesAlone(t *testing.T) {
	srv, root := newScratchServer(t, "fresh-orphan")

	orphanDir := plantScratch(t, root, "fresh-orphan", 2, 2*time.Hour)
	if err := os.WriteFile(filepath.Join(orphanDir, segName(9)), []byte("just-written"), 0o644); err != nil {
		t.Fatal(err)
	}

	doneDir := plantScratch(t, root, "fresh-done", 2, 2*time.Hour)
	plantHLSSession(t, srv, "fresh-done", doneDir, hlsDone, 2*time.Hour)
	if err := os.WriteFile(filepath.Join(doneDir, segName(9)), []byte("just-written"), 0o644); err != nil {
		t.Fatal(err)
	}

	if removed := srv.sweepTranscodeScratch(); removed != 0 {
		t.Errorf("sweep removed %d directories, want 0 (both have fresh writes)", removed)
	}
	assertDirPresent(t, orphanDir)
	assertDirPresent(t, doneDir)
}

// TestScratchReapWhenLastPlaybackSessionEnds pins (d):
// while a playback session for the item is live, the
// engine's evaluation leaves the scratch alone; when that
// last session ends through the real end path, the
// session-end hook reaps the (long-quiet) scratch and
// evicts the finished HLS session with it.
func TestScratchReapWhenLastPlaybackSessionEnds(t *testing.T) {
	srv, root := newScratchServer(t, "ending-item")
	dir := plantScratch(t, root, "ending-item", 3, 2*time.Hour)
	plantHLSSession(t, srv, "ending-item", dir, hlsDone, 2*time.Hour)

	it, ok := srv.Store.Get("ending-item")
	if !ok {
		t.Fatal("store lost the test item")
	}
	req := httptest.NewRequest("GET", "/Videos/ending-item/master.m3u8", nil)
	ps := srv.notePlayback(req, it, "Transcode", nil, -1)

	if srv.reapItemScratch("ending-item", time.Now()) {
		t.Fatal("reap removed scratch while a playback session was live")
	}
	assertDirPresent(t, dir)

	srv.endPlayback(ps)

	assertDirGone(t, dir)
	if srv.getHLSSession("ending-item") != nil {
		t.Error("HLS session still in the map after its scratch was reaped")
	}
}
