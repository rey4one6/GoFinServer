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
)

// The jf* structs below are a status board's own decode shapes,
// copied from its main.go (refreshJf).
// Decoding GoFin's /Sessions answer with the board's structs —
// not GoFin's — is what pins the Phase 2ag contract: if the
// board cannot read it, the test fails here, not in production.

type jfStream struct {
	Type         string `json:"Type"`
	BitRate      int64  `json:"BitRate"`
	Width        int    `json:"Width"`
	Height       int    `json:"Height"`
	Codec        string `json:"Codec"`
	Profile      string `json:"Profile"`
	VideoRange   string `json:"VideoRange"`
	DisplayTitle string `json:"DisplayTitle"`
	IsDefault    bool   `json:"IsDefault"`
}

type jfItem struct {
	Name       string     `json:"Name"`
	Type       string     `json:"Type"`
	SeriesName string     `json:"SeriesName"`
	RunTime    int64      `json:"RunTimeTicks"`
	Streams    []jfStream `json:"MediaStreams"`
}

type jfSession struct {
	UserName string  `json:"UserName"`
	Device   string  `json:"DeviceName"`
	Client   string  `json:"Client"`
	Item     *jfItem `json:"NowPlayingItem"`
	Play     *struct {
		Position int64  `json:"PositionTicks"`
		Paused   bool   `json:"IsPaused"`
		Method   string `json:"PlayMethod"`
	} `json:"PlayState"`
	Trans *struct {
		Bitrate int64 `json:"Bitrate"`
		Width   int   `json:"Width"`
		Height  int   `json:"Height"`
	} `json:"TranscodingInfo"`
}

func getSessions(t *testing.T, srv *Server) []jfSession {
	t.Helper()
	rec := get(t, srv, "/Sessions")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /Sessions status = %d (%s)", rec.Code, rec.Body.String())
	}
	var sessions []jfSession
	if err := json.NewDecoder(rec.Body).Decode(&sessions); err != nil {
		t.Fatalf("GET /Sessions does not decode with the board's structs: %v", err)
	}
	return sessions
}

// buildSessionStore hand-builds a two-item catalog (a movie and
// an episode, both with probed streams) over one real file, so
// direct play can serve bytes and /Sessions has streams to
// project. The items are HEVC in an MP4 wrapper — a source a
// browser may direct-play (Safari plays HEVC-in-MP4), so the
// lifecycle test's iPhone static asks stay DirectPlay under
// the Phase 2ax playback guard; the same codec in an MKV
// wrapper is the guard's shape, pinned in
// playback_guard_test.go.
func buildSessionStore(t *testing.T) (*catalog.Store, string, string) {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "media.mp4")
	content := make([]byte, 100_000)
	for i := range content {
		content[i] = byte(i % 251)
	}
	if err := os.WriteFile(path, content, 0o644); err != nil {
		t.Fatal(err)
	}
	streams := []model.MediaStream{
		{Type: "Video", Index: 0, Codec: "hevc", Width: 3840, Height: 2160, BitRate: 20_000_000, ColorTransfer: "smpte2084", HasHDRSideData: true, IsDefault: true},
		{Type: "Audio", Index: 1, Codec: "eac3", BitRate: 640_000, IsDefault: true},
	}
	movie := &model.Item{
		ID: "sess-movie", Name: "Session Test Movie", Type: model.KindMovie, Container: "mp4",
		RunTimeTicks: 36_000_000_000, // one hour
		MediaSources: []model.MediaSource{{
			ID: "sess-movie-src", Path: path, Protocol: "File", Container: "mp4",
			RunTimeTicks: 36_000_000_000, SupportsDirectPlay: true, SupportsTranscoding: true,
			MediaStreams: streams,
		}},
	}
	episode := &model.Item{
		ID: "sess-episode", Name: "The Reckoning", Type: model.KindEpisode, Container: "mp4",
		SeriesName:   "Medici",
		RunTimeTicks: 18_000_000_000, // thirty minutes
		MediaSources: []model.MediaSource{{
			ID: "sess-episode-src", Path: path, Protocol: "File", Container: "mp4",
			RunTimeTicks: 18_000_000_000, SupportsDirectPlay: true, SupportsTranscoding: true,
			MediaStreams: streams,
		}},
	}
	store := catalog.New("")
	if err := store.Replace(nil, []*model.Item{movie, episode}); err != nil {
		t.Fatal(err)
	}
	return store, movie.ID, episode.ID
}

const iphoneUA = "Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.0 Mobile/15E148 Safari/604.1"

func TestSessionsIdleIsEmptyArray(t *testing.T) {
	store, _, _ := buildSessionStore(t)
	srv := New(store, testConfigStore(t), "test")
	rec := get(t, srv, "/Sessions")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if body := strings.TrimSpace(rec.Body.String()); body != "[]" {
		t.Fatalf("idle /Sessions body = %q, want [] (the board's idle word)", body)
	}
	if sessions := getSessions(t, srv); len(sessions) != 0 {
		t.Fatalf("idle /Sessions decoded %d sessions, want 0", len(sessions))
	}
}

func TestSessionsDirectPlayLifecycle(t *testing.T) {
	store, movieID, episodeID := buildSessionStore(t)
	srv := New(store, testConfigStore(t), "test")

	// Play the movie from halfway: a Range start at byte
	// 50,000 of 100,000, runtime one hour → position 30 min.
	req := httptest.NewRequest("GET", "/Videos/"+movieID+"/stream?static=true", nil)
	req.Header.Set("User-Agent", iphoneUA)
	req.Header.Set("Range", "bytes=50000-59999")
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusPartialContent {
		t.Fatalf("stream status = %d, want 206", rec.Code)
	}
	// And the episode from the top, on the same client.
	req = httptest.NewRequest("GET", "/Videos/"+episodeID+"/stream?static=true", nil)
	req.Header.Set("User-Agent", iphoneUA)
	req.Header.Set("Range", "bytes=0-999")
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusPartialContent {
		t.Fatalf("episode stream status = %d, want 206", rec.Code)
	}

	sessions := getSessions(t, srv)
	if len(sessions) != 2 {
		t.Fatalf("/Sessions carries %d sessions, want 2 (movie + episode)", len(sessions))
	}
	byName := map[string]jfSession{}
	for _, s := range sessions {
		if s.Item == nil {
			t.Fatal("session with nil NowPlayingItem (the board would skip it)")
		}
		byName[s.Item.Name] = s
	}

	movie, ok := byName["Session Test Movie"]
	if !ok {
		t.Fatalf("movie session missing; got %v", byName)
	}
	if movie.Play == nil || movie.Play.Method != "DirectPlay" {
		t.Fatalf("movie PlayState = %+v, want PlayMethod DirectPlay", movie.Play)
	}
	if movie.Trans != nil {
		t.Errorf("movie TranscodingInfo = %+v, want nil for direct play", movie.Trans)
	}
	if movie.Play.Position != 18_000_000_000 {
		t.Errorf("movie PositionTicks = %d, want 18000000000 (half of one hour)", movie.Play.Position)
	}
	if movie.Play.Paused {
		t.Error("movie IsPaused = true, want false (stream-derived sessions never claim pause)")
	}
	if movie.Device != "iPhone" || movie.Client != "GoFin Web" {
		t.Errorf("movie client/device = %q/%q, want GoFin Web/iPhone", movie.Client, movie.Device)
	}
	if movie.Item.RunTime != 36_000_000_000 {
		t.Errorf("movie RunTimeTicks = %d, want 36000000000", movie.Item.RunTime)
	}
	if len(movie.Item.Streams) != 2 {
		t.Fatalf("movie MediaStreams = %d, want 2", len(movie.Item.Streams))
	}
	v := movie.Item.Streams[0]
	if v.Type != "Video" || v.Codec != "hevc" || v.Width != 3840 || v.Height != 2160 || v.BitRate != 20_000_000 {
		t.Errorf("video stream = %+v, want the probed hevc 3840x2160 20Mbps stream", v)
	}
	if v.VideoRange != "HDR10" {
		t.Errorf("video VideoRange = %q, want HDR10 (PQ transfer, projected)", v.VideoRange)
	}

	ep, ok := byName["The Reckoning"]
	if !ok {
		t.Fatalf("episode session missing; got %v", byName)
	}
	if ep.Item.Type != "Episode" || ep.Item.SeriesName != "Medici" {
		t.Errorf("episode item = %q/%q, want Episode/Medici (the board's series title)", ep.Item.Type, ep.Item.SeriesName)
	}
	if ep.Play == nil || ep.Play.Position != 0 {
		t.Errorf("episode PositionTicks = %v, want 0 (ranged from the top)", ep.Play)
	}
}

func TestSessionsStaleExpiry(t *testing.T) {
	store, movieID, _ := buildSessionStore(t)
	srv := New(store, testConfigStore(t), "test")
	it, _ := store.Get(movieID)
	req := httptest.NewRequest("GET", "/Videos/"+movieID+"/stream?static=true", nil)
	srv.notePlayback(req, it, "DirectPlay", nil, 0)
	if sessions := getSessions(t, srv); len(sessions) != 1 {
		t.Fatalf("fresh session: /Sessions = %d, want 1", len(sessions))
	}
	// Age the session past the stale window: no stream
	// activity means it is no longer the board's business.
	srv.playMu.Lock()
	for _, ps := range srv.playSessions {
		ps.lastActivity = time.Now().Add(-2 * playSessionStale)
	}
	srv.playMu.Unlock()
	if sessions := getSessions(t, srv); len(sessions) != 0 {
		t.Fatalf("stale session still listed: /Sessions = %d, want 0", len(sessions))
	}
	srv.playMu.Lock()
	remaining := len(srv.playSessions)
	srv.playMu.Unlock()
	if remaining != 0 {
		t.Fatalf("stale session not pruned from the registry (%d left)", remaining)
	}
}

func TestSessionsCountingWriterPosition(t *testing.T) {
	store, movieID, _ := buildSessionStore(t)
	srv := New(store, testConfigStore(t), "test")
	it, _ := store.Get(movieID)
	req := httptest.NewRequest("GET", "/Videos/"+movieID+"/stream?static=false", nil)
	ps := srv.notePlayback(req, it, "Transcode", &sessionTranscodingInfo{Bitrate: 8_000_000, Width: 1280, Height: 720}, 0)
	srv.markLivePlayback(ps)

	rec := httptest.NewRecorder()
	cw := &playbackCountingWriter{ResponseWriter: rec, srv: srv, ps: ps, totalBitrate: 8_000_000}
	// 8,000,000 bits/s = 1,000,000 bytes per media second:
	// 2,000,000 bytes written is two seconds of media.
	if _, err := cw.Write(make([]byte, 2_000_000)); err != nil {
		t.Fatal(err)
	}
	sessions := getSessions(t, srv)
	if len(sessions) != 1 {
		t.Fatalf("/Sessions = %d, want the live transcode session", len(sessions))
	}
	s := sessions[0]
	if s.Play == nil || s.Play.Method != "Transcode" {
		t.Fatalf("PlayState = %+v, want PlayMethod Transcode", s.Play)
	}
	if s.Play.Position != 20_000_000 {
		t.Errorf("PositionTicks = %d, want 20000000 (2s of media at the plan bitrate)", s.Play.Position)
	}
	if s.Trans == nil || s.Trans.Bitrate != 8_000_000 || s.Trans.Width != 1280 || s.Trans.Height != 720 {
		t.Errorf("TranscodingInfo = %+v, want the plan's 8000000/1280x720", s.Trans)
	}
	// The handler returning ends the session.
	srv.endPlayback(ps)
	if sessions := getSessions(t, srv); len(sessions) != 0 {
		t.Fatalf("after endPlayback: /Sessions = %d, want 0", len(sessions))
	}
}

func TestSessionsClientLabels(t *testing.T) {
	cases := []struct{ ua, client, device string }{
		{iphoneUA, "GoFin Web", "iPhone"},
		{"Moonfin/1.0 (Linux; Android 14)", "Moonfin", "Android"},
		{"Kodi/21.0 (Windows NT 10.0)", "Kodi", "Windows"},
		{"", "", ""},
	}
	for _, c := range cases {
		client, device := clientLabels(c.ua)
		if client != c.client || device != c.device {
			t.Errorf("clientLabels(%q) = %q/%q, want %q/%q", c.ua, client, device, c.client, c.device)
		}
	}
}

// TestSessionsHLSLifecycle drives the real HLS path: playlist,
// then two segments, and reads the board's answer — a Transcode
// session whose position follows the newest segment served.
func TestSessionsHLSLifecycle(t *testing.T) {
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg not on PATH")
	}
	dir := t.TempDir()
	clipPath := filepath.Join(dir, "Session HLS Film (2026).mkv")
	gen := exec.Command(ffmpeg,
		"-hide_banner", "-loglevel", "error",
		"-f", "lavfi", "-i", "testsrc2=duration=30:size=1280x720:rate=30",
		"-f", "lavfi", "-i", "sine=duration=30:frequency=440",
		"-c:v", "libx264", "-preset", "ultrafast", "-pix_fmt", "yuv420p",
		"-c:a", "aac", "-shortest",
		clipPath,
	)
	if out, err := gen.CombinedOutput(); err != nil {
		t.Fatalf("generate clip: %v: %s", err, out)
	}
	streams := []model.MediaStream{
		{Type: "Video", Index: 0, Codec: "h264", Width: 1280, Height: 720, BitRate: 4_000_000, IsDefault: true},
		{Type: "Audio", Index: 1, Codec: "aac", BitRate: 128_000, IsDefault: true},
	}
	store := buildHLSStoreWithStreams(t, "sess-hls", clipPath, model.TicksFromDuration(30*time.Second), 4_128_000, streams)
	srv := newHLSServer(t, store)
	defer func() {
		if sess := srv.getHLSSession("sess-hls"); sess != nil {
			sess.mu.Lock()
			sess.lastAccess = time.Now().Add(-2 * hlsIdleTimeout)
			sess.mu.Unlock()
			srv.reapHLSSessions()
		}
	}()

	if rec := get(t, srv, "/Videos/sess-hls/main.m3u8"); rec.Code != http.StatusOK {
		t.Fatalf("main.m3u8 status = %d (%s)", rec.Code, rec.Body.String())
	}
	if rec := get(t, srv, "/Videos/sess-hls/hls/seg0.ts"); rec.Code != http.StatusOK {
		t.Fatalf("seg0.ts status = %d (%s)", rec.Code, rec.Body.String())
	}
	if rec := get(t, srv, "/Videos/sess-hls/hls/seg1.ts"); rec.Code != http.StatusOK {
		t.Fatalf("seg1.ts status = %d (%s)", rec.Code, rec.Body.String())
	}
	if rec := get(t, srv, "/Videos/sess-hls/hls/seg2.ts"); rec.Code != http.StatusOK {
		t.Fatalf("seg2.ts status = %d (%s)", rec.Code, rec.Body.String())
	}

	sessions := getSessions(t, srv)
	if len(sessions) != 1 {
		t.Fatalf("/Sessions = %d, want the one HLS session", len(sessions))
	}
	s := sessions[0]
	if s.Item == nil || s.Item.Name != "HLS Test Film" {
		t.Fatalf("NowPlayingItem = %+v, want the HLS test film", s.Item)
	}
	if s.Play == nil || s.Play.Method != "Transcode" {
		t.Fatalf("PlayState = %+v, want PlayMethod Transcode", s.Play)
	}
	if s.Play.Position != 60_000_000 {
		t.Errorf("PositionTicks = %d, want 60000000 (seg2 starts at 6s)", s.Play.Position)
	}
	if s.Trans == nil {
		t.Fatal("TranscodingInfo = nil, want the HLS plan's info (the board's TRANSCODING row)")
	}
	if s.Trans.Width != 1280 || s.Trans.Height != 720 {
		t.Errorf("TranscodingInfo dims = %dx%d, want 1280x720", s.Trans.Width, s.Trans.Height)
	}
	if s.Trans.Bitrate <= 0 {
		t.Errorf("TranscodingInfo.Bitrate = %d, want the plan's total bitrate", s.Trans.Bitrate)
	}
}
