package server

import (
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"gofin/internal/model"
)

// Pending deletions (Phase 2ce, WO 033): the thumbs get
// teeth. A thumbs down (Likes=false, Phase 2aj) on a
// movie, series or episode:
//
//   - unmonitors the title in its arr (Sonarr for TV,
//     Radarr for movies) right away, so nothing
//     re-downloads it; and
//   - records a pending deletion here, due one week
//     later — the grace is deliberate: "just in case
//     someone changes their mind — they have time"
//     (as specified).
//
// Changing or clearing the thumb inside the week cancels
// the record and restores the monitored flag the thumb
// found. When the week runs out, an hourly sweep deletes
// the title with its files through the arr — but only
// while Settings.PendingDeleteArmed is on. The phase
// ships DISARMED: marking and cancelling are live, the
// sweep's deletes wait for the switch.
//
// Failure honesty: every arr call here is best-effort
// and logged. A failed unmonitor leaves the record
// standing with Matched=false (the sweep never deletes
// an unmatched record — it has nothing it can name), and
// no failure ever reaches the thumbs write itself: the
// thumb is the user's fact and saves exactly as it did
// before this phase.

// pendingDeleteGrace is the deliberate week between a
// thumbs down and the deletion it schedules.
const pendingDeleteGrace = 7 * 24 * time.Hour

// pendingSweepInterval is how often the expiry sweep
// runs. Expiry is by timestamp (DeleteAfter), not by
// tick count, so the interval only bounds how late past
// the week a delete lands.
const pendingSweepInterval = time.Hour

// pendingDeleteFileVersion is the on-disk format
// version of the pending-deletions file.
const pendingDeleteFileVersion = 1

// PendingDeletion is one scheduled deletion: the item
// thumbed down, the arr unit it maps to, the monitored
// state the thumb found (restored on a cancel), and the
// week's bounds. ArrId is the Sonarr series id or Radarr
// movie id; for an episode it is the series id, with
// EpisodeId and EpisodeFileId naming the episode unit.
// Matched is true only when the arr entry was found AND
// unmonitored — the sweep deletes matched records only.
type PendingDeletion struct {
	ItemId         string    `json:"ItemId"`
	Title          string    `json:"Title"`
	Kind           string    `json:"Kind"`   // "movie" | "series" | "episode"
	ArrApp         string    `json:"ArrApp"` // "sonarr" | "radarr"
	ArrId          int       `json:"ArrId"`
	EpisodeId      int       `json:"EpisodeId,omitempty"`
	EpisodeFileId  int       `json:"EpisodeFileId,omitempty"`
	PriorMonitored bool      `json:"PriorMonitored"`
	MarkedAt       time.Time `json:"MarkedAt"`
	DeleteAfter    time.Time `json:"DeleteAfter"`
	Matched        bool      `json:"Matched"`
}

// pendingDeleteDoc is the on-disk document.
type pendingDeleteDoc struct {
	Version int               `json:"Version"`
	Records []PendingDeletion `json:"Records"`
}

// LoadPendingDeletions reads the file named by
// s.PendingDeleteFile into the in-memory store and
// starts the expiry sweep. main calls it once, right
// after New and setting the field (the LoadUserState
// pattern). An empty path or a missing file is a clean
// first run. A file that does not parse is moved aside
// and logged; the server starts clean either way — this
// never fails.
func (s *Server) LoadPendingDeletions() {
	path := s.PendingDeleteFile
	if path == "" {
		return
	}
	s.pendingMu.Lock()
	if s.pendingLoaded {
		s.pendingMu.Unlock()
		return
	}
	s.pendingLoaded = true
	s.pendingMu.Unlock()

	data, err := os.ReadFile(path)
	if err != nil {
		if !os.IsNotExist(err) {
			log.Printf("pending deletions: could not read %s: %v (starting clean)", path, err)
		}
		return
	}
	var doc pendingDeleteDoc
	if err := json.Unmarshal(data, &doc); err != nil {
		aside := path + ".corrupt-" + time.Now().Format("20060102-150405")
		if rerr := os.Rename(path, aside); rerr != nil {
			log.Printf("pending deletions: %s does not parse (%v) and could not be moved aside (%v); starting clean, the file will be overwritten on first save", path, err, rerr)
		} else {
			log.Printf("pending deletions: %s does not parse (%v); moved aside to %s, starting clean", path, err, aside)
		}
		return
	}
	s.pendingMu.Lock()
	s.pending = doc.Records
	s.pendingMu.Unlock()
	if len(doc.Records) > 0 {
		log.Printf("pending deletions: loaded %d records from %s", len(doc.Records), path)
	}
	s.startPendingSweeper()
}

// savePendingLocked writes the pending file atomically
// (temp file in the same directory + rename, the
// settings store's shape). A failed write is logged; the
// in-memory list stands regardless. Called with
// pendingMu held.
func (s *Server) savePendingLocked() {
	path := s.PendingDeleteFile
	if path == "" {
		return
	}
	doc := pendingDeleteDoc{Version: pendingDeleteFileVersion, Records: s.pending}
	data, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		log.Printf("pending deletions: could not encode records for %s: %v", path, err)
		return
	}
	data = append(data, '\n')
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		log.Printf("pending deletions: could not create dir %s: %v", dir, err)
		return
	}
	tmp, err := os.CreateTemp(dir, ".pending-deletions-*.tmp")
	if err != nil {
		log.Printf("pending deletions: could not create temp file in %s: %v", dir, err)
		return
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName) // no-op after a successful rename
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		log.Printf("pending deletions: could not write %s: %v", tmpName, err)
		return
	}
	if err := tmp.Close(); err != nil {
		log.Printf("pending deletions: could not write %s: %v", tmpName, err)
		return
	}
	if err := os.Rename(tmpName, path); err != nil {
		log.Printf("pending deletions: could not save %s: %v", path, err)
	}
}

// pendingSnapshot returns a copy of the current records.
func (s *Server) pendingSnapshot() []PendingDeletion {
	s.pendingMu.Lock()
	defer s.pendingMu.Unlock()
	out := make([]PendingDeletion, len(s.pending))
	copy(out, s.pending)
	return out
}

// pendingFor returns the record standing for an item.
func (s *Server) pendingFor(itemID string) (PendingDeletion, bool) {
	s.pendingMu.Lock()
	defer s.pendingMu.Unlock()
	for _, rec := range s.pending {
		if rec.ItemId == itemID {
			return rec, true
		}
	}
	return PendingDeletion{}, false
}

// addPending appends a record and persists it. A record
// already standing for the item is kept as-is — a repeat
// mark never extends the week.
func (s *Server) addPending(rec PendingDeletion) {
	s.pendingMu.Lock()
	defer s.pendingMu.Unlock()
	for _, cur := range s.pending {
		if cur.ItemId == rec.ItemId {
			return
		}
	}
	s.pending = append(s.pending, rec)
	s.savePendingLocked()
}

// takePending removes an item's record (persisting the
// removal) and returns it.
func (s *Server) takePending(itemID string) (PendingDeletion, bool) {
	s.pendingMu.Lock()
	defer s.pendingMu.Unlock()
	for i, rec := range s.pending {
		if rec.ItemId == itemID {
			s.pending = append(s.pending[:i], s.pending[i+1:]...)
			s.savePendingLocked()
			return rec, true
		}
	}
	return PendingDeletion{}, false
}

// --- the thumbs hook ---

// likesTransition is the Phase 2ce hook on the thumbs
// write (setLikes calls it with the before/after values,
// off the user-data lock): a transition TO thumbs down
// marks a pending deletion; a transition AWAY (thumbs up
// or cleared) cancels one. False-to-false saves are not
// transitions — the week is never re-marked or extended.
func (s *Server) likesTransition(itemID string, prev, next *bool) {
	wasFalse := prev != nil && !*prev
	isFalse := next != nil && !*next
	switch {
	case isFalse && !wasFalse:
		s.markPendingDeletion(itemID)
	case !isFalse && wasFalse:
		s.cancelPendingDeletion(itemID)
	}
}

// arrFor returns the configured client for one arr app
// ("sonarr" | "radarr") from the current settings.
func (s *Server) arrFor(app string) *arrClient {
	settings := s.settings()
	switch app {
	case "sonarr":
		return newArrClient(settings.SonarrURL, settings.SonarrAPIKey)
	case "radarr":
		return newArrClient(settings.RadarrURL, settings.RadarrAPIKey)
	}
	return nil
}

// providerID reads one numeric provider id ("Tmdb",
// "Tvdb") off an item; 0 when absent or unparseable, in
// which case matching falls back to the path.
func providerID(it *model.Item, key string) int {
	v, err := strconv.Atoi(strings.TrimSpace(it.ProviderIds[key]))
	if err != nil {
		return 0
	}
	return v
}

// markPendingDeletion resolves a thumbed-down item to
// its arr unit, unmonitors the unit, and records the
// pending deletion. Only movies, series and episodes map
// to arr units; other kinds carry no record. When the
// item's arr app is not linked the feature is inert for
// it — no record, the thumb stands alone, exactly as
// before this phase. Every failure is logged; none is
// returned.
func (s *Server) markPendingDeletion(itemID string) {
	it, ok := s.Store.Get(itemID)
	if !ok {
		return
	}
	var kind, app string
	switch it.Type {
	case model.KindMovie:
		kind, app = "movie", "radarr"
	case model.KindSeries:
		kind, app = "series", "sonarr"
	case model.KindEpisode:
		kind, app = "episode", "sonarr"
	default:
		return
	}
	client := s.arrFor(app)
	if !client.configured() {
		return
	}
	now := time.Now()
	rec := PendingDeletion{
		ItemId: itemID, Title: it.Name, Kind: kind, ArrApp: app,
		MarkedAt: now, DeleteAfter: now.Add(pendingDeleteGrace),
	}
	switch kind {
	case "movie":
		s.resolveMovieTarget(client, it, &rec)
	case "series":
		s.resolveSeriesTarget(client, it, &rec)
	case "episode":
		s.resolveEpisodeTarget(client, it, &rec)
	}
	s.addPending(rec)
	s.startPendingSweeper()
	if rec.Matched {
		log.Printf("gofin: thumbs down on %s (%s): unmonitored in %s, deletion due %s", rec.Title, rec.ItemId, rec.ArrApp, rec.DeleteAfter.Format(time.RFC3339))
	} else {
		log.Printf("gofin: thumbs down on %s (%s): no %s entry unmonitored (unmatched), deletion recorded unmatched, due %s", rec.Title, rec.ItemId, rec.ArrApp, rec.DeleteAfter.Format(time.RFC3339))
	}
}

// resolveMovieTarget finds a movie's Radarr entry and
// unmonitors it, filling the record's arr fields.
func (s *Server) resolveMovieTarget(client *arrClient, it *model.Item, rec *PendingDeletion) {
	movie, found, err := client.radarrFindMovie(providerID(it, "Tmdb"), it.Path)
	if err != nil {
		log.Printf("gofin: pending deletion for %s: Radarr lookup failed: %v", it.ID, err)
		return
	}
	if !found {
		return
	}
	rec.ArrId = movie.ID
	rec.PriorMonitored = movie.Monitored
	if err := client.radarrSetMovieMonitored(movie.ID, false); err != nil {
		log.Printf("gofin: pending deletion for %s: Radarr unmonitor of %d failed: %v", it.ID, movie.ID, err)
		return
	}
	rec.Matched = true
}

// resolveSeriesTarget finds a series' Sonarr entry and
// unmonitors it, filling the record's arr fields.
func (s *Server) resolveSeriesTarget(client *arrClient, it *model.Item, rec *PendingDeletion) {
	series, found, err := client.sonarrFindSeries(providerID(it, "Tvdb"), it.Path)
	if err != nil {
		log.Printf("gofin: pending deletion for %s: Sonarr lookup failed: %v", it.ID, err)
		return
	}
	if !found {
		return
	}
	rec.ArrId = series.ID
	rec.PriorMonitored = series.Monitored
	if err := client.sonarrSetSeriesMonitored(series.ID, false); err != nil {
		log.Printf("gofin: pending deletion for %s: Sonarr unmonitor of %d failed: %v", it.ID, series.ID, err)
		return
	}
	rec.Matched = true
}

// resolveEpisodeTarget finds an episode's Sonarr unit —
// its series first (by the series item's TvdbId or path),
// then the episode by season and episode number — and
// unmonitors the EPISODE only: the series and its other
// episodes keep their state.
func (s *Server) resolveEpisodeTarget(client *arrClient, it *model.Item, rec *PendingDeletion) {
	seriesItem, ok := s.Store.Get(it.SeriesID)
	if !ok {
		log.Printf("gofin: pending deletion for %s: series %s not in the catalog", it.ID, it.SeriesID)
		return
	}
	series, found, err := client.sonarrFindSeries(providerID(seriesItem, "Tvdb"), seriesItem.Path)
	if err != nil {
		log.Printf("gofin: pending deletion for %s: Sonarr lookup failed: %v", it.ID, err)
		return
	}
	if !found {
		return
	}
	rec.ArrId = series.ID
	if it.ParentIndexNumber == nil || it.IndexNumber == nil {
		return
	}
	ep, found, err := client.sonarrFindEpisode(series.ID, *it.ParentIndexNumber, *it.IndexNumber)
	if err != nil {
		log.Printf("gofin: pending deletion for %s: Sonarr episode lookup failed: %v", it.ID, err)
		return
	}
	if !found {
		return
	}
	rec.EpisodeId = ep.ID
	rec.EpisodeFileId = ep.EpisodeFileID
	rec.PriorMonitored = ep.Monitored
	if err := client.sonarrSetEpisodeMonitored(ep.ID, false); err != nil {
		log.Printf("gofin: pending deletion for %s: Sonarr unmonitor of episode %d failed: %v", it.ID, ep.ID, err)
		return
	}
	rec.Matched = true
}

// cancelPendingDeletion settles a record whose thumb was
// changed or cleared inside the week: the record goes,
// and the monitored flag the thumb found goes back.
func (s *Server) cancelPendingDeletion(itemID string) {
	rec, ok := s.takePending(itemID)
	if !ok {
		return
	}
	s.restorePendingMonitored(rec)
	log.Printf("gofin: thumbs changed on %s (%s): pending deletion cancelled", rec.Title, rec.ItemId)
}

// restorePendingMonitored puts back the monitored state
// a record captured, in the record's own arr. Only a
// matched record ever changed anything, so only a
// matched record is restored. Failures are logged only.
func (s *Server) restorePendingMonitored(rec PendingDeletion) {
	if !rec.Matched || rec.ArrId == 0 {
		return
	}
	client := s.arrFor(rec.ArrApp)
	if !client.configured() {
		log.Printf("gofin: pending deletion for %s: %s no longer linked, cannot restore monitored state", rec.ItemId, rec.ArrApp)
		return
	}
	var err error
	switch rec.Kind {
	case "movie":
		err = client.radarrSetMovieMonitored(rec.ArrId, rec.PriorMonitored)
	case "series":
		err = client.sonarrSetSeriesMonitored(rec.ArrId, rec.PriorMonitored)
	case "episode":
		if rec.EpisodeId > 0 {
			err = client.sonarrSetEpisodeMonitored(rec.EpisodeId, rec.PriorMonitored)
		}
	}
	if err != nil {
		log.Printf("gofin: pending deletion for %s: restoring monitored=%v in %s failed: %v", rec.ItemId, rec.PriorMonitored, rec.ArrApp, err)
	}
}

// --- the sweep ---

// startPendingSweeper lazily starts the expiry sweep: a
// per-Server goroutine ticking every
// pendingSweepInterval (the scratch sweeper's shape).
func (s *Server) startPendingSweeper() {
	s.pendingSweepOnce.Do(func() {
		go func() {
			ticker := time.NewTicker(pendingSweepInterval)
			defer ticker.Stop()
			for range ticker.C {
				s.sweepPendingDeletions(time.Now())
			}
		}()
	})
}

// sweepPendingDeletions settles every record whose grace
// week has run out by now:
//
//   - the item is no longer thumbed down (the thumb
//     vanished by some path other than the cancel hook)
//     → cancel instead: restore + drop the record;
//   - the record is matched → delete the title with its
//     files through its arr, then drop the record (a
//     failed delete keeps the record for the next sweep);
//   - the record is unmatched → it stands: there is no
//     arr entry this mechanism can name, and it is
//     reported as unmatchable rather than retried against
//     nothing.
//
// While Settings.PendingDeleteArmed is off the sweep
// does nothing at all — no deletes, no cancels-by-expiry;
// records simply wait. That is deliberate: the phase
// ships disarmed.
func (s *Server) sweepPendingDeletions(now time.Time) {
	if !s.settings().PendingDeleteArmed {
		return
	}
	for _, rec := range s.pendingSnapshot() {
		if now.Before(rec.DeleteAfter) {
			continue
		}
		likes := s.userDataFor(rec.ItemId).Likes
		if likes == nil || *likes {
			if _, ok := s.takePending(rec.ItemId); ok {
				s.restorePendingMonitored(rec)
				log.Printf("gofin: pending deletion for %s (%s) expired with the thumb gone: cancelled", rec.Title, rec.ItemId)
			}
			continue
		}
		if !rec.Matched {
			continue
		}
		if _, ok := s.pendingFor(rec.ItemId); !ok {
			continue // cancelled while this sweep worked
		}
		if err := s.deletePendingTarget(rec); err != nil {
			log.Printf("gofin: pending deletion for %s (%s): delete in %s failed, record kept: %v", rec.Title, rec.ItemId, rec.ArrApp, err)
			continue
		}
		s.takePending(rec.ItemId)
		log.Printf("gofin: pending deletion for %s (%s): deleted with its files in %s", rec.Title, rec.ItemId, rec.ArrApp)
	}
}

// deletePendingTarget runs a matched record's delete in
// its arr: the movie or series entry with its files, or
// the episode's file alone. An episode that never had a
// file has nothing on disk to delete — that is a
// completed delete, not an error.
func (s *Server) deletePendingTarget(rec PendingDeletion) error {
	client := s.arrFor(rec.ArrApp)
	if !client.configured() {
		return errArrUnconfigured
	}
	switch rec.Kind {
	case "movie":
		return client.radarrDeleteMovie(rec.ArrId)
	case "series":
		return client.sonarrDeleteSeries(rec.ArrId)
	case "episode":
		if rec.EpisodeFileId == 0 {
			return nil
		}
		return client.sonarrDeleteEpisodeFile(rec.EpisodeFileId)
	}
	return nil
}

var errArrUnconfigured = errors.New("arr app not configured")

// handlePendingDeletions serves GET
// /System/PendingDeletions: the standing records as
// JSON, gated like the other authenticated /System
// routes (see requireSyncToken).
func (s *Server) handlePendingDeletions(w http.ResponseWriter, r *http.Request) {
	if !s.requireSyncToken(w, r) {
		return
	}
	recs := s.pendingSnapshot()
	if recs == nil {
		recs = []PendingDeletion{}
	}
	writeJSON(w, http.StatusOK, recs)
}
