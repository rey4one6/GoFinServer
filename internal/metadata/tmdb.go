// TMDB remote metadata provider.
//
// A Go re-implementation of the field mapping and title scoring of
// Jellyfin's TMDb plugin (reference/jellyfin/MediaBrowser.Providers/
// Plugins/Tmdb/): TmdbUtils' search scoring (exact title 8, title
// prefix 4, year 2) and the Movie/TV providers' field mapping
// (overview, genres, vote_average, dates, US-first parental rating).
//
// Unlike the Jellyfin plugin there is NO built-in API key here: the
// client only ever uses the user's own key from GoFin's settings,
// and it is inert without one.

package metadata

import (
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"gofin/internal/model"
)

// TMDBClient talks to the TMDB API v3 with the user's API key.
type TMDBClient struct {
	APIKey       string
	BaseURL      string // API base, no trailing slash
	ImageBaseURL string // image CDN base, no trailing slash
	HTTPClient   *http.Client
}

// NewTMDBClient builds a client for the live TMDB API.
func NewTMDBClient(apiKey string) *TMDBClient {
	return &TMDBClient{
		APIKey:       apiKey,
		BaseURL:      "https://api.themoviedb.org/3",
		ImageBaseURL: "https://image.tmdb.org/t/p",
		HTTPClient:   &http.Client{Timeout: 15 * time.Second},
	}
}

func (c *TMDBClient) httpClient() *http.Client {
	if c != nil && c.HTTPClient != nil {
		return c.HTTPClient
	}
	return http.DefaultClient
}

// getJSON GETs BaseURL+path (path already carries its query string)
// and decodes the JSON body into out. Any failure — transport,
// non-200, malformed JSON — reports false; callers skip the item.
func (c *TMDBClient) getJSON(path string, out any) bool {
	if c == nil || c.APIKey == "" {
		return false
	}
	req, err := http.NewRequest(http.MethodGet, c.BaseURL+path, nil)
	if err != nil {
		return false
	}
	resp, err := c.httpClient().Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return false
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return false
	}
	return json.Unmarshal(body, out) == nil
}

// getBytes GETs a full URL and returns the body (used for images).
func (c *TMDBClient) getBytes(rawURL string) ([]byte, bool) {
	if c == nil {
		return nil, false
	}
	req, err := http.NewRequest(http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, false
	}
	resp, err := c.httpClient().Do(req)
	if err != nil {
		return nil, false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, false
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil || len(body) == 0 {
		return nil, false
	}
	return body, true
}

func (c *TMDBClient) keyParam() string {
	return "api_key=" + url.QueryEscape(c.APIKey)
}

// --- search ---

// tmdbSearchResult is one row of a /search/movie or /search/tv
// response; movies use Title/ReleaseDate, series Name/FirstAirDate.
type tmdbSearchResult struct {
	ID            int    `json:"id"`
	Title         string `json:"title"`
	Name          string `json:"name"`
	OriginalTitle string `json:"original_title"`
	OriginalName  string `json:"original_name"`
	ReleaseDate   string `json:"release_date"`
	FirstAirDate  string `json:"first_air_date"`
}

func (r tmdbSearchResult) title() string {
	if r.Title != "" {
		return r.Title
	}
	return r.Name
}

func (r tmdbSearchResult) originalTitle() string {
	if r.OriginalTitle != "" {
		return r.OriginalTitle
	}
	return r.OriginalName
}

func (r tmdbSearchResult) date() string {
	if r.ReleaseDate != "" {
		return r.ReleaseDate
	}
	return r.FirstAirDate
}

type tmdbSearchResponse struct {
	Results []tmdbSearchResult `json:"results"`
}

// Title scoring, a port of TmdbUtils.FindBestMatch's weights.
const (
	tmdbTitleExactScore  = 8
	tmdbTitlePrefixScore = 4
	tmdbYearScore        = 2
)

func scoreTMDBTitle(name, title string) int {
	n := strings.ToLower(strings.TrimSpace(name))
	t := strings.ToLower(strings.TrimSpace(title))
	if n == "" || t == "" {
		return 0
	}
	if n == t {
		return tmdbTitleExactScore
	}
	if len(t) > len(n) && strings.HasPrefix(t, n) {
		return tmdbTitlePrefixScore
	}
	return 0
}

func scoreTMDBYear(itemYear int, date string) int {
	if itemYear == 0 {
		return 0
	}
	d := parseTMDBDate(date)
	if d.IsZero() || d.Year() != itemYear {
		return 0
	}
	return tmdbYearScore
}

// bestTMDBMatch picks the highest-scoring search result; ties keep
// the earlier (more relevant) result, as in TmdbUtils.
func bestTMDBMatch(results []tmdbSearchResult, name string, year int) (tmdbSearchResult, bool) {
	if len(results) == 0 {
		return tmdbSearchResult{}, false
	}
	best := results[0]
	bestScore := -1
	for _, res := range results {
		score := scoreTMDBTitle(name, res.title())
		if s := scoreTMDBTitle(name, res.originalTitle()); s > score {
			score = s
		}
		score += scoreTMDBYear(year, res.date())
		if score > bestScore {
			bestScore = score
			best = res
		}
	}
	return best, true
}

// searchMovie / searchTV return the best match's TMDB id.
func (c *TMDBClient) searchMovie(name string, year int) (int, bool) {
	q := url.Values{}
	q.Set("query", name)
	if year != 0 {
		q.Set("year", strconv.Itoa(year))
	}
	var resp tmdbSearchResponse
	if !c.getJSON("/search/movie?"+q.Encode()+"&"+c.keyParam(), &resp) {
		return 0, false
	}
	best, ok := bestTMDBMatch(resp.Results, name, year)
	if !ok || best.ID <= 0 {
		return 0, false
	}
	return best.ID, true
}

func (c *TMDBClient) searchTV(name string, year int) (int, bool) {
	q := url.Values{}
	q.Set("query", name)
	if year != 0 {
		q.Set("first_air_date_year", strconv.Itoa(year))
	}
	var resp tmdbSearchResponse
	if !c.getJSON("/search/tv?"+q.Encode()+"&"+c.keyParam(), &resp) {
		return 0, false
	}
	best, ok := bestTMDBMatch(resp.Results, name, year)
	if !ok || best.ID <= 0 {
		return 0, false
	}
	return best.ID, true
}

// --- credits (Phase 2al) ---

// The people mapping is a port of Jellyfin's Tmdb plugin
// (TmdbMovieProvider / TmdbSeriesProvider /
// TmdbEpisodeProvider over TmdbUtils): cast in billing
// order, capped at the plugin's MaxCastMembers default
// (15); crew kept only where TmdbUtils.MapCrewToPersonType
// lands — directing+director is Director,
// production+producer is Producer, and the writing jobs
// {writer, screenplay, novel} are Writer. A series prefers
// its AGGREGATE credits cast (the provider checks
// AggregateCredits first), falling back to the plain
// credits cast. Profile images are the plugin's profile
// size, w185.

const tmdbMaxCastMembers = 15

type tmdbCastMember struct {
	Name        string `json:"name"`
	Character   string `json:"character"`
	ProfilePath string `json:"profile_path"`
	Order       int    `json:"order"`
}

type tmdbCrewMember struct {
	Name        string `json:"name"`
	Job         string `json:"job"`
	Department  string `json:"department"`
	ProfilePath string `json:"profile_path"`
}

// tmdbCredits is the credits object TMDB appends to movie,
// TV, season and episode details; episodes also carry
// their guest stars inside it.
type tmdbCredits struct {
	Cast       []tmdbCastMember `json:"cast"`
	Crew       []tmdbCrewMember `json:"crew"`
	GuestStars []tmdbCastMember `json:"guest_stars"`
}

// tmdbAggregateCastMember is one aggregate-credits cast
// row: the person's roles across the series ride in Roles
// instead of a single Character.
type tmdbAggregateCastMember struct {
	Name        string `json:"name"`
	ProfilePath string `json:"profile_path"`
	Order       int    `json:"order"`
	Roles       []struct {
		Character string `json:"character"`
	} `json:"roles"`
}

type tmdbAggregateCredits struct {
	Cast []tmdbAggregateCastMember `json:"cast"`
}

// profileURL is the person's image URL at the plugin's
// profile size, or "" when TMDB has no picture — the item
// then renders the initial disc, as it does for any
// picture-less person.
func (c *TMDBClient) profileURL(profilePath string) string {
	if profilePath == "" {
		return ""
	}
	return c.ImageBaseURL + "/w185" + profilePath
}

// mapCast maps TMDB cast rows to people of the given kind
// ("Actor", or "GuestStar" for episode guests): billing
// order, the plugin's cap, blank names skipped.
func (c *TMDBClient) mapCast(cast []tmdbCastMember, kind string) []model.Person {
	rows := append([]tmdbCastMember(nil), cast...)
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].Order < rows[j].Order })
	var people []model.Person
	for _, m := range rows {
		name := strings.TrimSpace(m.Name)
		if name == "" {
			continue
		}
		people = append(people, person(name, strings.TrimSpace(m.Character), kind, c.profileURL(m.ProfilePath)))
		if len(people) >= tmdbMaxCastMembers {
			break
		}
	}
	return people
}

// mapAggregateCast is mapCast over aggregate rows; the
// role is the first character the person played.
func (c *TMDBClient) mapAggregateCast(cast []tmdbAggregateCastMember) []model.Person {
	rows := append([]tmdbAggregateCastMember(nil), cast...)
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].Order < rows[j].Order })
	var people []model.Person
	for _, m := range rows {
		name := strings.TrimSpace(m.Name)
		if name == "" {
			continue
		}
		role := ""
		if len(m.Roles) > 0 {
			role = strings.TrimSpace(m.Roles[0].Character)
		}
		people = append(people, person(name, role, "Actor", c.profileURL(m.ProfilePath)))
		if len(people) >= tmdbMaxCastMembers {
			break
		}
	}
	return people
}

// crewKind is TmdbUtils.MapCrewToPersonType: the only
// crew kinds GoFin keeps, "" for the rest.
func crewKind(job, department string) string {
	job = strings.ToLower(strings.TrimSpace(job))
	department = strings.ToLower(strings.TrimSpace(department))
	switch {
	case department == "directing" && job == "director":
		return "Director"
	case department == "production" && job == "producer":
		return "Producer"
	case job == "writer" || job == "screenplay" || job == "novel":
		return "Writer"
	}
	return ""
}

// mapCrew maps TMDB crew rows to the kept kinds, one
// entry per person per kind, in response order.
func (c *TMDBClient) mapCrew(crew []tmdbCrewMember) []model.Person {
	var people []model.Person
	seen := map[string]bool{}
	for _, m := range crew {
		kind := crewKind(m.Job, m.Department)
		name := strings.TrimSpace(m.Name)
		if kind == "" || name == "" {
			continue
		}
		key := kind + "\x00" + name
		if seen[key] {
			continue
		}
		seen[key] = true
		people = append(people, person(name, "", kind, c.profileURL(m.ProfilePath)))
	}
	return people
}

// people assembles an item's People from a credits
// object, the providers' own order: cast first, then the
// kept crew.
func (cr tmdbCredits) people(c *TMDBClient) []model.Person {
	people := c.mapCast(cr.Cast, "Actor")
	return append(people, c.mapCrew(cr.Crew)...)
}

// --- details ---

type tmdbGenre struct {
	Name string `json:"name"`
}

func tmdbGenreNames(genres []tmdbGenre) []string {
	var names []string
	for _, g := range genres {
		if g.Name != "" {
			names = append(names, g.Name)
		}
	}
	return names
}

type tmdbMovieDetails struct {
	ID           int         `json:"id"`
	Title        string      `json:"title"`
	Overview     string      `json:"overview"`
	ReleaseDate  string      `json:"release_date"`
	VoteAverage  float64     `json:"vote_average"`
	PosterPath   string      `json:"poster_path"`
	BackdropPath string      `json:"backdrop_path"`
	Genres       []tmdbGenre `json:"genres"`
	Credits      tmdbCredits `json:"credits"`
	ReleaseDates struct {
		Results []struct {
			ISO3166 string `json:"iso_3166_1"`
			Entries []struct {
				Certification string `json:"certification"`
			} `json:"release_dates"`
		} `json:"results"`
	} `json:"release_dates"`
}

// officialRating is the movie's US certification if one exists,
// else the first non-empty certification from any country.
func (d *tmdbMovieDetails) officialRating() string {
	fallback := ""
	for _, res := range d.ReleaseDates.Results {
		for _, e := range res.Entries {
			cert := strings.TrimSpace(e.Certification)
			if cert == "" {
				continue
			}
			if strings.EqualFold(res.ISO3166, "US") {
				return cert
			}
			if fallback == "" {
				fallback = cert
			}
		}
	}
	return fallback
}

func (c *TMDBClient) movieDetails(id int) (*tmdbMovieDetails, bool) {
	var d tmdbMovieDetails
	path := "/movie/" + strconv.Itoa(id) + "?append_to_response=release_dates,credits&" + c.keyParam()
	if !c.getJSON(path, &d) {
		return nil, false
	}
	return &d, true
}

type tmdbTVDetails struct {
	ID               int                  `json:"id"`
	Name             string               `json:"name"`
	Overview         string               `json:"overview"`
	FirstAirDate     string               `json:"first_air_date"`
	VoteAverage      float64              `json:"vote_average"`
	PosterPath       string               `json:"poster_path"`
	BackdropPath     string               `json:"backdrop_path"`
	Genres           []tmdbGenre          `json:"genres"`
	Credits          tmdbCredits          `json:"credits"`
	AggregateCredits tmdbAggregateCredits `json:"aggregate_credits"`
	ContentRatings   struct {
		Results []struct {
			ISO3166 string `json:"iso_3166_1"`
			Rating  string `json:"rating"`
		} `json:"results"`
	} `json:"content_ratings"`
}

// officialRating is the series' US content rating if one exists,
// else the first non-empty rating from any country.
func (d *tmdbTVDetails) officialRating() string {
	fallback := ""
	for _, res := range d.ContentRatings.Results {
		rating := strings.TrimSpace(res.Rating)
		if rating == "" {
			continue
		}
		if strings.EqualFold(res.ISO3166, "US") {
			return rating
		}
		if fallback == "" {
			fallback = rating
		}
	}
	return fallback
}

func (c *TMDBClient) tvDetails(id int) (*tmdbTVDetails, bool) {
	var d tmdbTVDetails
	path := "/tv/" + strconv.Itoa(id) + "?append_to_response=content_ratings,credits,aggregate_credits&" + c.keyParam()
	if !c.getJSON(path, &d) {
		return nil, false
	}
	return &d, true
}

type tmdbSeasonDetails struct {
	Name       string `json:"name"`
	Overview   string `json:"overview"`
	AirDate    string `json:"air_date"`
	PosterPath string `json:"poster_path"`
}

func (c *TMDBClient) seasonDetails(tvID, seasonNum int) (*tmdbSeasonDetails, bool) {
	var d tmdbSeasonDetails
	path := "/tv/" + strconv.Itoa(tvID) + "/season/" + strconv.Itoa(seasonNum) + "?" + c.keyParam()
	if !c.getJSON(path, &d) {
		return nil, false
	}
	return &d, true
}

type tmdbEpisodeDetails struct {
	Name        string      `json:"name"`
	Overview    string      `json:"overview"`
	AirDate     string      `json:"air_date"`
	StillPath   string      `json:"still_path"`
	VoteAverage float64     `json:"vote_average"`
	Credits     tmdbCredits `json:"credits"`
}

func (c *TMDBClient) episodeDetails(tvID, seasonNum, episodeNum int) (*tmdbEpisodeDetails, bool) {
	var d tmdbEpisodeDetails
	path := "/tv/" + strconv.Itoa(tvID) + "/season/" + strconv.Itoa(seasonNum) +
		"/episode/" + strconv.Itoa(episodeNum) + "?append_to_response=credits&" + c.keyParam()
	if !c.getJSON(path, &d) {
		return nil, false
	}
	return &d, true
}

// parseTMDBDate parses TMDB's "2006-01-02" dates; anything else
// yields the zero time.
func parseTMDBDate(s string) time.Time {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}
	}
	t, err := time.Parse("2006-01-02", s)
	if err != nil {
		return time.Time{}
	}
	return t
}

// tmdbDatePtr is parseTMDBDate as a pointer: nil when the date is
// absent or unparseable, so items carry no PremiereDate at all
// instead of a year-1 zero value.
func tmdbDatePtr(s string) *time.Time {
	t := parseTMDBDate(s)
	if t.IsZero() {
		return nil
	}
	return &t
}
