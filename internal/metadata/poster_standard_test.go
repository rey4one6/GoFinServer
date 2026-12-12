package metadata

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gofin/internal/model"
)

// Phase 2co: the fleet pass's poster-standard admission
// (needsPosterStandard). Round 1 of WO 051 tightened the
// poster judgment to exact 2:3, but RefreshAll only ever
// admitted items the older gates let in — a complete
// item's poster was never re-judged, and the landing
// pass re-pulled 19 of the 33 off-standard posters in
// the real library, leaving the complete items' 680×1000
// art in place. These tests pin the third admission:
// the fleet pass re-judges every recorded poster, a
// single-item refresh never does, and a pulled poster's
// exact replacement ends the admission forever.

// completeMovie builds a movie that is complete in every
// field the older gates read — overview, People, a
// stored TMDB id, a conforming backdrop — carrying a
// real on-disk poster of the given dimensions.
func completeMovie(t *testing.T, posterW, posterH int) (*model.Item, string) {
	t.Helper()
	dir := t.TempDir()
	poster := filepath.Join(dir, "poster.jpg")
	writeJPEG(t, poster, posterW, posterH)
	backdrop := filepath.Join(dir, "fanart.jpg")
	writeJPEG(t, backdrop, 1920, 1080)
	it := &model.Item{
		ID: "movie-1", Name: "Test Movie", Type: model.KindMovie,
		Overview:       "Already here.",
		ProductionYear: 2020,
		ProviderIds:    map[string]string{"Tmdb": "222"},
		People:         []model.Person{{Name: "Kept Person", Type: "Actor"}},
	}
	it.SetImages([]model.ImageRef{
		{Type: model.ImagePrimary, Index: 0, Path: poster},
		{Type: model.ImageBackdrop, Index: 0, Path: backdrop},
	})
	return it, poster
}

// TestFleetPassAdmitsOffStandardPoster: the complete
// movie above with a 680×1000 poster is invisible to a
// single-item refresh (the older gates hold, no calls),
// admitted by the fleet pass, which re-pulls the poster
// once at w500 — and silent forever after.
func TestFleetPassAdmitsOffStandardPoster(t *testing.T) {
	ft := artTransport()
	cacheDir := t.TempDir()
	r := NewRefresher(testClient(ft), cacheDir)
	it, poster := completeMovie(t, 680, 1000)

	if r.RefreshItem(it, []*model.Item{it}) {
		t.Fatal("RefreshItem changed a complete item — the older gates must hold")
	}
	if len(ft.calls) != 0 {
		t.Fatalf("RefreshItem made calls: %v", ft.calls)
	}

	if got := r.RefreshAll([]*model.Item{it}); got != 1 {
		t.Fatalf("RefreshAll changed = %d, want 1 (the poster re-pull)", got)
	}
	if n := ft.count("/t/p/w500/poster.jpg"); n != 1 {
		t.Errorf("poster downloaded %d times, want 1", n)
	}
	if n := ft.count("/t/p/w1280/backdrop.png"); n != 0 {
		t.Errorf("backdrop downloaded %d times, want 0 (conforming art blocks nothing, is never pulled)", n)
	}
	ref, _ := it.ImageByType(model.ImagePrimary, 0)
	if ref.Path == poster || !strings.HasPrefix(ref.Path, cacheDir) {
		t.Errorf("Primary = %q, want the pulled cache copy under %q", ref.Path, cacheDir)
	}
	if r.ArtworkSkipped != 1 || r.ArtworkPulled != 1 {
		t.Errorf("ArtworkSkipped/ArtworkPulled = %d/%d, want 1/1 (backdrop skipped, poster pulled)",
			r.ArtworkSkipped, r.ArtworkPulled)
	}

	calls := len(ft.calls)
	if got := r.RefreshAll([]*model.Item{it}); got != 0 {
		t.Errorf("second RefreshAll changed = %d, want 0", got)
	}
	if len(ft.calls) != calls {
		t.Errorf("second RefreshAll made %d calls, want 0", len(ft.calls)-calls)
	}
}

// TestFleetPassLeavesExactPosterAlone: the same
// complete movie with an exactly-standard poster is
// never admitted at all — no change, no calls.
func TestFleetPassLeavesExactPosterAlone(t *testing.T) {
	ft := artTransport()
	r := NewRefresher(testClient(ft), t.TempDir())
	it, poster := completeMovie(t, 500, 750)

	if got := r.RefreshAll([]*model.Item{it}); got != 0 {
		t.Errorf("RefreshAll changed = %d, want 0", got)
	}
	if len(ft.calls) != 0 {
		t.Errorf("RefreshAll made calls for an exactly-standard poster: %v", ft.calls)
	}
	if ref, _ := it.ImageByType(model.ImagePrimary, 0); ref.Path != poster {
		t.Errorf("Primary = %q, want the untouched local file %q", ref.Path, poster)
	}
}

func seasonPosterTransport() *fakeTransport {
	return &fakeTransport{respond: func(url string) (string, int) {
		switch {
		case strings.Contains(url, "/tv/999/season/1"):
			return `{"name":"Season 1","overview":"Season overview.","air_date":"2021-03-02","poster_path":"/seasonposter.jpg"}`, 200
		case strings.Contains(url, "/tv/999"):
			return `{
				"id":999,"name":"Test Show","overview":"Show overview.",
				"first_air_date":"2021-03-02","vote_average":8.25,
				"poster_path":"/showposter.jpg","backdrop_path":"/showbackdrop.jpg",
				"genres":[{"id":18,"name":"Drama"}],
				"content_ratings":{"results":[{"iso_3166_1":"US","rating":"TV-MA"}]}
			}`, 200
		case strings.Contains(url, "/t/p/w500/seasonposter.jpg"):
			return "SEASONPOSTER", 200
		case strings.Contains(url, "/t/p/w500/showposter.jpg"):
			return "SHOWPOSTER", 200
		case strings.Contains(url, "/t/p/w1280/showbackdrop.jpg"):
			return "SHOWBG", 200
		}
		return `{}`, 404
	}}
}

// posterShowFixture builds a series that is complete
// (overview, People, stored id, an exactly-standard
// poster) over a season that is likewise complete
// except for its 680×1000 poster.
func posterShowFixture(t *testing.T) (series, season *model.Item, seasonPoster string) {
	t.Helper()
	dir := t.TempDir()
	seriesPoster := filepath.Join(dir, "series-poster.jpg")
	writeJPEG(t, seriesPoster, 500, 750)
	seasonPoster = filepath.Join(dir, "season-poster.jpg")
	writeJPEG(t, seasonPoster, 680, 1000)
	series = &model.Item{
		ID: "series-1", Name: "Test Show", Type: model.KindSeries,
		Overview:    "Show overview.",
		ProviderIds: map[string]string{"Tmdb": "999"},
		People:      []model.Person{{Name: "Agg Cast", Type: "Actor"}},
	}
	series.SetImages([]model.ImageRef{{Type: model.ImagePrimary, Index: 0, Path: seriesPoster}})
	premiere := time.Date(2021, 3, 2, 0, 0, 0, 0, time.UTC)
	season = &model.Item{
		ID: "season-1", Name: "Season 1", Type: model.KindSeason,
		ParentID: "series-1", IndexNumber: model.IntPtr(1),
		Overview:     "Season overview.",
		PremiereDate: &premiere,
	}
	season.SetImages([]model.ImageRef{{Type: model.ImagePrimary, Index: 0, Path: seasonPoster}})
	return series, season, seasonPoster
}

// TestFleetPassReachesSeasonPoster: the fleet pass
// reaches the off-standard season poster under a
// complete series — the series itself is never
// admitted and makes no calls; the season's poster
// re-pulls once.
func TestFleetPassReachesSeasonPoster(t *testing.T) {
	ft := seasonPosterTransport()
	cacheDir := t.TempDir()
	r := NewRefresher(testClient(ft), cacheDir)
	series, season, seasonPoster := posterShowFixture(t)
	seriesPoster, _ := series.ImageByType(model.ImagePrimary, 0)
	items := []*model.Item{series, season}

	if got := r.RefreshAll(items); got != 1 {
		t.Fatalf("RefreshAll changed = %d, want 1 (the season poster only)", got)
	}
	if n := ft.count("/t/p/w500/seasonposter.jpg"); n != 1 {
		t.Errorf("season poster downloaded %d times, want 1", n)
	}
	if n := len(ft.calls); n != 2 {
		t.Errorf("fleet pass made %d calls, want 2 (season details + its poster): %v", n, ft.calls)
	}
	ref, _ := season.ImageByType(model.ImagePrimary, 0)
	if ref.Path == seasonPoster || !strings.HasPrefix(ref.Path, cacheDir) {
		t.Errorf("season Primary = %q, want the pulled cache copy under %q", ref.Path, cacheDir)
	}
	if ref, _ := series.ImageByType(model.ImagePrimary, 0); ref.Path != seriesPoster.Path {
		t.Errorf("series Primary = %q, want the untouched file %q", ref.Path, seriesPoster.Path)
	}

	if got := r.RefreshAll(items); got != 0 {
		t.Errorf("second RefreshAll changed = %d, want 0", got)
	}
	if n := ft.count("/t/p/w500/seasonposter.jpg"); n != 1 {
		t.Errorf("season poster downloaded %d times after the second pass, want still 1", n)
	}
}

// TestCascadeReachesSeasonPoster pins the cascade road
// specifically: a series admitted for another reason
// (here the credits pass — it has no People) carries
// its season's off-standard poster with it when the
// fleet admissions ride along, and does not when the
// poster admission is withheld (a single-item shape).
func TestCascadeReachesSeasonPoster(t *testing.T) {
	// With the poster admission: the season poster pulls.
	ft := seasonPosterTransport()
	cacheDir := t.TempDir()
	r := NewRefresher(testClient(ft), cacheDir)
	series, season, _ := posterShowFixture(t)
	series.People = nil
	items := []*model.Item{series, season}

	if !r.refreshItem(series, items, true, true) {
		t.Fatal("refreshItem with the fleet admissions returned false, want the season change")
	}
	if n := ft.count("/t/p/w500/seasonposter.jpg"); n != 1 {
		t.Errorf("season poster downloaded %d times, want 1 (the cascade reached it)", n)
	}
	if ref, _ := season.ImageByType(model.ImagePrimary, 0); !strings.HasPrefix(ref.Path, cacheDir) {
		t.Errorf("season Primary = %q, want the pulled cache copy under %q", ref.Path, cacheDir)
	}

	// Without it: the same series refreshes itself, and
	// the season poster is left exactly as it was.
	ft2 := seasonPosterTransport()
	r2 := NewRefresher(testClient(ft2), t.TempDir())
	series2, season2, seasonPoster2 := posterShowFixture(t)
	series2.People = nil
	items2 := []*model.Item{series2, season2}

	r2.refreshItem(series2, items2, true, false)
	if n := ft2.count("/t/p/w500/seasonposter.jpg"); n != 0 {
		t.Errorf("season poster downloaded %d times without the poster admission, want 0", n)
	}
	if ref, _ := season2.ImageByType(model.ImagePrimary, 0); ref.Path != seasonPoster2 {
		t.Errorf("season Primary = %q, want the untouched file %q", ref.Path, seasonPoster2)
	}
}

// TestNoPosterItemStaysAdmittedUntilRealPull pins the
// Phase 2cp refinement from the catalog side: the
// default poster is a SERVE-layer placeholder only —
// it is never recorded as an item's Primary, so an
// item with no poster keeps failing the gates that
// read the catalog (needsRefresh admits it on the
// no-Primary leg) until a real pull lands a real
// poster in the slot; from that moment the gates go
// quiet. Nothing in this package ever writes the
// default into an item — that is the point.
func TestNoPosterItemStaysAdmittedUntilRealPull(t *testing.T) {
	ft := artTransport()
	r := NewRefresher(testClient(ft), t.TempDir())
	it := artMovie()
	it.Overview = "Complete in every field but art."
	it.People = []model.Person{{Name: "Kept Person", Type: "Actor"}}

	if it.HasImage(model.ImagePrimary) {
		t.Fatal("fixture carries a poster — the admission assertions would be hollow")
	}
	if !needsRefresh(it) {
		t.Fatal("a poster-less item is not admitted by needsRefresh — the default must never satisfy the gate")
	}
	if got := r.RefreshAll([]*model.Item{it}); got != 1 {
		t.Fatalf("RefreshAll changed = %d, want 1 (the real poster pull)", got)
	}
	if n := ft.count("/t/p/w500/poster.jpg"); n != 1 {
		t.Errorf("poster downloaded %d times, want 1", n)
	}
	if !it.HasImage(model.ImagePrimary) {
		t.Fatal("the pull did not record a real Primary — the slot the default was standing in is still empty")
	}
	if needsRefresh(it) {
		t.Error("needsRefresh still admits the item after the real pull — the gate must go quiet")
	}
	if got := r.RefreshAll([]*model.Item{it}); got != 0 {
		t.Errorf("second RefreshAll changed = %d, want 0", got)
	}
}

// TestNeedsPosterStandard pins the admission judgment
// itself: only a recorded, on-disk, decodable poster
// that fails the exact standard admits — never a
// missing ref, a vanished or undecodable file, an
// exactly-standard poster, or a kind whose Primary is
// not a poster slot.
func TestNeedsPosterStandard(t *testing.T) {
	dir := t.TempDir()
	offStandard := filepath.Join(dir, "off.jpg")
	writeJPEG(t, offStandard, 680, 1000)
	exact := filepath.Join(dir, "exact.jpg")
	writeJPEG(t, exact, 500, 750)
	undersized := filepath.Join(dir, "small.jpg")
	writeJPEG(t, undersized, 200, 300)
	undecodable := filepath.Join(dir, "junk.jpg")
	if err := os.WriteFile(undecodable, []byte("this is not an image"), 0o644); err != nil {
		t.Fatal(err)
	}
	gone := filepath.Join(dir, "gone.jpg")

	withPoster := func(kind string, path string) *model.Item {
		it := &model.Item{ID: "x", Type: kind}
		if path != "" {
			it.SetImages([]model.ImageRef{{Type: model.ImagePrimary, Index: 0, Path: path}})
		}
		return it
	}
	cases := []struct {
		name string
		it   *model.Item
		want bool
	}{
		{"nil item", nil, false},
		{"movie, no Primary ref", withPoster(model.KindMovie, ""), false},
		{"movie, file gone", withPoster(model.KindMovie, gone), false},
		{"movie, file undecodable", withPoster(model.KindMovie, undecodable), false},
		{"movie, 680x1000", withPoster(model.KindMovie, offStandard), true},
		{"movie, exact 500x750", withPoster(model.KindMovie, exact), false},
		{"movie, exact ratio undersized", withPoster(model.KindMovie, undersized), true},
		{"series, 680x1000", withPoster(model.KindSeries, offStandard), true},
		{"season, 680x1000", withPoster(model.KindSeason, offStandard), true},
		{"episode still is not a poster slot", withPoster(model.KindEpisode, offStandard), false},
		{"library folder", withPoster(model.KindCollectionFolder, offStandard), false},
	}
	for _, c := range cases {
		if got := needsPosterStandard(c.it); got != c.want {
			t.Errorf("%s: needsPosterStandard = %v, want %v", c.name, got, c.want)
		}
	}
}
