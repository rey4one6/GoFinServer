package webui

import (
	"net/http/httptest"
	"strings"
	"testing"
)

// TestSelectionIsScaleNotHighlight pins Phase 2af:
// The word from the couch, verbatim — "on the main
// page theres a aqua blue square around shows movies and
// whatever. we dont need that on the main page. youre
// highlights in the sub menus work because fully highlights
// them. but in the main menu the design is for the
// selection is to get bigger and pop. if you wanna be
// consistent just make it get bigger and pop throughout
// the ui including the sub menus" — and then, final word:
// "no highlight at all."
//
// So the aqua square is retired everywhere it served as
// the selection signal: the accent :focus-visible outline
// on home-menu rows and list rows, the phone wall's ring,
// the season row's accent border + translucent fill (the
// sub menus' full highlight), the switch's outline, and
// the form fields' outline — and with it the Phase 2o
// (hover: none) gate that used to suppress the box on
// touch only. The one selection signal left in the UI is
// scale: the focused stop grows — menu 1.1, list row
// 1.035 on top of its swell, wall tile 1.05, action rows
// 1.12, switch 1.15 — painted focus and DOM focus moving
// together in every driver, as they always have, so the
// pop is the focus indicator. Hover wears the same pop.
// The reveal carries the pop as it did: Phase 2ah's reads
// the focused row's settled slot inside the pane, which a
// transform never moves, so a popped stop is landed on
// screen exactly as before.
func TestSelectionIsScaleNotHighlight(t *testing.T) {
	store, seriesID, _, _ := testShowStore(t)

	req := httptest.NewRequest("GET", "/", nil)
	rec := httptest.NewRecorder()
	HomeHandler(store, testConfig(t))(rec, req)
	if rec.Code != 200 {
		t.Fatalf("home status = %d", rec.Code)
	}
	pages := map[string]string{
		"home":   rec.Body.String(),
		"series": renderItemPage(t, store, seriesID),
	}

	// The box is gone, on every page the styles ship to:
	// no accent outline, no outline offset anywhere, no
	// season-row accent border or fill, no hover border
	// light, and no touch gate left standing over rules
	// that no longer exist.
	for name, body := range pages {
		for _, gone := range []string{
			`outline: 2px solid var(--selected)`,
			`outline-offset`,
			`border-color: rgba(0, 200, 255, .65)`,
			`background: rgba(0, 156, 199, .22)`,
			`.v51-row.season-row:hover { border-color: var(--selected); }`,
			`@media (hover: none)`,
		} {
			if strings.Contains(body, gone) {
				t.Errorf("%s page still carries retired highlight %q", name, gone)
			}
		}
	}

	home := pages["home"]
	// The pop, on each surface, at its shipped strength —
	// menu and list on the home page's styles, actions on
	// the series page's, wall and switch in the shared
	// stylesheet both carry.
	for _, want := range []string{
		// The main menu: the row itself grows — focused
		// and hovered alike.
		`.home-menu a.focused { color: var(--fo); font-weight: 700; transform: scale(1.1); }`,
		`.home-menu a:hover { color: var(--fo); transform: scale(1.1); }`,
		// The list row: the pop rides on top of the
		// swell, origin at the row's left centre.
		`.v51-row.focused { height: calc(var(--u) * 2); transform: scale(1.035); transform-origin: left center; }`,
		// The phone wall's tile pops instead of ringing.
		`.v51-wall .v51-row.focused { transform: scale(1.05); border-radius: .28rem; }`,
		// A focused switch pops; its row light fires
		// beside it as before.
		`.switch:focus-within { transform: scale(1.15); }`,
		// The browser's own default ring is silenced on
		// the keyboard stops, so the pop stands alone.
		`.home-menu a:focus-visible, .v51-row:focus-visible,`,
		// Form focus is a quiet white border now, never
		// the aqua box.
		`.set-row input[type=text]:focus, .set-row select:focus { border-color: var(--fo); outline: none; }`,
	} {
		if !strings.Contains(home, want) {
			t.Errorf("home page missing Phase 2af pop %q", want)
		}
	}
	// The detail action row pops hardest — small text at
	// couch distance — and the season row keeps only its
	// underline under the shared scale.
	series := pages["series"]
	for _, want := range []string{
		`.detail-actions a.focused, .detail-actions button.focused { color: var(--fo); font-weight: 700; outline: none; transform: scale(1.12); }`,
		`.v51-row.season-row.focused .r-title {`,
	} {
		if !strings.Contains(series, want) {
			t.Errorf("series page missing Phase 2af pop %q", want)
		}
	}

	// Both drivers still reveal the focused stop after a
	// keyboard step: the list driver's Phase 2ah reveal
	// and the action row's Phase 2ae one, which 2ah
	// leaves as it is.
	for _, want := range []string{
		`revealPaneRow();`,
		`acts[focus].scrollIntoView({ block: "nearest", behavior: reduceMotion ? "auto" : "smooth" });`,
	} {
		if !strings.Contains(series, want) {
			t.Errorf("series page lost the focus reveal %q", want)
		}
	}

	// Scope guard carried over from the retired Phase 2o
	// pin: the menu's underline bar was never the
	// complaint and keeps the Space's shipped shape.
	if !strings.Contains(home, `margin-left: .5em; flex: 1; min-width: 1.2em; opacity: .9;`) {
		t.Error("home menu underline bar changed — it was never the complaint")
	}
	if strings.Contains(home, `.home-menu a.focused::after { flex: none; width: 1.5em; }`) {
		t.Error("home menu bar was resized — Phase 2af covers the highlight only")
	}
}
