package webui

import (
	"bytes"
	"encoding/json"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"gofin/internal/catalog"
	"gofin/internal/model"
)

// Phase 2az — the iPhone face. The settled GoFin —
// iPhone Preview lands on the second door (8097) and
// nowhere else: these pins hold the door mechanism
// (a request-context stamp, never a user agent or a
// width), the composition (single column, seasons
// swapping in place, the round cast row flush left,
// the bottom tab bar), and the boundary (an
// unstamped request renders today's face — the TV
// goldens pin its bytes in tvmode_test.go). Phase
// 2ba re-settles the composition from the preview's
// current state — the one-row poster slide extended
// to the bottom (the Titles menu cut), the fixed
// page, underline-only selection — and the pins
// below name every place they moved.

// serveIPhone renders one request through the
// iPhone-face stamp, the way the second door serves
// it; servePlain renders the same request unstamped.
func serveIPhone(t *testing.T, handler http.HandlerFunc, req *http.Request) string {
	t.Helper()
	rec := httptest.NewRecorder()
	WithIPhoneFace(handler).ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("iPhone render status = %d", rec.Code)
	}
	return rec.Body.String()
}

func servePlain(t *testing.T, handler http.HandlerFunc, req *http.Request) string {
	t.Helper()
	rec := httptest.NewRecorder()
	handler(rec, req)
	if rec.Code != 200 {
		t.Fatalf("plain render status = %d", rec.Code)
	}
	return rec.Body.String()
}

func iphoneItemRequest(id string) *http.Request {
	req := httptest.NewRequest("GET", "/web/item/"+id, nil)
	req.SetPathValue("itemId", id)
	return req
}

func iphoneLibraryRequest(id string) *http.Request {
	req := httptest.NewRequest("GET", "/web/library/"+id, nil)
	req.SetPathValue("libraryId", id)
	return req
}

// (a) The same request renders the iPhone composition
// stamped and today's composition unstamped, on every
// page kind.
func TestIPhoneFaceMarkedVsUnmarked(t *testing.T) {
	store, moviesID, _, seriesID := tvFixtureStore(t)
	cfg := testConfig(t)

	pages := []struct {
		name    string
		handler http.HandlerFunc
		req     func() *http.Request
		today   string // a marker only today's face carries
		iphone  string // a marker only the iPhone face carries
	}{
		{"home", HomeHandler(store, cfg), func() *http.Request { return httptest.NewRequest("GET", "/", nil) }, `class="home-menu"`, `class="brandrow"`},
		{"library", LibraryHandler(store, cfg), func() *http.Request { return iphoneLibraryRequest(moviesID) }, `class="v51-window"`, `class="brandrow"`},
		// The preview's detail view opens on its back
		// link and hero — it carries no brand row.
		{"series", ItemHandler(store, cfg), func() *http.Request { return iphoneItemRequest(seriesID) }, `data-pane-window`, `class="detail-hero std"`},
	}
	for _, p := range pages {
		marked := serveIPhone(t, p.handler, p.req())
		if !strings.Contains(marked, `class="tabbar"`) {
			t.Errorf("%s: iPhone render carries no tab bar", p.name)
		}
		if !strings.Contains(marked, p.iphone) {
			t.Errorf("%s: iPhone render carries no %q", p.name, p.iphone)
		}
		if strings.Contains(marked, p.today) {
			t.Errorf("%s: iPhone render carries today's marker %q", p.name, p.today)
		}
		plain := servePlain(t, p.handler, p.req())
		if strings.Contains(plain, `class="tabbar"`) {
			t.Errorf("%s: unstamped render carries the iPhone tab bar", p.name)
		}
		if !strings.Contains(plain, p.today) {
			t.Errorf("%s: unstamped render lost today's marker %q", p.name, p.today)
		}
	}
}

// The face is chosen by door, never by user agent:
// a TV browser's agent on the iPhone door still gets
// the iPhone face, and an iPhone's agent on the first
// door still gets today's face.
// TestIPhoneSettingsTabIsAWrench pins Phase 2bu
// (WO 018, a nitpick): the bottom bar's
// Settings tab carries a typical wrench, not the
// gear the face shipped with. The wrench path is
// the Lucide wrench (ISC), drawn in the bar's own
// outline style.
func TestIPhoneSettingsTabIsAWrench(t *testing.T) {
	store, _ := testStore(t)
	req := httptest.NewRequest("GET", "/", nil)
	body := serveIPhone(t, HomeHandler(store, testConfig(t)), req)
	if !strings.Contains(body, `M14.7 6.3a1 1 0 0 0 0 1.4l1.6 1.6a1 1 0 0 0 1.4 0l3.77-3.77a6 6 0 0 1-7.94 7.94l-6.91 6.91a2.12 2.12 0 0 1-3-3l6.91-6.91a6 6 0 0 1 7.94-7.94l-3.76 3.76z`) {
		t.Error("settings tab does not carry the wrench path")
	}
	if strings.Contains(body, `M12 2.8v3`) {
		t.Error("settings tab still carries the old gear")
	}
}

func TestIPhoneFaceChosenByDoorNotUserAgent(t *testing.T) {
	store, _, showsID, _ := tvFixtureStore(t)
	handler := LibraryHandler(store, testConfig(t))

	tvReq := iphoneLibraryRequest(showsID)
	tvReq.Header.Set("User-Agent", "Mozilla/5.0 (SMART-TV; Linux; Tizen 6.5) AppleWebKit/537.36 TV Safari/537.36")
	if body := serveIPhone(t, handler, tvReq); !strings.Contains(body, `class="tabbar"`) {
		t.Error("TV user agent on the iPhone door did not get the iPhone face")
	}

	phoneReq := iphoneLibraryRequest(showsID)
	phoneReq.Header.Set("User-Agent", "Mozilla/5.0 (iPhone; CPU iPhone OS 17_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.0 Mobile/15E148 Safari/604.1")
	if body := servePlain(t, handler, phoneReq); strings.Contains(body, `class="tabbar"`) {
		t.Error("iPhone user agent on the first door got the iPhone face — the door must decide, not the agent")
	}
}

// The library view is the preview's CURRENT state
// (Phase 2ba, final amendment): brand row, live
// search, "← Libraries", the section head with its
// count, then the ONE-ROW SLIDE — posters in the
// standard 2:3 box, sized from the screen's height
// so the row fills the view down to the tab bar,
// the first card standing selected (the preview's
// initial state) — and the slide bar at the bottom
// (the ‹ › arrows alone since Phase 2bl: the
// "Slide for more" words are cut, WO 014, and the
// bar stands lifted clear of the tab bar). The
// Titles menu that stood under the slide in the
// phase's first draft is CUT (the ruling:
// the slide already browses the library) — no
// titles list, no rows, and no vertical scroll
// region anywhere on this page. The 2az two-across
// grid this replaces is gone, and the pop with it.
// No pane, no list window.
func TestIPhoneLibrarySlideOnly(t *testing.T) {
	store, _, showsID, seriesID := tvFixtureStore(t)
	body := serveIPhone(t, LibraryHandler(store, testConfig(t)), iphoneLibraryRequest(showsID))

	for _, want := range []string{
		// The page is the preview's fixed screen.
		`<div class="app fixed">`,
		`<a class="backlink" href="/">← Libraries</a>`,
		`<h2>Shows</h2>`,
		`<span class="count">1 titles</span>`,
		// The slide: one row, and its first (here only)
		// card stands selected, as the preview opens.
		`<div class="shelf" id="ip-shelf"`,
		`<a class="card selected" href="/web/item/` + seriesID + `" data-title="The Fixture Show">`,
		// The card's meta line in the preview's order:
		// year · items · kind, the gold star behind it.
		`2019 · 2 items · Series`,
		`<span class="star">★</span> 8.5`,
		// The slide bar: the preview's two round
		// arrows, right where they stood.
		`<div class="slidebar" id="ip-slidebar">`,
		`<button type="button" class="arrow" id="ip-slide-prev" aria-label="Slide left">‹</button>`,
		`<button type="button" class="arrow" id="ip-slide-next" aria-label="Slide right">›</button>`,
		// The arrows' driver: one card per press, the
		// preview's own step — the first card's width
		// plus the gap, its 164 fallback.
		`return c ? c.offsetWidth + 12 : 164;`,
		`shelf.scrollBy({ left: -slideStep(), behavior: "smooth" })`,
		`shelf.scrollBy({ left: slideStep(), behavior: "smooth" })`,
		// The no-results line wears this library's name.
		`Nothing in Shows matches that search.`,
		// The Shows tab stands lit on its own library.
		`<a class="tab on" href="/web/library/` + showsID + `">`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("iPhone library page missing %q", want)
		}
	}
	for _, banned := range []string{
		`v51-window`, `rail pane`, `class="rail`, `data-v51`,
		// The 2az grid and its pop are superseded.
		`class="grid"`, `id="ip-grid"`, `scale(1.045)`,
		// The Titles menu is cut: no markup, no ids,
		// no heading — and no scroll region of any
		// kind on this page (the detail-scroll region
		// belongs to the item page only).
		`titlesmenu`, `titleslist`, `ip-titlesmenu`, `ip-titleslist`,
		`<h3>Titles</h3>`, `<div class="detail-scroll">`,
		// The "Slide for more" words are cut
		// (Phase 2bl, WO 014): no hint span, no
		// hint styling anywhere on the page.
		`<span class="hint">`, `.slidebar .hint`, `Slide for more`,
	} {
		if strings.Contains(body, banned) {
			t.Errorf("iPhone library page carries banned marker %q", banned)
		}
	}
	// The slide bar stands under the slide, at the
	// bottom of the fixed column, as the preview
	// stacks them.
	if si, bi := strings.Index(body, `id="ip-shelf"`), strings.Index(body, `id="ip-slidebar"`); si < 0 || bi < 0 || si > bi {
		t.Error("iPhone library page does not stack the slide above its slide bar")
	}
}

// The slide and fixed-page geometry pins (Phase
// 2ba, final amendment): the preview's own CSS
// values, asserted on the rendered styles — the
// row is a single horizontal scroll that flexes to
// fill the fixed column down to the tab bar, its
// cards sized from the view's height in the one
// standard 2:3 box (the view is a size container;
// the card width is the container height less
// 23rem and the slide bar's lift, at two-thirds);
// the page is fixed at the
// viewport height and the only vertical scroll
// left on the face is the detail-scroll region —
// the Titles list's rules are gone with the menu;
// selection carries NO transform anywhere — the
// underline is the whole of it.
func TestIPhoneSlideAndFixedPageStyles(t *testing.T) {
	store, _, showsID, _ := tvFixtureStore(t)
	body := serveIPhone(t, LibraryHandler(store, testConfig(t)), iphoneLibraryRequest(showsID))

	for _, want := range []string{
		// One row, sliding sideways, snapping to
		// cards — and flexing to fill the column
		// down to the tab bar, as the preview's
		// shelf does.
		`.shelf{`,
		`flex:1 1 auto;min-height:0;`,
		`display:flex;gap:.75rem;overflow-x:auto;overflow-y:hidden`,
		`scroll-snap-type:x proximity;scroll-padding-left:.05rem`,
		// The bleed: the row runs to the screen's
		// right edge (the app padding, negated) so
		// the next poster peeks.
		`margin:0 -1.55rem 0 0;padding:.1rem 1.55rem .5rem .05rem`,
		// The view is a size container (the
		// preview's #view-shows rule, on the build's
		// view root), so the cards can size from
		// its height.
		`container-type:size`,
		// One standard card size: the flat Size One
		// pin, 197.2px (Phase 2dd — the height-derived
		// formulas before it floated with the window
		// and overshot on the phone).
		`.card{text-align:left;padding:0;min-width:0;scroll-snap-align:start;flex:0 0 auto;width:197.2px`,
		// One standard poster box: 2:3, off-ratio
		// art centre-cropped by object-fit.
		`.card .poster{`,
		`width:100%;height:auto;aspect-ratio:2/3;object-fit:cover`,
		// Selection is the underlined title only.
		`.card.selected h3{text-decoration:underline;text-underline-offset:5px;text-decoration-thickness:2px}`,
		// The slide bar (Phase 2bl, WO 014): the
		// arrows stand alone at the right, lifted
		// clear of the tab bar by a margin that
		// tracks the safe-area inset.
		`.slidebar{display:flex;align-items:center;justify-content:flex-end;margin-top:.35rem;margin-bottom:calc(.35rem + env(safe-area-inset-bottom));padding:0 .1rem}`,
		// The fixed page: full height, no page scroll.
		`.app.fixed{`,
		`height:100dvh;overflow:hidden`,
		// The one vertical scroll left on the face:
		// the detail region inside a show.
		`.detail-scroll{flex:1;min-height:0;overflow-y:auto`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("iPhone styles missing %q", want)
		}
	}
	for _, banned := range []string{
		// No growth on select, anywhere on this face.
		`scale(1.045)`, `transform:scale`,
		// The 2az grid is gone from the styles too.
		`.grid{`, `grid-template-columns`,
		// The Titles menu is cut — its rules are
		// gone with its markup.
		`.titlesmenu`, `.titleslist`,
		// The first draft's locked 152px card is
		// superseded by the height-sized card.
		`flex:0 0 152px`,
	} {
		if strings.Contains(body, banned) {
			t.Errorf("iPhone styles carry banned rule %q", banned)
		}
	}
}

// Home search results wear the same presentation as
// the library's (Phase 2ba): the one-row slide, not
// the retired grid.
func TestIPhoneHomeSearchResultsSlide(t *testing.T) {
	store, _, _, _ := tvFixtureStore(t)
	req := httptest.NewRequest("GET", "/?q=Film", nil)
	body := serveIPhone(t, HomeHandler(store, testConfig(t)), req)

	for _, want := range []string{
		`<div class="shelf">`,
		`<a class="card" href="/web/item/movie-01">`,
		`<a class="card" href="/web/item/movie-06">`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("iPhone home search results missing %q", want)
		}
	}
	if strings.Contains(body, `class="grid"`) {
		t.Error("iPhone home search results carry the retired poster grid")
	}
}

// (b)+(c) The series page is a single column on the
// fixed screen (Phase 2ba): the hero stands fixed
// and the seasons/episodes live in the detail-scroll
// region — the page's one vertical scroll — seasons
// as rows, every season's episodes rendered hidden
// for the in-place swap, no pane markup anywhere —
// and the cast row is the preview's round,
// flush-left swipe row on the movie page.
func TestIPhoneSeriesPageSingleColumnSwap(t *testing.T) {
	store, _, showsID, seriesID := tvFixtureStore(t)
	body := serveIPhone(t, ItemHandler(store, testConfig(t)), iphoneItemRequest(seriesID))

	for _, banned := range []string{
		`v51-cols`, `rail pane`, `data-pane-window`, `data-v51`, `class="rail`,
		`cast-band`, `data-cast`,
	} {
		if strings.Contains(body, banned) {
			t.Errorf("iPhone series page carries banned markup %q", banned)
		}
	}
	for _, want := range []string{
		// The preview's own back link for this level.
		`<a class="backlink" href="/web/library/` + showsID + `">← Seasons</a>`,
		// The fixed screen, and the detail-scroll
		// region the seasons/episodes menus scroll in.
		`<div class="app fixed">`,
		`<div class="detail-scroll">`,
		`<div class="detail-hero std">`,
		// Play leads to the first episode's page.
		`<a class="playbtn" href="/web/item/ep-1-1" aria-label="Play">▶</a>`,
		// The ⓘ stands beside Play in the play row
		// (Phase 2ba, final amendment — the preview's
		// synopsis on demand), wearing the preview's
		// own label for a show.
		`<div class="playrow">`,
		`<button type="button" class="infobtn" id="ip-infobtn" aria-label="About this show — synopsis">`,
		// The synopsis sheet stands on the page,
		// hidden — its wrap carries no .open — with
		// the item's title, its meta line (the hero
		// line without the star) and its overview
		// (the fixture carries none: the preview's
		// own empty fallback).
		`<div class="sheetwrap" id="ip-sheetwrap">`,
		`<h3 id="ip-sheet-title">The Fixture Show</h3>`,
		`<div class="sheet-meta" id="ip-sheet-meta">2019 · 2 items · Series</div>`,
		`<p class="sheet-body" id="ip-sheet-body"></p>`,
		`wrap.classList.add("open")`,
		`wrap.classList.remove("open")`,
		// Seasons stand as rows; episodes wait hidden.
		`<div data-seasons-wrap>`,
		`<button type="button" class="rowitem" data-season-open="season-01">`,
		`<span class="t">Season 1</span><span class="s">3 episodes</span>`,
		`<div data-episodes-wrap="season-01" hidden>`,
		`<div data-episodes-wrap="season-02" hidden>`,
		`<h3 class="subhead">Season 1 — Episodes</h3>`,
		// Episode rows carry the preview's locator sub.
		`<span class="t">Episode 1</span><span class="s">S1 E1</span>`,
		// The swap's own back link, naming its level.
		`<button type="button" class="backlink" data-season-back>← Seasons</button>`,
		// The swap wiring itself.
		`document.querySelectorAll("[data-season-open]")`,
		`document.querySelectorAll("[data-season-back]")`,
		// The swap returns the scroll region to its
		// top (Phase 2ba: the region is what scrolls).
		`scroller.scrollTop = 0`,
		// The Shows tab stays lit on its own show.
		`<a class="tab on" href="/web/library/` + showsID + `">`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("iPhone series page missing %q", want)
		}
	}
	// The seasons stand INSIDE the scroll region:
	// the region opens above them, under the hero.
	di, hi, si := strings.Index(body, `<div class="detail-scroll">`), strings.Index(body, `<div class="detail-hero std">`), strings.Index(body, `<div data-seasons-wrap>`)
	if di < 0 || hi < 0 || si < 0 || !(hi < di && di < si) {
		t.Error("iPhone series page does not hold its seasons inside the detail-scroll region under the hero")
	}
}

// The movie page: the hero's Play pill drives the
// build's own player (the slot the shared player
// script builds into), and the cast is the preview's
// round row — flush left under its title, a swipe
// row with no paging arrows or band. Phase 2ba: the
// page is the fixed screen — the hero stands fixed
// and the player slot and cast scroll in the
// detail-scroll region under it.
func TestIPhoneMoviePagePlayAndCast(t *testing.T) {
	store, movieID := castStore(t, 6)
	body := serveIPhone(t, ItemHandler(store, testConfig(t)), iphoneItemRequest(movieID))

	for _, want := range []string{
		`<div class="app fixed">`,
		`<div class="detail-scroll">`,
		`<button type="button" class="playbtn" data-play aria-label="Play">▶</button>`,
		`<div id="player-slot" data-item-id="` + movieID + `"`,
		`<h3 class="subhead">Cast</h3>`,
		`<div class="castrow">`,
		// A pictured member wears the round photo; an
		// unpictured one the preview's initials circle.
		`<img class="face" src="https://img.example/m01.jpg" alt="">`,
		`<div class="face">M0</div>`,
		`<div class="n">Member 01</div>`,
		// The row's own geometry, from the preview: the
		// first portrait stands at the row's left edge.
		`.castrow{display:flex;gap:.9rem;overflow-x:auto;padding:.2rem .1rem .4rem;scrollbar-width:none}`,
		`.cast .face{`,
		`width:64px;height:64px;border-radius:50%`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("iPhone movie page missing %q", want)
		}
	}
	for _, banned := range []string{`cast-band`, `data-cast`, `cast-person`, `v51-cols`, `rail pane`} {
		if strings.Contains(body, banned) {
			t.Errorf("iPhone movie page carries banned markup %q", banned)
		}
	}
	// The cast stands inside the scroll region, as
	// the preview holds it inside its detail scroll.
	di, ci := strings.Index(body, `<div class="detail-scroll">`), strings.Index(body, `<div class="castrow">`)
	if di < 0 || ci < 0 || di > ci {
		t.Error("iPhone movie page does not hold its cast inside the detail-scroll region")
	}
}

// The synopsis sheet (Phase 2ba, final amendment):
// on the movie page the ⓘ stands beside Play in
// the play row, and the sheet it opens is hidden by
// default — the wrap renders without .open and its
// rules keep it display:none until the tap. The
// sheet carries the item's own title, meta and
// overview; dismissal is the ✕ and the scrim, both
// wired to remove .open.
func TestIPhoneSynopsisSheet(t *testing.T) {
	store, movieID := castStore(t, 2)
	body := serveIPhone(t, ItemHandler(store, testConfig(t)), iphoneItemRequest(movieID))

	for _, want := range []string{
		// The play row: Play and the ⓘ together.
		`<div class="playrow">`,
		`<button type="button" class="infobtn" id="ip-infobtn" aria-label="About this movie — synopsis">`,
		// The sheet, hidden: no .open on the wrap.
		`<div class="sheetwrap" id="ip-sheetwrap">`,
		`<div class="scrim" id="ip-scrim"></div>`,
		`<div class="sheet" role="dialog" aria-modal="true" aria-labelledby="ip-sheet-title">`,
		`<h3 id="ip-sheet-title">Cast Test Film</h3>`,
		`<button type="button" class="sheet-close" id="ip-sheet-close" aria-label="Close synopsis">✕</button>`,
		// The wiring: the tap opens, ✕ and scrim close.
		`btn.addEventListener("click", function () { wrap.classList.add("open"); });`,
		`document.getElementById("ip-sheet-close").addEventListener("click", function () { wrap.classList.remove("open"); });`,
		`document.getElementById("ip-scrim").addEventListener("click", function () { wrap.classList.remove("open"); });`,
		// The geometry, from the preview: the row,
		// the round ⓘ, the hidden wrap and its open
		// state, the sheet itself.
		`.playrow{display:flex;align-items:center;gap:.6rem;margin-top:.8rem}`,
		`.infobtn{`,
		`width:2.75rem;height:2.75rem;min-height:2.75rem;border-radius:50%`,
		`.infobtn svg{width:22px;height:22px}`,
		`.sheetwrap{position:fixed;inset:0;z-index:50;display:none}`,
		`.sheetwrap.open{display:block}`,
		`.scrim{position:absolute;inset:0;background:rgba(2,10,18,.62)}`,
		`.sheet{`,
		`border-radius:20px 20px 0 0`,
		`animation:sheetup .28s ease-out;max-height:72%;overflow-y:auto`,
		`.sheet-body{font-weight:300;line-height:1.6;font-size:1.02rem`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("iPhone item page missing %q", want)
		}
	}
	if strings.Contains(body, `class="sheetwrap open"`) {
		t.Error("synopsis sheet renders open — it must stand hidden until the ⓘ is tapped")
	}
	// The ⓘ stands beside Play: the row opens, then
	// Play, then the ⓘ, in that order.
	ri, pi, ii := strings.Index(body, `<div class="playrow">`), strings.Index(body, `data-play`), strings.Index(body, `id="ip-infobtn"`)
	if ri < 0 || pi < 0 || ii < 0 || !(ri < pi && pi < ii) {
		t.Error("iPhone movie page does not stand the ⓘ beside Play in the play row")
	}
	// Play no longer carries the top margin alone —
	// the row carries it now (the preview's split).
	if strings.Contains(body, ".playbtn{\n    margin-top:.8rem;") {
		t.Error("play button still carries the margin the play row owns")
	}
}

// The settings page on the iPhone door is the same
// form — same field names, same POST routes — in the
// iPhone chrome, its own tab lit. The Display group
// stays behind: it steers the other face's detector,
// and this door has none.
func TestIPhoneSettingsPage(t *testing.T) {
	store, _, _, _ := tvFixtureStore(t)
	cfg := testConfig(t)
	req := httptest.NewRequest("GET", "/web/settings", nil)
	body := serveIPhone(t, SettingsPageHandlerWithStore(store, cfg), req)

	for _, want := range []string{
		`class="tabbar"`,
		`<a class="tab on" href="/web/settings">`,
		`<form class="settings" method="post" action="/web/settings">`,
		`name="server_name"`,
		`name="user_name"`,
		`name="lib_name_0"`,
		`<form method="post" action="/web/settings/rescan">`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("iPhone settings page missing %q", want)
		}
	}
	if strings.Contains(body, `id="tv_mode"`) {
		t.Error("iPhone settings page carries the Display group — its detector does not run on this door")
	}

	plain := servePlain(t, SettingsPageHandler(cfg), httptest.NewRequest("GET", "/web/settings", nil))
	if strings.Contains(plain, `class="tabbar"`) {
		t.Error("unstamped settings page carries the iPhone tab bar")
	}
	if !strings.Contains(plain, `id="tv_mode"`) {
		t.Error("unstamped settings page lost the Display group")
	}
}

// Settings stands in ONE place on the iPhone face
// (Phase 2bh, by order): the brand row's
// top-right Settings link is deleted — markup, style
// and all — and the bottom tab bar's Settings tab is
// the only road to /web/settings. The preview was
// amended first (its brand row now ends at the
// clock); this pin holds the served face to it on
// every page that wears the brand row.
func TestIPhoneSettingsOnePlaceOnly(t *testing.T) {
	store, _, showsID, _ := tvFixtureStore(t)
	cfg := testConfig(t)

	pages := []struct {
		name    string
		handler http.HandlerFunc
		req     *http.Request
	}{
		{"home", HomeHandler(store, cfg), httptest.NewRequest("GET", "/", nil)},
		{"library", LibraryHandler(store, cfg), iphoneLibraryRequest(showsID)},
		{"settings", SettingsPageHandlerWithStore(store, cfg), httptest.NewRequest("GET", "/web/settings", nil)},
	}
	for _, p := range pages {
		body := serveIPhone(t, p.handler, p.req)
		// No top-right Settings entry: neither its
		// class nor its brand-row anchor survives.
		if strings.Contains(body, `settings-link`) {
			t.Errorf("%s: iPhone render still carries the brand row's settings-link", p.name)
		}
		if strings.Contains(body, `<a class="settings-link"`) {
			t.Errorf("%s: iPhone render still carries the top-right Settings anchor", p.name)
		}
		// Exactly one link to the settings page on
		// the whole page, and it stands in the tab
		// bar (the settings page's own forms POST to
		// the same path — those are actions, not
		// links, and do not count here).
		if n := strings.Count(body, `href="/web/settings"`); n != 1 {
			t.Errorf("%s: iPhone render carries %d links to /web/settings, want exactly 1 (the tab)", p.name, n)
		}
		tabAt := strings.Index(body, `class="tabbar"`)
		linkAt := strings.Index(body, `href="/web/settings"`)
		if tabAt < 0 || linkAt < 0 || linkAt < tabAt {
			t.Errorf("%s: the one /web/settings link does not stand in the tab bar", p.name)
		}
		// The tab itself is intact: lit or unlit, it
		// still names Settings.
		tabs := body[tabAt:]
		if !strings.Contains(tabs, `>Settings`) && !strings.Contains(tabs, `</svg>Settings`) {
			t.Errorf("%s: tab bar lost its Settings tab", p.name)
		}
		// The brand row still ends at the clock —
		// the removal took the link, not the row.
		if !strings.Contains(body, `<span class="clock" data-clock></span>`) {
			t.Errorf("%s: iPhone render lost the brand row's clock", p.name)
		}
	}
}

// The tab bar's named libraries are found by name:
// with no Shows or Movies library configured, those
// tabs stand down rather than pointing nowhere.
func TestIPhoneTabsNamedLibraries(t *testing.T) {
	store, _ := castStore(t, 1) // one library, named "Movies"
	body := serveIPhone(t, HomeHandler(store, testConfig(t)), httptest.NewRequest("GET", "/", nil))
	if !strings.Contains(body, `href="/web/library/lib-cast"`) {
		t.Error("iPhone home does not link the Movies library")
	}
	tabs := body[strings.Index(body, `class="tabbar"`):]
	if !strings.Contains(tabs, `>Movies`) {
		t.Error("tab bar carries no Movies tab for the Movies library")
	}
	if strings.Contains(tabs, `>Shows`) {
		t.Error("tab bar carries a Shows tab with no Shows library behind it")
	}
}

// The face is an installable web app (Phase 2bj,
// by order): Add to Home Screen launches it
// standalone — no Safari chrome — so every page the
// iPhone door serves carries the web-app head tags
// from the one shared define, the manifest stands in
// the embedded static tree with the face's own name
// and colours, and the touch icon is the fin at
// Apple's 180×180. Today's face (the unstamped door)
// carries none of it: the define is invoked only by
// the iPhone page heads.
func TestIPhoneWebAppStandalone(t *testing.T) {
	store, moviesID, _, seriesID := tvFixtureStore(t)
	cfg := testConfig(t)

	webAppTags := []string{
		`<link rel="manifest" href="/static/manifest.json">`,
		`<meta name="theme-color" content="#0d4266">`,
		`<meta name="mobile-web-app-capable" content="yes">`,
		`<meta name="apple-mobile-web-app-capable" content="yes">`,
		`<meta name="apple-mobile-web-app-status-bar-style" content="black">`,
		`<meta name="apple-mobile-web-app-title" content="GoFin">`,
		`<link rel="apple-touch-icon" href="/static/icon-180-v2.png">`,
	}
	pages := []struct {
		name    string
		handler http.HandlerFunc
		req     func() *http.Request
	}{
		{"home", HomeHandler(store, cfg), func() *http.Request { return httptest.NewRequest("GET", "/", nil) }},
		{"library", LibraryHandler(store, cfg), func() *http.Request { return iphoneLibraryRequest(moviesID) }},
		{"item", ItemHandler(store, cfg), func() *http.Request { return iphoneItemRequest(seriesID) }},
		{"settings", SettingsPageHandlerWithStore(store, cfg), func() *http.Request { return httptest.NewRequest("GET", "/web/settings", nil) }},
	}
	for _, p := range pages {
		body := serveIPhone(t, p.handler, p.req())
		for _, want := range webAppTags {
			if !strings.Contains(body, want) {
				t.Errorf("%s: iPhone render missing web-app tag %q", p.name, want)
			}
		}
	}
	// The boundary: an unstamped render (the 8096
	// door) carries none of the web-app tags.
	plain := servePlain(t, HomeHandler(store, cfg), httptest.NewRequest("GET", "/", nil))
	for _, tag := range webAppTags {
		if strings.Contains(plain, tag) {
			t.Errorf("unstamped render carries the iPhone web-app tag %q", tag)
		}
	}

	// The manifest itself, through the same static
	// handler that serves it in production.
	mreq := httptest.NewRequest("GET", "/static/manifest.json", nil)
	mreq.SetPathValue("path", "manifest.json")
	mrec := httptest.NewRecorder()
	StaticHandler()(mrec, mreq)
	if mrec.Code != 200 {
		t.Fatalf("manifest status = %d, want 200", mrec.Code)
	}
	if ct := mrec.Header().Get("Content-Type"); ct != "application/manifest+json" {
		t.Errorf("manifest Content-Type = %q, want application/manifest+json", ct)
	}
	var manifest struct {
		Name            string `json:"name"`
		ShortName       string `json:"short_name"`
		Display         string `json:"display"`
		StartURL        string `json:"start_url"`
		BackgroundColor string `json:"background_color"`
		ThemeColor      string `json:"theme_color"`
		Icons           []struct {
			Src   string `json:"src"`
			Sizes string `json:"sizes"`
			Type  string `json:"type"`
		} `json:"icons"`
	}
	if err := json.Unmarshal(mrec.Body.Bytes(), &manifest); err != nil {
		t.Fatalf("manifest does not parse: %v", err)
	}
	if manifest.Name != "GoFin" || manifest.ShortName != "GoFin" {
		t.Errorf("manifest name/short_name = %q/%q, want GoFin/GoFin", manifest.Name, manifest.ShortName)
	}
	if manifest.Display != "standalone" {
		t.Errorf("manifest display = %q, want standalone", manifest.Display)
	}
	if manifest.StartURL != "/" {
		t.Errorf("manifest start_url = %q, want / (the iPhone face's home)", manifest.StartURL)
	}
	// The face's own colours, read from its styles:
	// the body's declared background-color and the
	// gradient's top stop.
	if manifest.BackgroundColor != "#04182b" {
		t.Errorf("manifest background_color = %q, want #04182b", manifest.BackgroundColor)
	}
	if manifest.ThemeColor != "#0d4266" {
		t.Errorf("manifest theme_color = %q, want #0d4266", manifest.ThemeColor)
	}
	wantIcons := map[string]string{
		"180x180": "/static/icon-180-v2.png",
		"192x192": "/static/icon-192-v2.png",
		"512x512": "/static/icon-512-v2.png",
	}
	if len(manifest.Icons) != len(wantIcons) {
		t.Errorf("manifest carries %d icons, want %d", len(manifest.Icons), len(wantIcons))
	}
	for _, icon := range manifest.Icons {
		if want, ok := wantIcons[icon.Sizes]; !ok || icon.Src != want || icon.Type != "image/png" {
			t.Errorf("manifest icon = %+v, want sizes/src/type from %v", icon, wantIcons)
		}
	}

	// The touch icon: a real PNG at 180×180, served
	// as image/png.
	ireq := httptest.NewRequest("GET", "/static/icon-180-v2.png", nil)
	ireq.SetPathValue("path", "icon-180-v2.png")
	irec := httptest.NewRecorder()
	StaticHandler()(irec, ireq)
	if irec.Code != 200 {
		t.Fatalf("touch icon status = %d, want 200", irec.Code)
	}
	if ct := irec.Header().Get("Content-Type"); ct != "image/png" {
		t.Errorf("touch icon Content-Type = %q, want image/png", ct)
	}
	pcfg, err := png.DecodeConfig(bytes.NewReader(irec.Body.Bytes()))
	if err != nil {
		t.Fatalf("touch icon does not decode as PNG: %v", err)
	}
	if pcfg.Width != 180 || pcfg.Height != 180 {
		t.Errorf("touch icon is %dx%d, want 180x180", pcfg.Width, pcfg.Height)
	}
}

// WO 036: the item page's actions row — the
// finished checkmark ahead of the two thumbs, in
// the face's round icon-button language. The
// checkmark's state is the record's Played flag:
// lit (accent-filled) and pressed when the title
// stands finished, outline and quiet at rest. The
// thumbs beside it read the same record's Likes,
// as they always have.
func TestIPhoneItemPageFinishedCheckmark(t *testing.T) {
	store, movieID := castStore(t, 6)

	body := serveIPhone(t, ItemHandlerWithUserData(store, testConfig(t), func(string) ItemUserData {
		return ItemUserData{PlaybackPositionTicks: 1230000000}
	}), iphoneItemRequest(movieID))
	if !strings.Contains(body, `<div class="actionsrow">`) {
		t.Fatal("iPhone item page carries no actions row")
	}
	fin := strings.Index(body, `data-finished`)
	up := strings.Index(body, `data-like`)
	down := strings.Index(body, `data-dislike`)
	if fin < 0 || up < 0 || down < 0 {
		t.Fatalf("actions row missing a control: finished %d, up %d, down %d", fin, up, down)
	}
	if !(fin < up && up < down) {
		t.Error("checkmark does not stand ahead of the thumbs")
	}
	if !strings.Contains(body, `data-finished aria-label="Mark finished" aria-pressed="false"`) {
		t.Error("unplayed item's checkmark is not at rest")
	}
	if strings.Contains(body, `finbtn on" data-finished`) {
		t.Error("unplayed item's checkmark renders lit")
	}
	if !strings.Contains(body, `"/Users/" + userId + "/PlayedItems/" + itemId`) {
		t.Error("checkmark is not wired to the PlayedItems routes")
	}

	// A played record lights the check and presses
	// it; a recorded up lights the thumb beside it.
	up2 := true
	body = serveIPhone(t, ItemHandlerWithUserData(store, testConfig(t), func(string) ItemUserData {
		return ItemUserData{PlaybackPositionTicks: 1230000000, Played: true, Likes: &up2}
	}), iphoneItemRequest(movieID))
	if !strings.Contains(body, `finbtn on" data-finished`) ||
		!strings.Contains(body, `data-finished aria-label="Mark finished" aria-pressed="true"`) {
		t.Error("played item's checkmark does not stand lit")
	}
	if !strings.Contains(body, `infobtn on" data-like`) {
		t.Error("recorded thumbs up does not light beside the checkmark")
	}
}

// WO 056 — the home page's Continue Watching row:
// the clock view's settled set (part-watched titles
// first, then the next unwatched episode of a series
// in progress) in the face's slide shape. A card is a
// button carrying the row's play facts — a tap plays
// on the spot, as the clock view's tap does — never
// a link, and Recently Added never stands.
func TestIPhoneHomeContinueWatching(t *testing.T) {
	moviesLib := &model.Item{ID: "lib-movies", Name: "Movies", Type: model.KindCollectionFolder, CollectionType: model.CollectionMovies, IsFolder: true}
	showsLib := &model.Item{ID: "lib-shows", Name: "Shows", Type: model.KindCollectionFolder, CollectionType: model.CollectionTVShows, IsFolder: true}
	movie := &model.Item{ID: "m-1", Name: "Half Watched Film", Type: model.KindMovie, ParentID: "lib-movies", Container: "mp4",
		MediaSources: []model.MediaSource{{ID: "ms-m1", MediaStreams: []model.MediaStream{{Type: "Video", Codec: "h264"}}}}}
	series := &model.Item{ID: "s-1", Name: "The Show", Type: model.KindSeries, ParentID: "lib-shows"}
	season := &model.Item{ID: "s-1-s1", Name: "Season 1", Type: model.KindSeason, ParentID: "s-1"}
	one, two := 1, 2
	ep1 := &model.Item{ID: "s-1-e1", Name: "First", Type: model.KindEpisode, ParentID: "s-1-s1", SeasonID: "s-1-s1", SeriesID: "s-1", SeriesName: "The Show", ParentIndexNumber: &one, IndexNumber: &one,
		MediaSources: []model.MediaSource{{ID: "ms-e1", MediaStreams: []model.MediaStream{{Type: "Video", Codec: "h264"}}}}}
	ep2 := &model.Item{ID: "s-1-e2", Name: "Second", Type: model.KindEpisode, ParentID: "s-1-s1", SeasonID: "s-1-s1", SeriesID: "s-1", SeriesName: "The Show", ParentIndexNumber: &one, IndexNumber: &two,
		MediaSources: []model.MediaSource{{ID: "ms-e2", MediaStreams: []model.MediaStream{{Type: "Video", Codec: "hevc"}}}}}
	store := catalog.New("")
	if err := store.Replace(
		[]*model.Item{moviesLib, showsLib},
		[]*model.Item{movie, series, season, ep1, ep2},
	); err != nil {
		t.Fatal(err)
	}
	userData := func(itemID string) ItemUserData {
		if itemID == "s-1-e1" {
			return ItemUserData{Played: true}
		}
		return ItemUserData{}
	}
	resume := func() []ResumeEntry {
		return []ResumeEntry{{Item: movie, PlaybackPositionTicks: 600_000_000}}
	}

	body := serveIPhone(t, HomeHandlerWithUserData(store, testConfig(t), userData, resume), httptest.NewRequest("GET", "/", nil))
	if !strings.Contains(body, "<h2>Continue Watching</h2>") {
		t.Error("iPhone home carries no Continue Watching heading")
	}
	if strings.Contains(body, "Recently Added") {
		t.Error("iPhone home still carries Recently Added")
	}
	movieAt := strings.Index(body, `<button type="button" class="card" data-unfinished-row data-item-id="m-1"`)
	epAt := strings.Index(body, `<button type="button" class="card" data-unfinished-row data-item-id="s-1-e2"`)
	if movieAt < 0 || epAt < 0 {
		t.Fatal("Continue Watching row is missing its cards")
	}
	if movieAt > epAt {
		t.Error("Continue Watching row order: the part-watched title must lead the next episode")
	}
	if !strings.Contains(body, `data-resume-ticks="600000000"`) {
		t.Error("the part-watched card does not carry its resume point")
	}
	if !strings.Contains(body, `id="player-slot"`) || !strings.Contains(body, `querySelectorAll("[data-unfinished-row]")`) {
		t.Error("the home page does not carry the Continue Watching player")
	}
}

// WO 057 — the poster standard completes: the series
// and season (episodes) header posters wear the
// browse size (the std hero), while an episode's own
// page keeps the small hero and episode row
// thumbnails stay small.
func TestIPhonePosterStandardHeroes(t *testing.T) {
	store, _, _, seriesID := tvFixtureStore(t)
	series := serveIPhone(t, ItemHandler(store, testConfig(t)), iphoneItemRequest(seriesID))
	if !strings.Contains(series, `<div class="detail-hero std">`) {
		t.Error("series page hero does not wear the poster standard")
	}
	season := serveIPhone(t, ItemHandler(store, testConfig(t)), iphoneItemRequest("season-01"))
	if !strings.Contains(season, `<div class="detail-hero std">`) {
		t.Error("season (episodes) page hero does not wear the poster standard")
	}
	episode := serveIPhone(t, ItemHandler(store, testConfig(t)), iphoneItemRequest("ep-1-1"))
	if !strings.Contains(episode, `<div class="detail-hero std">`) {
		t.Error("episode page hero does not wear the poster standard — the two-size law leaves no third size (WO 059 audit, Nov 29)")
	}
}
