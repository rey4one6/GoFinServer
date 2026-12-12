package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gofin/internal/catalog"
	"gofin/internal/model"
	"gofin/internal/techfacts"
)

// Phase 2ci — chapters on the item DTO: probed from the
// item's file on demand (ffprobe -show_chapters), cached by
// path + modtime, served in Jellyfin's shape for the TV
// app's Skip Intro. These tests pin the conversion, the
// sorting, the cache, and the failure posture (no chapters,
// never an error).

// chapterTestStore hand-builds a one-item catalog whose
// item's media source points at mediaPath.
func chapterTestStore(t *testing.T, id, mediaPath string) *catalog.Store {
	t.Helper()
	it := &model.Item{
		ID:        id,
		Name:      "Chapter Test Episode",
		Type:      model.KindEpisode,
		MediaType: "Video",
		MediaSources: []model.MediaSource{{
			ID:           id + "-src",
			Path:         mediaPath,
			Protocol:     "File",
			Container:    "mkv",
			RunTimeTicks: 700_000_000,
		}},
	}
	store := catalog.New("")
	if err := store.Replace(nil, []*model.Item{it}); err != nil {
		t.Fatal(err)
	}
	return store
}

type chaptersAnswer struct {
	Chapters []model.Chapter `json:"Chapters"`
}

func getItem(t *testing.T, srv *Server, url, token string) (int, []byte) {
	t.Helper()
	req := httptest.NewRequest("GET", url, nil)
	if token != "" {
		req.Header.Set("X-Emby-Token", token)
	}
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	return rec.Code, rec.Body.Bytes()
}

// chapteredFixture generates a real 70-second MKV carrying
// chapters at 0 s, 5 s and 64 s — the MobLand S01E03 shape
// Measured in the library (0/5/64/2828).
func chapteredFixture(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not available")
	}
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("ffprobe not available")
	}
	dir := t.TempDir()
	meta := filepath.Join(dir, "chapters.ffmeta")
	content := ";FFMETADATA1\n" +
		"[CHAPTER]\nTIMEBASE=1/1000\nSTART=0\nEND=5000\ntitle=Opening\n" +
		"[CHAPTER]\nTIMEBASE=1/1000\nSTART=5000\nEND=64000\ntitle=Cold Open\n" +
		"[CHAPTER]\nTIMEBASE=1/1000\nSTART=64000\nEND=70000\ntitle=Main Title\n"
	if err := os.WriteFile(meta, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "chaptered.mkv")
	cmd := exec.Command("ffmpeg", "-v", "error",
		"-f", "lavfi", "-i", "testsrc=duration=70:size=160x120:rate=5",
		"-i", meta, "-map_metadata", "1",
		"-c:v", "mpeg4", "-an", "-y", out)
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg fixture: %v (%s)", err, b)
	}
	return out
}

// plainFixture generates a real media file with no chapters.
func plainFixture(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not available")
	}
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("ffprobe not available")
	}
	out := filepath.Join(t.TempDir(), "plain.mkv")
	cmd := exec.Command("ffmpeg", "-v", "error",
		"-f", "lavfi", "-i", "testsrc=duration=5:size=160x120:rate=5",
		"-c:v", "mpeg4", "-an", "-y", out)
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg fixture: %v (%s)", err, b)
	}
	return out
}

func TestChaptersServedFromProbe(t *testing.T) {
	path := chapteredFixture(t)
	id := model.NewItemID(model.KindEpisode, "chapter-test-episode")
	srv := New(chapterTestStore(t, id, path), testConfigStore(t), "test")

	want := []int64{0, 50_000_000, 640_000_000} // 0 s, 5 s, 64 s in ticks

	// The anonymous single-item GET.
	code, body := getItem(t, srv, "/Items/"+id, "")
	if code != http.StatusOK {
		t.Fatalf("GET item: status = %d (body: %s)", code, body)
	}
	var ans chaptersAnswer
	if err := json.Unmarshal(body, &ans); err != nil {
		t.Fatalf("undecodable answer: %v", err)
	}
	if len(ans.Chapters) != len(want) {
		t.Fatalf("chapters = %v, want %d entries", ans.Chapters, len(want))
	}
	for i, ticks := range want {
		if ans.Chapters[i].StartPositionTicks != ticks {
			t.Errorf("chapter %d: StartPositionTicks = %d, want %d", i, ans.Chapters[i].StartPositionTicks, ticks)
		}
	}
	if ans.Chapters[2].Name != "Main Title" {
		t.Errorf("chapter 2 name = %q, want %q", ans.Chapters[2].Name, "Main Title")
	}

	// The signed-in single-item GET (the projection the TV
	// app's face reads) carries the same chapters.
	token := signIn(t, srv, "testuser", "")
	code, body = getItem(t, srv, "/Items/"+id, token)
	if code != http.StatusOK {
		t.Fatalf("GET item with token: status = %d (body: %s)", code, body)
	}
	ans = chaptersAnswer{}
	if err := json.Unmarshal(body, &ans); err != nil {
		t.Fatalf("undecodable answer: %v", err)
	}
	if len(ans.Chapters) != len(want) || ans.Chapters[1].StartPositionTicks != want[1] {
		t.Errorf("token answer chapters = %v, want ticks %v", ans.Chapters, want)
	}

	// The stored item itself is never mutated: chapters
	// live on DTO copies only.
	stored, ok := srv.Store.Get(id)
	if !ok {
		t.Fatal("item missing from store")
	}
	if len(stored.Chapters) != 0 {
		t.Errorf("stored item carries %d chapters; DTO enrichment leaked into the catalog", len(stored.Chapters))
	}
}

func TestChaptersAbsentForChapterlessFile(t *testing.T) {
	path := plainFixture(t)
	id := model.NewItemID(model.KindEpisode, "chapterless-episode")
	srv := New(chapterTestStore(t, id, path), testConfigStore(t), "test")

	code, body := getItem(t, srv, "/Items/"+id, "")
	if code != http.StatusOK {
		t.Fatalf("GET item: status = %d (body: %s)", code, body)
	}
	if strings.Contains(string(body), `"Chapters"`) {
		t.Errorf("chapterless file served a Chapters field: %s", body)
	}
}

func TestChaptersProbeFailureStill200(t *testing.T) {
	// A source file ffprobe cannot read at all (not media):
	// the probe fails, the request still answers 200 with
	// no chapters.
	path := filepath.Join(t.TempDir(), "not-media.mkv")
	if err := os.WriteFile(path, []byte("this is not a media file"), 0o644); err != nil {
		t.Fatal(err)
	}
	id := model.NewItemID(model.KindEpisode, "broken-episode")
	srv := New(chapterTestStore(t, id, path), testConfigStore(t), "test")

	code, body := getItem(t, srv, "/Items/"+id, "")
	if code != http.StatusOK {
		t.Fatalf("GET item: status = %d, want 200 (body: %s)", code, body)
	}
	if strings.Contains(string(body), `"Chapters"`) {
		t.Errorf("unreadable file served a Chapters field: %s", body)
	}
}

func TestChaptersCacheProbesOnce(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cached.mkv")
	if err := os.WriteFile(path, []byte("dummy content the hook never reads"), 0o644); err != nil {
		t.Fatal(err)
	}
	id := model.NewItemID(model.KindEpisode, "cached-episode")
	srv := New(chapterTestStore(t, id, path), testConfigStore(t), "test")

	calls := 0
	srv.chapterProbeHook = func(string) []model.Chapter {
		calls++
		// Deliberately unsorted: emission must sort.
		return []model.Chapter{
			{StartPositionTicks: 900_000_000, Name: "Late"},
			{StartPositionTicks: 100_000_000, Name: "Early"},
		}
	}

	for i := 0; i < 2; i++ {
		code, body := getItem(t, srv, "/Items/"+id, "")
		if code != http.StatusOK {
			t.Fatalf("GET %d: status = %d (body: %s)", i, code, body)
		}
		var ans chaptersAnswer
		if err := json.Unmarshal(body, &ans); err != nil {
			t.Fatalf("GET %d: undecodable answer: %v", i, err)
		}
		if len(ans.Chapters) != 2 ||
			ans.Chapters[0].StartPositionTicks != 100_000_000 ||
			ans.Chapters[1].StartPositionTicks != 900_000_000 {
			t.Fatalf("GET %d: chapters = %v, want sorted [100000000 900000000]", i, ans.Chapters)
		}
	}
	if calls != 1 {
		t.Fatalf("probe ran %d times for two GETs of an unchanged file, want 1", calls)
	}

	// A new modtime (the file was replaced) re-probes.
	later := time.Now().Add(2 * time.Hour)
	if err := os.Chtimes(path, later, later); err != nil {
		t.Fatal(err)
	}
	code, _ := getItem(t, srv, "/Items/"+id, "")
	if code != http.StatusOK {
		t.Fatalf("GET after touch: status = %d", code)
	}
	if calls != 2 {
		t.Fatalf("probe ran %d times after the file's modtime changed, want 2", calls)
	}
}

func TestChaptersNotProbedForFilelessItem(t *testing.T) {
	series := &model.Item{
		ID:       model.NewItemID(model.KindSeries, "chapterless-series"),
		Name:     "Chapterless Series",
		Type:     model.KindSeries,
		IsFolder: true,
	}
	store := catalog.New("")
	if err := store.Replace(nil, []*model.Item{series}); err != nil {
		t.Fatal(err)
	}
	srv := New(store, testConfigStore(t), "test")
	calls := 0
	srv.chapterProbeHook = func(string) []model.Chapter {
		calls++
		return []model.Chapter{{StartPositionTicks: 1}}
	}

	code, body := getItem(t, srv, "/Items/"+series.ID, "")
	if code != http.StatusOK {
		t.Fatalf("GET series: status = %d (body: %s)", code, body)
	}
	if calls != 0 {
		t.Errorf("probe ran %d times for an item with no playable file, want 0", calls)
	}
	if strings.Contains(string(body), `"Chapters"`) {
		t.Errorf("fileless item served a Chapters field: %s", body)
	}
}

// Phase 2di: the warm pass runs the full itemServed chain
// per item, so BOTH on-demand probe caches (chapters and
// tech facts) are hot after a restart and post-restart
// item answers are cache hits; a warm pass never re-probes.
func TestWarmChaptersPass(t *testing.T) {
	dir := t.TempDir()
	p1 := filepath.Join(dir, "a.mkv")
	p2 := filepath.Join(dir, "b.mkv")
	for _, p := range []string{p1, p2} {
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mk := func(id, path string) *model.Item {
		return &model.Item{
			ID: id, Name: id, Type: model.KindEpisode, MediaType: "Video",
			MediaSources: []model.MediaSource{{ID: id + "-src", Path: path, Protocol: "File", Container: "mkv"}},
		}
	}
	fileless := &model.Item{ID: "none", Name: "none", Type: model.KindSeries, MediaType: "Video"}
	store := catalog.New("")
	if err := store.Replace(nil, []*model.Item{mk("e1", p1), mk("e2", p2), fileless}); err != nil {
		t.Fatal(err)
	}
	srv := New(store, testConfigStore(t), "test")
	probes := 0
	srv.chapterProbeHook = func(string) []model.Chapter {
		probes++
		return []model.Chapter{{Name: "Main", StartPositionTicks: 0}}
	}
	techProbes := 0
	techfacts.ProbeFunc = func(string) *model.TechInfo {
		techProbes++
		return &model.TechInfo{VideoCodec: "HEVC"}
	}
	defer func() { techfacts.ProbeFunc = nil }()
	srv.warmChaptersPass()
	if probes != 2 {
		t.Fatalf("warm pass chapter-probed %d files, want 2 (fileless skipped)", probes)
	}
	if techProbes != 2 {
		t.Fatalf("warm pass tech-probed %d files, want 2 (fileless skipped)", techProbes)
	}
	// A second pass is all cache hits, both caches.
	srv.warmChaptersPass()
	if probes != 2 || techProbes != 2 {
		t.Fatalf("second warm pass re-probed: chapters %d, tech %d, want 2 and 2", probes, techProbes)
	}
}
