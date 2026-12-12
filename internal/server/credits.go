package server

// Phase 2df: measured credits points (WO 072).
//
// The TV app's Next Episode countdown used to key off the
// video's end alone — the file's last frame. On Medici
// S03E01 that is 98 seconds after the credits start
// rolling (measured Dec 4, 2026: story at 48:50, credits
// by 49:18, file ends 50:43), so the card stood long
// after the credits were over. The word: "Do it
// the Plex way" — the server measures each episode's
// tail once, stores the credits point on the item, and
// the app fires the countdown there, falling back to the
// file end when there is no data.
//
// The measurement is ffmpeg's blackdetect over the tail
// window, in the shape proved by hand on the
// Medici file before this pass existed: credits are the
// final run of black-dominant frames (white text on
// black keeps a frame ≥90% dark) that reaches the file's
// end, tolerating short gaps where a text card brightens
// past the threshold. A bright post-credits scene breaks
// the run and the item honestly reports no credits point
// — the countdown then belongs to the file end, as
// before.
//
// House rules, mirroring the thumbnail pass (Phase 2an):
//   - Measurements persist server-side (credits.json in
//     the catalog's directory), keyed by item ID and the
//     file's identity tag, so a rescan re-attaches them
//     without re-measuring and a replaced file re-measures.
//   - The pass never fails its caller: one bad file costs
//     one Failed count. No ffmpeg makes it a quiet no-op.
//   - The rescan wrapper drains the backlog a slice at a
//     time (creditsPerRefresh) so a refresh never stalls
//     on analysis; the maintenance route can run it
//     whole, or for one series.

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"sync"
	"time"

	"gofin/internal/model"
)

// CreditsStats is the outcome of one credits pass, and
// the JSON answer of POST /Library/Credits.
type CreditsStats struct {
	Considered int `json:"Considered"` // episodes looked at
	Measured   int `json:"Measured"`   // tails analysed this pass
	Found      int `json:"Found"`      // analyses that found a credits point
	Reused     int `json:"Reused"`     // stored measurements re-attached
	Skipped    int `json:"Skipped"`    // over the limit, or unmeasurable shape
	Failed     int `json:"Failed"`     // analysis attempted and failed
}

// creditsPerRefresh bounds the rescan-time wrapper: at
// ~10–20 s a tail, twenty episodes add a few background
// minutes to a refresh at worst, and a 184-episode
// backlog drains inside a week of scheduled refreshes.
// The maintenance route runs unbounded (or per-series)
// when a human wants it sooner.
const creditsPerRefresh = 20

// creditsRecord is one stored measurement: the file
// identity it belongs to and the credits point it found
// (0 = measured, no credits point).
type creditsRecord struct {
	Tag        string `json:"Tag"`
	StartTicks int64  `json:"StartTicks"`
}

var (
	creditsMu    sync.Mutex
	creditsCache map[string]creditsRecord
)

// creditsFilePath is the measurement store's home: the
// catalog's own directory, beside catalog.json.
func (s *Server) creditsFilePath() string {
	return filepath.Join(s.Store.Dir(), "credits.json")
}

func (s *Server) loadCreditsCache() map[string]creditsRecord {
	creditsMu.Lock()
	defer creditsMu.Unlock()
	if creditsCache != nil {
		return creditsCache
	}
	creditsCache = map[string]creditsRecord{}
	if data, err := os.ReadFile(s.creditsFilePath()); err == nil {
		_ = json.Unmarshal(data, &creditsCache)
	}
	return creditsCache
}

func (s *Server) saveCreditsCache() {
	creditsMu.Lock()
	defer creditsMu.Unlock()
	if data, err := json.Marshal(creditsCache); err == nil {
		_ = os.WriteFile(s.creditsFilePath(), data, 0o644)
	}
}

// GenerateCredits runs one pass over the catalog's
// episodes: attach every stored measurement whose file
// identity still matches, and measure the tails that are
// missing (up to limit analyses when limit > 0; a
// seriesID, when given, scopes the pass to one series).
// It returns the pass's statistics and never an error.
func (s *Server) GenerateCredits(limit int, seriesID string) CreditsStats {
	var stats CreditsStats
	ffmpeg, ok := s.resolveFFmpeg()
	if !ok {
		return stats
	}
	cache := s.loadCreditsCache()
	changed, cacheChanged := false, false
	analysed := 0
	eps := make([]*model.Item, 0)
	for _, it := range s.Store.All() {
		if it == nil || it.Type != model.KindEpisode {
			continue
		}
		if seriesID != "" && it.SeriesID != seriesID {
			continue
		}
		eps = append(eps, it)
	}
	// Deterministic order — series, season, episode — so
	// a limited pass lands whole series at a time.
	sort.Slice(eps, func(i, j int) bool {
		a, b := eps[i], eps[j]
		if a.SeriesName != b.SeriesName {
			return a.SeriesName < b.SeriesName
		}
		ai, aj := 0, 0
		if a.ParentIndexNumber != nil {
			ai = *a.ParentIndexNumber
		}
		if b.ParentIndexNumber != nil {
			aj = *b.ParentIndexNumber
		}
		if ai != aj {
			return ai < aj
		}
		bi, bj := 0, 0
		if a.IndexNumber != nil {
			bi = *a.IndexNumber
		}
		if b.IndexNumber != nil {
			bj = *b.IndexNumber
		}
		return bi < bj
	})
	for _, it := range eps {
		stats.Considered++
		if it.Path == "" {
			stats.Skipped++
			continue
		}
		info, err := os.Stat(it.Path)
		if err != nil {
			stats.Skipped++
			continue
		}
		tag := model.NewImageTag(it.Path, info.Size(), info.ModTime())
		if rec, hit := cache[it.ID]; hit && rec.Tag == tag {
			if it.CreditsStartTicks != rec.StartTicks {
				it.CreditsStartTicks = rec.StartTicks
				changed = true
			}
			stats.Reused++
			continue
		}
		if limit > 0 && analysed >= limit {
			stats.Skipped++
			continue
		}
		analysed++
		start, err := measureCreditsStart(ffmpeg, it)
		if err != nil {
			stats.Failed++
			continue
		}
		stats.Measured++
		if start > 0 {
			stats.Found++
		}
		cache[it.ID] = creditsRecord{Tag: tag, StartTicks: start}
		cacheChanged = true
		if it.CreditsStartTicks != start {
			it.CreditsStartTicks = start
			changed = true
		}
	}
	if cacheChanged {
		s.saveCreditsCache()
	}
	if changed {
		_ = s.Store.Save()
	}
	return stats
}

// generateCreditsPass is the rescan-time wrapper: a
// bounded slice of the backlog per refresh, one summary
// line when it measured anything.
func (s *Server) generateCreditsPass() {
	stats := s.GenerateCredits(creditsPerRefresh, "")
	if stats.Measured > 0 || stats.Failed > 0 {
		log.Printf("credits: %d measured (%d with a credits point), %d reused, %d failed (of %d episodes)",
			stats.Measured, stats.Found, stats.Reused, stats.Failed, stats.Considered)
	}
}

// handleLibraryCredits runs the credits pass on demand
// (POST /Library/Credits?limit=N&series=<seriesId>),
// answering the pass's statistics as JSON — the
// maintenance trigger, mirroring /Library/Thumbnails.
func (s *Server) handleLibraryCredits(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	writeJSON(w, http.StatusOK, s.GenerateCredits(limit, r.URL.Query().Get("series")))
}

var blackSegRe = regexp.MustCompile(`black_start:([0-9.]+) black_end:([0-9.]+)`)

// measureCreditsStart analyses one episode's tail and
// returns its credits point in ticks (0 = none found).
// The analysis window is the last 240 s of the file (a
// longer credits run re-opens the window once at 480 s):
// credits are the final run of black-dominant segments
// reaching the file's end, gaps of up to 4 s between
// segments forgiven (text cards), the run's span at
// least 12 s, its start no earlier than 45% of the
// runtime (a dark finale is not a credits roll).
func measureCreditsStart(ffmpeg string, it *model.Item) (int64, error) {
	runtime := model.DurationFromTicks(it.RunTimeTicks)
	if runtime < 90*time.Second {
		return 0, nil
	}
	windows := []time.Duration{240 * time.Second, 480 * time.Second}
	for i, window := range windows {
		if window > runtime {
			window = runtime
		}
		segs, err := blackSegments(ffmpeg, it.Path, runtime-window, window)
		if err != nil {
			return 0, err
		}
		start, found := creditsRunStart(segs, runtime)
		if !found {
			return 0, nil
		}
		if start <= runtime-window+8*time.Second && window < runtime && i+1 < len(windows) {
			// The run runs off the window's near edge:
			// the credits may start earlier still. One
			// wider look decides.
			continue
		}
		if start < runtime*45/100 {
			return 0, nil
		}
		return model.TicksFromDuration(start), nil
	}
	return 0, nil
}

// blackSegments runs blackdetect over one window of the
// file and returns its black segments in absolute file
// time. pic_th 0.90 is the credits shape: a frame counts
// as black when at least 90% of its pixels are dark, so
// white text on black stays black while any real picture
// breaks the run.
func blackSegments(ffmpeg, path string, from, window time.Duration) ([][2]time.Duration, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 180*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, ffmpeg,
		"-nostdin", "-v", "info",
		"-ss", strconv.FormatFloat(from.Seconds(), 'f', 3, 64),
		"-i", path,
		"-vf", "blackdetect=d=1.5:pix_th=0.15:pic_th=0.90",
		"-an", "-f", "null", "-")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("ffmpeg blackdetect %s: %w", path, err)
	}
	var segs [][2]time.Duration
	for _, m := range blackSegRe.FindAllStringSubmatch(string(out), -1) {
		s, _ := strconv.ParseFloat(m[1], 64)
		e, _ := strconv.ParseFloat(m[2], 64)
		segs = append(segs, [2]time.Duration{
			from + time.Duration(s*float64(time.Second)),
			from + time.Duration(e*float64(time.Second)),
		})
	}
	return segs, nil
}

// creditsRunStart finds the credits point in a file's
// black segments: the start of the final run — the last
// segment must reach (within 2.5 s of) the file's end,
// and walking backwards, segments join the run while
// the gap between them stays under 4 s. The run must
// span at least 12 s to be a credits roll and not a
// closing fade.
func creditsRunStart(segs [][2]time.Duration, runtime time.Duration) (time.Duration, bool) {
	if len(segs) == 0 {
		return 0, false
	}
	last := segs[len(segs)-1]
	if runtime-last[1] > 2500*time.Millisecond {
		return 0, false
	}
	start := last[0]
	for i := len(segs) - 2; i >= 0; i-- {
		if start-segs[i][1] > 4*time.Second {
			break
		}
		start = segs[i][0]
	}
	if runtime-start < 12*time.Second {
		return 0, false
	}
	return start, true
}
