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

	"gofin/internal/catalog"
	"gofin/internal/model"
	"gofin/internal/scan"
)

// Phase 2ao: subtitles inside the HLS stream. The master
// gains a subtitle group (text tracks only), the rendition
// playlist rides the video playlist's own segment grid,
// and its segments are cut from 2aj's cached extraction
// under a constant X-TIMESTAMP-MAP.

func TestHLSMasterPlaylistWithSubtitles(t *testing.T) {
	// The Dune shape plus three subtitle streams: an
	// English SubRip the probe marks default, a Spanish
	// SubRip, a second English text track (its rendition
	// name must not collide with the first), and a PGS
	// bitmap track — which must NOT appear: bitmap stays
	// listed-but-disabled on the page (2aj), never a
	// rendition. The Spanish track must NOT appear either:
	// English-alone (Dec 5, 2026) — hlsSubtitles keeps
	// English renditions only.
	store := buildHLSStoreWithStreams(t, "hls-master-subs", "/nonexistent/film.mkv",
		model.TicksFromDuration(20*time.Second), 5_830_286,
		[]model.MediaStream{
			{Type: "Video", Index: 0, Codec: "hevc", Width: 1920, Height: 960, BitRate: 5_190_286, RealFrameRate: 24000.0 / 1001.0},
			{Type: "Audio", Index: 1, Codec: "eac3", Channels: 6, BitRate: 640_000},
			{Type: "Subtitle", Index: 2, Codec: "subrip", Language: "eng", IsDefault: true},
			{Type: "Subtitle", Index: 3, Codec: "subrip", Language: "spa"},
			{Type: "Subtitle", Index: 4, Codec: "hdmv_pgs_subtitle", Language: "eng"},
			{Type: "Subtitle", Index: 5, Codec: "ass", Language: "eng"},
		})
	srv := newHLSServer(t, store)
	rec := get(t, srv, "/Videos/hls-master-subs/master.m3u8")
	if rec.Code != http.StatusOK {
		t.Fatalf("master.m3u8 status = %d, want 200 (%s)", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	for _, want := range []string{
		`#EXT-X-MEDIA:TYPE=SUBTITLES,GROUP-ID="subs",NAME="English",DEFAULT=YES,FORCED=NO,AUTOSELECT=YES,URI="Subtitles/2/subtitles.m3u8",LANGUAGE="eng"`,
		`#EXT-X-MEDIA:TYPE=SUBTITLES,GROUP-ID="subs",NAME="English 2",DEFAULT=NO,FORCED=NO,AUTOSELECT=YES,URI="Subtitles/5/subtitles.m3u8",LANGUAGE="eng"`,
		`FRAME-RATE=23.976,SUBTITLES="subs"` + "\nmain.m3u8\n",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("master playlist missing %q (body: %q)", want, body)
		}
	}
	if strings.Contains(body, "Subtitles/3/") || strings.Contains(body, "Spanish") {
		t.Errorf("non-English track entered the playlist as a rendition (body: %q)", body)
	}
	if strings.Contains(body, "Subtitles/4/") {
		t.Errorf("bitmap track entered the playlist as a rendition (body: %q)", body)
	}
	// AddSubtitles' order: the renditions precede the
	// variant that names their group.
	media := strings.Index(body, "#EXT-X-MEDIA")
	variant := strings.Index(body, "#EXT-X-STREAM-INF")
	if media < 0 || variant < 0 || media > variant {
		t.Errorf("EXT-X-MEDIA lines do not precede the variant (body: %q)", body)
	}
}

func TestHLSMasterPlaylistNoSubtitlesUnchanged(t *testing.T) {
	// The pre-2ao master, byte for byte, for the same
	// Dune shape TestHLSMasterPlaylist pins field by
	// field: no subtitle streams, no group, no attribute.
	store := buildHLSStoreWithStreams(t, "hls-master-nosubs", "/nonexistent/film.mkv",
		model.TicksFromDuration(20*time.Second), 5_830_286,
		[]model.MediaStream{
			{Type: "Video", Index: 0, Codec: "hevc", Width: 1920, Height: 960, BitRate: 5_190_286, RealFrameRate: 24000.0 / 1001.0},
			{Type: "Audio", Index: 1, Codec: "eac3", Channels: 6, BitRate: 640_000},
		})
	srv := newHLSServer(t, store)
	rec := get(t, srv, "/Videos/hls-master-nosubs/master.m3u8")
	if rec.Code != http.StatusOK {
		t.Fatalf("master status = %d", rec.Code)
	}
	want := "#EXTM3U\n" +
		`#EXT-X-STREAM-INF:BANDWIDTH=5446286,AVERAGE-BANDWIDTH=5446286,VIDEO-RANGE=SDR,CODECS="avc1.640028,mp4a.40.2",RESOLUTION=1920x960,FRAME-RATE=23.976` + "\n" +
		"main.m3u8\n"
	if got := rec.Body.String(); got != want {
		t.Errorf("no-subtitle master changed shape:\ngot  %q\nwant %q", got, want)
	}

	// A bitmap-only subtitle list is still "no subtitles"
	// for the playlist: the group is text tracks only.
	store = buildHLSStoreWithStreams(t, "hls-master-pgsonly", "/nonexistent/film.mkv",
		model.TicksFromDuration(20*time.Second), 5_830_286,
		[]model.MediaStream{
			{Type: "Video", Index: 0, Codec: "hevc", Width: 1920, Height: 960, BitRate: 5_190_286, RealFrameRate: 24000.0 / 1001.0},
			{Type: "Audio", Index: 1, Codec: "eac3", Channels: 6, BitRate: 640_000},
			{Type: "Subtitle", Index: 2, Codec: "hdmv_pgs_subtitle", Language: "eng"},
		})
	srv = newHLSServer(t, store)
	rec = get(t, srv, "/Videos/hls-master-pgsonly/master.m3u8")
	if rec.Code != http.StatusOK {
		t.Fatalf("master (PGS only) status = %d", rec.Code)
	}
	if body := rec.Body.String(); strings.Contains(body, "EXT-X-MEDIA") || strings.Contains(body, "SUBTITLES=") {
		t.Errorf("bitmap-only master gained a subtitle group (body: %q)", body)
	}
}

// longSubtitledStore scans a real 20-second subtitled
// file: one SubRip track with four cues spread across
// the HLS windows the runtime produces.
func longSubtitledStore(t *testing.T) (*catalog.Store, string, int) {
	t.Helper()
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg not available")
	}
	dir := t.TempDir()
	srt := filepath.Join(dir, "cues.srt")
	content := "1\n00:00:00,200 --> 00:00:01,600\nFirst cue.\n\n" +
		"2\n00:00:07,000 --> 00:00:08,000\nSecond cue.\n\n" +
		"3\n00:00:12,500 --> 00:00:13,500\nThird cue.\n\n" +
		"4\n00:00:19,000 --> 00:00:19,800\nFinal cue.\n"
	if err := os.WriteFile(srt, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	movie := filepath.Join(dir, "Long Subtitled Film (2024).mkv")
	cmd := exec.Command(ffmpeg, "-nostdin", "-v", "error",
		"-f", "lavfi", "-i", "testsrc=duration=20:size=320x240:rate=10",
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

func TestHLSSubtitlePlaylistAndSegments(t *testing.T) {
	store, movieID, subIndex := longSubtitledStore(t)
	srv := newHLSServer(t, store)
	base := "/Videos/" + movieID + "/Subtitles/" + strconv.Itoa(subIndex)

	rec := get(t, srv, base+"/subtitles.m3u8")
	if rec.Code != http.StatusOK {
		t.Fatalf("subtitle playlist status = %d, body %s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/vnd.apple.mpegurl" {
		t.Errorf("subtitle playlist Content-Type = %q, want application/vnd.apple.mpegurl", ct)
	}
	body := rec.Body.String()
	for _, want := range []string{
		"#EXTM3U\n", "#EXT-X-PLAYLIST-TYPE:VOD\n", "#EXT-X-VERSION:3\n",
		"#EXT-X-TARGETDURATION:3\n", "#EXT-X-MEDIA-SEQUENCE:0\n", "#EXT-X-ENDLIST\n",
		"seg0.vtt\n", "seg1.vtt\n", "seg2.vtt\n", "seg3.vtt\n",
		"seg4.vtt\n", "seg5.vtt\n", "seg6.vtt\n",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("subtitle playlist missing %q (body:\n%s)", want, body)
		}
	}
	// The rendition rides the video playlist's grid: a
	// ~20s runtime gives the same windows segmentLengths
	// computes for the TS playlist (3, 3, 3, 3, 3, 3,
	// remainder).
	lengths := extinfValues(t, body)
	if len(lengths) != 7 || lengths[0] != 3 || lengths[1] != 3 || lengths[2] != 3 {
		t.Errorf("subtitle playlist EXTINF values = %v, want [3 3 3 3 3 3 remainder]", lengths)
	}

	// Each segment carries only its window's cue, at its
	// absolute time, under the constant timestamp map.
	wantCues := []struct {
		seg     string
		cue     string
		timing  string
		absents []string
	}{
		{"seg0.vtt", "First cue.", "00:00.200 --> 00:01.600", []string{"Second cue.", "Third cue.", "Final cue."}},
		{"seg2.vtt", "Second cue.", "00:07.000 --> 00:08.000", []string{"First cue.", "Third cue.", "Final cue."}},
		{"seg4.vtt", "Third cue.", "00:12.500 --> 00:13.500", []string{"First cue.", "Second cue.", "Final cue."}},
		{"seg6.vtt", "Final cue.", "00:19.000 --> 00:19.800", []string{"First cue.", "Second cue.", "Third cue."}},
	}
	for _, wc := range wantCues {
		rec := get(t, srv, base+"/"+wc.seg)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s status = %d, body %s", wc.seg, rec.Code, rec.Body.String())
		}
		if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/vtt") {
			t.Errorf("%s Content-Type = %q, want text/vtt", wc.seg, ct)
		}
		body := rec.Body.String()
		if !strings.HasPrefix(body, "WEBVTT\nX-TIMESTAMP-MAP=MPEGTS:126000,LOCAL:00:00:00.000\n") {
			t.Errorf("%s does not open with the timestamp-mapped header:\n%s", wc.seg, body)
		}
		if !strings.Contains(body, wc.cue) || !strings.Contains(body, wc.timing) {
			t.Errorf("%s missing its cue %q at %q:\n%s", wc.seg, wc.cue, wc.timing, body)
		}
		for _, absent := range wc.absents {
			if strings.Contains(body, absent) {
				t.Errorf("%s contains another window's cue %q:\n%s", wc.seg, absent, body)
			}
		}
	}

	// Past the runtime, and malformed names, are 404s.
	for _, name := range []string{"seg7.vtt", "segX.vtt", "seg01.vtt", "seg0.ts", "seg-1.vtt"} {
		if rec := get(t, srv, base+"/"+name); rec.Code != http.StatusNotFound {
			t.Errorf("%s status = %d, want 404", name, rec.Code)
		}
	}
	// Unknown stream index: playlist and segment both 404.
	if rec := get(t, srv, "/Videos/"+movieID+"/Subtitles/99/subtitles.m3u8"); rec.Code != http.StatusNotFound {
		t.Errorf("unknown stream playlist status = %d, want 404", rec.Code)
	}
	if rec := get(t, srv, "/Videos/nope/Subtitles/0/subtitles.m3u8"); rec.Code != http.StatusNotFound {
		t.Errorf("unknown item playlist status = %d, want 404", rec.Code)
	}
}

func TestHLSSubtitleGates(t *testing.T) {
	mk := func(id string, runtimeTicks int64, codec string) *catalog.Store {
		it := &model.Item{
			ID: id, Name: "Gate Film", Type: model.KindMovie, MediaType: "Video",
			RunTimeTicks: runtimeTicks,
			MediaSources: []model.MediaSource{{
				ID: id + "-src", Protocol: "File", Path: "/nonexistent/gate.mkv", Container: "mkv",
				RunTimeTicks: runtimeTicks,
				MediaStreams: []model.MediaStream{
					{Type: "Video", Index: 0, Codec: "h264"},
					{Type: "Subtitle", Index: 2, Codec: codec, Language: "eng"},
				},
			}},
		}
		store := catalog.New("")
		if err := store.Replace(nil, []*model.Item{it}); err != nil {
			t.Fatal(err)
		}
		return store
	}
	// Bitmap: playlist and segment refuse 415, by name —
	// the same refusal 2aj's track route gives.
	srv := newHLSServer(t, mk("gate-pgs", model.TicksFromDuration(20*time.Second), "hdmv_pgs_subtitle"))
	for _, url := range []string{"/Videos/gate-pgs/Subtitles/2/subtitles.m3u8", "/Videos/gate-pgs/Subtitles/2/seg0.vtt"} {
		rec := get(t, srv, url)
		if rec.Code != http.StatusUnsupportedMediaType {
			t.Errorf("%s status = %d, want 415", url, rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "bitmap") {
			t.Errorf("%s refusal does not name the reason: %s", url, rec.Body.String())
		}
	}
	// Unknown runtime: the grid cannot be computed, 501
	// like the video playlists' preamble.
	srv = newHLSServer(t, mk("gate-noruntime", 0, "subrip"))
	if rec := get(t, srv, "/Videos/gate-noruntime/Subtitles/2/subtitles.m3u8"); rec.Code != http.StatusNotImplemented {
		t.Errorf("no-runtime playlist status = %d, want 501", rec.Code)
	}
	// Malformed index: 400.
	srv = newHLSServer(t, mk("gate-badindex", model.TicksFromDuration(20*time.Second), "subrip"))
	if rec := get(t, srv, "/Videos/gate-badindex/Subtitles/x/subtitles.m3u8"); rec.Code != http.StatusBadRequest {
		t.Errorf("malformed index status = %d, want 400", rec.Code)
	}
}

func TestCutVTTSegmentWindows(t *testing.T) {
	data := "WEBVTT\n\n" +
		"NOTE a comment block\nspanning two lines\n\n" +
		"a\n00:00:00.000 --> 00:00:06.000\nEnds on the boundary.\n\n" +
		"b\n00:00:06.000 --> 00:00:07.000\nStarts on the boundary.\n\n" +
		"c\n00:00:05.000 --> 00:00:07.500 line:90%\nSpans the boundary.\n\n" +
		"00:00:30.000 --> 00:00:31.000\nFar away.\n"
	cues := parseVTTCues(data)
	if len(cues) != 4 {
		t.Fatalf("parseVTTCues found %d cues, want 4 (NOTE dropped)", len(cues))
	}
	sec := int64(10_000_000)
	seg0 := cutVTTSegment(cues, 0, 6*sec)
	seg1 := cutVTTSegment(cues, 6*sec, 12*sec)
	for _, want := range []string{"Ends on the boundary.", "Spans the boundary."} {
		if !strings.Contains(seg0, want) {
			t.Errorf("seg0 missing %q:\n%s", want, seg0)
		}
	}
	if strings.Contains(seg0, "Starts on the boundary.") {
		t.Errorf("seg0 contains the cue that starts at its end:\n%s", seg0)
	}
	for _, want := range []string{"Starts on the boundary.", "Spans the boundary.", "line:90%"} {
		if !strings.Contains(seg1, want) {
			t.Errorf("seg1 missing %q (settings ride verbatim):\n%s", want, seg1)
		}
	}
	if strings.Contains(seg1, "Ends on the boundary.") {
		t.Errorf("seg1 contains the cue that ended at its start:\n%s", seg1)
	}
	// An empty window is a valid header-only segment.
	empty := cutVTTSegment(cues, 12*sec, 18*sec)
	if empty != "WEBVTT\nX-TIMESTAMP-MAP=MPEGTS:126000,LOCAL:00:00:00.000\n\n" {
		t.Errorf("empty window = %q, want header only", empty)
	}
	// The grid the playlist declares is the grid the
	// cutter walks: segmentLengths windows tile the
	// runtime with no gap.
	if got, want := segmentLengths(20*sec), []float64{3, 3, 3, 3, 3, 3, 2}; !slices.Equal(got, want) {
		t.Errorf("segmentLengths(20s) = %v, want %v", got, want)
	}
}
