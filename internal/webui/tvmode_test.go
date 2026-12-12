package webui

import (
	"fmt"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"gofin/internal/catalog"
	"gofin/internal/model"
)

// Phase 2tv — TV scale; Phase 2bt (WO 017) removed
// the user-agent detector: TV scale is the browser's
// stored word alone. What this file still pins: the
// TV face's styles, the Settings override's shape,
// and the phase's proof gate: with TV mode off, the
// pages render byte-for-byte the baseline
// the goldens under testdata/tv_golden pin (rendered with
// these same fixtures; the lane's additions strip out
// cleanly). The goldens began as renders of the pre-phase
// tree; at the Phase 2as consolidation they were
// regenerated from the merged tree, because Phase 2ar
// legitimately changed the shared driver and the series
// rows on every face — see TestTVOffByteIdentity.

// tvFixtureStore builds the identity fixtures by hand —
// fixed IDs, no scanning, so two runs on two trees render
// the same bytes: a Movies library with six films (odd
// ones carry a poster, even ones ride the placeholder)
// and a Shows library with one two-season series.
func tvFixtureStore(t *testing.T) (*catalog.Store, string, string, string) {
	t.Helper()
	moviesLib := &model.Item{ID: "lib-movies", Name: "Movies", Type: model.KindCollectionFolder, CollectionType: model.CollectionMovies, IsFolder: true, ChildCount: 6}
	showsLib := &model.Item{ID: "lib-shows", Name: "Shows", Type: model.KindCollectionFolder, CollectionType: model.CollectionTVShows, IsFolder: true, ChildCount: 1}
	var items []*model.Item
	for i := 1; i <= 6; i++ {
		m := &model.Item{
			ID: fmt.Sprintf("movie-%02d", i), Name: fmt.Sprintf("Film %02d", i),
			Type: model.KindMovie, MediaType: "Video", ParentID: "lib-movies",
			ProductionYear: 2000 + i, RunTimeTicks: int64(i) * 600_000_000,
			CommunityRating: 7.5, Genres: []string{"Drama"},
		}
		if i%2 == 1 {
			m.Images = []model.ImageRef{{Type: model.ImagePrimary, Path: "/posters/film.jpg"}}
		}
		items = append(items, m)
	}
	series := &model.Item{
		ID: "show-01", Name: "The Fixture Show", Type: model.KindSeries, MediaType: "Video",
		ParentID: "lib-shows", ProductionYear: 2019, CommunityRating: 8.5,
		Genres: []string{"Drama"}, ChildCount: 2,
		Images: []model.ImageRef{{Type: model.ImagePrimary, Path: "/posters/show.jpg"}},
	}
	items = append(items, series)
	for s := 1; s <= 2; s++ {
		seasonID := fmt.Sprintf("season-%02d", s)
		sn := s
		season := &model.Item{
			ID: seasonID, Name: fmt.Sprintf("Season %d", s), Type: model.KindSeason,
			ParentID: "show-01", SeriesID: "show-01", IndexNumber: &sn, ChildCount: 3,
			Images: []model.ImageRef{{Type: model.ImagePrimary, Path: "/posters/season.jpg"}},
		}
		items = append(items, season)
		for e := 1; e <= 3; e++ {
			en := e
			items = append(items, &model.Item{
				ID: fmt.Sprintf("ep-%d-%d", s, e), Name: fmt.Sprintf("Episode %d", e),
				Type: model.KindEpisode, MediaType: "Video", ParentID: seasonID,
				SeasonID: seasonID, SeriesID: "show-01",
				ParentIndexNumber: &sn, IndexNumber: &en,
				ProductionYear: 2019, RunTimeTicks: 1_500_000_000,
			})
		}
	}
	store := catalog.New("")
	if err := store.Replace([]*model.Item{moviesLib, showsLib}, items); err != nil {
		t.Fatal(err)
	}
	return store, "lib-movies", "lib-shows", "show-01"
}

// TestTVScaleIsStoredWordOnly pins Phase 2bt
// (WO 017): the shipped head script turns TV
// scale on for the stored word "always" and
// nothing else — no user-agent matching, no
// vendor bridges, no token list. A browser
// with nothing stored starts on the regular
// face.
func TestTVScaleIsStoredWordOnly(t *testing.T) {
	store, _ := testStore(t)
	req := httptest.NewRequest("GET", "/", nil)
	rec := httptest.NewRecorder()
	HomeHandler(store, testConfig(t))(rec, req)
	body := rec.Body.String()
	if !strings.Contains(body, `stored === "always"`) {
		t.Error("head script does not key TV scale to the stored word alone")
	}
	for _, banned := range []string{
		"uaMatch",
		"bridgePresent",
		"navigator.userAgent",
		"{{tvtokens}}",
		"var TOKENS",
	} {
		if strings.Contains(body, banned) {
			t.Errorf("head script still carries detector piece %q", banned)
		}
	}
}

// TestTVModeStyles pins the TV face's load-bearing
// rules on a cast page (5, 6 and 12 members — the band
// geometry the proof walks), and the phase's negative
// space: no width breakpoint anywhere in the TV block,
// and the non-TV cast rectangle untouched beneath it.
func TestTVModeStyles(t *testing.T) {
	for _, n := range []int{5, 6, 12} {
		store, movieID := castStore(t, n)
		body := renderItemPage(t, store, movieID)
		for _, want := range []string{
			// The root step: ≈32px at 1080p viewport
			// height, the 28px floor beneath it.
			`html.tv { font-size: clamp(28px, 2.96vh, 44px); }`,
			// The safe frame's top inset.
			`html.tv header { padding-top: 5vh; }`,
			// Square cast: 1:1, one size in the band —
			// the full 13cqw rung since Phase 2aw (the
			// window pays for it, four at a time).
			`html.tv .cast-face { width: 13cqw; aspect-ratio: 1 / 1; }`,
			`html.tv .cast-person { width: 13cqw; }`,
			// The browse list's words at the TV floor.
			`html.tv .v51-row .r-title { font-size: 1.06rem; }`,
			`html.tv .v51-row .r-sub { font-size: max(28px, .88rem); }`,
			// Home: slim rail, stacked shelves, five across.
			`html.tv .home-menu { flex-basis: 19%; }`,
			`html.tv .home-preview[hidden] { display: block; }`,
			`html.tv .home-tile { width: 18%; }`,
			`.home-tile.tv-tile { display: none; }`,
			`html.tv .home-tile.tv-tile { display: block; }`,
		} {
			if !strings.Contains(body, want) {
				t.Errorf("cast of %d: page missing TV style %q", n, want)
			}
		}
		// The TV block carries no media query at all —
		// nothing in it is gated on a width.
		start := strings.Index(body, `<style id="gofin-tv-styles">`)
		if start < 0 {
			t.Fatalf("cast of %d: TV style block not found", n)
		}
		end := strings.Index(body[start:], "</style>")
		if end < 0 {
			t.Fatalf("cast of %d: TV style block not found", n)
		}
		end += start
		if strings.Contains(body[start:end], "@media") {
			t.Errorf("cast of %d: TV style block is gated on a media query", n)
		}
		// Underneath, the standing face keeps its 2:3
		// rectangles exactly (Phase 2aq's pins).
		if !strings.Contains(body, `width: 6.6em; aspect-ratio: 2 / 3; border-radius: .28rem; object-fit: cover;`) {
			t.Errorf("cast of %d: the non-TV cast rectangle changed", n)
		}
	}
}

// TestTVSettingsOverride pins the Display control: the
// three-state select, outside the server form's fields,
// wired to the detector's key and its re-resolve hook.
func TestTVSettingsOverride(t *testing.T) {
	cfg := testConfig(t)
	req := httptest.NewRequest("GET", "/web/settings", nil)
	rec := httptest.NewRecorder()
	SettingsPageHandler(cfg)(rec, req)
	if rec.Code != 200 {
		t.Fatalf("settings status = %d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		`<select id="tv_mode">`,
		`<option value="always">Always TV scale</option>`,
		`<option value="never">Never TV scale</option>`,
		`window.localStorage.setItem(KEY, sel.value)`,
		`window.__gofinTV.reapply()`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("settings page missing TV override piece %q", want)
		}
	}
	// Phase 2bt (WO 017): Auto is gone — no third
	// option, no detection report.
	for _, banned := range []string{
		`value="auto"`,
		`id="tv-detected"`,
		`__gofinTV.detected`,
	} {
		if strings.Contains(body, banned) {
			t.Errorf("settings page still carries the removed Auto piece %q", banned)
		}
	}
	// The control is per-browser state: it carries no
	// name, so the settings form never submits it.
	if strings.Contains(body, `name="tv_mode"`) {
		t.Error("the TV override select carries a form name — it would be submitted as a server setting")
	}
}

// stripTVHead removes the phase's head block — the
// tv-styles element through the tv-script element's
// close, plus the newline that follows — the exact
// inverse of the block's insertion into each page's
// head. (Element IDs are the anchors: html/template
// strips comments, so comment sentinels would not
// survive the render this strips.)
func stripTVHead(s string) string {
	const start = `<style id="gofin-tv-styles">`
	i := strings.Index(s, start)
	if i < 0 {
		return s
	}
	j := strings.Index(s[i:], "</script>")
	if j < 0 {
		return s
	}
	j += i + len("</script>")
	s = s[:i] + s[j:]
	if i < len(s) && s[i] == '\n' {
		s = s[:i] + s[i+1:]
	}
	return s
}

// stripTVTiles removes the home preview tiles past the
// third (the tv-tile pair the wide faces park), each with
// the newline and indent that precede it — the exact
// inverse of their rendering.
func stripTVTiles(s string) string {
	const marker = `<div class="home-tile tv-tile">`
	for {
		i := strings.Index(s, marker)
		if i < 0 {
			return s
		}
		start := i
		for start > 0 && (s[start-1] == ' ' || s[start-1] == '\t') {
			start--
		}
		if start > 0 && s[start-1] == '\n' {
			start--
		}
		depth := 0
		j := i
		for j < len(s) {
			if strings.HasPrefix(s[j:], "</div>") {
				depth--
				j += len("</div>")
				if depth == 0 {
					break
				}
			} else if strings.HasPrefix(s[j:], "<div") {
				depth++
				j += len("<div")
			} else {
				j++
			}
		}
		// The range body trails each tile with a newline
		// and indent before {{end}}; that chunk is part of
		// the stripped tile's iteration too.
		if j < len(s) && s[j] == '\n' {
			j++
			for j < len(s) && (s[j] == ' ' || s[j] == '\t') {
				j++
			}
		}
		s = s[:start] + s[j:]
	}
}

// TestTVOffByteIdentity is the phase's proof gate: with
// TV mode off (the class is a browser-side act; the
// server render is the same bytes either way), home,
// library, item and series pages — the phase's additions
// stripped — are byte-for-byte the baseline the goldens
// pin. The goldens were first rendered from the
// pre-phase tree with these same fixtures; at the Phase
// 2as consolidation they were regenerated from the
// merged tree's own TV-off renders, because Phase 2ar
// (merged alongside) legitimately changed the shared
// v51 driver (its data-pane-poster preference) on every
// page and the series page's episode rows (the
// data-pane-poster attributes) on all faces. The
// regeneration was audited line-by-line against the old
// goldens: those two 2ar deltas are the only differences.
// What this test pins now is the consolidated meaning:
// TV mode's own additions — the head block and the
// parked shelf tiles — change nothing when TV mode is
// off; the baseline they strip down to is the merged
// build's own rendering, 2ar included.
//
// Phase 2aw regenerated all four goldens from its lane
// tree: the cast driver in the shared scripts now reads
// its page size off the TV class (the three-line delta
// every page carries), and the item template grew its
// page-local cast-growth style block (item and series
// goldens only). The audited diff is those two deltas
// and nothing else; it is recorded in the phase's
// handover.
//
// WO 011 regenerated the item and series goldens: the
// item template's player was rebuilt whole — the
// embedded #player-slot and its script are gone, a
// hidden play config and the fullscreen play screen
// (page-local styles + a rewritten player script) stand
// in their place. Home and library renders are
// untouched, so their goldens stand.
//
// Phase 2bn regenerated the item and series goldens
// again: the play config gained data-runtime-ticks
// and the player script gained mediaDuration (the
// bar's duration fallback for transcodes). The
// audited diff is those deltas and nothing else.
//
// Phase 2bo regenerated them once more for a single
// figure: the play screen chrome's fade fuse,
// 2600 → 5000 in the player script.
//
// Phase 2bp (WO 016) regenerated all four: the
// header's corner Settings link is deleted from
// every page of the desktop face — the audited
// diff is that one line per page and nothing else.
//
// Phase 2bq regenerated item and series: the play
// screen's mount moved out of .wrap to body level
// (the fixed screen was sizing to the container's
// page-tall box, its bottom cluster below the
// visible edge). The audited diff is the mount
// line's relocation and nothing else.
//
// Phase 2br regenerated them again for one
// property: box-sizing: content-box on the play
// screen's seek track (under the global border-box
// its visible strip computed to zero height).
//
// Phase 2bx regenerated all four: the logo
// lockup replaces the drawn fin + wordmark in the
// header brand (and the home settings panel's), the
// favicon becomes the served mark (/static/icon-192.png),
// and two brandlogo CSS rules land. The audited diff
// is those deltas and nothing else.
//
// Phase 2cb regenerated all four: the brand is the
// drawn lockup again (Selected-blue fin + wave +
// wordmark, inline) in place of the photo raster's
// <img>, and the raster's two CSS rules leave. The
// audited diff is those deltas and nothing else.
//
// // Phase 2ca regenerated all four for one string:
// the brand lockup's src gains ?v=2 — the versioned
// address defeats the static handler's 24h cache,
// which was serving phones the pre-transparency
// (solid) logo after 2by shipped. The audited diff
// is the src lines and nothing else.
//
// // Phase 2bz regenerated all four again: the browse
// window gains 4% right padding (pop room), an
// .at-end rule that lifts its fade at the list's end,
// the narrow-layout window rule zeroing the padding
// back out, and the driver's two at-end toggles
// (apply()'s rows math + the free-scroll listener).
// The audited diff is those deltas and nothing else.
//
// WO 036 regenerated item and series: the detail
// actions gain the finished checkmark ahead of the
// thumbs (one button line, item golden only — the
// series render carries no playable actions row)
// and the shared player script gains the finished
// toggle's driver (the button lookup + the
// PlayedItems wiring, both goldens). The audited
// diff is those deltas and nothing else. Home and
// library renders are untouched, so their goldens
// stand.
//
// WO 048 (Phase 2ck) regenerated item and series:
// the player note stops being a transcode warning
// and becomes a two-state status — "Direct play",
// or "Transcoding · <source codec>" — painted by
// paintPlayNote at build and at the fallback swap.
// The audited diff is those deltas and nothing
// else. Home and library renders are untouched,
// so their goldens stand.
//
// WO 051 (Phase 2cn) regenerated all four: the
// poster boxes stand at exactly 2/3 (the OSMC
// frame's 405/600 is gone) and posterurl asks for
// the standard poster rendition (maxWidth=500&
// maxHeight=750) instead of the full original. The
// audited diff is those two deltas and nothing else.
//
// WO 051 (Phase 2cp) regenerated home, library and
// item: an artwork-less item's slot now asks the
// server (whose default poster answers) instead of
// composing the face's rail-ph placeholder — home's
// Film 02 tile, library's three bare rows'
// data-poster, item's cast-film rail. The audited
// diff is those flips and nothing else; series is
// unchanged.
//
// Phase 2cq (WO 051 round 4) regenerated all four:
// the rail takes the TV app's Mechanism-A pins —
// min-width: 0 on .rail, flex: none on .rail-poster —
// so this face's poster box is its basis by
// construction, not by the accident of its text
// wrapping. The audited diff is those two deltas
// (and the pins' comment) and nothing else.
//
// Phase 2cr (WO 052) regenerated all four: the
// under-poster zone carries the badge row now — the
// badge CSS, the rail-under markup (the driver's
// data-rail-under), the rows' hidden row-badges spans,
// the driver's badge fill in place of the name/sub
// text fill, and the item page's detail rail-under
// standing empty of its old title/meta line (the
// fixture items carry no probed facts). The audited
// diff is those deltas and nothing else.
//
// WO 052 fix regenerated all four: the rail-under's
// badge row takes the pane's scale (font-size: .66em
// on .rail-under .badge-row) so the widest honest row
// stands inside the rail instead of spilling past it.
// The audited diff is that one rule and nothing else.
//
// WO 053 regenerated item and series: the player's
// bar gains a CC pill after the time (when the file
// carries text subtitle streams) and the track
// panel anchored above it, both driving the page's
// one subChoice through applySubs — the detail
// menu's own mechanism, reachable mid-play. The
// audited diff is pure additions (the pill/panel
// CSS, the build in buildPlayer, the helpers and
// their key/click drivers, the teardown nulls, and
// paintSubChoice's paintCC call) and nothing else.
// Home and library renders are untouched, so their
// goldens stand.
//
// WO 052 integration regenerated all four: the badge
// logos are the vendors' own sourced artwork now
// (Wikimedia Commons vendor SVGs — path geometry
// untouched, paint stripped to the row's white; the
// hand-drawn double-D and text wordmarks are gone,
// and the badge CSS loses its text rule), and the
// item page's badge row moved out of the detail rail
// into the right pane (.detail-badges, between the
// actions and the cast — a placement
// correction). The audited diff is those deltas and
// nothing else.
//
// WO 052 redo regenerated all four: the note on the
// right-pane render ("Redo this") sent the detail
// row back — the Atmos lockup at the uniform 2.1em
// logo height towered over the row's type. Each
// lockup now carries its own class and the detail
// CSS sizes it by its main wordmark line against the
// row type's cap height (Atmos .95em, Digital Plus
// 1.55em, Digital 1.4em, dts .9em, dts-HD 1.6em;
// geometry untouched, scale only). And the browse
// rail row's scale dropped .66em → .52em
// ("Scale the Atmos row to fit the pane") so the wide
// sourced Atmos row stands whole inside the rail.
// The audited diff is those deltas and nothing else.
//
// WO 052 placement FINAL + browse sizing regenerated
// all four: the note on the right-pane detail render
// ("Why did you put it above cast. It's supposed to
// be under the poster"), sent the detail badge row
// back into the left rail — .detail-badges stands
// directly under the poster, above the specs, with
// the redo's per-tier wordmark sizing kept; the
// right-pane move is superseded. And on the browse
// shot ("Logos still not scaled properly") the
// browse rows take the detail rule: per-tier
// wordmark sizing first (the rail-under heights),
// then the balanced row scales as one unit — the
// fit scale is .8em now, standing the Atmos row at
// ~315px inside the rail. The audited diff is those
// deltas and nothing else.
//
// WO 052 symbol standard regenerated all four:
// The two-symbol standard was made ecosystem-
// wide — any Dolby format shows ONLY the double-D
// symbol (extracted character-for-character from the
// genuine Atmos artwork's two symbol subpaths), any
// DTS format shows ONLY the current lowercase dts
// wordmark; the tier lockups and their per-tier
// sizing classes are deleted, one 1em sizing rule
// stands for both marks, and the under-poster rows
// are CENTRED under the poster on every surface.
// The TechInfo DTO gains AudioFamily (the family is
// a codec fact — plain TrueHD is Dolby family though
// the tier ladder names no tier for it). The audited
// diff is those deltas and nothing else.
//
// Phase 2cs candidate (WO 053 addendum + caption fix)
// regenerated all four: the detail rail's specs block
// carries the duration only (the codec/dimensions and
// audio lines duplicated the badges — deleted on
// the word) and .rail-specs centres it under
// the centred badge row (align-items:center, all
// four goldens); the item golden's specs div is gone
// outright (its fixture carries no runtime, so the
// trimmed block renders nothing); the item and
// series goldens' player scripts stand non-chosen
// subtitle tracks at "disabled", never "hidden" —
// a hidden track still downloads its WebVTT, and
// that download is a whole-file extraction serialised
// server-side, so a pick queued behind one extraction
// per track (the WO 053 caption fault). The audited
// diff is those deltas and nothing else.
//
// Phase 2da regenerated all four: the brand is the
// fin alone — the wave path leaves every lockup on
// the word ("just the shark fin is the best
// logo everywhere"). The audited diff is the wave
// path's removal from the one brand line each
// golden carries, and nothing else.
//
// Phase 2dc regenerated all four for one string: the
// favicon href moves to /static/icon-192-v2.png —
// the install icons serve at versioned paths so no
// stale cached copy (iOS kept handing out the
// fin+wave render from the old URL) can be served
// again. The audited diff is that href and nothing
// else.
func TestTVOffByteIdentity(t *testing.T) {
	store, moviesID, _, seriesID := tvFixtureStore(t)
	cfg := testConfig(t)
	pages := map[string]string{}
	{
		req := httptest.NewRequest("GET", "/", nil)
		rec := httptest.NewRecorder()
		HomeHandler(store, cfg)(rec, req)
		if rec.Code != 200 {
			t.Fatalf("home status = %d", rec.Code)
		}
		pages["home"] = rec.Body.String()
	}
	{
		req := httptest.NewRequest("GET", "/web/library/"+moviesID, nil)
		req.SetPathValue("libraryId", moviesID)
		rec := httptest.NewRecorder()
		LibraryHandler(store, cfg)(rec, req)
		if rec.Code != 200 {
			t.Fatalf("library status = %d", rec.Code)
		}
		pages["library"] = rec.Body.String()
	}
	cast, movieID := castStore(t, 12)
	pages["item"] = renderItemPage(t, cast, movieID)
	pages["series"] = renderItemPage(t, store, seriesID)

	for name, body := range pages {
		golden, err := os.ReadFile("testdata/tv_golden/" + name + ".html")
		if err != nil {
			t.Fatalf("golden for %s: %v", name, err)
		}
		got := stripTVTiles(stripTVHead(body))
		want := string(golden)
		if got != want {
			at := 0
			for at < len(got) && at < len(want) && got[at] == want[at] {
				at++
			}
			lo := at - 120
			if lo < 0 {
				lo = 0
			}
			hiG := at + 120
			if hiG > len(got) {
				hiG = len(got)
			}
			hiW := at + 120
			if hiW > len(want) {
				hiW = len(want)
			}
			t.Errorf("%s page differs from the pre-phase render at byte %d:\n got: %q\nwant: %q", name, at, got[lo:hiG], want[lo:hiW])
		}
	}
}

// TestPosterBoxesAreTwoThree pins WO 051's box
// standard: every poster box on this face is exactly
// 2/3 — the OSMC frame's 405/600 (0.675) is gone from
// the rendered pages, so an exact-2:3 poster in a
// cover-fit box loses nothing.
func TestPosterBoxesAreTwoThree(t *testing.T) {
	store, _, _, seriesID := tvFixtureStore(t)
	cfg := testConfig(t)
	req := httptest.NewRequest("GET", "/", nil)
	rec := httptest.NewRecorder()
	HomeHandler(store, cfg)(rec, req)
	if rec.Code != 200 {
		t.Fatalf("home status = %d", rec.Code)
	}
	pages := map[string]string{
		"home":   rec.Body.String(),
		"series": renderItemPage(t, store, seriesID),
	}
	for name, body := range pages {
		if strings.Contains(body, "405 / 600") {
			t.Errorf("%s page still carries a 405/600 poster box", name)
		}
		if !strings.Contains(body, "aspect-ratio: 2 / 3") {
			t.Errorf("%s page carries no 2/3 poster box", name)
		}
	}
}

// TestTVHomeShelfCarriesFive pins the data half of the
// home shelf: a library's preview set now renders five
// titles, the last two wearing the tv-tile parking
// class, in the catalog's order.
func TestTVHomeShelfCarriesFive(t *testing.T) {
	store, moviesID, _, _ := tvFixtureStore(t)
	req := httptest.NewRequest("GET", "/", nil)
	rec := httptest.NewRecorder()
	HomeHandler(store, testConfig(t))(rec, req)
	body := rec.Body.String()
	set := previewSetBody(t, body, "lib-"+moviesID)
	if got := strings.Count(set, `<div class="home-tile`); got != 5 {
		t.Errorf("Movies preview set renders %d tiles, want 5", got)
	}
	if got := strings.Count(set, `<div class="home-tile tv-tile">`); got != 2 {
		t.Errorf("Movies preview set renders %d parked tiles, want 2", got)
	}
	fourth := strings.Index(set, "Film 04")
	fifth := strings.Index(set, "Film 05")
	if !(0 <= fourth && fourth < fifth) {
		t.Error("the parked tiles are not the fourth and fifth titles in order")
	}
}
