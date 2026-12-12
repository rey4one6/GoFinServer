package webui

import (
	"net/http/httptest"
	"strings"
	"testing"
)

// Phase 2au — one library at a time, with the slide-in.
// The owner's order: the home page shows ONLY the focused
// library's shelf; moving the menu focus swaps the shelf,
// and the incoming shelf slides in. Phase 2tv had stacked
// every library's set down the TV face — that stack is
// what this phase removes, on every face, while the TV
// shelf itself (five across at TV scale) and the phone
// face stay exactly as they were. These pins live on the
// rendered home page: the phase's rules and script are
// page-local (the shared styles and driver are untouched,
// so the library/item/series renders — and their goldens —
// do not move).

func renderHome(t *testing.T) string {
	t.Helper()
	store, _, _, _ := tvFixtureStore(t)
	req := httptest.NewRequest("GET", "/", nil)
	rec := httptest.NewRecorder()
	HomeHandler(store, testConfig(t))(rec, req)
	if rec.Code != 200 {
		t.Fatalf("home status = %d", rec.Code)
	}
	return rec.Body.String()
}

// Exactly one library's shelf is visible on load — the
// first library's — and every other set renders hidden.
func TestHomeSlideInOneLibraryAtATime(t *testing.T) {
	body := renderHome(t)
	// The fixture libraries' IDs are lib-movies / lib-shows;
	// a set's key is "lib-" + the library's ID.
	if !strings.Contains(body, `<div class="home-preview" data-preview-set="lib-lib-movies">`) {
		t.Error("first library's preview set is not the visible one on load")
	}
	if !strings.Contains(body, `<div class="home-preview" data-preview-set="lib-lib-shows" hidden>`) {
		t.Error("second library's preview set is not rendered hidden")
	}
	// One visible set only: the un-hidden opening tag is
	// unique to the first library's set (the Settings set
	// renders hidden too).
	if n := strings.Count(body, `<div class="home-preview" data-preview-set=`); n != 3 {
		t.Errorf("home renders %d preview sets, want 3 (Movies, Shows, Settings)", n)
	}
	if n := strings.Count(body, `" hidden>`); n < 2 {
		t.Errorf("home renders %d hidden sets, want at least 2 (Shows + Settings)", n)
	}
}

// The TV stack is dead on this page: the page-local rules
// outrank Phase 2tv's un-hide and stack margin under
// html.tv, so a hidden set stays hidden on the TV face
// too — while the TV shelf's own rules (five across, the
// parked pair shown) stand untouched in the shared styles.
func TestHomeSlideInTVStackRemoved(t *testing.T) {
	body := renderHome(t)
	for _, want := range []string{
		`html.tv .home-side .home-preview[hidden] { display: none; }`,
		`html.tv .home-side .home-preview { margin-bottom: 0; }`,
		// The TV shelf itself, preserved from Phase 2tv:
		`html.tv .home-tile { width: 18%; }`,
		`html.tv .home-tile.tv-tile { display: block; }`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("home page missing TV rule %q", want)
		}
	}
	// The visible TV shelf is five posters across: the
	// Movies set carries five tiles, the pair past the
	// wide faces' three marked as TV tiles.
	movies := previewSetBody(t, body, "lib-lib-movies")
	if n := strings.Count(movies, `<div class="home-tile`); n != 5 {
		t.Errorf("Movies preview set carries %d tiles, want 5", n)
	}
	if n := strings.Count(movies, `<div class="home-tile tv-tile">`); n != 2 {
		t.Errorf("Movies preview set carries %d tv-tiles, want 2", n)
	}
}

// The slide-in hook: the keyframes exist, the incoming
// set takes .slide-in with the app's shared 240ms
// sine-out, the observer script applies it off the same
// hidden-flag swaps the menu driver makes — and the
// animation is gated to the wide faces, so the phone
// face keeps its current behaviour, motion included.
func TestHomeSlideInHook(t *testing.T) {
	body := renderHome(t)
	for _, want := range []string{
		`@keyframes gofin-home-slide-in`,
		`new MutationObserver`,
		`attributeFilter: ["hidden"]`,
		`incoming.classList.add("slide-in")`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("home page missing slide-in hook %q", want)
		}
	}
	// The animation rule sits inside the wide-face gate:
	// the min-width opener precedes it in the page-local
	// style block, and the phone block (max-width 760px)
	// never names it.
	i := strings.Index(body, `@media (min-width: 761px)`)
	j := strings.Index(body, `.home-preview.slide-in { animation: gofin-home-slide-in 240ms var(--ease) both; }`)
	if i < 0 || j < 0 || j < i {
		t.Error("slide-in animation rule is not gated behind the min-width: 761px media query")
	}
	k := strings.Index(body, `@media (max-width: 760px)`)
	if k < 0 {
		t.Fatal("phone media block missing from the render")
	}
	end := k + 4000
	if end > len(body) {
		end = len(body)
	}
	if strings.Contains(body[k:end], "gofin-home-slide-in") {
		t.Error("phone media block names the slide-in — the phone face must keep its current motion")
	}
	// Reduced motion is honoured, as elsewhere in the app.
	if !strings.Contains(body, `.home-preview.slide-in { animation: none; }`) {
		t.Error("slide-in has no prefers-reduced-motion off switch")
	}
}

// Settings focus keeps the shelf: the page-local script
// keeps the Settings row's data-preview pointing at the
// visible library's set, so the shared driver — which
// shows the set the focused row names — leaves the last
// library's shelf in place when Settings takes focus.
// The Settings set itself still renders, hidden, as the
// no-script fallback shape.
func TestHomeSlideInSettingsKeepsShelf(t *testing.T) {
	body := renderHome(t)
	if !strings.Contains(body, `settingsRow.setAttribute("data-preview", v.getAttribute("data-preview-set"))`) {
		t.Error("home script does not keep the Settings row pointed at the visible set")
	}
	if !strings.Contains(body, `<div class="home-preview" data-preview-set="settings" hidden>`) {
		t.Error("Settings preview set no longer renders hidden as the fallback")
	}
	if !strings.Contains(body, `data-preview="settings"`) {
		t.Error("Settings menu row lost its server-rendered data-preview")
	}
}
