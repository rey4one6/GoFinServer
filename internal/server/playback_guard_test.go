package server

import (
	"bytes"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"gofin/internal/catalog"
	"gofin/internal/model"
	"gofin/internal/scan"
)

// Phase 2ax — the playback guard: a browser client is never
// served a raw file it cannot decode. These tests pin the
// decision (the rule matrix), the routing (a guarded static
// ask reaches the transcode path, never the raw file), the
// end-to-end result (a playable MP4 at the same URL), and
// the untouched lanes (playable sources and non-browser
// clients direct-play exactly as before).

// chromeUA is a desktop Chrome user agent — the browser
// shape of the 2026-11-25 Broly fault's client class.
const chromeUA = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36"

// kodiUA is Kodi 21.2's user agent on Android TV — the
// shape Kodi's player (and so JellyCon playback) sends.
const kodiUA = "Kodi/21.2 (Linux; Android 12; BRAVIA 4K GB ATV3 Build/SP1A.210812.016) App_Bitness/64 Version/21.2-Git:20250201-6e29708543"

// buildGuardStore creates a one-movie catalog over a file
// with a known byte pattern, with the given video codec
// injected as the source's probed stream (the scanner runs
// unprobed, the way buildTestStore does; the container
// comes from the file extension, as in production).
func buildGuardStore(t *testing.T, filename, videoCodec string) (*catalog.Store, []byte, string) {
	t.Helper()
	dir := t.TempDir()
	content := make([]byte, 100_000)
	for i := range content {
		content[i] = byte(i % 251)
	}
	path := filepath.Join(dir, filename)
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
	var movieID string
	for _, it := range items {
		if it.Type == model.KindMovie {
			movieID = it.ID
			it.MediaSources[0].MediaStreams = []model.MediaStream{
				{Type: "Video", Index: 0, Codec: videoCodec, Width: 1920, Height: 1080, IsDefault: true},
				{Type: "Audio", Index: 1, Codec: "aac", Channels: 6, IsDefault: true},
			}
		}
	}
	if movieID == "" {
		t.Fatal("no movie scanned")
	}
	if err := store.Replace([]*model.Item{lib}, items); err != nil {
		t.Fatal(err)
	}
	return store, content, movieID
}

func guardSource(container, codec string) (*model.Item, model.MediaSource) {
	it := &model.Item{Container: container}
	src := model.MediaSource{
		Container: container,
		MediaStreams: []model.MediaStream{
			{Type: "Video", Index: 0, Codec: codec},
			{Type: "Audio", Index: 1, Codec: "aac"},
		},
	}
	return it, src
}

func TestBrowserUnplayableMatrix(t *testing.T) {
	cases := []struct {
		name      string
		ua        string
		container string
		codec     string
		want      bool
		wantLabel string
	}{
		// The fault itself: browser + HEVC in MKV.
		{"browser hevc/mkv", chromeUA, "mkv", "hevc", true, "mkv/hevc"},
		{"browser h265/mkv", chromeUA, "mkv", "h265", true, "mkv/h265"},
		// The container rule: any codec in a non-web wrapper.
		{"browser h264/mkv", chromeUA, "mkv", "h264", true, "mkv/h264"},
		{"browser unprobed/mkv", chromeUA, "mkv", "", true, "mkv"},
		{"browser h264/mov", chromeUA, "mov", "h264", true, "mov/h264"},
		{"browser hevc/ts", chromeUA, "ts", "hevc", true, "ts/hevc"},
		{"browser hevc/m2ts", chromeUA, "m2ts", "hevc", true, "m2ts/hevc"},
		{"browser aac/mka", chromeUA, "mka", "", true, "mka"},
		// The HEVC rule outside the MP4 family, web wrapper
		// or not.
		{"browser hevc/webm", chromeUA, "webm", "hevc", true, "webm/hevc"},
		// Playable shapes keep direct play.
		{"browser h264/mp4", chromeUA, "mp4", "h264", false, ""},
		{"browser hevc/mp4", chromeUA, "mp4", "hevc", false, ""},
		{"browser hevc/m4v", chromeUA, "m4v", "hevc", false, ""},
		{"browser vp9/webm", chromeUA, "webm", "vp9", false, ""},
		{"browser unprobed/mp4", chromeUA, "mp4", "", false, ""},
		// Unlisted combos keep today's behaviour.
		{"browser wmv3/wmv", chromeUA, "wmv", "wmv3", false, ""},
		{"browser hevc/no container", chromeUA, "", "hevc", false, ""},
		// Non-browser clients are never guarded.
		{"kodi hevc/mkv", kodiUA, "mkv", "hevc", false, ""},
		{"vlc hevc/mkv", "VLC/3.0.20 LibVLC/3.0.20", "mkv", "hevc", false, ""},
		{"no ua hevc/mkv", "", "mkv", "hevc", false, ""},
	}
	for _, c := range cases {
		it, src := guardSource(c.container, c.codec)
		label, got := browserUnplayable(c.ua, it, src)
		if got != c.want {
			t.Errorf("%s: browserUnplayable = %v, want %v", c.name, got, c.want)
		}
		if c.want && label != c.wantLabel {
			t.Errorf("%s: label = %q, want %q", c.name, label, c.wantLabel)
		}
	}
}

// TestPlaybackGuardRoutesBrowserToTranscode is case (a) at
// the HTTP surface, with the decision log pinned (case f):
// a browser's static ask for the Broly shape must reach the
// transcode path — with transcoding disabled that path
// answers 501, where direct play would have served the raw
// file with 200.
func TestPlaybackGuardRoutesBrowserToTranscode(t *testing.T) {
	store, content, movieID := buildGuardStore(t, "Dragon Ball Super Broly (2018).mkv", "hevc")
	cfg := testConfigStore(t)
	settings := cfg.Get()
	settings.TranscodingEnabled = false
	if err := cfg.Update(settings); err != nil {
		t.Fatal(err)
	}
	srv := New(store, cfg, "test")

	var logBuf bytes.Buffer
	log.SetOutput(&logBuf)
	defer log.SetOutput(os.Stderr)

	req := httptest.NewRequest("GET", "/Videos/"+movieID+"/stream?static=true", nil)
	req.Header.Set("User-Agent", chromeUA)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotImplemented {
		t.Fatalf("guarded static ask: status = %d, want 501 (the transcode path's transcoding-disabled answer)", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "Transcoding is disabled in Settings") {
		t.Errorf("body = %q, want the transcode path's disabled message", rec.Body.String())
	}
	if bytes.Equal(rec.Body.Bytes(), content) {
		t.Error("the raw file was served to a browser for an unplayable source")
	}
	wantLog := "playback decision for " + movieID + ": Transcode (reason: static ask from a browser for an unplayable source — mkv/hevc)"
	if !strings.Contains(logBuf.String(), wantLog) {
		t.Errorf("decision log missing the guard's line:\nwant substring: %s\ngot log: %s", wantLog, logBuf.String())
	}
}

// TestPlaybackGuardTranscodesEndToEnd: with a real clip and
// transcoding on, the guarded ask returns the progressive
// MP4 at the very URL that asked for the file itself.
func TestPlaybackGuardTranscodesEndToEnd(t *testing.T) {
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg not on PATH")
	}
	dir := t.TempDir()
	clipPath := filepath.Join(dir, "Guard Clip (2026).mkv")
	gen := exec.Command(ffmpeg,
		"-hide_banner", "-loglevel", "error",
		"-f", "lavfi", "-i", "testsrc=duration=1:size=320x240:rate=10",
		"-c:v", "libx264", "-pix_fmt", "yuv420p",
		clipPath,
	)
	if out, err := gen.CombinedOutput(); err != nil {
		t.Fatalf("generate test clip: %v: %s", err, out)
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
			it.MediaSources[0].MediaStreams = []model.MediaStream{
				{Type: "Video", Index: 0, Codec: "h264", Width: 320, Height: 240, IsDefault: true},
			}
		}
	}
	if movieID == "" {
		t.Fatal("no movie scanned")
	}
	srv := New(store, testConfigStore(t), "test")
	req := httptest.NewRequest("GET", "/Videos/"+movieID+"/stream?static=true", nil)
	req.Header.Set("User-Agent", chromeUA)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body: %s)", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "video/mp4" {
		t.Errorf("Content-Type = %q, want video/mp4 (the transcode, not the MKV)", ct)
	}
	body := rec.Body.Bytes()
	if len(body) < 8 || !bytes.Equal(body[4:8], []byte("ftyp")) {
		t.Errorf("body does not look like MP4: first bytes %q", body[:min(16, len(body))])
	}
}

// TestPlaybackGuardLeavesOthersAlone pins cases (b)–(e):
// playable sources and non-browser clients get the file
// itself, byte for byte, exactly as before the guard.
func TestPlaybackGuardLeavesOthersAlone(t *testing.T) {
	cases := []struct {
		name     string
		filename string
		codec    string
		ua       string
	}{
		{"browser h264/mp4", "Guard Movie (2024).mp4", "h264", chromeUA},
		{"browser hevc/mp4", "Guard Movie (2024).mp4", "hevc", chromeUA},
		{"kodi hevc/mkv", "Dragon Ball Super Broly (2018).mkv", "hevc", kodiUA},
		{"no ua hevc/mkv", "Dragon Ball Super Broly (2018).mkv", "hevc", ""},
	}
	for _, c := range cases {
		store, content, movieID := buildGuardStore(t, c.filename, c.codec)
		srv := New(store, testConfigStore(t), "test")
		req := httptest.NewRequest("GET", "/Videos/"+movieID+"/stream?static=true", nil)
		if c.ua != "" {
			req.Header.Set("User-Agent", c.ua)
		}
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Errorf("%s: status = %d, want 200", c.name, rec.Code)
		}
		if !bytes.Equal(rec.Body.Bytes(), content) {
			t.Errorf("%s: body is not the file itself, byte for byte", c.name)
		}
	}
}
