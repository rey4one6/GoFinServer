package server

import (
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

// Phase 2ax session truth — the fix for the defect the
// independent proof found in the playback guard: a guarded
// browser play (a static ask the guard rerouted to a
// transcode) was recorded in /Sessions as DirectPlay,
// because the bare guarded stream noted no lasting session
// server-side and the web player's own Playing report —
// "DirectPlay", in good faith: from its side the ask
// simply worked — was never corrected by the server's own
// Transcode decision. The status board reads /Sessions, so
// it would have drawn a green DIRECT PLAY pill for a
// transcoding session.
//
// These tests pin the two halves of the fix:
//   - the guarded stream notes its session HLS-style
//     (registered at stream time, left to the stale window
//     when the handler returns), so /Sessions carries the
//     server's Transcode word with no client report at
//     all;
//   - a client report for the same client and item cannot
//     downgrade a server-stamped method, while everything
//     else the report carries (position, pause) still
//     lands — and an ordinary direct play's report still
//     reads DirectPlay.

// guardedServer builds the Broly-shaped catalog and a
// server whose configured ffmpeg does not exist: the
// guarded ask reaches the transcode path, the session is
// noted, and the encode then fails to start (501). That
// keeps the noting pins hermetic — no ffmpeg required —
// the way the guard's routing test used the
// transcoding-disabled 501.
func guardedServer(t *testing.T) (*Server, string) {
	t.Helper()
	store, _, movieID := buildGuardStore(t, "Dragon Ball Super Broly (2018).mkv", "hevc")
	cfg := testConfigStore(t)
	settings := cfg.Get()
	settings.FFmpegPath = filepath.Join(t.TempDir(), "no-such-ffmpeg")
	if err := cfg.Update(settings); err != nil {
		t.Fatal(err)
	}
	return New(store, cfg, "test"), movieID
}

func guardedAsk(t *testing.T, srv *Server, movieID string) {
	t.Helper()
	req := httptest.NewRequest("GET", "/Videos/"+movieID+"/stream?static=true", nil)
	req.Header.Set("User-Agent", chromeUA)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotImplemented {
		t.Fatalf("guarded static ask: status = %d, want 501 (the transcode path's configured-ffmpeg failure)", rec.Code)
	}
}

func postReport(t *testing.T, srv *Server, path, ua, body string) {
	t.Helper()
	req := httptest.NewRequest("POST", path, strings.NewReader(body))
	req.Header.Set("User-Agent", ua)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("POST %s: status = %d, want 204", path, rec.Code)
	}
}

// TestGuardedStreamNotesTranscodeSession is case (a) at
// the noting level: after a guarded stream request — and
// with no client report of any kind — /Sessions carries
// the session as Transcode, with its TranscodingInfo.
// Before the fix the progressive path ended its session
// with the handler, so this listing was empty.
func TestGuardedStreamNotesTranscodeSession(t *testing.T) {
	srv, movieID := guardedServer(t)
	guardedAsk(t, srv, movieID)

	sessions := getSessions(t, srv)
	if len(sessions) != 1 {
		t.Fatalf("/Sessions = %d sessions, want the one guarded session", len(sessions))
	}
	s := sessions[0]
	if s.Item == nil {
		t.Fatal("session with nil NowPlayingItem")
	}
	if s.Play == nil || s.Play.Method != "Transcode" {
		t.Fatalf("PlayState = %+v, want PlayMethod Transcode (the server's own decision)", s.Play)
	}
	if s.Trans == nil {
		t.Error("TranscodingInfo = nil, want the transcode plan's block")
	}
	if s.Client != "GoFin Web" {
		t.Errorf("Client = %q, want GoFin Web", s.Client)
	}
}

// TestGuardedStreamNotesTranscodeSessionEndToEnd is case
// (a) with a real encode: the guarded ask plays (200, the
// progressive MP4), the handler returns — and the session
// is still listed as Transcode afterwards, where the
// pre-fix noting removed it with the handler.
func TestGuardedStreamNotesTranscodeSessionEndToEnd(t *testing.T) {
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
		t.Fatalf("guarded ask: status = %d, want 200 (body: %s)", rec.Code, rec.Body.String())
	}

	sessions := getSessions(t, srv)
	if len(sessions) != 1 {
		t.Fatalf("/Sessions = %d sessions after the guarded stream, want 1", len(sessions))
	}
	s := sessions[0]
	if s.Play == nil || s.Play.Method != "Transcode" {
		t.Fatalf("PlayState = %+v, want PlayMethod Transcode", s.Play)
	}
	if s.Trans == nil {
		t.Error("TranscodingInfo = nil, want the transcode plan's block")
	}
}

// TestGuardedReportCannotDowngrade is case (b): the web
// player's own report flow — Playing, then Progress, both
// asserting DirectPlay, exactly as the shipped player
// builds them — lands beside the guarded stream session,
// and the listing still says Transcode on every row, while
// the report's own facts (position, pause) land intact.
func TestGuardedReportCannotDowngrade(t *testing.T) {
	srv, movieID := guardedServer(t)
	guardedAsk(t, srv, movieID)

	postReport(t, srv, "/Sessions/Playing", chromeUA,
		`{"ItemId":"`+movieID+`","PlaySessionId":"truth-ps1","PlayMethod":"DirectPlay","PositionTicks":420000000}`)
	postReport(t, srv, "/Sessions/Playing/Progress", chromeUA,
		`{"ItemId":"`+movieID+`","PlaySessionId":"truth-ps1","PlayMethod":"DirectPlay","PositionTicks":430000000,"IsPaused":true}`)

	sessions := getSessions(t, srv)
	if len(sessions) != 2 {
		t.Fatalf("/Sessions = %d sessions, want 2 (stream + reported)", len(sessions))
	}
	var reported *jfSession
	for i := range sessions {
		s := &sessions[i]
		if s.Play == nil {
			t.Fatalf("session %d has nil PlayState", i)
		}
		if s.Play.Method == "DirectPlay" {
			t.Errorf("session %d reads DirectPlay for a guarded transcode (position %d)", i, s.Play.Position)
		}
		if s.Play.Method != "Transcode" {
			t.Errorf("session %d PlayMethod = %q, want Transcode", i, s.Play.Method)
		}
		if s.Play.Position == 430000000 {
			reported = s
		}
	}
	if reported == nil {
		t.Fatal("the reported session (position 430000000) is missing — the report's facts must land")
	}
	if !reported.Play.Paused {
		t.Error("reported IsPaused = false, want true (the report's pause is preserved)")
	}
}

// TestDirectPlayReportStaysDirectPlay is case (c): an
// ordinary direct play — Kodi asking for the file itself
// and getting it — reported by the client as DirectPlay
// still reads DirectPlay on every row. No regression.
func TestDirectPlayReportStaysDirectPlay(t *testing.T) {
	store, content, movieID := buildGuardStore(t, "Dragon Ball Super Broly (2018).mkv", "hevc")
	srv := New(store, testConfigStore(t), "test")

	req := httptest.NewRequest("GET", "/Videos/"+movieID+"/stream?static=true", nil)
	req.Header.Set("User-Agent", kodiUA)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("kodi static ask: status = %d, want 200", rec.Code)
	}
	if rec.Body.String() != string(content) {
		t.Fatal("kodi static ask did not return the file itself")
	}

	postReport(t, srv, "/Sessions/Playing", kodiUA,
		`{"ItemId":"`+movieID+`","PlaySessionId":"truth-ps2","PlayMethod":"DirectPlay","PositionTicks":99000000}`)

	sessions := getSessions(t, srv)
	if len(sessions) != 2 {
		t.Fatalf("/Sessions = %d sessions, want 2 (stream + reported)", len(sessions))
	}
	var reported *jfSession
	for i := range sessions {
		s := &sessions[i]
		if s.Play == nil || s.Play.Method != "DirectPlay" {
			t.Errorf("session %d PlayState = %+v, want PlayMethod DirectPlay", i, s.Play)
		}
		if s.Play != nil && s.Play.Position == 99000000 {
			reported = s
		}
	}
	if reported == nil {
		t.Error("the reported session (position 99000000) is missing")
	}
	if reported != nil && reported.Client != "Kodi" {
		t.Errorf("reported Client = %q, want Kodi", reported.Client)
	}
}
