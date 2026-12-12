package webui

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// TestPagesAreNoCache pins Phase 2bs: every
// rendered page (home, library, item, settings)
// answers Cache-Control: no-cache, so a browser
// revalidates instead of re-rendering a page it
// fetched under an older build. The pages carry
// the whole UI inline; a stale one hides fixes.
func TestPagesAreNoCache(t *testing.T) {
	store, _, _, _ := tvFixtureStore(t)
	cfg := testConfig(t)

	check := func(name string, rec *httptest.ResponseRecorder) {
		t.Helper()
		if cc := rec.Header().Get("Cache-Control"); cc != "no-cache" {
			t.Errorf("%s page Cache-Control = %q, want %q", name, cc, "no-cache")
		}
	}

	home := httptest.NewRecorder()
	HomeHandler(store, cfg)(home, httptest.NewRequest(http.MethodGet, "/", nil))
	check("home", home)

	lib := httptest.NewRecorder()
	libReq := httptest.NewRequest(http.MethodGet, "/web/library/x", nil)
	libReq.SetPathValue("libraryId", "lib-movies")
	LibraryHandler(store, cfg)(lib, libReq)
	check("library", lib)

	cast, movieID := castStore(t, 3)
	item := httptest.NewRecorder()
	itemReq := httptest.NewRequest(http.MethodGet, "/web/item/"+movieID, nil)
	itemReq.SetPathValue("itemId", movieID)
	ItemHandlerWithUserData(cast, cfg, nil)(item, itemReq)
	check("item", item)

	settings := httptest.NewRecorder()
	SettingsPageHandlerWithStore(store, cfg)(settings, httptest.NewRequest(http.MethodGet, "/web/settings", nil))
	check("settings", settings)
}
