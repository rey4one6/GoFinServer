package webui

import (
	"regexp"
	"strings"
	"testing"
)

// Phase 2bb — the cast pictures standardized for
// computer viewing. A screenshot of a comedy
// item page showed the fault plainly: photo
// cards at the standard size, the no-photo slots blown
// up into oversized dark blocks — two sizes in one row.
//
// The root cause, measured in a real browser against
// the pre-fix tree (1440px viewport, 16px root): the
// photo's box computed to 148.8×223.2px; the
// placeholder's to 476.2×714.2px. The width rode on
// .cast-face in em (9.3em in the item page's desk
// block), and an em width resolves against the
// element's OWN font-size. The photo carries no
// font-size of its own, so its em was the column's
// 16px. The placeholder wears .cast-initial, whose
// whole job is a font-size (3.2em in the same block) —
// its em was 51.2px, and the one written size rendered
// at two sizes, the height following through the
// shared aspect-ratio.
//
// The fix is the settled Look Preview's own mechanism,
// ported at the build's standing sizes. The preview's
// cast comment states it outright: "the placeholder
// letter is sized in em, so the box must NOT be" — its
// size lives on the band/person in units the letter's
// font-size cannot inflate, and the face is
// width:100% of that slot. Here: .cast-person carries
// the width (9.3em, stepping to 8em — its font-size is
// the column's, identical for both card kinds), and
// .cast-face carries no width of its own in the desk
// gates, only the fill. Photo and placeholder fill the
// same slot by construction; no em-sized box remains
// on the face for the initial's font-size to inflate,
// so the two kinds cannot drift apart again.
//
// The TV face never shared the fault: its face width
// is 13cqw — a container unit, not a font-relative
// one — so the initial's font-size cannot move it
// (TestCastLargerTVFace's pin stands unmodified).

func TestCastStandardizedSlot(t *testing.T) {
	store, movieID := castStore(t, 7)
	body := renderItemPage(t, store, movieID)

	// Both card kinds wear the one face element inside
	// the one slot: a photo is an img.cast-face, a
	// no-photo card is a div.cast-face.cast-initial,
	// each the direct picture child of a .cast-person.
	if got := strings.Count(body, `<img class="cast-face"`); got != 4 {
		t.Errorf("cast band renders %d photo faces, want 4 of 7", got)
	}
	if got := strings.Count(body, `<div class="cast-face cast-initial">`); got != 3 {
		t.Errorf("cast band renders %d placeholder faces, want 3 of 7", got)
	}

	start := strings.Index(body, `<style id="gofin-item-styles">`)
	if start < 0 {
		t.Fatal("item page ships no gofin-item-styles block")
	}
	end := strings.Index(body[start:], "</style>")
	if end < 0 {
		t.Fatal("item styles block is not closed")
	}
	block := body[start : start+end]

	// The slot carries the only sizes in the desk
	// gates: the person's two steps, nothing else.
	// The face's one width rule is the fill.
	if !strings.Contains(block, `.cast-face { width: 100%; }`) {
		t.Error("the desk gates carry no face fill — the face must fill the slot")
	}
	faceWidths := regexp.MustCompile(`\.cast-face \{ width: [^}]*\}`).FindAllString(block, -1)
	if len(faceWidths) != 1 {
		t.Errorf("the desk gates carry %d face width rules %v, want the one fill", len(faceWidths), faceWidths)
	}
	// No em-sized box may ride the face or the initial
	// in these gates: an em width there resolves
	// against the initial's own font-size and the two
	// card kinds drift apart again — the fault itself.
	for _, bad := range []string{
		`.cast-face { width: 9.3em`,
		`.cast-face { width: 8em`,
		`.cast-initial { width:`,
		`.cast-initial { height:`,
	} {
		if strings.Contains(block, bad) {
			t.Errorf("desk gates carry %q — a sized box on the face/initial, the 2bb fault", bad)
		}
	}
	// The initial's rules in the gates size the letter
	// and nothing else.
	for _, m := range regexp.MustCompile(`\.cast-initial \{[^}]*\}`).FindAllString(block, -1) {
		if !strings.HasPrefix(m, `.cast-initial { font-size:`) || strings.Count(m, ";") != 1 {
			t.Errorf("desk .cast-initial rule %q sizes more than the letter", m)
		}
	}
	// The slot's steps stand as 2aw left them.
	for _, want := range []string{
		`.cast-person { width: 9.3em; }`,
		`.cast-person { width: 8em; }`,
	} {
		if !strings.Contains(block, want) {
			t.Errorf("desk gates missing the slot size %q", want)
		}
	}

	// The shared base rule still carries the one
	// aspect both kinds hang their height on — the
	// fill sets the width, this sets the rectangle,
	// and it is a single rule for img and div alike.
	if !strings.Contains(body, `width: 6.6em; aspect-ratio: 2 / 3; border-radius: .28rem; object-fit: cover;`) {
		t.Error("the shared .cast-face aspect rule changed — both kinds must hang on the one rectangle")
	}
}
