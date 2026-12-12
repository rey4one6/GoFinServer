package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"gofin/internal/auth"
	"gofin/internal/catalog"
	"gofin/internal/config"
	"gofin/internal/model"
)

// Phase 2d contract tests: the calls JellyCon (Kodi) makes,
// in the shapes it makes them — the X-Emby-Authorization
// header, the {Username, Pw} body, the token on every call
// after sign-in, the playback reports. The design contract
// is reference/notes/auth-clients.md.

const testRuntimeTicks int64 = 60_000_000_000 // 100 minutes in ticks

// authTestStore builds a one-library, one-movie catalog by
// hand (the movie carries a runtime, which the watched /
// resume thresholds read).
func authTestStore(t *testing.T) (*catalog.Store, string, string) {
	t.Helper()
	libID := model.NewItemID("Library", "auth-test-movies")
	movieID := model.NewItemID("Movie", "auth-test-movie")
	lib := &model.Item{ID: libID, Name: "Movies", Type: model.KindCollectionFolder, IsFolder: true, ChildCount: 1}
	movie := &model.Item{
		ID: movieID, Name: "Auth Test Movie", Type: model.KindMovie, MediaType: "Video",
		ParentID: libID, RunTimeTicks: testRuntimeTicks, ProductionYear: 2024,
		MediaSources: []model.MediaSource{{ID: "src1", Protocol: "File", Path: "/nonexistent/auth-test.mkv", Container: "mkv"}},
	}
	store := catalog.New("")
	if err := store.Replace([]*model.Item{lib}, []*model.Item{movie}); err != nil {
		t.Fatal(err)
	}
	return store, libID, movieID
}

// passwordConfig returns a config store whose one user has
// the given password set (as the Settings page stores it:
// the hash, never the password).
func passwordConfig(t *testing.T, password string) *config.Store {
	t.Helper()
	cfg := testConfigStore(t)
	next := cfg.Get()
	next.UserPasswordHash = auth.HashPassword(password)
	if err := cfg.Update(next); err != nil {
		t.Fatal(err)
	}
	return cfg
}

const jellyConHeader = `MediaBrowser Client="JellyCon", Device="TV", DeviceId="jellycon-test-device", Version="2.0.0"`

func signIn(t *testing.T, srv *Server, username, password string) string {
	t.Helper()
	body := `{"Username":` + jsonString(username) + `,"Pw":` + jsonString(password) + `}`
	req := httptest.NewRequest("POST", "/Users/AuthenticateByName", strings.NewReader(body))
	req.Header.Set("X-Emby-Authorization", jellyConHeader)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("sign-in status = %d, body %s", rec.Code, rec.Body.String())
	}
	var res struct {
		AccessToken string `json:"AccessToken"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatalf("sign-in body does not parse: %v", err)
	}
	if res.AccessToken == "" {
		t.Fatal("sign-in returned no access token")
	}
	return res.AccessToken
}

func jsonString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func TestSystemInfoCarriesCompatVersionAndStableID(t *testing.T) {
	store, _, _ := authTestStore(t)
	cfg := testConfigStore(t)
	srv := New(store, cfg, "0.34.0-phase2d")

	get := func(s *Server) map[string]any {
		rec := httptest.NewRecorder()
		s.ServeHTTP(rec, httptest.NewRequest("GET", "/System/Info/Public", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("info status = %d", rec.Code)
		}
		var info map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &info); err != nil {
			t.Fatal(err)
		}
		return info
	}
	info := get(srv)
	if info["Version"] != "10.11.11" {
		t.Errorf("Version = %v, want the Jellyfin-compatible 10.11.11", info["Version"])
	}
	if info["_GoFinVersion"] != "0.34.0-phase2d" {
		t.Errorf("_GoFinVersion = %v, want GoFin's own build version", info["_GoFinVersion"])
	}
	id, _ := info["Id"].(string)
	if len(id) != 36 {
		t.Fatalf("Id = %q, want a GUID-shaped stable server Id", id)
	}
	// Stable: a second server over the same settings file
	// reports the same Id; a different file, a different Id.
	if again := get(New(store, cfg, "0.34.0-phase2d"))["Id"]; again != id {
		t.Errorf("server Id not stable across restarts: %s vs %s", again, id)
	}
	if other := get(New(store, testConfigStore(t), "0.34.0-phase2d"))["Id"]; other == id {
		t.Error("server Id identical across different installs")
	}
}

func TestAuthenticateByNameJellyConShape(t *testing.T) {
	store, _, _ := authTestStore(t)
	srv := New(store, passwordConfig(t, "test-password"), "test")

	// The happy path, in JellyCon's shape, is signIn(); here
	// the result's fields are pinned.
	body := `{"Username":"testuser","Pw":"test-password"}`
	req := httptest.NewRequest("POST", "/Users/AuthenticateByName", strings.NewReader(body))
	req.Header.Set("X-Emby-Authorization", jellyConHeader)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body %s", rec.Code, rec.Body.String())
	}
	var res struct {
		AccessToken string `json:"AccessToken"`
		ServerID    string `json:"ServerId"`
		User        struct {
			Name string `json:"Name"`
			ID   string `json:"Id"`
		} `json:"User"`
		SessionInfo struct {
			Client   string `json:"Client"`
			DeviceID string `json:"DeviceId"`
			UserID   string `json:"UserId"`
		} `json:"SessionInfo"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if res.AccessToken == "" {
		t.Error("no access token")
	}
	if res.User.Name != "testuser" || res.User.ID != auth.UserID("testuser") {
		t.Errorf("user = %+v, want testuser with the stable Id", res.User)
	}
	if res.SessionInfo.Client != "JellyCon" || res.SessionInfo.DeviceID != "jellycon-test-device" {
		t.Errorf("session info = %+v, want the header's client/device", res.SessionInfo)
	}
	if res.SessionInfo.UserID != res.User.ID {
		t.Error("session user Id differs from the user's")
	}
	infoRec := httptest.NewRecorder()
	srv.ServeHTTP(infoRec, httptest.NewRequest("GET", "/System/Info/Public", nil))
	var info struct {
		ID string `json:"Id"`
	}
	_ = json.Unmarshal(infoRec.Body.Bytes(), &info)
	if res.ServerID != info.ID {
		t.Errorf("sign-in ServerId %s != info Id %s", res.ServerID, info.ID)
	}

	// Wrong password and unknown user are refused; the name
	// match is case-insensitive; a malformed body is a 400.
	for name, attempt := range map[string]string{
		"wrong password": `{"Username":"testuser","Pw":"wrong"}`,
		"unknown user":   `{"Username":"Nobody","Pw":"test-password"}`,
	} {
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, httptest.NewRequest("POST", "/Users/AuthenticateByName", strings.NewReader(attempt)))
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("%s: status = %d, want 401", name, rec.Code)
		}
	}
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest("POST", "/Users/AuthenticateByName", strings.NewReader(`{"Username":"TestUser","Pw":"test-password"}`)))
	if rec.Code != http.StatusOK {
		t.Errorf("case-insensitive name: status = %d, want 200", rec.Code)
	}
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest("POST", "/Users/AuthenticateByName", strings.NewReader(`not json`)))
	if rec.Code != http.StatusBadRequest {
		t.Errorf("malformed body: status = %d, want 400", rec.Code)
	}
}

// TestPasswordlessSignIn: with no password configured the
// account signs in on the name alone, and /Users/Public
// says so.
func TestPasswordlessSignIn(t *testing.T) {
	store, _, _ := authTestStore(t)
	srv := New(store, testConfigStore(t), "test")
	_ = signIn(t, srv, "testuser", "")

	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest("GET", "/Users/Public", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("public status = %d", rec.Code)
	}
	var users []struct {
		Name        string `json:"Name"`
		ID          string `json:"Id"`
		HasPassword bool   `json:"HasPassword"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &users); err != nil {
		t.Fatal(err)
	}
	if len(users) != 1 || users[0].Name != "testuser" || users[0].ID != auth.UserID("testuser") {
		t.Errorf("public users = %+v, want the one user", users)
	}
	if users[0].HasPassword {
		t.Error("passwordless account claims a password")
	}
}

// TestUsersMeRequiresToken: /Users/Me is the client's
// who-am-I; it answers only a valid token, in either
// header form.
func TestUsersMeRequiresToken(t *testing.T) {
	store, _, _ := authTestStore(t)
	srv := New(store, passwordConfig(t, "test-password"), "test")

	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest("GET", "/Users/Me", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("no token: status = %d, want 401", rec.Code)
	}
	req := httptest.NewRequest("GET", "/Users/Me", nil)
	req.Header.Set("X-Emby-Token", "deadbeef")
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("dead token: status = %d, want 401", rec.Code)
	}

	token := signIn(t, srv, "testuser", "test-password")
	for name, set := range map[string]func(*http.Request){
		"X-Emby-Token": func(r *http.Request) { r.Header.Set("X-Emby-Token", token) },
		"header token": func(r *http.Request) {
			r.Header.Set("Authorization", `MediaBrowser Client="JellyCon", Device="TV", DeviceId="d", Version="2", Token="`+token+`"`)
		},
	} {
		req := httptest.NewRequest("GET", "/Users/Me", nil)
		set(req)
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Errorf("%s: status = %d, want 200", name, rec.Code)
		}
		if !strings.Contains(rec.Body.String(), `"Name": "testuser"`) {
			t.Errorf("%s: body does not name the user: %s", name, rec.Body.String())
		}
	}
}

// TestUserScopedBrowsing: Views and Items under the user's
// scope, with UserData riding the items; the scope guards
// (unknown user 404, dead token 401) hold, and no token at
// all still browses — the additive stance.
func TestUserScopedBrowsing(t *testing.T) {
	store, libID, movieID := authTestStore(t)
	srv := New(store, passwordConfig(t, "test-password"), "test")
	token := signIn(t, srv, "testuser", "test-password")
	uid := auth.UserID("testuser")

	authed := func(path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("GET", path, nil)
		req.Header.Set("X-Emby-Token", token)
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		return rec
	}
	if rec := authed("/Users/" + uid + "/Views"); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), libID) {
		t.Errorf("Views: %d %s", rec.Code, rec.Body.String())
	}
	rec := authed("/Users/" + uid + "/Items?ParentId=" + libID)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), movieID) {
		t.Fatalf("Items: %d %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"UserData"`) {
		t.Error("user-scoped items carry no UserData")
	}
	if rec := authed("/Users/" + uid + "/Items/" + movieID); rec.Code != http.StatusOK {
		t.Errorf("user item: %d", rec.Code)
	}

	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest("GET", "/Users/"+model.NewItemID("User", "ghost")+"/Views", nil))
	if rec.Code != http.StatusNotFound {
		t.Errorf("unknown user: %d, want 404", rec.Code)
	}
	req := httptest.NewRequest("GET", "/Users/"+uid+"/Views", nil)
	req.Header.Set("X-Emby-Token", "deadbeef")
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("dead token in scope: %d, want 401", rec.Code)
	}
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest("GET", "/Users/"+uid+"/Views", nil))
	if rec.Code != http.StatusOK {
		t.Errorf("no token in scope: %d, want 200 (additive stance)", rec.Code)
	}
}

// TestPlaybackReportingFlow is the TV evening in miniature:
// sign in, start, pause mid-way (the board sees the pause),
// stop — the session leaves the listing and the resume
// point stands where the stop left it.
func TestPlaybackReportingFlow(t *testing.T) {
	store, _, movieID := authTestStore(t)
	srv := New(store, passwordConfig(t, "test-password"), "test")
	token := signIn(t, srv, "testuser", "test-password")
	uid := auth.UserID("testuser")
	half := testRuntimeTicks / 2

	report := func(path, body string) {
		req := httptest.NewRequest("POST", path, strings.NewReader(body))
		req.Header.Set("X-Emby-Token", token)
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		if rec.Code != http.StatusNoContent {
			t.Fatalf("POST %s: status = %d, want 204", path, rec.Code)
		}
	}
	sessions := func() []map[string]any {
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, httptest.NewRequest("GET", "/Sessions", nil))
		var out []map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}

	report("/Sessions/Playing", `{"ItemId":"`+movieID+`","PlaySessionId":"ps1","MediaSourceId":"src1","PositionTicks":0}`)
	got := sessions()
	if len(got) != 1 {
		t.Fatalf("after Playing: %d sessions, want 1", len(got))
	}
	if got[0]["UserName"] != "testuser" || got[0]["Client"] != "JellyCon" {
		t.Errorf("session identity = %v / %v, want testuser / JellyCon", got[0]["UserName"], got[0]["Client"])
	}
	state, _ := got[0]["PlayState"].(map[string]any)
	if state["IsPaused"] != false {
		t.Errorf("fresh session claims a pause: %v", state)
	}

	report("/Sessions/Playing/Progress", `{"ItemId":"`+movieID+`","PlaySessionId":"ps1","PositionTicks":`+itoa(half)+`,"IsPaused":true}`)
	got = sessions()
	if len(got) != 1 {
		t.Fatalf("after Progress: %d sessions, want 1", len(got))
	}
	state, _ = got[0]["PlayState"].(map[string]any)
	if state["IsPaused"] != true {
		t.Errorf("reported pause not on the board: %v", state)
	}
	if int64(state["PositionTicks"].(float64)) != half {
		t.Errorf("board position = %v, want %d", state["PositionTicks"], half)
	}

	// The resume point followed the progress report.
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/Users/"+uid+"/Items/"+movieID, nil)
	req.Header.Set("X-Emby-Token", token)
	srv.ServeHTTP(rec, req)
	var item struct {
		UserData struct {
			PlaybackPositionTicks int64 `json:"PlaybackPositionTicks"`
			Played                bool  `json:"Played"`
		} `json:"UserData"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &item); err != nil {
		t.Fatal(err)
	}
	if item.UserData.PlaybackPositionTicks != half || item.UserData.Played {
		t.Errorf("user data = %+v, want a %d resume point, unplayed", item.UserData, half)
	}
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest("GET", "/Users/"+uid+"/Items/Resume", nil))
	if !strings.Contains(rec.Body.String(), movieID) {
		t.Error("resume list does not carry the half-watched movie")
	}

	report("/Sessions/Playing/Stopped", `{"ItemId":"`+movieID+`","PlaySessionId":"ps1","PositionTicks":`+itoa(half)+`}`)
	if got := sessions(); len(got) != 0 {
		t.Errorf("after Stopped: %d sessions, want 0", len(got))
	}
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest("GET", "/Users/"+uid+"/Items/Resume", nil))
	if !strings.Contains(rec.Body.String(), movieID) {
		t.Error("a stop at halfway lost the resume point")
	}
}

// TestStoppedAtCreditsMarksPlayed: a stop at 95% settles
// the item as played and clears the resume point.
func TestStoppedAtCreditsMarksPlayed(t *testing.T) {
	store, _, movieID := authTestStore(t)
	srv := New(store, testConfigStore(t), "test")
	uid := auth.UserID("testuser")
	nearly := testRuntimeTicks * 95 / 100

	post := func(path, body string) {
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, httptest.NewRequest("POST", path, strings.NewReader(body)))
		if rec.Code != http.StatusNoContent {
			t.Fatalf("POST %s: %d", path, rec.Code)
		}
	}
	post("/Sessions/Playing", `{"ItemId":"`+movieID+`","PlaySessionId":"ps9"}`)
	post("/Sessions/Playing/Stopped", `{"ItemId":"`+movieID+`","PlaySessionId":"ps9","PositionTicks":`+itoa(nearly)+`}`)

	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest("GET", "/Users/"+uid+"/Items/"+movieID, nil))
	var item struct {
		UserData struct {
			PlaybackPositionTicks int64 `json:"PlaybackPositionTicks"`
			Played                bool  `json:"Played"`
			PlayCount             int   `json:"PlayCount"`
		} `json:"UserData"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &item); err != nil {
		t.Fatal(err)
	}
	if !item.UserData.Played || item.UserData.PlaybackPositionTicks != 0 || item.UserData.PlayCount != 1 {
		t.Errorf("user data = %+v, want played, no resume point, one play", item.UserData)
	}
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest("GET", "/Users/"+uid+"/Items/Resume", nil))
	if strings.Contains(rec.Body.String(), movieID) {
		t.Error("a played item still sits in the resume list")
	}
}

// TestMarkWatchedEndpoints: Kodi's mark watched / unwatched
// round-trip through PlayedItems.
func TestMarkWatchedEndpoints(t *testing.T) {
	store, _, movieID := authTestStore(t)
	srv := New(store, testConfigStore(t), "test")
	uid := auth.UserID("testuser")

	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest("POST", "/Users/"+uid+"/PlayedItems/"+movieID, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("mark watched: %d", rec.Code)
	}
	var ud struct {
		Played    bool `json:"Played"`
		PlayCount int  `json:"PlayCount"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &ud); err != nil {
		t.Fatal(err)
	}
	if !ud.Played || ud.PlayCount != 1 {
		t.Errorf("mark watched answer = %+v", ud)
	}
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest("DELETE", "/Users/"+uid+"/PlayedItems/"+movieID, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("mark unwatched: %d", rec.Code)
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &ud)
	if ud.Played {
		t.Error("mark unwatched left the item played")
	}
}

// TestUnscopedItemsGainUserDataOnlyWithToken: the Phase 1
// routes keep their exact shape for anonymous callers; a
// valid token is what brings UserData.
func TestUnscopedItemsGainUserDataOnlyWithToken(t *testing.T) {
	store, _, movieID := authTestStore(t)
	srv := New(store, passwordConfig(t, "test-password"), "test")

	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest("GET", "/Items/"+movieID, nil))
	if strings.Contains(rec.Body.String(), `"UserData"`) {
		t.Error("anonymous item read grew UserData")
	}
	token := signIn(t, srv, "testuser", "test-password")
	req := httptest.NewRequest("GET", "/Items/"+movieID, nil)
	req.Header.Set("X-Emby-Token", token)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if !strings.Contains(rec.Body.String(), `"UserData"`) {
		t.Error("token-bearing item read has no UserData")
	}
}

// TestMalformedReportStill204: a report that does not parse
// is answered 204 and records nothing — the soft-failure
// stance for client telemetry.
func TestMalformedReportStill204(t *testing.T) {
	store, _, _ := authTestStore(t)
	srv := New(store, testConfigStore(t), "test")
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest("POST", "/Sessions/Playing", strings.NewReader(`{oops`)))
	if rec.Code != http.StatusNoContent {
		t.Errorf("malformed report: %d, want 204", rec.Code)
	}
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest("GET", "/Sessions", nil))
	if strings.TrimSpace(rec.Body.String()) != "[]" {
		t.Errorf("malformed report recorded a session: %s", rec.Body.String())
	}
}

func itoa(v int64) string {
	return strconv.FormatInt(v, 10)
}
