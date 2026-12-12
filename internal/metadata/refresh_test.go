package metadata

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gofin/internal/model"
)

const movieSearchJSON = `{"results":[
	{"id":111,"title":"Test Movie Returns","release_date":"2019-05-01"},
	{"id":222,"title":"Test Movie","release_date":"2020-06-15"}
]}`

const movieDetailsJSON = `{
	"id":222,
	"title":"Test Movie",
	"overview":"A test overview.",
	"release_date":"2020-06-15",
	"vote_average":7.5,
	"poster_path":"/poster.jpg",
	"backdrop_path":"/backdrop.png",
	"genres":[{"id":18,"name":"Drama"},{"id":878,"name":"Science Fiction"}],
	"release_dates":{"results":[
		{"iso_3166_1":"GB","release_dates":[{"certification":"12A"}]},
		{"iso_3166_1":"US","release_dates":[{"certification":""}]},
		{"iso_3166_1":"US","release_dates":[{"certification":"PG-13"}]}
	]}
}`

func movieTransport() *fakeTransport {
	return &fakeTransport{respond: func(url string) (string, int) {
		switch {
		case strings.Contains(url, "/search/movie"):
			return movieSearchJSON, 200
		case strings.Contains(url, "/movie/222"):
			return movieDetailsJSON, 200
		case strings.Contains(url, "/t/p/w500/poster.jpg"):
			return "POSTERBYTES", 200
		case strings.Contains(url, "/t/p/w1280/backdrop.png"):
			return "BACKDROPBYTES", 200
		}
		return `{}`, 404
	}}
}

func TestRefreshMovie(t *testing.T) {
	ft := movieTransport()
	r := NewRefresher(testClient(ft), t.TempDir())
	it := &model.Item{ID: "movie-1", Name: "Test Movie", Type: model.KindMovie, ProductionYear: 2020}

	if !r.RefreshItem(it, []*model.Item{it}) {
		t.Fatal("RefreshItem returned false, want change")
	}
	if it.Overview != "A test overview." {
		t.Errorf("Overview = %q", it.Overview)
	}
	if len(it.Genres) != 2 || it.Genres[0] != "Drama" || it.Genres[1] != "Science Fiction" {
		t.Errorf("Genres = %v", it.Genres)
	}
	if it.CommunityRating != 7.5 {
		t.Errorf("CommunityRating = %v, want 7.5", it.CommunityRating)
	}
	if it.OfficialRating != "PG-13" {
		t.Errorf("OfficialRating = %q, want PG-13 (US cert wins over GB fallback)", it.OfficialRating)
	}
	if it.ProviderIds["Tmdb"] != "222" {
		t.Errorf("ProviderIds[Tmdb] = %q, want 222 (exact+year search match)", it.ProviderIds["Tmdb"])
	}
	if it.PremiereDate == nil || it.PremiereDate.Format("2006-01-02") != "2020-06-15" {
		t.Errorf("PremiereDate = %v", it.PremiereDate)
	}

	primary, ok := it.ImageByType(model.ImagePrimary, 0)
	if !ok {
		t.Fatal("no Primary image attached")
	}
	if filepath.Base(primary.Path) != "primary.jpg" {
		t.Errorf("Primary path = %q, want .../primary.jpg", primary.Path)
	}
	if b, err := os.ReadFile(primary.Path); err != nil || string(b) != "POSTERBYTES" {
		t.Errorf("primary cache file = %q, err %v; want POSTERBYTES", b, err)
	}
	backdrop, ok := it.ImageByType(model.ImageBackdrop, 0)
	if !ok {
		t.Fatal("no Backdrop image attached")
	}
	if filepath.Base(backdrop.Path) != "backdrop.png" {
		t.Errorf("Backdrop path = %q, want .../backdrop.png", backdrop.Path)
	}
	if b, err := os.ReadFile(backdrop.Path); err != nil || string(b) != "BACKDROPBYTES" {
		t.Errorf("backdrop cache file = %q, err %v; want BACKDROPBYTES", b, err)
	}

	// Second refresh is a no-op: fill-only-empty plus the
	// needs-refresh gate means no further HTTP calls at all.
	callsBefore := len(ft.calls)
	if r.RefreshItem(it, []*model.Item{it}) {
		t.Error("second RefreshItem returned true, want no change")
	}
	if len(ft.calls) != callsBefore {
		t.Errorf("second RefreshItem made %d HTTP calls, want 0", len(ft.calls)-callsBefore)
	}
}

func TestRefreshReusesCachedImage(t *testing.T) {
	cacheDir := t.TempDir()
	dir := filepath.Join(cacheDir, "movie-9")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "primary.jpg"), []byte("CACHED"), 0o644); err != nil {
		t.Fatal(err)
	}
	ft := movieTransport()
	r := NewRefresher(testClient(ft), cacheDir)
	// Overview already filled: only the missing Primary triggers a
	// refresh, and the stored Tmdb id skips the search.
	it := &model.Item{
		ID: "movie-9", Name: "Test Movie", Type: model.KindMovie,
		Overview:    "Already here.",
		ProviderIds: map[string]string{"Tmdb": "222"},
	}
	if !r.RefreshItem(it, []*model.Item{it}) {
		t.Fatal("RefreshItem returned false, want change (image attached)")
	}
	if ft.count("/search/") != 0 {
		t.Errorf("search called despite stored Tmdb id: %v", ft.calls)
	}
	if ft.count("/t/p/w500/poster.jpg") != 0 {
		t.Errorf("poster downloaded despite cache hit: %v", ft.calls)
	}
	primary, ok := it.ImageByType(model.ImagePrimary, 0)
	if !ok {
		t.Fatal("no Primary image attached from cache")
	}
	if b, err := os.ReadFile(primary.Path); err != nil || string(b) != "CACHED" {
		t.Errorf("primary cache file = %q, err %v; want untouched CACHED", b, err)
	}
	if it.Overview != "Already here." {
		t.Errorf("Overview overwritten: %q", it.Overview)
	}
}

func TestRefreshNoKeyMakesNoCalls(t *testing.T) {
	ft := &fakeTransport{respond: func(url string) (string, int) { return `{}`, 200 }}
	c := NewTMDBClient("")
	c.HTTPClient = &http.Client{Transport: ft}
	r := NewRefresher(c, t.TempDir())
	it := &model.Item{ID: "m1", Name: "Test Movie", Type: model.KindMovie}

	if got := r.RefreshAll([]*model.Item{it}); got != 0 {
		t.Errorf("RefreshAll with no key = %d, want 0", got)
	}
	if r.RefreshItem(it, []*model.Item{it}) {
		t.Error("RefreshItem with no key returned true")
	}
	if len(ft.calls) != 0 {
		t.Errorf("no-key refresher made %d HTTP calls, want 0", len(ft.calls))
	}

	nilRefresher := NewRefresher(nil, t.TempDir())
	if got := nilRefresher.RefreshAll([]*model.Item{it}); got != 0 {
		t.Errorf("RefreshAll with nil client = %d, want 0", got)
	}
	if nilRefresher.RefreshItem(it, []*model.Item{it}) {
		t.Error("RefreshItem with nil client returned true")
	}
}

func TestRefreshSkipsCollectionFolder(t *testing.T) {
	ft := movieTransport()
	r := NewRefresher(testClient(ft), t.TempDir())
	folder := &model.Item{ID: "lib", Name: "Movies", Type: model.KindCollectionFolder}
	if r.RefreshItem(folder, []*model.Item{folder}) {
		t.Error("RefreshItem refreshed a CollectionFolder")
	}
	if got := r.RefreshAll([]*model.Item{folder}); got != 0 {
		t.Errorf("RefreshAll = %d, want 0 for a lone CollectionFolder", got)
	}
	if len(ft.calls) != 0 {
		t.Errorf("CollectionFolder refresh made HTTP calls: %v", ft.calls)
	}
}

func tvTransport() *fakeTransport {
	return &fakeTransport{respond: func(url string) (string, int) {
		switch {
		case strings.Contains(url, "/search/tv"):
			return `{"results":[{"id":999,"name":"Test Show","first_air_date":"2021-01-01"}]}`, 200
		case strings.Contains(url, "/tv/999/season/1/episode/3"):
			return `{"name":"The Third One","overview":"Episode overview.","air_date":"2021-03-16","still_path":"/still.jpg","vote_average":9.0}`, 200
		case strings.Contains(url, "/tv/999"):
			return `{
				"id":999,"name":"Test Show","overview":"Show overview.",
				"first_air_date":"2021-03-02","vote_average":8.25,
				"poster_path":"/showposter.jpg","backdrop_path":"/showbackdrop.jpg",
				"genres":[{"id":18,"name":"Drama"}],
				"content_ratings":{"results":[
					{"iso_3166_1":"GB","rating":"15"},
					{"iso_3166_1":"US","rating":"TV-MA"}
				]}
			}`, 200
		case strings.Contains(url, "/t/p/w500/showposter.jpg"):
			return "SHOWPOSTER", 200
		case strings.Contains(url, "/t/p/w1280/showbackdrop.jpg"):
			return "SHOWBG", 200
		case strings.Contains(url, "/t/p/w500/still.jpg"):
			return "STILLBYTES", 200
		}
		return `{}`, 404
	}}
}

func TestRefreshAllTVCascade(t *testing.T) {
	ft := tvTransport()
	r := NewRefresher(testClient(ft), t.TempDir())
	series := &model.Item{ID: "series-1", Name: "Test Show", Type: model.KindSeries, ProductionYear: 2021}
	episode := &model.Item{
		ID: "ep-1", Type: model.KindEpisode,
		SeriesID: "series-1", SeriesName: "Test Show",
		IndexNumber: model.IntPtr(3), ParentIndexNumber: model.IntPtr(1),
	}
	items := []*model.Item{series, episode}

	if got := r.RefreshAll(items); got != 2 {
		t.Errorf("RefreshAll changed = %d, want 2 (series + episode)", got)
	}
	if series.Overview != "Show overview." {
		t.Errorf("series Overview = %q", series.Overview)
	}
	if series.OfficialRating != "TV-MA" {
		t.Errorf("series OfficialRating = %q, want TV-MA (US first)", series.OfficialRating)
	}
	if series.ProviderIds["Tmdb"] != "999" {
		t.Errorf("series ProviderIds[Tmdb] = %q, want 999", series.ProviderIds["Tmdb"])
	}
	if !series.HasImage(model.ImagePrimary) || !series.HasImage(model.ImageBackdrop) {
		t.Errorf("series images = %v, want Primary + Backdrop", series.Images)
	}

	if episode.Overview != "Episode overview." {
		t.Errorf("episode Overview = %q", episode.Overview)
	}
	if episode.Name != "The Third One" {
		t.Errorf("episode Name = %q", episode.Name)
	}
	if episode.PremiereDate == nil || episode.PremiereDate.Format("2006-01-02") != "2021-03-16" {
		t.Errorf("episode PremiereDate = %v", episode.PremiereDate)
	}
	primary, ok := episode.ImageByType(model.ImagePrimary, 0)
	if !ok {
		t.Fatal("episode has no Primary (still) image")
	}
	thumb, ok := episode.ImageByType(model.ImageThumb, 0)
	if !ok {
		t.Fatal("episode has no Thumb (still) image")
	}
	if primary.Path != thumb.Path {
		t.Errorf("episode Primary %q and Thumb %q should be the same file", primary.Path, thumb.Path)
	}
	if b, err := os.ReadFile(primary.Path); err != nil || string(b) != "STILLBYTES" {
		t.Errorf("episode still cache file = %q, err %v; want STILLBYTES", b, err)
	}
}

func TestRefreshEpisodeStandalone(t *testing.T) {
	ft := tvTransport()
	r := NewRefresher(testClient(ft), t.TempDir())
	// Series is already complete and carries its Tmdb id; only the
	// episode is refreshed, through the series.
	series := &model.Item{
		ID: "series-1", Name: "Test Show", Type: model.KindSeries,
		Overview:    "Show overview.",
		ProviderIds: map[string]string{"Tmdb": "999"},
	}
	series.SetImages([]model.ImageRef{{Type: model.ImagePrimary, Index: 0, Path: "/elsewhere/poster.jpg", Tag: "x"}})
	episode := &model.Item{
		ID: "ep-1", Type: model.KindEpisode, SeriesID: "series-1",
		IndexNumber: model.IntPtr(3), ParentIndexNumber: model.IntPtr(1),
	}
	items := []*model.Item{series, episode}

	if !r.RefreshItem(episode, items) {
		t.Fatal("standalone episode RefreshItem returned false")
	}
	if episode.Overview != "Episode overview." {
		t.Errorf("episode Overview = %q", episode.Overview)
	}
	if !episode.HasImage(model.ImagePrimary) {
		t.Error("episode still not attached as Primary")
	}
	if ft.count("/search/") != 0 {
		t.Errorf("search called despite series Tmdb id: %v", ft.calls)
	}
}

func TestRefreshFailedDetailsSkipsItem(t *testing.T) {
	ft := &fakeTransport{respond: func(url string) (string, int) {
		if strings.Contains(url, "/search/movie") {
			return movieSearchJSON, 200
		}
		return `{}`, 500
	}}
	r := NewRefresher(testClient(ft), t.TempDir())
	it := &model.Item{ID: "movie-1", Name: "Test Movie", Type: model.KindMovie, ProductionYear: 2020}
	if r.RefreshItem(it, []*model.Item{it}) {
		t.Error("RefreshItem returned true despite failed details call")
	}
	if it.Overview != "" || it.ProviderIds["Tmdb"] != "" {
		t.Errorf("item mutated despite failed details: %+v", it)
	}
}
