package webui

import (
	"strings"
	"testing"

	"gofin/internal/catalog"
	"gofin/internal/model"
)

// Phase 2bc — Play goes fullscreen on the phone face,
// in the same press. Testing the live slide
// face on an iPhone ruled it: the standing rule the
// TV/laptop face keeps (Phase 2aa) is explicit for the
// phone too. The player script the iPhone face carries
// was spliced verbatim from the shared face in 2az —
// goFullscreen, the funnel, the exit pause, all of it —
// yet the phone played inline. The root cause is a
// readiness gate the shared face never meets: on
// iPhone there is no element fullscreen, so the entry
// is the video's webkitEnterFullscreen, and that call
// is dropped — silently — while the video has no
// data. webkitSupportsFullscreen stays false until
// the metadata lands, and since iOS 17 the entry
// wants data itself (readyState at HAVE_CURRENT_DATA).
// The standard requestFullscreen has no such
// condition, which is why the identical script works
// on the TV and laptop. But Play builds the element
// and assigns its source inside the press (Phase
// 2aj), so the first press — the one that matters —
// always called webkitEnterFullscreen on an empty
// element. These pins hold the fix: the native entry
// goes through enterNativeFullscreen, which enters at
// once when data is already there and otherwise
// stands a single one-time loadeddata watch and
// enters the moment data lands.

// playableEpisodeStore builds the one episode page
// the phone face plays from: a series, a season, and
// an episode carrying a media source (an episode
// without one is not Playable and renders no player).
func playableEpisodeStore(t *testing.T) (*catalog.Store, string) {
	t.Helper()
	series := &model.Item{
		ID: "show-fs", Name: "Fullscreen Show", Type: model.KindSeries, MediaType: "Video",
		ParentID: "lib-shows", ProductionYear: 2024, ChildCount: 1,
	}
	season := &model.Item{
		ID: "season-fs", Name: "Season 1", Type: model.KindSeason,
		ParentID: "show-fs", SeriesID: "show-fs", ChildCount: 1,
	}
	episode := &model.Item{
		ID: "ep-fs-1", Name: "The Fullscreen Episode", Type: model.KindEpisode, MediaType: "Video",
		ParentID: "season-fs", SeasonID: "season-fs", SeriesID: "show-fs",
		RunTimeTicks: 1_500_000_000,
		MediaSources: []model.MediaSource{{
			ID: "ms-ep-fs-1", Path: "/tv/fullscreen-show/ep1.mkv", Protocol: "File",
			Container: "mkv", SupportsDirectPlay: true,
		}},
	}
	store := catalog.New("")
	if err := store.Replace(
		[]*model.Item{{ID: "lib-shows", Name: "Shows", Type: model.KindCollectionFolder, CollectionType: model.CollectionTVShows, IsFolder: true}},
		[]*model.Item{series, season, episode},
	); err != nil {
		t.Fatal(err)
	}
	return store, "ep-fs-1"
}

// The fullscreen-on-Play wiring, on both kinds of
// page the phone face plays: a movie page and an
// episode page. Each carries the 2aa funnel (play,
// then fullscreen, one press), the standard route
// untouched, and the 2bc native route: the readiness
// split, the one-time watch, the paused guard.
func TestIPhonePlayerGoesFullscreenOnPlay(t *testing.T) {
	movieStore, movieID := testStore(t)
	episodeStore, episodeID := playableEpisodeStore(t)

	pages := map[string]string{
		"movie":   serveIPhone(t, ItemHandler(movieStore, testConfig(t)), iphoneItemRequest(movieID)),
		"episode": serveIPhone(t, ItemHandler(episodeStore, testConfig(t)), iphoneItemRequest(episodeID)),
	}
	for kind, body := range pages {
		for _, want := range []string{
			// The Play pill that drives the player.
			`<button type="button" class="playbtn" data-play aria-label="Play">▶</button>`,
			// The one funnel (Phase 2aa, carried by
			// the splice): play first, then ask for
			// fullscreen — in that order, same press.
			"video.play();\n      goFullscreen();",
			// The standard route, untouched: presence
			// check, the call, the swallowed rejection.
			`function goFullscreen() {`,
			`if (typeof video.requestFullscreen === "function") {`,
			`var p = video.requestFullscreen();`,
			`if (p && p.catch) p.catch(function () {});`,
			// The native route (Phase 2bc): behind
			// its presence check, the entry goes
			// through the readiness helper — never a
			// bare call on a possibly-empty element.
			`} else if (typeof video.webkitEnterFullscreen === "function") {`,
			`enterNativeFullscreen();`,
			// The readiness split: data already there
			// (HAVE_CURRENT_DATA) enters at once.
			`function enterNativeFullscreen() {`,
			`if (video.readyState >= 2) {`,
			`video.webkitEnterFullscreen();`,
			// No data yet: the single one-time watch
			// on loadeddata, self-removing, never
			// stacking, and unwilling to enter for a
			// press already paused away from.
			`if (nativeFSWatch) return;`,
			`nativeFSWatch = true;`,
			`video.removeEventListener("loadeddata", onData);`,
			`nativeFSWatch = false;`,
			`if (!video.paused) {`,
			`try { video.webkitEnterFullscreen(); } catch (err) {}`,
			`video.addEventListener("loadeddata", onData);`,
			// The pre-Play default stands: no player
			// element until Play builds it, and the
			// built element carries playsinline.
			`video.playsInline = true;`,
			`video.controls = true;`,
		} {
			if !strings.Contains(body, want) {
				t.Errorf("iPhone %s page missing fullscreen-on-Play wiring %q", kind, want)
			}
		}
		// Exactly one definition and one call site for
		// each helper: one press, one request.
		if n := strings.Count(body, "goFullscreen()"); n != 2 {
			t.Errorf("iPhone %s page: goFullscreen appears %d times, want 2 (definition + one call)", kind, n)
		}
		if n := strings.Count(body, "enterNativeFullscreen()"); n != 2 {
			t.Errorf("iPhone %s page: enterNativeFullscreen appears %d times, want 2 (definition + one call)", kind, n)
		}
		// webkitEnterFullscreen is called exactly
		// twice: the helper's ready-now call and its
		// deferred call. No bare call survives in
		// goFullscreen itself — that was the fault.
		if n := strings.Count(body, "video.webkitEnterFullscreen();"); n != 2 {
			t.Errorf("iPhone %s page: video.webkitEnterFullscreen() appears %d times, want 2 (both inside the readiness helper)", kind, n)
		}
		// No idle player element: the page builds it
		// on first Play (Phase 2aj).
		if strings.Contains(body, `<video`) {
			t.Errorf("iPhone %s page renders an idle player element", kind)
		}
	}
}

// The mate rule rides along (Phase 2ac): backing out
// of the native player — the iPhone player's Done —
// pauses playback. The phone's exit signal is the
// video's own webkitendfullscreen, the mate of the
// entry Play took in; the standard fullscreenchange
// guard stands beside it, and the pause itself is
// the shared helper, exactly one pause call on the
// page.
func TestIPhonePlayerPausesOnFullscreenExit(t *testing.T) {
	store, movieID := testStore(t)
	body := serveIPhone(t, ItemHandler(store, testConfig(t)), iphoneItemRequest(movieID))

	for _, want := range []string{
		`function pauseOnFullscreenExit() {`,
		`if (!video || video.paused) return;`,
		`try { video.pause(); } catch (err) {}`,
		`document.addEventListener("fullscreenchange", function () {`,
		`if (!document.fullscreenElement) pauseOnFullscreenExit();`,
		`video.addEventListener("webkitendfullscreen", pauseOnFullscreenExit);`,
		// The 2aa/2bc funnel stands: play, then
		// fullscreen, in the one handler.
		"video.play();\n      goFullscreen();",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("iPhone item page missing pause-on-fullscreen-exit wiring %q", want)
		}
	}
	if n := strings.Count(body, "video.pause()"); n != 1 {
		t.Errorf("video.pause() appears %d times, want 1 (the exit helper only)", n)
	}
	if n := strings.Count(body, "pauseOnFullscreenExit"); n != 3 {
		t.Errorf("pauseOnFullscreenExit appears %d times, want 3 (definition + 2 wirings)", n)
	}
}
