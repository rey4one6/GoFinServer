package server

// Phase 2an: generated episode thumbnails. The proof
// fixture is a small generated library: one bare episode
// (no image anywhere), one episode carrying its own
// sidecar still (never to be overwritten), and one corrupt
// "episode" (a bad file must cost a Failed count, never
// the pass).

import (
	"encoding/json"
	"image"
	_ "image/jpeg"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"gofin/internal/catalog"
	"gofin/internal/model"
	"gofin/internal/scan"
)

// thumbFixture scans a three-episode show into a store and
// returns the server (image cache in a temp dir) plus the
// three episode items: bare, sidecar-imaged, corrupt.
func thumbFixture(t *testing.T) (*Server, *model.Item, *model.Item, *model.Item, string) {
	t.Helper()
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg not available")
	}
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("ffprobe not available")
	}
	root := t.TempDir()
	seasonDir := filepath.Join(root, "The Thumb Show", "Season 1")
	if err := os.MkdirAll(seasonDir, 0o755); err != nil {
		t.Fatal(err)
	}
	mkVideo := func(name string) string {
		p := filepath.Join(seasonDir, name)
		cmd := exec.Command(ffmpeg, "-nostdin", "-v", "error",
			"-f", "lavfi", "-i", "testsrc=duration=30:size=320x180:rate=10",
			"-c:v", "libx264", "-pix_fmt", "yuv420p", "-y", p)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("generate %s: %v\n%s", name, err, out)
		}
		return p
	}
	mkVideo("The Thumb Show S01E01.mp4")
	sidecarVideo := mkVideo("The Thumb Show S01E02.mp4")
	// The sidecar still: a real JPEG beside E02, which local
	// discovery records as its Thumb (and promotes to
	// Primary). The pass must leave it entirely alone.
	sidecar := filepath.Join(seasonDir, "The Thumb Show S01E02-thumb.jpg")
	cmd := exec.Command(ffmpeg, "-nostdin", "-v", "error",
		"-f", "lavfi", "-i", "color=c=red:size=64x36",
		"-frames:v", "1", "-y", sidecar)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("generate sidecar: %v\n%s", err, out)
	}
	_ = sidecarVideo
	if err := os.WriteFile(filepath.Join(seasonDir, "The Thumb Show S01E03.mp4"),
		[]byte("this is not a video file at all"), 0o644); err != nil {
		t.Fatal(err)
	}

	store := catalog.New(filepath.Join(t.TempDir(), "catalog.json"))
	if err := ScanAndLoad(store, []scan.LibraryDef{
		{Name: "Shows", Type: model.CollectionTVShows, Path: root},
	}); err != nil {
		t.Fatal(err)
	}
	var bare, imaged, corrupt *model.Item
	for _, it := range store.All() {
		if it.Type != model.KindEpisode {
			continue
		}
		switch filepath.Base(it.Path) {
		case "The Thumb Show S01E01.mp4":
			bare = it
		case "The Thumb Show S01E02.mp4":
			imaged = it
		case "The Thumb Show S01E03.mp4":
			corrupt = it
		}
	}
	if bare == nil || imaged == nil || corrupt == nil {
		t.Fatalf("fixture scan missed episodes: bare=%v imaged=%v corrupt=%v", bare, imaged, corrupt)
	}
	if len(bare.Images) != 0 {
		t.Fatalf("bare episode unexpectedly imaged: %v", bare.Images)
	}
	if len(imaged.Images) == 0 {
		t.Fatal("sidecar episode lost its discovered image in the scan")
	}
	cacheDir := filepath.Join(t.TempDir(), "images")
	srv := New(store, testConfigStore(t), "test")
	srv.ImageCacheDir = cacheDir
	return srv, bare, imaged, corrupt, cacheDir
}

// TestThumbnailCanvasIsTheStandard pins WO 051: a
// generated capture lands on the exact 640×360 canvas
// whatever the episode's own shape — a 4:3 frame and a
// scope frame both come out 640×360 (fit-and-pad), not
// at source aspect as the pre-WO 051 generator kept them.
func TestThumbnailCanvasIsTheStandard(t *testing.T) {
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg not available")
	}
	dir := t.TempDir()
	for _, size := range []string{"640x480", "1280x544", "320x180"} {
		src := filepath.Join(dir, "src-"+size+".mp4")
		cmd := exec.Command(ffmpeg, "-nostdin", "-v", "error",
			"-f", "lavfi", "-i", "testsrc=duration=30:size="+size+":rate=10",
			"-c:v", "libx264", "-pix_fmt", "yuv420p", "-y", src)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("generate %s: %v\n%s", size, err, out)
		}
		it := &model.Item{ID: "ep-" + size, Type: model.KindEpisode, Path: src, RunTimeTicks: 300_000_000}
		dest := filepath.Join(dir, "thumb-"+size+".jpg")
		if err := extractEpisodeFrame(ffmpeg, it, dest); err != nil {
			t.Fatalf("extract %s: %v", size, err)
		}
		f, err := os.Open(dest)
		if err != nil {
			t.Fatal(err)
		}
		cfg, format, err := image.DecodeConfig(f)
		f.Close()
		if err != nil {
			t.Fatalf("decode capture %s: %v", size, err)
		}
		if format != "jpeg" || cfg.Width != 640 || cfg.Height != 360 {
			t.Errorf("capture from %s = %dx%d %s, want the exact 640x360 jpeg canvas", size, cfg.Width, cfg.Height, format)
		}
	}
}

// TestThumbnailFillUpscalesSmallFrames pins Phase 2cq
// (WO 051 round 4): the generator's scale fills the
// canvas — a frame from a small source is upscaled
// fit-inside, not left native-size in the middle. A
// 4:3 frame lands 480×360 (height-full, pad at the
// sides only); a near-16:9 w500-class frame lands
// full-bleed.
func TestThumbnailFillUpscalesSmallFrames(t *testing.T) {
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg not available")
	}
	dir := t.TempDir()
	gen := func(name, spec string) string {
		src := filepath.Join(dir, name)
		cmd := exec.Command(ffmpeg, "-nostdin", "-v", "error",
			"-f", "lavfi", "-i", spec,
			"-c:v", "libx264", "-pix_fmt", "yuv420p", "-y", src)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("generate %s: %v\n%s", name, err, out)
		}
		return src
	}
	px := func(img image.Image, x, y int) (int, int, int) {
		r, g, b, _ := img.At(x, y).RGBA()
		return int(r >> 8), int(g >> 8), int(b >> 8)
	}
	isPad := func(img image.Image, x, y int) bool {
		r, g, b := px(img, x, y)
		return r < 40 && g < 70 && b < 100 && b > r
	}
	capture := func(src string) image.Image {
		it := &model.Item{ID: "ep-fill", Type: model.KindEpisode, Path: src, RunTimeTicks: 300_000_000}
		dest := filepath.Join(dir, "thumb-"+filepath.Base(src)+".jpg")
		if err := extractEpisodeFrame(ffmpeg, it, dest); err != nil {
			t.Fatalf("extract %s: %v", src, err)
		}
		f, err := os.Open(dest)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		img, _, err := image.Decode(f)
		if err != nil {
			t.Fatalf("decode capture: %v", err)
		}
		if b := img.Bounds(); b.Dx() != 640 || b.Dy() != 360 {
			t.Fatalf("capture = %dx%d, want the exact 640x360 canvas", b.Dx(), b.Dy())
		}
		return img
	}

	// 4:3 solid red at 400×300 → art 480×360 centred:
	// pad at the sides, art at the top edge (height-full).
	img := capture(gen("sd.mp4", "color=c=red:size=400x300:duration=30:rate=10"))
	if !isPad(img, 2, 180) || !isPad(img, 637, 180) {
		t.Error("4:3 capture: side pixels are not the pad tone — art is not centred 480 wide")
	}
	if r, g, b := px(img, 320, 2); !(r > 150 && g < 90 && b < 90) {
		t.Errorf("4:3 capture: top-centre pixel = %d,%d,%d, want the red frame (height-full, upscaled)", r, g, b)
	}
	if r, g, b := px(img, 320, 180); !(r > 150 && g < 90 && b < 90) {
		t.Errorf("4:3 capture: centre pixel = %d,%d,%d, want the red frame", r, g, b)
	}

	// Near-16:9 solid green at 500×282 → full-bleed:
	// art at the left edge and the top edge alike.
	img = capture(gen("w500.mp4", "color=c=green:size=500x282:duration=30:rate=10"))
	if r, g, b := px(img, 2, 180); !(g > 120 && r < 90) {
		t.Errorf("w500 capture: left-edge pixel = %d,%d,%d, want the green frame (full-bleed, upscaled)", r, g, b)
	}
	if r, g, b := px(img, 320, 2); !(g > 120 && r < 90) {
		t.Errorf("w500 capture: top-centre pixel = %d,%d,%d, want the green frame (full-bleed)", r, g, b)
	}
}

func TestThumbnailPassGeneratesServesAndIsIdempotent(t *testing.T) {
	srv, bare, imaged, corrupt, cacheDir := thumbFixture(t)

	stats := srv.GenerateEpisodeThumbnails()
	if stats.Considered != 3 {
		t.Errorf("Considered = %d, want 3", stats.Considered)
	}
	if stats.Generated != 1 {
		t.Errorf("Generated = %d, want 1 (the bare episode)", stats.Generated)
	}
	if stats.Failed != 1 {
		t.Errorf("Failed = %d, want 1 (the corrupt file, isolated)", stats.Failed)
	}
	if stats.Skipped != 1 {
		t.Errorf("Skipped = %d, want 1 (the sidecar-imaged episode)", stats.Skipped)
	}

	// The bare episode now carries Primary + Thumb refs to
	// the one generated file in the image cache.
	dest := filepath.Join(cacheDir, bare.ID, "thumb.jpg")
	primary, ok := bare.ImageByType(model.ImagePrimary, 0)
	if !ok || primary.Path != dest {
		t.Fatalf("bare episode Primary = %+v (ok=%v), want the cache thumbnail", primary, ok)
	}
	thumb, ok := bare.ImageByType(model.ImageThumb, 0)
	if !ok || thumb.Path != dest {
		t.Fatalf("bare episode Thumb = %+v (ok=%v), want the same cache file", thumb, ok)
	}
	data, err := os.ReadFile(dest)
	if err != nil {
		t.Fatalf("generated thumbnail not on disk: %v", err)
	}
	if len(data) < 2 || data[0] != 0xFF || data[1] != 0xD8 {
		t.Errorf("generated file is not a JPEG (first bytes % x)", data[:min(4, len(data))])
	}

	// The sidecar episode was left entirely alone: refs
	// still point at its own file, and no cache entry was
	// made for it.
	for _, img := range imaged.Images {
		if img.Path == filepath.Join(cacheDir, imaged.ID, "thumb.jpg") {
			t.Errorf("sidecar episode was re-imaged into the cache: %+v", img)
		}
	}
	if _, err := os.Stat(filepath.Join(cacheDir, imaged.ID)); !os.IsNotExist(err) {
		t.Errorf("cache dir created for the already-imaged episode")
	}
	if len(corrupt.Images) != 0 {
		t.Errorf("corrupt episode gained images: %v", corrupt.Images)
	}

	// The existing image routes serve the generated file,
	// both types.
	for _, imageType := range []string{"Primary", "Thumb"} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/Items/"+bare.ID+"/Images/"+imageType, nil)
		srv.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET Images/%s = %d, want 200", imageType, rec.Code)
		}
		if ct := rec.Header().Get("Content-Type"); ct != "image/jpeg" {
			t.Errorf("GET Images/%s Content-Type = %q, want image/jpeg", imageType, ct)
		}
		if rec.Body.Len() != len(data) {
			t.Errorf("GET Images/%s served %d bytes, want %d", imageType, rec.Body.Len(), len(data))
		}
	}

	// Second run: a no-op. Nothing generated, the file's
	// mtime untouched, the corrupt file fails again without
	// consequence.
	before, err := os.Stat(dest)
	if err != nil {
		t.Fatal(err)
	}
	stats = srv.GenerateEpisodeThumbnails()
	if stats.Generated != 0 || stats.Reused != 0 {
		t.Errorf("second pass Generated=%d Reused=%d, want 0/0 (all skipped)", stats.Generated, stats.Reused)
	}
	after, err := os.Stat(dest)
	if err != nil {
		t.Fatal(err)
	}
	if !after.ModTime().Equal(before.ModTime()) {
		t.Error("second pass rewrote the thumbnail file")
	}
}

// TestThumbnailPassReusesCacheAfterRescan pins the rescan
// contract: a rescan rebuilds items from local discovery
// (dropping the generated refs), and the next pass
// re-attaches the cache file without re-extracting it.
func TestThumbnailPassReusesCacheAfterRescan(t *testing.T) {
	srv, bare, _, _, cacheDir := thumbFixture(t)
	if stats := srv.GenerateEpisodeThumbnails(); stats.Generated != 1 {
		t.Fatalf("first pass Generated = %d, want 1", stats.Generated)
	}
	dest := filepath.Join(cacheDir, bare.ID, "thumb.jpg")
	before, err := os.Stat(dest)
	if err != nil {
		t.Fatal(err)
	}

	// Simulate the rescan: strip the generated refs, as a
	// fresh scan of the same library would produce.
	bare.SetImages(nil)
	stats := srv.GenerateEpisodeThumbnails()
	if stats.Reused != 1 || stats.Generated != 0 {
		t.Errorf("post-rescan pass Reused=%d Generated=%d, want 1/0", stats.Reused, stats.Generated)
	}
	if _, ok := bare.ImageByType(model.ImagePrimary, 0); !ok {
		t.Error("reused thumbnail not re-attached as Primary")
	}
	after, err := os.Stat(dest)
	if err != nil {
		t.Fatal(err)
	}
	if !after.ModTime().Equal(before.ModTime()) {
		t.Error("reuse re-extracted the frame (file rewritten)")
	}
}

func TestThumbnailRouteRunsThePass(t *testing.T) {
	srv, bare, _, _, _ := thumbFixture(t)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/Library/Thumbnails", nil)
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /Library/Thumbnails = %d, want 200", rec.Code)
	}
	var stats ThumbnailStats
	if err := json.Unmarshal(rec.Body.Bytes(), &stats); err != nil {
		t.Fatalf("route answer is not the stats JSON: %v", err)
	}
	if stats.Generated != 1 {
		t.Errorf("route pass Generated = %d, want 1", stats.Generated)
	}
	if _, ok := bare.ImageByType(model.ImageThumb, 0); !ok {
		t.Error("route pass did not record the thumbnail")
	}
}

func TestThumbnailOffsetIsJellyfinsRule(t *testing.T) {
	// 10% of the runtime when known (an hour-long episode
	// is grabbed six minutes in), 10 seconds when not.
	hour := model.TicksFromDuration(time.Hour)
	if got := thumbnailOffset(hour); got.String() != "6m0s" {
		t.Errorf("offset(hour) = %v, want 6m0s", got)
	}
	if got := thumbnailOffset(0); got.String() != "10s" {
		t.Errorf("offset(0) = %v, want 10s", got)
	}
}
