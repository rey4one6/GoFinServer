package server

import (
	"net/http"
	"testing"
	"time"

	"gofin/internal/auth"
	"gofin/internal/catalog"
	"gofin/internal/model"
)

// Phase 2be delta contract tests: the four further
// calls Seerr's Jellyfin sync makes — GET /Users,
// GET /Items/Latest, the lowercase ids parameter on
// /Items, and GET /Shows/{seriesId}/Seasons|Episodes.
// Shapes ported from the reference clone (UserDto,
// GetLatestMedia/GetLatestItems, TvShowsController);
// the fixture is one series with two seasons and
// three episodes plus two movies, every item with a
// distinct DateCreated so the Latest order is pinned
// by the clock, not by insertion.

type seerrDeltaFixture struct {
	store     *catalog.Store
	moviesLib *model.Item
	showsLib  *model.Item
	movieOld  *model.Item
	movieNew  *model.Item
	series    *model.Item
	season1   *model.Item
	season2   *model.Item
	ep1       *model.Item // S1E1 — the oldest episode
	ep2       *model.Item // S1E2 — the newest episode
	ep3       *model.Item // S2E1
}

func intPtr(n int) *int { return &n }

func seerrDeltaStore(t *testing.T) seerrDeltaFixture {
	t.Helper()
	base := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	at := func(hours int) time.Time { return base.Add(time.Duration(hours) * time.Hour) }

	f := seerrDeltaFixture{}
	f.moviesLib = &model.Item{
		ID: model.NewItemID(model.KindCollectionFolder, "/mnt/movies"),
		Name: "Movies", Type: model.KindCollectionFolder,
		CollectionType: model.CollectionMovies, Path: "/mnt/movies", IsFolder: true,
	}
	f.showsLib = &model.Item{
		ID: model.NewItemID(model.KindCollectionFolder, "/mnt/tv"),
		Name: "Shows", Type: model.KindCollectionFolder,
		CollectionType: model.CollectionTVShows, Path: "/mnt/tv", IsFolder: true,
	}
	f.movieOld = &model.Item{
		ID: model.NewItemID(model.KindMovie, "/mnt/movies/Old Movie (2001)/Old Movie (2001).mkv"),
		Name: "Old Movie", Type: model.KindMovie, ParentID: f.moviesLib.ID,
		MediaType: "Video", DateCreated: at(3),
	}
	f.movieNew = &model.Item{
		ID: model.NewItemID(model.KindMovie, "/mnt/movies/New Movie (2026)/New Movie (2026).mkv"),
		Name: "New Movie", Type: model.KindMovie, ParentID: f.moviesLib.ID,
		MediaType: "Video", DateCreated: at(5),
	}
	f.series = &model.Item{
		ID: model.NewItemID(model.KindSeries, "/mnt/tv/The Test Show"),
		Name: "The Test Show", Type: model.KindSeries, ParentID: f.showsLib.ID,
		IsFolder: true,
	}
	f.season1 = &model.Item{
		ID: model.NewItemID(model.KindSeason, "/mnt/tv/The Test Show/Season 1"),
		Name: "Season 1", Type: model.KindSeason, ParentID: f.series.ID,
		SeriesID: f.series.ID, IndexNumber: intPtr(1), IsFolder: true,
	}
	f.season2 = &model.Item{
		ID: model.NewItemID(model.KindSeason, "/mnt/tv/The Test Show/Season 2"),
		Name: "Season 2", Type: model.KindSeason, ParentID: f.series.ID,
		SeriesID: f.series.ID, IndexNumber: intPtr(2), IsFolder: true,
	}
	episode := func(name, path string, season *model.Item, seasonNum, num, hours int) *model.Item {
		return &model.Item{
			ID: model.NewItemID(model.KindEpisode, path),
			Name: name, Type: model.KindEpisode, ParentID: season.ID,
			SeriesID: f.series.ID, SeasonID: season.ID,
			SeriesName: f.series.Name, SeasonName: season.Name,
			IndexNumber: intPtr(num), ParentIndexNumber: intPtr(seasonNum),
			MediaType: "Video", DateCreated: at(hours),
		}
	}
	f.ep1 = episode("First", "/mnt/tv/The Test Show/Season 1/The Test Show S01E01.mkv", f.season1, 1, 1, 1)
	f.ep3 = episode("Third", "/mnt/tv/The Test Show/Season 2/The Test Show S02E01.mkv", f.season2, 2, 1, 2)
	f.ep2 = episode("Second", "/mnt/tv/The Test Show/Season 1/The Test Show S01E02.mkv", f.season1, 1, 2, 4)

	f.store = catalog.New("")
	items := []*model.Item{f.movieOld, f.movieNew, f.series, f.season1, f.season2, f.ep1, f.ep2, f.ep3}
	if err := f.store.Replace([]*model.Item{f.moviesLib, f.showsLib}, items); err != nil {
		t.Fatal(err)
	}
	return f
}

// TestUsersListServesTheAdmin pins GET /Users:
// Jellyfin's UserDto array (UserController.GetUsers)
// holding GoFin's one user — Id and Name the same
// identity /Users/Me serves, Policy present with
// IsAdministrator true (the field Seerr's getUsers
// gates its import on) — behind the sync token gate.
func TestUsersListServesTheAdmin(t *testing.T) {
	srv := New(seerrDeltaStore(t).store, testConfigStore(t), "test")
	token := signIn(t, srv, "testuser", "")

	if rec := seerrGet(t, srv, "/Users", nil); rec.Code != http.StatusUnauthorized {
		t.Errorf("GET /Users without a token = %d, want 401", rec.Code)
	}
	if rec := seerrGet(t, srv, "/Users", withToken("deadbeef")); rec.Code != http.StatusUnauthorized {
		t.Errorf("GET /Users with a dead token = %d, want 401", rec.Code)
	}

	rec := seerrGet(t, srv, "/Users", withToken(token))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /Users status = %d, body %s", rec.Code, rec.Body.String())
	}
	var users []struct {
		ID     string `json:"Id"`
		Name   string `json:"Name"`
		Policy struct {
			IsAdministrator bool `json:"IsAdministrator"`
		} `json:"Policy"`
	}
	decodeBody(t, rec, &users)
	if len(users) != 1 {
		t.Fatalf("GET /Users = %d users, want the one user", len(users))
	}
	if users[0].Name != "testuser" {
		t.Errorf("user Name = %q, want testuser", users[0].Name)
	}
	if want := auth.UserID("testuser"); users[0].ID != want {
		t.Errorf("user Id = %q, want %q (the /Users/Me identity)", users[0].ID, want)
	}
	if !users[0].Policy.IsAdministrator {
		t.Error("Policy.IsAdministrator = false, want true — the one user is the admin, and Seerr's import checks it")
	}
}

// latestDTO is the wire reading of one Latest entry.
type latestDTO struct {
	ID         string `json:"Id"`
	Name       string `json:"Name"`
	Type       string `json:"Type"`
	ChildCount int    `json:"ChildCount"`
}

func getLatest(t *testing.T, srv *Server, path, token string) []latestDTO {
	t.Helper()
	rec := seerrGet(t, srv, path, withToken(token))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s status = %d, body %s", path, rec.Code, rec.Body.String())
	}
	var out []latestDTO
	decodeBody(t, rec, &out)
	return out
}

func latestIDs(list []latestDTO) []string {
	ids := make([]string, len(list))
	for i, dto := range list {
		ids[i] = dto.ID
	}
	return ids
}

func equalIDs(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// TestItemsLatestNewestFirst pins GET /Items/Latest:
// the bare BaseItemDto array (not the QueryResult
// envelope), newest first by DateCreated, episodes
// grouped under their series at Jellyfin's default,
// Limit and ParentId honoured the way Seerr's
// getRecentlyAdded sends them — and the literal
// route winning over /Items/{itemId} without
// breaking item-by-id.
func TestItemsLatestNewestFirst(t *testing.T) {
	f := seerrDeltaStore(t)
	srv := New(f.store, testConfigStore(t), "test")
	token := signIn(t, srv, "testuser", "")

	if rec := seerrGet(t, srv, "/Items/Latest", nil); rec.Code != http.StatusUnauthorized {
		t.Errorf("GET /Items/Latest without a token = %d, want 401", rec.Code)
	}

	// Across the libraries: the three episodes fold
	// into their series (group of 3, ChildCount set),
	// standing where the newest episode (at+4h)
	// earns — between the new movie (at+5h) and the
	// old one (at+3h).
	all := getLatest(t, srv, "/Items/Latest", token)
	if want := []string{f.movieNew.ID, f.series.ID, f.movieOld.ID}; !equalIDs(latestIDs(all), want) {
		t.Fatalf("Latest across libraries = %v, want %v", latestIDs(all), want)
	}
	if all[1].Type != model.KindSeries || all[1].ChildCount != 3 {
		t.Errorf("grouped entry = %s/%d children, want the Series with ChildCount 3", all[1].Type, all[1].ChildCount)
	}

	// Limit counts groups, Jellyfin's walk.
	if got := getLatest(t, srv, "/Items/Latest?Limit=1", token); !equalIDs(latestIDs(got), []string{f.movieNew.ID}) {
		t.Errorf("Latest?Limit=1 = %v, want just the new movie", latestIDs(got))
	}

	// ParentId localizes: the shows library's latest
	// is the one series group; the movies library's
	// is its two movies, newest first.
	if got := getLatest(t, srv, "/Items/Latest?ParentId="+f.showsLib.ID, token); !equalIDs(latestIDs(got), []string{f.series.ID}) {
		t.Errorf("Latest in Shows = %v, want the series group alone", latestIDs(got))
	}
	if got := getLatest(t, srv, "/Items/Latest?ParentId="+f.moviesLib.ID, token); !equalIDs(latestIDs(got), []string{f.movieNew.ID, f.movieOld.ID}) {
		t.Errorf("Latest in Movies = %v, want [new old]", latestIDs(got))
	}

	// GroupItems=false answers the raw episodes,
	// newest first.
	raw := getLatest(t, srv, "/Items/Latest?ParentId="+f.showsLib.ID+"&GroupItems=false", token)
	if want := []string{f.ep2.ID, f.ep3.ID, f.ep1.ID}; !equalIDs(latestIDs(raw), want) {
		t.Errorf("Latest ungrouped = %v, want %v", latestIDs(raw), want)
	}

	// A resolvable userId scopes as it always did.
	if rec := seerrGet(t, srv, "/Items/Latest?userId="+auth.UserID("testuser"), withToken(token)); rec.Code != http.StatusOK {
		t.Errorf("Latest with the real userId = %d, want 200", rec.Code)
	}

	// An unresolvable userId falls back to the
	// authenticated caller instead of 404ing —
	// Jellyfin's GetLatestMedia behaviour, and the
	// fix for Seerr's sync: Seerr sends the literal
	// "Me" when it stored no Id at connect time,
	// and a stale unknown Id fails the same way.
	// The fallback answer is the caller's own
	// Latest — the same Ids in the same order as
	// the no-userId call (getLatest fails the test
	// on any non-200, so the status is pinned too).
	plain := latestIDs(getLatest(t, srv, "/Items/Latest", token))
	for _, bad := range []string{"Me", "00000000000000000000000000000000"} {
		got := getLatest(t, srv, "/Items/Latest?userId="+bad, token)
		if !equalIDs(latestIDs(got), plain) {
			t.Errorf("Latest with userId=%s = %v, want the no-userId answer %v (authenticated-caller fallback)", bad, latestIDs(got), plain)
		}
	}

	// The item route is unharmed by the literal
	// segment: a real Id still resolves, an unknown
	// one still 404s.
	if rec := seerrGet(t, srv, "/Items/"+f.movieNew.ID, nil); rec.Code != http.StatusOK {
		t.Errorf("GET /Items/{real id} = %d, want 200", rec.Code)
	}
	if rec := seerrGet(t, srv, "/Items/00000000000000000000000000000000", nil); rec.Code != http.StatusNotFound {
		t.Errorf("GET /Items/{unknown id} = %d, want 404", rec.Code)
	}
}

// TestUserItemsLatestMatchesBareRoute pins GET
// /Users/{userId}/Items/Latest (Phase 2bg): the
// user-scoped form Seerr's Recently Added Scan
// actually calls. It answers the same Latest
// selection as the bare route — same Ids, same
// order, Limit and ParentId honoured — behind the
// user-scoped routes' own gate (userScope): an
// unknown path user 404s, a carried-but-dead token
// 401s, and no token at all rides, the stance
// /Users/{userId}/Items and its neighbours take
// (where the bare route, a sync-surface route,
// demands a token). The literal Latest segment
// wins over /Users/{userId}/Items/{itemId}
// without breaking item-by-id under the user.
func TestUserItemsLatestMatchesBareRoute(t *testing.T) {
	f := seerrDeltaStore(t)
	srv := New(f.store, testConfigStore(t), "test")
	token := signIn(t, srv, "testuser", "")
	userID := auth.UserID("testuser")
	base := "/Users/" + userID + "/Items/Latest"

	// The exact call Seerr's scan makes — Limit,
	// ParentId and its userId query — answers the
	// movies library's latest, newest first, and
	// the same selection the bare route gives for
	// the same query.
	scoped := getLatest(t, srv, base+"?Limit=12&ParentId="+f.moviesLib.ID+"&userId="+userID, token)
	if want := []string{f.movieNew.ID, f.movieOld.ID}; !equalIDs(latestIDs(scoped), want) {
		t.Errorf("user-scoped Latest in Movies = %v, want %v", latestIDs(scoped), want)
	}
	bare := getLatest(t, srv, "/Items/Latest?Limit=12&ParentId="+f.moviesLib.ID+"&userId="+userID, token)
	if !equalIDs(latestIDs(scoped), latestIDs(bare)) {
		t.Errorf("user-scoped Latest = %v, bare route = %v, want the same selection", latestIDs(scoped), latestIDs(bare))
	}

	// Unscoped by ParentId, the whole Latest walk
	// matches too: groups, order, Limit.
	all := getLatest(t, srv, base, token)
	if want := []string{f.movieNew.ID, f.series.ID, f.movieOld.ID}; !equalIDs(latestIDs(all), want) {
		t.Errorf("user-scoped Latest across libraries = %v, want %v", latestIDs(all), want)
	}
	if got := getLatest(t, srv, base+"?Limit=1", token); !equalIDs(latestIDs(got), []string{f.movieNew.ID}) {
		t.Errorf("user-scoped Latest?Limit=1 = %v, want just the new movie", latestIDs(got))
	}

	// The userScope gate, each arm: no token rides
	// (the user routes' additive stance), a dead
	// token 401s, an unknown path user 404s.
	if rec := seerrGet(t, srv, base, nil); rec.Code != http.StatusOK {
		t.Errorf("user-scoped Latest without a token = %d, want 200 (userScope accepts no token)", rec.Code)
	}
	if rec := seerrGet(t, srv, base, withToken("deadbeef")); rec.Code != http.StatusUnauthorized {
		t.Errorf("user-scoped Latest with a dead token = %d, want 401", rec.Code)
	}
	if rec := seerrGet(t, srv, "/Users/00000000000000000000000000000000/Items/Latest", withToken(token)); rec.Code != http.StatusNotFound {
		t.Errorf("user-scoped Latest for an unknown user = %d, want 404", rec.Code)
	}

	// The literal segment did not swallow the
	// item route beneath it: a real Id under the
	// user still resolves.
	if rec := seerrGet(t, srv, "/Users/"+userID+"/Items/"+f.movieNew.ID, nil); rec.Code != http.StatusOK {
		t.Errorf("GET /Users/{id}/Items/{real id} = %d, want 200", rec.Code)
	}
}

// TestItemsIDsLowercaseAlias pins the ids alias on
// GET /Items: Seerr's getItemData sends lowercase
// ids, which GoFin silently ignored before the
// delta (the unfiltered list came back). Lowercase
// now filters exactly like Ids, and Ids wins when
// both spellings arrive.
func TestItemsIDsLowercaseAlias(t *testing.T) {
	f := seerrDeltaStore(t)
	srv := New(f.store, testConfigStore(t), "test")

	itemIDs := func(path string) map[string]bool {
		rec := seerrGet(t, srv, path, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s status = %d, body %s", path, rec.Code, rec.Body.String())
		}
		var res struct {
			Items []struct {
				ID string `json:"Id"`
			}
		}
		decodeBody(t, rec, &res)
		set := map[string]bool{}
		for _, it := range res.Items {
			set[it.ID] = true
		}
		return set
	}
	wantPair := map[string]bool{f.movieOld.ID: true, f.movieNew.ID: true}

	if got := itemIDs("/Items?Recursive=true&Ids=" + f.movieOld.ID + "," + f.movieNew.ID); len(got) != 2 || !got[f.movieOld.ID] || !got[f.movieNew.ID] {
		t.Errorf("Ids form = %v, want the two movies", got)
	}
	if got := itemIDs("/Items?Recursive=true&ids=" + f.movieOld.ID + "," + f.movieNew.ID); len(got) != len(wantPair) {
		t.Errorf("ids form = %v, want the same two movies as Ids", got)
	} else {
		for id := range wantPair {
			if !got[id] {
				t.Errorf("ids form is missing %s", id)
			}
		}
	}
	// A single lowercase id filters — before the fix
	// this returned the whole recursive list.
	if got := itemIDs("/Items?Recursive=true&ids=" + f.ep1.ID); len(got) != 1 || !got[f.ep1.ID] {
		t.Errorf("ids single = %v, want just the episode", got)
	}
	// Both spellings: Ids wins.
	if got := itemIDs("/Items?Recursive=true&Ids=" + f.movieOld.ID + "&ids=" + f.movieNew.ID); len(got) != 1 || !got[f.movieOld.ID] {
		t.Errorf("Ids+ids = %v, want Ids to win (the old movie alone)", got)
	}
}

// showsEnvelope is the wire reading of the Shows
// routes' QueryResult.
type showsEnvelope struct {
	Items []struct {
		ID          string `json:"Id"`
		Name        string `json:"Name"`
		Type        string `json:"Type"`
		IndexNumber *int   `json:"IndexNumber"`
	} `json:"Items"`
	TotalRecordCount int `json:"TotalRecordCount"`
}

func getShows(t *testing.T, srv *Server, path, token string) showsEnvelope {
	t.Helper()
	rec := seerrGet(t, srv, path, withToken(token))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s status = %d, body %s", path, rec.Code, rec.Body.String())
	}
	var env showsEnvelope
	decodeBody(t, rec, &env)
	return env
}

// TestShowSeasonsAndEpisodes pins GET
// /Shows/{seriesId}/Seasons and /Episodes:
// TvShowsController's envelopes carrying the fixture
// series' real children in season/episode order, the
// seasonId selection Seerr's getEpisodes sends, and
// Jellyfin's 404 for an unknown (or non-series) Id.
func TestShowSeasonsAndEpisodes(t *testing.T) {
	f := seerrDeltaStore(t)
	srv := New(f.store, testConfigStore(t), "test")
	token := signIn(t, srv, "testuser", "")

	for _, route := range []string{"/Shows/" + f.series.ID + "/Seasons", "/Shows/" + f.series.ID + "/Episodes"} {
		if rec := seerrGet(t, srv, route, nil); rec.Code != http.StatusUnauthorized {
			t.Errorf("GET %s without a token = %d, want 401", route, rec.Code)
		}
	}

	seasons := getShows(t, srv, "/Shows/"+f.series.ID+"/Seasons", token)
	if seasons.TotalRecordCount != 2 || len(seasons.Items) != 2 {
		t.Fatalf("Seasons = %d items (total %d), want 2", len(seasons.Items), seasons.TotalRecordCount)
	}
	if seasons.Items[0].ID != f.season1.ID || seasons.Items[1].ID != f.season2.ID {
		t.Errorf("Seasons order = [%s %s], want season 1 then season 2",
			seasons.Items[0].ID, seasons.Items[1].ID)
	}
	if seasons.Items[0].Type != model.KindSeason {
		t.Errorf("season Type = %q, want Season", seasons.Items[0].Type)
	}

	episodes := getShows(t, srv, "/Shows/"+f.series.ID+"/Episodes", token)
	if episodes.TotalRecordCount != 3 || len(episodes.Items) != 3 {
		t.Fatalf("Episodes = %d items (total %d), want 3", len(episodes.Items), episodes.TotalRecordCount)
	}
	wantOrder := []string{f.ep1.ID, f.ep2.ID, f.ep3.ID}
	for i, want := range wantOrder {
		if episodes.Items[i].ID != want {
			t.Errorf("Episodes[%d] = %s, want %s (season/episode order)", i, episodes.Items[i].ID, want)
		}
	}

	// Seerr's selection: seasonId (its lowercase
	// spelling) narrows to that season's episodes.
	bySeason := getShows(t, srv, "/Shows/"+f.series.ID+"/Episodes?seasonId="+f.season2.ID, token)
	if len(bySeason.Items) != 1 || bySeason.Items[0].ID != f.ep3.ID {
		t.Errorf("Episodes?seasonId=S2 = %v, want just S2E1", bySeason.Items)
	}
	// The season-number form agrees.
	byNumber := getShows(t, srv, "/Shows/"+f.series.ID+"/Episodes?Season=1", token)
	if len(byNumber.Items) != 2 || byNumber.Items[0].ID != f.ep1.ID || byNumber.Items[1].ID != f.ep2.ID {
		t.Errorf("Episodes?Season=1 = %v, want S1's two episodes", byNumber.Items)
	}
	// A season number the series does not have:
	// Jellyfin's empty list, not an error.
	if none := getShows(t, srv, "/Shows/"+f.series.ID+"/Episodes?Season=9", token); none.TotalRecordCount != 0 || len(none.Items) != 0 {
		t.Errorf("Episodes?Season=9 = %d items, want an empty list", len(none.Items))
	}
	// An unknown seasonId 404s in Jellyfin's manner,
	// and so does a non-season Id in the slot.
	if rec := seerrGet(t, srv, "/Shows/"+f.series.ID+"/Episodes?seasonId=00000000000000000000000000000000", withToken(token)); rec.Code != http.StatusNotFound {
		t.Errorf("Episodes?seasonId={unknown} = %d, want 404", rec.Code)
	}
	if rec := seerrGet(t, srv, "/Shows/"+f.series.ID+"/Episodes?seasonId="+f.movieNew.ID, withToken(token)); rec.Code != http.StatusNotFound {
		t.Errorf("Episodes?seasonId={a movie} = %d, want 404", rec.Code)
	}

	// Unknown series, and a non-series Id in the
	// series slot: 404 on both routes.
	for _, id := range []string{"00000000000000000000000000000000", f.movieNew.ID} {
		for _, tail := range []string{"/Seasons", "/Episodes"} {
			if rec := seerrGet(t, srv, "/Shows/"+id+tail, withToken(token)); rec.Code != http.StatusNotFound {
				t.Errorf("GET /Shows/%s%s = %d, want 404", id, tail, rec.Code)
			}
		}
	}
}
