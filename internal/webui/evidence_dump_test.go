package webui

import (
	"os"
	"path/filepath"
	"testing"

	"gofin/internal/model"
)

// Evidence dump (not a test of behaviour): renders the
// Phase 2aj item pages for the record when
// GOFIN_EVIDENCE_DIR is set — the rich movie (specs,
// subtitle menu with a bitmap track, cast, a standing
// resume point, a recorded thumbs up), the plain
// catalogue movie as today's library actually carries
// it (no streams probed for subtitles, no people), and
// an episode (season-cover art, locator in the rail).
func TestEvidenceDumpItemPages2aj(t *testing.T) {
	dir := os.Getenv("GOFIN_EVIDENCE_DIR")
	if dir == "" {
		t.Skip("evidence dump not requested")
	}
	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	rich, richID := richMovieStore(t)
	up := true
	write("item-rich-after.html", renderItemPageWithUserData(t, rich, richID, func(string) ItemUserData {
		return ItemUserData{PlaybackPositionTicks: 1230000000, Likes: &up}
	}))
	plain, plainID := testStore(t)
	write("item-plain-after.html", renderItemPage(t, plain, plainID))
	epStore, _, _, epIDs := testShowStore(t)
	write("item-episode-after.html", renderItemPage(t, epStore, epIDs[0]))
}

// Evidence dump: renders the Phase 2al cast page when
// GOFIN_EVIDENCE_DIR is set — the rich movie reseeded with
// People in the exact shapes the phase's sources produce:
// TMDB-mapped entries (billing order, w185 profile URLs,
// a kept Director after the cast) and a picture-less actor
// (the initial disc). The metadata and scan suites prove
// the fill itself; this page is the row it lights up.
func TestEvidenceDumpCastPage2al(t *testing.T) {
	dir := os.Getenv("GOFIN_EVIDENCE_DIR")
	if dir == "" {
		t.Skip("evidence dump not requested")
	}
	store, movieID := richMovieStore(t)
	it, ok := store.Get(movieID)
	if !ok {
		t.Fatal("rich movie missing from its store")
	}
	it.People = []model.Person{
		{Name: "Ada Example", Role: "Hero", Type: "Actor", ImageURL: "http://tmdb.test/t/p/w185/ada.jpg"},
		{Name: "Bob Sample", Role: "Villain", Type: "Actor"},
		{Name: "Dee Director", Type: "Director", ImageURL: "http://tmdb.test/t/p/w185/dee.jpg"},
	}
	body := renderItemPage(t, store, movieID)
	if err := os.WriteFile(filepath.Join(dir, "item-cast-after.html"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// Evidence dump: renders the cast-band pages for the
// Phase 2aq redesign (queued as "2ap"; the letter had
// already gone to the integration build in the tree's
// record) when GOFIN_EVIDENCE_DIR is set — the rich
// movie reseeded with twelve people (pages of five,
// five, and a partial two) and with six (one full page
// and a remainder of one). Run before the phase's edits
// for the before pages and after for the after pages;
// the file names are the same, the caller renames
// between runs. Alternating members carry pictures so
// both card kinds ride every page.
func TestEvidenceDumpCastBand2aq(t *testing.T) {
	dir := os.Getenv("GOFIN_EVIDENCE_DIR")
	if dir == "" {
		t.Skip("evidence dump not requested")
	}
	seed := func(n int) string {
		store, movieID := richMovieStore(t)
		it, ok := store.Get(movieID)
		if !ok {
			t.Fatal("rich movie missing from its store")
		}
		it.People = nil
		for i := 1; i <= n; i++ {
			p := model.Person{
				Name: "Cast Member " + string(rune('A'+i-1)),
				Role: "Role " + string(rune('A'+i-1)),
				Type: "Actor",
			}
			if i%2 == 1 {
				p.ImageURL = "http://tmdb.test/t/p/w185/member.jpg"
			}
			it.People = append(it.People, p)
		}
		return renderItemPage(t, store, movieID)
	}
	if err := os.WriteFile(filepath.Join(dir, "cast-12.html"), []byte(seed(12)), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "cast-6.html"), []byte(seed(6)), 0o644); err != nil {
		t.Fatal(err)
	}
}

// Evidence dump: renders the Phase 2ak series page (the
// dressed test show — season and series art on, so the
// episode rows carry the season's cover) when
// GOFIN_EVIDENCE_DIR is set. Run before the phase's edits
// for the before page and after for the after page; the
// file name is the same, the caller renames between runs.
func TestEvidenceDumpSeriesPage2ak(t *testing.T) {
	dir := os.Getenv("GOFIN_EVIDENCE_DIR")
	if dir == "" {
		t.Skip("evidence dump not requested")
	}
	store, seriesID, _, _ := artShowStore(t, true, true)
	body := renderItemPage(t, store, seriesID)
	if err := os.WriteFile(filepath.Join(dir, "series-page.html"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}
