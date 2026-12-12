package webui

import (
	"net/http/httptest"
	"strings"
	"testing"
)

// WO 016 — Settings in one place on the desktop/TV
// face, as WO 012 settled it on the phone: the
// little Settings link in the header's top right
// corner is deleted from every page of the face,
// and the home page's own Settings row is the one
// road in. (The empty-state sentence on a
// library-less home page still names the Settings
// page in its copy — that is a sentence, not a
// standing link, and it only renders when there
// are no libraries at all.)
func TestDesktopSettingsLivesOnHomeOnly(t *testing.T) {
	store, moviesID, _, _ := tvFixtureStore(t)
	cfg := testConfig(t)

	// Home: exactly one /web/settings link — the
	// home page's own row.
	{
		req := httptest.NewRequest("GET", "/", nil)
		rec := httptest.NewRecorder()
		HomeHandler(store, cfg)(rec, req)
		if rec.Code != 200 {
			t.Fatalf("home status = %d", rec.Code)
		}
		body := rec.Body.String()
		if n := strings.Count(body, `href="/web/settings"`); n != 1 {
			t.Errorf("home carries %d links to /web/settings, want exactly 1 (its own row)", n)
		}
		if !strings.Contains(body, `<a class="home-row" href="/web/settings"`) {
			t.Errorf("home page lost its own Settings row")
		}
	}

	// Library: no road to Settings at all.
	{
		req := httptest.NewRequest("GET", "/web/library/"+moviesID, nil)
		req.SetPathValue("libraryId", moviesID)
		rec := httptest.NewRecorder()
		LibraryHandler(store, cfg)(rec, req)
		if rec.Code != 200 {
			t.Fatalf("library status = %d", rec.Code)
		}
		if n := strings.Count(rec.Body.String(), `href="/web/settings"`); n != 0 {
			t.Errorf("library page carries %d links to /web/settings, want 0", n)
		}
	}

	// Item: no road to Settings at all.
	{
		rich, movieID := richMovieStore(t)
		itemBody := renderItemPage(t, rich, movieID)
		if n := strings.Count(itemBody, `href="/web/settings"`); n != 0 {
			t.Errorf("item page carries %d links to /web/settings, want 0", n)
		}
	}

	// Settings page itself: its header no longer
	// links to itself (the forms' actions are not
	// links and do not count).
	{
		body := servePlain(t, SettingsPageHandler(cfg), httptest.NewRequest("GET", "/web/settings", nil))
		if n := strings.Count(body, `href="/web/settings"`); n != 0 {
			t.Errorf("settings page carries %d links to /web/settings, want 0", n)
		}
	}
}
