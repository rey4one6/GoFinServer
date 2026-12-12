package webui

import (
	"strings"
	"testing"
)

// Phase 2ay — the settled Look Preview is the bible.
// The preview was settled on 2026-11-25 ("perfect
// now") with three nitpick fixes over the v0.44 look,
// and the standing rule is that the build matches it
// exactly: if it doesn't look like the preview, it's
// wrong. These pins hold the three fixes — and one
// further difference the page-by-page diff found — in
// the rendered pages:
//
//  1. One click opens, same as Enter — the home shelf
//     posters are click targets that open their library
//     (the menu half of the fix, the two-press touch
//     interception's retirement, is pinned in
//     webui_test.go's TestPhoneMenuTapOpensInOnePress).
//  2. The first cast picture sits flush left under the
//     Cast title: a hidden paging arrow takes no space,
//     and a shown back arrow stands in the gutter, so
//     the row itself never shifts right.
//  3. No top fade on the library list: the list window's
//     mask fades the bottom edge only.
//
// The extra port: the series page's back line names the
// level — a bold "← Seasons" at the episodes level —
// as the preview's series screen wears it.

// Fix 3: the list window's mask is the preview's —
// solid at the top, dissolving only at the bottom.
func TestPreviewListWindowBottomFadeOnly(t *testing.T) {
	store, movieID := castStore(t, 6)
	body := renderItemPage(t, store, movieID)
	for _, want := range []string{
		`-webkit-mask-image: linear-gradient(180deg, #000, #000 93%, transparent);`,
		`mask-image: linear-gradient(180deg, #000, #000 93%, transparent);`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("list window missing the preview's bottom-only fade %q", want)
		}
	}
	// The two-edge fade the preview retired is gone.
	if strings.Contains(body, `linear-gradient(180deg, transparent, #000 7%, #000 93%, transparent)`) {
		t.Error("list window still wears the retired top fade")
	}
}

// Fix 2: on the wide faces the off arrow takes no
// space and the band pulls into the gutter by exactly
// the arrow and its gap, so the first card stands
// flush under the Cast title at every page — while
// the shared slot rule stands for the phone face.
func TestPreviewCastFlushLeft(t *testing.T) {
	store, movieID := castStore(t, 12)
	body := renderItemPage(t, store, movieID)

	start := strings.Index(body, `<style id="gofin-item-styles">`)
	if start < 0 {
		t.Fatal("item page ships no gofin-item-styles block")
	}
	end := strings.Index(body[start:], "</style>")
	if end < 0 {
		t.Fatal("item styles block is not closed")
	}
	block := body[start : start+end]
	for _, want := range []string{
		// A hidden paging arrow takes no space.
		`.cast-nav.off { display: none; }`,
		// The shown back arrow stands in the gutter:
		// the band pulls left by the arrow (2em) and
		// its gap (.6em) — the first card never moves.
		`.cast-band:has([data-cast-prev]:not(.off)) { margin-left: -2.6em; }`,
		// The TV face's own arrow and gap, same rule.
		`html.tv .cast-band:has([data-cast-prev]:not(.off)) { margin-left: calc(-2em - 1cqw); }`,
	} {
		if !strings.Contains(block, want) {
			t.Errorf("item styles block missing flush-left rule %q", want)
		}
	}
	// The flush-left rules sit inside the wide-face
	// gate, like every cast rule in the block.
	gate := strings.Index(block, `@media (min-width: 761px) {`)
	flush := strings.Index(block, `.cast-nav.off { display: none; }`)
	if gate < 0 || flush < gate {
		t.Error("a flush-left cast rule sits outside the min-width gate")
	}
	// The shared slot rule stands untouched beneath:
	// the phone face (and any face the page-local
	// block does not reach) keeps the arrow's slot.
	if !strings.Contains(body, `.cast-nav.off { opacity: 0; pointer-events: none; }`) {
		t.Error("the shared slot-keeping off rule is gone — the phone face lost its cast geometry")
	}
}

// Fix 1, the shelf half: the home posters carry the
// pointer and a click delegation that opens the
// library whose shelf was clicked — the preview's own
// mechanism, mapped off the menu rows' library hrefs.
func TestPreviewHomeTilesOpenLibrary(t *testing.T) {
	body := renderHome(t)
	for _, want := range []string{
		// The hand says pressable, as the preview's
		// tiles do.
		`.home-tile { cursor: pointer; }`,
		// The delegation: side → tile → its set → the
		// set's library, opened in the same press.
		`side.addEventListener("click", function (e) {`,
		`e.target.closest(".home-tile")`,
		`tile.closest("[data-preview-set]")`,
		`bySet[a.getAttribute("data-preview")] = href;`,
		`var href = bySet[set.getAttribute("data-preview-set")];`,
		`if (href) window.location.href = href;`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("home page missing tile-open wiring %q", want)
		}
	}
	// Only library rows enter the map: the Settings
	// row's href is the settings page, and the map's
	// gate is the library path itself.
	if !strings.Contains(body, `if (href.indexOf("/web/library/") === 0) {`) {
		t.Error("tile-open map is not gated to library rows")
	}
}

// WO 011: the play screen is the settled preview's
// #scr-play, copied — a fullscreen black surface, the
// small Playing/Paused label top-left, and along the
// bottom over the preview's gradient scrim the title,
// the thin progress bar and the time. The bar's values
// are the preview's own: track rgba(255,255,255,.22)
// at .22em, fill SOLID WHITE #fff (the ruling
// over the mock's earlier blue), the scrim gradient
// unchanged. The preview only mocks the screen; the
// build's controls are real (pinned in
// play_screen_test.go) — the LOOK is what must match
// here, value for value.
func TestPreviewPlayScreenParity(t *testing.T) {
	store, movieID := testStore(t)
	body := renderItemPage(t, store, movieID)
	for _, want := range []string{
		// The screen: its own fullscreen surface.
		`.play-screen { position: fixed; inset: 0; z-index: 300; background: #000; }`,
		`.play-box {`,
		// The bottom bar over the preview's scrim.
		`background: linear-gradient(180deg, transparent, rgba(2, 12, 18, .78) 40%);`,
		// The thin track: the preview's height and
		// faint white.
		`height: .22em; padding: .5em 0; margin: -.5em 0;`,
		`background: rgba(255, 255, 255, .22); background-clip: content-box;`,
		// The track's sizing (Phase 2br): content-box,
		// or the page's global border-box folds the
		// hit-area padding into the .22em height and
		// the visible strip computes to zero.
		`box-sizing: content-box;`,
		// The fill: solid white, the preview's exact
		// rule.
		`.play-box .pb-fill { height: 100%; width: 0%; background: #fff; border-radius: 99px; transition: width .3s linear; }`,
		// The state label, top-left, the preview's
		// colour and weight.
		`font-size: max(10px, 1.15cqw); color: rgba(255, 255, 255, .85); font-weight: 300;`,
		// The transcode note stands on the play
		// screen, above the bar, hidden until the
		// swap runs.
		`.play-box .playnote {`,
		`.play-box .playnote.on { display: block; }`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("item page play screen missing the preview's %q", want)
		}
	}
	// No blue anywhere on the play screen: the retired
	// Selected-blue fill does not survive in the block.
	if strings.Contains(body, `.pb-fill { height: 100%; width: 0%; background: var(--sel)`) {
		t.Error("play screen fill still wears the retired Selected blue")
	}
}

// The extra port: swapLevel keeps the series page's
// back line wearing the level — the server's own words
// restored at the seasons level, the preview's bold
// "← Seasons" at the episodes level.
func TestPreviewSeriesBacklinkNamesLevel(t *testing.T) {
	store, _, _, seriesID := tvFixtureStore(t)
	body := renderItemPage(t, store, seriesID)
	for _, want := range []string{
		// The seasons-level words are captured before
		// the first swap, verbatim.
		`if (backLink) backLinkHTML = backLink.innerHTML;`,
		// The episodes level wears the preview's line.
		`backLink.innerHTML = win.getAttribute("data-level") === "episodes"`,
		`? "<b>← Seasons</b>" : backLinkHTML;`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("series page missing backlink level wiring %q", want)
		}
	}
}
