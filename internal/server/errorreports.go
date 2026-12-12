package server

import (
	"encoding/json"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	"gofin/internal/auth"
	"gofin/internal/model"
	"gofin/internal/webui"
)

// Encoder error reports (Phase 2bi, WO 010).
//
// Born from a 2026-11-25 transcode stall: an HLS
// encode produced no segment within its deadline and the
// journal's whole record was that one line — the encoder
// ran at -loglevel error with its output going nowhere,
// so there was nothing to prove the cause from. Now, when
// an encode fails, the server files a report: what was
// playing, when, through which door, for which session,
// what kind of failure it was (in plain terms), and what
// the encoder actually said — the tail of ffmpeg's
// stderr, captured as it ran.
//
// The capture is passive: a tail writer rides on the
// encoder command's stderr on the two shared encode
// paths every face plays through (streamTranscode for
// the progressive path, runHLSSession for HLS — see
// transcode.go and hls.go). Healthy playback is
// untouched: an encode that succeeds files nothing, and
// neither does one whose failure the design calls no
// failure — a client that walked away mid-stream (the
// command runs under the request's context; its death
// is the client's, not the encoder's), a VA-API attempt
// that fell back to a healthy CPU attempt, an HLS
// session the idle reaper killed, or the subtitle /
// thumbnail / probe ffmpeg calls, which are not wired
// here at all.
//
// The store follows the user-state pattern (Phase 2am):
// in-memory newest-first, persisted to one JSON file in
// the data directory (errorreports.json beside
// userdata.json), saved synchronously as each report is
// filed so a crash cannot take the newest evidence with
// it, and loaded at startup. The list is capped — the
// newest errorReportsCap reports are kept; older ones
// fall off the end, in memory and on disk alike.
//
// Retrieval is one route, GET /System/ErrorReports,
// gated the way /Users/Me is gated: a valid token or a
// 401. There is no unauthenticated form.

// errorReportsFileVersion is the on-disk format version.
const errorReportsFileVersion = 1

// errorReportsCap is how many reports are kept, newest
// first. A report is a failure's fingerprint, not a log:
// fifty is a deep bench of evidence, and the cap keeps
// the file (and the encoder output it carries) bounded.
const errorReportsCap = 50

// encoderOutputTailBytes is how much of the encoder's
// stderr a report keeps: the LAST bytes, where ffmpeg
// states its verdict — the head of its output is banner
// and stream inventory. The writer is mutex-guarded
// because the encoder's output is copied on os/exec's
// goroutine while the encode's owner reads the tail.
const encoderOutputTailBytes = 8 * 1024

// The failure kinds, in plain terms — the words a person
// scanning the report list reads. One vocabulary across
// both encode paths, so the same death reads the same
// whichever door it came through.
const (
	// errKindStartFailed: the encoder process could not
	// be started at all. No stderr exists for these, so
	// the report's EncoderOutput is empty — the kind is
	// the whole story.
	errKindStartFailed = "Encoder failed to start"
	// errKindExitedEarly: the encoder exited non-zero
	// before producing any output (progressive) or its
	// first segment (HLS).
	errKindExitedEarly = "Encoder exited before producing output"
	// errKindNoOutput: the progressive encoder exited
	// without error but produced no bytes at all — there
	// is nothing to fall back from and nothing to serve.
	errKindNoOutput = "Transcode produced no output"
	// errKindHLSNoSegment: the HLS encoder was still
	// running at the first-segment deadline but had
	// produced no segment — the stalled-film shape.
	errKindHLSNoSegment = "HLS session produced no segment in time"
	// errKindDiedMidStream: the encoder had committed
	// (bytes or a first segment were served) and then
	// exited non-zero mid-run.
	errKindDiedMidStream = "Encoder died mid-stream"
)

// ErrorReport is one filed encoder failure.
type ErrorReport struct {
	Id       string    `json:"Id"`
	Time     time.Time `json:"Time"` // UTC
	ItemId   string    `json:"ItemId"`
	ItemName string    `json:"ItemName"`
	// SessionId is the playback session the encode
	// belonged to: the stream session's Id on the
	// progressive path, the HLS session's Id (minted at
	// creation, Phase 2bi) on the HLS path.
	SessionId string `json:"SessionId"`
	Kind      string `json:"Kind"`
	// Source names the door the request came through,
	// by ROLE: "8097" when the request carries the
	// iPhone-door stamp (webui.WithIPhoneFace), else
	// "8096". The server package cannot see the literal
	// socket; in the shipped configuration the roles are
	// the 8097 and 8096 doors exactly.
	Source string `json:"Source"`
	// Client and Device are the board's labels for the
	// requesting user agent (clientLabels' vocabulary).
	Client        string `json:"Client"`
	Device        string `json:"Device"`
	EncoderOutput string `json:"EncoderOutput"` // stderr tail, verbatim
}

// errorReportsDoc is the on-disk reports document.
type errorReportsDoc struct {
	Version int           `json:"Version"`
	Reports []ErrorReport `json:"Reports"`
}

// tailWriter is an io.Writer keeping only the last
// encoderOutputTailBytes written to it. It rides on an
// encoder command's Stderr: ffmpeg's verdict lands at
// the end of its output, and the whole stream can be
// far larger than a report should carry.
type tailWriter struct {
	mu  sync.Mutex
	buf []byte
}

func (w *tailWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.buf = append(w.buf, p...)
	if len(w.buf) > encoderOutputTailBytes {
		w.buf = append(w.buf[:0], w.buf[len(w.buf)-encoderOutputTailBytes:]...)
	}
	return len(p), nil
}

// String returns the captured tail.
func (w *tailWriter) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return string(w.buf)
}

// encodeAttribution is who an encode belongs to, for the
// report it may file: the item, the session, and the
// door/client labels of the request that started it. The
// progressive path builds it from its request; an HLS
// session carries the attribution of the request that
// created it (its handlers pass it in at creation — the
// runner itself never sees a request).
type encodeAttribution struct {
	itemID    string
	itemName  string
	sessionID string
	source    string
	client    string
	device    string
}

// attributionForRequest builds an encode's attribution
// from the request that started it.
func attributionForRequest(r *http.Request, it *model.Item, sessionID string) encodeAttribution {
	client, device := clientLabels(r.UserAgent())
	source := "8096"
	if webui.IPhoneFace(r) {
		source = "8097"
	}
	return encodeAttribution{
		itemID:    it.ID,
		itemName:  it.Name,
		sessionID: sessionID,
		source:    source,
		client:    client,
		device:    device,
	}
}

// LoadErrorReports reads the file named by
// s.ErrorReportsFile into the in-memory store. main
// calls it once, right after New and setting the field
// (the LoadUserState pattern). An empty path or a
// missing file is a clean first run. A file that does
// not parse is moved aside and logged; the server
// starts clean either way — this never fails.
func (s *Server) LoadErrorReports() {
	path := s.ErrorReportsFile
	if path == "" {
		return
	}
	s.errorReportsMu.Lock()
	if s.errorReportsLoaded {
		s.errorReportsMu.Unlock()
		return
	}
	s.errorReportsLoaded = true
	s.errorReportsMu.Unlock()

	data, err := os.ReadFile(path)
	if err != nil {
		if !os.IsNotExist(err) {
			log.Printf("error reports: could not read %s: %v (starting clean)", path, err)
		}
		return
	}
	var doc errorReportsDoc
	if err := json.Unmarshal(data, &doc); err != nil {
		aside := path + ".corrupt-" + time.Now().Format("20060102-150405")
		if rerr := os.Rename(path, aside); rerr != nil {
			log.Printf("error reports: %s does not parse (%v) and could not be moved aside (%v); starting clean, the file will be overwritten on first save", path, err, rerr)
		} else {
			log.Printf("error reports: %s does not parse (%v); moved aside to %s, starting clean", path, err, aside)
		}
		return
	}
	if len(doc.Reports) > errorReportsCap {
		doc.Reports = doc.Reports[:errorReportsCap]
	}
	s.errorReportsMu.Lock()
	s.errorReports = doc.Reports
	s.errorReportsMu.Unlock()
	if len(doc.Reports) > 0 {
		log.Printf("error reports: loaded %d reports from %s", len(doc.Reports), path)
	}
}

// fileErrorReport files one report: prepended to the
// in-memory list (newest first, capped), persisted
// synchronously when a reports file is wired, and
// journaled as one line (id + item + kind). The encode
// paths call it exactly once per failed encode, at the
// point the failure is final.
func (s *Server) fileErrorReport(attr encodeAttribution, kind, encoderOutput string) {
	rep := ErrorReport{
		Id:            newSessionID(),
		Time:          time.Now().UTC(),
		ItemId:        attr.itemID,
		ItemName:      attr.itemName,
		SessionId:     attr.sessionID,
		Kind:          kind,
		Source:        attr.source,
		Client:        attr.client,
		Device:        attr.device,
		EncoderOutput: encoderOutput,
	}
	s.errorReportsMu.Lock()
	s.errorReports = append([]ErrorReport{rep}, s.errorReports...)
	if len(s.errorReports) > errorReportsCap {
		s.errorReports = s.errorReports[:errorReportsCap]
	}
	s.saveErrorReportsLocked()
	s.errorReportsMu.Unlock()
	log.Printf("gofin: error report %s filed for %s (%s): %s", rep.Id, rep.ItemName, rep.ItemId, rep.Kind)
}

// saveErrorReportsLocked writes the reports file
// atomically (temp file in the same directory + rename,
// the settings store's shape; the temp file is created
// 0600 and the rename carries that onto the target). A
// failed write is logged; the in-memory list stands
// regardless. Called with errorReportsMu held.
func (s *Server) saveErrorReportsLocked() {
	path := s.ErrorReportsFile
	if path == "" {
		return
	}
	doc := errorReportsDoc{Version: errorReportsFileVersion, Reports: s.errorReports}
	data, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		log.Printf("error reports: could not encode reports for %s: %v", path, err)
		return
	}
	data = append(data, '\n')
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		log.Printf("error reports: could not create dir %s: %v", dir, err)
		return
	}
	tmp, err := os.CreateTemp(dir, ".errorreports-*.tmp")
	if err != nil {
		log.Printf("error reports: could not create temp file in %s: %v", dir, err)
		return
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName) // no-op after a successful rename
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		log.Printf("error reports: could not write %s: %v", tmpName, err)
		return
	}
	if err := tmp.Close(); err != nil {
		log.Printf("error reports: could not write %s: %v", tmpName, err)
		return
	}
	if err := os.Rename(tmpName, path); err != nil {
		log.Printf("error reports: could not save %s: %v", path, err)
		return
	}
}

// errorReportsSnapshot returns the filed reports,
// newest first.
func (s *Server) errorReportsSnapshot() []ErrorReport {
	s.errorReportsMu.Lock()
	defer s.errorReportsMu.Unlock()
	out := make([]ErrorReport, len(s.errorReports))
	copy(out, s.errorReports)
	return out
}

// handleErrorReports serves GET /System/ErrorReports:
// the filed encoder error reports, newest first. The
// gate is handleUsersMe's shape — a valid token via
// authStore.Lookup, else 401. Deliberately NOT
// userScope, which accepts requests carrying no token
// at all: the reports carry the encoder's words and the
// household's viewing, and they answer only to a
// signed-in client.
func (s *Server) handleErrorReports(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.authStore.Lookup(auth.TokenFromRequest(r)); !ok {
		http.Error(w, "A valid access token is required", http.StatusUnauthorized)
		return
	}
	reports := s.errorReportsSnapshot()
	if reports == nil {
		reports = []ErrorReport{}
	}
	writeJSON(w, http.StatusOK, reports)
}
