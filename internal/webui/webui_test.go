package webui

import (
	"fmt"
	"io/fs"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"gofin/internal/catalog"
	"gofin/internal/config"
	"gofin/internal/model"
	"gofin/internal/scan"
)

// phoneFixedWidthRe matches fixed pixel sizes in the phone
// stylesheet block: width / min-width / max-width /
// flex-basis declarations (group 1) and the flex
// shorthand's basis (group 2).
var phoneFixedWidthRe = regexp.MustCompile(`(?:width|min-width|max-width|flex-basis)\s*:\s*(\d+)px|flex:\s*\d+\s+\d+\s+(\d+)px`)

// testStore scans a one-movie library in a temp dir, the same
// shape the server tests use.
func testStore(t *testing.T) (*catalog.Store, string) {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "Render Test Film (2024).mkv")
	if err := os.WriteFile(path, []byte("not really a video"), 0o644); err != nil {
		t.Fatal(err)
	}
	store := catalog.New("")
	sc := scan.NewScanner()
	sc.ProbeMedia = false
	lib, items, err := sc.ScanLibrary(scan.LibraryDef{Name: "Movies", Type: model.CollectionMovies, Path: dir})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Replace([]*model.Item{lib}, items); err != nil {
		t.Fatal(err)
	}
	for _, it := range items {
		if it.Type == model.KindMovie {
			return store, it.ID
		}
	}
	t.Fatal("no movie scanned")
	return nil, ""
}

func testConfig(t *testing.T) *config.Store {
	t.Helper()
	cfg, err := config.Open(filepath.Join(t.TempDir(), "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

// testStoreWithLibraries scans a one-movie library plus an empty
// library, returning the store and both library IDs and the
// movie's ID.
func testStoreWithLibraries(t *testing.T) (*catalog.Store, string, string, string) {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "Render Test Film (2024).mkv")
	if err := os.WriteFile(path, []byte("not really a video"), 0o644); err != nil {
		t.Fatal(err)
	}
	emptyDir := t.TempDir()
	store := catalog.New("")
	sc := scan.NewScanner()
	sc.ProbeMedia = false
	lib, items, err := sc.ScanLibrary(scan.LibraryDef{Name: "Movies", Type: model.CollectionMovies, Path: dir})
	if err != nil {
		t.Fatal(err)
	}
	emptyLib, emptyItems, err := sc.ScanLibrary(scan.LibraryDef{Name: "Empty Shelf", Type: model.CollectionMovies, Path: emptyDir})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Replace([]*model.Item{lib, emptyLib}, append(items, emptyItems...)); err != nil {
		t.Fatal(err)
	}
	for _, it := range items {
		if it.Type == model.KindMovie {
			return store, lib.ID, emptyLib.ID, it.ID
		}
	}
	t.Fatal("no movie scanned")
	return nil, "", "", ""
}

func TestHomeRendersLibraryMenu(t *testing.T) {
	store, _ := testStore(t)
	libID := store.Libraries()[0].ID
	req := httptest.NewRequest("GET", "/", nil)
	rec := httptest.NewRecorder()
	HomeHandler(store, testConfig(t))(rec, req)
	if rec.Code != 200 {
		t.Fatalf("home status = %d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		`data-menu`, `class="home-menu"`,
		"Movies", `href="/web/library/` + libID + `"`,
		// Settings is a menu entry as well as the header link.
		`href="/web/settings"`,
		// The focused library's preview set (Phase 2j): the one
		// library's own movie, under the library's own name.
		`data-preview-set="lib-` + libID + `"`, `class="home-tile"`,
		`<div class="side-label">Movies</div>`,
		// The header mark is the drawn lockup:
		// Selected-blue fin alone, the word.
		"M10 36c4-14 14-26 30-32", `<span class="word">GO<b>FIN</b></span>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("home page missing %q", want)
		}
	}
	// Home is a menu now: no library's item rows render here. (The
	// movie's name may still appear once, as a poster-strip
	// caption — the strip is decoration, not a browse surface.)
	// The strings are markup-shaped on purpose: the shared styles
	// and scripts legitimately mention .v51-row / [data-v51].
	for _, unwanted := range []string{
		`<section class="v51" data-v51>`, `<a class="v51-row"`,
		`<span class="r-title">Render Test Film</span>`,
	} {
		if strings.Contains(body, unwanted) {
			t.Errorf("home page still renders item rows: found %q", unwanted)
		}
	}
}

// TestHomeMenuKeyboardWiring pins the Phase 2h fix for the dead
// home keyboard: the menu's key handler must live on the document
// (a menu-scoped handler never fires — on page load no row holds
// DOM focus, so keypresses target the body), it must carry an
// explicit Enter branch that opens the focused row's href, and
// it must let keys typed into form fields pass through.
func TestHomeMenuKeyboardWiring(t *testing.T) {
	store, _ := testStore(t)
	req := httptest.NewRequest("GET", "/", nil)
	rec := httptest.NewRecorder()
	HomeHandler(store, testConfig(t))(rec, req)
	if rec.Code != 200 {
		t.Fatalf("home status = %d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		// Document-level key handling for the menu, Enter included.
		`document.addEventListener("keydown"`,
		`e.key !== "Enter"`,
		// Enter opens the focused library link's own href.
		`rows[focus].getAttribute("href")`,
		`window.location.href = href`,
		// Arrows move the visual focus and the DOM focus together.
		`rows[focus].focus({ preventScroll: true })`,
		// Typing in the search input must not trigger menu keys.
		`t.tagName === "INPUT"`, `t.tagName === "TEXTAREA"`,
		// The still-pointer hover guard stays as shipped.
		`e.clientX === px && e.clientY === py`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("home menu wiring missing %q", want)
		}
	}
	// The old claim — Enter works by native anchor activation
	// alone — was the bug's cover story; it must not come back.
	if strings.Contains(body, "Enter just follows") {
		t.Error("home page still claims Enter just follows the link")
	}
}

// previewSetBody returns the markup of one home preview set:
// from its data-preview-set marker to the next set's marker (or
// the end of the home columns).
func previewSetBody(t *testing.T, body, key string) string {
	t.Helper()
	marker := `data-preview-set="` + key + `"`
	i := strings.Index(body, marker)
	if i < 0 {
		t.Fatalf("home page has no preview set %q", key)
	}
	rest := body[i+len(marker):]
	if j := strings.Index(rest, `data-preview-set="`); j >= 0 {
		rest = rest[:j]
	}
	return rest
}

// TestHomePreviewsPerLibrary pins Phase 2j: the home page
// renders one preview set per library (plus the Settings
// panel), each set carries that library's own items, the first
// library's set is the visible one on load, an empty library
// previews an honest note, and the menu driver swaps the
// visible set with the same focus the arrows move.
func TestHomePreviewsPerLibrary(t *testing.T) {
	store, moviesID, emptyID, _ := testStoreWithLibraries(t)
	req := httptest.NewRequest("GET", "/", nil)
	rec := httptest.NewRecorder()
	HomeHandler(store, testConfig(t))(rec, req)
	if rec.Code != 200 {
		t.Fatalf("home status = %d", rec.Code)
	}
	body := rec.Body.String()

	// Every menu row names its preview set.
	for _, want := range []string{
		`data-preview="lib-` + moviesID + `"`,
		`data-preview="lib-` + emptyID + `"`,
		`data-preview="settings"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("home menu row missing %q", want)
		}
	}

	// The first library's set is visible on load and carries
	// that library's own items under its own name.
	movies := previewSetBody(t, body, "lib-"+moviesID)
	if !strings.Contains(body, `<div class="home-preview" data-preview-set="lib-`+moviesID+`">`) {
		t.Error("first library's preview set is not the visible one on load")
	}
	for _, want := range []string{`<div class="side-label">Movies</div>`, "Render Test Film"} {
		if !strings.Contains(movies, want) {
			t.Errorf("Movies preview set missing %q", want)
		}
	}

	// The empty library's set is hidden on load, names the
	// library, and previews the honest empty note — not the
	// other library's items.
	if !strings.Contains(body, `<div class="home-preview" data-preview-set="lib-`+emptyID+`" hidden>`) {
		t.Error("empty library's preview set is not rendered hidden")
	}
	empty := previewSetBody(t, body, "lib-"+emptyID)
	for _, want := range []string{`<div class="side-label">Empty Shelf</div>`, "Nothing here yet"} {
		if !strings.Contains(empty, want) {
			t.Errorf("empty library preview set missing %q", want)
		}
	}
	if strings.Contains(empty, "Render Test Film") {
		t.Error("empty library's preview set carries another library's items")
	}

	// The Settings panel: hidden on load, plainly Settings —
	// the fin mark and its one line, no fake library content.
	if !strings.Contains(body, `<div class="home-preview" data-preview-set="settings" hidden>`) {
		t.Error("Settings preview panel is not rendered hidden")
	}
	settings := previewSetBody(t, body, "settings")
	for _, want := range []string{
		`<div class="side-label">Settings</div>`,
		"M10 36c4-14 14-26 30-32",
		"Server, libraries and playback",
	} {
		if !strings.Contains(settings, want) {
			t.Errorf("Settings preview panel missing %q", want)
		}
	}
	if strings.Contains(settings, "Render Test Film") {
		t.Error("Settings preview panel carries library content")
	}

	// The driver swaps the visible set off the same focus the
	// arrows move: apply() reads the focused row's data-preview
	// key and hides every set that is not that key.
	for _, want := range []string{
		`rows[focus].getAttribute("data-preview")`,
		`s.hidden = s.getAttribute("data-preview-set") !== key`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("home preview wiring missing %q", want)
		}
	}

	// The old focus-blind strip is gone.
	if strings.Contains(body, "From your libraries") {
		t.Error("home page still renders the old static strip label")
	}
}

func TestLibraryPageRendersViewtype51(t *testing.T) {
	store, movieID := testStore(t)
	libID := store.Libraries()[0].ID
	req := httptest.NewRequest("GET", "/web/library/"+libID, nil)
	req.SetPathValue("libraryId", libID)
	rec := httptest.NewRecorder()
	LibraryHandler(store, testConfig(t))(rec, req)
	if rec.Code != 200 {
		t.Fatalf("library status = %d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		`data-v51`, `class="v51-row"`, `rail-poster`, `data-rail-img`,
		"Render Test Film", `data-poster=`, "↑ ↓ to browse · Enter to open",
		`<a href="/">← Libraries</a>`, "1 titles",
		`href="/web/item/` + movieID + `"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("library page missing %q", want)
		}
	}
}

func TestLibraryPageNotFound(t *testing.T) {
	store, movieID := testStore(t)
	for _, id := range []string{"no-such-library", movieID} {
		req := httptest.NewRequest("GET", "/web/library/"+id, nil)
		req.SetPathValue("libraryId", id)
		rec := httptest.NewRecorder()
		LibraryHandler(store, testConfig(t))(rec, req)
		if rec.Code != 404 {
			t.Errorf("library page for %q status = %d, want 404", id, rec.Code)
		}
	}
}

func TestEmptyLibraryInMenuAndPage(t *testing.T) {
	store, _, emptyLibID, _ := testStoreWithLibraries(t)

	req := httptest.NewRequest("GET", "/", nil)
	rec := httptest.NewRecorder()
	HomeHandler(store, testConfig(t))(rec, req)
	if rec.Code != 200 {
		t.Fatalf("home status = %d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{"Empty Shelf", `href="/web/library/` + emptyLibID + `"`} {
		if !strings.Contains(body, want) {
			t.Errorf("home menu missing %q", want)
		}
	}

	req = httptest.NewRequest("GET", "/web/library/"+emptyLibID, nil)
	req.SetPathValue("libraryId", emptyLibID)
	rec = httptest.NewRecorder()
	LibraryHandler(store, testConfig(t))(rec, req)
	if rec.Code != 200 {
		t.Fatalf("empty library status = %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "This library is empty.") {
		t.Error("empty library page missing the empty state")
	}
}

func TestHomeSearchStillListsResults(t *testing.T) {
	store, _ := testStore(t)
	req := httptest.NewRequest("GET", "/?q=Render", nil)
	rec := httptest.NewRecorder()
	HomeHandler(store, testConfig(t))(rec, req)
	if rec.Code != 200 {
		t.Fatalf("search status = %d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		`data-v51`, `class="v51-row"`, "Render Test Film", "← All libraries",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("search results missing %q", want)
		}
	}
}

func TestItemPagePlayerFallsBackToTranscode(t *testing.T) {
	store, movieID := testStore(t)
	req := httptest.NewRequest("GET", "/web/item/"+movieID, nil)
	req.SetPathValue("itemId", movieID)
	rec := httptest.NewRecorder()
	ItemHandler(store, testConfig(t))(rec, req)
	if rec.Code != 200 {
		t.Fatalf("item status = %d", rec.Code)
	}
	body := rec.Body.String()
	// Direct play is the first source...
	if !strings.Contains(body, "/Videos/"+movieID+"/stream?static=true") {
		t.Error("player does not start from the direct-play stream")
	}
	// ...and the page carries the one-time swap to the transcode.
	for _, want := range []string{
		`class="detail-main"`, "static=false", "fellBack",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("item page missing %q", want)
		}
	}
	// The note is a two-state status now (WO 048): direct
	// play names itself, a transcode names itself and the
	// source codec — and the old warning sentence is gone.
	for _, want := range []string{
		"Direct play", "Transcoding · ", "H.264", "HEVC", "AV1", "paintPlayNote",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("item page missing play-status %q", want)
		}
	}
	if strings.Contains(body, "can't play this file directly") {
		t.Error("item page still carries the transcode warning sentence")
	}
	// The old claim — direct play as the whole story — is gone.
	if strings.Contains(body, "Direct play from") {
		t.Error("item page still labels the player as direct-play only")
	}
}

// testShowStore scans a small TV library in a temp dir: one
// series, two seasons (two episodes in season 1, one in
// season 2). Returns the store, the series ID, the season 1 ID,
// and season 1's episode IDs.
func testShowStore(t *testing.T) (*catalog.Store, string, string, []string) {
	t.Helper()
	dir := t.TempDir()
	showDir := filepath.Join(dir, "The Test Show")
	for _, f := range []string{
		"Season 1/The Test Show S01E01.mkv",
		"Season 1/The Test Show S01E02.mkv",
		"Season 2/The Test Show S02E01.mkv",
	} {
		p := filepath.Join(showDir, f)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("not really a video"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	store := catalog.New("")
	sc := scan.NewScanner()
	sc.ProbeMedia = false
	lib, items, err := sc.ScanLibrary(scan.LibraryDef{Name: "Shows", Type: model.CollectionTVShows, Path: dir})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Replace([]*model.Item{lib}, items); err != nil {
		t.Fatal(err)
	}
	var seriesID, seasonID string
	for _, it := range items {
		switch it.Type {
		case model.KindSeries:
			seriesID = it.ID
		case model.KindSeason:
			if it.IndexNumber != nil && *it.IndexNumber == 1 {
				seasonID = it.ID
			}
		}
	}
	var episodeIDs []string
	for _, it := range items {
		if it.Type == model.KindEpisode && it.ParentID == seasonID {
			episodeIDs = append(episodeIDs, it.ID)
		}
	}
	if seriesID == "" || seasonID == "" || len(episodeIDs) != 2 {
		t.Fatalf("show scan incomplete: series %q season %q season-1 episodes %d", seriesID, seasonID, len(episodeIDs))
	}
	return store, seriesID, seasonID, episodeIDs
}

func renderItemPage(t *testing.T, store *catalog.Store, id string) string {
	t.Helper()
	req := httptest.NewRequest("GET", "/web/item/"+id, nil)
	req.SetPathValue("itemId", id)
	rec := httptest.NewRecorder()
	ItemHandler(store, testConfig(t))(rec, req)
	if rec.Code != 200 {
		t.Fatalf("item %s status = %d", id, rec.Code)
	}
	return rec.Body.String()
}

// TestSeriesPageSeasonRowsCarryNoEpisodeBadge pins the Phase 2i
// badge fix. The S/E badge is an episode locator, but the row
// template stamped it for any child carrying an index — and a
// season's IndexNumber is its season number, so season rows
// read "E01". Season rows render badge-free and read as name +
// child count. Phase 2ah renders the seasons' episodes on the
// same page (the pane's second level), where episode rows
// carry their badges properly — so the pin scopes to the
// seasons window. Phase 2ai made the seasons plain library
// rows — the season-row button box is retired with the old
// geometry, and the sub reads in the library row's pattern.
func TestSeriesPageSeasonRowsCarryNoEpisodeBadge(t *testing.T) {
	store, seriesID, seasonID, _ := testShowStore(t)
	body := renderItemPage(t, store, seriesID)
	start := strings.Index(body, `data-level="seasons"`)
	if start < 0 {
		t.Fatal("series page has no seasons window")
	}
	seasons := body[start:]
	if i := strings.Index(seasons, `data-pane-window`); i >= 0 {
		seasons = seasons[:i]
	}
	if strings.Contains(seasons, `<span class="badge">`) {
		t.Error("series page stamps an episode badge on a season row")
	}
	for _, want := range []string{
		`<a class="v51-row" href="/web/item/` + seasonID + `"`,
		`<span class="r-title">Season 1</span>`,
		`· 2 items`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("series page missing %q", want)
		}
	}
}

// TestSeasonRowButtonTreatment pins the season row's button
// treatment: set apart at rest (border + fill, from the Look
// Preview's switcher buttons, Phase 2i) — and, since Phase
// 2af retired the switcher's active colours with every other
// highlight, a focused season row now takes the shared pop
// and its title's underline, no accent border or fill.
func TestSeasonRowButtonTreatment(t *testing.T) {
	store, seriesID, _, _ := testShowStore(t)
	body := renderItemPage(t, store, seriesID)
	for _, want := range []string{
		`.v51-row.season-row {`,
		`border: 1px solid var(--line); background: rgba(255, 255, 255, .05)`,
		`.v51-row.season-row.focused .r-title`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("season button treatment missing %q", want)
		}
	}
	if strings.Contains(body, `.v51-row.season-row.focused { border-color:`) {
		t.Error("season row still takes an accent border on focus — Phase 2af retired it")
	}
}

// TestSeasonPageIsTheEpisodeList pins the other half of Phase
// 2i: the season page itself is the episode list — a compact
// header (no detail composition, no episode locator stamped on
// the season), with the episodes below it keeping their badges.
func TestSeasonPageIsTheEpisodeList(t *testing.T) {
	store, _, seasonID, episodeIDs := testShowStore(t)
	body := renderItemPage(t, store, seasonID)
	for _, want := range []string{
		`class="season-head"`, "The Test Show", "2 episodes", `<b>Episodes</b>`,
		`<span class="badge">S01E01</span>`, `<span class="badge">S01E02</span>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("season page missing %q", want)
		}
	}
	if strings.Contains(body, `class="detail-cols"`) {
		t.Error("season page still renders the detail composition (the dead hop)")
	}
	for _, id := range episodeIDs {
		if !strings.Contains(body, `href="/web/item/`+id+`"`) {
			t.Errorf("season page does not link episode %s", id)
		}
	}
}

// TestSeasonButtonIsOneMoveToEpisodes pins the navigation
// shape: the series page's season button links at the season
// page, and that one page — a single move later — is the
// episode list.
func TestSeasonButtonIsOneMoveToEpisodes(t *testing.T) {
	store, seriesID, seasonID, episodeIDs := testShowStore(t)
	series := renderItemPage(t, store, seriesID)
	if !strings.Contains(series, `<a class="v51-row" href="/web/item/`+seasonID+`"`) {
		t.Fatal("series page has no season row into the season")
	}
	season := renderItemPage(t, store, seasonID)
	for _, id := range episodeIDs {
		if !strings.Contains(season, `href="/web/item/`+id+`"`) {
			t.Errorf("one move from the series page, episode %s is not reachable", id)
		}
	}
}

// TestEpisodePageBadgesReplacedLocator supersedes the old
// locator pin: the episode page's under-poster zone carried
// the series + S/E locator as part of the title/meta text,
// and WO 052 (Phase 2cr) replaced that whole zone with the
// badge row — the locator lives on the list side now. The
// pin flips: the old meta line is gone from the page, and
// the play config stands.
func TestEpisodePageBadgesReplacedLocator(t *testing.T) {
	store, _, _, episodeIDs := testShowStore(t)
	body := renderItemPage(t, store, episodeIDs[0])
	if strings.Contains(body, `<span class="dim">The Test Show S01E01</span>`) {
		t.Error("episode page still carries the old under-poster locator line — WO 052 replaced it with the badge row")
	}
	// WO 011: no player stands on the page at all — the
	// play config is the page's promise of a player,
	// built into the fullscreen play screen on Play.
	if !strings.Contains(body, `id="play-config"`) {
		t.Error("episode page lost its play config")
	}
}

// TestV51ListKeyboardIsDocumentLevel pins the Phase 2k fix
// for the click-to-wake list: the v51 key handler must live
// on the document (a block-scoped handler never fires — on
// page load nothing in the block holds DOM focus, so the
// first arrow keypress targets the body and dies), it must
// carry the form-field guard, and Enter must open the
// focused row's own href. Checked on every v51 surface:
// library browse, search results, and an item page's
// children list.
func TestV51ListKeyboardIsDocumentLevel(t *testing.T) {
	store, _ := testStore(t)
	libID := store.Libraries()[0].ID

	libraryReq := httptest.NewRequest("GET", "/web/library/"+libID, nil)
	libraryReq.SetPathValue("libraryId", libID)
	libraryRec := httptest.NewRecorder()
	LibraryHandler(store, testConfig(t))(libraryRec, libraryReq)
	if libraryRec.Code != 200 {
		t.Fatalf("library status = %d", libraryRec.Code)
	}

	searchReq := httptest.NewRequest("GET", "/?q=Render", nil)
	searchRec := httptest.NewRecorder()
	HomeHandler(store, testConfig(t))(searchRec, searchReq)
	if searchRec.Code != 200 {
		t.Fatalf("search status = %d", searchRec.Code)
	}

	showStore, seriesID, _, _ := testShowStore(t)

	pages := map[string]string{
		"library browse":  libraryRec.Body.String(),
		"search results":  searchRec.Body.String(),
		"series children": renderItemPage(t, showStore, seriesID),
	}
	for name, body := range pages {
		for _, want := range []string{
			// Enter opens the focused row itself.
			`function openRow()`,
			`rows[focus].getAttribute("href")`,
			// An element outside the list keeps its own Enter.
			`!block.contains(t)`,
			// Moving in the list claims the Enter zone.
			`keyZone = "list"`,
			// The shared form-field guard definition.
			`function inFormField(t)`,
			`t.tagName === "SELECT"`, `t.isContentEditable`,
		} {
			if !strings.Contains(body, want) {
				t.Errorf("%s page missing v51 keyboard wiring %q", name, want)
			}
		}
		// The click-to-wake shape must not come back.
		if strings.Contains(body, `block.addEventListener("keydown"`) {
			t.Errorf("%s page still scopes the list keys to the block", name)
		}
	}
}

// TestItemPageActionsKeyboard pins Phase 2k's detail-screen
// treatment: the action row carries data-actions, the driver
// claims the Enter zone on a playable page (Play focused by
// default), ←/→ move across the row, the focused action
// wears the bold-white + underline-bar treatment, and Escape
// follows Back.
func TestItemPageActionsKeyboard(t *testing.T) {
	store, movieID := testStore(t)
	body := renderItemPage(t, store, movieID)
	for _, want := range []string{
		`<div class="detail-actions" data-actions>`,
		// Phase 2aj: Play is the triangle icon, not the
		// word — the button the driver focuses by default.
		`<button type="button" class="icon-btn" data-play aria-label="Play" title="Play">`,
		// The driver and its zone claim.
		`document.querySelectorAll("[data-actions]")`,
		`keyZone = "actions"`,
		`e.key !== "ArrowRight" && e.key !== "ArrowLeft"`,
		// Enter activates: anchors by href, Play by click.
		`function activate(el)`, `el.click()`,
		// Escape follows the row's Back link.
		`function goBack()`,
		// The Space's focused treatment: bold white + bar.
		`.detail-actions a.focused, .detail-actions button.focused { color: var(--fo); font-weight: 700; outline: none; transform: scale(1.12); }`,
		`.detail-actions a.focused::after, .detail-actions button.focused::after`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("item page missing actions keyboard wiring %q", want)
		}
	}
}

// TestSeasonAndSeriesPagesCarryActions: a season page's only
// action (Back) and a series page's Back both sit inside a
// data-actions row, so neither is keyboard-dead; the series
// page's season rows still ride the children list driver.
// Since Phase 2ai the series page wears the library outlay,
// so its action row is the backlink line above the
// composition rather than a detail actions row — the
// data-actions contract the keyboard driver reads is the
// same.
func TestSeasonAndSeriesPagesCarryActions(t *testing.T) {
	store, seriesID, seasonID, _ := testShowStore(t)
	season := renderItemPage(t, store, seasonID)
	if !strings.Contains(season, `<div class="detail-actions" data-actions>`) {
		t.Error("season page's Back action is outside a data-actions row")
	}
	if !strings.Contains(season, `data-v51`) {
		t.Error("season page lost its children list driver surface")
	}
	series := renderItemPage(t, store, seriesID)
	if !strings.Contains(series, `<p class="backlink" data-actions>`) {
		t.Error("series page's Back action is outside a data-actions row")
	}
	if !strings.Contains(series, `data-v51`) {
		t.Error("series page lost its children list driver surface")
	}
	if !strings.Contains(series, `<a class="v51-row" href="/web/item/`+seasonID+`"`) {
		t.Error("series page lost its season row")
	}
}

// TestSearchEscapeGoesHome pins Phase 2k's Esc-everywhere:
// search results carry an Escape handler back to the plain
// home page; the plain home page itself has no Esc handler
// (nothing to go back to — a no-op).
func TestSearchEscapeGoesHome(t *testing.T) {
	store, _ := testStore(t)
	const escHome = `if (e.key === "Escape") window.location.href = "/";`

	req := httptest.NewRequest("GET", "/?q=Render", nil)
	rec := httptest.NewRecorder()
	HomeHandler(store, testConfig(t))(rec, req)
	if rec.Code != 200 {
		t.Fatalf("search status = %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), escHome) {
		t.Error("search results page has no Escape-to-home handler")
	}

	req = httptest.NewRequest("GET", "/", nil)
	rec = httptest.NewRecorder()
	HomeHandler(store, testConfig(t))(rec, req)
	if rec.Code != 200 {
		t.Fatalf("home status = %d", rec.Code)
	}
	if strings.Contains(rec.Body.String(), escHome) {
		t.Error("plain home page carries an Escape handler; home Esc must be a no-op")
	}
}

// TestEmbeddedTypeface pins Phase 2l: the base styles carry
// @font-face rules for Source Sans 3 in the four weights the
// UI uses (300/400/600/700, font-display: swap), the body
// font stack still names "Source Sans 3" first so the rules
// resolve, and the static handler serves each woff2 file
// with a font content type, the wOF2 magic bytes, and exactly
// the embedded bytes — the face ships inside the binary, no
// CDN at runtime.
func TestEmbeddedTypeface(t *testing.T) {
	store, _ := testStore(t)
	req := httptest.NewRequest("GET", "/", nil)
	rec := httptest.NewRecorder()
	HomeHandler(store, testConfig(t))(rec, req)
	if rec.Code != 200 {
		t.Fatalf("home status = %d", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, `font-family: "Source Sans 3", "Source Sans Pro", system-ui`) {
		t.Error("body font stack no longer names \"Source Sans 3\" first")
	}
	for _, weight := range []string{"300", "400", "600", "700"} {
		file := "source-sans-3-latin-" + weight + "-normal.woff2"
		for _, want := range []string{
			`font-family: "Source Sans 3"; font-style: normal; font-weight: ` + weight + `; font-display: swap;`,
			`src: url("/static/fonts/` + file + `") format("woff2");`,
		} {
			if !strings.Contains(body, want) {
				t.Errorf("served styles missing @font-face rule %q", want)
			}
		}

		want, err := fs.ReadFile(staticFS, "static/fonts/"+file)
		if err != nil {
			t.Fatalf("embedded font %s unreadable: %v", file, err)
		}
		freq := httptest.NewRequest("GET", "/static/fonts/"+file, nil)
		freq.SetPathValue("path", "fonts/"+file)
		frec := httptest.NewRecorder()
		StaticHandler()(frec, freq)
		if frec.Code != 200 {
			t.Fatalf("font %s status = %d, want 200", file, frec.Code)
		}
		if ct := frec.Header().Get("Content-Type"); ct != "font/woff2" {
			t.Errorf("font %s Content-Type = %q, want font/woff2", file, ct)
		}
		got := frec.Body.Bytes()
		if len(got) != len(want) {
			t.Errorf("font %s served %d bytes, embedded file is %d", file, len(got), len(want))
		}
		if len(got) < 4 || string(got[:4]) != "wOF2" {
			t.Errorf("font %s does not start with the wOF2 magic bytes", file)
		}
	}
	// A path outside the embedded tree is a 404, not a leak.
	bad := httptest.NewRequest("GET", "/static/fonts/nope.woff2", nil)
	bad.SetPathValue("path", "fonts/nope.woff2")
	brec := httptest.NewRecorder()
	StaticHandler()(brec, bad)
	if brec.Code != 404 {
		t.Errorf("missing font status = %d, want 404", brec.Code)
	}
}

// TestSettingsArrowSteppingWiring pins Phase 2m (a): the
// Settings page carries a document-level arrow-stepping
// driver whose stepping set is exactly the controls whose
// arrows mean nothing natively — checkboxes (the switches)
// and buttons — while text inputs and selects stay hands-off
// (the driver returns before preventDefault for any other
// target), and Enter/Space are never intercepted (the driver
// handles ArrowUp/ArrowDown only). Focus visibility rides the
// shipped styles: the .set-row :focus-within light fires for
// every control type in a row, the switch pops under
// :focus-within (Phase 2af), and the action buttons wear
// their :focus-visible treatment.
func TestSettingsArrowSteppingWiring(t *testing.T) {
	cfg := testConfig(t)
	req := httptest.NewRequest("GET", "/web/settings", nil)
	rec := httptest.NewRecorder()
	SettingsPageHandler(cfg)(rec, req)
	if rec.Code != 200 {
		t.Fatalf("settings status = %d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		// The driver, scoped to the settings body only.
		// (html/template strips JS comments, so the pins are
		// code, not the driver's comment header.)
		`var setBody = document.querySelectorAll(".set-body")[0];`,
		`setBody.querySelectorAll("input, button")`,
		// The stepping set: buttons and checkbox inputs.
		`el.tagName === "BUTTON"`,
		`el.getAttribute("type") === "checkbox"`,
		// Arrows only — Enter/Space keep native meaning.
		`if (e.key !== "ArrowDown" && e.key !== "ArrowUp") return;`,
		// Hands-off discrimination: a non-stepping target
		// (text input, select, textarea) returns untouched.
		`var onSteppingControl = !!t && (t.tagName === "BUTTON" ||`,
		`if (!onSteppingControl) return;`,
		`var i = stepping.indexOf(t);`,
		// Stepping clamps at the ends, like the other drivers.
		`Math.max(0, Math.min(stepping.length - 1,`,
		`stepping[next].focus({ preventScroll: true });`,
		// Focus-visibility styles the steps land on.
		`.set-row:focus-within .s-name, .set-row:hover .s-name { color: var(--fo); font-weight: 600; }`,
		`.switch:focus-within { transform: scale(1.15); }`,
		`.set-actions button:focus-visible { color: var(--fo); font-weight: 700; outline: none; transform: scale(1.12); }`,
		`.set-row input[type=text]:focus, .set-row select:focus { border-color: var(--fo); outline: none; }`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("settings page missing Phase 2m wiring %q", want)
		}
	}
}

// TestRailPlaceholderShowsYear pins Phase 2m (b): the poster
// rail's placeholder composes title + year, as the Space's
// .poster does (.p-title over .p-year). The v51 placeholder
// carries a year element the driver fills from the focused
// row's year (the head of its data-sub), and the year line
// wears the Space's .p-year styling. The static renders it
// once pinned (item detail rail, home tiles) changed with
// Phase 2cp: an artwork-less item no longer composes the
// face's placeholder — its slot asks the server, whose
// default poster answers; the composition itself (title +
// year under the fin) is the caption the faces still draw
// around that picture, and the default's own rendering is
// pinned in the server's tests.
func TestRailPlaceholderShowsYear(t *testing.T) {
	store, movieID := testStore(t)
	libID := store.Libraries()[0].ID

	req := httptest.NewRequest("GET", "/web/library/"+libID, nil)
	req.SetPathValue("libraryId", libID)
	rec := httptest.NewRecorder()
	LibraryHandler(store, testConfig(t))(rec, req)
	if rec.Code != 200 {
		t.Fatalf("library status = %d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		`<div class="ph-year" data-rail-ph-year></div>`,
		`.rail-ph .ph-year { margin-top: .45em; font-size: max(10px, 1.35cqw); color: rgba(255, 255, 255, .65); font-weight: 400; letter-spacing: .08em; }`,
		`block.querySelector("[data-rail-ph-year]")`,
		`railPhYear.textContent = ym ? ym[0] : "";`,
		`(row.getAttribute("data-sub") || "").match(/(?:19|20)\d{2}/)`,
		// The scanned movie carries its year at the head of
		// its row's data-sub — the driver's year source.
		`data-name="Render Test Film" data-sub="2024`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("library page missing placeholder year wiring %q", want)
		}
	}

	// The item page's detail rail for an artwork-less
	// item: no face placeholder any more (Phase 2cp) —
	// the slot asks the server, and the default poster
	// answers.
	item := renderItemPage(t, store, movieID)
	if !strings.Contains(item, `<img src="`+posterURL(movieID)+`"`) {
		t.Error("item detail rail does not ask the item's slot (the default poster's serve)")
	}
	if strings.Contains(item, `<div class="rail-ph">`) {
		t.Error("item detail rail still composes the face's own placeholder")
	}

	// The home tile likewise.
	req = httptest.NewRequest("GET", "/", nil)
	rec = httptest.NewRecorder()
	HomeHandler(store, testConfig(t))(rec, req)
	if rec.Code != 200 {
		t.Fatalf("home status = %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), `<img src="`+posterURL(movieID)+`"`) {
		t.Error("home tile does not ask the item's slot (the default poster's serve)")
	}
}

// TestPlaceholderCarriesFin pins Phase 2z (a): the Space's
// poster composition carries the white fin at the top right,
// half-faded (.poster .p-fin — top 8%, right 7%, width 26%,
// opacity .5), and every surface that composes that
// placeholder now carries it too — the v51 rails, the item
// detail rail, the home tiles, and the placeholder the list
// driver builds for the phone wall. The fin is the header's
// own logo bytes, placed by one stylesheet rule in the
// Space's measurements. Phase 2cp moved the composition
// itself into the server's default poster (same gradient,
// same fin geometry — pinned in the server's tests); what
// remains pinned here is the faces' wiring the composition
// rode in on, and that the static slots now ask the server
// instead of composing their own.
func TestPlaceholderCarriesFin(t *testing.T) {
	store, movieID := testStore(t)
	libID := store.Libraries()[0].ID

	req := httptest.NewRequest("GET", "/web/library/"+libID, nil)
	req.SetPathValue("libraryId", libID)
	rec := httptest.NewRecorder()
	LibraryHandler(store, testConfig(t))(rec, req)
	if rec.Code != 200 {
		t.Fatalf("library status = %d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		// The placement rule, in the Space's .p-fin values.
		`.rail-ph > svg.logo {`,
		`position: absolute; top: 8%; right: 7%; width: 26%; height: auto;`,
		`opacity: .5; color: #fff;`,
		// The rail placeholder renders the fin ahead of the
		// title it composes.
		`<div class="rail-ph"><svg class="logo"`,
		// The phone wall's driver-built placeholder carries
		// the same mark, from the same path.
		`var FIN_SVG = '<svg class="logo" viewBox="0 0 64 48"`,
		`class="rail-ph">' + FIN_SVG + '<span class="ph-title">'`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("library page missing placeholder fin wiring %q", want)
		}
	}

	// The item page's detail rail: the fin now arrives
	// inside the server's default poster (Phase 2cp) —
	// the slot asks, the default answers.
	item := renderItemPage(t, store, movieID)
	if !strings.Contains(item, `<img src="`+posterURL(movieID)+`"`) {
		t.Error("item detail rail does not ask the item's slot (the default poster's serve)")
	}

	// The home tile likewise.
	req = httptest.NewRequest("GET", "/", nil)
	rec = httptest.NewRecorder()
	HomeHandler(store, testConfig(t))(rec, req)
	if rec.Code != 200 {
		t.Fatalf("home status = %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), `<img src="`+posterURL(movieID)+`"`) {
		t.Error("home tile does not ask the item's slot (the default poster's serve)")
	}
}

// TestHeaderClockScale pins Phase 2z (b): the header clock
// takes the Space's clock scale (1.55cqw, tabular figures)
// instead of the flat 1rem that left it visibly smaller than
// the brand beside it and every other scaled element.
func TestHeaderClockScale(t *testing.T) {
	store, _ := testStore(t)
	req := httptest.NewRequest("GET", "/", nil)
	rec := httptest.NewRecorder()
	HomeHandler(store, testConfig(t))(rec, req)
	if rec.Code != 200 {
		t.Fatalf("home status = %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), `font-variant-numeric: tabular-nums; font-size: max(12px, 1.55cqw);`) {
		t.Error("header clock does not take the Space's 1.55cqw scale")
	}
}

// TestPhoneWallComposition pins Phase 2n's poster-led phone
// face: library browse and search sections carry the wall
// class, the breakpoint turns their windows into a two-up
// poster grid in the skin's 405x600 frame, children sections
// carry the children class and wrap row text in the
// layout-invisible .r-text span, and the list driver builds
// the rows' artwork from data-poster on phone-width loads
// only (the elements are display:none outside the seam, so
// the desktop face never sees them).
func TestPhoneWallComposition(t *testing.T) {
	store, _ := testStore(t)
	libID := store.Libraries()[0].ID

	req := httptest.NewRequest("GET", "/web/library/"+libID, nil)
	req.SetPathValue("libraryId", libID)
	rec := httptest.NewRecorder()
	LibraryHandler(store, testConfig(t))(rec, req)
	if rec.Code != 200 {
		t.Fatalf("library status = %d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		`<section class="v51 v51-wall" data-v51>`,
		// The wall's grid and tile rules, inside the seam.
		`.v51-wall .v51-window { display: grid; grid-template-columns: repeat(2, 1fr); gap: 1.2rem .9rem; }`,
		`.row-art {`,
		`aspect-ratio: 2 / 3`,
		`.v51-wall .v51-row.focused { transform: scale(1.05); border-radius: .28rem; }`,
		// Art elements exist only for the phone composition.
		`.row-art, .row-thumb { display: none; }`,
		// The driver builds them, gated on the seam's width.
		`window.matchMedia("(max-width: 760px)")`,
		`block.classList.contains("v51-wall")`,
		`r.innerHTML = art + r.innerHTML;`,
		`row-art`, `row-thumb`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("library page missing phone wall wiring %q", want)
		}
	}

	// Search results are a wall too.
	req = httptest.NewRequest("GET", "/?q=Render", nil)
	rec = httptest.NewRecorder()
	HomeHandler(store, testConfig(t))(rec, req)
	if rec.Code != 200 {
		t.Fatalf("search status = %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), `<section class="v51 v51-wall" data-v51>`) {
		t.Error("search results section is not a poster wall")
	}

	// The item page's children list: children class, the
	// text wrapper, and the thumbnail composition rules.
	showStore, seriesID, _, _ := testShowStore(t)
	series := renderItemPage(t, showStore, seriesID)
	for _, want := range []string{
		`<section class="v51 v51-children" data-v51>`,
		`<span class="r-text"><span class="r-title">Season 1</span>`,
		`.r-text { display: contents; }`,
		`.v51-children .r-text { display: flex; flex-direction: column; justify-content: center; flex: 1 1 auto; min-width: 0; }`,
		`.row-thumb {`,
		`flex: 0 0 60px; width: 60px; height: 60px`,
	} {
		if !strings.Contains(series, want) {
			t.Errorf("series page missing phone children wiring %q", want)
		}
	}
}

// TestPhoneTargetsAndType pins the floor of the phone pass:
// real tap targets (the Space's 2.25rem class and up) on the
// home menu rows, the detail/set action buttons and the
// Settings switch; two preview posters on home instead of
// one; and phone type sizes where the cqw floors collapse
// to unreadable px minimums at 390px.
func TestPhoneTargetsAndType(t *testing.T) {
	store, _ := testStore(t)
	req := httptest.NewRequest("GET", "/", nil)
	rec := httptest.NewRecorder()
	HomeHandler(store, testConfig(t))(rec, req)
	if rec.Code != 200 {
		t.Fatalf("home status = %d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		`.home-menu a { height: auto; min-height: 2.75rem; font-size: 1.12rem; overflow: hidden; }`,
		`.home-tile { width: 47.5%; max-width: 230px; }`,
		`.home-tile:nth-child(n+3) { display: none; }`,
		`.detail-actions a, .detail-actions button { min-height: 2.75rem; display: inline-flex; align-items: center; font-size: 1rem; }`,
		`.set-actions button { min-height: 2.75rem; display: inline-flex; align-items: center; font-size: 1rem; }`,
		`.switch { width: 3.2em; height: 1.7em; }`,
		`.switch .track::after { width: 1.36em; height: 1.36em; }`,
		`.switch input:checked + .track::after { left: 1.67em; }`,
		`.rail.detail-rail { display: block; position: static; flex: none; width: 62%; max-width: 250px; margin-bottom: 1.4rem; }`,
		`.v51-row .r-sub { height: auto; opacity: 1; transform: none; margin-top: .2em; white-space: normal; font-size: .83rem; }`,
		`touch-action: manipulation`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("served styles missing phone rule %q", want)
		}
	}
	// The one-tile home strip is gone.
	if strings.Contains(body, `.home-tile:nth-child(n+2) { display: none; }`) {
		t.Error("home strip still hides all but the first tile on phone")
	}
}

// TestPhoneMenuTapOpensInOnePress pins the settled Look
// Preview's click rule on the home menu (Phase 2ay): one
// click opens, same as Enter — on every pointer, touch
// included. Phase 2n's touch model intercepted the first
// tap on an unfocused row and spent it on focus alone, so
// a tap was two presses where a click and Enter were one;
// the settled preview knows no two-press row, so the
// interception is gone and the row's own anchor activation
// — the same navigation the driver's Enter branch drives —
// is the whole click behaviour.
func TestPhoneMenuTapOpensInOnePress(t *testing.T) {
	store, _ := testStore(t)
	req := httptest.NewRequest("GET", "/", nil)
	rec := httptest.NewRecorder()
	HomeHandler(store, testConfig(t))(rec, req)
	if rec.Code != 200 {
		t.Fatalf("home status = %d", rec.Code)
	}
	body := rec.Body.String()
	// The two-press interception is gone, in all its parts.
	for _, gone := range []string{
		`window.matchMedia("(hover: none)")`,
		`tapFocus`,
		`coarseMenu`,
		`menu.addEventListener("pointerdown"`,
	} {
		if strings.Contains(body, gone) {
			t.Errorf("home page still carries the retired two-press tap interception %q", gone)
		}
	}
	// What a click and Enter share stands: the menu rows
	// are library anchors, and the driver's Enter opens the
	// focused row's own href.
	for _, want := range []string{
		`var href = rows[focus].getAttribute("href");`,
		`if (href) window.location.href = href;`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("home page missing one-press open wiring %q", want)
		}
	}
}

// TestPlayerPlaysInlineOnPhone pins playsinline on the
// player: without it an iPhone forces the video fullscreen
// and the item page's composition is lost the moment
// playback starts. Since Phase 2aj the element is built
// by the page script on Play; playsinline is set there.
func TestPlayerPlaysInlineOnPhone(t *testing.T) {
	store, movieID := testStore(t)
	body := renderItemPage(t, store, movieID)
	if !strings.Contains(body, `video.playsInline = true;`) {
		t.Error("built player lacks playsinline — an iPhone would force it fullscreen")
	}
}

// TestPhoneBreakpointStaysNarrow audits the seam itself:
// every page type carries the viewport tag, and no fixed
// pixel width, min-width, max-width or flex-basis inside
// the max-width:760px block exceeds a 390px phone — a wider
// fixed size in there is a sideways scroll waiting to
// happen.
func TestPhoneBreakpointStaysNarrow(t *testing.T) {
	store, movieID := testStore(t)
	libID := store.Libraries()[0].ID
	cfg := testConfig(t)

	pages := map[string]string{}
	{
		req := httptest.NewRequest("GET", "/", nil)
		rec := httptest.NewRecorder()
		HomeHandler(store, cfg)(rec, req)
		pages["home"] = rec.Body.String()
	}
	{
		req := httptest.NewRequest("GET", "/web/library/"+libID, nil)
		req.SetPathValue("libraryId", libID)
		rec := httptest.NewRecorder()
		LibraryHandler(store, cfg)(rec, req)
		pages["library"] = rec.Body.String()
	}
	pages["item"] = renderItemPage(t, store, movieID)
	{
		req := httptest.NewRequest("GET", "/web/settings", nil)
		rec := httptest.NewRecorder()
		SettingsPageHandler(cfg)(rec, req)
		pages["settings"] = rec.Body.String()
	}

	const viewport = `<meta name="viewport" content="width=device-width, initial-scale=1">`
	for name, body := range pages {
		if !strings.Contains(body, viewport) {
			t.Errorf("%s page missing the viewport tag", name)
		}
	}

	styles := pages["home"]
	start := strings.Index(styles, "@media (max-width: 760px)")
	if start < 0 {
		t.Fatal("served styles have no max-width:760px block")
	}
	rest := styles[start:]
	brace := strings.Index(rest, "{")
	if brace < 0 {
		t.Fatal("small-screens media query has no block")
	}
	body := rest[brace+1:]
	end := strings.Index(body, "@media")
	if end < 0 {
		t.Fatal("small-screens block is not followed by another media block")
	}
	block := body[:end]
	for _, m := range phoneFixedWidthRe.FindAllStringSubmatch(block, -1) {
		digits := m[1]
		if digits == "" {
			digits = m[2]
		}
		var n int
		if _, err := fmt.Sscanf(digits, "%d", &n); err != nil {
			t.Fatalf("unparsable width %q", digits)
		}
		if n > 390 {
			t.Errorf("phone block fixes a %spx width — wider than a 390px phone", digits)
		}
	}
}

func TestSettingsPageKeepsFormFields(t *testing.T) {
	cfg := testConfig(t)
	s := cfg.Get()
	s.Libraries = []config.Library{{Name: "Movies", Type: "movies", Path: "/media/movies"}}
	if err := cfg.Update(s); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("GET", "/web/settings", nil)
	rec := httptest.NewRecorder()
	SettingsPageHandler(cfg)(rec, req)
	if rec.Code != 200 {
		t.Fatalf("settings status = %d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		`class="set-row"`, `class="set-side"`,
		`name="server_name"`, `name="theme"`, `name="accent"`,
		`name="transcoding_enabled"`, `name="ffmpeg_path"`,
		`name="hardware_acceleration"`, `name="vaapi_device"`,
		`name="tmdb_api_key"`,
		`name="lib_name_0"`, `name="lib_type_0"`, `name="lib_path_0"`, `name="lib_remove_0"`,
		`action="/web/settings"`, `action="/web/settings/rescan"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("settings page missing %q", want)
		}
	}
}

// Phase 2o's TestTouchFocusHasNoOutlineBox stood here: it
// pinned the accent outline box suppressed on touch behind
// a (hover: none) gate and standing at full strength behind
// a fine pointer. Phase 2af retired the box on every
// device — there is nothing left to gate — and the pin
// moved with it: TestSelectionIsScaleNotHighlight in
// focus_pop_test.go carries the box's absence everywhere,
// the pop that replaced it, and this test's old scope
// guard (the menu's underline bar keeps its shipped
// shape).

// TestPlayerCapabilityLedStart pins Phase 2p as WO 011
// grew it: the player asks the browser up front whether
// it can play the item — container AND codecs, in one
// canPlayType carrying a codecs= string built from the
// probed streams — and starts on the transcode when it
// cannot, instead of trusting the failure-led swap, whose
// error event WebKit does not reliably deliver for a
// container it cannot read (the dead MKV episode on an
// iPhone, while the transcode stream itself was healthy).
// Phase 2p's container-only question was the Broly
// fault's first half: a browser can claim the MKV
// container while the HEVC video inside it is beyond
// it, and the raw file sailed through. The item's
// container and codecs ride on the play config; the
// markup still starts on the direct stream, and a
// browser that claims the whole file keeps direct play
// first, untouched.
func TestPlayerCapabilityLedStart(t *testing.T) {
	store, movieID := testStore(t) // the fixture is an .mkv
	body := renderItemPage(t, store, movieID)
	for _, want := range []string{
		// The container rides on the play config.
		`data-container="mkv"`,
		// The probe: the container's type grown by the
		// codecs= string, an empty answer means cannot,
		// and the same one-time swap answers.
		`mkv: "video/x-matroska"`,
		`containerTypes[container]`,
		`return containerType + '; codecs="' + codecs.join(", ") + '"';`,
		`video.canPlayType(probeType)`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("item page missing capability wiring %q", want)
		}
	}
	// The markup still opens on the direct stream — the
	// capability swap is the script's first move, not a
	// server-side default.
	if !strings.Contains(body, "/Videos/"+movieID+"/stream?static=true") {
		t.Error("player markup no longer starts from the direct-play stream")
	}
	// The failure-led backstop stands: error listener and
	// the one-time guard are still wired.
	for _, want := range []string{
		`video.addEventListener("error", fallBack)`,
		`if (!video || fellBack || transcodeSrc === directSrc) return;`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("player backstop weakened: missing %q", want)
		}
	}
}

// phoneBlock extracts the stylesheet's max-width:760px block
// from a served page — the same seam TestPhoneBreakpointStaysNarrow
// audits — so phone-composition tests can pin rules inside it.
func phoneBlock(t *testing.T, page string) string {
	t.Helper()
	start := strings.Index(page, "@media (max-width: 760px)")
	if start < 0 {
		t.Fatal("served styles have no max-width:760px block")
	}
	rest := page[start:]
	brace := strings.Index(rest, "{")
	if brace < 0 {
		t.Fatal("small-screens media query has no block")
	}
	body := rest[brace+1:]
	end := strings.Index(body, "@media")
	if end < 0 {
		t.Fatal("small-screens block is not followed by another media block")
	}
	return body[:end]
}

// cssRule returns the declaration body of the first rule for
// selector inside css, or "" when the selector has no rule.
// The selector may be given with or without its opening brace.
func cssRule(css, selector string) string {
	i := strings.Index(css, selector)
	if i < 0 {
		return ""
	}
	rest := css[i:]
	open := strings.Index(rest, "{")
	if open < 0 {
		return ""
	}
	rest = rest[open+1:]
	close := strings.Index(rest, "}")
	if close < 0 {
		return ""
	}
	return rest[:close]
}

// TestPhoneDetailStillSitsInFlow pins the Phase 2q fix. The
// base .rail rule is position: sticky — the desktop list
// affordance — and the phone seam re-showed .rail.detail-rail
// (the item page's poster/still) without resetting it, so in
// the stacked phone column the still stayed pinned while the
// detail text scrolled: title, meta and overview slid under
// it and the actions painted over it (from the screenshot:
// "the text scrolls under the episode preview"). Inside the
// seam the detail rail must be position: static — in flow,
// stacked clear of the text — and nothing in the phone block
// may pin or fix an element over scrolling content at all.
// The desktop sticky rail must survive untouched outside
// the seam.
func TestPhoneDetailStillSitsInFlow(t *testing.T) {
	store, movieID := testStore(t)
	movie := renderItemPage(t, store, movieID)
	showStore, _, _, episodeIDs := testShowStore(t)
	episode := renderItemPage(t, showStore, episodeIDs[0])

	for name, page := range map[string]string{"movie": movie, "episode": episode} {
		// Both pages carry the detail composition whose rail
		// the seam re-shows.
		if !strings.Contains(page, `class="rail detail-rail"`) {
			t.Fatalf("%s page lost its detail rail", name)
		}
		block := phoneBlock(t, page)
		rule := cssRule(block, ".rail.detail-rail")
		if rule == "" {
			t.Fatalf("%s page: phone block has no .rail.detail-rail rule", name)
		}
		if !strings.Contains(rule, "position: static") {
			t.Errorf("%s page: phone .rail.detail-rail is not in flow (rule: %s)", name, strings.TrimSpace(rule))
		}
		if !strings.Contains(rule, "display: block") {
			t.Errorf("%s page: phone .rail.detail-rail no longer displays (rule: %s)", name, strings.TrimSpace(rule))
		}
		// Nothing inside the seam may pin over the text.
		if strings.Contains(block, "position: sticky") {
			t.Errorf("%s page: phone block still declares position: sticky", name)
		}
		if strings.Contains(block, "position: fixed") {
			t.Errorf("%s page: phone block declares position: fixed", name)
		}
		// Desktop keeps its sticky rail, outside the seam.
		desktop := page[:strings.Index(page, "@media (max-width: 760px)")]
		base := cssRule(desktop, ".rail {")
		if !strings.Contains(base, "position: sticky") {
			t.Errorf("%s page: desktop .rail lost position: sticky (rule: %s)", name, strings.TrimSpace(base))
		}
	}
}
