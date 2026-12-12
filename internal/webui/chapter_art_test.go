package webui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gofin/internal/catalog"
	"gofin/internal/model"
)

// rowTag returns the opening <a ...> tag of the v51 row
// linking to the given item, or "" when the page carries
// no such row. The row's data attributes all ride that
// one tag, so the tag is the unit the art rules write.
func rowTag(body, id string) string {
	href := `href="/web/item/` + id + `"`
	i := strings.Index(body, href)
	if i < 0 {
		return ""
	}
	start := strings.LastIndex(body[:i], "<a ")
	end := strings.Index(body[i:], ">")
	if start < 0 || end < 0 {
		return ""
	}
	return body[start : i+end+1]
}

// seasonEpisodeIDs lists a season's episode IDs in
// episode order, from the same query the item handler
// builds its season groups with.
func seasonEpisodeIDs(t *testing.T, store *catalog.Store, seasonID string) []string {
	t.Helper()
	eps := store.Query(catalog.Query{ParentID: seasonID, SortBy: "IndexNumber"}).Items
	ids := make([]string, 0, len(eps))
	for _, ep := range eps {
		ids = append(ids, ep.ID)
	}
	if len(ids) == 0 {
		t.Fatalf("season %s has no episodes in the store", seasonID)
	}
	return ids
}

// stillSplit partitions episode IDs by whether the
// episode carries its own still (its Primary image).
func stillSplit(t *testing.T, store *catalog.Store, ids []string) (withStill, withoutStill string) {
	t.Helper()
	for _, id := range ids {
		it, ok := store.Get(id)
		if !ok {
			t.Fatalf("episode %s missing from store", id)
		}
		if it.HasImage(model.ImagePrimary) {
			withStill = id
		} else {
			withoutStill = id
		}
	}
	return withStill, withoutStill
}

// TestEpisodePaneShowsChapterCapture pins Phase 2ar's
// headline: at the series page's episodes level, the
// wide pane shows the FOCUSED episode's own chapter
// capture. The row carries it in data-pane-poster —
// resolved server-side to the episode's own Primary
// image — and the shared driver's apply() prefers it
// for the pane, riding the same focus path that moves
// the pop. The row's own art does not move: data-poster
// still carries the season's cover (Phase 2ad).
func TestEpisodePaneShowsChapterCapture(t *testing.T) {
	store, seriesID, seasonID, epID := artShowStore(t, true, true)
	// artShowStore dresses this episode in its own still.
	if it, _ := store.Get(epID); !it.HasImage(model.ImagePrimary) {
		t.Fatal("first episode carries no still — the capture assertion would be hollow")
	}

	body := renderItemPage(t, store, seriesID)
	row := rowTag(body, epID)
	if row == "" {
		t.Fatal("series page carries no row for the episode")
	}
	if !strings.Contains(row, `data-pane-poster="`+posterURL(epID)+`"`) {
		t.Errorf("episode row does not offer its own chapter capture to the pane: %s", row)
	}
	if !strings.Contains(row, `data-poster="`+posterURL(seasonID)+`"`) {
		t.Errorf("episode row's own art moved — it must keep the season's cover: %s", row)
	}

	// The driver consults the pane picture on the focus
	// path: the preference is wired into apply(), not a
	// second driver or a poll.
	for _, want := range []string{
		`row.hasAttribute("data-pane-poster")`,
		`row.getAttribute("data-pane-poster")`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("series page missing pane-picture driver wiring %q", want)
		}
	}
}

// TestEpisodePaneFallsBackToSeasonCover pins the chain's
// second link at the pane: an episode with no still of
// its own shows the season's cover in the wide frame —
// the picture the frame held before Phase 2ar — while
// its row, like every episode row, wears the same cover.
func TestEpisodePaneFallsBackToSeasonCover(t *testing.T) {
	store, seriesID, seasonID, _ := artShowStore(t, true, true)
	_, withoutStill := stillSplit(t, store, seasonEpisodeIDs(t, store, seasonID))
	if withoutStill == "" {
		t.Fatal("no still-less episode in the fixture — the fallback assertion would be hollow")
	}
	body := renderItemPage(t, store, seriesID)
	row := rowTag(body, withoutStill)
	if row == "" {
		t.Fatal("series page carries no row for the still-less episode")
	}
	if !strings.Contains(row, `data-pane-poster="`+posterURL(seasonID)+`"`) {
		t.Errorf("still-less episode's pane picture is not the season's cover: %s", row)
	}
	if !strings.Contains(row, `data-poster="`+posterURL(seasonID)+`"`) {
		t.Errorf("still-less episode's row art is not the season's cover: %s", row)
	}
}

// TestEpisodePaneFallsBackToSeriesArt pins the chain's
// third link: season bare, series dressed — the pane
// borrows the series' art for a still-less episode, and
// an episode WITH a still still shows its own capture
// (the chain walks the episode first, family second).
func TestEpisodePaneFallsBackToSeriesArt(t *testing.T) {
	store, seriesID, seasonID, _ := artShowStore(t, false, true)
	withStill, withoutStill := stillSplit(t, store, seasonEpisodeIDs(t, store, seasonID))
	if withStill == "" || withoutStill == "" {
		t.Fatal("fixture needs one episode with a still and one without")
	}
	body := renderItemPage(t, store, seriesID)
	if row := rowTag(body, withoutStill); !strings.Contains(row, `data-pane-poster="`+posterURL(seriesID)+`"`) {
		t.Errorf("still-less episode's pane picture is not the series' art: %s", row)
	}
	if row := rowTag(body, withStill); !strings.Contains(row, `data-pane-poster="`+posterURL(withStill)+`"`) {
		t.Errorf("episode with a still lost its own capture to the family fallback: %s", row)
	}
}

// TestEpisodePaneDefaultWhenChainBare pins the chain's
// end since Phase 2cp: no still, no season art, no
// series art — the pane picture asks the episode's own
// capture slot (whose serve is the server's default
// capture) and the row art asks the family's bare slot
// (the season's Primary, whose serve is the default
// poster). Neither resolves empty any more: the faces'
// own placeholder tiles are retired, and the one
// branded default stands at the bottom of both chains.
func TestEpisodePaneDefaultWhenChainBare(t *testing.T) {
	store, seriesID, seasonID, _ := artShowStore(t, false, false)
	_, withoutStill := stillSplit(t, store, seasonEpisodeIDs(t, store, seasonID))
	if withoutStill == "" {
		t.Fatal("no still-less episode in the fixture — the placeholder assertion would be hollow")
	}
	body := renderItemPage(t, store, seriesID)
	row := rowTag(body, withoutStill)
	if row == "" {
		t.Fatal("series page carries no row for the still-less episode")
	}
	if !strings.Contains(row, `data-pane-poster="/Items/`+withoutStill+`/Images/Thumb?maxWidth=640&amp;maxHeight=360"`) {
		t.Errorf("bare-chain episode's pane picture does not ask its capture slot (the default capture's serve): %s", row)
	}
	if !strings.Contains(row, `data-poster="`+posterURL(seasonID)+`"`) {
		t.Errorf("bare-chain episode's row art does not ask the season's slot (the default poster's serve): %s", row)
	}
}

// TestChapterArtScopedToTheEpisodesLevel pins the scope
// from every other side: season rows carry no pane
// picture (the seasons level keeps its behaviour — the
// pane follows the season rows' own posters), and the
// season page's own episode list — a different surface,
// wearing no wide pane — renders its rows without one
// too. Only the series page's episodes windows offer a
// chapter capture to the pane.
func TestChapterArtScopedToTheEpisodesLevel(t *testing.T) {
	store, seriesID, seasonID, _ := artShowStore(t, true, true)
	body := renderItemPage(t, store, seriesID)

	seasonsWindow := body[:strings.Index(body, `data-level="episodes"`)]
	if strings.Contains(seasonsWindow, `data-pane-poster="`) {
		t.Error("seasons level rows carry a pane picture — the chapter art belongs to the episodes level only")
	}
	if row := rowTag(body, seasonID); strings.Contains(row, `data-pane-poster="`) {
		t.Errorf("season row carries a pane picture: %s", row)
	}

	seasonPage := renderItemPage(t, store, seasonID)
	if strings.Contains(seasonPage, `data-pane-poster="`) {
		t.Error("season page episode rows carry a pane picture — that surface is unchanged")
	}
}

// TestChapterArtPaneGeometryUntouched pins the guardrail
// The guardrail, stated three times: the wide pane is permanent
// and exists FOR this art — Phase 2ar changes the picture
// inside the frame, never the frame. The 2ak geometry
// stands to the pixel, and no new pane width, frame or
// glide rule arrives with the chapter art.
func TestChapterArtPaneGeometryUntouched(t *testing.T) {
	store, seriesID, _, _ := artShowStore(t, true, true)
	body := renderItemPage(t, store, seriesID)
	for _, want := range []string{
		`.v51.at-episodes .rail.pane { flex-basis: 42%; max-width: 680px; }`,
		`.v51.at-episodes .rail-poster { aspect-ratio: 16 / 9; }`,
		`.v51.at-episodes .rail-layer img { object-fit: contain; }`,
		`.rail.pane { transition: flex-basis 240ms var(--ease), max-width 240ms var(--ease); }`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("wide-pane geometry moved — Phase 2ar is the picture only: %q", want)
		}
	}
}

// Evidence dump (not a test of behaviour): renders the
// Phase 2ar series page for the record when
// GOFIN_EVIDENCE_DIR is set — the episodes windows carry
// the chapter captures in data-pane-poster beside the
// season covers in data-poster.
func TestEvidenceDumpSeriesPage2ar(t *testing.T) {
	dir := os.Getenv("GOFIN_EVIDENCE_DIR")
	if dir == "" {
		t.Skip("evidence dump not requested")
	}
	store, seriesID, _, _ := artShowStore(t, true, true)
	body := renderItemPage(t, store, seriesID)
	if err := os.WriteFile(filepath.Join(dir, "series-2ar-after.html"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}
