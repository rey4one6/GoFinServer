package webui

import (
	"strings"
	"testing"
)

// TestPlayerExitTearsDownToCleanItemPage pins WO 011's
// exit contract, which OVERRULES Phase 2ac's exit pin
// (exit → pause, player left embedded in the page).
// The words for this order: backing out returns
// to the item page with NOTHING — no embedded player
// left — and the Resume button still pressable. So the
// exit now TEARS DOWN: the Stopped report goes out
// (the report that writes the resume point in the
// server's user data — teardown never clears it), the
// element is paused, emptied and removed with its
// chrome, the play screen's mount is emptied and
// hidden, and offerResume re-points the page's Resume
// control at the spot playback reached. The signals
// are the exit itself, never a bare key guess: the
// standard fullscreenchange arriving with no
// fullscreen element left (the browser keeps Esc for
// the fullscreen exit), the video's webkitendfullscreen
// on the native route, and — for the overlay case,
// where no fullscreen was ever entered — the player's
// own capture-phase Escape handler.
func TestPlayerExitTearsDownToCleanItemPage(t *testing.T) {
	store, movieID := testStore(t)
	body := renderItemPage(t, store, movieID)
	for _, want := range []string{
		// The teardown itself: Stopped reported first,
		// then the pause, the source emptied, the
		// screen emptied and hidden.
		`function teardownPlayer() {`,
		`report("/Sessions/Playing/Stopped", endTicks, false, true);`,
		`try { v.pause(); } catch (err) {}`,
		`v.removeAttribute("src");`,
		`screenEl.innerHTML = "";`,
		`screenEl.hidden = true;`,
		// The resume point is offered back to the page.
		`offerResume(endTicks, wasEnded);`,
		`function offerResume(ticks, ended) {`,
		`resumeBtn.setAttribute("data-resume-ticks", String(Math.floor(ticks)));`,
		// The standard exit signal: the change event
		// tears down only when no fullscreen element
		// remains and a fullscreen was actually wanted.
		`document.addEventListener("fullscreenchange", function () {`,
		`if (!document.fullscreenElement && fullscreenWanted) {`,
		`teardownPlayer();`,
		// The native exit signal, on the video element.
		`video.addEventListener("webkitendfullscreen", teardownPlayer);`,
		// The overlay case: the player's own Escape,
		// capture phase, ahead of the page's drivers.
		`if (e.key === "Escape") {`,
		`exitPlayScreen();`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("item page missing exit-teardown wiring %q", want)
		}
	}
	// The retired Phase 2ac helper is gone: exit no
	// longer pauses-and-leaves the player standing.
	if strings.Contains(body, "pauseOnFullscreenExit") {
		t.Error("item page still carries Phase 2ac's pause-on-exit helper — WO 011 overruled it with teardown")
	}
	// Exactly one video.pause() call: the click toggle's.
	// (Teardown pauses through its saved element handle.)
	if n := strings.Count(body, "video.pause()"); n != 1 {
		t.Errorf("video.pause() appears %d times, want 1 (the click-to-pause toggle only)", n)
	}
	// Phase 2aa's funnel stands, in WO 011's form: play
	// first, then fullscreen, in the one handler.
	if !strings.Contains(body, "video.play();\n    goFullscreen();") {
		t.Error("Play funnel changed — play-then-fullscreen order lost")
	}
	if n := strings.Count(body, "goFullscreen()"); n != 2 {
		t.Errorf("goFullscreen appears %d times, want 2 (definition + one call)", n)
	}
	// The codec-aware capability probe stands.
	if !strings.Contains(body, `video.canPlayType(probeType)`) {
		t.Error("player lost the codec-aware capability probe")
	}
	// Non-fullscreen Escape navigation stands untouched:
	// the actions driver in the shared scripts still
	// follows Back on Escape (the player's capture
	// handler only acts while a player stands).
	if !strings.Contains(body, `if (e.key === "Escape")`) {
		t.Error("page lost the actions driver's Escape handling")
	}
}
