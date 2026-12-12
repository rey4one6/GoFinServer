package server

import (
	"testing"
	"time"
)

// TestReportedStaleWindow pins the Phase 2bd ghost-session
// window: a client-reported session whose client walked
// away without a Stopped report is pruned from the
// /Sessions listing once its last report is more than
// five minutes old — and survives inside five minutes.
// The ages are literal minutes, not derived from the
// constant, so the test fails if the window drifts from
// the ruled five minutes in either direction.
func TestReportedStaleWindow(t *testing.T) {
	if reportedStale != 5*time.Minute {
		t.Fatalf("reportedStale = %v, want 5m (Phase 2bd ruling)", reportedStale)
	}
	store, movieID, _ := buildSessionStore(t)
	srv := New(store, testConfigStore(t), "test")

	postReport(t, srv, "/Sessions/Playing", chromeUA,
		`{"ItemId":"`+movieID+`","PlaySessionId":"ghost-ps1","PlayMethod":"DirectPlay","PositionTicks":0,"IsPaused":true}`)
	if sessions := getSessions(t, srv); len(sessions) != 1 {
		t.Fatalf("fresh reported session: /Sessions = %d, want 1", len(sessions))
	}

	ageReported := func(age time.Duration) {
		srv.playMu.Lock()
		for _, ps := range srv.reportedSessions {
			ps.lastActivity = time.Now().Add(-age)
		}
		srv.playMu.Unlock()
	}
	reportedCount := func() int {
		srv.playMu.Lock()
		defer srv.playMu.Unlock()
		return len(srv.reportedSessions)
	}

	// Inside the window (4 minutes of silence): the
	// session still lists — a long pause reads as paused.
	ageReported(4 * time.Minute)
	if sessions := getSessions(t, srv); len(sessions) != 1 {
		t.Fatalf("reported session aged 4m: /Sessions = %d, want 1 (inside the 5m window)", len(sessions))
	}
	if n := reportedCount(); n != 1 {
		t.Fatalf("reported session aged 4m: registry = %d, want 1 (not pruned)", n)
	}

	// Past the window (6 minutes of silence): the ghost
	// is pruned at read and leaves the registry.
	ageReported(6 * time.Minute)
	if sessions := getSessions(t, srv); len(sessions) != 0 {
		t.Fatalf("reported session aged 6m: /Sessions = %d, want 0 (past the 5m window)", len(sessions))
	}
	if n := reportedCount(); n != 0 {
		t.Fatalf("reported session aged 6m: registry = %d, want 0 (pruned)", n)
	}
}
