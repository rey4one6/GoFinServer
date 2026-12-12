package server

import (
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"gofin/internal/catalog"
	"gofin/internal/model"
	"gofin/internal/scan"
)

// Phase 2aj: the subtitle extraction route. The web
// player's <track> elements point here; the route turns
// one embedded text subtitle stream into WebVTT with
// ffmpeg, and refuses — by name — the things it cannot
// honestly serve (bitmap tracks, unknown streams).

// subtitledStore scans a real subtitled file: a two
// second clip muxed with one SubRip track, probed like
// any library file.
func subtitledStore(t *testing.T) (*catalog.Store, string, int) {
	t.Helper()
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg not available")
	}
	dir := t.TempDir()
	srt := filepath.Join(dir, "cues.srt")
	if err := os.WriteFile(srt, []byte("1\n00:00:00,200 --> 00:00:01,600\nHello from the subtitle track.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	movie := filepath.Join(dir, "Subtitled Test Film (2024).mkv")
	cmd := exec.Command(ffmpeg, "-nostdin", "-v", "error",
		"-f", "lavfi", "-i", "testsrc=duration=2:size=320x240:rate=10",
		"-i", srt,
		"-map", "0:v", "-map", "1",
		"-c:v", "libx264", "-c:s", "srt", "-metadata:s:s:0", "language=eng",
		"-y", movie)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("mux fixture: %v\n%s", err, out)
	}
	store := catalog.New(filepath.Join(t.TempDir(), "catalog.json"))
	sc := scan.NewScanner()
	lib, items, err := sc.ScanLibrary(scan.LibraryDef{Name: "Movies", Type: model.CollectionMovies, Path: dir})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Replace([]*model.Item{lib}, items); err != nil {
		t.Fatal(err)
	}
	for _, it := range items {
		if it.Type != model.KindMovie {
			continue
		}
		for _, st := range it.MediaSources[0].MediaStreams {
			if st.Type == "Subtitle" {
				return store, it.ID, st.Index
			}
		}
		t.Fatalf("fixture movie carries no probed subtitle stream: %+v", it.MediaSources)
	}
	t.Fatal("no movie scanned")
	return nil, "", 0
}

func TestSubtitleTrackExtractsToWebVTT(t *testing.T) {
	store, movieID, subIndex := subtitledStore(t)
	srv := New(store, testConfigStore(t), "test")
	srv.TranscodeDir = t.TempDir()

	get := func(path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("GET", path, nil)
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		return rec
	}
	path := "/Videos/" + movieID + "/Subtitles/" + strconv.Itoa(subIndex)
	rec := get(path)
	if rec.Code != http.StatusOK {
		t.Fatalf("subtitle status = %d, body %s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/vtt") {
		t.Errorf("Content-Type = %q, want text/vtt", ct)
	}
	body := rec.Body.String()
	if !strings.HasPrefix(body, "WEBVTT") || !strings.Contains(body, "Hello from the subtitle track.") {
		t.Errorf("body is not the extracted WebVTT:\n%s", body)
	}
	// The second read is the cache's — same answer.
	if rec := get(path); rec.Code != http.StatusOK {
		t.Errorf("cached subtitle status = %d", rec.Code)
	}
	// Unknown stream index and unknown item are 404s.
	if rec := get("/Videos/" + movieID + "/Subtitles/99"); rec.Code != http.StatusNotFound {
		t.Errorf("unknown stream status = %d, want 404", rec.Code)
	}
	if rec := get("/Videos/nope/Subtitles/0"); rec.Code != http.StatusNotFound {
		t.Errorf("unknown item status = %d, want 404", rec.Code)
	}
}

func TestSubtitleTrackRefusesBitmap(t *testing.T) {
	lib := &model.Item{ID: "lib-sub", Name: "Movies", Type: model.KindCollectionFolder, IsFolder: true}
	movie := &model.Item{
		ID: "movie-pgs", Name: "Bitmap Subs", Type: model.KindMovie, MediaType: "Video", ParentID: "lib-sub",
		MediaSources: []model.MediaSource{{
			ID: "ms", Protocol: "File", Path: "/nonexistent/pgs.mkv", Container: "mkv",
			MediaStreams: []model.MediaStream{
				{Type: "Video", Index: 0, Codec: "h264", Width: 1920, Height: 1080},
				{Type: "Subtitle", Index: 2, Codec: "hdmv_pgs_subtitle", Language: "eng"},
			},
		}},
	}
	store := catalog.New("")
	if err := store.Replace([]*model.Item{lib}, []*model.Item{movie}); err != nil {
		t.Fatal(err)
	}
	srv := New(store, testConfigStore(t), "test")
	req := httptest.NewRequest("GET", "/Videos/movie-pgs/Subtitles/2", nil)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnsupportedMediaType {
		t.Errorf("bitmap subtitle status = %d, want 415", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "bitmap") {
		t.Errorf("bitmap refusal does not name the reason: %s", rec.Body.String())
	}
}

