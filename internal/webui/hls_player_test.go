package webui

import (
	"strings"
	"testing"
)

// TestPlayerChoosesHLSWhenOffered pins Phase 2r: the player's
// one-time fallback swap chooses its target — a browser that
// natively plays HLS (canPlayType answers for
// application/vnd.apple.mpegurl: WebKit, i.e. Safari and every
// iOS browser) is swapped to the HLS master playlist, because
// WebKit's media loader refuses the progressive transcode's
// range-less stream; everyone else keeps the progressive
// transcode. The Phase 2p wiring (the container on the player
// element, the canPlayType capability probe, the one-time
// guard) must still be intact — both entry points (the
// capability probe and the error listener/watchdog) flow
// through this same fallBack.
func TestPlayerChoosesHLSWhenOffered(t *testing.T) {
	store, movieID := testStore(t)
	body := renderItemPage(t, store, movieID)
	for _, want := range []string{
		// The HLS choice: the mpegurl probe and the swap target
		// derived from the direct stream URL.
		`video.canPlayType("application/vnd.apple.mpegurl")`,
		`directSrc.replace("/stream?static=true", "/master.m3u8")`,
		// The replace guard: an unchanged string keeps the
		// progressive transcode target.
		`if (hlsSrc !== directSrc) target = hlsSrc;`,
		`video.src = target;`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("item page missing HLS choice wiring %q", want)
		}
	}
	// Phase 2p stands, grown codec-aware by WO 011: the
	// container rides on the play config, the capability
	// probe asks up front (container AND codecs now), and
	// the one-time guard line stands.
	for _, want := range []string{
		`data-container="mkv"`,
		`video.canPlayType(probeType)`,
		`if (!video || fellBack || transcodeSrc === directSrc) return;`,
		`video.addEventListener("error", fallBack)`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("item page lost Phase 2p wiring %q", want)
		}
	}
	// The markup still opens on the direct stream.
	if !strings.Contains(body, "/Videos/"+movieID+"/stream?static=true") {
		t.Error("player markup no longer starts from the direct-play stream")
	}
}
