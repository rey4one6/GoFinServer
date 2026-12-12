package webui

import (
	"net/http/httptest"
	"strings"
	"testing"
)

// Phase 2aw — cast cards larger, on the owner's press:
// size wins over count. On the TV face the tiles take
// the full research rung (13cqw squares, ≈250px at a
// 1920 wrap, up from 2tv's 11cqw fit compromise) and
// the paging window pays for it — four at a time when
// the band carries arrows, read off the detector's own
// class by the shared driver. On the desk face the
// standardized portrait card steps from 6.6em to 9.3em
// (≈106px to ≈149px at the 16px root) with the strip's
// spacing narrowed to house the wider cards, in a
// page-local style block gated above the phone seam.
// The phone face is out of scope by the owner's word:
// its rules and sizes stand exactly as Phase 2aq left
// them, and these pins hold that line.
//
// The phase's independent proof found the one crowd
// the desk growth brings: the 9.3em band, arrows and
// all, outgrows the detail column below a ≈1424px
// viewport — the two commonest laptop widths. The
// step-down below answers it inside the same block:
// the mid band runs an 8em card, the full size keeps
// every width where it fits.

func TestCastLargerTVFace(t *testing.T) {
	store, movieID := castStore(t, 12)
	body := renderItemPage(t, store, movieID)
	for _, want := range []string{
		// The full rung: 13cqw squares, person and
		// face at the one size.
		`html.tv .cast-person { width: 13cqw; }`,
		`html.tv .cast-face { width: 13cqw; aspect-ratio: 1 / 1; }`,
		// The window pays: the driver reads the
		// detector's class and pages a paged band by
		// four on this face.
		`var pageSize = document.documentElement.classList.contains("tv") ? 4 : 5;`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("item page missing TV cast growth %q", want)
		}
	}
	// The 2tv compromise size survives in no shipped
	// rule (the TV block's own comment keeps the
	// number as history; the rules are what render).
	for _, gone := range []string{
		`.cast-person { width: 11cqw; }`,
		`.cast-face { width: 11cqw;`,
	} {
		if strings.Contains(body, gone) {
			t.Errorf("the retired 11cqw cast rule still ships: %q", gone)
		}
	}
}

func TestCastLargerWideFaceBlock(t *testing.T) {
	store, movieID := castStore(t, 12)
	body := renderItemPage(t, store, movieID)

	// The growth ships page-local, in the item page's
	// own style block (the Phase 2au discipline), so
	// no other page's render carries it.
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
		// Gated above the phone seam: below 761px
		// none of this applies, ever.
		`@media (min-width: 761px) {`,
		// The standardized card, a clear step up:
		// 6.6em → 9.3em, the 2:3 rectangle kept (the
		// aspect rides the shared .cast-face rule).
		// Phase 2bb: the size rides the slot alone —
		// the face carries no width of its own, it
		// fills the person (the settled Look Preview's
		// mechanism: its --castw lives on the band and
		// the face is width:100%). The pin this
		// replaces (`.cast-face { width: 9.3em; }`) was
		// the fault itself: an em width on the face
		// resolves against the element's own font-size,
		// and the placeholder's .cast-initial font-size
		// inflated its box to 476px against the photo's
		// 149px. TestCastStandardizedSlot carries the
		// full pin.
		`.cast-person { width: 9.3em; }`,
		`.cast-face { width: 100%; }`,
		// The strip's spacing gives back the room:
		// row gap 1.2em → .8em, band gap .8em → .6em,
		// arrow 2.4em → 2em.
		`.cast-row { gap: .8em; }`,
		`.cast-band { gap: .6em; }`,
		`.cast-nav { width: 2em; }`,
		// The fallback initial grows with its card.
		`.cast-initial { font-size: 3.2em; }`,
	} {
		if !strings.Contains(block, want) {
			t.Errorf("item styles block missing %q", want)
		}
	}
	// Every growth rule sits inside the gate: the
	// block's media query opens before the first cast
	// rule and the block holds no cast rule outside it.
	gate := strings.Index(block, `@media (min-width: 761px) {`)
	firstRule := strings.Index(block, `.cast-band { gap: .6em; }`)
	if gate < 0 || firstRule < gate {
		t.Error("a cast growth rule sits outside the min-width gate")
	}
	// The block rides after the shared styles, so its
	// equal-specificity rules win by order on the desk
	// face (the TV head's class-gated rules outrank it
	// on theirs, as TestCastLargerTVFace pins).
	base := strings.Index(body, `.cast-person { flex: 0 0 auto; width: 6.6em; text-align: center; }`)
	if base < 0 || start < base {
		t.Error("the item styles block does not ride after the shared cast rules")
	}

	// Page-local means page-local: the home render
	// carries no trace of the block.
	req := httptest.NewRequest("GET", "/", nil)
	rec := httptest.NewRecorder()
	HomeHandler(store, testConfig(t))(rec, req)
	if strings.Contains(rec.Body.String(), "gofin-item-styles") {
		t.Error("the home page ships the item page's cast growth block")
	}
}

func TestCastLargerPhoneUntouched(t *testing.T) {
	store, movieID := castStore(t, 12)
	body := renderItemPage(t, store, movieID)

	// The shared card the phone renders stands at
	// Phase 2aq's standard size, in the shared styles
	// the phone block inherits.
	for _, want := range []string{
		`.cast-person { flex: 0 0 auto; width: 6.6em; text-align: center; }`,
		`width: 6.6em; aspect-ratio: 2 / 3; border-radius: .28rem; object-fit: cover;`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the standing cast card changed: missing %q", want)
		}
	}
	// The phone block itself gains no cast sizing: the
	// only cast rules inside the max-width seam are
	// the ones Phase 2aq left there (the scrolling
	// row, the name and role sizes).
	start := strings.Index(body, `@media (max-width: 760px) {`)
	if start < 0 {
		t.Fatal("phone media block not found")
	}
	end := strings.Index(body[start:], `@media (min-width: 761px) {`)
	if end < 0 {
		t.Fatal("phone media block is not closed by the wide seam")
	}
	phone := body[start : start+end]
	for _, bad := range []string{`.cast-person`, `.cast-face`, `9.3em`, `13cqw`} {
		if strings.Contains(phone, bad) {
			t.Errorf("phone block carries cast growth %q — the phone face is out of scope", bad)
		}
	}
	for _, want := range []string{
		`.cast-row { overflow-x: auto; scrollbar-width: none; }`,
		`.cast-name { font-size: .8rem; }`,
		`.cast-role { font-size: .72rem; }`,
	} {
		if !strings.Contains(phone, want) {
			t.Errorf("phone block lost its standing cast rule %q", want)
		}
	}
}

func TestCastLargerStepDown(t *testing.T) {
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

	// The step is its own gate inside the same block:
	// the wide seam below, and above it the first
	// width where the full size fits (the math below).
	gate := strings.Index(block, `@media (min-width: 761px) and (max-width: 1423px) {`)
	if gate < 0 {
		t.Fatal("item styles block carries no mid-band step gate")
	}
	step := block[gate:]
	for _, want := range []string{
		// The mid-band card: the slot steps to 8em,
		// the 2:3 rectangle still riding the shared
		// base rule. Phase 2bb: the step carries no
		// face width of its own (the pin this replaces,
		// `.cast-face { width: 8em; }`, was the same
		// em-inflation fault at the smaller step) —
		// the fill from the main gate governs, so the
		// face is the slot at both steps by the one
		// rule.
		`.cast-person { width: 8em; }`,
		// The fallback initial scales with its
		// rectangle: 3.2em × 8/9.3 ≈ 2.75em.
		`.cast-initial { font-size: 2.75em; }`,
	} {
		if !strings.Contains(step, want) {
			t.Errorf("mid-band step missing %q", want)
		}
	}
	if strings.Contains(step, `.cast-face { width:`) {
		t.Error("the step gate carries its own face width — Phase 2bb leaves the fill from the main gate as the one face rule")
	}
	// The step rides after the full-size rules, so in
	// the band where both gates match, its
	// equal-specificity widths win by order; above the
	// gate only the full size remains, and it stands.
	full := strings.Index(block, `.cast-person { width: 9.3em; }`)
	if full < 0 {
		t.Fatal("the full-size cast rule is gone")
	}
	if strings.Index(step, `.cast-person { width: 8em; }`) < 0 || gate < full {
		t.Error("the step does not ride after the full-size rules")
	}

	// The fit math the sizes come from, in the open.
	// The band as this block leaves it: five cards,
	// four row gaps of .8em, two band gaps of .6em,
	// and — when the cast pages — a 2em arrow at each
	// end. The detail column beside the rail runs
	// 0.616875 × the viewport. Sizes are em at the
	// 16px root.
	band := func(tile float64) float64 {
		return (5*tile + 4*0.8 + 2*0.6 + 2*2.0) * 16
	}
	column := func(viewport float64) float64 {
		return 0.616875 * viewport
	}
	// The full size is worth its crowd only where it
	// fits: 54.9em of band first fits the column at a
	// 1424px viewport, not at 1423 — the step gate's
	// top edge is that line.
	if band(9.3) > column(1423) {
		// expected: the crowd the proof measured
	} else {
		t.Error("the 9.3em band fits at 1423px — the step gate's top edge is wrong")
	}
	if band(9.3) > column(1424) {
		t.Errorf("the 9.3em band (%vpx) does not fit the column at 1424px (%vpx)", band(9.3), column(1424))
	}
	// The step size earns its place at the common
	// laptop widths: at 1280 the band fits with a
	// small margin (15.2px), at 1366 with room.
	if spare := column(1280) - band(8); spare < 10 || spare > 25 {
		t.Errorf("the 8em band's margin at 1280px is %vpx, want a small one (~15px)", spare)
	}
	if band(8) > column(1366) {
		t.Errorf("the 8em band (%vpx) does not fit the column at 1366px (%vpx)", band(8), column(1366))
	}
	// A cast of five or fewer carries no arrows, and
	// the step size houses it at 1280 too.
	if noArrows := (5*8 + 4*0.8) * 16; noArrows > column(1280) {
		t.Errorf("the 8em band without arrows (%vpx) does not fit at 1280px (%vpx)", noArrows, column(1280))
	}
	// Above the gate nothing changes: the full size
	// fits its widths, 1440 and 1920 among them.
	for _, v := range []float64{1440, 1920} {
		if band(9.3) > column(v) {
			t.Errorf("the 9.3em band (%vpx) does not fit the column at %vpx (%vpx)", band(9.3), v, column(v))
		}
	}
}
