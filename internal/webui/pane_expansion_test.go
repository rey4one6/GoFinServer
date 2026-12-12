package webui

import (
	"strings"
	"testing"
)

// TestEpisodesPaneExpansion pins Phase 2ak: the series
// page's left pane expands at the episodes level — the
// last menu of the shows, the only one named
// ("youre only editing ONE menu... episodes is the only
// one that youre changing the left pane size") — to a
// wide frame able to hold at least a 16:9 landscape
// picture, the season's cover riding in it (his call:
// "season cover in the wide frame"), the widening fluid
// in the skin's 240ms sine-out. The expansion hangs off
// the LEVEL: the driver marks the block at-episodes
// exactly while an episodes window is active, and the
// styles bite only under that mark — the seasons level
// and every other surface keep their geometry to the
// pixel. The art itself does not move: episode rows
// still carry the season's cover in data-poster
// (Phase 2ad), so the picture the wide frame holds is
// the cover, shown whole under object-fit contain.
func TestEpisodesPaneExpansion(t *testing.T) {
	store, seriesID, seasonID, _ := artShowStore(t, true, true)
	body := renderItemPage(t, store, seriesID)

	// The page renders at the seasons level: the block
	// does NOT wear the mark in the markup — the driver
	// puts it on when the level swaps, and only then.
	if !strings.Contains(body, `<section class="v51 v51-children" data-v51>`) {
		t.Error("series section wears a level mark in the markup — the expansion must arrive with the swap, not the render")
	}
	if strings.Contains(body, `class="v51 v51-children at-episodes"`) {
		t.Error("series section renders pre-marked at-episodes")
	}

	for _, want := range []string{
		// The wide geometry, gated on the level mark: the
		// pane opens to 42% / 680px and its frame to the
		// captures' own 16:9 shape.
		`.v51.at-episodes .rail.pane { flex-basis: 42%; max-width: 680px; }`,
		`.v51.at-episodes .rail-poster { aspect-ratio: 16 / 9; }`,
		// The season's cover rides whole, never cropped.
		`.v51.at-episodes .rail-layer img { object-fit: contain; }`,
		// The phone's stacked pane takes the same breath.
		`.v51.at-episodes .rail.series-pane { width: 100%; max-width: 390px; }`,
		// The widening glides in the skin's own language:
		// 240ms, the shared sine-out, on pane and frame.
		`.rail.pane { transition: flex-basis 240ms var(--ease), max-width 240ms var(--ease); }`,
		`transition: aspect-ratio 240ms var(--ease);`,
		// The driver hangs the mark off the active
		// window's own level, inside the swap itself.
		`block.classList.toggle("at-episodes", win.getAttribute("data-level") === "episodes");`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("series page missing pane-expansion wiring %q", want)
		}
	}

	// The standing geometry is untouched: the rail's
	// resting basis and the portrait frame stand exactly
	// as the seasons level (and every other page) wears
	// them. (Phase 2cq, WO 051 round 4: the rail rule
	// gained min-width: 0 — the Mechanism-A pin, the
	// pane's width is its basis by construction. The
	// basis, cap and sticky hold themselves are
	// unchanged, and this string moved with the rule
	// deliberately.)
	for _, want := range []string{
		`.rail { flex: 0 0 24%; max-width: 405px; min-width: 0; position: sticky; top: 1.2rem; }`,
		`aspect-ratio: 2 / 3;`,
		`.rail-layer img { width: 100%; height: 100%; object-fit: cover; display: block; }`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("standing pane geometry changed — the seasons level must keep it to the pixel: %q", want)
		}
	}

	// The picture in the wide frame is the season's
	// cover: the episode rows of the open season still
	// carry it in data-poster (Phase 2ad's rule), and no
	// episode row anywhere offers the episode's own
	// still to the pane.
	epBody := body[strings.Index(body, `data-level="episodes"`):]
	if !strings.Contains(epBody, `data-poster="`+posterURL(seasonID)+`"`) {
		t.Error("episodes window rows do not carry the season's cover for the wide frame")
	}
}

// TestPaneExpansionScopedToSeriesLevels pins the scope
// from the other side: the pages NOT named
// carry no level windows for the mark to hang on, and a
// season page's own episode list — a different menu than
// the series page's last one — renders without the pane
// the expansion widens.
func TestPaneExpansionScopedToSeriesLevels(t *testing.T) {
	store, _, seasonID, _ := testShowStore(t)
	season := renderItemPage(t, store, seasonID)
	if strings.Contains(season, `data-pane-window data-level=`) {
		t.Error("season page grew pane windows — the expansion belongs to the series page's levels only")
	}
	if strings.Contains(season, `<div class="rail pane series-pane">`) {
		t.Error("season page carries the series pane the expansion widens")
	}
}
