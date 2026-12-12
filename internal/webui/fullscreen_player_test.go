package webui

import (
	"strings"
	"testing"
)

// TestPlayerGoesFullscreenOnPlay pins WO 011 (building on
// Phase 2aa): pressing Play starts playback AND takes the
// play screen fullscreen, as one act. Every road to Play —
// mouse click, touch tap, and the keyboard (Play holds
// focus by default; the actions driver's Enter activates
// the button through this same click handler) — funnels
// through the one click listener, inside the user gesture
// the fullscreen API requires. What goes fullscreen is
// the PLAY SCREEN element, never the video: the screen
// carries GoFin's own chrome (the Preview's bottom bar),
// so the browser's native control pill — the old face's
// fullscreen chrome, back when the built element set
// controls = true — never appears. Native controls are
// never switched on at all now. Fullscreen is a garnish,
// never a gate: the request sits in a try/catch with its
// rejection swallowed, AFTER play() is called, and the
// play screen is a fixed overlay besides, so a failure
// leaves the screen standing alone over the item page
// and the source selection untouched.
func TestPlayerGoesFullscreenOnPlay(t *testing.T) {
	store, movieID := testStore(t)
	body := renderItemPage(t, store, movieID)
	for _, want := range []string{
		// The helper: the screen element's standard API
		// first, its WebKit form behind it, the video's
		// native entry as the last resort, all behind
		// presence checks inside a try/catch.
		`function goFullscreen() {`,
		`if (typeof screenEl.requestFullscreen === "function") {`,
		`var p = screenEl.requestFullscreen();`,
		`} else if (typeof screenEl.webkitRequestFullscreen === "function") {`,
		`screenEl.webkitRequestFullscreen();`,
		// The one funnel: the Play handler plays first,
		// then asks for fullscreen — in that order, in
		// the same handler.
		"video.play();\n    goFullscreen();",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("item page missing fullscreen-on-Play wiring %q", want)
		}
	}
	// Exactly one definition and one call site: one press,
	// one request — no second trigger hides in the fallback
	// or the play-event path.
	if n := strings.Count(body, "goFullscreen()"); n != 2 {
		t.Errorf("goFullscreen appears %d times, want 2 (definition + one call)", n)
	}
	if n := strings.Count(body, "requestFullscreen"); n != 2 {
		t.Errorf("requestFullscreen appears %d times, want 2 (presence check + call)", n)
	}
	// The player is built by the script on Play and
	// carries playsinline (Phase 2n) — and never native
	// controls: the custom chrome is the only chrome.
	if !strings.Contains(body, `video = document.createElement("video");`) || !strings.Contains(body, `video.playsInline = true;`) {
		t.Error("built player lost its createElement/playsinline wiring")
	}
	if strings.Contains(body, `video.controls = true;`) {
		t.Error("built player switches native controls on — WO 011 retired the browser's pill")
	}
	// No embedded player in the served page: no <video>
	// element, and the old #player-slot embed model is
	// gone entirely — only the hidden play config and
	// the empty play-screen mount stand.
	if strings.Contains(body, `<video`) {
		t.Error("item page renders a player element — WO 011 builds it on Play, into the play screen only")
	}
	if strings.Contains(body, `player-slot`) {
		t.Error("item page still carries the retired player-slot embed")
	}
	for _, want := range []string{`id="play-config"`, `id="play-screen"`} {
		if !strings.Contains(body, want) {
			t.Errorf("item page missing %q", want)
		}
	}
	// The codec-aware probe stands behind the funnel
	// (its own pins live in webui_test.go's
	// TestPlayerCapabilityLedStart and play_screen_test.go).
	if !strings.Contains(body, `video.canPlayType(probeType)`) {
		t.Error("player lost the codec-aware capability probe")
	}
}
