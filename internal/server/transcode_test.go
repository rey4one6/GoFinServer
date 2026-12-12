package server

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"

	"gofin/internal/catalog"
	"gofin/internal/config"
	"gofin/internal/model"
	"gofin/internal/scan"
)

// testTranscodePlan is the fixed Phase 2w plan the exact
// arg-slice tests are built against.
var testTranscodePlan = encodePlan{videoBitrate: 8_000_000, audioBitrate: 256_000, profile: "high", level: 40}

func TestCPUTranscodeArgs(t *testing.T) {
	want := []string{
		"-hide_banner", "-loglevel", "error",
		"-i", "input.mkv",
		"-map", "0:v:0", "-map", "0:a:0?",
		"-c:v", "libx264", "-pix_fmt", "yuv420p",
		// Phase 2w: GetVideoQualityParam's libx264 shape —
		// encoder param, bitrate param (no -b:v), forced
		// profile/level.
		"-preset", "veryfast", "-crf", "23",
		"-maxrate", "8000000", "-bufsize", "16000000",
		"-profile:v:0", "high", "-level", "40",
		// Phase 2x: the colour forcing — libx264 takes its
		// VUI colour from its own parameter layer, so the
		// BT.709 declaration rides in -x264-params.
		"-x264-params", "colorprim=bt709:transfer=bt709:colormatrix=bt709",
		"-c:a", "aac", "-b:a", "256000",
		"-movflags", "frag_keyframe+empty_moov+default_base_moof",
		"-f", "mp4", "pipe:1",
	}
	if got := cpuTranscodeArgs("input.mkv", testTranscodePlan); !slices.Equal(got, want) {
		t.Errorf("cpuTranscodeArgs = %q, want %q", got, want)
	}
}

func TestVaapiTranscodeArgs(t *testing.T) {
	want := []string{
		"-hide_banner", "-loglevel", "error",
		"-init_hw_device", "vaapi=va:/dev/dri/renderD128,driver=iHD",
		"-filter_hw_device", "va",
		"-hwaccel", "vaapi", "-hwaccel_device", "va", "-hwaccel_output_format", "vaapi",
		"-i", "input.mkv",
		"-map", "0:v:0", "-map", "0:a:0?",
		"-vf", "scale_vaapi=format=nv12:out_color_primaries=bt709:out_color_transfer=bt709:out_color_matrix=bt709",
		"-c:v", "h264_vaapi",
		// Phase 2w: GetVideoBitrateParam's VA-API branch,
		// verbatim, plus the forced profile/level.
		"-rc_mode", "VBR", "-b:v", "8000000", "-maxrate", "8000000", "-bufsize", "16000000",
		"-profile:v:0", "high", "-level", "40",
		// Phase 2y: NO codec-context colour options follow
		// — the BT.709 declaration rides in the scale
		// filter's out_color_* surface stamps above (see
		// the absence pin below).
		"-c:a", "aac", "-b:a", "256000",
		"-movflags", "frag_keyframe+empty_moov+default_base_moof",
		"-f", "mp4", "pipe:1",
	}
	got := vaapiTranscodeArgs("input.mkv", "/dev/dri/renderD128", testTranscodePlan)
	if !slices.Equal(got, want) {
		t.Errorf("vaapiTranscodeArgs = %q, want %q", got, want)
	}
	// Phase 2y pin: the codec-context colour triple must
	// stay ABSENT from the VA-API list. Phase 2x carried
	// it here; live on the GoFin VM's GPU it made h264_vaapi
	// terminate instantly with -22 (Invalid argument),
	// zero frames, and the session fell back to CPU —
	// The bisection (removing only the triple let
	// the VA-API encode run at 5.8× realtime, its SPS
	// tracing 1/1/1 via the filter mechanisms alone).
	for _, tok := range []string{"-color_primaries", "-color_trc", "-colorspace"} {
		if slices.Contains(got, tok) {
			t.Errorf("vaapi args carry %s (Phase 2y: h264_vaapi rejects the codec-context colour triple with -22)", tok)
		}
	}
}

func TestVaapiFallsBackToCPU(t *testing.T) {
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg not on PATH")
	}

	// Generate a real tiny clip.
	dir := t.TempDir()
	clipPath := filepath.Join(dir, "Fallback Test Movie (2024).mp4")
	gen := exec.Command(ffmpeg,
		"-hide_banner", "-loglevel", "error",
		"-f", "lavfi", "-i", "testsrc=duration=1:size=320x240:rate=10",
		"-c:v", "libx264", "-pix_fmt", "yuv420p",
		clipPath,
	)
	if out, err := gen.CombinedOutput(); err != nil {
		t.Fatalf("generate test clip: %v: %s", err, out)
	}

	// Scan it into a catalog the way buildTestStore does.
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

	cfg := testConfigStore(t)
	settings := cfg.Get()
	settings.HardwareAcceleration = config.HWAccelVAAPI
	settings.VaapiDevice = "/dev/dri/renderD999-does-not-exist"
	if err := cfg.Update(settings); err != nil {
		t.Fatal(err)
	}
	srv := New(store, cfg, "test")
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest("GET", "/Videos/"+movieID+"/stream?static=false", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body: %s)", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "video/mp4" {
		t.Errorf("Content-Type = %q, want video/mp4", ct)
	}
	body := rec.Body.Bytes()
	if len(body) < 8 || !bytes.Equal(body[4:8], []byte("ftyp")) {
		head := body
		if len(head) > 16 {
			head = head[:16]
		}
		t.Errorf("body does not look like MP4: first bytes %q", head)
	}
}
