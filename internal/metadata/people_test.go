package metadata

import (
	"strings"
	"testing"

	"gofin/internal/model"
)

// Phase 2al: cast metadata. The NFO parser reads <actor>,
// <director> and <credits>; the TMDB refresher fetches
// credits on the details it already calls and maps them
// the way Jellyfin's Tmdb plugin does — cast in billing
// order capped at 15, series preferring the aggregate
// cast, episode guest stars under their own kind, crew
// kept to Director/Writer/Producer. People fill whole and
// only onto items that have none (ApplyTo's rule); the
// fleet pass (RefreshAll) admits an otherwise-complete
// item on its missing People, a single-item refresh does
// not (see needsPeople).

const castNFO = `<?xml version="1.0" encoding="UTF-8"?>
<movie>
  <title>Cast Film</title>
  <plot>Has people.</plot>
  <actor>
    <name>First Actor</name>
    <role>Hero</role>
    <thumb>https://example.test/first.jpg</thumb>
  </actor>
  <actor>
    <name>Second Actor</name>
    <role>Villain</role>
  </actor>
  <actor>
    <name>  </name>
    <role>Nobody</role>
  </actor>
  <director>Dee Director</director>
  <credits>Will Writer</credits>
</movie>`

func TestParseNFOReadsPeople(t *testing.T) {
	md, err := ParseNFO(writeNFO(t, "movie.nfo", castNFO))
	if err != nil {
		t.Fatal(err)
	}
	want := []model.Person{
		{Name: "First Actor", Role: "Hero", Type: "Actor", ImageURL: "https://example.test/first.jpg"},
		{Name: "Second Actor", Role: "Villain", Type: "Actor"},
		{Name: "Dee Director", Type: "Director"},
		{Name: "Will Writer", Type: "Writer"},
	}
	if len(md.People) != len(want) {
		t.Fatalf("People = %v, want %d entries (blank-name actor skipped)", md.People, len(want))
	}
	for i, w := range want {
		if md.People[i] != w {
			t.Errorf("People[%d] = %+v, want %+v", i, md.People[i], w)
		}
	}
	// The picture-less actor carries no ImageUrl key at
	// all, so the page renders the initial disc.
	if md.People[1].ImageURL != "" {
		t.Errorf("Second Actor ImageURL = %q, want empty", md.People[1].ImageURL)
	}
}

func TestApplyToPeopleFillsOnlyWhenEmpty(t *testing.T) {
	md, err := ParseNFO(writeNFO(t, "movie.nfo", castNFO))
	if err != nil {
		t.Fatal(err)
	}
	bare := &model.Item{ID: "a"}
	md.ApplyTo(bare)
	if len(bare.People) != 4 {
		t.Fatalf("bare item People = %v, want the NFO's four", bare.People)
	}
	dressed := &model.Item{ID: "b", People: []model.Person{{Name: "Kept Person", Type: "Actor"}}}
	md.ApplyTo(dressed)
	if len(dressed.People) != 1 || dressed.People[0].Name != "Kept Person" {
		t.Errorf("dressed item People = %v, want its own kept whole", dressed.People)
	}
}

// --- TMDB ---

const castMovieDetailsJSON = `{
	"id":333,
	"title":"Cast Movie",
	"overview":"A cast overview.",
	"release_date":"2021-03-04",
	"vote_average":8.1,
	"poster_path":"/cast.jpg",
	"genres":[{"id":18,"name":"Drama"}],
	"credits":{
		"cast":[
			{"name":"Second Billed","character":"Support","profile_path":"/second.jpg","order":1},
			{"name":"First Billed","character":"Lead","profile_path":"/first.jpg","order":0},
			{"name":"No Picture","character":"Cameo","profile_path":"","order":2}
		],
		"crew":[
			{"name":"Dee Director","job":"Director","department":"Directing","profile_path":"/dee.jpg"},
			{"name":"Pete Producer","job":"Producer","department":"Production","profile_path":""},
			{"name":"Pete Producer","job":"Executive Producer","department":"Production","profile_path":""},
			{"name":"Wanda Writer","job":"Screenplay","department":"Writing","profile_path":""},
			{"name":"Gary Gaffer","job":"Gaffer","department":"Lighting","profile_path":""}
		]
	},
	"release_dates":{"results":[]}
}`

func castMovieTransport() *fakeTransport {
	return &fakeTransport{respond: func(url string) (string, int) {
		switch {
		case strings.Contains(url, "/movie/333"):
			return castMovieDetailsJSON, 200
		case strings.Contains(url, "/t/p/w500/cast.jpg"):
			return "CASTPOSTER", 200
		}
		return `{}`, 404
	}}
}

func wantMoviePeople() []model.Person {
	return []model.Person{
		{Name: "First Billed", Role: "Lead", Type: "Actor", ImageURL: "http://tmdb.test/t/p/w185/first.jpg"},
		{Name: "Second Billed", Role: "Support", Type: "Actor", ImageURL: "http://tmdb.test/t/p/w185/second.jpg"},
		{Name: "No Picture", Role: "Cameo", Type: "Actor"},
		{Name: "Dee Director", Type: "Director", ImageURL: "http://tmdb.test/t/p/w185/dee.jpg"},
		{Name: "Pete Producer", Type: "Producer"},
		{Name: "Wanda Writer", Type: "Writer"},
	}
}

func checkPeople(t *testing.T, got, want []model.Person) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("People = %v, want %d entries %v", got, len(want), want)
	}
	for i, w := range want {
		if got[i] != w {
			t.Errorf("People[%d] = %+v, want %+v", i, got[i], w)
		}
	}
}

// TestRefreshMovieFillsCast pins the mapping on the
// ordinary path: a movie refreshed for its metadata gains
// its People from the same details fetch — billing order
// restored from the response's own order fields, crew
// filtered to the kept kinds, the duplicate producer
// collapsed, the gaffer dropped.
func TestRefreshMovieFillsCast(t *testing.T) {
	ft := castMovieTransport()
	r := NewRefresher(testClient(ft), t.TempDir())
	it := &model.Item{
		ID: "movie-cast", Name: "Cast Movie", Type: model.KindMovie,
		ProductionYear: 2021, ProviderIds: map[string]string{"Tmdb": "333"},
	}
	if !r.RefreshItem(it, []*model.Item{it}) {
		t.Fatal("RefreshItem returned false, want change")
	}
	checkPeople(t, it.People, wantMoviePeople())
	if ft.count("append_to_response=release_dates,credits") != 1 {
		t.Errorf("details fetch did not append credits: %v", ft.calls)
	}
}

// TestFleetPassAdmitsCastlessCompleteItem pins the
// admission split: a complete movie (overview + poster +
// id) with no People is invisible to a single-item
// refresh — no calls, no change — and admitted by the
// fleet pass, which fills the cast in one details call;
// once filled, the fleet pass leaves it alone entirely.
func TestFleetPassAdmitsCastlessCompleteItem(t *testing.T) {
	ft := castMovieTransport()
	r := NewRefresher(testClient(ft), t.TempDir())
	it := &model.Item{
		ID: "movie-done", Name: "Cast Movie", Type: model.KindMovie,
		Overview:    "Already here.",
		ProviderIds: map[string]string{"Tmdb": "333"},
	}
	it.SetImages([]model.ImageRef{{Type: model.ImagePrimary, Index: 0, Path: "/elsewhere/cast.jpg", Tag: "x"}})

	if r.RefreshItem(it, []*model.Item{it}) {
		t.Error("single-item RefreshItem changed a complete castless item — the old gate must hold")
	}
	if len(ft.calls) != 0 {
		t.Fatalf("single-item RefreshItem made calls: %v", ft.calls)
	}
	if got := r.RefreshAll([]*model.Item{it}); got != 1 {
		t.Fatalf("RefreshAll changed = %d, want 1 (the cast fill counts)", got)
	}
	checkPeople(t, it.People, wantMoviePeople())
	calls := len(ft.calls)
	if got := r.RefreshAll([]*model.Item{it}); got != 0 {
		t.Errorf("second RefreshAll changed = %d, want 0", got)
	}
	if len(ft.calls) != calls {
		t.Errorf("second RefreshAll made %d calls, want 0", len(ft.calls)-calls)
	}
}

// TestMapCastCapsAtPluginDefault pins the plugin's
// MaxCastMembers default: 15, in billing order.
func TestMapCastCapsAtPluginDefault(t *testing.T) {
	c := testClient(&fakeTransport{respond: func(string) (string, int) { return `{}`, 404 }})
	var cast []tmdbCastMember
	for i := 0; i < 17; i++ {
		cast = append(cast, tmdbCastMember{Name: "Person", Character: "Role", Order: 16 - i})
	}
	people := c.mapCast(cast, "Actor")
	if len(people) != 15 {
		t.Fatalf("mapCast of 17 returned %d, want the 15 cap", len(people))
	}
}

// --- series: aggregate preferred ---

const castTVDetailsJSON = `{
	"id":777,
	"name":"Cast Show",
	"overview":"Show overview.",
	"first_air_date":"2022-01-01",
	"vote_average":8.4,
	"poster_path":"/show.jpg",
	"genres":[{"id":18,"name":"Drama"}],
	"credits":{
		"cast":[{"name":"Plain Cast","character":"Plain Role","profile_path":"/plain.jpg","order":0}],
		"crew":[{"name":"Show Director","job":"Director","department":"Directing","profile_path":""}]
	},
	"aggregate_credits":{
		"cast":[{"name":"Agg Cast","profile_path":"/agg.jpg","order":0,"roles":[{"character":"Agg Role","episode_count":9}]}]
	},
	"content_ratings":{"results":[{"iso_3166_1":"US","rating":"TV-14"}]}
}`

const castEpisodeDetailsJSON = `{
	"name":"The Guest One",
	"overview":"Episode overview.",
	"air_date":"2022-02-02",
	"still_path":"/still.jpg",
	"vote_average":8.8,
	"credits":{
		"cast":[{"name":"Regular One","character":"Reg","profile_path":"/reg.jpg","order":0}],
		"guest_stars":[{"name":"Guest One","character":"The Guest","profile_path":"","order":0}],
		"crew":[{"name":"Ep Writer","job":"Writer","department":"Writing","profile_path":""}]
	}
}`

func castTVTransport() *fakeTransport {
	return &fakeTransport{respond: func(url string) (string, int) {
		switch {
		case strings.Contains(url, "/tv/777/season/1/episode/2"):
			return castEpisodeDetailsJSON, 200
		case strings.Contains(url, "/tv/777"):
			return castTVDetailsJSON, 200
		case strings.Contains(url, "/t/p/w500/show.jpg"):
			return "SHOWPOSTER", 200
		case strings.Contains(url, "/t/p/w500/still.jpg"):
			return "STILLBYTES", 200
		}
		return `{}`, 404
	}}
}

// TestSeriesCastPrefersAggregate pins the series
// provider's preference: the aggregate cast wins over the
// plain credits cast, and the kept crew still rides
// after it from the plain credits.
func TestSeriesCastPrefersAggregate(t *testing.T) {
	ft := castTVTransport()
	r := NewRefresher(testClient(ft), t.TempDir())
	series := &model.Item{
		ID: "series-cast", Name: "Cast Show", Type: model.KindSeries,
		Overview:    "Already here.",
		ProviderIds: map[string]string{"Tmdb": "777"},
	}
	series.SetImages([]model.ImageRef{{Type: model.ImagePrimary, Index: 0, Path: "/elsewhere/show.jpg", Tag: "x"}})
	if got := r.RefreshAll([]*model.Item{series}); got != 1 {
		t.Fatalf("RefreshAll changed = %d, want 1", got)
	}
	checkPeople(t, series.People, []model.Person{
		{Name: "Agg Cast", Role: "Agg Role", Type: "Actor", ImageURL: "http://tmdb.test/t/p/w185/agg.jpg"},
		{Name: "Show Director", Type: "Director"},
	})
	if ft.count("aggregate_credits") != 1 {
		t.Errorf("tv details fetch did not append aggregate credits: %v", ft.calls)
	}
}

// TestEpisodeCastAndGuests pins the episode assembly on
// the fleet pass: a complete episode with no People
// gains its cast, its guest stars under the GuestStar
// kind, and its kept crew, in that order.
func TestEpisodeCastAndGuests(t *testing.T) {
	ft := castTVTransport()
	r := NewRefresher(testClient(ft), t.TempDir())
	series := &model.Item{
		ID: "series-cast", Name: "Cast Show", Type: model.KindSeries,
		Overview:    "Already here.",
		ProviderIds: map[string]string{"Tmdb": "777"},
		People:      []model.Person{{Name: "Agg Cast", Type: "Actor"}},
	}
	series.SetImages([]model.ImageRef{{Type: model.ImagePrimary, Index: 0, Path: "/elsewhere/show.jpg", Tag: "x"}})
	episode := &model.Item{
		ID: "ep-cast", Type: model.KindEpisode, SeriesID: "series-cast",
		Overview:          "Already here.",
		IndexNumber:       model.IntPtr(2),
		ParentIndexNumber: model.IntPtr(1),
	}
	episode.SetImages([]model.ImageRef{{Type: model.ImagePrimary, Index: 0, Path: "/elsewhere/still.jpg", Tag: "x"}})
	items := []*model.Item{series, episode}
	if got := r.RefreshAll(items); got != 1 {
		t.Fatalf("RefreshAll changed = %d, want 1 (the episode only)", got)
	}
	checkPeople(t, episode.People, []model.Person{
		{Name: "Regular One", Role: "Reg", Type: "Actor", ImageURL: "http://tmdb.test/t/p/w185/reg.jpg"},
		{Name: "Guest One", Role: "The Guest", Type: "GuestStar"},
		{Name: "Ep Writer", Type: "Writer"},
	})
}
