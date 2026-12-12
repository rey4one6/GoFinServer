package server

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"gofin/internal/catalog"
)

// TestAutoRefreshFiresOnInterval shrinks the refresh
// interval and proves the timer fires the full refresh
// on it, unattended (WO 041).
func TestAutoRefreshFiresOnInterval(t *testing.T) {
	old := libraryRefreshInterval
	libraryRefreshInterval = 15 * time.Millisecond
	defer func() { libraryRefreshInterval = old }()

	srv := New(catalog.New(""), testConfigStore(t), "test")
	var fires atomic.Int32
	var park atomic.Bool
	srv.rescanHook = func() error {
		if park.Load() {
			// The test is done: park this fire so the
			// leaked timer goroutine goes quiet instead
			// of logging for the rest of the suite.
			select {}
		}
		fires.Add(1)
		return nil
	}
	defer park.Store(true)

	srv.StartAutoRefresh()
	// Starting twice must not double the timer (the
	// sync.Once the sweepers use).
	srv.StartAutoRefresh()

	deadline := time.Now().Add(3 * time.Second)
	for fires.Load() < 2 {
		if time.Now().After(deadline) {
			t.Fatalf("timed refresh fired %d times in 3s at a 15ms interval, want at least 2", fires.Load())
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// TestRescanLibrariesOverlapGuard proves a second full
// refresh — manual or timed — never runs concurrently
// with one already in progress: it fails fast with
// errRefreshBusy (the timed fire's skip), and the path
// is free again once the running pass finishes.
func TestRescanLibrariesOverlapGuard(t *testing.T) {
	srv := New(catalog.New(""), testConfigStore(t), "test")
	entered := make(chan struct{})
	release := make(chan struct{})
	srv.rescanHook = func() error {
		close(entered)
		<-release
		return nil
	}
	first := make(chan error, 1)
	go func() { first <- srv.RescanLibraries() }()
	<-entered

	// A concurrent manual refresh is refused, not queued.
	if err := srv.RescanLibraries(); !errors.Is(err, errRefreshBusy) {
		t.Fatalf("concurrent RescanLibraries = %v, want errRefreshBusy", err)
	}

	// The timed fire likewise skips instead of queueing:
	// it must return while the first pass still holds
	// the guard.
	skipped := make(chan struct{})
	go func() {
		srv.runAutoRefresh()
		close(skipped)
	}()
	select {
	case <-skipped:
	case <-time.After(3 * time.Second):
		t.Fatal("runAutoRefresh queued behind the running refresh, want an immediate skip")
	}

	close(release)
	if err := <-first; err != nil {
		t.Fatalf("first RescanLibraries = %v, want nil", err)
	}

	// The guard is free again afterwards.
	srv.rescanHook = func() error { return nil }
	if err := srv.RescanLibraries(); err != nil {
		t.Fatalf("RescanLibraries after the running pass finished = %v, want nil", err)
	}
}

// TestLibraryRefreshHandlerReportsBusy proves the
// manual endpoint respects the same guard: a POST
// /Library/Refresh during a running refresh answers
// 500 rather than starting a second scan.
func TestLibraryRefreshHandlerReportsBusy(t *testing.T) {
	srv := New(catalog.New(""), testConfigStore(t), "test")
	entered := make(chan struct{})
	release := make(chan struct{})
	srv.rescanHook = func() error {
		close(entered)
		<-release
		return nil
	}
	first := make(chan error, 1)
	go func() { first <- srv.RescanLibraries() }()
	<-entered

	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/Library/Refresh", nil))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("POST /Library/Refresh during a running refresh = %d, want 500", rec.Code)
	}

	close(release)
	if err := <-first; err != nil {
		t.Fatalf("first RescanLibraries = %v, want nil", err)
	}

	srv.rescanHook = func() error { return nil }
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/Library/Refresh", nil))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("POST /Library/Refresh with the guard free = %d, want 204", rec.Code)
	}
}
