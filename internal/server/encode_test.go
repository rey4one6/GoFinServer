package server

import (
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"gofin/internal/model"
)

// TestH264LevelFor pins the level computation: the minimum
// level whose frame-size, macroblock-rate and High-profile
// bitrate limits the content satisfies.
func TestH264LevelFor(t *testing.T) {
	cases := []struct {
		name          string
		width, height int
		fps           float64
		bitrate, want int
	}{
		{"1080p24 Dune shape", 1920, 960, 23.976, 5_190_286, 40},
		{"1080p30", 1920, 1080, 29.97, 8_000_000, 40},
		{"1080p60 needs the MB rate of 4.2", 1920, 1080, 59.94, 8_000_000, 42},
		{"1080p24 at 40 Mbps is bitrate-bound to 4.1", 1920, 1080, 23.976, 40_000_000, 41},
		{"720p30", 1280, 720, 30, 5_000_000, 31},
		{"720p60 is MB-rate-bound to 3.2", 1280, 720, 59.94, 12_000_000, 32},
		{"SD", 720, 480, 29.97, 1_000_000, 30},
		{"2160p30", 3840, 2160, 29.97, 20_000_000, 51},
		{"2160p60 needs 5.2", 3840, 2160, 59.94, 20_000_000, 52},
		{"unknown dimensions take Jellyfin's 41 fallback", 0, 0, 0, 0, 41},
		{"unknown frame rate assumes 60", 1920, 1080, 0, 8_000_000, 42},
	}
	for _, c := range cases {
		if got := h264LevelFor(c.width, c.height, c.fps, c.bitrate); got != c.want {
			t.Errorf("%s: h264LevelFor(%d, %d, %v, %d) = %d, want %d",
				c.name, c.width, c.height, c.fps, c.bitrate, got, c.want)
		}
	}
}

// TestAudioBitrateForAAC pins GetAudioBitrateParam's AAC
// branch (no requested bitrate): per-channel defaults keyed
// on input/output channels.
func TestAudioBitrateForAAC(t *testing.T) {
	cases := []struct {
		in, out, want int
	}{
		{6, 2, 256_000}, // surround into the HLS stereo gate: 2 x 128k
		{2, 2, 256_000}, // stereo in, stereo out
		{1, 2, 256_000}, // mono in, stereo out
		{6, 6, 640_000}, // surround kept (the progressive shape)
		{6, 0, 640_000}, // surround, channels unspecified
		{2, 0, 256_000}, // stereo, channels unspecified: input x 128k
		{0, 2, 384_000}, // unknown input channels: the flat default
		{0, 0, 384_000},
	}
	for _, c := range cases {
		if got := audioBitrateForAAC(c.in, c.out); got != c.want {
			t.Errorf("audioBitrateForAAC(%d, %d) = %d, want %d", c.in, c.out, got, c.want)
		}
	}
}

// TestCodecStrings pins the HlsCodecStringHelpers port.
func TestCodecStrings(t *testing.T) {
	h264 := []struct {
		profile string
		level   int
		want    string
	}{
		{"high", 40, "avc1.640028"},
		{"high", 41, "avc1.640029"},
		{"high", 51, "avc1.640033"},
		{"main", 40, "avc1.4D4028"},
		{"baseline", 32, "avc1.42E020"},
		{"unrecognised", 40, "avc1.424028"}, // constrained-baseline default
	}
	for _, c := range h264 {
		if got := h264CodecString(c.profile, c.level); got != c.want {
			t.Errorf("h264CodecString(%q, %d) = %q, want %q", c.profile, c.level, got, c.want)
		}
	}
	if got := aacCodecString(""); got != "mp4a.40.2" {
		t.Errorf("aacCodecString(\"\") = %q, want mp4a.40.2 (LC default)", got)
	}
	if got := aacCodecString("HE-AAC"); got != "mp4a.40.5" {
		t.Errorf("aacCodecString(HE-AAC) = %q, want mp4a.40.5", got)
	}
}

// TestFormatFrameRate pins AppendPlaylistFramerateField's
// rendering: three-decimal rounding, trailing zeros dropped.
func TestFormatFrameRate(t *testing.T) {
	cases := []struct {
		in   float64
		want string
	}{
		{24000.0 / 1001.0, "23.976"},
		{30000.0 / 1001.0, "29.97"},
		{60000.0 / 1001.0, "59.94"},
		{24, "24"},
		{25, "25"},
	}
	for _, c := range cases {
		if got := formatFrameRate(c.in); got != c.want {
			t.Errorf("formatFrameRate(%v) = %q, want %q", c.in, got, c.want)
		}
	}
}

// TestPlanForSource pins the plan derivation: the same
// source yields the HLS plan (stereo-gated audio) and the
// progressive plan (channels kept), with the video bitrate
// resolution order honoured.
func TestPlanForSource(t *testing.T) {
	src := model.MediaSource{
		Bitrate: 5_830_286,
		MediaStreams: []model.MediaStream{
			{Type: "Video", Index: 0, Codec: "hevc", Width: 1920, Height: 960, BitRate: 5_190_286, RealFrameRate: 24000.0 / 1001.0},
			{Type: "Audio", Index: 1, Codec: "eac3", Channels: 6, BitRate: 640_000},
		},
	}
	hls := hlsPlanForSource(src)
	wantHLS := encodePlan{
		videoBitrate: 5_190_286, audioBitrate: 256_000,
		profile: "high", level: 40,
		width: 1920, height: 960, frameRate: 24000.0 / 1001.0,
	}
	if hls != wantHLS {
		t.Errorf("hlsPlanForSource = %+v, want %+v", hls, wantHLS)
	}
	prog := progressivePlanForSource(src)
	if prog.audioBitrate != 640_000 {
		t.Errorf("progressive audioBitrate = %d, want 640000 (surround kept)", prog.audioBitrate)
	}
	if prog.videoBitrate != hls.videoBitrate || prog.level != hls.level {
		t.Errorf("progressive plan diverges on video: %+v vs %+v", prog, hls)
	}

	// Video bitrate resolution: no per-stream rate -> the
	// overall bitrate less the audio stream's.
	src.MediaStreams[0].BitRate = 0
	if got := hlsPlanForSource(src).videoBitrate; got != 5_190_286 {
		t.Errorf("fallback videoBitrate = %d, want 5190286 (overall - audio)", got)
	}
	// No audio rate either -> the overall bitrate itself.
	src.MediaStreams[1].BitRate = 0
	if got := hlsPlanForSource(src).videoBitrate; got != 5_830_286 {
		t.Errorf("overall-bitrate videoBitrate = %d, want 5830286", got)
	}
	// Nothing anywhere -> the standing default.
	src.Bitrate = 0
	if got := hlsPlanForSource(src).videoBitrate; got != hlsDefaultBandwidth {
		t.Errorf("default videoBitrate = %d, want %d", got, hlsDefaultBandwidth)
	}
	// No audio stream -> no audio bitrate.
	src.MediaStreams = src.MediaStreams[:1]
	if got := hlsPlanForSource(src).audioBitrate; got != 0 {
		t.Errorf("audioBitrate without an audio stream = %d, want 0", got)
	}
}

// TestHLSDeclaredMatchesProduction is the Phase 2w
// end-to-end: a real HLS session whose catalogue carries the
// Dune shape. The served master must declare the plan's
// numbers, the produced seg0 must probe as the declared
// profile/level (the values the encoder was forced to), and
// its measured byte rate must sit under the declared
// BANDWIDTH — the bake-off's all-Jellyfin property (its B
// rendition measured a 2.97 Mbps peak under a 5.45 Mbps
// declaration), now on the live path. The media file itself
// is a small fixture; the plan reads the catalogue, and
// forcing the catalogue's level on smaller content is legal
// (a level is a ceiling).
func TestHLSDeclaredMatchesProduction(t *testing.T) {
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg not on PATH")
	}
	ffprobe, err := exec.LookPath("ffprobe")
	if err != nil {
		t.Skip("ffprobe not on PATH")
	}

	dir := t.TempDir()
	clipPath := filepath.Join(dir, "HLS Declared Film (2026).mkv")
	gen := exec.Command(ffmpeg,
		"-hide_banner", "-loglevel", "error",
		"-f", "lavfi", "-i", "testsrc2=duration=20:size=320x240:rate=24",
		"-f", "lavfi", "-i", "sine=duration=20:frequency=440",
		"-c:v", "libx265", "-preset", "ultrafast", "-pix_fmt", "yuv420p",
		"-c:a", "aac", "-shortest",
		clipPath,
	)
	if out, err := gen.CombinedOutput(); err != nil {
		t.Fatalf("generate clip: %v: %s", err, out)
	}

	store := buildHLSStoreWithStreams(t, "hls-declared", clipPath,
		model.TicksFromDuration(20*time.Second), 5_830_286,
		[]model.MediaStream{
			{Type: "Video", Index: 0, Codec: "hevc", Width: 1920, Height: 960, BitRate: 5_190_286, RealFrameRate: 24000.0 / 1001.0},
			{Type: "Audio", Index: 1, Codec: "eac3", Channels: 6, BitRate: 640_000},
		})
	srv := newHLSServer(t, store)

	rec := get(t, srv, "/Videos/hls-declared/master.m3u8")
	if rec.Code != http.StatusOK {
		t.Fatalf("master.m3u8 status = %d (%s)", rec.Code, rec.Body.String())
	}
	const declared = 5_446_286
	wantLine := `#EXT-X-STREAM-INF:BANDWIDTH=5446286,AVERAGE-BANDWIDTH=5446286,VIDEO-RANGE=SDR,CODECS="avc1.640028,mp4a.40.2",RESOLUTION=1920x960,FRAME-RATE=23.976`
	if !strings.Contains(rec.Body.String(), wantLine) {
		t.Fatalf("master does not declare the plan's numbers:\n%s", rec.Body.String())
	}

	rec = get(t, srv, "/Videos/hls-declared/hls/seg0.ts")
	if rec.Code != http.StatusOK {
		t.Fatalf("seg0.ts status = %d (%s)", rec.Code, rec.Body.String())
	}
	segPath := filepath.Join(t.TempDir(), "seg0.ts")
	if err := os.WriteFile(segPath, rec.Body.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	probe := exec.Command(ffprobe,
		"-v", "error",
		"-show_entries", "stream=codec_name,profile,level:format=duration",
		"-of", "default=noprint_wrappers=1",
		segPath,
	)
	out, err := probe.CombinedOutput()
	if err != nil {
		t.Fatalf("ffprobe seg0: %v: %s", err, out)
	}
	text := string(out)
	// The production carries what the declaration names:
	// High profile at the forced level 40.
	for _, want := range []string{"codec_name=h264", "profile=High", "level=40"} {
		if !strings.Contains(text, want) {
			t.Errorf("seg0 ffprobe missing %q (the declared avc1.640028 must be the produced shape):\n%s", want, text)
		}
	}
	var duration float64
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(line, "duration=") {
			duration, _ = strconv.ParseFloat(strings.TrimPrefix(line, "duration="), 64)
		}
	}
	if duration <= 0 {
		t.Fatalf("seg0 has no measurable duration:\n%s", text)
	}
	measured := float64(len(rec.Body.Bytes())) * 8 / duration
	if measured >= declared {
		t.Errorf("seg0 measured rate %.0f bit/s is not under the declared BANDWIDTH %d", measured, declared)
	}
}

// TestHDRDetection pins the Phase 2x decision boundary:
// a source is genuinely HDR — its SDR transcodes
// tonemap — only when an HDR transfer (PQ or HLG, the
// Jellyfin range basis) comes WITH HDR side data. Tags
// alone are a mis-tagged SDR source: retag only. No
// colour fields at all (an item catalogued before the
// colour probe) is not HDR-tagged and takes neither
// branch's note.
func TestHDRDetection(t *testing.T) {
	src := func(video *model.MediaStream) model.MediaSource {
		s := model.MediaSource{ID: "s", Path: "in.mkv", Protocol: "File"}
		if video != nil {
			s.MediaStreams = []model.MediaStream{*video}
		}
		return s
	}
	vid := func(transfer string, side bool) *model.MediaStream {
		return &model.MediaStream{
			Type: "Video", Codec: "hevc",
			ColorPrimaries: "bt2020", ColorTransfer: transfer, ColorSpace: "bt2020nc",
			HasHDRSideData: side,
		}
	}
	cases := []struct {
		name        string
		video       *model.MediaStream
		wantTonemap bool
		wantNote    bool
	}{
		{"PQ with side data tonemaps", vid("smpte2084", true), true, true},
		{"HLG with side data tonemaps", vid("arib-std-b67", true), true, true},
		{"PQ tags alone retag only", vid("smpte2084", false), false, true},
		{"HLG tags alone retag only", vid("arib-std-b67", false), false, true},
		{"SDR transfer with side data does not tonemap", vid("bt709", true), false, false},
		{"unprobed colour fields do not tonemap", vid("", false), false, false},
		{"no video stream does not tonemap", nil, false, false},
	}
	for _, c := range cases {
		plan := planForSource(src(c.video), 2)
		if plan.tonemap != c.wantTonemap {
			t.Errorf("%s: plan.tonemap = %v, want %v", c.name, plan.tonemap, c.wantTonemap)
		}
		if (plan.hdrNote != "") != c.wantNote {
			t.Errorf("%s: plan.hdrNote = %q, want a note = %v", c.name, plan.hdrNote, c.wantNote)
		}
	}
}

// TestTonemapArgs pins the Phase 2x tonemap wiring in
// all four arg lists: the CPU lists gain the zscale
// chain as their -vf; the VA-API lists' -vf becomes the
// VPP tonemap (which outputs the nv12 surface itself —
// the scale filter's format conversion must NOT run
// first, or the HDR data is gone before the tonemap
// sees it). Non-tonemap plans keep the shapes the other
// tests pin.
func TestTonemapArgs(t *testing.T) {
	plan := encodePlan{videoBitrate: 5_190_286, audioBitrate: 256_000, profile: "high", level: 40, tonemap: true}
	pair := func(t *testing.T, args []string, flag, value string) {
		t.Helper()
		i := slices.Index(args, flag)
		if i < 0 || i+1 >= len(args) || args[i+1] != value {
			t.Errorf("args %q missing pair %s %s", args, flag, value)
		}
	}

	cpu := cpuHLSArgs("input.mkv", "/sess/seg%d.ts", "/sess/ffmpeg.m3u8", plan)
	pair(t, cpu, "-vf", cpuTonemapFilter)
	pair(t, cpuTranscodeArgs("input.mkv", plan), "-vf", cpuTonemapFilter)

	va := vaapiHLSArgs("input.mkv", "/dev/dri/renderD128", "/sess/seg%d.ts", "/sess/ffmpeg.m3u8", plan)
	pair(t, va, "-vf", vaapiTonemapFilter)
	vaProg := vaapiTranscodeArgs("input.mkv", "/dev/dri/renderD128", plan)
	pair(t, vaProg, "-vf", vaapiTonemapFilter)
	if slices.Contains(va, vaapiScaleFilter) {
		t.Error("vaapi tonemap args still carry the scale filter (the HDR surfaces would be converted before the tonemap)")
	}
	// Phase 2y pin: the codec-context colour triple stays
	// absent from the VA-API tonemap lists too — this is
	// the exact combination that died live on the GoFin VM (a
	// genuinely HDR source takes this branch; with the
	// triple present h264_vaapi exited -22 with zero
	// frames, and removing only the triple let
	// tonemap_vaapi run at 5.8× realtime, its SPS tracing
	// 1/1/1 from the p/t/m targets alone).
	for name, args := range map[string][]string{"vaapi HLS": va, "vaapi progressive": vaProg} {
		for _, tok := range []string{"-color_primaries", "-color_trc", "-colorspace"} {
			if slices.Contains(args, tok) {
				t.Errorf("%s tonemap args carry %s (Phase 2y: h264_vaapi rejects the codec-context colour triple with -22)", name, tok)
			}
		}
	}

	plain := encodePlan{videoBitrate: 5_190_286, audioBitrate: 256_000, profile: "high", level: 40}
	if slices.Contains(cpuHLSArgs("input.mkv", "/sess/seg%d.ts", "/sess/ffmpeg.m3u8", plain), "-vf") {
		t.Error("cpu HLS args carry a -vf for a non-tonemap plan")
	}
	if slices.Contains(cpuTranscodeArgs("input.mkv", plain), "-vf") {
		t.Error("cpu progressive args carry a -vf for a non-tonemap plan")
	}
	pair(t, vaapiHLSArgs("input.mkv", "/dev/dri/renderD128", "/sess/seg%d.ts", "/sess/ffmpeg.m3u8", plain), "-vf", vaapiScaleFilter)
}
