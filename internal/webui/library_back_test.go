package webui

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestMovieBackGoesToLibraryBrowse pins Phase 2ab: a movie's
// parent is its library's root folder, and Back used to link
// to that folder's item page — a poster-card detail page
// titled "Movies" over a Contents list, a dead end. Back now
// targets the library's browse page directly. The actions
// driver's Escape follows the same anchor's href, so the
// keyboard road home is fixed by the same link.
func TestMovieBackGoesToLibraryBrowse(t *testing.T) {
	store, movieID := testStore(t)
	libID := store.Libraries()[0].ID
	body := renderItemPage(t, store, movieID)
	if !strings.Contains(body, `<a href="/web/library/`+libID+`">Back to Movies</a>`) {
		t.Error("movie Back does not target the library browse page")
	}
	if strings.Contains(body, `href="/web/item/`+libID+`"`) {
		t.Error("movie page still links to the library folder's item page")
	}
}

// TestSeriesBackGoesToLibraryBrowse pins the same fix one
// level up the other tree: a series also lives directly in
// a library, so its Back is the browse page too. Since
// Phase 2ai the series page wears the library outlay, so
// its Back is the library page's own backlink — "← Shows"
// — riding the action bar in place of the old actions row;
// the target is unchanged.
func TestSeriesBackGoesToLibraryBrowse(t *testing.T) {
	store, seriesID, _, _ := testShowStore(t)
	libID := store.Libraries()[0].ID
	body := renderItemPage(t, store, seriesID)
	if !strings.Contains(body, `<a href="/web/library/`+libID+`">← Shows</a>`) {
		t.Error("series Back does not target the library browse page")
	}
}

// TestEpisodeBackStillGoesToSeasonPage pins what did not
// change: an episode's parent is its season, not a library,
// so its Back keeps the season's item page — the episode
// list since Phase 2i.
func TestEpisodeBackStillGoesToSeasonPage(t *testing.T) {
	store, _, seasonID, episodeIDs := testShowStore(t)
	body := renderItemPage(t, store, episodeIDs[0])
	if !strings.Contains(body, `<a href="/web/item/`+seasonID+`">Back to Season 1</a>`) {
		t.Error("episode Back no longer targets the season page")
	}
}

// TestLibraryFolderItemURLRedirectsToBrowse pins the other
// half of Phase 2ab: the library root's own item URL no
// longer renders a detail page at all — it redirects to the
// library browse page, which serves the list as before.
func TestLibraryFolderItemURLRedirectsToBrowse(t *testing.T) {
	store, movieID := testStore(t)
	libID := store.Libraries()[0].ID
	req := httptest.NewRequest("GET", "/web/item/"+libID, nil)
	req.SetPathValue("itemId", libID)
	rec := httptest.NewRecorder()
	ItemHandler(store, testConfig(t))(rec, req)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("library folder item status = %d, want %d (redirect)", rec.Code, http.StatusSeeOther)
	}
	if loc := rec.Header().Get("Location"); loc != "/web/library/"+libID {
		t.Fatalf("library folder redirect Location = %q, want /web/library/%s", loc, libID)
	}
	// The redirect's target is the real browse page: the
	// Viewtype 51 list carrying the library's titles.
	lreq := httptest.NewRequest("GET", "/web/library/"+libID, nil)
	lreq.SetPathValue("libraryId", libID)
	lrec := httptest.NewRecorder()
	LibraryHandler(store, testConfig(t))(lrec, lreq)
	if lrec.Code != 200 {
		t.Fatalf("library browse status = %d", lrec.Code)
	}
	if !strings.Contains(lrec.Body.String(), `href="/web/item/`+movieID+`"`) {
		t.Error("library browse page does not list the movie")
	}
}
