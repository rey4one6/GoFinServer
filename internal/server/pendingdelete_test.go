package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"gofin/internal/auth"
	"gofin/internal/catalog"
	"gofin/internal/config"
	"gofin/internal/model"
)

// Phase 2ce (WO 033): thumbs down → unmonitor + pending
// deletion on a week's grace. The arrs are fakes: one
// httptest server speaking enough Sonarr + Radarr v3 to
// hold entries, flip monitored flags, and record the
// deletes it is asked for.

// --- the fake arrs ---

// fakeArr holds Sonarr and Radarr state behind one HTTP
// server (the two apps' v3 routes do not collide).
// Resources are raw field maps, the way the clients move
// them: the fake stores what it is PUT and serves what
// it holds.
type fakeArr struct {
	mu       sync.Mutex
	series   map[int]map[string]any
	episodes map[int]map[string]any
	movies   map[int]map[string]any

	deletedSeries       []int
	deletedMovies       []int
	deletedEpisodeFiles []int
	deleteFilesSeries   []bool
	deleteFilesMovies   []bool

	failWrites bool // PUT/POST/DELETE answer 500
}

func newFakeArr() *fakeArr {
	return &fakeArr{
		series:   map[int]map[string]any{},
		episodes: map[int]map[string]any{},
		movies:   map[int]map[string]any{},
	}
}

func fakeNum(v any) int {
	switch n := v.(type) {
	case float64:
		return int(n)
	case int:
		return n
	}
	return 0
}

func (f *fakeArr) sortedKeys(m map[int]map[string]any) []int {
	keys := make([]int, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Ints(keys)
	return keys
}

func (f *fakeArr) listJSON(m map[int]map[string]any) []map[string]any {
	out := []map[string]any{}
	for _, k := range f.sortedKeys(m) {
		out = append(out, m[k])
	}
	return out
}

func writeFakeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (f *fakeArr) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v3/series", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		switch r.Method {
		case http.MethodGet:
			writeFakeJSON(w, http.StatusOK, f.listJSON(f.series))
		case http.MethodPut:
			if f.failWrites {
				http.Error(w, "fake write failure", http.StatusInternalServerError)
				return
			}
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			f.series[fakeNum(body["id"])] = body
			writeFakeJSON(w, http.StatusOK, body)
		default:
			http.Error(w, "method", http.StatusMethodNotAllowed)
		}
	})
	mux.HandleFunc("/api/v3/series/{id}", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		id := mustAtoi(r.PathValue("id"))
		switch r.Method {
		case http.MethodGet:
			res, ok := f.series[id]
			if !ok {
				http.Error(w, "not found", http.StatusNotFound)
				return
			}
			writeFakeJSON(w, http.StatusOK, res)
		case http.MethodDelete:
			if f.failWrites {
				http.Error(w, "fake write failure", http.StatusInternalServerError)
				return
			}
			f.deletedSeries = append(f.deletedSeries, id)
			f.deleteFilesSeries = append(f.deleteFilesSeries, r.URL.Query().Get("deleteFiles") == "true")
			delete(f.series, id)
			w.WriteHeader(http.StatusOK)
		default:
			http.Error(w, "method", http.StatusMethodNotAllowed)
		}
	})
	mux.HandleFunc("/api/v3/episode", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if r.Method != http.MethodGet {
			http.Error(w, "method", http.StatusMethodNotAllowed)
			return
		}
		seriesID := mustAtoi(r.URL.Query().Get("seriesId"))
		out := []map[string]any{}
		for _, k := range f.sortedKeys(f.episodes) {
			if fakeNum(f.episodes[k]["seriesId"]) == seriesID {
				out = append(out, f.episodes[k])
			}
		}
		writeFakeJSON(w, http.StatusOK, out)
	})
	mux.HandleFunc("/api/v3/episode/monitor", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if r.Method != http.MethodPost {
			http.Error(w, "method", http.StatusMethodNotAllowed)
			return
		}
		if f.failWrites {
			http.Error(w, "fake write failure", http.StatusInternalServerError)
			return
		}
		var body struct {
			EpisodeIDs []int `json:"episodeIds"`
			Monitored  bool  `json:"monitored"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		for _, id := range body.EpisodeIDs {
			if ep, ok := f.episodes[id]; ok {
				ep["monitored"] = body.Monitored
			}
		}
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("/api/v3/episodefile/{id}", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if r.Method != http.MethodDelete {
			http.Error(w, "method", http.StatusMethodNotAllowed)
			return
		}
		if f.failWrites {
			http.Error(w, "fake write failure", http.StatusInternalServerError)
			return
		}
		f.deletedEpisodeFiles = append(f.deletedEpisodeFiles, mustAtoi(r.PathValue("id")))
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("/api/v3/movie", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if r.Method != http.MethodGet {
			http.Error(w, "method", http.StatusMethodNotAllowed)
			return
		}
		writeFakeJSON(w, http.StatusOK, f.listJSON(f.movies))
	})
	mux.HandleFunc("/api/v3/movie/{id}", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		id := mustAtoi(r.PathValue("id"))
		switch r.Method {
		case http.MethodGet:
			res, ok := f.movies[id]
			if !ok {
				http.Error(w, "not found", http.StatusNotFound)
				return
			}
			writeFakeJSON(w, http.StatusOK, res)
		case http.MethodPut:
			if f.failWrites {
				http.Error(w, "fake write failure", http.StatusInternalServerError)
				return
			}
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			f.movies[id] = body
			writeFakeJSON(w, http.StatusOK, body)
		case http.MethodDelete:
			if f.failWrites {
				http.Error(w, "fake write failure", http.StatusInternalServerError)
				return
			}
			f.deletedMovies = append(f.deletedMovies, id)
			f.deleteFilesMovies = append(f.deleteFilesMovies, r.URL.Query().Get("deleteFiles") == "true")
			delete(f.movies, id)
			w.WriteHeader(http.StatusOK)
		default:
			http.Error(w, "method", http.StatusMethodNotAllowed)
		}
	})
	return mux
}

func mustAtoi(s string) int {
	v, _ := strconv.Atoi(s)
	return v
}

func (f *fakeArr) movieMonitored(id int) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.movies[id]["monitored"] == true
}

func (f *fakeArr) seriesMonitored(id int) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.series[id]["monitored"] == true
}

func (f *fakeArr) episodeMonitored(id int) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.episodes[id]["monitored"] == true
}

func (f *fakeArr) deletes() (series, movies, episodeFiles []int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.deletedSeries, f.deletedMovies, f.deletedEpisodeFiles
}

// --- the fixtures ---

const (
	pdMovieID   = "pd-movie"
	pdSeriesID  = "pd-series"
	pdEpisodeID = "pd-episode"
	pdRadarrID  = 11
	pdSonarrID  = 21
	pdEpisode   = 31
	pdEpFile    = 55
)

// pendingTestStore builds the catalog the pending tests
// share: one movie (Tmdb 4242), one series (Tvdb 777),
// one episode of it (S01E02).
func pendingTestStore(t *testing.T) *catalog.Store {
	t.Helper()
	lib := &model.Item{ID: "pd-lib", Name: "Library", Type: model.KindCollectionFolder, IsFolder: true}
	movie := &model.Item{
		ID: pdMovieID, Name: "Pending Movie", Type: model.KindMovie, MediaType: "Video",
		Path:        "/media/movies/Pending Movie (2024)/pending.mkv",
		ProviderIds: map[string]string{"Tmdb": "4242"},
	}
	series := &model.Item{
		ID: pdSeriesID, Name: "Pending Show", Type: model.KindSeries, IsFolder: true,
		Path:        "/media/tv/Pending Show",
		ProviderIds: map[string]string{"Tvdb": "777"},
	}
	episode := &model.Item{
		ID: pdEpisodeID, Name: "Episode Two", Type: model.KindEpisode, MediaType: "Video",
		SeriesID: pdSeriesID, SeriesName: "Pending Show",
		ParentIndexNumber: model.IntPtr(1), IndexNumber: model.IntPtr(2),
		Path: "/media/tv/Pending Show/Season 01/Pending Show - S01E02.mkv",
	}
	store := catalog.New("")
	if err := store.Replace([]*model.Item{lib}, []*model.Item{movie, series, episode}); err != nil {
		t.Fatal(err)
	}
	return store
}

// seedFakeArr stocks the fake with the entries the
// catalog names, all monitored.
func seedFakeArr(f *fakeArr) {
	f.series[pdSonarrID] = map[string]any{
		"id": float64(pdSonarrID), "title": "Pending Show", "tvdbId": float64(777),
		"path": "/media/tv/Pending Show", "monitored": true,
	}
	f.episodes[pdEpisode] = map[string]any{
		"id": float64(pdEpisode), "seriesId": float64(pdSonarrID), "episodeFileId": float64(pdEpFile),
		"seasonNumber": float64(1), "episodeNumber": float64(2), "monitored": true, "hasFile": true,
	}
	f.movies[pdRadarrID] = map[string]any{
		"id": float64(pdRadarrID), "title": "Pending Movie", "tmdbId": float64(4242),
		"path": "/media/movies/Pending Movie (2024)", "monitored": true,
	}
}

// pendingConfig returns a config store linking both arr
// apps at url, with the arming switch as given.
func pendingConfig(t *testing.T, url string, armed bool) *config.Store {
	t.Helper()
	cfg := testConfigStore(t)
	next := cfg.Get()
	next.SonarrURL, next.SonarrAPIKey = url, "sonarr-key"
	next.RadarrURL, next.RadarrAPIKey = url, "radarr-key"
	next.PendingDeleteArmed = armed
	if err := cfg.Update(next); err != nil {
		t.Fatal(err)
	}
	return cfg
}

func pendingSetup(t *testing.T) (*Server, *fakeArr, *config.Store) {
	t.Helper()
	fake := newFakeArr()
	seedFakeArr(fake)
	ts := httptest.NewServer(fake.handler())
	t.Cleanup(ts.Close)
	cfg := pendingConfig(t, ts.URL, false)
	srv := New(pendingTestStore(t), cfg, "test")
	return srv, fake, cfg
}

func boolp(b bool) *bool { return &b }

func thumbDown(t *testing.T, srv *Server, itemID string) {
	t.Helper()
	srv.setLikes(itemID, boolp(false))
	if got := srv.userDataFor(itemID).Likes; got == nil || *got {
		t.Fatalf("thumb on %s did not save as down", itemID)
	}
}

func forceDue(t *testing.T, srv *Server, itemID string) {
	t.Helper()
	srv.pendingMu.Lock()
	defer srv.pendingMu.Unlock()
	for i := range srv.pending {
		if srv.pending[i].ItemId == itemID {
			srv.pending[i].DeleteAfter = time.Now().Add(-time.Hour)
			return
		}
	}
	t.Fatalf("no pending record for %s to force due", itemID)
}

func armDeletes(t *testing.T, cfg *config.Store) {
	t.Helper()
	next := cfg.Get()
	next.PendingDeleteArmed = true
	if err := cfg.Update(next); err != nil {
		t.Fatal(err)
	}
}

// --- marking ---

func TestPendingDeleteMarkMovie(t *testing.T) {
	srv, fake, _ := pendingSetup(t)
	thumbDown(t, srv, pdMovieID)

	rec, ok := srv.pendingFor(pdMovieID)
	if !ok {
		t.Fatal("no pending record for the thumbed-down movie")
	}
	if rec.Kind != "movie" || rec.ArrApp != "radarr" || rec.ArrId != pdRadarrID {
		t.Errorf("record = kind %q app %q arrId %d, want movie/radarr/%d", rec.Kind, rec.ArrApp, rec.ArrId, pdRadarrID)
	}
	if !rec.Matched {
		t.Error("record not Matched after a found + unmonitored entry")
	}
	if !rec.PriorMonitored {
		t.Error("PriorMonitored = false, want the true the thumb found")
	}
	if got := rec.DeleteAfter.Sub(rec.MarkedAt); got != pendingDeleteGrace {
		t.Errorf("grace = %v, want %v", got, pendingDeleteGrace)
	}
	if fake.movieMonitored(pdRadarrID) {
		t.Error("Radarr movie still monitored after the thumb")
	}
}

func TestPendingDeleteMarkSeries(t *testing.T) {
	srv, fake, _ := pendingSetup(t)
	thumbDown(t, srv, pdSeriesID)

	rec, ok := srv.pendingFor(pdSeriesID)
	if !ok {
		t.Fatal("no pending record for the thumbed-down series")
	}
	if rec.Kind != "series" || rec.ArrApp != "sonarr" || rec.ArrId != pdSonarrID || !rec.Matched {
		t.Errorf("record = %+v, want series/sonarr/%d matched", rec, pdSonarrID)
	}
	if fake.seriesMonitored(pdSonarrID) {
		t.Error("Sonarr series still monitored after the thumb")
	}
}

func TestPendingDeleteMarkEpisode(t *testing.T) {
	srv, fake, _ := pendingSetup(t)
	thumbDown(t, srv, pdEpisodeID)

	rec, ok := srv.pendingFor(pdEpisodeID)
	if !ok {
		t.Fatal("no pending record for the thumbed-down episode")
	}
	if rec.Kind != "episode" || rec.ArrApp != "sonarr" || rec.ArrId != pdSonarrID ||
		rec.EpisodeId != pdEpisode || rec.EpisodeFileId != pdEpFile || !rec.Matched {
		t.Errorf("record = %+v, want episode/sonarr series %d episode %d file %d matched", rec, pdSonarrID, pdEpisode, pdEpFile)
	}
	if fake.episodeMonitored(pdEpisode) {
		t.Error("Sonarr episode still monitored after the thumb")
	}
	if !fake.seriesMonitored(pdSonarrID) {
		t.Error("the episode thumb unmonitored the whole series — it must not")
	}
}

func TestPendingDeletePriorUnmonitoredCaptured(t *testing.T) {
	srv, fake, _ := pendingSetup(t)
	fake.mu.Lock()
	fake.movies[pdRadarrID]["monitored"] = false
	fake.mu.Unlock()

	thumbDown(t, srv, pdMovieID)
	rec, ok := srv.pendingFor(pdMovieID)
	if !ok {
		t.Fatal("no pending record")
	}
	if rec.PriorMonitored {
		t.Error("PriorMonitored = true, want the false the thumb found")
	}
	// Cancel: the restore must put back false — a cancel
	// never turns monitoring ON by itself.
	srv.setLikes(pdMovieID, boolp(true))
	if _, ok := srv.pendingFor(pdMovieID); ok {
		t.Error("record still standing after the cancel")
	}
	if fake.movieMonitored(pdRadarrID) {
		t.Error("cancel restored monitored=true over a title that was unmonitored before the thumb")
	}
}

// --- cancelling ---

func TestPendingDeleteCancelOnThumbUp(t *testing.T) {
	srv, fake, _ := pendingSetup(t)
	thumbDown(t, srv, pdSeriesID)
	if fake.seriesMonitored(pdSonarrID) {
		t.Fatal("series not unmonitored by the thumb")
	}
	srv.setLikes(pdSeriesID, boolp(true))
	if _, ok := srv.pendingFor(pdSeriesID); ok {
		t.Error("record still standing after thumbs up")
	}
	if !fake.seriesMonitored(pdSonarrID) {
		t.Error("series monitored not restored by the cancel")
	}
}

func TestPendingDeleteCancelOnThumbCleared(t *testing.T) {
	srv, fake, _ := pendingSetup(t)
	thumbDown(t, srv, pdMovieID)
	srv.setLikes(pdMovieID, nil)
	if _, ok := srv.pendingFor(pdMovieID); ok {
		t.Error("record still standing after the thumb was cleared")
	}
	if !fake.movieMonitored(pdRadarrID) {
		t.Error("movie monitored not restored by the cancel")
	}
}

func TestPendingDeleteFalseToFalseNoExtend(t *testing.T) {
	srv, _, _ := pendingSetup(t)
	thumbDown(t, srv, pdMovieID)
	first, _ := srv.pendingFor(pdMovieID)

	// A second thumbs-down save an hour later (the clock
	// is not injectable in the hook, so the assertion is
	// that the standing record is byte-identical, not
	// re-marked).
	srv.setLikes(pdMovieID, boolp(false))
	second, ok := srv.pendingFor(pdMovieID)
	if !ok {
		t.Fatal("record vanished on a repeat thumbs down")
	}
	if !second.MarkedAt.Equal(first.MarkedAt) || !second.DeleteAfter.Equal(first.DeleteAfter) {
		t.Errorf("repeat thumb moved the week: %v→%v became %v→%v", first.MarkedAt, first.DeleteAfter, second.MarkedAt, second.DeleteAfter)
	}
	if got := len(srv.pendingSnapshot()); got != 1 {
		t.Errorf("pending records = %d, want 1", got)
	}
}

// --- the sweep ---

func TestPendingDeleteSweepArmedDeletesMovie(t *testing.T) {
	srv, fake, cfg := pendingSetup(t)
	thumbDown(t, srv, pdMovieID)
	forceDue(t, srv, pdMovieID)
	armDeletes(t, cfg)

	srv.sweepPendingDeletions(time.Now())
	_, movies, _ := fake.deletes()
	if len(movies) != 1 || movies[0] != pdRadarrID {
		t.Fatalf("Radarr deletes = %v, want [%d]", movies, pdRadarrID)
	}
	if len(fake.deleteFilesMovies) != 1 || !fake.deleteFilesMovies[0] {
		t.Errorf("deleteFiles flags = %v, want [true]", fake.deleteFilesMovies)
	}
	if _, ok := srv.pendingFor(pdMovieID); ok {
		t.Error("record still standing after its delete")
	}
}

func TestPendingDeleteSweepArmedDeletesSeries(t *testing.T) {
	srv, fake, cfg := pendingSetup(t)
	thumbDown(t, srv, pdSeriesID)
	forceDue(t, srv, pdSeriesID)
	armDeletes(t, cfg)

	srv.sweepPendingDeletions(time.Now())
	series, _, _ := fake.deletes()
	if len(series) != 1 || series[0] != pdSonarrID {
		t.Fatalf("Sonarr deletes = %v, want [%d]", series, pdSonarrID)
	}
	if len(fake.deleteFilesSeries) != 1 || !fake.deleteFilesSeries[0] {
		t.Errorf("deleteFiles flags = %v, want [true]", fake.deleteFilesSeries)
	}
	if _, ok := srv.pendingFor(pdSeriesID); ok {
		t.Error("record still standing after its delete")
	}
}

func TestPendingDeleteSweepArmedDeletesEpisodeFile(t *testing.T) {
	srv, fake, cfg := pendingSetup(t)
	thumbDown(t, srv, pdEpisodeID)
	forceDue(t, srv, pdEpisodeID)
	armDeletes(t, cfg)

	srv.sweepPendingDeletions(time.Now())
	series, movies, files := fake.deletes()
	if len(files) != 1 || files[0] != pdEpFile {
		t.Fatalf("episode file deletes = %v, want [%d]", files, pdEpFile)
	}
	if len(series) != 0 || len(movies) != 0 {
		t.Errorf("an episode expiry deleted more than its file: series %v movies %v", series, movies)
	}
	if _, ok := srv.pendingFor(pdEpisodeID); ok {
		t.Error("record still standing after its delete")
	}
}

func TestPendingDeleteSweepDisarmedNoop(t *testing.T) {
	srv, fake, _ := pendingSetup(t) // ships disarmed
	thumbDown(t, srv, pdMovieID)
	forceDue(t, srv, pdMovieID)

	srv.sweepPendingDeletions(time.Now())
	series, movies, files := fake.deletes()
	if len(series)+len(movies)+len(files) != 0 {
		t.Errorf("disarmed sweep deleted: series %v movies %v files %v", series, movies, files)
	}
	if _, ok := srv.pendingFor(pdMovieID); !ok {
		t.Error("disarmed sweep dropped the record — records wait while disarmed")
	}
}

func TestPendingDeleteSweepNotYetDue(t *testing.T) {
	srv, fake, cfg := pendingSetup(t)
	thumbDown(t, srv, pdMovieID)
	armDeletes(t, cfg)

	srv.sweepPendingDeletions(time.Now())
	if _, movies, _ := fake.deletes(); len(movies) != 0 {
		t.Errorf("sweep deleted inside the grace week: %v", movies)
	}
	if _, ok := srv.pendingFor(pdMovieID); !ok {
		t.Error("record dropped inside the grace week")
	}
}

func TestPendingDeleteSweepCancelsWhenThumbGone(t *testing.T) {
	srv, fake, cfg := pendingSetup(t)
	thumbDown(t, srv, pdSeriesID)
	forceDue(t, srv, pdSeriesID)
	armDeletes(t, cfg)

	// The thumb vanishes by a path that never runs the
	// cancel hook (a state-file edit, a future route):
	// write the record directly, bypassing setLikes.
	srv.userDataMu.Lock()
	srv.userData[pdSeriesID].Likes = nil
	srv.userDataMu.Unlock()

	srv.sweepPendingDeletions(time.Now())
	series, _, _ := fake.deletes()
	if len(series) != 0 {
		t.Errorf("sweep deleted a title whose thumb was gone: %v", series)
	}
	if _, ok := srv.pendingFor(pdSeriesID); ok {
		t.Error("record still standing after the sweep's cancel")
	}
	if !fake.seriesMonitored(pdSonarrID) {
		t.Error("sweep's cancel did not restore the series' monitored flag")
	}
}

// --- unmatched + failure honesty ---

func TestPendingDeleteUnmatchedStands(t *testing.T) {
	fake := newFakeArr() // nothing seeded: no entry matches
	ts := httptest.NewServer(fake.handler())
	t.Cleanup(ts.Close)
	cfg := pendingConfig(t, ts.URL, false)
	srv := New(pendingTestStore(t), cfg, "test")

	thumbDown(t, srv, pdMovieID)
	rec, ok := srv.pendingFor(pdMovieID)
	if !ok {
		t.Fatal("an unmatched thumbs down wrote no record — it must stand as unmatchable")
	}
	if rec.Matched || rec.ArrId != 0 {
		t.Errorf("record = matched %v arrId %d, want unmatched/0", rec.Matched, rec.ArrId)
	}
	forceDue(t, srv, pdMovieID)
	armDeletes(t, cfg)
	srv.sweepPendingDeletions(time.Now())
	if _, ok := srv.pendingFor(pdMovieID); !ok {
		t.Error("armed sweep dropped an unmatched record — it has nothing it can name to delete")
	}
	if _, movies, _ := fake.deletes(); len(movies) != 0 {
		t.Errorf("armed sweep deleted against an unmatched record: %v", movies)
	}
}

func TestPendingDeleteUnmonitorFailureLeavesUnmatched(t *testing.T) {
	srv, fake, cfg := pendingSetup(t)
	fake.mu.Lock()
	fake.failWrites = true
	fake.mu.Unlock()

	thumbDown(t, srv, pdMovieID)
	rec, ok := srv.pendingFor(pdMovieID)
	if !ok {
		t.Fatal("no record after a failed unmonitor")
	}
	if rec.Matched {
		t.Error("record Matched after its unmonitor failed — the sweep would trust it")
	}
	if rec.ArrId != pdRadarrID || !rec.PriorMonitored {
		t.Errorf("record = arrId %d prior %v, want the found entry %d/true recorded", rec.ArrId, rec.PriorMonitored, pdRadarrID)
	}
	if !fake.movieMonitored(pdRadarrID) {
		t.Error("the fake's movie was unmonitored despite the write failure")
	}
	// And the sweep must not delete on it later.
	forceDue(t, srv, pdMovieID)
	armDeletes(t, cfg)
	srv.sweepPendingDeletions(time.Now())
	if _, movies, _ := fake.deletes(); len(movies) != 0 {
		t.Errorf("sweep deleted on an unmatched (failed-unmonitor) record: %v", movies)
	}
	if _, ok := srv.pendingFor(pdMovieID); !ok {
		t.Error("record dropped by the sweep")
	}
}

func TestPendingDeleteArrDownThumbStillSaves(t *testing.T) {
	// A linked-but-dead arr: the URL answers nothing.
	dead := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	deadURL := dead.URL
	dead.Close()

	cfg := pendingConfig(t, deadURL, false)
	srv := New(pendingTestStore(t), cfg, "test")
	userID := auth.UserID("testuser")

	rec := postUserData(t, srv, userID, pdMovieID, `{"Likes":false}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("thumbs post with the arr down: status = %d, body %s", rec.Code, rec.Body.String())
	}
	if present, value := getUserItemLikes(t, srv, userID, pdMovieID); !present || value {
		t.Errorf("likes after the post = present %v value %v, want present/false", present, value)
	}
	prec, ok := srv.pendingFor(pdMovieID)
	if !ok {
		t.Fatal("no record stands for the arr-down thumbs down")
	}
	if prec.Matched {
		t.Error("record Matched against a dead arr")
	}
}

func TestPendingDeleteInertWhenUnconfigured(t *testing.T) {
	srv := New(pendingTestStore(t), testConfigStore(t), "test")
	thumbDown(t, srv, pdMovieID)
	thumbDown(t, srv, pdSeriesID)
	thumbDown(t, srv, pdEpisodeID)
	if got := srv.pendingSnapshot(); len(got) != 0 {
		t.Errorf("records = %v with no arrs linked, want none — the feature is inert", got)
	}
}

// --- endpoint + persistence ---

func TestPendingDeletionsEndpoint(t *testing.T) {
	srv, _, _ := pendingSetup(t)
	thumbDown(t, srv, pdMovieID)
	token := signIn(t, srv, "testuser", "")

	req := httptest.NewRequest("GET", "/System/PendingDeletions", nil)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("endpoint without a token: status = %d, want 401", rec.Code)
	}

	req = httptest.NewRequest("GET", "/System/PendingDeletions", nil)
	req.Header.Set("X-Emby-Token", token)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("endpoint with a token: status = %d, body %s", rec.Code, rec.Body.String())
	}
	var recs []PendingDeletion
	if err := json.Unmarshal(rec.Body.Bytes(), &recs); err != nil {
		t.Fatal(err)
	}
	if len(recs) != 1 || recs[0].ItemId != pdMovieID || recs[0].Kind != "movie" {
		t.Errorf("endpoint records = %+v, want the one movie record", recs)
	}
}

func TestPendingDeletePersistenceRoundTrip(t *testing.T) {
	srv, _, _ := pendingSetup(t)
	path := filepath.Join(t.TempDir(), "pending-deletions.json")
	srv.PendingDeleteFile = path
	thumbDown(t, srv, pdSeriesID)
	want, _ := srv.pendingFor(pdSeriesID)

	srv2 := New(pendingTestStore(t), testConfigStore(t), "test")
	srv2.PendingDeleteFile = path
	srv2.LoadPendingDeletions()
	got, ok := srv2.pendingFor(pdSeriesID)
	if !ok {
		t.Fatal("record did not survive the reload")
	}
	if got.ArrId != want.ArrId || got.Kind != want.Kind || !got.DeleteAfter.Equal(want.DeleteAfter) || got.Matched != want.Matched {
		t.Errorf("reloaded record = %+v, want %+v", got, want)
	}
	if !strings.Contains(got.Title, "Pending Show") {
		t.Errorf("reloaded title = %q", got.Title)
	}
}
