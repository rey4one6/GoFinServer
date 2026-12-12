package webui

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"gofin/internal/catalog"
	"gofin/internal/model"
)

// WO 034 — the iPhone face's clock and Unfinished
// view. These pins hold the preview's adaptation:
// the lone icon-only clock at the head of the
// library view, the single list holding both kinds
// (part-watched titles with their time in, and the
// next unwatched episode of a series in progress at
// 0 min in), the description line's mixed weights
// (time in normal, codec lighter), the tap-to-play
// row facts, and the door boundary (the page exists
// only stamped; the first door never grows it).

const unfinishedMinTicks = int64(600_000_000) // one minute in ticks

func unfinishedFixtureStore(t *testing.T) *catalog.Store {
	t.Helper()
	moviesLib := &model.Item{ID: "lib-movies", Name: "Movies", Type: model.KindCollectionFolder, CollectionType: model.CollectionMovies, IsFolder: true, ChildCount: 1}
	showsLib := &model.Item{ID: "lib-shows", Name: "Shows", Type: model.KindCollectionFolder, CollectionType: model.CollectionTVShows, IsFolder: true, ChildCount: 3}
	movie := &model.Item{
		ID: "movie-01", Name: "Part Watched Film", Type: model.KindMovie, MediaType: "Video",
		ParentID: "lib-movies", ProductionYear: 2024, RunTimeTicks: 90 * unfinishedMinTicks,
		Container: "mkv",
		Images:    []model.ImageRef{{Type: model.ImagePrimary, Path: "/posters/film.jpg"}},
		MediaSources: []model.MediaSource{{
			ID: "ms-movie-01", Container: "mkv",
			MediaStreams: []model.MediaStream{
				{Type: "Video", Codec: "hevc", Width: 3840, Height: 2160},
				{Type: "Audio", Codec: "eac3", Channels: 6, IsDefault: true},
			},
		}},
	}
	items := []*model.Item{movie}
	seriesWith := func(id, name string, episodes ...string) {
		series := &model.Item{
			ID: id, Name: name, Type: model.KindSeries, MediaType: "Video",
			ParentID: "lib-shows", ProductionYear: 2021, ChildCount: 1,
			Images: []model.ImageRef{{Type: model.ImagePrimary, Path: "/posters/show.jpg"}},
		}
		seasonID := id + "-s1"
		sn := 1
		season := &model.Item{
			ID: seasonID, Name: "Season 1", Type: model.KindSeason,
			ParentID: id, SeriesID: id, IndexNumber: &sn, ChildCount: len(episodes),
			Images: []model.ImageRef{{Type: model.ImagePrimary, Path: "/posters/season.jpg"}},
		}
		items = append(items, series, season)
		for i, epName := range episodes {
			en := i + 1
			items = append(items, &model.Item{
				ID: fmt.Sprintf("%s-e%d", id, en), Name: epName,
				Type: model.KindEpisode, MediaType: "Video", ParentID: seasonID,
				SeasonID: seasonID, SeriesID: id, SeriesName: name,
				ParentIndexNumber: &sn, IndexNumber: &en,
				ProductionYear: 2021, RunTimeTicks: 45 * unfinishedMinTicks,
				Container: "mp4",
				MediaSources: []model.MediaSource{{
					ID:        fmt.Sprintf("ms-%s-e%d", id, en),
					Container: "mp4",
					MediaStreams: []model.MediaStream{
						{Type: "Video", Codec: "h264", Width: 1920, Height: 1080},
					},
				}},
			})
		}
	}
	seriesWith("show-01", "The Unfinished Show", "First Steps", "Second Spin", "Third Time")
	seriesWith("show-02", "The Untouched Show", "Never Started", "Still Waiting")
	seriesWith("show-03", "The Finished Show", "The Only Episode")
	store := catalog.New("")
	if err := store.Replace([]*model.Item{moviesLib, showsLib}, items); err != nil {
		t.Fatal(err)
	}
	return store
}

// unfinishedUserData is the fixture's watch state:
// the film stands 43 minutes in, the Unfinished
// Show's first episode is played, the Finished
// Show's only episode is played, and the Untouched
// Show has never been started.
func unfinishedUserData(itemID string) ItemUserData {
	switch itemID {
	case "movie-01":
		return ItemUserData{PlaybackPositionTicks: 43 * unfinishedMinTicks}
	case "show-01-e1", "show-03-e1":
		return ItemUserData{Played: true}
	}
	return ItemUserData{}
}

// unfinishedHandler wires the fixture the way the
// server wires the real one: the resume func serves
// the store's own movie with its standing point.
func unfinishedHandler(t *testing.T, userData UserDataFunc, resumeItems ...*model.Item) http.HandlerFunc {
	t.Helper()
	store := unfinishedFixtureStore(t)
	resume := func() []ResumeEntry {
		var out []ResumeEntry
		for _, it := range resumeItems {
			out = append(out, ResumeEntry{Item: it, PlaybackPositionTicks: userData(it.ID).PlaybackPositionTicks})
		}
		return out
	}
	return UnfinishedHandler(store, testConfig(t), userData, resume)
}

func unfinishedRequest() *http.Request {
	return httptest.NewRequest("GET", "/web/unfinished", nil)
}

func TestIPhoneUnfinishedRendersBothKinds(t *testing.T) {
	store := unfinishedFixtureStore(t)
	movie, _ := store.Get("movie-01")
	handler := unfinishedHandler(t, unfinishedUserData, movie)
	body := serveIPhone(t, handler, unfinishedRequest())

	if !strings.Contains(body, `<h2>Continue Watching</h2>`) {
		t.Error("page carries no Continue Watching head")
	}
	// WO 038: the view's old name is gone from the
	// page whole — head, title tag, everywhere the
	// reader could meet it.
	for _, old := range []string{`<h2>Unfinished</h2>`, `<title>Unfinished`} {
		if strings.Contains(body, old) {
			t.Errorf("page still carries the old view name %q", old)
		}
	}
	if !strings.Contains(body, `<title>Continue Watching ·`) {
		t.Error("page title does not carry the Continue Watching name")
	}
	// The back link names the Shows library, the
	// library view the clock stands over.
	if !strings.Contains(body, `<a class="backlink" href="/web/library/lib-shows">← Shows</a>`) {
		t.Error("back link does not name the Shows library")
	}
	// Kind one: the part-watched film, time in and
	// codec on its line, the resume point on its row.
	for _, want := range []string{
		`data-item-id="movie-01"`,
		`data-resume-ticks="25800000000"`,
		`<span class="t">Part Watched Film</span>`,
		`<span class="u-time">43 min in</span>`,
		`<span class="u-codec">HEVC</span>`,
		`id="player-slot"`,
		`data-unfinished-row`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("unfinished page missing %q", want)
		}
	}
	// Kind two: the next unwatched episode of the
	// series in progress — S1 E2, at 0 min in, its
	// own codec lighter after it.
	for _, want := range []string{
		`data-item-id="show-01-e2"`,
		`<span class="t">The Unfinished Show · S1 E2 · Second Spin</span>`,
		`<span class="u-time">0 min in</span>`,
		`<span class="u-codec">H.264</span>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("unfinished page missing next-episode mark %q", want)
		}
	}
	// Nothing else stands: not the episode after the
	// next, not the untouched series, not the
	// finished series (played, and no next to give).
	for _, banned := range []string{"Third Time", "Never Started", "Still Waiting", "The Only Episode", "First Steps"} {
		if strings.Contains(body, banned) {
			t.Errorf("unfinished page should not list %q", banned)
		}
	}
}

// The next episode follows the in-progress one too:
// a part-watched S1 E2 stands in the resume half,
// and S1 E3 stands as its next.
func TestIPhoneUnfinishedNextFollowsInProgress(t *testing.T) {
	store := unfinishedFixtureStore(t)
	ep2, _ := store.Get("show-01-e2")
	userData := func(itemID string) ItemUserData {
		switch itemID {
		case "show-01-e1":
			return ItemUserData{Played: true}
		case "show-01-e2":
			return ItemUserData{PlaybackPositionTicks: 12 * unfinishedMinTicks}
		}
		return ItemUserData{}
	}
	handler := unfinishedHandler(t, userData, ep2)
	body := serveIPhone(t, handler, unfinishedRequest())
	if !strings.Contains(body, `<span class="t">The Unfinished Show · S1 E2 · Second Spin</span>`) {
		t.Error("in-progress episode missing from the list")
	}
	if !strings.Contains(body, `<span class="u-time">12 min in</span>`) {
		t.Error("in-progress episode does not carry its time in")
	}
	if !strings.Contains(body, `data-item-id="show-01-e3"`) || !strings.Contains(body, "Third Time") {
		t.Error("the episode after the in-progress one is not standing as next")
	}
}

// The description line's weights are the view's
// signature: time in at normal weight, codec
// lighter — pinned in the styles every iPhone page
// carries.
func TestIPhoneUnfinishedLineWeights(t *testing.T) {
	store := unfinishedFixtureStore(t)
	movie, _ := store.Get("movie-01")
	handler := unfinishedHandler(t, unfinishedUserData, movie)
	body := serveIPhone(t, handler, unfinishedRequest())
	for _, want := range []string{
		`.rowitem .s .u-time{font-weight:400}`,
		`.rowitem .s .u-codec{font-weight:300}`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("styles missing the unfinished line weight %q", want)
		}
	}
}

// The clock: a lone icon at the head of the library
// view, its name on the aria-label only — no text
// label anywhere in the anchor — and only on the
// iPhone door.
func TestIPhoneUnfinishedClockOnLibrary(t *testing.T) {
	store := unfinishedFixtureStore(t)
	handler := LibraryHandler(store, testConfig(t))
	marked := serveIPhone(t, handler, iphoneLibraryRequest("lib-shows"))
	for _, want := range []string{
		`id="to-unfinished"`,
		`href="/web/unfinished"`,
		`aria-label="Continue Watching — up next"`,
		`M3.51 15a9 9 0 1 0 2.13-9.36L3 8`, // the clock glyph's arc
	} {
		if !strings.Contains(marked, want) {
			t.Errorf("iPhone library page missing the clock mark %q", want)
		}
	}
	if strings.Contains(marked, `>Unfinished</a>`) {
		t.Error("the clock anchor carries a text label")
	}
	plain := servePlain(t, handler, iphoneLibraryRequest("lib-shows"))
	if strings.Contains(plain, "to-unfinished") {
		t.Error("unstamped library page grew the clock")
	}
}

// The page exists only on the iPhone door: an
// unstamped request is a 404.
func TestIPhoneUnfinishedUnstamped404(t *testing.T) {
	store := unfinishedFixtureStore(t)
	movie, _ := store.Get("movie-01")
	handler := unfinishedHandler(t, unfinishedUserData, movie)
	rec := httptest.NewRecorder()
	handler(rec, unfinishedRequest())
	if rec.Code != http.StatusNotFound {
		t.Errorf("unstamped unfinished status = %d, want 404", rec.Code)
	}
}

// A library nobody has started renders the calm
// empty state, not a bare page — under the view's
// WO 038 name.
func TestIPhoneUnfinishedEmptyState(t *testing.T) {
	handler := unfinishedHandler(t, func(string) ItemUserData { return ItemUserData{} })
	body := serveIPhone(t, handler, unfinishedRequest())
	if !strings.Contains(body, "Nothing in Continue Watching — everything here is finished.") {
		t.Error("empty Continue Watching page carries no empty state")
	}
	if strings.Contains(body, "Nothing is part-watched right now.") {
		t.Error("empty page still carries the pre-rename empty state")
	}
	if strings.Contains(body, `<button type="button" class="rowitem" data-unfinished-row`) {
		t.Error("empty unfinished page carries a row")
	}
}

// The checkmark's state, read the way the page reads
// it: an episode marked finished carries BOTH the
// played flag and its standing resume point (the
// declaration keeps the point). It must not stand
// as its own row, and its next episode must stand
// as the series' next — the finished episode is the
// last one touched.
func TestIPhoneUnfinishedNextFollowsPlayedWithPosition(t *testing.T) {
	userData := func(itemID string) ItemUserData {
		switch itemID {
		case "show-01-e1":
			return ItemUserData{Played: true, PlaybackPositionTicks: 30 * unfinishedMinTicks}
		}
		return ItemUserData{}
	}
	handler := unfinishedHandler(t, userData)
	body := serveIPhone(t, handler, unfinishedRequest())
	if !strings.Contains(body, `data-item-id="show-01-e2"`) ||
		!strings.Contains(body, `<span class="t">The Unfinished Show · S1 E2 · Second Spin</span>`) {
		t.Error("the finished episode's next episode is not standing as next")
	}
	if strings.Contains(body, "First Steps") {
		t.Error("the finished episode stands as a row of its own")
	}
}
