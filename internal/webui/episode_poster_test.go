package webui

import (
	"net/http/httptest"
	"strings"
	"testing"

	"gofin/internal/catalog"
	"gofin/internal/model"
)

// artShowStore builds the test show and dresses it in
// artwork: the first episode always carries its own still
// (so a test can prove the still is NOT what renders), and
// the season / series get a poster when the flags say so.
func artShowStore(t *testing.T, seasonArt, seriesArt bool) (*catalog.Store, string, string, string) {
	t.Helper()
	store, seriesID, seasonID, episodeIDs := testShowStore(t)
	give := func(id string) {
		it, ok := store.Get(id)
		if !ok {
			t.Fatalf("item %s missing from store", id)
		}
		it.SetImages([]model.ImageRef{{Type: model.ImagePrimary, Index: 0, Tag: "t" + id[:4], Path: "/art/" + id + ".jpg"}})
	}
	give(episodeIDs[0]) // the episode's own still
	if seasonArt {
		give(seasonID)
	}
	if seriesArt {
		give(seriesID)
	}
	ep, _ := store.Get(episodeIDs[0])
	if !ep.HasImage(model.ImagePrimary) {
		t.Fatal("episode lost its own still — the not-used assertions would be hollow")
	}
	return store, seriesID, seasonID, episodeIDs[0]
}

// posterURL is the rendered form of posterurl for an
// item (WO 051: the standard poster rendition params,
// with the & html/template escapes into the attribute).
func posterURL(id string) string {
	return "/Items/" + id + "/Images/Primary?maxWidth=500&amp;maxHeight=750"
}

// TestEpisodePosterIsSeasonArt pins Phase 2ad: an episode's
// poster is its season's cover art — on the episode's own
// page, in the season page's episode rows, and in search
// results — never the episode's own still.
func TestEpisodePosterIsSeasonArt(t *testing.T) {
	store, _, seasonID, epID := artShowStore(t, true, true)

	body := renderItemPage(t, store, epID)
	if !strings.Contains(body, `<img src="`+posterURL(seasonID)+`"`) {
		t.Error("episode page poster is not the season's art")
	}
	if strings.Contains(body, posterURL(epID)) {
		t.Error("episode page still references the episode's own still")
	}

	seasonPage := renderItemPage(t, store, seasonID)
	if !strings.Contains(seasonPage, `data-poster="`+posterURL(seasonID)+`"`) {
		t.Error("season page episode rows do not carry the season's art")
	}

	req := httptest.NewRequest("GET", "/?q=Test", nil)
	rec := httptest.NewRecorder()
	HomeHandler(store, testConfig(t))(rec, req)
	if rec.Code != 200 {
		t.Fatalf("home search status = %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), `data-poster="`+posterURL(seasonID)+`"`) {
		t.Error("search results do not show the episode with the season's art")
	}
	if strings.Contains(rec.Body.String(), `data-poster="`+posterURL(epID)+`"`) {
		t.Error("search results still show the episode's own still")
	}
}

// TestEpisodePosterFallsBackToSeriesArt pins the chain's
// second link: a season with no art of its own borrows the
// series poster for its episodes.
func TestEpisodePosterFallsBackToSeriesArt(t *testing.T) {
	store, seriesID, _, epID := artShowStore(t, false, true)
	body := renderItemPage(t, store, epID)
	if !strings.Contains(body, `<img src="`+posterURL(seriesID)+`"`) {
		t.Error("episode page poster is not the series' art")
	}
	if strings.Contains(body, posterURL(epID)) {
		t.Error("episode page still references the episode's own still")
	}
}

// TestEpisodePosterDefaultWhenFamilyHasNoArt pins the
// chain's end since Phase 2cp: season and series both
// bare means the family's own slot is asked — the
// season's Primary URL, whose serve is the server's
// default poster — and the episode's own still is
// still NOT the fallback.
func TestEpisodePosterDefaultWhenFamilyHasNoArt(t *testing.T) {
	store, _, seasonID, epID := artShowStore(t, false, false)
	body := renderItemPage(t, store, epID)
	if strings.Contains(body, posterURL(epID)) {
		t.Error("episode page fell back to the episode's own still")
	}
	if !strings.Contains(body, `<img src="`+posterURL(seasonID)+`"`) {
		t.Error("episode page does not ask the season's slot (the default poster's serve)")
	}
}

// TestSeriesAndSeasonKeepOwnArt pins what did not change:
// the art chain still lands on the pages — and, since
// Phase 2ai made the series page a library wheel, where
// it lands there: the pane wears the focused season's
// art, so the season's own poster rides its row's
// data-poster, and a bare season falls back to the
// series' own art, as the chain always has. The season
// page's own header thumb is still the season's art.
func TestSeriesAndSeasonKeepOwnArt(t *testing.T) {
	store, seriesID, seasonID, _ := artShowStore(t, true, true)
	if body := renderItemPage(t, store, seriesID); !strings.Contains(body, `data-poster="`+posterURL(seasonID)+`"`) {
		t.Error("series page seasons do not carry the season's own art")
	}
	bare, bareSeriesID, _, _ := artShowStore(t, false, true)
	if body := renderItemPage(t, bare, bareSeriesID); !strings.Contains(body, `data-poster="`+posterURL(bareSeriesID)+`"`) {
		t.Error("series page seasons do not fall back to the series' own art")
	}
	if body := renderItemPage(t, store, seasonID); !strings.Contains(body, `<img src="`+posterURL(seasonID)+`"`) {
		t.Error("season page thumb is not the season's own art")
	}
}
