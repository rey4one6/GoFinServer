package metadata

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gofin/internal/catalog"
	"gofin/internal/model"
)

// castResolveDetailsJSON is a movie whose credits carry
// one actor with a TMDB profile picture — the no-NFO
// backstop's raw material (Phase 2bv amendment).
const castResolveDetailsJSON = `{
	"id":333,
	"title":"Cache Movie",
	"overview":"A test overview.",
	"release_date":"2021-03-04",
	"vote_average":7.1,
	"genres":[{"id":18,"name":"Drama"}],
	"credits":{
		"cast":[
			{"name":"Cache Actor","character":"Lead","profile_path":"/cache.jpg","order":0}
		],
		"crew":[]
	},
	"release_dates":{"results":[]}
}`

const fakeJPEG = "\xff\xd8\xff\xe0FAKE-JPEG-BYTES"

// TestRefreshMovieCastResolvesThroughPeopleCache pins
// the amendment's second road: People the TMDB
// refresher fills resolve through the SAME resolution
// pass as the scan's — the profile photo downloads
// into the people cache and the person rewrites to
// GoFin's serve path.
func TestRefreshMovieCastResolvesThroughPeopleCache(t *testing.T) {
	ft := &fakeTransport{respond: func(url string) (string, int) {
		switch {
		case strings.Contains(url, "/movie/333"):
			return castResolveDetailsJSON, 200
		case strings.Contains(url, "/t/p/w185/cache.jpg"):
			return fakeJPEG, 200
		}
		return `{}`, 404
	}}
	cacheRoot := t.TempDir()
	resolver := catalog.NewPeopleResolver(catalog.BuildPeopleIndex(cacheRoot), cacheRoot)
	resolver.Client = &http.Client{Transport: ft}

	r := NewRefresher(testClient(ft), t.TempDir())
	r.People = resolver
	it := &model.Item{
		ID: "movie-resolve", Name: "Cache Movie", Type: model.KindMovie,
		ProductionYear: 2021, ProviderIds: map[string]string{"Tmdb": "333"},
	}
	if !r.RefreshItem(it, []*model.Item{it}) {
		t.Fatal("RefreshItem returned false, want change")
	}
	if len(it.People) != 1 {
		t.Fatalf("People = %v, want the one filled actor", it.People)
	}
	if got, want := it.People[0].ImageURL, "/People/Cache%20Actor/Images/Primary"; got != want {
		t.Errorf("refreshed actor ImageURL = %q, want the serve path %q", got, want)
	}
	cached, err := os.ReadFile(filepath.Join(cacheRoot, "C", "Cache Actor", "folder.jpg"))
	if err != nil {
		t.Fatalf("refreshed photo not cached: %v", err)
	}
	if string(cached) != fakeJPEG {
		t.Errorf("cached photo = %q, want %q", cached, fakeJPEG)
	}
	if n := ft.count("/t/p/w185/cache.jpg"); n != 1 {
		t.Errorf("profile fetched %d times, want exactly 1", n)
	}
}

// TestRefreshMovieCastDownloadFailureKeepsRemote pins
// the failure half: when the profile download fails,
// the refreshed person keeps the TMDB URL verbatim —
// a working remote is never blanked.
func TestRefreshMovieCastDownloadFailureKeepsRemote(t *testing.T) {
	ft := &fakeTransport{respond: func(url string) (string, int) {
		if strings.Contains(url, "/movie/333") {
			return castResolveDetailsJSON, 200
		}
		return `{}`, 404 // the profile picture is gone
	}}
	cacheRoot := t.TempDir()
	resolver := catalog.NewPeopleResolver(catalog.BuildPeopleIndex(cacheRoot), cacheRoot)
	resolver.Client = &http.Client{Transport: ft}

	r := NewRefresher(testClient(ft), t.TempDir())
	r.People = resolver
	it := &model.Item{
		ID: "movie-resolve-fail", Name: "Cache Movie", Type: model.KindMovie,
		ProductionYear: 2021, ProviderIds: map[string]string{"Tmdb": "333"},
	}
	if !r.RefreshItem(it, []*model.Item{it}) {
		t.Fatal("RefreshItem returned false, want change")
	}
	if len(it.People) != 1 {
		t.Fatalf("People = %v, want the one filled actor", it.People)
	}
	if got, want := it.People[0].ImageURL, "http://tmdb.test/t/p/w185/cache.jpg"; got != want {
		t.Errorf("failed-download actor ImageURL = %q, want the remote verbatim %q", got, want)
	}
	if _, err := os.Stat(filepath.Join(cacheRoot, "C", "Cache Actor", "folder.jpg")); !os.IsNotExist(err) {
		t.Error("failed download cached a file")
	}
}
