package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gofin/internal/auth"
	"gofin/internal/catalog"
	"gofin/internal/model"
)

// Phase 2am: the user-state file. Watched flags, resume
// points, likes and sign-in tokens survive a restart;
// a missing file is a first run and a corrupt one is
// moved aside, never fatal. These tests drive the real
// API shapes (the same calls the 2d/2aj tests make) and
// then build a second Server over the same file — the
// restart — and read the facts back through the API.

// userStateTestStore builds a one-library, two-movie
// catalog: one movie to leave mid-way (resume + likes),
// one to finish (played).
func userStateTestStore(t *testing.T) (*catalog.Store, string, string) {
	t.Helper()
	libID := model.NewItemID("Library", "userstate-movies")
	movieAID := model.NewItemID("Movie", "userstate-movie-a")
	movieBID := model.NewItemID("Movie", "userstate-movie-b")
	lib := &model.Item{ID: libID, Name: "Movies", Type: model.KindCollectionFolder, IsFolder: true, ChildCount: 2}
	mk := func(id, name string) *model.Item {
		return &model.Item{
			ID: id, Name: name, Type: model.KindMovie, MediaType: "Video",
			ParentID: libID, RunTimeTicks: testRuntimeTicks, ProductionYear: 2024,
			MediaSources: []model.MediaSource{{ID: "src1", Protocol: "File", Path: "/nonexistent/" + id + ".mkv", Container: "mkv"}},
		}
	}
	store := catalog.New("")
	if err := store.Replace([]*model.Item{lib}, []*model.Item{mk(movieAID, "Resumed Movie"), mk(movieBID, "Finished Movie")}); err != nil {
		t.Fatal(err)
	}
	return store, movieAID, movieBID
}

// newUserStateServer builds a Server wired to a state
// file under a fresh temp dir and loads it, as main does.
func newUserStateServer(t *testing.T, store *catalog.Store, statePath string) *Server {
	t.Helper()
	srv := New(store, testConfigStore(t), "test")
	srv.UserStateFile = statePath
	srv.LoadUserState()
	return srv
}

func getUserItemData(t *testing.T, srv *Server, userID, itemID string) userDataDTO {
	t.Helper()
	req := httptest.NewRequest("GET", "/Users/"+userID+"/Items/"+itemID, nil)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET user item status = %d, body %s", rec.Code, rec.Body.String())
	}
	var dto struct {
		UserData userDataDTO `json:"UserData"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &dto); err != nil {
		t.Fatal(err)
	}
	return dto.UserData
}

func TestUserStateSurvivesRestart(t *testing.T) {
	store, movieA, movieB := userStateTestStore(t)
	statePath := filepath.Join(t.TempDir(), "userdata.json")
	userID := auth.UserID("testuser")
	const resumeTicks = 42_000_000_000 // 70 of 100 minutes

	// First run: sign in, leave movie A mid-way with a
	// thumbs up, finish movie B.
	srv := newUserStateServer(t, store, statePath)
	token := signIn(t, srv, "testuser", "")

	req := httptest.NewRequest("POST", "/Sessions/Playing/Progress",
		strings.NewReader(`{"ItemId":"`+movieA+`","PositionTicks":42000000000}`))
	req.Header.Set("X-Emby-Token", token)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("progress report status = %d", rec.Code)
	}
	if rec := postUserData(t, srv, userID, movieA, `{"Likes":true}`); rec.Code != http.StatusOK {
		t.Fatalf("likes status = %d", rec.Code)
	}
	req = httptest.NewRequest("POST", "/Users/"+userID+"/PlayedItems/"+movieB, nil)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("mark played status = %d, body %s", rec.Code, rec.Body.String())
	}
	srv.FlushUserState()

	// The file itself: one document, versioned, carrying
	// both item records and the minted token.
	raw, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatalf("state file not written: %v", err)
	}
	var doc userStateDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("state file does not parse: %v", err)
	}
	if doc.Version != userStateFileVersion || doc.UserName != "testuser" {
		t.Errorf("doc header = v%d for %q, want v%d for testuser", doc.Version, doc.UserName, userStateFileVersion)
	}
	if len(doc.Items) != 2 {
		t.Errorf("doc carries %d item records, want 2", len(doc.Items))
	}
	if len(doc.Tokens) != 1 || doc.Tokens[0].Token != token {
		t.Errorf("doc carries %d tokens, want the one minted token", len(doc.Tokens))
	}

	// Restart: a fresh Server over the same file.
	srv2 := newUserStateServer(t, store, statePath)

	// The token still signs its bearer in.
	req = httptest.NewRequest("GET", "/Users/Me", nil)
	req.Header.Set("X-Emby-Token", token)
	rec = httptest.NewRecorder()
	srv2.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Errorf("Users/Me with pre-restart token status = %d, want 200", rec.Code)
	}

	// Movie A: resume point and thumbs intact.
	dataA := getUserItemData(t, srv2, userID, movieA)
	if dataA.PlaybackPositionTicks != resumeTicks {
		t.Errorf("movie A resume = %d ticks, want %d", dataA.PlaybackPositionTicks, resumeTicks)
	}
	if dataA.Likes == nil || !*dataA.Likes {
		t.Errorf("movie A Likes = %v, want true", dataA.Likes)
	}
	if dataA.Played {
		t.Error("movie A marked played; it was only left mid-way")
	}

	// Movie A is on Continue Watching; movie B is played.
	req = httptest.NewRequest("GET", "/Users/"+userID+"/Items/Resume", nil)
	rec = httptest.NewRecorder()
	srv2.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("resume list status = %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), movieA) || strings.Contains(rec.Body.String(), movieB) {
		t.Errorf("resume list after restart = %s, want only movie A", rec.Body.String())
	}
	dataB := getUserItemData(t, srv2, userID, movieB)
	if !dataB.Played || dataB.PlayCount != 1 {
		t.Errorf("movie B = played %v, count %d; want played, 1", dataB.Played, dataB.PlayCount)
	}
}

// The debounced save lands on its own: no Flush call, the
// timer writes the file.
func TestUserStateDebouncedSaveLands(t *testing.T) {
	store, movieA, _ := userStateTestStore(t)
	statePath := filepath.Join(t.TempDir(), "userdata.json")
	srv := newUserStateServer(t, store, statePath)

	srv.markPlayed(movieA)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(statePath); err == nil {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("debounced save never wrote the state file")
}

// A corrupt state file is moved aside and the server
// starts clean — never down.
func TestUserStateCorruptFileStartsClean(t *testing.T) {
	store, movieA, _ := userStateTestStore(t)
	dir := t.TempDir()
	statePath := filepath.Join(dir, "userdata.json")
	if err := os.WriteFile(statePath, []byte("{not json at all"), 0o644); err != nil {
		t.Fatal(err)
	}
	srv := newUserStateServer(t, store, statePath)

	// The corrupt file was kept, aside.
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	aside := 0
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "userdata.json.corrupt-") {
			aside++
		}
		if e.Name() == "userdata.json" {
			t.Error("corrupt file still at the state path")
		}
	}
	if aside != 1 {
		t.Errorf("found %d moved-aside corrupt files, want 1", aside)
	}

	// Clean start: sign-in works, no facts, and the next
	// save writes a fresh valid file at the path.
	token := signIn(t, srv, "testuser", "")
	if token == "" {
		t.Fatal("sign-in after corrupt state returned no token")
	}
	if got := srv.userDataFor(movieA); got.Played || got.PlaybackPositionTicks != 0 {
		t.Errorf("user data after corrupt start = %+v, want zero", got)
	}
	srv.FlushUserState()
	raw, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatalf("fresh state file not written: %v", err)
	}
	var doc userStateDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Errorf("fresh state file does not parse: %v", err)
	}
}

// No state file wired: the Phase 2d memory-only posture,
// and the persistence calls are safe no-ops.
func TestUserStateUnwiredIsMemoryOnly(t *testing.T) {
	store, movieA, _ := userStateTestStore(t)
	srv := New(store, testConfigStore(t), "test")
	srv.LoadUserState() // no path: must not panic or fail
	srv.markPlayed(movieA)
	srv.FlushUserState() // no path: no-op
	if got := srv.userDataFor(movieA); !got.Played {
		t.Error("in-memory mark played lost without a state file")
	}
}
