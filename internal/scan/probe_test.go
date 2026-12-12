package scan

import (
	"math"
	"os/exec"
	"path/filepath"
	"testing"

	"gofin/internal/model"
)

// TestParseFrameRate pins the ffprobe rational-rate parsing
// that fills MediaStream.RealFrameRate (Phase 2w): the real
// rate wins, the average is the fallback, and ffprobe's
// "0/0" unknown marker yields 0.
func TestParseFrameRate(t *testing.T) {
	cases := []struct {
		name       string
		candidates []string
		want       float64
	}{
		{"ntsc film", []string{"24000/1001"}, 24000.0 / 1001.0},
		{"ntsc video", []string{"30000/1001"}, 30000.0 / 1001.0},
		{"integer rate", []string{"24/1"}, 24},
		{"bare number", []string{"25"}, 25},
		{"real wins over average", []string{"24000/1001", "24/1"}, 24000.0 / 1001.0},
		{"average fallback when real is unknown", []string{"0/0", "30000/1001"}, 30000.0 / 1001.0},
		{"unknown", []string{"0/0"}, 0},
		{"empty", []string{""}, 0},
		{"malformed", []string{"abc/def"}, 0},
		{"no candidates", nil, 0},
	}
	for _, c := range cases {
		if got := parseFrameRate(c.candidates...); math.Abs(got-c.want) > 1e-9 {
			t.Errorf("%s: parseFrameRate(%q) = %v, want %v", c.name, c.candidates, got, c.want)
		}
	}
}

// TestProbeColourAndHDRSideData pins the Phase 2x probe
// fields on real files: the colour description comes from
// the stream, and HasHDRSideData from the first video
// frame's side data (where MKV HDR metadata lives —
// Jellyfin's probe reads the first frame for the same
// reason). Two fixtures, one tag apart in side data only:
// an HDR-tagged HEVC file (tags, no side data — the
// mis-tagged shape) and a genuinely HDR one (PQ-encoded
// pixels + mastering-display/CLL side data).
func TestProbeColourAndHDRSideData(t *testing.T) {
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg not on PATH")
	}
	if !FFProbeAvailable() {
		t.Skip("ffprobe not on PATH")
	}
	dir := t.TempDir()

	tagged := filepath.Join(dir, "tagged.mkv")
	gen := exec.Command(ffmpeg,
		"-hide_banner", "-loglevel", "error",
		"-f", "lavfi", "-i", "testsrc2=duration=2:size=320x240:rate=24",
		"-c:v", "libx265", "-preset", "ultrafast", "-pix_fmt", "yuv420p10le",
		"-x265-params", "colorprim=bt2020:transfer=smpte2084:colormatrix=bt2020nc",
		tagged,
	)
	if out, err := gen.CombinedOutput(); err != nil {
		t.Fatalf("generate tagged clip: %v: %s", err, out)
	}

	genuine := filepath.Join(dir, "genuine.mkv")
	gen = exec.Command(ffmpeg,
		"-hide_banner", "-loglevel", "error",
		"-f", "lavfi", "-i", "testsrc2=duration=2:size=320x240:rate=24",
		"-vf", "format=gbrpf32le,setparams=range=pc:color_primaries=bt709:color_trc=bt709,zscale=t=linear,zscale=p=bt2020:t=smpte2084:m=bt2020nc,format=yuv420p10le",
		"-c:v", "libx265", "-preset", "ultrafast",
		"-x265-params", "colorprim=bt2020:transfer=smpte2084:colormatrix=bt2020nc:master-display=G(13250,34500)B(7500,3000)R(34000,16000)WP(15635,16450)L(10000000,50):max-cll=1000,50",
		genuine,
	)
	if out, err := gen.CombinedOutput(); err != nil {
		t.Fatalf("generate genuine-HDR clip: %v: %s", err, out)
	}

	videoStream := func(path string) *model.MediaStream {
		t.Helper()
		src := &model.MediaSource{Path: path, Protocol: "File"}
		Probe(src)
		for i := range src.MediaStreams {
			if src.MediaStreams[i].Type == "Video" {
				return &src.MediaStreams[i]
			}
		}
		t.Fatalf("probe of %s found no video stream", path)
		return nil
	}

	for _, c := range []struct {
		name     string
		path     string
		wantSide bool
	}{
		{"HDR-tagged, no side data", tagged, false},
		{"genuinely HDR, side data present", genuine, true},
	} {
		v := videoStream(c.path)
		if v.ColorPrimaries != "bt2020" || v.ColorTransfer != "smpte2084" || v.ColorSpace != "bt2020nc" {
			t.Errorf("%s: colour = %q/%q/%q, want bt2020/smpte2084/bt2020nc",
				c.name, v.ColorPrimaries, v.ColorTransfer, v.ColorSpace)
		}
		if v.HasHDRSideData != c.wantSide {
			t.Errorf("%s: HasHDRSideData = %v, want %v", c.name, v.HasHDRSideData, c.wantSide)
		}
	}
}
