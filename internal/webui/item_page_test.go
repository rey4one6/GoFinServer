package webui

import (
	"net/http/httptest"
	"strings"
	"testing"

	"gofin/internal/catalog"
	"gofin/internal/model"
)

// Phase 2aj's item page, from the screenshot and
// the layout spoken over it: the left pane is the poster,
// the title under it, and the tech specs ("the codec as
// well as the resolution"); the right pane is the
// synopsis, a row of icon controls (Play's triangle, not
// the word; Resume when a point stands; thumbs up/down
// "for my own records"; Subtitles when the file carries
// tracks), and the cast under them — names and pictures
// only. And no black screen: the player element does not
// exist until Play is pressed.

// richMovieStore builds a store whose one movie carries
// everything the detail surface renders: probed streams
// (video, audio, a text subtitle and a bitmap subtitle)
// and a cast list.
func richMovieStore(t *testing.T) (*catalog.Store, string) {
	t.Helper()
	lib := &model.Item{ID: "lib-rich", Name: "Movies", Type: model.KindCollectionFolder, CollectionType: model.CollectionMovies, IsFolder: true, ChildCount: 1}
	movie := &model.Item{
		ID: "movie-rich", Name: "Spec Test Film", Type: model.KindMovie, MediaType: "Video",
		ParentID: "lib-rich", ProductionYear: 2021, RunTimeTicks: 54600000000, // 1h 31m
		Overview: "A film about tests.", Container: "mkv",
		People: []model.Person{
			{Name: "Ada Example", Role: "Hero", Type: "Actor", ImageURL: "https://img.example/ada.jpg"},
			{Name: "Bob Sample", Role: "Villain", Type: "Actor"},
		},
		MediaSources: []model.MediaSource{{
			ID: "ms-rich", Protocol: "File", Path: "/films/spec.mkv", Container: "mkv",
			MediaStreams: []model.MediaStream{
				{Type: "Video", Index: 0, Codec: "h264", Width: 1920, Height: 1080},
				{Type: "Audio", Index: 1, Codec: "aac", Channels: 6, IsDefault: true},
				{Type: "Subtitle", Index: 3, Codec: "subrip", Language: "eng", IsDefault: true},
				{Type: "Subtitle", Index: 4, Codec: "hdmv_pgs_subtitle", Language: "jpn"},
			},
		}},
	}
	store := catalog.New("")
	if err := store.Replace([]*model.Item{lib}, []*model.Item{movie}); err != nil {
		t.Fatal(err)
	}
	return store, movie.ID
}

func renderItemPageWithUserData(t *testing.T, store *catalog.Store, id string, fn UserDataFunc) string {
	t.Helper()
	req := httptest.NewRequest("GET", "/web/item/"+id, nil)
	req.SetPathValue("itemId", id)
	rec := httptest.NewRecorder()
	ItemHandlerWithUserData(store, testConfig(t), fn)(rec, req)
	if rec.Code != 200 {
		t.Fatalf("item %s status = %d", id, rec.Code)
	}
	return rec.Body.String()
}

func TestItemPageLeftPaneCarriesSpecs(t *testing.T) {
	store, movieID := richMovieStore(t)
	body := renderItemPage(t, store, movieID)
	// The specs block stands in the left rail, under the
	// badge row — and since the WO 053 addendum
	// (Nov 28) it carries the duration ONLY: the codec /
	// dimensions line and the audio line duplicated the
	// badges and are deleted.
	for _, want := range []string{
		`<div class="rail-specs">`,
		`<span>1h 31m</span>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("item page missing spec line %q", want)
		}
	}
	for _, gone := range []string{
		`<span>H.264 • Full HD (1080) • 1.78:1</span>`,
		`<span>AAC 5.1</span>`,
	} {
		if strings.Contains(body, gone) {
			t.Errorf("item page still carries the deleted spec line %q", gone)
		}
	}
	// WO 052 (Phase 2cr) superseded the title pin: the
	// rail's under line carried the badge row, not the
	// title. Placement history: the row moved to the
	// right pane (the WO 052 placement correction) and
	// back the same evening — FINAL (Nov 28:
	// "It's supposed to be under the poster"):
	// .detail-badges stands in the left rail, directly
	// under the poster, above the specs block.
	if strings.Contains(body, `<div class="rail-under">`) {
		t.Error("the detail rail still carries a browse under line — the detail badge row is .detail-badges")
	}
	badgeAt := strings.Index(body, `<div class="detail-badges">`)
	if badgeAt < 0 {
		t.Error("the badge row is missing from the detail rail (.detail-badges)")
	} else {
		posterAt := strings.Index(body, `<div class="rail-poster">`)
		specsAt := strings.Index(body, `<div class="rail-specs">`)
		mainAt := strings.Index(body, `<div class="detail-main">`)
		if !(posterAt >= 0 && posterAt < badgeAt && badgeAt < specsAt && badgeAt < mainAt) {
			t.Error("the badge row does not stand under the poster, above the specs, in the left rail")
		}
	}
	// WO 052 symbol standard (Nov 28,
	// ecosystem-wide): the tier lockups and their
	// per-tier sizing are gone — one mark per family
	// (double-D / dts wordmark) under ONE sizing rule
	// (1em, in line with the row type), the browse row
	// keeps its one .8em fit scale, and both rows are
	// CENTRED under the poster.
	for _, want := range []string{
		`.badge-row .badge-logo { height: 1em;`,
		`.rail-under .badge-row { display: flex; justify-content: center; max-width: 100%; font-size: .8em; }`,
		`.detail-badges .badge-row { display: flex; justify-content: center; }`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("item page missing WO 052 symbol-standard rule %q", want)
		}
	}
	for _, gone := range []string{`.badge-atmos`, `.badge-ddplus`, `.badge-dtshd`, `height: 2.1em`} {
		if strings.Contains(body, gone) {
			t.Errorf("item page still carries the retired lockup rule %q", gone)
		}
	}
	if strings.Contains(body, `<h1>Spec Test Film</h1>`) {
		t.Error("right pane still opens with the title head — Phase 2aj moved it left")
	}
}

func TestItemPageIconControls(t *testing.T) {
	store, movieID := richMovieStore(t)
	body := renderItemPage(t, store, movieID)
	// Play is the triangle, not the word.
	if !strings.Contains(body, `<button type="button" class="icon-btn" data-play aria-label="Play" title="Play"><svg viewBox="0 0 24 24" aria-hidden="true"><path d="M8 5v14l11-7z"/></svg></button>`) {
		t.Error("Play is not the triangle icon button")
	}
	if strings.Contains(body, `>Play</button>`) {
		t.Error("the word Play still labels a button")
	}
	// The thumbs stand unlit with no recorded Likes.
	if !strings.Contains(body, `data-like aria-label="Thumbs up" aria-pressed="false"`) {
		t.Error("thumbs up missing or lit without a record")
	}
	if !strings.Contains(body, `data-dislike aria-label="Thumbs down" aria-pressed="false"`) {
		t.Error("thumbs down missing or lit without a record")
	}
	// No resume point was wired in: no Resume control.
	// (The pin is the button's own markup — the page
	// script's selectors name the attribute on purpose.)
	if strings.Contains(body, `aria-label="Resume"`) {
		t.Error("Resume control rendered with no resume point standing")
	}
	// No black screen and no embed (WO 011): no player
	// element and no player slot anywhere in the served
	// page — only the hidden play config carrying the
	// wiring data (the probed codecs included, for the
	// codec-aware source decision), and the empty
	// play-screen mount the script builds into on Play.
	if strings.Contains(body, `<video`) {
		t.Error("item page renders an idle player element")
	}
	if strings.Contains(body, `player-slot`) {
		t.Error("item page still carries the retired player-slot embed")
	}
	for _, want := range []string{
		`id="play-config"`, `data-item-id="movie-rich"`, `data-container="mkv"`,
		`data-src="/Videos/movie-rich/stream?static=true"`, `data-user-id="`,
		`data-video-codec="h264"`, `data-audio-codec="aac"`, `id="play-screen"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("play config missing %q", want)
		}
	}
}

func TestItemPageResumeAndLikesFromUserData(t *testing.T) {
	store, movieID := richMovieStore(t)
	up := true
	body := renderItemPageWithUserData(t, store, movieID, func(string) ItemUserData {
		return ItemUserData{PlaybackPositionTicks: 1230000000, Likes: &up}
	})
	if !strings.Contains(body, `data-resume data-resume-ticks="1230000000"`) {
		t.Error("Resume control missing despite a standing resume point")
	}
	if !strings.Contains(body, `class="icon-btn on" data-like`) || !strings.Contains(body, `data-like aria-label="Thumbs up" aria-pressed="true"`) {
		t.Error("thumbs up not lit for a recorded up")
	}
	if !strings.Contains(body, `data-dislike aria-label="Thumbs down" aria-pressed="false"`) {
		t.Error("thumbs down lit for a recorded up")
	}
	// A played item has nothing to resume.
	body = renderItemPageWithUserData(t, store, movieID, func(string) ItemUserData {
		return ItemUserData{PlaybackPositionTicks: 1230000000, Played: true}
	})
	if strings.Contains(body, `aria-label="Resume"`) {
		t.Error("Resume control rendered for a played item")
	}
	// A recorded down lights the other thumb.
	down := false
	body = renderItemPageWithUserData(t, store, movieID, func(string) ItemUserData {
		return ItemUserData{Likes: &down}
	})
	if !strings.Contains(body, `class="icon-btn on" data-dislike`) {
		t.Error("thumbs down not lit for a recorded down")
	}
}

// TestResumeCarriesTheStandardGlyph pins WO 050: the
// Resume control's icon is the WO 038 standard glyph
// (the history mark — counter-clockwise arrow, stroke
// 1.8) on every face, never the plain full clock it
// replaces. The 8096 body carries the glyph twice over:
// the server-rendered button and the script string
// offerResume builds the same button from after a play.
// The iPhone face renders no Resume icon at all (its
// Play is a text button and its Unfinished rows are
// text) — the pin there is that no plain clock stands
// on its play screen either.
func TestResumeCarriesTheStandardGlyph(t *testing.T) {
	const glyph = `<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M3.51 15a9 9 0 1 0 2.13-9.36L3 8"/><path d="M3 3v5h5"/><path d="M12 7v5l4 2"/></svg>`
	const plainClock = `<circle cx="12" cy="12" r="8.2"/>`
	store, movieID := richMovieStore(t)
	body := renderItemPageWithUserData(t, store, movieID, func(string) ItemUserData {
		return ItemUserData{PlaybackPositionTicks: 1230000000}
	})
	if n := strings.Count(body, glyph); n != 2 {
		t.Errorf("8096 item page carries the standard glyph %d times, want 2 (rendered Resume button + offerResume's built button)", n)
	}
	if strings.Contains(body, plainClock) {
		t.Error("8096 item page still carries the plain full clock")
	}
	ibody := serveIPhone(t, ItemHandler(store, testConfig(t)), iphoneItemRequest(movieID))
	if strings.Contains(ibody, plainClock) {
		t.Error("iPhone item page carries the plain full clock")
	}
}

func TestItemPageSubtitleMenu(t *testing.T) {
	store, movieID := richMovieStore(t)
	body := renderItemPage(t, store, movieID)
	if !strings.Contains(body, `data-subs aria-label="Subtitles"`) {
		t.Error("Subtitles control missing on a subtitled item")
	}
	for _, want := range []string{
		`<div class="sub-menu" data-sub-menu hidden>`,
		`data-sub-off>Off</button>`,
		`data-sub-index="3" data-sub-lang="eng">English (default)</button>`,
		// The bitmap track is listed but disabled, with
		// its nature named — never offered as playable.
		`data-sub-index="4" data-sub-lang="jpn" disabled`,
		`Japanese (bitmap)</button>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("subtitle menu missing %q", want)
		}
	}
	// An item with no subtitle streams gets no control
	// and no menu. (The page script's selectors mention
	// the attributes on every page; the pins here are
	// the rendered markup's own shapes.)
	plain, plainID := testStore(t)
	body = renderItemPage(t, plain, plainID)
	if strings.Contains(body, `aria-label="Subtitles"`) || strings.Contains(body, `<div class="sub-menu"`) {
		t.Error("subtitle chrome rendered on an item with no subtitle streams")
	}
}

func TestItemPageCastRow(t *testing.T) {
	store, movieID := richMovieStore(t)
	body := renderItemPage(t, store, movieID)
	for _, want := range []string{
		`<div class="cast-head"><b>Cast</b></div>`,
		`<div class="cast-band" data-cast>`,
		`<img class="cast-face" src="https://img.example/ada.jpg" alt="">`,
		`<span class="cast-name">Ada Example</span>`,
		`<span class="cast-role">Hero</span>`,
		// No picture in the record: the initial centred
		// in the same rectangle (Phase 2aq retired the
		// 2aj disc — "large rectangles more than
		// circles"), and still just a name — never a
		// fabricated face.
		`<div class="cast-face cast-initial">B</div>`,
		`<span class="cast-name">Bob Sample</span>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("cast row missing %q", want)
		}
	}
	if strings.Contains(body, "cast-disc") {
		t.Error("the retired initial disc still renders — Phase 2aq made every card a rectangle")
	}
	// Two people fit the window whole: no paging arrows.
	// (The pin rides the buttons' own markup — the
	// driver script names the attributes on purpose.)
	if strings.Contains(body, `data-cast-prev aria-label`) || strings.Contains(body, `data-cast-next aria-label`) {
		t.Error("paging arrows rendered for a cast that fits the window")
	}
	// Cast is not a link farm: from the cast row to the
	// end of the page there is no anchor at all (the row
	// is the detail column's last element).
	row := body[strings.Index(body, `<div class="cast-row">`):]
	if strings.Contains(row, `<a `) {
		t.Error("cast row carries a link — names and pictures only")
	}
	// An item whose record carries no people renders no
	// cast section at all (today's whole catalogue).
	plain, plainID := testStore(t)
	if body := renderItemPage(t, plain, plainID); strings.Contains(body, `<div class="cast-row">`) {
		t.Error("cast section rendered for an item with no people in its record")
	}
}

func TestItemPageReportingWiring(t *testing.T) {
	store, movieID := richMovieStore(t)
	body := renderItemPage(t, store, movieID)
	// The web player speaks the Phase 2d reporting
	// contract, so web plays create resume points the
	// same way client reports do.
	for _, want := range []string{
		`report("/Sessions/Playing", fromTicks, false)`,
		`"/Sessions/Playing/Progress"`,
		`"/Sessions/Playing/Stopped"`,
		`navigator.sendBeacon`,
		`window.addEventListener("pagehide"`,
		// The thumbs write through the UserData route.
		`"/Users/" + userId + "/Items/" + itemId + "/UserData"`,
		// The subtitle tracks ride the built player.
		`"/Videos/" + itemId + "/Subtitles/" + b.getAttribute("data-sub-index")`,
		`document.createElement("track")`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("item page missing Phase 2aj wiring %q", want)
		}
	}
}

// WO 036: the finished checkmark stands ahead of the
// thumbs in the detail actions — the Look Preview's
// order (play, resume, ✓, up, down, subtitles,
// Back) — wearing the thumbs' own toggle language:
// lit and pressed when the record stands played,
// dark otherwise. Its state is the record's Played
// flag, nothing else.
func TestItemPageFinishedCheckmark(t *testing.T) {
	store, movieID := richMovieStore(t)

	body := renderItemPageWithUserData(t, store, movieID, func(string) ItemUserData {
		return ItemUserData{PlaybackPositionTicks: 1230000000}
	})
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
	if strings.Contains(body, `class="icon-btn on" data-finished`) {
		t.Error("unplayed item's checkmark renders lit")
	}
	// The toggle rides the PlayedItems routes.
	if !strings.Contains(body, `"/Users/" + userId + "/PlayedItems/" + itemId`) {
		t.Error("checkmark is not wired to the PlayedItems routes")
	}

	// A played record lights the check and presses
	// it — and the Resume control leaves, as it
	// always has for a played item.
	body = renderItemPageWithUserData(t, store, movieID, func(string) ItemUserData {
		return ItemUserData{PlaybackPositionTicks: 1230000000, Played: true}
	})
	if !strings.Contains(body, `class="icon-btn on" data-finished`) ||
		!strings.Contains(body, `data-finished aria-label="Mark finished" aria-pressed="true"`) {
		t.Error("played item's checkmark does not stand lit")
	}
}
