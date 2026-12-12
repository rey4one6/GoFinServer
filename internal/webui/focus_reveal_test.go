package webui

import (
	"net/http/httptest"
	"strings"
	"testing"
)

// TestKeyboardFocusIsRevealedInViewport pins the Phase 2ah
// reveal, the OSMC port ordered after walking 2ae on
// thinkHAT: "the scroll needs to be dramatic than that. lets
// see if omsc has a solution."
//
// What 2ae did: after a list step, scrollIntoView({block:
// "nearest"}) — the focused row ended flush with the
// viewport's edge, zero margin, the movement reading as
// minimal as a scroll can be while still moving.
//
// What OSMC does, quoted from the cloned skin
// (reference/skin.osmc): every list is a fixedlist —
// Viewtype51.xml carries <focusposition>4</focusposition>
// and <scrolltime tween="sine" easing="out">240</scrolltime>;
// Coordinates_Viewtype51.xml puts the window at 720 tall
// with 72px rows and a 144px focused row — ten rows, focus
// held at slot 4, 40% down the window, gliding one stride
// per step; the home menu (Includes_Home.xml, list 9000)
// holds focusposition 7 the same way. The focused row never
// rides an edge; the list travels under it.
//
// What 2ah ports: the pane glide already held focusposition
// 4 (Phase 2f); the reveal now gives the PAGE the same
// settle. revealPaneRow reads the focused row's settled
// slot inside the pane (apply() stashes it as slotTop) and,
// when that place falls outside the screen's comfort band
// (the top and bottom tenths stay clear), pageGlide scrolls
// the page — 240ms, sine-out, the skin's own numbers —
// until the row rests at 40% of the viewport height. The
// list driver's edge reveal is gone; the action row keeps
// its 2ae reveal (its stops ride the visible detail head),
// so scrollIntoView survives exactly three times on the
// page: the action driver's guard + call and the Phase 2aa
// Play handler's own call.
func TestKeyboardFocusIsRevealedInViewport(t *testing.T) {
	store, seriesID, _, _ := testShowStore(t)

	req := httptest.NewRequest("GET", "/", nil)
	rec := httptest.NewRecorder()
	HomeHandler(store, testConfig(t))(rec, req)
	if rec.Code != 200 {
		t.Fatalf("home status = %d", rec.Code)
	}
	pages := map[string]string{
		"series": renderItemPage(t, store, seriesID),
		"home":   rec.Body.String(),
	}
	for name, body := range pages {
		for _, want := range []string{
			// The reveal and its page glide ship.
			`function revealPaneRow() {`,
			`function pageGlide(to) {`,
			// The settle: the row rests at 40% of the
			// viewport — OSMC's focusposition 4 of 10,
			// translated to the page.
			`pageGlide(rect.top + y + slotTop - vh * 0.40);`,
			// The comfort band: a row settled clear of
			// the top and bottom tenths leaves the page
			// exactly where it is.
			`settledTop >= vh * 0.10 && settledTop + rowH <= vh * 0.90`,
			// apply() stashes the settled slot the
			// reveal reads.
			`slotTop = (focus - off) * u;`,
			// The glide animates over the skin's
			// 240ms on the shared sine-out curve.
			`var t = Math.min((ts - t0) / 240, 1);`,
			`window.scrollTo(0, from + delta * SINE_OUT(t));`,
			// Reduced motion still jumps instantly.
			`if (reduceMotion) { window.scrollTo(0, to); return; }`,
			// The step still lands in the reveal after
			// focus moves, in the list driver.
			`revealPaneRow();`,
			// The action row keeps its Phase 2ae reveal.
			`if (acts[focus].scrollIntoView) {`,
			`acts[focus].scrollIntoView({ block: "nearest", behavior: reduceMotion ? "auto" : "smooth" });`,
			// Both step lines and the zone convergence
			// stand (Phases 2z/2ac): a list step parks
			// DOM focus on the row and clears the
			// action row's paint; an action step does
			// the mirror.
			`keyZone = "list";`,
			`refreshActions();`,
			`rows[focus].focus({ preventScroll: true });`,
			`acts[focus].focus({ preventScroll: true });`,
		} {
			if !strings.Contains(body, want) {
				t.Errorf("%s page missing Phase 2ah wiring %q", name, want)
			}
		}
		// The list driver's edge reveal is gone: the row is
		// never scrolled flush to an edge again.
		if strings.Contains(body, `rows[focus].scrollIntoView`) {
			t.Errorf("%s page still carries the Phase 2ae list reveal", name)
		}
	}
	// scrollIntoView's census on the series page: the action
	// driver's guard + call (2) only. The list driver
	// contributes none any more, and WO 011 retired the
	// Phase 2aa Play handler's call with the embedded
	// player it scrolled to — the play screen is
	// fullscreen, there is nothing in the page to reveal.
	if n := strings.Count(pages["series"], "scrollIntoView"); n != 2 {
		t.Errorf("scrollIntoView appears %d times on the series page, want 2 (action driver check + call only)", n)
	}
}
