package server

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Transcode scratch reaping (Phase 2bw).
//
// The fault (Nov 26): HLS scratch under the transcode root
// grew to 14 GB and filled the GoFin VM's 20 GB disk; user-state
// and error-report saves failed with "no space left" until
// the orphaned scratch was deleted by hand. The mechanism:
// a session's ffmpeg encodes the WHOLE title however much
// of it is watched, session dirs are keyed by item and
// reused across sessions, and the only cleanups were the
// startup sweep (SweepStaleTranscodeScratch — a dead
// process's leftovers) and the idle reaper (a session in
// THIS process's map, 15 minutes after its last touch).
// Scratch whose session had left the map — or that simply
// had to outlive its session's bookkeeping — had no
// guarantee at all.
//
// The guarantee now has two paths over one engine:
//
//   - Session end makes scratch ELIGIBLE: when an item's
//     HLS session reaches a terminal state, and when the
//     last playback session (stream or client-reported)
//     for an item ends, reapItemScratch evaluates the item.
//   - A periodic sweep (scratchSweepInterval) walks the
//     transcode ROOT — directories on disk, not the session
//     map — and evaluates every dir it finds, so orphan
//     dirs no session owns are covered too.
//
// The engine deletes only when every safety check passes:
//
//   - no encoder is running for the item (the HLS session's
//     state is terminal — starting/running blocks the reap
//     regardless of any timestamp);
//   - the item's HLS session has not been touched within
//     scratchGrace (a watching client fetches a segment
//     every few seconds of media, so its session stays
//     fresh; a finished encode being read is protected by
//     this, not by file writes, which have stopped);
//   - no file in the dir was written within scratchGrace
//     (an encoder writes constantly while it works —
//     activity is the safety signal, and this check speaks
//     for dirs whose session is gone entirely);
//   - no playback session for the item is live in either
//     registry (stream sessions within their 90-second
//     window, reported ones within theirs).
//
// scratchGrace (30 min) is deliberately twice the HLS idle
// reaper's 15 minutes: the sweep never makes a paused
// viewer worse off than the shipped contract already did,
// while still bounding a dead title's scratch to roughly
// grace + one sweep interval.
//
// Deletion itself is rename-then-remove: under hlsMu the
// session is evicted (and re-validated — a different
// session in the map than the one evaluated aborts the
// reap) and the dir is renamed to a tombstone name, which
// is atomic and instant however large the dir is. A new
// session created after that moment builds a fresh dir at
// the original path (its runner resets it), never under
// the tombstone; the tombstone is then removed outside the
// lock. A leftover tombstone (a crash between rename and
// remove) is cleaned by the next sweep on sight — it was
// fully vetted before it was renamed.

const (
	// scratchSweepInterval is how often the periodic
	// scratch sweep walks the transcode root.
	scratchSweepInterval = 10 * time.Minute
	// scratchGrace is the quiet window a scratch dir must
	// show — no writes, no session touches — before the
	// reaper may remove it.
	scratchGrace = 30 * time.Minute
	// scratchTombstoneMark appears in the name a scratch
	// dir is renamed to on its way to deletion.
	scratchTombstoneMark = ".reap-"
)

// scratchUsage walks a scratch dir and reports its total
// file bytes and the newest file modification time.
func scratchUsage(dir string) (bytes int64, newest time.Time, err error) {
	err = filepath.WalkDir(dir, func(_ string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		bytes += info.Size()
		if mt := info.ModTime(); mt.After(newest) {
			newest = mt
		}
		return nil
	})
	return bytes, newest, err
}

// humanBytes renders a byte count roughly, for the reaper's
// log line: exact under a kilobyte, one decimal above.
func humanBytes(n int64) string {
	switch {
	case n < 1<<10:
		return fmt.Sprintf("%d B", n)
	case n < 1<<20:
		return fmt.Sprintf("%.1f KB", float64(n)/(1<<10))
	case n < 1<<30:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	default:
		return fmt.Sprintf("%.1f GB", float64(n)/(1<<30))
	}
}

// itemPlaybackActive reports whether any playback session
// for the item is live: a stream session still inside its
// staleness window (or flagged live by a streaming
// handler), or a client-reported session inside its own.
// The check itself lives with the registries
// (itemWatchedByOther, sessions.go); here no session is
// set aside.
func (s *Server) itemPlaybackActive(itemID string, now time.Time) bool {
	return s.itemWatchedByOther(itemID, "", now)
}

// scratchSessionBlocks reports whether an HLS session keeps
// its scratch untouchable: an encoder is running (state
// starting or running — regardless of timestamps), or the
// session was touched within scratchGrace (a client is
// still fetching from it).
func scratchSessionBlocks(sess *hlsSession, now time.Time) bool {
	sess.mu.Lock()
	defer sess.mu.Unlock()
	if sess.state == hlsStarting || sess.state == hlsRunning {
		return true
	}
	return now.Sub(sess.lastAccess) < scratchGrace
}

// tombstoneScratchDir evicts the item's HLS session (when
// the map still holds the expected one) and renames its
// scratch dir to a tombstone name, atomically under hlsMu,
// so a session created after this moment can never have
// the renamed dir pulled from under it: it builds a fresh
// dir at the original path. expected is the session the
// caller evaluated (nil for an orphan dir); a different
// session in the map aborts the reap. The caller removes
// the tombstone outside the lock.
func (s *Server) tombstoneScratchDir(itemID string, expected *hlsSession, now time.Time) (string, bool) {
	dir := filepath.Join(s.transcodeRoot(), itemID)
	s.hlsMu.Lock()
	defer s.hlsMu.Unlock()
	if current := s.hlsSessions[itemID]; current != expected {
		return "", false
	} else if current != nil {
		if scratchSessionBlocks(current, now) {
			return "", false
		}
		delete(s.hlsSessions, itemID)
		current.mu.Lock()
		current.reaped = true
		current.mu.Unlock()
	}
	tombstone := dir + scratchTombstoneMark + strconv.FormatInt(now.UnixNano(), 10)
	if err := os.Rename(dir, tombstone); err != nil {
		return "", false
	}
	return tombstone, true
}

// removeTombstone measures and deletes a tombstoned
// scratch dir and writes the reaper's one quiet log line.
func (s *Server) removeTombstone(itemID, tombstone string) {
	bytes, _, err := scratchUsage(tombstone)
	if err != nil {
		bytes = 0
	}
	_ = os.RemoveAll(tombstone)
	log.Printf("gofin: reaped HLS scratch for %s (%s freed)", itemID, humanBytes(bytes))
}

// reapItemScratch evaluates one item's scratch dir against
// every safety check and removes it when all pass. It is
// the one engine behind the session-end hooks and the
// periodic sweep. Reports whether anything was removed.
func (s *Server) reapItemScratch(itemID string, now time.Time) bool {
	dir := filepath.Join(s.transcodeRoot(), itemID)
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		return false
	}
	_, newest, err := scratchUsage(dir)
	if err != nil {
		return false
	}
	if !newest.IsZero() && now.Sub(newest) < scratchGrace {
		return false // something wrote here recently
	}
	if s.itemPlaybackActive(itemID, now) {
		return false
	}
	s.hlsMu.Lock()
	expected := s.hlsSessions[itemID]
	s.hlsMu.Unlock()
	if expected != nil && scratchSessionBlocks(expected, now) {
		return false
	}
	tombstone, ok := s.tombstoneScratchDir(itemID, expected, now)
	if !ok {
		return false
	}
	s.removeTombstone(itemID, tombstone)
	return true
}

// sweepTranscodeScratch is the periodic guarantee: it walks
// the transcode root's directories — including orphans no
// session in this process owns — and puts each through the
// reap engine. Leftover tombstones (a crash between rename
// and remove) are deleted on sight: they were fully vetted
// before being renamed, and no session can own one.
func (s *Server) sweepTranscodeScratch() int {
	root := s.transcodeRoot()
	entries, err := os.ReadDir(root)
	if err != nil {
		return 0
	}
	now := time.Now()
	removed := 0
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		name := e.Name()
		if strings.Contains(name, scratchTombstoneMark) {
			itemID, _, _ := strings.Cut(name, scratchTombstoneMark)
			s.removeTombstone(itemID, filepath.Join(root, name))
			removed++
			continue
		}
		if s.reapItemScratch(name, now) {
			removed++
		}
	}
	return removed
}

// startScratchSweeper lazily starts the periodic scratch
// sweep, alongside the HLS session reaper: a per-Server
// goroutine ticking every scratchSweepInterval.
func (s *Server) startScratchSweeper() {
	s.scratchSweepOnce.Do(func() {
		go func() {
			ticker := time.NewTicker(scratchSweepInterval)
			defer ticker.Stop()
			for range ticker.C {
				s.sweepTranscodeScratch()
			}
		}()
	})
}
