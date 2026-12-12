package webui

import (
	"fmt"
	"strings"
	"testing"

	"gofin/internal/catalog"
	"gofin/internal/model"
)

// Phase 2aq's cast band (queued as 2ap — the letter had
// already gone to the integration build in the tree's
// record), from the note over the live 2aj row: "just
// give me like top 5 with an arrow to go to next 5. and
// I like large rectangles more than circles. dont have
// the cast cluttering the page. standardize the size."
// The band shows the top five in billing order, pages
// by five behind an arrow at each end, every card one
// standardized portrait rectangle — a picture, or the
// initial in the same rectangle — and the page layout
// never grows: cards past the window render hidden and
// the driver swaps them in place.

// castStore builds a store whose one movie carries n
// people in billing order, alternating pictures so both
// card kinds ride every page.
func castStore(t *testing.T, n int) (*catalog.Store, string) {
	t.Helper()
	lib := &model.Item{ID: "lib-cast", Name: "Movies", Type: model.KindCollectionFolder, CollectionType: model.CollectionMovies, IsFolder: true, ChildCount: 1}
	movie := &model.Item{
		ID: "movie-cast", Name: "Cast Test Film", Type: model.KindMovie, MediaType: "Video",
		ParentID: "lib-cast", ProductionYear: 2021, Container: "mkv",
		MediaSources: []model.MediaSource{{
			ID: "ms-cast", Protocol: "File", Path: "/films/cast.mkv", Container: "mkv",
			MediaStreams: []model.MediaStream{
				{Type: "Video", Index: 0, Codec: "h264", Width: 1920, Height: 1080},
			},
		}},
	}
	for i := 1; i <= n; i++ {
		p := model.Person{
			Name: fmt.Sprintf("Member %02d", i),
			Role: fmt.Sprintf("Role %02d", i),
			Type: "Actor",
		}
		if i%2 == 1 {
			p.ImageURL = fmt.Sprintf("https://img.example/m%02d.jpg", i)
		}
		movie.People = append(movie.People, p)
	}
	store := catalog.New("")
	if err := store.Replace([]*model.Item{lib}, []*model.Item{movie}); err != nil {
		t.Fatal(err)
	}
	return store, movie.ID
}

func TestCastBandPagingMarkup(t *testing.T) {
	store, movieID := castStore(t, 15)
	body := renderItemPage(t, store, movieID)

	// Fifteen cards render, in billing order; the first
	// five stand shown, the other ten carry hidden —
	// the window is the render, the driver only swaps.
	// (Counts ride the card markup's own shape: the
	// driver script names the attribute too.)
	if got := strings.Count(body, `<div class="cast-person" data-cast-person`); got != 15 {
		t.Errorf("cast band renders %d cards, want 15", got)
	}
	if got := strings.Count(body, `<div class="cast-person" data-cast-person hidden>`); got != 10 {
		t.Errorf("cast band renders %d hidden cards, want 10 (pages two and three)", got)
	}
	first := strings.Index(body, `<span class="cast-name">Member 01</span>`)
	fifth := strings.Index(body, `<span class="cast-name">Member 05</span>`)
	sixth := strings.Index(body, `<span class="cast-name">Member 06</span>`)
	if !(0 <= first && first < fifth && fifth < sixth) {
		t.Error("cast cards out of billing order")
	}
	// Both card kinds wear the one rectangle: a picture
	// card and an initial card, identical class shape.
	if !strings.Contains(body, `<img class="cast-face" src="https://img.example/m01.jpg" alt="">`) {
		t.Error("picture card missing its rectangle face")
	}
	if !strings.Contains(body, `<div class="cast-face cast-initial">M</div>`) {
		t.Error("picture-less card missing the initial in the same rectangle")
	}
	// The arrows stand at the band's ends; Previous
	// starts disabled and invisible-in-place (its slot
	// kept), Next starts live.
	if !strings.Contains(body, `<button type="button" class="cast-nav off" data-cast-prev aria-label="Previous cast" disabled>`) {
		t.Error("previous arrow missing its rendered first-page state (off + disabled)")
	}
	if !strings.Contains(body, `<button type="button" class="cast-nav" data-cast-next aria-label="More cast">`) {
		t.Error("next arrow missing or not live on the first page")
	}
}

func TestCastBandArrowVisibilityByCount(t *testing.T) {
	// At and under the window the band is whole: no
	// arrows, nothing hidden — exactly five included.
	for _, n := range []int{1, 4, 5} {
		store, movieID := castStore(t, n)
		body := renderItemPage(t, store, movieID)
		if strings.Contains(body, `data-cast-prev aria-label`) || strings.Contains(body, `data-cast-next aria-label`) {
			t.Errorf("cast of %d renders paging arrows — the window holds it whole", n)
		}
		if strings.Contains(body, `<div class="cast-person" data-cast-person hidden>`) {
			t.Errorf("cast of %d renders hidden cards", n)
		}
	}
	// Six is the first cast that pages: both arrows,
	// exactly one card waiting behind the window.
	store, movieID := castStore(t, 6)
	body := renderItemPage(t, store, movieID)
	if !strings.Contains(body, `data-cast-prev aria-label`) || !strings.Contains(body, `data-cast-next aria-label`) {
		t.Error("cast of 6 renders no paging arrows")
	}
	if got := strings.Count(body, `<div class="cast-person" data-cast-person hidden>`); got != 1 {
		t.Errorf("cast of 6 renders %d hidden cards, want 1", got)
	}
}

func TestCastBandStyles(t *testing.T) {
	store, movieID := castStore(t, 6)
	body := renderItemPage(t, store, movieID)
	for _, want := range []string{
		// One standardized card: the face is a large
		// portrait rectangle, the pictures' own 2:3.
		`.cast-person { flex: 0 0 auto; width: 6.6em; text-align: center; }`,
		`width: 6.6em; aspect-ratio: 2 / 3; border-radius: .28rem; object-fit: cover;`,
		// The fallback fills the same rectangle, centred.
		`.cast-initial {`,
		`align-items: center; justify-content: center;`,
		// Fixed-height text lines: no card stands taller
		// than another, so the band never grows.
		`.cast-name { display: block; margin-top: .55em; height: 2.4em; overflow: hidden;`,
		`.cast-role { display: block; margin-top: .15em; height: 1.2em; overflow: hidden;`,
		// A hidden card is out of the row entirely.
		`.cast-person[hidden] { display: none; }`,
		// The arrow's focus is the house pop — scale and
		// brighten, no box (Phase 2af's rule).
		`.cast-nav:focus-visible { color: var(--fo); transform: scale(1.15); outline: none; }`,
		// An arrow with nowhere to go keeps its slot.
		`.cast-nav.off { opacity: 0; pointer-events: none; }`,
		// The phone keeps the standard size: the row
		// scrolls its overflow instead of shrinking.
		`.cast-row { overflow-x: auto; scrollbar-width: none; }`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("cast band missing style %q", want)
		}
	}
	// No circle survives in the cast rules: the old
	// disc's 50% radius is gone from the stylesheet.
	if strings.Contains(body, "cast-disc") {
		t.Error("the retired cast disc still has styles")
	}
}

func TestCastBandDriverWiring(t *testing.T) {
	store, movieID := castStore(t, 6)
	body := renderItemPage(t, store, movieID)
	for _, want := range []string{
		// The driver owns every band on the page.
		`document.querySelectorAll("[data-cast]").forEach(function (band) {`,
		// The window math: the page size is the face's
		// own (Phase 2aw) — four on the TV face, whose
		// 13cqw tiles are what the band holds beside
		// the rail; five everywhere else. The visible
		// set is exactly the focused page's slice.
		`var pageSize = document.documentElement.classList.contains("tv") ? 4 : 5;`,
		`var pages = Math.ceil(cards.length / pageSize);`,
		`c.hidden = Math.floor(i / pageSize) !== page;`,
		// The arrows' ends: disabled and slotted-off at
		// the window's edges.
		`prev.disabled = page === 0;`,
		`next.disabled = page === pages - 1;`,
		// Focus hands over when its arrow goes off.
		`if (document.activeElement === prev && prev.disabled) next.focus({ preventScroll: true });`,
		// ←/→ between the arrows are the band's own,
		// taken in the capture phase.
		`band.addEventListener("keydown", function (e) {`,
		`e.stopPropagation();`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("item page missing cast paging wiring %q", want)
		}
	}
}
