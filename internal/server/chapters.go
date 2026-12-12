package server

import (
	"context"
	"encoding/json"
	"log"
	"math"
	"os"
	"os/exec"
	"sort"
	"strconv"
	"sync"
	"time"

	"gofin/internal/model"
)

// Phase 2ci — chapters on the item DTO (WO 044's Skip Intro).
//
// A chapter mark is stream truth, like the stream list
// PlaybackInfo materializes: it lives in the media file, not
// in anything a scan can know cheaply, so it is probed on
// demand — the first item GET that serves an item probes its
// file with ffprobe -show_chapters, and the answer is cached
// in memory keyed by file path + modtime. A replaced file
// (new modtime) re-probes; a failed probe or a file with no
// chapters yields an empty list, cached the same way, and
// never an error to the client — a client that finds no
// chapters simply offers no Skip Intro, which is the honest
// answer for such a file (half the house library has none).
//
// The wire shape is Jellyfin's: Chapters on the item DTO, an
// array of ChapterInfo carrying StartPositionTicks — the
// field the TV app reads (dto.Chapters[].StartPositionTicks),
// defensively, so an absent field and an empty list mean the
// same thing to it.

var (
	chapterFFprobeOnce sync.Once
	chapterFFprobePath string
)

// chapterFFprobe resolves ffprobe once, the scan package's
// shape (scan.FFProbeAvailable): chapter probing is
// best-effort, and a server without ffprobe serves items
// exactly as before, minus chapters.
func chapterFFprobe() string {
	chapterFFprobeOnce.Do(func() {
		if p, err := exec.LookPath("ffprobe"); err == nil {
			chapterFFprobePath = p
		}
	})
	return chapterFFprobePath
}

// chapterCacheEntry is one probed file's answer: the
// chapters found (nil for none / unprobed-able) and the file
// modtime they were read from.
type chapterCacheEntry struct {
	modTime  time.Time
	chapters []model.Chapter
}

// probeChapters runs ffprobe -show_chapters on one file and
// returns its chapter marks, sorted by start. Errors are
// swallowed whole: no chapters is a complete answer.
func probeChapters(path string) []model.Chapter {
	ffprobe := chapterFFprobe()
	if ffprobe == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, ffprobe,
		"-v", "quiet", "-print_format", "json",
		"-show_chapters", path)
	out, err := cmd.Output()
	if err != nil {
		return nil
	}
	var parsed struct {
		Chapters []struct {
			StartTime string `json:"start_time"`
			Tags      struct {
				Title string `json:"title"`
			} `json:"tags"`
		} `json:"chapters"`
	}
	if err := json.Unmarshal(out, &parsed); err != nil {
		return nil
	}
	var chapters []model.Chapter
	for _, ch := range parsed.Chapters {
		secs, err := strconv.ParseFloat(ch.StartTime, 64)
		if err != nil || secs < 0 {
			continue
		}
		chapters = append(chapters, model.Chapter{
			StartPositionTicks: int64(math.Round(secs * 10_000_000)),
			Name:               ch.Tags.Title,
		})
	}
	return chapters
}

// playableFilePath returns the item's playable local file:
// the first File-protocol media source's path, falling back
// to the item's own path for video items that carry one.
// Anything else (folders, series, seasons) has no file to
// probe and answers "".
func playableFilePath(it *model.Item) string {
	for _, src := range it.MediaSources {
		if src.Protocol == "File" && src.Path != "" {
			return src.Path
		}
	}
	if it.MediaType == "Video" {
		return it.Path
	}
	return ""
}

// chaptersFor returns the item's chapter marks, probing its
// file on first sight and serving the cached answer while
// the file's modtime stands. The result is sorted by start
// position. No playable file, an unreadable file, a failed
// probe and a chapterless file all answer nil.
func (s *Server) chaptersFor(it *model.Item) []model.Chapter {
	path := playableFilePath(it)
	if path == "" {
		return nil
	}
	fi, err := os.Stat(path)
	if err != nil {
		return nil
	}
	modTime := fi.ModTime()
	s.chapterMu.Lock()
	if ent, ok := s.chapterCache[path]; ok && ent.modTime.Equal(modTime) {
		chapters := ent.chapters
		s.chapterMu.Unlock()
		return chapters
	}
	s.chapterMu.Unlock()

	probe := probeChapters
	if s.chapterProbeHook != nil {
		probe = s.chapterProbeHook
	}
	chapters := probe(path)
	sort.Slice(chapters, func(i, j int) bool {
		return chapters[i].StartPositionTicks < chapters[j].StartPositionTicks
	})

	s.chapterMu.Lock()
	if s.chapterCache == nil {
		s.chapterCache = make(map[string]chapterCacheEntry)
	}
	s.chapterCache[path] = chapterCacheEntry{modTime: modTime, chapters: chapters}
	s.chapterMu.Unlock()
	return chapters
}

// warmChaptersPass refills the on-demand probe caches
// for every item in the catalog (Phase 2di). TWO caches
// sit behind itemServed, both in memory, both keyed by
// file path + modtime: chapters (this file) and tech
// facts (the techfacts package) — each first serve of a
// file pays an ffprobe over the wire (~150–300 ms a
// file on this house's NFS). Every restart cold-started
// both, and a client that walks many items at once —
// the iPhone face's home, one children call per season
// across every series — stood blank for ~23 s waiting
// on probes (the blank-home report, Dec 5, 2026;
// the first cut of this pass warmed chapters alone and
// the walk still paid the tech-facts probe per item).
// The pass runs the full itemServed chain per item in
// the background at the tail of every rescan, startup
// included: doors open first, requests that land
// mid-warm pay only for files not yet probed, and the
// caches' own mutexes keep the race harmless. A second
// pass that finds one already running skips.
func (s *Server) warmChaptersPass() {
	if !s.chapterWarmMu.TryLock() {
		return
	}
	defer s.chapterWarmMu.Unlock()
	warmed := 0
	for _, it := range s.Store.All() {
		s.itemServed(it)
		warmed++
	}
	log.Printf("gofin: serve caches warm (%d items)", warmed)
}

// itemWithChapters returns the item to serve: the item
// itself when it has no chapters (the common case — no copy
// is made), else a copy carrying the probed chapters. The
// stored item is never mutated: chapters live on DTO copies
// only.
func (s *Server) itemWithChapters(it *model.Item) *model.Item {
	chapters := s.chaptersFor(it)
	if len(chapters) == 0 {
		return it
	}
	out := *it
	out.Chapters = chapters
	return &out
}
