package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"gofin/internal/auth"
)

// Phase 2aj: the thumbs. The web item page's up/down
// icons write the one Likes fact through Jellyfin's
// UpdateUserItemData route (POST
// /Users/{userId}/Items/{itemId}/UserData), and every
// user-scoped read carries it back — "for my own
// records" (the spec's words), in the same in-memory
// store as watched state and resume points.

func postUserData(t *testing.T, srv *Server, userID, itemID, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest("POST", "/Users/"+userID+"/Items/"+itemID+"/UserData", strings.NewReader(body))
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	return rec
}

func getUserItemLikes(t *testing.T, srv *Server, userID, itemID string) (present bool, value bool) {
	t.Helper()
	req := httptest.NewRequest("GET", "/Users/"+userID+"/Items/"+itemID, nil)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET user item status = %d", rec.Code)
	}
	var dto struct {
		UserData struct {
			Likes *bool `json:"Likes"`
		} `json:"UserData"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &dto); err != nil {
		t.Fatal(err)
	}
	if dto.UserData.Likes == nil {
		return false, false
	}
	return true, *dto.UserData.Likes
}

func TestUserDataLikesRoundTrip(t *testing.T) {
	store, _, movieID := authTestStore(t)
	srv := New(store, testConfigStore(t), "test")
	userID := auth.UserID("testuser")

	if present, _ := getUserItemLikes(t, srv, userID, movieID); present {
		t.Fatal("Likes present before any thumbs were given")
	}
	// Thumbs up: the answer carries it, and so does the
	// next read.
	rec := postUserData(t, srv, userID, movieID, `{"Likes":true}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST UserData status = %d, body %s", rec.Code, rec.Body.String())
	}
	var dto userDataDTO
	if err := json.Unmarshal(rec.Body.Bytes(), &dto); err != nil {
		t.Fatal(err)
	}
	if dto.Likes == nil || !*dto.Likes {
		t.Errorf("answer Likes = %v, want true", dto.Likes)
	}
	if present, v := getUserItemLikes(t, srv, userID, movieID); !present || !v {
		t.Errorf("read Likes = (%v, %v), want (true, true)", present, v)
	}
	// A post without the Likes key leaves the record
	// alone — the route honours Likes only.
	if rec := postUserData(t, srv, userID, movieID, `{"Played":true}`); rec.Code != http.StatusOK {
		t.Fatalf("POST without Likes status = %d", rec.Code)
	}
	if present, v := getUserItemLikes(t, srv, userID, movieID); !present || !v {
		t.Errorf("Likes after keyless post = (%v, %v), want still (true, true)", present, v)
	}
	// Thumbs down replaces up; an explicit null clears.
	if rec := postUserData(t, srv, userID, movieID, `{"Likes":false}`); rec.Code != http.StatusOK {
		t.Fatalf("POST down status = %d", rec.Code)
	}
	if present, v := getUserItemLikes(t, srv, userID, movieID); !present || v {
		t.Errorf("read Likes = (%v, %v), want (true, false)", present, v)
	}
	if rec := postUserData(t, srv, userID, movieID, `{"Likes":null}`); rec.Code != http.StatusOK {
		t.Fatalf("POST null status = %d", rec.Code)
	}
	if present, _ := getUserItemLikes(t, srv, userID, movieID); present {
		t.Error("Likes still present after an explicit null cleared it")
	}
}

func TestUserDataRouteGuards(t *testing.T) {
	store, _, movieID := authTestStore(t)
	srv := New(store, testConfigStore(t), "test")
	userID := auth.UserID("testuser")

	// An unknown user is a 404, an unknown item is a 404,
	// and a carried-but-dead token is a 401 — the same
	// scope rules as every other user route (Phase 2d).
	if rec := postUserData(t, srv, "00000000-0000-0000-0000-000000000000", movieID, `{"Likes":true}`); rec.Code != http.StatusNotFound {
		t.Errorf("unknown user status = %d, want 404", rec.Code)
	}
	if rec := postUserData(t, srv, userID, "no-such-item", `{"Likes":true}`); rec.Code != http.StatusNotFound {
		t.Errorf("unknown item status = %d, want 404", rec.Code)
	}
	req := httptest.NewRequest("POST", "/Users/"+userID+"/Items/"+movieID+"/UserData", strings.NewReader(`{"Likes":true}`))
	req.Header.Set("X-Emby-Token", "dead-token")
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("dead token status = %d, want 401", rec.Code)
	}
}

// WO 036: the PlayedItems routes are the web faces'
// checkmark — a declaration of finished, not a
// completion. Marking keeps the record's resume
// point standing (the played flag alone takes the
// title off the resume lists), and un-marking
// restores the title to those lists at the very
// point it left off. A stop at the credits is the
// other road (TestStoppedAtCreditsMarksPlayed): it
// settles the point, as a completion should.
func TestPlayedItemsKeepsResumePoint(t *testing.T) {
	store, _, movieID := authTestStore(t)
	srv := New(store, testConfigStore(t), "test")
	uid := auth.UserID("testuser")
	half := testRuntimeTicks / 2

	post := func(path, body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, httptest.NewRequest("POST", path, strings.NewReader(body)))
		return rec
	}
	// Half-watch the film: the progress report stands
	// its resume point.
	if rec := post("/Sessions/Playing", `{"ItemId":"`+movieID+`","PlaySessionId":"ps-fin"}`); rec.Code != http.StatusNoContent {
		t.Fatalf("playing report status = %d", rec.Code)
	}
	if rec := post("/Sessions/Playing/Progress", `{"ItemId":"`+movieID+`","PlaySessionId":"ps-fin","PositionTicks":`+itoa(half)+`}`); rec.Code != http.StatusNoContent {
		t.Fatalf("progress report status = %d", rec.Code)
	}

	type dto struct {
		Played                bool  `json:"Played"`
		PlaybackPositionTicks int64 `json:"PlaybackPositionTicks"`
		PlayCount             int   `json:"PlayCount"`
	}
	played := func(method string) dto {
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, httptest.NewRequest(method, "/Users/"+uid+"/PlayedItems/"+movieID, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s PlayedItems status = %d", method, rec.Code)
		}
		var d dto
		if err := json.Unmarshal(rec.Body.Bytes(), &d); err != nil {
			t.Fatal(err)
		}
		return d
	}
	resumeHas := func() bool {
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, httptest.NewRequest("GET", "/Users/"+uid+"/Items/Resume", nil))
		return strings.Contains(rec.Body.String(), movieID)
	}

	// Mark finished: the flag stands, the play
	// counts — and the resume point is untouched.
	d := played(http.MethodPost)
	if !d.Played || d.PlayCount != 1 {
		t.Errorf("mark watched answer = %+v, want played with one play", d)
	}
	if d.PlaybackPositionTicks != half {
		t.Errorf("mark watched moved the resume point: got %d, want %d", d.PlaybackPositionTicks, half)
	}
	// Played takes the title off the resume lists
	// even though its point stands.
	if resumeHas() {
		t.Error("a played item with a standing point still sits in the resume list")
	}

	// Un-mark: the title returns to the resume lists
	// at the point it left off.
	d = played(http.MethodDelete)
	if d.Played {
		t.Error("mark unwatched left the item played")
	}
	if d.PlaybackPositionTicks != half {
		t.Errorf("mark unwatched moved the resume point: got %d, want %d", d.PlaybackPositionTicks, half)
	}
	if !resumeHas() {
		t.Error("an un-marked item did not return to the resume list")
	}
}
