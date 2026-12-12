package webui

import (
	"strings"
	"testing"
)

// WO 011 — the stall-kill. The Broly fault's shape: a
// direct-play source whose container the browser claims
// and whose audio it can decode, while the video codec
// is beyond it — metadata loads, the playhead advances
// (0:14 on the browser's pill), no element error ever
// fires, and the old watchdog, keyed on readyState === 0
// alone, was already dead. These pins hold the two
// replacements: the codec-aware probe that asks the
// whole question before any source is set, and the
// progress watch that judges the playhead against the
// painted frames after metadata.
func TestPlayerStallKill(t *testing.T) {
	store, movieID := richMovieStore(t)
	body := renderItemPage(t, store, movieID)
	for _, want := range []string{
		// The probe's codec strings: the common video
		// codecs named the way canPlayType wants them,
		// HDR HEVC wearing its Main10 string.
		`case "h264": return "avc1.640028";`,
		`case "hevc": return (colorTransfer === "smpte2084" || colorTransfer === "arib-std-b67") ? "hev1.2.4.L120.B0" : "hev1.1.6.L120.B0";`,
		`case "av1": return "av01.0.05M.08";`,
		`case "aac": return "mp4a.40.2";`,
		// The question is asked whole, before the
		// direct source is set — and the direct source
		// still loads last when the answer is yes.
		`var probeType = codecProbeType(containerType);`,
		`if (!video.canPlayType(probeType)) {`,
		`if (!fellBack) video.src = directSrc;`,
		// The progress watch: armed at metadata and at
		// the playing event, sampling once a second.
		`video.addEventListener("playing", startStallWatch);`,
		`stallTimer = setInterval(checkStall, 1000);`,
		`function checkStall() {`,
		// The painted-frame counters, standard first.
		`function paintedFrameCount() {`,
		`video.getVideoPlaybackQuality()`,
		`q.totalVideoFrames`,
		`video.webkitDecodedFrameCount`,
		// Both verdicts fire the same one-time swap:
		// time advanced with no frame painted (the
		// 0:14 shape), or the playhead never moved.
		`if (stall.unpainted >= 2 || stall.stuck >= 4) fallBack();`,
		// A paused or seeking element is never judged.
		`if (!video || fellBack || video.paused || video.ended || seeking) { resetStall(); return; }`,
		// The swap continues at the spot reached,
		// never a restart.
		`video.currentTime = at;`,
		// The item's runtime rides the config
		// (Phase 2bn): the rich fixture's 1h 31m,
		// the total the progress bar reads when
		// the stream's own duration is Infinity.
		`data-runtime-ticks="54600000000"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("item page missing stall-kill wiring %q", want)
		}
	}
	// The probed codecs ride the play config, so the
	// probe's question is about THIS file.
	for _, want := range []string{`data-video-codec="h264"`, `data-audio-codec="aac"`} {
		if !strings.Contains(body, want) {
			t.Errorf("play config missing %q", want)
		}
	}
	// The old container-only question is gone: no
	// canPlayType call survives that asks about the
	// container alone.
	if strings.Contains(body, `video.canPlayType(containerType)`) {
		t.Error("player still asks the container-only question — the Broly fault's first half")
	}
}

// WO 011 — the play screen's real controls, in the
// Preview's shape: click the picture toggles pause, the
// white bar seeks by press and drag, and the chrome
// fades while the picture plays and the mouse and keys
// are idle.
func TestPlayScreenControlsAreReal(t *testing.T) {
	store, movieID := testStore(t)
	body := renderItemPage(t, store, movieID)
	for _, want := range []string{
		// The chrome is built in the Preview's
		// structure: box, state label, bar, track, fill.
		`boxEl.className = "play-box";`,
		`stateEl.className = "pb-state";`,
		`trackEl.className = "pb-track";`,
		`fillEl.className = "pb-fill";`,
		// Click the picture toggles pause/play.
		`video.addEventListener("click", togglePlay);`,
		`function togglePlay() {`,
		// The bar seeks: press and drag, by ratio.
		`trackEl.addEventListener("pointerdown", function (e) {`,
		`trackEl.setPointerCapture(e.pointerId);`,
		`video.currentTime = ratio * dur;`,
		// The bar's duration (Phase 2bn): the
		// element's own when it is finite, else the
		// item's runtime from the config — a
		// transcode's stream duration is Infinity,
		// and the fill must still paint.
		`function mediaDuration() {`,
		`config.getAttribute("data-runtime-ticks"`,
		`data-runtime-ticks="`,
		// The chrome fades on idle and returns on
		// movement.
		`boxEl.classList.add("idle");`,
		`boxEl.addEventListener("pointermove", showChrome);`,
		`}, 5000);`,
		// The bar paints off the real media clock.
		`video.addEventListener("timeupdate", paintChrome);`,
		`fillEl.style.width = pct + "%";`,
		// The mount stands at body level, outside
		// .wrap (Phase 2bq): inside the container,
		// the fixed screen sized to the whole page
		// and its bottom cluster stood below the
		// visible edge. Rendered, the mount sits
		// directly before the scripts block, past
		// the wrap's close.
		"</div>\n<div id=\"play-screen\" class=\"play-screen\" hidden></div>",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("item page missing play-screen control wiring %q", want)
		}
	}
}
