package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gofin/internal/catalog"
	"gofin/internal/webui"
)

// Phase 2bi pins (WO 010): the encoder error reports.
// The encode paths are driven with fake ffmpeg shell
// scripts — hermetic, no real encoder — the way the
// session-truth pins drive them with a missing path.

// fakeFFmpeg writes an executable shell script standing
// in for ffmpeg and returns its path.
func fakeFFmpeg(t *testing.T, script string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "fake-ffmpeg")
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

// failingFFmpeg is the instant-death encoder: words on
// stderr, nothing on stdout, a non-zero exit.
const failingFFmpeg = "#!/bin/sh\necho 'fake encoder boom: no stream found in input' >&2\nexit 1\n"

// transcodeServer builds a one-movie server whose
// configured ffmpeg is the given binary.
func transcodeServer(t *testing.T, ffmpegPath string) (*Server, string) {
	t.Helper()
	store, _, movieID := buildTestStore(t)
	cfg := testConfigStore(t)
	settings := cfg.Get()
	settings.FFmpegPath = ffmpegPath
	if err := cfg.Update(settings); err != nil {
		t.Fatal(err)
	}
	return New(store, cfg, "test"), movieID
}

func askTranscode(t *testing.T, handler http.Handler, movieID, ua string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest("GET", "/Videos/"+movieID+"/stream?static=false", nil)
	if ua != "" {
		req.Header.Set("User-Agent", ua)
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

const reportTestUA = "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0 Safari/537.36"

// TestProgressiveFailureFilesReport is the core pin: a
// progressive encode that dies before producing output
// files exactly one report, and the report carries the
// encoder's stderr verbatim, the item, the session and
// the door.
func TestProgressiveFailureFilesReport(t *testing.T) {
	srv, movieID := transcodeServer(t, fakeFFmpeg(t, failingFFmpeg))
	rec := askTranscode(t, srv, movieID, reportTestUA)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500 (body: %s)", rec.Code, rec.Body.String())
	}
	reports := srv.errorReportsSnapshot()
	if len(reports) != 1 {
		t.Fatalf("filed %d reports, want exactly 1", len(reports))
	}
	rep := reports[0]
	if rep.ItemId != movieID {
		t.Errorf("ItemId = %q, want %q", rep.ItemId, movieID)
	}
	if rep.ItemName == "" {
		t.Error("ItemName is empty, want the movie's name")
	}
	if rep.Kind != errKindExitedEarly {
		t.Errorf("Kind = %q, want %q", rep.Kind, errKindExitedEarly)
	}
	if !strings.Contains(rep.EncoderOutput, "fake encoder boom: no stream found in input") {
		t.Errorf("EncoderOutput = %q, want the encoder's stderr verbatim", rep.EncoderOutput)
	}
	if rep.Source != "8096" {
		t.Errorf("Source = %q, want 8096 (the unstamped door)", rep.Source)
	}
	if rep.SessionId == "" {
		t.Error("SessionId is empty, want the stream session's Id")
	}
	if rep.Client != "GoFin Web" || rep.Device != "Linux" {
		t.Errorf("Client/Device = %q/%q, want GoFin Web/Linux", rep.Client, rep.Device)
	}
	if rep.Time.Location() != time.UTC {
		t.Errorf("Time location = %v, want UTC", rep.Time.Location())
	}
}

// TestHealthyTranscodeFilesNothing: an encode that
// produces output and exits clean files no report —
// the capture is passive and healthy playback is
// untouched.
func TestHealthyTranscodeFilesNothing(t *testing.T) {
	healthy := "#!/bin/sh\nprintf 'FAKEMP4CHUNK'\nexit 0\n"
	srv, movieID := transcodeServer(t, fakeFFmpeg(t, healthy))
	rec := askTranscode(t, srv, movieID, reportTestUA)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body: %s)", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "FAKEMP4CHUNK") {
		t.Fatalf("body = %q, want the encoder's bytes", rec.Body.String())
	}
	if got := srv.errorReportsSnapshot(); len(got) != 0 {
		t.Errorf("filed %d reports for a healthy encode, want 0", len(got))
	}
}

// TestErrorReportDoorAttribution: the same failure
// driven through each door files its Source from the
// door's role — the iPhone stamp reads "8097", its
// absence "8096" — and the answers on the wire are
// identical either way.
func TestErrorReportDoorAttribution(t *testing.T) {
	srv, movieID := transcodeServer(t, fakeFFmpeg(t, failingFFmpeg))
	if rec := askTranscode(t, srv, movieID, reportTestUA); rec.Code != http.StatusInternalServerError {
		t.Fatalf("8096 ask: status = %d, want 500", rec.Code)
	}
	if rec := askTranscode(t, webui.WithIPhoneFace(srv), movieID, reportTestUA); rec.Code != http.StatusInternalServerError {
		t.Fatalf("8097 ask: status = %d, want 500", rec.Code)
	}
	reports := srv.errorReportsSnapshot()
	if len(reports) != 2 {
		t.Fatalf("filed %d reports, want 2", len(reports))
	}
	// Newest first: the iPhone-door report leads.
	if reports[0].Source != "8097" {
		t.Errorf("newest report Source = %q, want 8097", reports[0].Source)
	}
	if reports[1].Source != "8096" {
		t.Errorf("oldest report Source = %q, want 8096", reports[1].Source)
	}
}

// TestErrorReportsCapAndReload: the store keeps the
// newest 50, persists them 0600, and a fresh server
// loads them back in the same order; a corrupt file is
// moved aside, never fatal.
func TestErrorReportsCapAndReload(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "errorreports.json")
	srv := New(catalog.New(""), testConfigStore(t), "test")
	srv.ErrorReportsFile = path
	attr := encodeAttribution{itemID: "item-x", itemName: "Film X", sessionID: "sess-1", source: "8096", client: "GoFin Web", device: "Linux"}
	for i := 0; i < errorReportsCap+5; i++ {
		srv.fileErrorReport(attr, fmt.Sprintf("kind-%02d", i), "encoder words")
	}
	reports := srv.errorReportsSnapshot()
	if len(reports) != errorReportsCap {
		t.Fatalf("kept %d reports, want the %d cap", len(reports), errorReportsCap)
	}
	if reports[0].Kind != "kind-54" || reports[errorReportsCap-1].Kind != "kind-05" {
		t.Errorf("order = %q … %q, want newest-first kind-54 … kind-05", reports[0].Kind, reports[errorReportsCap-1].Kind)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("reports file not persisted: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Errorf("reports file mode = %o, want 600", perm)
	}

	srv2 := New(catalog.New(""), testConfigStore(t), "test")
	srv2.ErrorReportsFile = path
	srv2.LoadErrorReports()
	loaded := srv2.errorReportsSnapshot()
	if len(loaded) != errorReportsCap {
		t.Fatalf("reloaded %d reports, want %d", len(loaded), errorReportsCap)
	}
	if loaded[0].Id != reports[0].Id || loaded[0].Kind != "kind-54" {
		t.Errorf("reloaded head = %q/%q, want %q/kind-54", loaded[0].Id, loaded[0].Kind, reports[0].Id)
	}

	corruptPath := filepath.Join(dir, "errorreports-corrupt.json")
	if err := os.WriteFile(corruptPath, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	srv3 := New(catalog.New(""), testConfigStore(t), "test")
	srv3.ErrorReportsFile = corruptPath
	srv3.LoadErrorReports()
	if got := srv3.errorReportsSnapshot(); len(got) != 0 {
		t.Errorf("corrupt load filed %d reports, want 0 (start clean)", len(got))
	}
	asides, err := filepath.Glob(corruptPath + ".corrupt-*")
	if err != nil || len(asides) != 1 {
		t.Errorf("corrupt file moved aside: glob = %v, %v; want exactly one .corrupt-* sibling", asides, err)
	}
}

// TestErrorReportsRouteAuth: the retrieval route is
// gated like /Users/Me — no token and a dead token
// both 401 with the house words, a signed-in token
// reads the reports newest-first.
func TestErrorReportsRouteAuth(t *testing.T) {
	srv, _ := transcodeServer(t, fakeFFmpeg(t, failingFFmpeg))
	attr := encodeAttribution{itemID: "item-x", itemName: "Film X", sessionID: "sess-1", source: "8096"}
	srv.fileErrorReport(attr, "first filed", "out one")
	srv.fileErrorReport(attr, "second filed", "out two")

	get := func(token string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("GET", "/System/ErrorReports", nil)
		if token != "" {
			req.Header.Set("X-Emby-Token", token)
		}
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		return rec
	}
	if rec := get(""); rec.Code != http.StatusUnauthorized {
		t.Errorf("no token: status = %d, want 401", rec.Code)
	} else if !strings.Contains(rec.Body.String(), "A valid access token is required") {
		t.Errorf("no token: body = %q, want the house 401 words", rec.Body.String())
	}
	if rec := get("dead-token"); rec.Code != http.StatusUnauthorized {
		t.Errorf("dead token: status = %d, want 401", rec.Code)
	}
	token := signIn(t, srv, "testuser", "")
	rec := get(token)
	if rec.Code != http.StatusOK {
		t.Fatalf("signed in: status = %d, want 200 (body: %s)", rec.Code, rec.Body.String())
	}
	var reports []ErrorReport
	if err := json.Unmarshal(rec.Body.Bytes(), &reports); err != nil {
		t.Fatalf("route body does not parse: %v", err)
	}
	if len(reports) != 2 {
		t.Fatalf("route returned %d reports, want 2", len(reports))
	}
	if reports[0].Kind != "second filed" || reports[1].Kind != "first filed" {
		t.Errorf("route order = %q, %q; want newest first", reports[0].Kind, reports[1].Kind)
	}
}

// TestHLSInstantExitFilesReport: an HLS encoder that
// exits non-zero the moment it starts — before any
// segment — fails the session and files its report
// under the session's minted Id, with its stderr.
func TestHLSInstantExitFilesReport(t *testing.T) {
	store := buildHLSStore(t, "hls-err-item", filepath.Join(t.TempDir(), "film.mkv"), 600_000_000, 8_000_000)
	cfg := testConfigStore(t)
	settings := cfg.Get()
	settings.FFmpegPath = fakeFFmpeg(t, failingFFmpeg)
	if err := cfg.Update(settings); err != nil {
		t.Fatal(err)
	}
	srv := New(store, cfg, "test")
	srv.TranscodeDir = t.TempDir()
	// Drain sessions before the TempDir cleanup, the
	// newHLSServer pattern.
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

	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest("GET", "/Videos/hls-err-item/master.m3u8", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("master playlist: status = %d, want 200 (body: %s)", rec.Code, rec.Body.String())
	}
	sess := srv.getHLSSession("hls-err-item")
	if sess == nil {
		t.Fatal("no HLS session was created")
	}
	if sess.id == "" {
		t.Error("session Id is empty, want one minted at creation")
	}
	deadline := time.Now().Add(10 * time.Second)
	for sess.getState() != hlsFailed && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if sess.getState() != hlsFailed {
		t.Fatalf("session state = %v, want hlsFailed", sess.getState())
	}
	reports := srv.errorReportsSnapshot()
	if len(reports) != 1 {
		t.Fatalf("filed %d reports, want exactly 1", len(reports))
	}
	rep := reports[0]
	if rep.Kind != errKindExitedEarly {
		t.Errorf("Kind = %q, want %q", rep.Kind, errKindExitedEarly)
	}
	if rep.SessionId != sess.id {
		t.Errorf("SessionId = %q, want the session's Id %q", rep.SessionId, sess.id)
	}
	if rep.ItemId != "hls-err-item" {
		t.Errorf("ItemId = %q, want hls-err-item", rep.ItemId)
	}
	if !strings.Contains(rep.EncoderOutput, "fake encoder boom: no stream found in input") {
		t.Errorf("EncoderOutput = %q, want the encoder's stderr verbatim", rep.EncoderOutput)
	}
}
