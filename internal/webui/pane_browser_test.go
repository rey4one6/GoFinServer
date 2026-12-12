package webui

import (
	"strings"
	"testing"
)

// TestSeriesPageRendersPaneLevels pins the series page's
// composition. The picture, from viewing
// OSMC: "the poster picture always stays in the same left
// pane. so you enter the shows. then lanterns (with the
// seasons on the upper right pain as a list) then you enter
// and the episodes replace the seasons. just like a document
// window but prettier." Then the refinements that govern
// Phase 2ai: the seasons level is "another 'library' wheel
// — the same outlay as hopping into a library"; at the
// episodes level "the left pane isnt static" was the
// complaint to fix; and over it all, "things are easier if
// everything is the same from front to back."
//
// So the series page IS the library composition — the one
// Viewtype51 draws in the OSMC skin: a solid pane at the
// left (its label, the focused row's poster, its data
// line), the text list beside it, the count at the foot's
// right. The page renders every level server-side: the
// seasons window, then one hidden episodes window per
// season, each carrying the head/count the level chrome
// wears at that level. The driver swaps levels in place
// (Phase 2ah's mechanics); the poster follows focus like
// every library's, and at the episodes level every row
// wears the season's cover (Phase 2ad), so the poster
// holds that cover for the whole walk — the static pane.
// Season rows keep their real hrefs so the season page
// URL keeps working for direct entry. The stacked detail
// head the page used to wear is gone: where it conflicted
// with the library outlay, the library outlay won.
func TestSeriesPageRendersPaneLevels(t *testing.T) {
	store, seriesID, seasonID, episodeIDs := testShowStore(t)
	body := renderItemPage(t, store, seriesID)

	// The children section keeps its shipped shape.
	if !strings.Contains(body, `<section class="v51 v51-children" data-v51>`) {
		t.Error("series page lost the v51 children section")
	}
	// The pane is the library rail wearing the panel, and
	// its label names the level, starting at the series.
	if !strings.Contains(body, `<div class="rail pane series-pane">`) {
		t.Error("series page lost the pane")
	}
	if !strings.Contains(body, `<div class="pane-label" data-level-head>The Test Show</div>`) {
		t.Error("series page lost the level label")
	}
	// The foot carries the level's count at its right.
	if !strings.Contains(body, `<span class="v51-count" data-level-count>2 seasons</span>`) {
		t.Error("series page lost the level count")
	}
	// The back line is the library page's own backlink
	// wearing the action bar (Back/Esc land on it).
	if !strings.Contains(body, `<p class="backlink" data-actions>`) {
		t.Error("series page lost the backlink action bar")
	}
	// One seasons window + one episodes window per season
	// (the fixture show has two seasons). Counted on the
	// markup shape — the driver script names the attribute
	// too.
	if n := strings.Count(body, `data-pane-window data-level=`); n != 3 {
		t.Errorf("series page renders %d pane windows, want 3 (seasons + 2 seasons' episodes)", n)
	}
	for _, want := range []string{
		`data-level="seasons"`,
		`data-level="episodes"`,
		// Each window carries the chrome its level wears:
		// the seasons level is the series itself; an
		// episodes level is its season, counted.
		`data-pane-window data-level="seasons" data-head="The Test Show" data-count="2 seasons"`,
		`data-head="Season 1" data-count="2 episodes"`,
		// Season rows are plain library rows now: they
		// carry their season id for the swap and keep the
		// season page href for direct entry.
		`<a class="v51-row" href="/web/item/` + seasonID + `" data-season="` + seasonID + `"`,
		// The episodes live on this page now: an episode's
		// own href renders inside its season's window.
		`href="/web/item/` + episodeIDs[0] + `"`,
		// The driver ships the swap machinery and the
		// level chrome that follows it.
		`function swapLevel(i) {`,
		`function enterLevel() {`,
		`function setLevelChrome() {`,
		`levelBack = function () {`,
		`if (levelBack && levelBack()) return;`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("series page missing library-wheel wiring %q", want)
		}
	}
	// The retired geometry stays retired: no level-art
	// pane attributes, no stacked detail head, no crumb.
	for _, gone := range []string{
		`data-pane-img`,
		`data-pane-name`,
		`function setPane() {`,
		`class="detail-cols"`,
		`class="detail-actions"`,
		`<div class="crumb">`,
		`v51-row season-row" href="/web/item/` + seasonID + `"`,
	} {
		if strings.Contains(body, gone) {
			t.Errorf("series page still carries retired geometry %q", gone)
		}
	}
	// The episodes windows start hidden; the seasons window
	// does not.
	i := strings.Index(body, `data-level="episodes"`)
	if i < 0 {
		t.Fatal("series page has no episodes window")
	}
	tag := body[strings.LastIndex(body[:i], "<div") : strings.Index(body[i:], ">")+i]
	if !strings.Contains(tag, " hidden") {
		t.Errorf("episodes window does not start hidden: %s", tag)
	}
	j := strings.Index(body, `data-level="seasons"`)
	st := body[strings.LastIndex(body[:j], "<div") : strings.Index(body[j:], ">")+j]
	if strings.Contains(st, " hidden") {
		t.Errorf("seasons window starts hidden: %s", st)
	}
}

// TestSeasonPageHasNoPaneLevels pins the scope: the
// library-wheel levels are the series page's shape. A
// season page reached directly keeps its single-level
// children list — same rows, no pane windows, no swap.
func TestSeasonPageHasNoPaneLevels(t *testing.T) {
	store, _, seasonID, episodeIDs := testShowStore(t)
	body := renderItemPage(t, store, seasonID)
	if strings.Contains(body, `data-pane-window data-level=`) {
		t.Error("season page grew pane windows — the library wheel belongs to the series page")
	}
	if !strings.Contains(body, `href="/web/item/`+episodeIDs[0]+`"`) {
		t.Error("season page lost its episode rows")
	}
	if !strings.Contains(body, `<b>Episodes</b>`) {
		t.Error("season page lost its Episodes head")
	}
}
