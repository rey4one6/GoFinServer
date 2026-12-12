package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"gofin/internal/catalog"
	"gofin/internal/model"
)

// Phase 2be contract tests: the three routes Seerr's
// Jellyfin sync polls, in Jellyfin's own shapes, behind
// GoFin's token auth. The shapes are ported from the
// reference clone (SystemInfo, VirtualFolderInfo,
// MediaUpdateInfoDto); the fixture mirrors the house's
// five libraries.

// seerrTestStore builds the five house libraries by
// hand, with the Ids the scanner derives for their
// paths (NewItemID over CollectionFolder + path).
func seerrTestStore(t *testing.T) *catalog.Store {
	t.Helper()
	defs := []struct{ name, typ, path string }{
		{"Movies", model.CollectionMovies, "/mnt/movies"},
		{"Shows", model.CollectionTVShows, "/mnt/tv"},
		{"Anime", model.CollectionTVShows, "/mnt/anime/tv"},
		{"Anime Movies", model.CollectionMovies, "/mnt/anime/movies"},
		{"Kids TV", model.CollectionTVShows, "/mnt/kids-tv"},
	}
	libs := make([]*model.Item, len(defs))
	for i, d := range defs {
		libs[i] = &model.Item{
			ID:             model.NewItemID(model.KindCollectionFolder, d.path),
			Name:           d.name,
			Type:           model.KindCollectionFolder,
			CollectionType: d.typ,
			Path:           d.path,
			IsFolder:       true,
		}
	}
	store := catalog.New("")
	if err := store.Replace(libs, nil); err != nil {
		t.Fatal(err)
	}
	return store
}

func seerrGet(t *testing.T, srv *Server, path string, present func(*http.Request)) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest("GET", path, nil)
	if present != nil {
		present(req)
	}
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	return rec
}

func withToken(token string) func(*http.Request) {
	return func(r *http.Request) { r.Header.Set("X-Emby-Token", token) }
}

func decodeBody(t *testing.T, rec *httptest.ResponseRecorder, v any) {
	t.Helper()
	if err := json.Unmarshal(rec.Body.Bytes(), v); err != nil {
		t.Fatalf("body does not parse: %v\nbody: %s", err, rec.Body.String())
	}
}

// TestSystemInfoFullShape pins GET /System/Info: the
// authenticated full sibling of /System/Info/Public —
// same identity fields (Id, compat Version, GoFin's
// own build beside them), plus the SystemInfo-only
// fields at Jellyfin's defaults or GoFin's true values.
func TestSystemInfoFullShape(t *testing.T) {
	srv := New(seerrTestStore(t), testConfigStore(t), "test")
	token := signIn(t, srv, "testuser", "")

	rec := seerrGet(t, srv, "/System/Info", withToken(token))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /System/Info status = %d, body %s", rec.Code, rec.Body.String())
	}
	var info map[string]any
	decodeBody(t, rec, &info)

	// The identity must be the same one the public
	// sibling reports — Seerr stores the server Id from
	// here and compares it on every later connect.
	pub := seerrGet(t, srv, "/System/Info/Public", nil)
	var pubInfo map[string]any
	decodeBody(t, pub, &pubInfo)
	if info["Id"] != pubInfo["Id"] || info["Id"] != srv.serverID {
		t.Errorf("Id = %v, want the server Id %v (public: %v)", info["Id"], srv.serverID, pubInfo["Id"])
	}
	if info["Version"] != jellyfinCompatVersion {
		t.Errorf("Version = %v, want %v (what /System/Info/Public reports)", info["Version"], jellyfinCompatVersion)
	}
	if info["_GoFinVersion"] != "test" {
		t.Errorf("_GoFinVersion = %v, want the build version", info["_GoFinVersion"])
	}
	if info["ServerName"] != "GoFin" {
		t.Errorf("ServerName = %v, want GoFin", info["ServerName"])
	}
	if info["LocalAddress"] != "http://example.com" {
		t.Errorf("LocalAddress = %v, want the request's address", info["LocalAddress"])
	}
	if info["StartupWizardCompleted"] != true {
		t.Errorf("StartupWizardCompleted = %v, want true", info["StartupWizardCompleted"])
	}

	// The full-only fields, at Jellyfin's defaults or
	// GoFin's truthful values.
	for _, key := range []string{
		"OperatingSystemDisplayName", "PackageName", "HasPendingRestart",
		"IsShuttingDown", "SupportsLibraryMonitor", "WebSocketPortNumber",
		"CompletedInstallations", "CanSelfRestart", "CanLaunchWebBrowser",
		"ProgramDataPath", "WebPath", "ItemsByNamePath", "CachePath",
		"LogPath", "InternalMetadataPath", "TranscodingTempPath",
		"CastReceiverApplications", "HasUpdateAvailable", "EncoderLocation",
		"SystemArchitecture",
	} {
		if _, ok := info[key]; !ok {
			t.Errorf("SystemInfo is missing Jellyfin's %q field", key)
		}
	}
	if info["HasPendingRestart"] != false || info["IsShuttingDown"] != false || info["HasUpdateAvailable"] != false {
		t.Errorf("restart/shutdown/update flags = %v/%v/%v, want false/false/false",
			info["HasPendingRestart"], info["IsShuttingDown"], info["HasUpdateAvailable"])
	}
	if info["SupportsLibraryMonitor"] != false {
		t.Errorf("SupportsLibraryMonitor = %v, want false (GoFin has no realtime monitor)", info["SupportsLibraryMonitor"])
	}
	if info["CanSelfRestart"] != true || info["CanLaunchWebBrowser"] != false {
		t.Errorf("CanSelfRestart/CanLaunchWebBrowser = %v/%v, want Jellyfin's defaults true/false",
			info["CanSelfRestart"], info["CanLaunchWebBrowser"])
	}
	if info["EncoderLocation"] != "System" || info["SystemArchitecture"] != "X64" {
		t.Errorf("EncoderLocation/SystemArchitecture = %v/%v, want Jellyfin's defaults System/X64",
			info["EncoderLocation"], info["SystemArchitecture"])
	}
	if arr, ok := info["CompletedInstallations"].([]any); !ok || len(arr) != 0 {
		t.Errorf("CompletedInstallations = %v, want an empty array", info["CompletedInstallations"])
	}
	if arr, ok := info["CastReceiverApplications"].([]any); !ok || len(arr) != 0 {
		t.Errorf("CastReceiverApplications = %v, want an empty array", info["CastReceiverApplications"])
	}
}

// TestSeerrRoutesRequireToken pins the auth behaviour
// of all three Phase 2be routes: no token and a dead
// token get GoFin's standard 401; a live token passes
// in each of the presentations Jellyfin accepts —
// X-Emby-Token, the MediaBrowser authorization header
// Seerr actually sends, and the api_key parameter.
func TestSeerrRoutesRequireToken(t *testing.T) {
	srv := New(seerrTestStore(t), testConfigStore(t), "test")
	token := signIn(t, srv, "testuser", "")

	routes := []string{"/System/Info", "/Library/VirtualFolders", "/Library/Media/Updated"}
	for _, route := range routes {
		if rec := seerrGet(t, srv, route, nil); rec.Code != http.StatusUnauthorized {
			t.Errorf("GET %s without a token = %d, want 401", route, rec.Code)
		}
		if rec := seerrGet(t, srv, route, withToken("deadbeef")); rec.Code != http.StatusUnauthorized {
			t.Errorf("GET %s with a dead token = %d, want 401", route, rec.Code)
		}
		if rec := seerrGet(t, srv, route, withToken(token)); rec.Code != http.StatusOK {
			t.Errorf("GET %s with X-Emby-Token = %d, want 200", route, rec.Code)
		}
		emby := func(r *http.Request) {
			r.Header.Set("X-Emby-Authorization",
				`MediaBrowser Client="Jellyseerr", Device="Seerr", DeviceId="seerr-test", Version="3.0.0", Token="`+token+`"`)
		}
		if rec := seerrGet(t, srv, route, emby); rec.Code != http.StatusOK {
			t.Errorf("GET %s with the MediaBrowser header = %d, want 200", route, rec.Code)
		}
		if rec := seerrGet(t, srv, route+"?api_key="+token, nil); rec.Code != http.StatusOK {
			t.Errorf("GET %s with api_key = %d, want 200", route, rec.Code)
		}
		if rec := seerrGet(t, srv, route+"?api_key=deadbeef", nil); rec.Code != http.StatusUnauthorized {
			t.Errorf("GET %s with a dead api_key = %d, want 401", route, rec.Code)
		}
	}
}

// TestVirtualFoldersMatchesLibraries pins GET
// /Library/VirtualFolders: five libraries in, five
// VirtualFolderInfo out, each carrying the library's
// name, its Jellyfin collection type, its path as the
// single location, and — the field the sync keys on —
// the same ItemId /UserViews serves for that library.
func TestVirtualFoldersMatchesLibraries(t *testing.T) {
	store := seerrTestStore(t)
	srv := New(store, testConfigStore(t), "test")
	token := signIn(t, srv, "testuser", "")

	rec := seerrGet(t, srv, "/Library/VirtualFolders", withToken(token))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /Library/VirtualFolders status = %d, body %s", rec.Code, rec.Body.String())
	}
	var folders []map[string]any
	decodeBody(t, rec, &folders)
	libs := store.Libraries()
	if len(folders) != len(libs) {
		t.Fatalf("VirtualFolders = %d entries, want %d (one per library)", len(folders), len(libs))
	}

	// The ItemIds must be exactly the view Ids
	// /UserViews hands out for the same libraries.
	views := seerrGet(t, srv, "/UserViews", nil)
	var viewRes struct {
		Items []struct {
			ID string `json:"Id"`
		}
	}
	decodeBody(t, views, &viewRes)
	viewIDs := map[string]bool{}
	for _, it := range viewRes.Items {
		viewIDs[it.ID] = true
	}

	byID := map[string]*model.Item{}
	for _, lib := range libs {
		byID[lib.ID] = lib
	}
	for _, f := range folders {
		id, _ := f["ItemId"].(string)
		lib, ok := byID[id]
		if !ok {
			t.Errorf("folder ItemId %q is not a library Id", id)
			continue
		}
		if !viewIDs[id] {
			t.Errorf("folder %q ItemId %q is not among the /UserViews Ids", lib.Name, id)
		}
		if f["Name"] != lib.Name {
			t.Errorf("folder for %q: Name = %v", lib.Name, f["Name"])
		}
		if f["CollectionType"] != lib.CollectionType {
			t.Errorf("folder %q: CollectionType = %v, want %v", lib.Name, f["CollectionType"], lib.CollectionType)
		}
		locs, _ := f["Locations"].([]any)
		if len(locs) != 1 || locs[0] != lib.Path {
			t.Errorf("folder %q: Locations = %v, want [%s]", lib.Name, f["Locations"], lib.Path)
		}
		if f["RefreshStatus"] != "Idle" {
			t.Errorf("folder %q: RefreshStatus = %v, want Idle", lib.Name, f["RefreshStatus"])
		}
		if v, present := f["RefreshProgress"]; !present || v != nil {
			t.Errorf("folder %q: RefreshProgress = %v (present %v), want present and null", lib.Name, v, present)
		}
		if v, present := f["PrimaryImageItemId"]; !present || v != nil {
			t.Errorf("folder %q: PrimaryImageItemId = %v (present %v), want present and null for an imageless library", lib.Name, v, present)
		}
		opts, _ := f["LibraryOptions"].(map[string]any)
		if opts == nil {
			t.Errorf("folder %q: LibraryOptions missing", lib.Name)
			continue
		}
		if opts["Enabled"] != true {
			t.Errorf("folder %q: LibraryOptions.Enabled = %v, want true", lib.Name, opts["Enabled"])
		}
		if opts["SeasonZeroDisplayName"] != "Specials" {
			t.Errorf("folder %q: SeasonZeroDisplayName = %v, want Jellyfin's default Specials", lib.Name, opts["SeasonZeroDisplayName"])
		}
		if opts["AllowEmbeddedSubtitles"] != "AllowAll" {
			t.Errorf("folder %q: AllowEmbeddedSubtitles = %v, want Jellyfin's default AllowAll", lib.Name, opts["AllowEmbeddedSubtitles"])
		}
		infos, _ := opts["PathInfos"].([]any)
		if len(infos) != 1 {
			t.Errorf("folder %q: PathInfos = %v, want the library's one path", lib.Name, opts["PathInfos"])
		} else if first, _ := infos[0].(map[string]any); first["Path"] != lib.Path {
			t.Errorf("folder %q: PathInfos[0].Path = %v, want %s", lib.Name, first["Path"], lib.Path)
		}
	}
}

// TestMediaUpdatedEmptyEnvelope pins GET
// /Library/Media/Updated: Jellyfin's MediaUpdateInfoDto
// envelope with an empty (never null) Updates list —
// GoFin keeps no change-feed, so "nothing new" is the
// faithful answer, and the list must decode as an
// empty slice, not null.
func TestMediaUpdatedEmptyEnvelope(t *testing.T) {
	srv := New(seerrTestStore(t), testConfigStore(t), "test")
	token := signIn(t, srv, "testuser", "")

	rec := seerrGet(t, srv, "/Library/Media/Updated", withToken(token))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /Library/Media/Updated status = %d, body %s", rec.Code, rec.Body.String())
	}
	var dto struct {
		Updates []map[string]any `json:"Updates"`
	}
	decodeBody(t, rec, &dto)
	if dto.Updates == nil {
		t.Fatal("Updates decoded as null, want an empty list")
	}
	if len(dto.Updates) != 0 {
		t.Fatalf("Updates = %v, want empty — GoFin has no change-feed and fabricates none", dto.Updates)
	}
}
