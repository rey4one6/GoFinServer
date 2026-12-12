// Phase 2ch (WO 041): the server refreshes itself every
// 12 hours — the same full refresh the manual
// POST /Library/Refresh runs (rescan + TMDB
// metadata/artwork pass + thumbnail pass), on a timer,
// unattended. The standing order: the catalog
// should never sit stale for more than half a day.

package server

import (
	"errors"
	"log"
	"time"
)

// libraryRefreshInterval is how often the timed
// refresh fires. A var, not a const, so tests can
// shrink it; production keeps the ordered 12 hours.
var libraryRefreshInterval = 12 * time.Hour

// errRefreshBusy is returned by RescanLibraries when a
// full refresh is already in progress. The timed fire
// reads it as a skip; the manual handlers surface it
// as the error it is.
var errRefreshBusy = errors.New("library refresh already in progress")

// StartAutoRefresh starts the 12-hour refresh timer,
// exactly once per Server — the pending sweeper's
// lifecycle shape (a sync.Once around a ticker
// goroutine). main calls it once, after the startup
// scan; the first fire is one interval later, since
// startup has just scanned.
func (s *Server) StartAutoRefresh() {
	s.autoRefreshOnce.Do(func() {
		go func() {
			ticker := time.NewTicker(libraryRefreshInterval)
			defer ticker.Stop()
			for range ticker.C {
				s.runAutoRefresh()
			}
		}()
	})
}

// runAutoRefresh is one timed fire: the full refresh
// through the same guarded path the manual endpoint
// uses, with the outcome logged either way — the
// journal is where the cycle shows it is alive. A fire
// that finds a refresh already running skips and says
// so; it never queues behind the running pass.
func (s *Server) runAutoRefresh() {
	log.Printf("gofin: scheduled library refresh: starting (interval %s)", libraryRefreshInterval)
	err := s.RescanLibraries()
	switch {
	case errors.Is(err, errRefreshBusy):
		log.Printf("gofin: scheduled library refresh: skipped, a refresh is already in progress")
	case err != nil:
		log.Printf("gofin: scheduled library refresh: failed: %v", err)
	default:
		log.Printf("gofin: scheduled library refresh: complete")
	}
}
