package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"gofin/internal/catalog"
	"gofin/internal/model"
	"gofin/internal/scan"
)

// Phase 2ay — PlaybackInfo negotiation: a client that
// posts a device profile gets the server's decision
// (DirectPlay, or Transcode + the URL that serves it),
// computed by the same verdict core as the stream route's
// guard. These tests pin the profile matrix, the
// no-profile UA fallback, and the end-to-end truth of the
// transcoding URL.

// vlcProfile is a VLC-class client: it declares the
// Broly shape (HEVC in MKV) as direct-playable.
const vlcProfile = `{"DeviceProfile":{"Name":"VLC","DirectPlayProfiles":[
{"Container":"mkv,mp4,avi,ts,mov","VideoCodec":"hevc,h265,h264,mpeg4","AudioCodec":"aac,mp3,ac3,dts","Type":"Video"}],
"TranscodingProfiles":[{"Container":"ts","VideoCodec":"h264","AudioCodec":"aac","Protocol":"hls","Type":"Video"}]}}`

// browserProfile is a browser-class client: MP4/WebM with
// H.264/VP9 direct, everything else via a progressive MP4
// transcode.
const browserProfile = `{"DeviceProfile":{"Name":"Browser","DirectPlayProfiles":[
{"Container":"mp4,webm","VideoCodec":"h264,vp9,av1","AudioCodec":"aac,mp3,opus","Type":"Video"}],
"TranscodingProfiles":[{"Container":"mp4","VideoCodec":"h264","AudioCodec":"aac","Protocol":"http","Type":"Video"}]}}`

type playbackInfoAnswer struct {
	MediaSources []struct {
		Id                     string `json:"Id"`
		SupportsDirectPlay     bool   `json:"SupportsDirectPlay"`
		SupportsDirectStream   bool   `json:"SupportsDirectStream"`
		SupportsTranscoding    bool   `json:"SupportsTranscoding"`
		TranscodingUrl         string `json:"TranscodingUrl"`
		TranscodingContainer   string `json:"TranscodingContainer"`
		TranscodingSubProtocol string `json:"TranscodingSubProtocol"`
	} `json:"MediaSources"`
	PlaySessionId string `json:"PlaySessionId"`
}

func postPlaybackInfo(t *testing.T, srv *Server, itemID, body, ua string) playbackInfoAnswer {
	t.Helper()
	var rd *strings.Reader
	if body == "" {
		rd = strings.NewReader("")
	} else {
		rd = strings.NewReader(body)
	}
	req := httptest.NewRequest("POST", "/Items/"+itemID+"/PlaybackInfo", rd)
	if ua != "" {
		req.Header.Set("User-Agent", ua)
	}
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("PlaybackInfo: status = %d (body: %s)", rec.Code, rec.Body.String())
	}
	var ans playbackInfoAnswer
	if err := json.Unmarshal(rec.Body.Bytes(), &ans); err != nil {
		t.Fatalf("PlaybackInfo: undecodable answer: %v (body: %s)", err, rec.Body.String())
	}
	if len(ans.MediaSources) != 1 {
		t.Fatalf("PlaybackInfo: %d media sources, want 1", len(ans.MediaSources))
	}
	if ans.PlaySessionId == "" {
		t.Error("PlaybackInfo: empty PlaySessionId")
	}
	return ans
}

// Case (b): a VLC-class profile direct-plays the Broly
// shape — the profile, not the server, owns that call.
func TestPlaybackInfoVLCProfileDirectPlaysBrolyShape(t *testing.T) {
	store, _, movieID := buildGuardStore(t, "Dragon Ball Super Broly (2018).mkv", "hevc")
	srv := New(store, testConfigStore(t), "test")
	ans := postPlaybackInfo(t, srv, movieID, vlcProfile, "")
	src := ans.MediaSources[0]
	if !src.SupportsDirectPlay {
		t.Error("VLC profile on HEVC/MKV: SupportsDirectPlay = false, want true")
	}
	if !src.SupportsDirectStream {
		t.Error("VLC profile on HEVC/MKV: SupportsDirectStream = false, want true (mirrors direct)")
	}
	if src.TranscodingUrl != "" {
		t.Errorf("VLC profile on HEVC/MKV: TranscodingUrl = %q, want empty for a direct answer", src.TranscodingUrl)
	}
}

// Case (c), the answer: a browser-class profile facing
// the Broly shape gets a transcoding answer whose URL is
// GoFin's progressive path.
func TestPlaybackInfoBrowserProfileTranscodesBrolyShape(t *testing.T) {
	store, _, movieID := buildGuardStore(t, "Dragon Ball Super Broly (2018).mkv", "hevc")
	srv := New(store, testConfigStore(t), "test")
	ans := postPlaybackInfo(t, srv, movieID, browserProfile, "")
	src := ans.MediaSources[0]
	if src.SupportsDirectPlay {
		t.Error("browser profile on HEVC/MKV: SupportsDirectPlay = true, want false")
	}
	if !src.SupportsTranscoding {
		t.Error("browser profile on HEVC/MKV: SupportsTranscoding = false, want true")
	}
	if !strings.HasPrefix(src.TranscodingUrl, "/Videos/"+movieID+"/stream.mp4?static=false") {
		t.Errorf("TranscodingUrl = %q, want the progressive stream URL", src.TranscodingUrl)
	}
	if !strings.Contains(src.TranscodingUrl, "PlaySessionId="+ans.PlaySessionId) {
		t.Errorf("TranscodingUrl = %q, want it to carry the answer's PlaySessionId", src.TranscodingUrl)
	}
	if src.TranscodingContainer != "mp4" || src.TranscodingSubProtocol != "http" {
		t.Errorf("transcoding shape = %q/%q, want mp4/http", src.TranscodingContainer, src.TranscodingSubProtocol)
	}
}

// An HLS transcoding profile gets the HLS door: the
// master playlist, subprotocol hls, and the profile's
// container defaulting to ts.
func TestPlaybackInfoHLSProfileGetsHLSURL(t *testing.T) {
	store, _, movieID := buildGuardStore(t, "Dragon Ball Super Broly (2018).mkv", "hevc")
	srv := New(store, testConfigStore(t), "test")
	hlsProfile := `{"DeviceProfile":{"Name":"HLS box","DirectPlayProfiles":[
{"Container":"mp4","VideoCodec":"h264","AudioCodec":"aac","Type":"Video"}],
"TranscodingProfiles":[{"VideoCodec":"h264","AudioCodec":"aac","Protocol":"hls","Type":"Video"}]}}`
	ans := postPlaybackInfo(t, srv, movieID, hlsProfile, "")
	src := ans.MediaSources[0]
	if src.SupportsDirectPlay {
		t.Error("HLS profile on HEVC/MKV: SupportsDirectPlay = true, want false")
	}
	if !strings.HasPrefix(src.TranscodingUrl, "/Videos/"+movieID+"/master.m3u8?") {
		t.Errorf("TranscodingUrl = %q, want the HLS master playlist", src.TranscodingUrl)
	}
	if src.TranscodingSubProtocol != "hls" || src.TranscodingContainer != "ts" {
		t.Errorf("transcoding shape = %q/%q, want ts/hls (container defaults to ts)", src.TranscodingContainer, src.TranscodingSubProtocol)
	}
}

// Case (c), the proof: the transcoding URL in the answer
// actually serves the transcode — a real MP4 stream, at
// the very URL the negotiation handed out.
func TestPlaybackInfoTranscodingURLServes(t *testing.T) {
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg not on PATH")
	}
	dir := t.TempDir()
	clipPath := filepath.Join(dir, "Negotiated Clip (2026).mkv")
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
				{Type: "Video", Index: 0, Codec: "hevc", Width: 320, Height: 240, IsDefault: true},
			}
		}
	}
	if movieID == "" {
		t.Fatal("no movie scanned")
	}
	srv := New(store, testConfigStore(t), "test")
	ans := postPlaybackInfo(t, srv, movieID, browserProfile, "")
	url := ans.MediaSources[0].TranscodingUrl
	if url == "" {
		t.Fatal("no TranscodingUrl in the answer")
	}
	req := httptest.NewRequest("GET", url, nil)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("TranscodingUrl fetch: status = %d, want 200 (body: %s)", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "video/mp4" {
		t.Errorf("TranscodingUrl fetch: Content-Type = %q, want video/mp4", ct)
	}
	body := rec.Body.Bytes()
	if len(body) < 8 || !bytes.Equal(body[4:8], []byte("ftyp")) {
		t.Errorf("TranscodingUrl fetch: body does not look like MP4: first bytes %q", body[:min(16, len(body))])
	}
}

// Case (d): H.264 in MP4 direct-plays for both profile
// classes — and for the no-profile browser, matching the
// guard's matrix.
func TestPlaybackInfoH264MP4DirectForEveryone(t *testing.T) {
	for _, c := range []struct{ name, body, ua string }{
		{"vlc profile", vlcProfile, ""},
		{"browser profile", browserProfile, ""},
		{"no profile, browser ua", "", chromeUA},
		{"no profile, kodi ua", "", kodiUA},
	} {
		store, _, movieID := buildGuardStore(t, "Guard Movie (2024).mp4", "h264")
		srv := New(store, testConfigStore(t), "test")
		ans := postPlaybackInfo(t, srv, movieID, c.body, c.ua)
		if !ans.MediaSources[0].SupportsDirectPlay {
			t.Errorf("%s: H.264/MP4 SupportsDirectPlay = false, want true", c.name)
		}
		if ans.MediaSources[0].TranscodingUrl != "" {
			t.Errorf("%s: H.264/MP4 TranscodingUrl = %q, want empty", c.name, ans.MediaSources[0].TranscodingUrl)
		}
	}
}

// Case (e): absent and malformed bodies are "no profile",
// never an error — and the fallback is the UA through the
// guard: a browser is told to transcode the Broly shape,
// a native client is told to direct-play it.
func TestPlaybackInfoNoProfileFallbacks(t *testing.T) {
	for _, c := range []struct {
		name   string
		body   string
		ua     string
		direct bool
	}{
		{"empty body, no ua", "", "", true},
		{"empty body, kodi ua", "", kodiUA, true},
		{"empty body, browser ua", "", chromeUA, false},
		{"malformed body, no ua", "{not json", "", true},
		{"malformed body, browser ua", `{"DeviceProfile":`, chromeUA, false},
		{"empty object, no ua", "{}", "", true},
	} {
		store, _, movieID := buildGuardStore(t, "Dragon Ball Super Broly (2018).mkv", "hevc")
		srv := New(store, testConfigStore(t), "test")
		ans := postPlaybackInfo(t, srv, movieID, c.body, c.ua)
		src := ans.MediaSources[0]
		if src.SupportsDirectPlay != c.direct {
			t.Errorf("%s: SupportsDirectPlay = %v, want %v", c.name, src.SupportsDirectPlay, c.direct)
		}
		if !c.direct && src.TranscodingUrl == "" {
			t.Errorf("%s: transcoding answer without a TranscodingUrl", c.name)
		}
	}

	// A plain GET (the pre-2ay callers) negotiates the
	// same way: no body, the UA decides.
	store, _, movieID := buildGuardStore(t, "Dragon Ball Super Broly (2018).mkv", "hevc")
	srv := New(store, testConfigStore(t), "test")
	req := httptest.NewRequest("GET", "/Items/"+movieID+"/PlaybackInfo", nil)
	req.Header.Set("User-Agent", kodiUA)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"SupportsDirectPlay": true`) {
		t.Errorf("GET with Kodi UA: %d %s, want 200 with a direct answer", rec.Code, rec.Body.String())
	}
}

// A probed bitrate over the client's cap answers as a
// transcode (Jellyfin's BitrateLimit), even for a source
// the profile could otherwise direct-play.
func TestPlaybackInfoBitrateLimit(t *testing.T) {
	store, _, movieID := buildGuardStore(t, "Guard Movie (2024).mp4", "h264")
	it, ok := store.Get(movieID)
	if !ok {
		t.Fatal("movie missing from store")
	}
	it.MediaSources[0].Bitrate = 40_000_000
	srv := New(store, testConfigStore(t), "test")
	capped := `{"MaxStreamingBitrate":8000000,"DeviceProfile":{"Name":"Capped","DirectPlayProfiles":[
{"Container":"mp4","VideoCodec":"h264","AudioCodec":"aac","Type":"Video"}],
"TranscodingProfiles":[{"Container":"mp4","VideoCodec":"h264","AudioCodec":"aac","Protocol":"http","Type":"Video"}]}}`
	ans := postPlaybackInfo(t, srv, movieID, capped, "")
	src := ans.MediaSources[0]
	if src.SupportsDirectPlay {
		t.Error("40 Mbps source under an 8 Mbps cap: SupportsDirectPlay = true, want false (BitrateLimit)")
	}
	if src.TranscodingUrl == "" {
		t.Error("BitrateLimit answer without a TranscodingUrl")
	}
}

// The request's own switches are honoured: EnableDirectPlay
// false forces a transcoding answer; a profile with no
// transcoding profile cannot be offered one.
func TestPlaybackInfoRequestSwitches(t *testing.T) {
	store, _, movieID := buildGuardStore(t, "Guard Movie (2024).mp4", "h264")
	srv := New(store, testConfigStore(t), "test")
	noDirect := `{"EnableDirectPlay":false,"DeviceProfile":{"Name":"VLC","DirectPlayProfiles":[
{"Container":"mp4","VideoCodec":"h264","AudioCodec":"aac","Type":"Video"}],
"TranscodingProfiles":[{"Container":"mp4","VideoCodec":"h264","AudioCodec":"aac","Protocol":"http","Type":"Video"}]}}`
	ans := postPlaybackInfo(t, srv, movieID, noDirect, "")
	if ans.MediaSources[0].SupportsDirectPlay {
		t.Error("EnableDirectPlay=false: SupportsDirectPlay = true, want false")
	}
	if ans.MediaSources[0].TranscodingUrl == "" {
		t.Error("EnableDirectPlay=false: no TranscodingUrl offered")
	}

	store2, _, movieID2 := buildGuardStore(t, "Dragon Ball Super Broly (2018).mkv", "hevc")
	srv2 := New(store2, testConfigStore(t), "test")
	noTranscodeProfile := `{"DeviceProfile":{"Name":"Direct only","DirectPlayProfiles":[
{"Container":"mp4","VideoCodec":"h264","AudioCodec":"aac","Type":"Video"}]}}`
	ans2 := postPlaybackInfo(t, srv2, movieID2, noTranscodeProfile, "")
	if ans2.MediaSources[0].SupportsTranscoding {
		t.Error("profile without a transcoding profile: SupportsTranscoding = true, want false")
	}
	if ans2.MediaSources[0].TranscodingUrl != "" {
		t.Error("profile without a transcoding profile: TranscodingUrl offered anyway")
	}
}

// containsContainer carries Jellyfin's ContainerHelper
// semantics: comma lists, case-insensitive, empty accepts
// all, leading "-" negates.
func TestContainsContainer(t *testing.T) {
	cases := []struct {
		list, input string
		want        bool
	}{
		{"mkv,mp4", "mkv", true},
		{"mkv,mp4", "MKV", true},
		{"mkv,mp4", "webm", false},
		{"", "mkv", true},
		{"", "", false}, // Jellyfin: empty input answers the negative flag
		{"-mkv,mp4", "mkv", false},
		{"-mkv,mp4", "avi", true},
		{"h264", "", false},
		{"-h264", "", true},
	}
	for _, c := range cases {
		if got := containsContainer(c.list, c.input); got != c.want {
			t.Errorf("containsContainer(%q, %q) = %v, want %v", c.list, c.input, got, c.want)
		}
	}
}
