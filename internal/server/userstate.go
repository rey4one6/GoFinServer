package server

import (
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"time"

	"gofin/internal/auth"
)

// User-state persistence (Phase 2am): the Phase 2d facts
// that used to live only in RAM — per-user item data
// (played, resume points, likes) and the minted auth
// tokens — written to one JSON file in the data directory,
// so a server restart no longer wipes watched state or
// signs every client out.
//
// The shape follows the house patterns: the settings
// store's atomic save (temp file in the same directory +
// rename, parent dir created on demand) and the catalog
// snapshot's posture (one JSON document, loaded at
// startup, a missing file is a first run, not an error).
// The one user's identity itself (name + password hash)
// already persists in the settings file; this file carries
// the state that hangs off that user, labelled with the
// user name it was written under.
//
// Live playback sessions (playSessions, reportedSessions —
// who is playing right now) are deliberately NOT here:
// they describe the running server, not the user's
// records, and they rebuild from client reports.
//
// Failure honesty: a corrupt state file never takes the
// server down. It is moved aside (kept, not deleted),
// logged, and the server starts clean — the same facts
// can be re-earned by watching, and clients re-sign-in.

// userStateFileVersion is the on-disk format version.
const userStateFileVersion = 1

// userStateSaveDelay is the debounce between a mutation
// and the write it schedules: progress reports arrive in
// bursts, and one write per burst is enough. The window
// is also the most a hard kill can lose.
const userStateSaveDelay = 500 * time.Millisecond

// userStateDoc is the on-disk user-state document.
type userStateDoc struct {
	Version  int                     `json:"Version"`
	UserName string                  `json:"UserName"`
	Items    map[string]itemUserData `json:"Items"`
	Tokens   []auth.Session          `json:"Tokens"`
}

// LoadUserState reads the state file named by
// s.UserStateFile into the in-memory stores. main calls
// it once, right after New and setting the field (the
// TranscodeDir/SweepStaleTranscodeScratch pattern). An
// empty path or a missing file is a clean first run. A
// file that does not parse is moved aside and logged; the
// server starts clean either way — this never fails.
func (s *Server) LoadUserState() {
	path := s.UserStateFile
	if path == "" {
		return
	}
	s.userStateMu.Lock()
	if s.userStateLoaded {
		s.userStateMu.Unlock()
		return
	}
	s.userStateLoaded = true
	s.userStateMu.Unlock()

	data, err := os.ReadFile(path)
	if err != nil {
		if !os.IsNotExist(err) {
			log.Printf("user state: could not read %s: %v (starting clean)", path, err)
		}
		return
	}
	var doc userStateDoc
	if err := json.Unmarshal(data, &doc); err != nil {
		aside := path + ".corrupt-" + time.Now().Format("20060102-150405")
		if rerr := os.Rename(path, aside); rerr != nil {
			log.Printf("user state: %s does not parse (%v) and could not be moved aside (%v); starting clean, the file will be overwritten on first save", path, err, rerr)
		} else {
			log.Printf("user state: %s does not parse (%v); moved aside to %s, starting clean", path, err, aside)
		}
		return
	}
	if len(doc.Items) > 0 {
		s.userDataMu.Lock()
		if s.userData == nil {
			s.userData = make(map[string]*itemUserData, len(doc.Items))
		}
		for id, rec := range doc.Items {
			r := rec
			s.userData[id] = &r
		}
		s.userDataMu.Unlock()
	}
	if len(doc.Tokens) > 0 {
		s.authStore.Restore(doc.Tokens)
	}
	log.Printf("user state: loaded %d item records and %d tokens from %s", len(doc.Items), len(doc.Tokens), path)
}

// noteUserStateChanged marks the state dirty and arms the
// debounced save. Every mutation of the persisted facts
// calls it: the userdata.go writes and token creation in
// auth.go. A no-op when no state file is wired (the
// memory-only posture of tests and Phase 2d).
//
// It is called with userDataMu held (the mutators defer
// it), so it must never reach for userDataMu itself — it
// only touches the userState bookkeeping, and the flush
// snapshots under the store locks after releasing it.
// That one-way lock order (userDataMu → userStateMu, and
// the flush's short userStateMu → release → store locks)
// is what keeps the pair deadlock-free.
func (s *Server) noteUserStateChanged() {
	if s.UserStateFile == "" {
		return
	}
	s.userStateMu.Lock()
	defer s.userStateMu.Unlock()
	s.userStateDirty = true
	s.userStateGen++
	if s.userStateTimer != nil {
		s.userStateTimer.Stop()
	}
	s.userStateTimer = time.AfterFunc(userStateSaveDelay, s.flushUserState)
}

// FlushUserState writes the state file now if anything is
// dirty. Tests call it to make a save deterministic; a
// future graceful-shutdown path should call it too.
func (s *Server) FlushUserState() {
	s.userStateMu.Lock()
	if s.userStateTimer != nil {
		s.userStateTimer.Stop()
		s.userStateTimer = nil
	}
	s.userStateMu.Unlock()
	s.flushUserState()
}

// flushUserState snapshots the stores and writes the file
// atomically (temp file in the same directory + rename,
// the settings store's shape). A failed write is logged
// and leaves the dirty flag set, so the next mutation
// retries. The generation counter settles the race with a
// mutation landing mid-write: the flag only clears when
// nothing changed while the write was in flight (a newer
// mutation's own debounced save is already armed anyway).
func (s *Server) flushUserState() {
	path := s.UserStateFile
	if path == "" {
		return
	}
	s.userStateFlushMu.Lock()
	defer s.userStateFlushMu.Unlock()
	s.userStateMu.Lock()
	if !s.userStateDirty {
		s.userStateMu.Unlock()
		return
	}
	gen := s.userStateGen
	s.userStateMu.Unlock()

	doc := userStateDoc{
		Version:  userStateFileVersion,
		UserName: s.settings().UserName,
		Items:    make(map[string]itemUserData, len(s.userData)),
	}
	s.userDataMu.Lock()
	for id, rec := range s.userData {
		doc.Items[id] = *rec
	}
	s.userDataMu.Unlock()
	doc.Tokens = s.authStore.Sessions()

	data, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		log.Printf("user state: could not encode state for %s: %v", path, err)
		return
	}
	data = append(data, '\n')
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		log.Printf("user state: could not create dir %s: %v", dir, err)
		return
	}
	tmp, err := os.CreateTemp(dir, ".userdata-*.tmp")
	if err != nil {
		log.Printf("user state: could not create temp file in %s: %v", dir, err)
		return
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName) // no-op after a successful rename
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		log.Printf("user state: could not write %s: %v", tmpName, err)
		return
	}
	if err := tmp.Close(); err != nil {
		log.Printf("user state: could not write %s: %v", tmpName, err)
		return
	}
	if err := os.Rename(tmpName, path); err != nil {
		log.Printf("user state: could not save %s: %v", path, err)
		return
	}
	s.userStateMu.Lock()
	if s.userStateGen == gen {
		s.userStateDirty = false
	}
	s.userStateMu.Unlock()
}
