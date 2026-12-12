package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	_ "image/jpeg"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gofin/internal/catalog"
	"gofin/internal/config"
	"gofin/internal/model"
	"gofin/internal/scan"
)

// testConfigStore opens a config store in a temp dir (defaults,
// nothing persisted until an Update).
func testConfigStore(t *testing.T) *config.Store {
	t.Helper()
	cfg, err := config.Open(filepath.Join(t.TempDir(), "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	next := cfg.Get()
	next.UserName = "testuser"
	if err := cfg.Update(next); err != nil {
		t.Fatal(err)
	}
	return cfg
}

// buildTestStore creates a one-movie catalog whose file content is a
// known byte pattern, so streamed bytes can be verified exactly.
func buildTestStore(t *testing.T) (*catalog.Store, []byte, string) {
	t.Helper()
	dir := t.TempDir()
	content := make([]byte, 100_000)
	for i := range content {
		content[i] = byte(i % 251)
	}
	path := filepath.Join(dir, "Range Test Movie (2024).mkv")
	if err := os.WriteFile(path, content, 0o644); err != nil {
		t.Fatal(err)
	}
	store := catalog.New("")
	sc := scan.NewScanner()
	sc.ProbeMedia = false
	lib, items, err := sc.ScanLibrary(scan.LibraryDef{Name: "Movies", Type: model.CollectionMovies, Path: dir})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Replace([]*model.Item{lib}, items); err != nil {
		t.Fatal(err)
	}
	var movieID string
	for _, it := range items {
		if it.Type == model.KindMovie {
			movieID = it.ID
		}
	}
	if movieID == "" {
		t.Fatal("no movie scanned")
	}
	return store, content, movieID
}

func TestRangeStreaming(t *testing.T) {
	store, content, movieID := buildTestStore(t)
	srv := New(store, testConfigStore(t), "test")

	// Range request: bytes 1000-1999 must come back as 206 with the
	// exact slice of the file.
	req := httptest.NewRequest("GET", "/Videos/"+movieID+"/stream?static=true", nil)
	req.Header.Set("Range", "bytes=1000-1999")
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusPartialContent {
		t.Fatalf("status = %d, want 206", rec.Code)
	}
	wantCR := fmt.Sprintf("bytes 1000-1999/%d", len(content))
	if got := rec.Header().Get("Content-Range"); got != wantCR {
		t.Errorf("Content-Range = %q, want %q", got, wantCR)
	}
	if !bytes.Equal(rec.Body.Bytes(), content[1000:2000]) {
		t.Error("range body does not match the file slice")
	}

	// Full request: 200 with the whole file and Accept-Ranges.
	req = httptest.NewRequest("GET", "/Videos/"+movieID+"/stream", nil)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("full status = %d, want 200", rec.Code)
	}
	if rec.Header().Get("Accept-Ranges") != "bytes" {
		t.Errorf("Accept-Ranges = %q", rec.Header().Get("Accept-Ranges"))
	}
	if !bytes.Equal(rec.Body.Bytes(), content) {
		t.Error("full body mismatch")
	}

	// Unsatisfiable range: 416.
	req = httptest.NewRequest("GET", "/Videos/"+movieID+"/stream", nil)
	req.Header.Set("Range", "bytes=999999999-")
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusRequestedRangeNotSatisfiable {
		t.Errorf("bad range status = %d, want 416", rec.Code)
	}
}

func TestAPIEndpoints(t *testing.T) {
	store, _, movieID := buildTestStore(t)
	srv := New(store, testConfigStore(t), "test")
	get := func(url string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, httptest.NewRequest("GET", url, nil))
		return rec
	}
	if rec := get("/UserViews"); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"CollectionFolder"`) {
		t.Errorf("/UserViews: %d %s", rec.Code, rec.Body.String()[:80])
	}
	if rec := get("/Items/" + movieID); rec.Code != 200 || !strings.Contains(rec.Body.String(), "Range Test Movie") {
		t.Errorf("/Items/{id}: %d", rec.Code)
	}
	if rec := get("/Items?SearchTerm=Range&Recursive=true"); rec.Code != 200 || !strings.Contains(rec.Body.String(), "Range Test Movie") {
		t.Errorf("/Items search: %d %s", rec.Code, rec.Body.String()[:80])
	}
	if rec := get("/Items/nope"); rec.Code != http.StatusNotFound {
		t.Errorf("missing item: %d, want 404", rec.Code)
	}
	if rec := get("/Items/" + movieID + "/PlaybackInfo"); rec.Code != 200 || !strings.Contains(rec.Body.String(), "SupportsDirectPlay") {
		t.Errorf("PlaybackInfo: %d", rec.Code)
	}
	if rec := get("/"); rec.Code != 200 || !strings.Contains(rec.Body.String(), "GoFin") {
		t.Errorf("web UI home: %d", rec.Code)
	}
	// Phase 2aj, then WO 011: the item page carries no
	// idle player and no player slot at all — only the
	// hidden play config stands until Play builds the
	// element into the fullscreen play screen (the
	// spec: "leave the black screen out of the right pane
	// until i click play", then: exit leaves NOTHING).
	if rec := get("/web/item/" + movieID); rec.Code != 200 || !strings.Contains(rec.Body.String(), `id="play-config"`) || strings.Contains(rec.Body.String(), `id="player-slot"`) || !strings.Contains(rec.Body.String(), `createElement("video")`) {
		t.Errorf("web UI item page: %d", rec.Code)
	}
}

func TestConfigurationEndpoints(t *testing.T) {
	store, _, _ := buildTestStore(t)
	cfg := testConfigStore(t)
	srv := New(store, cfg, "test")

	// GET returns the defaults.
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest("GET", "/System/Configuration", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /System/Configuration: %d", rec.Code)
	}
	var got config.Settings
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("GET /System/Configuration body: %v", err)
	}
	if got.ServerName != "GoFin" {
		t.Errorf("default ServerName = %q, want GoFin", got.ServerName)
	}

	// PUT a new ServerName; /System/Info/Public must reflect it.
	next := cfg.Get()
	next.ServerName = "Home Cinema"
	body, _ := json.Marshal(next)
	req := httptest.NewRequest("PUT", "/System/Configuration", bytes.NewReader(body))
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT /System/Configuration: %d %s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest("GET", "/System/Info/Public", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"Home Cinema"`) {
		t.Errorf("/System/Info/Public after PUT: %d %s", rec.Code, rec.Body.String())
	}

	// POST works the same way.
	next = cfg.Get()
	next.ServerName = "Posted Name"
	body, _ = json.Marshal(next)
	req = httptest.NewRequest("POST", "/System/Configuration", bytes.NewReader(body))
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /System/Configuration: %d %s", rec.Code, rec.Body.String())
	}
	if cfg.Get().ServerName != "Posted Name" {
		t.Errorf("after POST, ServerName = %q", cfg.Get().ServerName)
	}

	// Invalid theme -> 400.
	bad := cfg.Get()
	bad.Theme = "neon"
	body, _ = json.Marshal(bad)
	req = httptest.NewRequest("PUT", "/System/Configuration", bytes.NewReader(body))
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("PUT invalid theme: %d, want 400", rec.Code)
	}

	// Bad JSON -> 400.
	req = httptest.NewRequest("PUT", "/System/Configuration", strings.NewReader("{nope"))
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("PUT bad JSON: %d, want 400", rec.Code)
	}
}

func TestLibraryRefreshEndpoint(t *testing.T) {
	store, _, _ := buildTestStore(t)
	cfg := testConfigStore(t)
	srv := New(store, cfg, "test")
	// No libraries configured: ScanAndLoad with zero defs succeeds,
	// so the refresh returns 204.
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest("POST", "/Library/Refresh", nil))
	if rec.Code != http.StatusNoContent {
		t.Errorf("POST /Library/Refresh: %d, want 204 (%s)", rec.Code, rec.Body.String())
	}
}

// buildImageTestStore creates a store with one movie whose Images
// point at real temp files with known bytes.
func buildImageTestStore(t *testing.T) (*catalog.Store, string, []byte, []byte) {
	t.Helper()
	dir := t.TempDir()
	posterBytes := []byte("fake-jpeg-bytes")
	backdropBytes := []byte("fake-backdrop")
	posterPath := filepath.Join(dir, "poster.jpg")
	backdropPath := filepath.Join(dir, "backdrop.jpg")
	if err := os.WriteFile(posterPath, posterBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(backdropPath, backdropBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	it := &model.Item{ID: "image-movie-1", Name: "Image Movie", Type: model.KindMovie}
	it.SetImages([]model.ImageRef{
		{Type: model.ImagePrimary, Index: 0, Path: posterPath, Tag: "poster-tag"},
		{Type: model.ImageBackdrop, Index: 0, Path: backdropPath, Tag: "backdrop-tag"},
	})
	store := catalog.New("")
	if err := store.Replace(nil, []*model.Item{it}); err != nil {
		t.Fatal(err)
	}
	return store, it.ID, posterBytes, backdropBytes
}

func TestImageEndpoint(t *testing.T) {
	store, movieID, posterBytes, backdropBytes := buildImageTestStore(t)
	srv := New(store, testConfigStore(t), "test")
	get := func(url string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, httptest.NewRequest("GET", url, nil))
		return rec
	}

	rec := get("/Items/" + movieID + "/Images/Primary")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET Primary: %d, want 200 (%s)", rec.Code, rec.Body.String())
	}
	if !bytes.Equal(rec.Body.Bytes(), posterBytes) {
		t.Errorf("Primary body = %q, want %q", rec.Body.Bytes(), posterBytes)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "image/jpeg" {
		t.Errorf("Primary Content-Type = %q, want image/jpeg", ct)
	}
	if etag := rec.Header().Get("ETag"); etag != `"poster-tag"` {
		t.Errorf("Primary ETag = %q, want %q", etag, `"poster-tag"`)
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "public, max-age=86400" {
		t.Errorf("Primary Cache-Control = %q, want %q", cc, "public, max-age=86400")
	}

	rec = get("/Items/" + movieID + "/Images/Backdrop")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET Backdrop: %d, want 200", rec.Code)
	}
	if !bytes.Equal(rec.Body.Bytes(), backdropBytes) {
		t.Errorf("Backdrop body = %q, want %q", rec.Body.Bytes(), backdropBytes)
	}

	// Backdrop index form.
	rec = get("/Items/" + movieID + "/Images/Backdrop/0")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET Backdrop/0: %d, want 200", rec.Code)
	}
	if !bytes.Equal(rec.Body.Bytes(), backdropBytes) {
		t.Errorf("Backdrop/0 body = %q, want %q", rec.Body.Bytes(), backdropBytes)
	}

	if rec := get("/Items/" + movieID + "/Images/Logo"); rec.Code != http.StatusNotFound {
		t.Errorf("GET Logo: %d, want 404", rec.Code)
	}
	if rec := get("/Items/nope/Images/Primary"); rec.Code != http.StatusNotFound {
		t.Errorf("GET unknown item image: %d, want 404", rec.Code)
	}
}

// TestEpisodeImageServing is the Phase 2h Fault 2 live proof, run
// against the testdata fixtures: the S01E01 episode has ONLY a
// "-thumb.jpg" still on disk, the movie and the series each have a
// poster.jpg. The episode's Primary and Thumb endpoints must serve
// the thumb file's exact bytes, an episode with no artwork must
// 404 cleanly, and movie/series posters must serve byte-identical
// as before.
func TestEpisodeImageServing(t *testing.T) {
	store := catalog.New("")
	sc := scan.NewScanner()
	sc.ProbeMedia = false
	var libs []*model.Item
	var all []*model.Item
	for _, def := range []scan.LibraryDef{
		{Name: "Movies", Type: model.CollectionMovies, Path: "../../testdata/media/movies"},
		{Name: "Shows", Type: model.CollectionTVShows, Path: "../../testdata/media/shows"},
	} {
		lib, items, err := sc.ScanLibrary(def)
		if err != nil {
			t.Fatal(err)
		}
		libs = append(libs, lib)
		all = append(all, items...)
	}
	if err := store.Replace(libs, all); err != nil {
		t.Fatal(err)
	}
	srv := New(store, testConfigStore(t), "test")
	get := func(url string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, httptest.NewRequest("GET", url, nil))
		return rec
	}
	find := func(typ, name string) *model.Item {
		t.Helper()
		for _, it := range all {
			if it.Type == typ && it.Name == name {
				return it
			}
		}
		t.Fatalf("item %s %q not scanned", typ, name)
		return nil
	}
	readFile := func(path string) []byte {
		t.Helper()
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}

	// Episode with only a -thumb.jpg: Primary AND Thumb serve its
	// exact bytes.
	ep := find(model.KindEpisode, "The Test Show S01E01")
	thumbPath := "../../testdata/media/shows/The Test Show/Season 1/The Test Show S01E01-thumb.jpg"
	want := readFile(thumbPath)
	for _, typ := range []string{"Primary", "Thumb"} {
		rec := get("/Items/" + ep.ID + "/Images/" + typ)
		if rec.Code != http.StatusOK {
			t.Fatalf("episode %s: %d, want 200 (%s)", typ, rec.Code, rec.Body.String())
		}
		if !bytes.Equal(rec.Body.Bytes(), want) {
			t.Errorf("episode %s body = %q, want the -thumb file bytes %q", typ, rec.Body.Bytes(), want)
		}
	}

	// Episode with no artwork: since Phase 2cp the
	// missing Primary is answered by the server's
	// default poster (200, the standard 500×750
	// canvas) — the fallback standard; it was a clean
	// 404 before the default existed.
	bare := find(model.KindEpisode, "The Test Show S01E02-E03")
	if rec := get("/Items/" + bare.ID + "/Images/Primary"); rec.Code != http.StatusOK {
		t.Errorf("artwork-less episode Primary: %d, want 200 (the default poster)", rec.Code)
	} else if cfg, _, err := image.DecodeConfig(bytes.NewReader(rec.Body.Bytes())); err != nil || cfg.Width != 500 || cfg.Height != 750 {
		t.Errorf("artwork-less episode Primary dims = %v (err %v), want the 500x750 default", cfg, err)
	}

	// Movie and series posters unchanged: byte-identical.
	movie := find(model.KindMovie, "The Test Film")
	want = readFile("../../testdata/media/movies/The Test Film (2024)/poster.jpg")
	if rec := get("/Items/" + movie.ID + "/Images/Primary"); rec.Code != http.StatusOK || !bytes.Equal(rec.Body.Bytes(), want) {
		t.Errorf("movie Primary: %d, body match = %v", rec.Code, bytes.Equal(rec.Body.Bytes(), want))
	}
	series := find(model.KindSeries, "The Test Show")
	want = readFile("../../testdata/media/shows/The Test Show/poster.jpg")
	if rec := get("/Items/" + series.ID + "/Images/Primary"); rec.Code != http.StatusOK || !bytes.Equal(rec.Body.Bytes(), want) {
		t.Errorf("series Primary: %d, body match = %v", rec.Code, bytes.Equal(rec.Body.Bytes(), want))
	}
}

func TestItemRefreshEndpoint(t *testing.T) {
	store, movieID, _, _ := buildImageTestStore(t)
	srv := New(store, testConfigStore(t), "test")

	// No TMDB key configured: still 204.
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest("POST", "/Items/"+movieID+"/Refresh", nil))
	if rec.Code != http.StatusNoContent {
		t.Errorf("POST Refresh: %d, want 204 (%s)", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest("POST", "/Items/nope/Refresh", nil))
	if rec.Code != http.StatusNotFound {
		t.Errorf("POST Refresh unknown item: %d, want 404", rec.Code)
	}
}

func TestConfigurationTMDBKeyRoundTrip(t *testing.T) {
	store, _, _ := buildTestStore(t)
	cfg := testConfigStore(t)
	srv := New(store, cfg, "test")

	next := cfg.Get()
	next.TMDBAPIKey = "test-tmdb-key"
	body, _ := json.Marshal(next)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest("POST", "/System/Configuration", bytes.NewReader(body)))
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /System/Configuration: %d %s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest("GET", "/System/Configuration", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /System/Configuration: %d", rec.Code)
	}
	var got config.Settings
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("GET /System/Configuration body: %v", err)
	}
	if got.TMDBAPIKey != "test-tmdb-key" {
		t.Errorf("TMDBAPIKey = %q, want %q", got.TMDBAPIKey, "test-tmdb-key")
	}
}

func TestTranscodingDisabled(t *testing.T) {
	store, _, movieID := buildTestStore(t)
	cfg := testConfigStore(t)
	srv := New(store, cfg, "test")

	settings := cfg.Get()
	settings.TranscodingEnabled = false
	if err := cfg.Update(settings); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest("GET", "/Videos/"+movieID+"/stream?static=false", nil))
	if rec.Code != http.StatusNotImplemented {
		t.Fatalf("transcode with transcoding disabled: %d, want 501", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "Transcoding is disabled in Settings") {
		t.Errorf("501 body = %q", rec.Body.String())
	}
	// Direct play still works.
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest("GET", "/Videos/"+movieID+"/stream?static=true", nil))
	if rec.Code != http.StatusOK {
		t.Errorf("direct play with transcoding disabled: %d, want 200", rec.Code)
	}
}
