package server

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"gofin/internal/catalog"
	"gofin/internal/model"
)

// buildHLSStore hand-builds a one-item catalog for the HLS
// tests: the scanned testdata has ProbeMedia off / zero
// runtimes, and the playlist is computed from the runtime, so
// the runtime cases are constructed directly. The item's media
// source points at mediaPath (which need not exist for the
// playlist-only tests — session start is asynchronous and the
// generated playlist is served regardless).
func buildHLSStore(t *testing.T, id, mediaPath string, runtimeTicks int64, bitrate int) *catalog.Store {
	t.Helper()
	it := &model.Item{
		ID:           id,
		Name:         "HLS Test Film",
		Type:         model.KindMovie,
		Container:    "mkv",
		RunTimeTicks: runtimeTicks,
		MediaSources: []model.MediaSource{{
			ID:                  id + "-src",
			Path:                mediaPath,
			Protocol:            "File",
			Container:           "mkv",
			RunTimeTicks:        runtimeTicks,
			Bitrate:             bitrate,
			SupportsDirectPlay:  true,
			SupportsTranscoding: true,
		}},
	}
	store := catalog.New("")
	if err := store.Replace(nil, []*model.Item{it}); err != nil {
		t.Fatal(err)
	}
	return store
}

func newHLSServer(t *testing.T, store *catalog.Store) *Server {
	t.Helper()
	srv := New(store, testConfigStore(t), "test")
	srv.TranscodeDir = t.TempDir()
	// Phase 2ao: drain the server's HLS sessions before
	// the TempDir cleanup runs (cleanups run LIFO, and
	// this is registered after t.TempDir above). A
	// session's background ffmpeg — or its runner's next
	// attempt resetting the session dir — can otherwise
	// write into the transcode TempDir while RemoveAll
	// is emptying it: the intermittent "TempDir RemoveAll
	// cleanup: directory not empty" failure the Phase 2aj
	// evidence records against the playlist tests, whose
	// assertions had all passed. The teardown mirrors
	// reapHLSSessions (mark reaped, kill), then waits for
	// each runner goroutine to exit, after which no code
	// path writes to a session dir.
	t.Cleanup(func() {
		srv.hlsMu.Lock()
		sessions := make([]*hlsSession, 0, len(srv.hlsSessions))
		for _, sess := range srv.hlsSessions {
			sessions = append(sessions, sess)
		}
		srv.hlsMu.Unlock()
		for _, sess := range sessions {
			sess.mu.Lock()
			sess.reaped = true
			cmd := sess.cmd
			sess.mu.Unlock()
			if cmd != nil && cmd.Process != nil {
				_ = cmd.Process.Kill()
			}
		}
		for _, sess := range sessions {
			select {
			case <-sess.finished:
			case <-time.After(10 * time.Second):
			}
		}
	})
	return srv
}

func get(t *testing.T, srv *Server, url string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest("GET", url, nil))
	return rec
}

// extinfValues extracts the #EXTINF durations from a media
// playlist body, in order.
func extinfValues(t *testing.T, body string) []float64 {
	t.Helper()
	var out []float64
	for _, line := range strings.Split(body, "\n") {
		if !strings.HasPrefix(line, "#EXTINF:") {
			continue
		}
		// The line is "#EXTINF:<seconds>, nodesc" (Phase 2w:
		// CreateMainPlaylist's literal title suffix).
		v, err := strconv.ParseFloat(strings.Split(strings.TrimPrefix(line, "#EXTINF:"), ",")[0], 64)
		if err != nil {
			t.Fatalf("unparsable EXTINF line %q: %v", line, err)
		}
		out = append(out, v)
	}
	return out
}

func TestSegmentLengths(t *testing.T) {
	sec := int64(10_000_000)
	cases := []struct {
		ticks int64
		want  []float64
	}{
		{20 * sec, []float64{3, 3, 3, 3, 3, 3, 2}},
		{12 * sec, []float64{3, 3, 3, 3}},
		{6 * sec, []float64{3, 3}},
		{3 * sec, []float64{3}},
		{2 * sec, []float64{2}},
		{0, nil},
	}
	for _, c := range cases {
		if got := segmentLengths(c.ticks); !slices.Equal(got, c.want) {
			t.Errorf("segmentLengths(%d) = %v, want %v", c.ticks, got, c.want)
		}
	}
}

// buildHLSStoreWithStreams is buildHLSStore with a probed
// stream list on the media source — the catalogue shape a
// real scan produces, which the encode plan reads.
func buildHLSStoreWithStreams(t *testing.T, id, mediaPath string, runtimeTicks int64, srcBitrate int, streams []model.MediaStream) *catalog.Store {
	t.Helper()
	it := &model.Item{
		ID:           id,
		Name:         "HLS Test Film",
		Type:         model.KindMovie,
		Container:    "mkv",
		RunTimeTicks: runtimeTicks,
		MediaSources: []model.MediaSource{{
			ID:                  id + "-src",
			Path:                mediaPath,
			Protocol:            "File",
			Container:           "mkv",
			RunTimeTicks:        runtimeTicks,
			Bitrate:             srcBitrate,
			SupportsDirectPlay:  true,
			SupportsTranscoding: true,
			MediaStreams:        streams,
		}},
	}
	store := catalog.New("")
	if err := store.Replace(nil, []*model.Item{it}); err != nil {
		t.Fatal(err)
	}
	return store
}

// TestHLSMasterPlaylist pins the Phase 2w computed master:
// every field is derived from the encode plan (which the
// encode itself is controlled to), in DynamicHlsHelper's
// AppendPlaylist shape — never a constant.
func TestHLSMasterPlaylist(t *testing.T) {
	// The Dune shape: 1920x960 @ 23.976 HEVC, video bitrate
	// 5190286, EAC3 5.1 audio. The plan: N = 5190286, audio
	// (6 in, 2 out) = 256000, total 5446286 — the bake-off's
	// all-Jellyfin rendition declared exactly this — level
	// 40 from the level table, High profile.
	store := buildHLSStoreWithStreams(t, "hls-master", "/nonexistent/film.mkv",
		model.TicksFromDuration(20*time.Second), 5_830_286,
		[]model.MediaStream{
			{Type: "Video", Index: 0, Codec: "hevc", Width: 1920, Height: 960, BitRate: 5_190_286, RealFrameRate: 24000.0 / 1001.0},
			{Type: "Audio", Index: 1, Codec: "eac3", Channels: 6, BitRate: 640_000},
		})
	srv := newHLSServer(t, store)
	rec := get(t, srv, "/Videos/hls-master/master.m3u8")
	if rec.Code != http.StatusOK {
		t.Fatalf("master.m3u8 status = %d, want 200 (%s)", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/vnd.apple.mpegurl" {
		t.Errorf("master Content-Type = %q, want application/vnd.apple.mpegurl", ct)
	}
	body := rec.Body.String()
	if !strings.HasPrefix(body, "#EXTM3U\n") {
		t.Errorf("master playlist does not start with #EXTM3U: %q", body)
	}
	for _, want := range []string{
		`#EXT-X-STREAM-INF:BANDWIDTH=5446286,AVERAGE-BANDWIDTH=5446286,VIDEO-RANGE=SDR,CODECS="avc1.640028,mp4a.40.2",RESOLUTION=1920x960,FRAME-RATE=23.976`,
		"\nmain.m3u8\n",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("master playlist missing %q (body: %q)", want, body)
		}
	}

	// Different source properties must change the string:
	// 720p59.94 at 12 Mbps with stereo audio — level 32 by
	// the table (macroblock rate), so a different CODECS,
	// total, RESOLUTION and FRAME-RATE.
	store = buildHLSStoreWithStreams(t, "hls-master-720", "/nonexistent/film.mkv",
		model.TicksFromDuration(20*time.Second), 12_192_000,
		[]model.MediaStream{
			{Type: "Video", Index: 0, Codec: "h264", Width: 1280, Height: 720, BitRate: 12_000_000, RealFrameRate: 60000.0 / 1001.0},
			{Type: "Audio", Index: 1, Codec: "aac", Channels: 2, BitRate: 192_000},
		})
	srv = newHLSServer(t, store)
	rec = get(t, srv, "/Videos/hls-master-720/master.m3u8")
	if rec.Code != http.StatusOK {
		t.Fatalf("master (720p) status = %d", rec.Code)
	}
	want720 := `#EXT-X-STREAM-INF:BANDWIDTH=12256000,AVERAGE-BANDWIDTH=12256000,VIDEO-RANGE=SDR,CODECS="avc1.640020,mp4a.40.2",RESOLUTION=1280x720,FRAME-RATE=59.94`
	if !strings.Contains(rec.Body.String(), want720) {
		t.Errorf("720p master missing %q (body: %q)", want720, rec.Body.String())
	}

	// A bare source (no probed streams): the bitrate falls
	// back to the source's overall bitrate, the level to
	// Jellyfin's 41 fallback, and RESOLUTION / FRAME-RATE /
	// the audio codec are omitted — the fields are computed,
	// so absent inputs give absent fields, not constants.
	store = buildHLSStore(t, "hls-master-bare", "/nonexistent/film.mkv", model.TicksFromDuration(20*time.Second), 8_000_000)
	srv = newHLSServer(t, store)
	rec = get(t, srv, "/Videos/hls-master-bare/master.m3u8")
	if rec.Code != http.StatusOK {
		t.Fatalf("master (bare) status = %d", rec.Code)
	}
	body = rec.Body.String()
	if want := `#EXT-X-STREAM-INF:BANDWIDTH=8000000,AVERAGE-BANDWIDTH=8000000,VIDEO-RANGE=SDR,CODECS="avc1.640029"`; !strings.Contains(body, want) {
		t.Errorf("bare master missing %q (body: %q)", want, body)
	}
	for _, absent := range []string{"RESOLUTION=", "FRAME-RATE=", "mp4a"} {
		if strings.Contains(body, absent) {
			t.Errorf("bare master should omit %q (body: %q)", absent, body)
		}
	}

	// No bitrate anywhere: the standing default stands in.
	store = buildHLSStore(t, "hls-master-default", "/nonexistent/film.mkv", model.TicksFromDuration(20*time.Second), 0)
	srv = newHLSServer(t, store)
	rec = get(t, srv, "/Videos/hls-master-default/master.m3u8")
	if rec.Code != http.StatusOK {
		t.Fatalf("master (no bitrate) status = %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "BANDWIDTH=5000000,AVERAGE-BANDWIDTH=5000000") {
		t.Errorf("master without source bitrate = %q, want BANDWIDTH=5000000", rec.Body.String())
	}
}

func TestHLSMainPlaylist(t *testing.T) {
	store := buildHLSStore(t, "hls-main", "/nonexistent/film.mkv", model.TicksFromDuration(20*time.Second), 0)
	srv := newHLSServer(t, store)
	rec := get(t, srv, "/Videos/hls-main/main.m3u8")
	if rec.Code != http.StatusOK {
		t.Fatalf("main.m3u8 status = %d, want 200 (%s)", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/vnd.apple.mpegurl" {
		t.Errorf("main Content-Type = %q, want application/vnd.apple.mpegurl", ct)
	}
	body := rec.Body.String()
	for _, want := range []string{
		"#EXTM3U\n",
		"#EXT-X-PLAYLIST-TYPE:VOD\n",
		"#EXT-X-VERSION:3\n",
		// Phase 2v: TARGETDURATION is the ceiling of the
		// longest segment ffmpeg will actually produce —
		// nominal 3s plus the audio-tail overshoot (measured
		// 6.021–6.027s against the old 6s nominal) — so 4,
		// not the nominal-only 3 the real segments already
		// exceeded.
		"#EXT-X-TARGETDURATION:4\n",
		"#EXT-X-MEDIA-SEQUENCE:0\n",
		"#EXT-X-ENDLIST\n",
		"hls/seg0.ts\n",
		"hls/seg3.ts\n",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("main playlist missing %q (body:\n%s)", want, body)
		}
	}
	// 20s at 3s segments: 3+3+3+3+3+3+2.
	if got, want := extinfValues(t, body), []float64{3, 3, 3, 3, 3, 3, 2}; !slices.Equal(got, want) {
		t.Errorf("EXTINF values = %v, want %v", got, want)
	}

	// An exact-multiple runtime has no remainder segment.
	store = buildHLSStore(t, "hls-main-exact", "/nonexistent/film.mkv", model.TicksFromDuration(12*time.Second), 0)
	srv = newHLSServer(t, store)
	rec = get(t, srv, "/Videos/hls-main-exact/main.m3u8")
	if rec.Code != http.StatusOK {
		t.Fatalf("main (exact) status = %d", rec.Code)
	}
	body = rec.Body.String()
	if got, want := extinfValues(t, body), []float64{3, 3, 3, 3}; !slices.Equal(got, want) {
		t.Errorf("exact-multiple EXTINF values = %v, want %v", got, want)
	}
	if strings.Contains(body, "seg4.ts") {
		t.Errorf("exact-multiple playlist has a remainder segment:\n%s", body)
	}

	// A sub-segment runtime: one 2s segment. Its ceiling is
	// already above the nominal (Ceil(2.05) = 3), so the
	// overshoot allowance changes nothing here.
	store = buildHLSStore(t, "hls-main-short", "/nonexistent/film.mkv", model.TicksFromDuration(2*time.Second), 0)
	srv = newHLSServer(t, store)
	rec = get(t, srv, "/Videos/hls-main-short/main.m3u8")
	if rec.Code != http.StatusOK {
		t.Fatalf("main (short) status = %d", rec.Code)
	}
	body = rec.Body.String()
	if !strings.Contains(body, "#EXT-X-TARGETDURATION:3\n") {
		t.Errorf("short playlist TARGETDURATION wrong (body:\n%s)", body)
	}
	if got, want := extinfValues(t, body), []float64{2}; !slices.Equal(got, want) {
		t.Errorf("short EXTINF values = %v, want %v", got, want)
	}
}

func TestHLSRouteGates(t *testing.T) {
	// Unknown item -> 404 on both playlists.
	store := buildHLSStore(t, "hls-gates", "/nonexistent/film.mkv", model.TicksFromDuration(20*time.Second), 0)
	srv := newHLSServer(t, store)
	for _, url := range []string{"/Videos/nope/master.m3u8", "/Videos/nope/main.m3u8", "/Videos/nope/hls/seg0.ts"} {
		if rec := get(t, srv, url); rec.Code != http.StatusNotFound {
			t.Errorf("GET %s: %d, want 404", url, rec.Code)
		}
	}

	// Zero runtime -> 501 (the playlist cannot be computed).
	store = buildHLSStore(t, "hls-noruntime", "/nonexistent/film.mkv", 0, 0)
	srv = newHLSServer(t, store)
	for _, url := range []string{"/Videos/hls-noruntime/master.m3u8", "/Videos/hls-noruntime/main.m3u8"} {
		rec := get(t, srv, url)
		if rec.Code != http.StatusNotImplemented {
			t.Errorf("GET %s (zero runtime): %d, want 501", url, rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "runtime is unknown") {
			t.Errorf("GET %s zero-runtime body = %q", url, rec.Body.String())
		}
	}

	// Transcoding disabled -> 501 on both playlists and segments.
	store = buildHLSStore(t, "hls-disabled", "/nonexistent/film.mkv", model.TicksFromDuration(20*time.Second), 0)
	cfg := testConfigStore(t)
	settings := cfg.Get()
	settings.TranscodingEnabled = false
	if err := cfg.Update(settings); err != nil {
		t.Fatal(err)
	}
	srv = New(store, cfg, "test")
	srv.TranscodeDir = t.TempDir()
	for _, url := range []string{"/Videos/hls-disabled/master.m3u8", "/Videos/hls-disabled/main.m3u8", "/Videos/hls-disabled/hls/seg0.ts"} {
		rec := get(t, srv, url)
		if rec.Code != http.StatusNotImplemented {
			t.Errorf("GET %s (disabled): %d, want 501", url, rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "Transcoding is disabled in Settings") {
			t.Errorf("GET %s disabled body = %q", url, rec.Body.String())
		}
	}
}

func TestHLSSegmentEndpointFakeSession(t *testing.T) {
	store := buildHLSStore(t, "hls-seg", "/nonexistent/film.mkv", model.TicksFromDuration(20*time.Second), 0)
	srv := newHLSServer(t, store)

	// A fake session dir: pre-written segment files, no ffmpeg.
	dir := filepath.Join(srv.TranscodeDir, "hls-seg")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	segBytes := []byte("fake-ts-segment-bytes-for-range-checks")
	if err := os.WriteFile(filepath.Join(dir, "seg1.ts"), segBytes, 0o644); err != nil {
		t.Fatal(err)
	}

	// Full segment: 200 with the exact bytes.
	rec := get(t, srv, "/Videos/hls-seg/hls/seg1.ts")
	if rec.Code != http.StatusOK {
		t.Fatalf("segment status = %d, want 200 (%s)", rec.Code, rec.Body.String())
	}
	if !bytes.Equal(rec.Body.Bytes(), segBytes) {
		t.Errorf("segment body = %q, want %q", rec.Body.Bytes(), segBytes)
	}

	// Range request: 206 + Content-Range with the exact slice —
	// the property the whole phase exists for.
	req := httptest.NewRequest("GET", "/Videos/hls-seg/hls/seg1.ts", nil)
	req.Header.Set("Range", "bytes=5-9")
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusPartialContent {
		t.Fatalf("segment range status = %d, want 206", rec.Code)
	}
	wantCR := fmt.Sprintf("bytes 5-9/%d", len(segBytes))
	if got := rec.Header().Get("Content-Range"); got != wantCR {
		t.Errorf("segment Content-Range = %q, want %q", got, wantCR)
	}
	if !bytes.Equal(rec.Body.Bytes(), segBytes[5:10]) {
		t.Errorf("segment range body = %q, want %q", rec.Body.Bytes(), segBytes[5:10])
	}

	// Bogus names and out-of-playlist indexes: 404.
	for _, seg := range []string{"segX.ts", "seg-1.ts", "seg01.ts", "seg0.mp4", "seg7.ts", "seg99.ts", "ffmpeg.m3u8"} {
		if rec := get(t, srv, "/Videos/hls-seg/hls/"+seg); rec.Code != http.StatusNotFound {
			t.Errorf("GET hls/%s: %d, want 404", seg, rec.Code)
		}
	}
	// Traversal attempts never serve a file.
	for _, url := range []string{
		"/Videos/hls-seg/hls/..%2Fseg1.ts",
		"/Videos/hls-seg/hls/%2e%2e%2fseg1.ts",
	} {
		rec := get(t, srv, url)
		if rec.Code == http.StatusOK {
			t.Errorf("GET %s served a file (traversal)", url)
		}
		if rec.Code != http.StatusNotFound && rec.Code != http.StatusBadRequest {
			t.Errorf("GET %s: %d, want 404/400", url, rec.Code)
		}
	}
}

func TestHLSArgs(t *testing.T) {
	contains := func(t *testing.T, args []string, want ...string) {
		t.Helper()
		for _, w := range want {
			if !slices.Contains(args, w) {
				t.Errorf("args %q missing %q", args, w)
			}
		}
	}
	pair := func(t *testing.T, args []string, flag, value string) {
		t.Helper()
		i := slices.Index(args, flag)
		if i < 0 || i+1 >= len(args) || args[i+1] != value {
			t.Errorf("args %q missing pair %s %s", args, flag, value)
		}
	}

	// The Phase 2w plan the arg lists are built from: the
	// Dune-shaped numbers (see TestHLSMasterPlaylist).
	plan := encodePlan{videoBitrate: 5_190_286, audioBitrate: 256_000, profile: "high", level: 40}

	cpu := cpuHLSArgs("input.mkv", "/sess/seg%d.ts", "/sess/ffmpeg.m3u8", plan)
	// The 2e CPU encoder core.
	pair(t, cpu, "-c:v", "libx264")
	pair(t, cpu, "-preset", "veryfast")
	pair(t, cpu, "-pix_fmt", "yuv420p")
	pair(t, cpu, "-c:a", "aac")
	// Phase 2w pins: GetVideoQualityParam's libx264 shape —
	// the default CRF, then GetVideoBitrateParam's libx264
	// branch (-maxrate + -bufsize 2N, and NO -b:v: the CRF
	// is the rate target, the VBV caps it), then the forced
	// profile/level the master declares; and the plan's
	// -b:a beside the channel gate.
	pair(t, cpu, "-crf", "23")
	pair(t, cpu, "-maxrate", "5190286")
	pair(t, cpu, "-bufsize", "10380572")
	if slices.Contains(cpu, "-b:v") {
		t.Error("cpu args carry -b:v (GetVideoBitrateParam's libx264 branch has none — CRF is the target, -maxrate caps it)")
	}
	pair(t, cpu, "-profile:v:0", "high")
	pair(t, cpu, "-level", "40")
	pair(t, cpu, "-b:a", "256000")
	// Phase 2v pin: the HLS channel gate — stereo downmix.
	// Without it a surround source goes out as 6ch AAC with
	// channel_layout=unknown, the shape Apple's HLS Authoring
	// Specification does not accept (measured live on the GoFin VM;
	// Jellyfin's GetNumAudioChannelsParam downmixes weird
	// layouts to stereo for HLS — see cpuHLSArgs).
	pair(t, cpu, "-ac", "2")
	// Phase 2x pin: the colour forcing — libx264's VUI
	// colour comes from its own parameter layer, so the
	// BT.709 declaration rides in -x264-params (the generic
	// -color_* output options move only the matrix —
	// measured at the desk). Without it an HDR-tagged
	// source's BT.2020/PQ tags land in the SDR output's SPS
	// and AVFoundation refuses the stream (see
	// videoColourArgs).
	pair(t, cpu, "-x264-params", "colorprim=bt709:transfer=bt709:colormatrix=bt709")
	// Jellyfin's HLS tail.
	pair(t, cpu, "-f", "hls")
	pair(t, cpu, "-hls_time", "3")
	pair(t, cpu, "-hls_segment_type", "mpegts")
	pair(t, cpu, "-start_number", "0")
	pair(t, cpu, "-hls_segment_filename", "/sess/seg%d.ts")
	pair(t, cpu, "-hls_list_size", "0")
	// Phase 2s pin: the scratch playlist must stay UNTYPED.
	// With -hls_playlist_type vod, ffmpeg writes the playlist
	// only when the encode finishes, so the completion ledger
	// (segmentListed) never fills mid-run and every long
	// encode fails its first-segment commit — the the GoFin VM
	// fault. GoFin's served playlist is generated separately
	// and remains VOD.
	if slices.Contains(cpu, "-hls_playlist_type") {
		t.Error("cpu args carry -hls_playlist_type (Phase 2s: the scratch playlist must stay untyped)")
	}
	// Phase 2t pin: no -max_delay in the HLS tail. Jellyfin's
	// template carries -max_delay 5000000, but on this stack's
	// ffmpeg (8.x) the token in output position shifts the
	// whole TS timeline ~10s (measured: seg0 first DTS 10.000
	// with it, the muxer's standard 1.400 without), so the
	// segments disagree with the served playlist's from-zero
	// VOD timeline and AVFoundation refuses the stream — the
	// the GoFin VM fault (live seg0 start_time 10.020378).
	if slices.Contains(cpu, "-max_delay") {
		t.Error("cpu args carry -max_delay (Phase 2t: it shifts the TS timeline ~10s on ffmpeg 8.x)")
	}
	contains(t, cpu, "-copyts", "-map_metadata", "-map_chapters")
	pair(t, cpu, "-avoid_negative_ts", "disabled")
	if got := cpu[len(cpu)-1]; got != "/sess/ffmpeg.m3u8" {
		t.Errorf("cpu args last = %q, want the playlist path", got)
	}
	// Forced keyframes at segment boundaries + the libx264-only
	// scene-cut suppression.
	pair(t, cpu, "-force_key_frames:0", "expr:gte(t,n_forced*3)")
	pair(t, cpu, "-sc_threshold:v:0", "0")
	if slices.Contains(cpu, "-init_hw_device") {
		t.Error("cpu args carry the VA-API init block")
	}

	va := vaapiHLSArgs("input.mkv", "/dev/dri/renderD128", "/sess/seg%d.ts", "/sess/ffmpeg.m3u8", plan)
	// The 2e VA-API encoder core.
	pair(t, va, "-init_hw_device", "vaapi=va:/dev/dri/renderD128,driver=iHD")
	pair(t, va, "-filter_hw_device", "va")
	pair(t, va, "-hwaccel", "vaapi")
	// Phase 2x: the scale filter also stamps the output
	// surfaces BT.709 (out_color_*), half of the VA-API
	// colour forcing (see vaapiScaleFilter).
	pair(t, va, "-vf", "scale_vaapi=format=nv12:out_color_primaries=bt709:out_color_transfer=bt709:out_color_matrix=bt709")
	pair(t, va, "-c:v", "h264_vaapi")
	pair(t, va, "-c:a", "aac")
	// Phase 2w pins: GetVideoBitrateParam's VA-API branch,
	// verbatim — VBR rate control at the declared bitrate
	// (the i965 CBR variant does not apply: GoFin pins the
	// iHD driver) — plus the forced profile/level and the
	// plan's -b:a.
	pair(t, va, "-rc_mode", "VBR")
	pair(t, va, "-b:v", "5190286")
	pair(t, va, "-maxrate", "5190286")
	pair(t, va, "-bufsize", "10380572")
	pair(t, va, "-profile:v:0", "high")
	pair(t, va, "-level", "40")
	pair(t, va, "-b:a", "256000")
	if slices.Contains(va, "-crf") {
		t.Error("vaapi args carry -crf (an encoder param of the libx26x branches only)")
	}
	// Phase 2v pin: same channel gate as the CPU list — the
	// live fault was measured on this list's VA-API output.
	pair(t, va, "-ac", "2")
	// Phase 2y pin: the codec-context colour triple must
	// stay ABSENT from the VA-API list. Phase 2x carried
	// it here on the theory that h264_vaapi writes its
	// VUI from the codec context's colour fields; live on
	// the GoFin VM's GPU the triple made the encoder terminate
	// instantly with -22 (Invalid argument), zero frames
	// (the session fell back to CPU at 0.72× realtime).
	// Bisection: removing only the triple, the
	// VA-API encode runs at 5.8× and its SPS traces
	// 1/1/1 via the filter mechanisms alone — the scale
	// filter's out_color_* stamps pinned above on this
	// branch, tonemap_vaapi's p/t/m targets on the
	// tonemap branch (TestTonemapArgs). The declaration
	// rides on those; the triple stays out (see the
	// colour note on videoColourArgs).
	for _, tok := range []string{"-color_primaries", "-color_trc", "-colorspace"} {
		if slices.Contains(va, tok) {
			t.Errorf("vaapi args carry %s (Phase 2y: h264_vaapi rejects the codec-context colour triple with -22)", tok)
		}
	}
	// Same HLS tail and forced keyframes; no sc_threshold.
	pair(t, va, "-f", "hls")
	pair(t, va, "-hls_time", "3")
	pair(t, va, "-hls_segment_filename", "/sess/seg%d.ts")
	if slices.Contains(va, "-hls_playlist_type") {
		t.Error("vaapi args carry -hls_playlist_type (Phase 2s: the scratch playlist must stay untyped)")
	}
	// Phase 2t pin: same -max_delay absence as the CPU list —
	// the VA-API tail shares the timeline behaviour (live
	// VA-API seg0 start_time measured 10.020378 with it).
	if slices.Contains(va, "-max_delay") {
		t.Error("vaapi args carry -max_delay (Phase 2t: it shifts the TS timeline ~10s on ffmpeg 8.x)")
	}
	pair(t, va, "-force_key_frames:0", "expr:gte(t,n_forced*3)")
	contains(t, va, "-copyts")
	if slices.Contains(va, "-sc_threshold:v:0") {
		t.Error("vaapi args carry libx264's -sc_threshold")
	}
	if got := va[len(va)-1]; got != "/sess/ffmpeg.m3u8" {
		t.Errorf("vaapi args last = %q, want the playlist path", got)
	}

	// A source with no audio stream: no -b:a is emitted on
	// either list (Jellyfin's GetAudioBitrateParam returns
	// null without an audio stream).
	silent := encodePlan{videoBitrate: 5_000_000, profile: "high", level: 41}
	for name, args := range map[string][]string{
		"cpu":   cpuHLSArgs("input.mkv", "/sess/seg%d.ts", "/sess/ffmpeg.m3u8", silent),
		"vaapi": vaapiHLSArgs("input.mkv", "/dev/dri/renderD128", "/sess/seg%d.ts", "/sess/ffmpeg.m3u8", silent),
	} {
		if slices.Contains(args, "-b:a") {
			t.Errorf("%s args carry -b:a for a source with no audio stream", name)
		}
	}
}

// TestHLSMidRunSegmentServing is the Phase 2s regression test
// for the fault that shipped in 2r and failed live on the GoFin VM:
// on a long file, ffmpeg's segments landed in the session dir
// within seconds, yet GET hls/seg0.ts returned 500 "ffmpeg
// produced no HLS segment within 20s". The desk e2e below
// could not see it — its 20s clip finishes encoding before the
// first-segment deadline, so the commit arrives via the
// process-exit path. This test uses a 120s 720p clip whose
// encode runs far past that deadline (measured ~50s on the
// build box): seg0 must be served MID-RUN, while the session's
// ffmpeg is still encoding, and well inside the deadline. The
// fixture is encoded with libx264 rather than HEVC purely for
// generation speed; the waiter path is input-codec-agnostic
// (the HEVC-input case is the short e2e below).
func TestHLSMidRunSegmentServing(t *testing.T) {
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg not on PATH")
	}

	dir := t.TempDir()
	clipPath := filepath.Join(dir, "HLS MidRun Film (2026).mkv")
	gen := exec.Command(ffmpeg,
		"-hide_banner", "-loglevel", "error",
		"-f", "lavfi", "-i", "testsrc2=duration=120:size=1280x720:rate=30",
		"-f", "lavfi", "-i", "sine=duration=120:frequency=440",
		"-c:v", "libx264", "-preset", "ultrafast", "-pix_fmt", "yuv420p",
		"-c:a", "aac", "-shortest",
		clipPath,
	)
	if out, err := gen.CombinedOutput(); err != nil {
		t.Fatalf("generate mid-run clip: %v: %s", err, out)
	}

	store := buildHLSStore(t, "hls-midrun", clipPath, model.TicksFromDuration(120*time.Second), 0)
	srv := newHLSServer(t, store)

	// The playlist request starts the session.
	if rec := get(t, srv, "/Videos/hls-midrun/main.m3u8"); rec.Code != http.StatusOK {
		t.Fatalf("main.m3u8 status = %d (%s)", rec.Code, rec.Body.String())
	}
	defer func() {
		// Stop the still-running encode: age the session past
		// the idle timeout and reap it.
		if sess := srv.getHLSSession("hls-midrun"); sess != nil {
			sess.mu.Lock()
			sess.lastAccess = time.Now().Add(-2 * hlsIdleTimeout)
			sess.mu.Unlock()
			srv.reapHLSSessions()
		}
	}()

	// seg0 must arrive mid-run: 200, and well inside the
	// first-segment deadline the live fault blew through.
	start := time.Now()
	rec := get(t, srv, "/Videos/hls-midrun/hls/seg0.ts")
	elapsed := time.Since(start)
	if rec.Code != http.StatusOK {
		t.Fatalf("seg0.ts mid-run status = %d after %v (%s)", rec.Code, elapsed, rec.Body.String())
	}
	if elapsed >= hlsFirstSegmentTimeout {
		t.Fatalf("seg0.ts took %v, want < the %v first-segment deadline (it was not served mid-run)", elapsed, hlsFirstSegmentTimeout)
	}
	segLen := rec.Body.Len()
	if segLen == 0 {
		t.Fatal("seg0.ts body is empty")
	}

	// The session must still be encoding: state Running and
	// the ffmpeg process alive. (On the broken build this is
	// where the session had already gone Failed — or, on a
	// fast box, Done via the exit path.)
	sess := srv.getHLSSession("hls-midrun")
	if sess == nil {
		t.Fatal("no HLS session after seg0 was served")
	}
	deadline := time.Now().Add(2 * time.Second)
	for sess.getState() != hlsRunning && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	if st := sess.getState(); st != hlsRunning {
		t.Fatalf("session state after seg0 served = %v, want Running (mid-run)", st)
	}
	sess.mu.Lock()
	cmd := sess.cmd
	sess.mu.Unlock()
	if cmd == nil || cmd.ProcessState != nil {
		t.Fatal("session ffmpeg is not running after seg0 was served (not a mid-run serve)")
	}

	// Range on the mid-run segment: 206 + Content-Range.
	req := httptest.NewRequest("GET", "/Videos/hls-midrun/hls/seg0.ts", nil)
	req.Header.Set("Range", "bytes=5-9")
	rrec := httptest.NewRecorder()
	srv.ServeHTTP(rrec, req)
	if rrec.Code != http.StatusPartialContent {
		t.Fatalf("seg0.ts range status = %d, want 206", rrec.Code)
	}
	if want := fmt.Sprintf("bytes 5-9/%d", segLen); rrec.Header().Get("Content-Range") != want {
		t.Errorf("seg0.ts Content-Range = %q, want %q", rrec.Header().Get("Content-Range"), want)
	}
}

// TestHLSRealFFmpegEndToEnd runs the whole HLS path against a
// real ~20s HEVC MKV: the generated playlist, then seg0.ts
// waited on, downloaded and ffprobed (h264 + aac, ~3s).
func TestHLSRealFFmpegEndToEnd(t *testing.T) {
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg not on PATH")
	}
	ffprobe, err := exec.LookPath("ffprobe")
	if err != nil {
		t.Skip("ffprobe not on PATH")
	}

	dir := t.TempDir()
	clipPath := filepath.Join(dir, "HLS E2E Film (2026).mkv")
	gen := exec.Command(ffmpeg,
		"-hide_banner", "-loglevel", "error",
		"-f", "lavfi", "-i", "testsrc=duration=20:size=320x240:rate=10",
		"-f", "lavfi", "-i", "sine=duration=20:frequency=440",
		"-c:v", "libx265", "-preset", "ultrafast", "-pix_fmt", "yuv420p",
		"-c:a", "aac", "-shortest",
		clipPath,
	)
	if out, err := gen.CombinedOutput(); err != nil {
		t.Fatalf("generate HEVC clip: %v: %s", err, out)
	}

	store := buildHLSStore(t, "hls-e2e", clipPath, model.TicksFromDuration(20*time.Second), 0)
	srv := newHLSServer(t, store)

	rec := get(t, srv, "/Videos/hls-e2e/main.m3u8")
	if rec.Code != http.StatusOK {
		t.Fatalf("main.m3u8 status = %d (%s)", rec.Code, rec.Body.String())
	}
	if got, want := extinfValues(t, rec.Body.String()), []float64{3, 3, 3, 3, 3, 3, 2}; !slices.Equal(got, want) {
		t.Fatalf("main.m3u8 EXTINF = %v, want %v", got, want)
	}

	// seg0.ts: the handler waits for ffmpeg to produce it.
	rec = get(t, srv, "/Videos/hls-e2e/hls/seg0.ts")
	if rec.Code != http.StatusOK {
		t.Fatalf("seg0.ts status = %d (%s)", rec.Code, rec.Body.String())
	}
	segPath := filepath.Join(t.TempDir(), "seg0.ts")
	if err := os.WriteFile(segPath, rec.Body.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	probe := exec.Command(ffprobe,
		"-v", "error",
		"-show_entries", "stream=codec_type,codec_name:format=duration",
		"-of", "default=noprint_wrappers=1",
		segPath,
	)
	out, err := probe.CombinedOutput()
	if err != nil {
		t.Fatalf("ffprobe seg0: %v: %s", err, out)
	}
	text := string(out)
	for _, want := range []string{"codec_name=h264", "codec_type=video", "codec_name=aac", "codec_type=audio"} {
		if !strings.Contains(text, want) {
			t.Errorf("seg0 ffprobe missing %q:\n%s", want, text)
		}
	}
	var duration float64
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(line, "duration=") {
			duration, _ = strconv.ParseFloat(strings.TrimPrefix(line, "duration="), 64)
		}
	}
	if duration < 2.0 || duration > 4.0 {
		t.Errorf("seg0 duration = %v, want ~3s", duration)
	}
}

// TestHLSSegmentTimestampsStartAtZero is the Phase 2t
// regression test: the segments' internal timestamps must sit
// on the served playlist's from-zero VOD timeline (each
// segment at its playlist position plus the MPEG-TS muxer's
// standard ~1.4s floor) — NOT ~10s ahead of it. The fault:
// -max_delay 5000000 in the HLS tail shifted the whole TS
// timeline on ffmpeg 8.x (desk-measured seg0 first DTS
// 10.000 with the token, 1.400 without; live VA-API seg0
// start_time 10.020378), and AVFoundation refused the stream
// even though every segment served fine over HTTP.
func TestHLSSegmentTimestampsStartAtZero(t *testing.T) {
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg not on PATH")
	}
	ffprobe, err := exec.LookPath("ffprobe")
	if err != nil {
		t.Skip("ffprobe not on PATH")
	}

	dir := t.TempDir()
	clipPath := filepath.Join(dir, "HLS Timestamps Film (2026).mkv")
	gen := exec.Command(ffmpeg,
		"-hide_banner", "-loglevel", "error",
		"-f", "lavfi", "-i", "testsrc=duration=20:size=320x240:rate=10",
		"-f", "lavfi", "-i", "sine=duration=20:frequency=440",
		"-c:v", "libx265", "-preset", "ultrafast", "-pix_fmt", "yuv420p",
		"-c:a", "aac", "-shortest",
		clipPath,
	)
	if out, err := gen.CombinedOutput(); err != nil {
		t.Fatalf("generate HEVC clip: %v: %s", err, out)
	}

	store := buildHLSStore(t, "hls-ts", clipPath, model.TicksFromDuration(20*time.Second), 0)
	srv := newHLSServer(t, store)

	startTime := func(seg string) float64 {
		t.Helper()
		rec := get(t, srv, "/Videos/hls-ts/hls/"+seg)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s status = %d (%s)", seg, rec.Code, rec.Body.String())
		}
		segPath := filepath.Join(t.TempDir(), seg)
		if err := os.WriteFile(segPath, rec.Body.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
		probe := exec.Command(ffprobe,
			"-v", "error",
			"-show_entries", "format=start_time",
			"-of", "csv=p=0",
			segPath,
		)
		out, err := probe.CombinedOutput()
		if err != nil {
			t.Fatalf("ffprobe %s: %v: %s", seg, err, out)
		}
		v, err := strconv.ParseFloat(strings.TrimSpace(string(out)), 64)
		if err != nil {
			t.Fatalf("parse %s start_time %q: %v", seg, out, err)
		}
		return v
	}

	// seg0 anchors the timeline: the muxer floor is ~1.46s;
	// the Phase 2t fault put it at ~10s.
	if got := startTime("seg0.ts"); got < 0 || got > 2.0 {
		t.Errorf("seg0 start_time = %v, want the ~1.4s muxer floor (fault shape: ~10s)", got)
	}
	// seg4 sits at playlist position 12s: position + floor,
	// not position + ~10s.
	if got := startTime("seg4.ts"); got < 12.0 || got > 14.5 {
		t.Errorf("seg4 start_time = %v, want 12 + the ~1.4s muxer floor (fault shape: ~22s)", got)
	}
}

// TestHLSMultichannelDownmixToStereo is the Phase 2v
// regression test for the fault a study of Jellyfin's
// code convicted: an EAC3 5.1(side) source — the Dune
// Prophecy shape — went out as AAC, 6 channels,
// channel_layout=unknown, because the HLS args carried no
// channel step, and AVFoundation refuses that shape (Apple's
// HLS Authoring Specification, cited in EncodingHelper.
// GetNumAudioChannelsParam, whose HLS guard downmixes weird
// layouts to stereo). The served seg0 must now probe as AAC
// stereo with a stereo layout, the playlist must carry the
// honest TARGETDURATION, and the Phase 2t timeline property
// must still hold.
func TestHLSMultichannelDownmixToStereo(t *testing.T) {
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg not on PATH")
	}
	ffprobe, err := exec.LookPath("ffprobe")
	if err != nil {
		t.Skip("ffprobe not on PATH")
	}

	probeText := func(path string) string {
		t.Helper()
		probe := exec.Command(ffprobe,
			"-v", "error",
			"-show_entries", "stream=codec_type,codec_name,channels,channel_layout:format=start_time,duration",
			"-of", "default=noprint_wrappers=1",
			path,
		)
		out, err := probe.CombinedOutput()
		if err != nil {
			t.Fatalf("ffprobe %s: %v: %s", path, err, out)
		}
		return string(out)
	}

	dir := t.TempDir()
	clipPath := filepath.Join(dir, "HLS Surround Film (2026).mkv")
	gen := exec.Command(ffmpeg,
		"-hide_banner", "-loglevel", "error",
		"-f", "lavfi", "-i", "testsrc=duration=20:size=320x240:rate=10",
		"-f", "lavfi", "-i", "sine=frequency=440:sample_rate=48000:duration=20",
		"-filter_complex", "[1:a]pan=5.1(side)|FL=c0|FR=c0|FC=c0|LFE=c0|SL=c0|SR=c0[a51]",
		"-map", "0:v:0", "-map", "[a51]",
		"-c:v", "libx265", "-preset", "ultrafast", "-pix_fmt", "yuv420p",
		"-c:a", "eac3", "-shortest",
		clipPath,
	)
	if out, err := gen.CombinedOutput(); err != nil {
		t.Fatalf("generate 5.1 clip: %v: %s", err, out)
	}
	// Guard the fixture: the test only convicts if the source
	// really is the surround shape (a recipe change must not
	// silently void it).
	srcText := probeText(clipPath)
	for _, want := range []string{"codec_name=eac3", "channels=6", "channel_layout=5.1(side)"} {
		if !strings.Contains(srcText, want) {
			t.Fatalf("fixture is not the 5.1(side) EAC3 shape, missing %q:\n%s", want, srcText)
		}
	}

	store := buildHLSStore(t, "hls-51", clipPath, model.TicksFromDuration(20*time.Second), 0)
	srv := newHLSServer(t, store)

	rec := get(t, srv, "/Videos/hls-51/main.m3u8")
	if rec.Code != http.StatusOK {
		t.Fatalf("main.m3u8 status = %d (%s)", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "#EXT-X-TARGETDURATION:4\n") {
		t.Errorf("main.m3u8 TARGETDURATION is not the honest ceiling (body:\n%s)", rec.Body.String())
	}

	rec = get(t, srv, "/Videos/hls-51/hls/seg0.ts")
	if rec.Code != http.StatusOK {
		t.Fatalf("seg0.ts status = %d (%s)", rec.Code, rec.Body.String())
	}
	segPath := filepath.Join(t.TempDir(), "seg0.ts")
	if err := os.WriteFile(segPath, rec.Body.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	text := probeText(segPath)
	for _, want := range []string{
		"codec_name=h264", "codec_type=video",
		"codec_name=aac", "codec_type=audio",
		"channels=2", "channel_layout=stereo",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("seg0 ffprobe missing %q (fault shape: channels=6, channel_layout=unknown):\n%s", want, text)
		}
	}
	if strings.Contains(text, "channels=6") {
		t.Errorf("seg0 still carries the surround channels:\n%s", text)
	}
	var startTime, duration float64
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(line, "start_time=") {
			startTime, _ = strconv.ParseFloat(strings.TrimPrefix(line, "start_time="), 64)
		}
		if strings.HasPrefix(line, "duration=") {
			duration, _ = strconv.ParseFloat(strings.TrimPrefix(line, "duration="), 64)
		}
	}
	// The Phase 2t timeline property still holds, and the
	// segment is a full ~3s of programme.
	if startTime < 0 || startTime > 2.0 {
		t.Errorf("seg0 start_time = %v, want the ~1.4s muxer floor", startTime)
	}
	if duration < 2.0 || duration > 4.0 {
		t.Errorf("seg0 duration = %v, want ~3s", duration)
	}
}

// TestHLSHDRTaggedSourceDeclaresBT709 is the Phase 2x
// regression test for the fault that closed the iPhone HLS
// hunt (convicted live on the test VM by the bake-off:
// rendition B — Jellyfin's recipe, HDR tags inherited —
// refused by the phone; rendition G — the same recipe with
// the output colour forced to BT.709 — played flawlessly).
// The fixture is an HDR-tagged HEVC file (bt2020 /
// smpte2084 / bt2020nc, the Dune Prophecy tag shape); the
// served seg0 must declare BT.709 across primaries,
// transfer and matrix, agreeing with the master's
// VIDEO-RANGE=SDR instead of contradicting it. The desk's
// earlier fixtures were all SDR-tagged, which is why no
// desk test could see this fault for five phone rounds.
func TestHLSHDRTaggedSourceDeclaresBT709(t *testing.T) {
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg not on PATH")
	}
	ffprobe, err := exec.LookPath("ffprobe")
	if err != nil {
		t.Skip("ffprobe not on PATH")
	}

	probeText := func(path string) string {
		t.Helper()
		probe := exec.Command(ffprobe,
			"-v", "error",
			"-show_entries", "stream=codec_name,color_primaries,color_transfer,color_space",
			"-of", "default=noprint_wrappers=1",
			path,
		)
		out, err := probe.CombinedOutput()
		if err != nil {
			t.Fatalf("ffprobe %s: %v: %s", path, err, out)
		}
		return string(out)
	}

	dir := t.TempDir()
	clipPath := filepath.Join(dir, "HLS HDR Film (2026).mkv")
	// libx265 takes its VUI tags from its own parameter
	// layer (the generic -color_* options leave primaries
	// and transfer unset — the same lesson libx264 teaches
	// on the output side), so the fixture's HDR tags ride
	// in -x265-params.
	gen := exec.Command(ffmpeg,
		"-hide_banner", "-loglevel", "error",
		"-f", "lavfi", "-i", "testsrc2=duration=20:size=320x240:rate=24",
		"-f", "lavfi", "-i", "sine=duration=20:frequency=440",
		"-c:v", "libx265", "-preset", "ultrafast", "-pix_fmt", "yuv420p10le",
		"-x265-params", "colorprim=bt2020:transfer=smpte2084:colormatrix=bt2020nc",
		"-c:a", "aac", "-shortest",
		clipPath,
	)
	if out, err := gen.CombinedOutput(); err != nil {
		t.Fatalf("generate HDR-tagged clip: %v: %s", err, out)
	}
	// Guard the fixture: the test only convicts if the
	// source really carries the HDR tags (a recipe change
	// must not silently void it).
	srcText := probeText(clipPath)
	for _, want := range []string{
		"codec_name=hevc",
		"color_primaries=bt2020", "color_transfer=smpte2084", "color_space=bt2020nc",
	} {
		if !strings.Contains(srcText, want) {
			t.Fatalf("fixture is not the HDR-tagged shape, missing %q:\n%s", want, srcText)
		}
	}

	store := buildHLSStore(t, "hls-hdr", clipPath, model.TicksFromDuration(20*time.Second), 0)
	srv := newHLSServer(t, store)

	// The master's half of the agreement (Phase 2w): the
	// stream is declared SDR.
	rec := get(t, srv, "/Videos/hls-hdr/master.m3u8")
	if rec.Code != http.StatusOK {
		t.Fatalf("master.m3u8 status = %d (%s)", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "VIDEO-RANGE=SDR") {
		t.Fatalf("master does not declare VIDEO-RANGE=SDR:\n%s", rec.Body.String())
	}

	rec = get(t, srv, "/Videos/hls-hdr/hls/seg0.ts")
	if rec.Code != http.StatusOK {
		t.Fatalf("seg0.ts status = %d (%s)", rec.Code, rec.Body.String())
	}
	segPath := filepath.Join(t.TempDir(), "seg0.ts")
	if err := os.WriteFile(segPath, rec.Body.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	text := probeText(segPath)
	for _, want := range []string{
		"codec_name=h264",
		"color_primaries=bt709", "color_transfer=bt709", "color_space=bt709",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("seg0 ffprobe missing %q (fault shape: the source's bt2020/smpte2084/bt2020nc inherited):\n%s", want, text)
		}
	}
	for _, bad := range []string{"bt2020", "smpte2084"} {
		if strings.Contains(text, bad) {
			t.Errorf("seg0 still carries the source's HDR tag %q:\n%s", bad, text)
		}
	}
}

// TestHLSGenuinelyHDRTonemapped is the Phase 2x scope-
// upgrade test (the output must genuinely be
// what it declares, not merely relabelled). The fixture's
// pixels are genuinely HDR — SDR content PQ-encoded at
// its true luminance by zscale, with mastering-display
// and content-light-level side data written by the
// encoder — and the SAME file is served under two
// catalogue records differing only in HasHDRSideData,
// which is the production decision boundary:
//   - side data present: the plan tonemaps, and seg0's
//     luma must sit back in the SDR range near the SDR
//     original's levels (mean luma 122 for this content),
//     clearly above the retag's;
//   - side data absent: the plan retags only, and seg0
//     keeps the PQ code values under a BT.709 tag —
//     visibly darker, the lie ruled out for
//     genuine HDR.
//
// Both seg0s must declare BT.709 (the Phase 2x tag fix
// applies to both branches). Desk measurements behind the
// margins: retag mean luma 93.9, tonemapped (mobius)
// 109.9, SDR ground truth 122.
func TestHLSGenuinelyHDRTonemapped(t *testing.T) {
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg not on PATH")
	}
	ffprobe, err := exec.LookPath("ffprobe")
	if err != nil {
		t.Skip("ffprobe not on PATH")
	}

	probeStream := func(path string) string {
		t.Helper()
		probe := exec.Command(ffprobe,
			"-v", "error",
			"-show_entries", "stream=codec_name,color_primaries,color_transfer,color_space",
			"-of", "default=noprint_wrappers=1",
			path,
		)
		out, err := probe.CombinedOutput()
		if err != nil {
			t.Fatalf("ffprobe %s: %v: %s", path, err, out)
		}
		return string(out)
	}
	meanLuma := func(path string) float64 {
		t.Helper()
		cmd := exec.Command(ffmpeg,
			"-v", "info", "-i", path,
			"-vf", "signalstats,metadata=print:key=lavfi.signalstats.YAVG",
			"-f", "null", "-",
		)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("signalstats %s: %v: %s", path, err, out)
		}
		sum, n := 0.0, 0
		for _, line := range strings.Split(string(out), "\n") {
			i := strings.Index(line, "lavfi.signalstats.YAVG=")
			if i < 0 {
				continue
			}
			v, err := strconv.ParseFloat(strings.TrimSpace(line[i+len("lavfi.signalstats.YAVG="):]), 64)
			if err != nil {
				continue
			}
			sum += v
			n++
		}
		if n == 0 {
			t.Fatalf("no signalstats luma in ffmpeg output for %s:\n%s", path, out)
		}
		return sum / float64(n)
	}

	dir := t.TempDir()
	clipPath := filepath.Join(dir, "HLS Real HDR Film (2026).mkv")
	// Synthesis: stamp the SDR source's descriptors,
	// linearise, PQ-encode at its true luminance in
	// BT.2020 (zscale does the ST.2084 math — the desk's
	// hand-rolled PQ constants do not survive contact),
	// and have libx265 write mastering-display + CLL
	// side data. The result is genuine HDR: PQ pixel
	// data AND HDR side data.
	gen := exec.Command(ffmpeg,
		"-hide_banner", "-loglevel", "error",
		"-f", "lavfi", "-i", "testsrc2=duration=20:size=320x240:rate=24",
		"-f", "lavfi", "-i", "sine=duration=20:frequency=440",
		"-vf", "format=gbrpf32le,setparams=range=pc:color_primaries=bt709:color_trc=bt709,zscale=t=linear,zscale=p=bt2020:t=smpte2084:m=bt2020nc,format=yuv420p10le",
		"-c:v", "libx265", "-preset", "ultrafast",
		"-x265-params", "colorprim=bt2020:transfer=smpte2084:colormatrix=bt2020nc:master-display=G(13250,34500)B(7500,3000)R(34000,16000)WP(15635,16450)L(10000000,50):max-cll=1000,50",
		"-c:a", "aac", "-shortest",
		clipPath,
	)
	if out, err := gen.CombinedOutput(); err != nil {
		t.Fatalf("generate genuine-HDR clip: %v: %s", err, out)
	}
	// Guards: the fixture really is HDR-tagged, and its
	// first video frame really carries HDR side data (a
	// recipe change must not silently void either half).
	srcText := probeStream(clipPath)
	for _, want := range []string{
		"codec_name=hevc",
		"color_primaries=bt2020", "color_transfer=smpte2084", "color_space=bt2020nc",
	} {
		if !strings.Contains(srcText, want) {
			t.Fatalf("fixture is not the HDR-tagged shape, missing %q:\n%s", want, srcText)
		}
	}
	frameProbe := exec.Command(ffprobe,
		"-v", "error", "-read_intervals", "%+#10",
		"-show_entries", "frame_side_data=side_data_type",
		"-of", "default=noprint_wrappers=1",
		clipPath,
	)
	frameOut, err := frameProbe.CombinedOutput()
	if err != nil {
		t.Fatalf("ffprobe frames %s: %v: %s", clipPath, err, frameOut)
	}
	if !strings.Contains(string(frameOut), "Mastering display metadata") {
		t.Fatalf("fixture's frames carry no mastering-display side data:\n%s", frameOut)
	}

	streams := func(hdrSideData bool) []model.MediaStream {
		return []model.MediaStream{
			{Type: "Video", Index: 0, Codec: "hevc", Width: 320, Height: 240, BitRate: 2_000_000,
				ColorPrimaries: "bt2020", ColorTransfer: "smpte2084", ColorSpace: "bt2020nc",
				HasHDRSideData: hdrSideData},
			{Type: "Audio", Index: 1, Codec: "aac", Channels: 2, BitRate: 128_000},
		}
	}
	serve := func(id string, hdrSideData bool) (tags string, luma float64) {
		t.Helper()
		store := buildHLSStoreWithStreams(t, id, clipPath,
			model.TicksFromDuration(20*time.Second), 2_128_000, streams(hdrSideData))
		srv := newHLSServer(t, store)
		rec := get(t, srv, "/Videos/"+id+"/hls/seg0.ts")
		if rec.Code != http.StatusOK {
			t.Fatalf("%s seg0.ts status = %d (%s)", id, rec.Code, rec.Body.String())
		}
		segPath := filepath.Join(t.TempDir(), "seg0.ts")
		if err := os.WriteFile(segPath, rec.Body.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
		return probeStream(segPath), meanLuma(segPath)
	}

	tmTags, tmLuma := serve("hls-hdr-tonemap", true)
	rtTags, rtLuma := serve("hls-hdr-retag", false)
	for name, tags := range map[string]string{"tonemapped": tmTags, "retagged": rtTags} {
		for _, want := range []string{
			"codec_name=h264",
			"color_primaries=bt709", "color_transfer=bt709", "color_space=bt709",
		} {
			if !strings.Contains(tags, want) {
				t.Errorf("%s seg0 ffprobe missing %q:\n%s", name, want, tags)
			}
		}
	}
	// The tonemap evidence: the converted pixels sit back
	// in the SDR range near the content's true levels,
	// clearly above the retag's preserved PQ codes.
	if tmLuma < 100 {
		t.Errorf("tonemapped seg0 mean luma = %.1f, want in the SDR range near the original's 122 (retag measured 93.9)", tmLuma)
	}
	if tmLuma < rtLuma+6 {
		t.Errorf("tonemapped seg0 mean luma = %.1f, want clearly above the retagged seg0's %.1f (desk gap: ~16)", tmLuma, rtLuma)
	}
}

// --- Phase 2u: disk-backed scratch + the startup sweep ---

// TestTranscodeRootResolution pins where HLS scratch resolves
// (Phase 2u): the explicit TranscodeDir wins; with no override
// the root is a "transcode" dir under the data dir (beside the
// catalog snapshot) — never the OS temp dir, whose tmpfs on
// the GoFin VM filled completely under full-length sessions. The
// temp-dir fallback remains only for in-memory stores.
func TestTranscodeRootResolution(t *testing.T) {
	dataDir := t.TempDir()
	store := catalog.New(filepath.Join(dataDir, "catalog.json"))
	if err := store.Replace(nil, nil); err != nil {
		t.Fatal(err)
	}
	srv := New(store, testConfigStore(t), "test")

	want := filepath.Join(dataDir, "transcode")
	if got := srv.transcodeRoot(); got != want {
		t.Errorf("default transcodeRoot = %q, want %q (under the data dir)", got, want)
	}
	if got := srv.transcodeRoot(); got == filepath.Join(os.TempDir(), "gofin-transcode") {
		t.Errorf("default transcodeRoot fell back to the OS temp dir: %q", got)
	}

	// The explicit override still wins over the data-dir default.
	custom := t.TempDir()
	srv.TranscodeDir = custom
	if got := srv.transcodeRoot(); got != custom {
		t.Errorf("transcodeRoot with override = %q, want %q", got, custom)
	}

	// In-memory store, no override: the documented last resort.
	memSrv := New(catalog.New(""), testConfigStore(t), "test")
	if got, want := memSrv.transcodeRoot(), filepath.Join(os.TempDir(), "gofin-transcode"); got != want {
		t.Errorf("in-memory transcodeRoot = %q, want the temp-dir fallback %q", got, want)
	}
}

// TestSweepStaleTranscodeScratch pins the startup sweep
// (Phase 2u): session dirs no live session owns are removed;
// a live session's dir, stray non-directory files, and the
// root itself are left alone. A second sweep is a no-op.
func TestSweepStaleTranscodeScratch(t *testing.T) {
	store := buildHLSStore(t, "hls-sweep", "/nonexistent/film.mkv", model.TicksFromDuration(20*time.Second), 0)
	srv := New(store, testConfigStore(t), "test")
	root := t.TempDir()
	srv.TranscodeDir = root

	plant := func(name string) string {
		dir := filepath.Join(root, name)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "seg0.ts"), []byte("ts-bytes"), 0o644); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	staleDir := plant("dead-item")
	liveDir := plant("live-item")
	stray := filepath.Join(root, "notes.txt")
	if err := os.WriteFile(stray, []byte("not session scratch"), 0o644); err != nil {
		t.Fatal(err)
	}
	// A live session in this process's map owns live-item's dir.
	srv.hlsMu.Lock()
	srv.hlsSessions["live-item"] = &hlsSession{itemID: "live-item", dir: liveDir, state: hlsRunning, finished: make(chan struct{})}
	srv.hlsMu.Unlock()

	if removed := srv.SweepStaleTranscodeScratch(); removed != 1 {
		t.Errorf("sweep removed %d directories, want 1 (the stale one)", removed)
	}
	if _, err := os.Stat(staleDir); !os.IsNotExist(err) {
		t.Errorf("stale session dir still present after sweep (stat err = %v)", err)
	}
	if _, err := os.Stat(filepath.Join(liveDir, "seg0.ts")); err != nil {
		t.Errorf("live session dir was swept: %v", err)
	}
	if _, err := os.Stat(stray); err != nil {
		t.Errorf("stray file in the root was removed: %v", err)
	}
	if _, err := os.Stat(root); err != nil {
		t.Errorf("transcode root itself was removed: %v", err)
	}
	if removed := srv.SweepStaleTranscodeScratch(); removed != 0 {
		t.Errorf("second sweep removed %d, want 0", removed)
	}
}

// TestHLSRealFFmpegEndToEndDefaultScratch is the Phase 2u
// end-to-end: with NO TranscodeDir override, a real HLS
// session's segments land under the data dir's transcode
// root — the location the shipped binary resolves to — and
// seg0 serves from there.
func TestHLSRealFFmpegEndToEndDefaultScratch(t *testing.T) {
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg not on PATH")
	}

	mediaDir := t.TempDir()
	clipPath := filepath.Join(mediaDir, "HLS Default Scratch Film (2026).mkv")
	gen := exec.Command(ffmpeg,
		"-hide_banner", "-loglevel", "error",
		"-f", "lavfi", "-i", "testsrc=duration=12:size=320x240:rate=10",
		"-f", "lavfi", "-i", "sine=duration=12:frequency=440",
		"-c:v", "libx265", "-preset", "ultrafast", "-pix_fmt", "yuv420p",
		"-c:a", "aac", "-shortest",
		clipPath,
	)
	if out, err := gen.CombinedOutput(); err != nil {
		t.Fatalf("generate HEVC clip: %v: %s", err, out)
	}

	// A path-ful store in a data dir, and NO TranscodeDir
	// override: the default resolution is what is exercised.
	dataDir := t.TempDir()
	it := &model.Item{
		ID:           "hls-default-scratch",
		Name:         "HLS Default Scratch Film",
		Type:         model.KindMovie,
		Container:    "mkv",
		RunTimeTicks: model.TicksFromDuration(12 * time.Second),
		MediaSources: []model.MediaSource{{
			ID:                  "hls-default-scratch-src",
			Path:                clipPath,
			Protocol:            "File",
			Container:           "mkv",
			RunTimeTicks:        model.TicksFromDuration(12 * time.Second),
			SupportsDirectPlay:  true,
			SupportsTranscoding: true,
		}},
	}
	store := catalog.New(filepath.Join(dataDir, "catalog.json"))
	if err := store.Replace(nil, []*model.Item{it}); err != nil {
		t.Fatal(err)
	}
	srv := New(store, testConfigStore(t), "test")
	if srv.TranscodeDir != "" {
		t.Fatalf("test premise broken: TranscodeDir = %q, want unset", srv.TranscodeDir)
	}

	rec := get(t, srv, "/Videos/hls-default-scratch/main.m3u8")
	if rec.Code != http.StatusOK {
		t.Fatalf("main.m3u8 status = %d (%s)", rec.Code, rec.Body.String())
	}
	rec = get(t, srv, "/Videos/hls-default-scratch/hls/seg0.ts")
	if rec.Code != http.StatusOK {
		t.Fatalf("seg0.ts status = %d (%s)", rec.Code, rec.Body.String())
	}
	segPath := filepath.Join(dataDir, "transcode", "hls-default-scratch", "seg0.ts")
	info, err := os.Stat(segPath)
	if err != nil {
		t.Fatalf("seg0 not under the data dir's transcode root (%s): %v", segPath, err)
	}
	if info.Size() == 0 {
		t.Errorf("seg0 under the data dir is empty")
	}
}
