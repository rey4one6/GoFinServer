package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"time"
)

// The arr clients (Phase 2ce): minimal Sonarr + Radarr
// REST (API v3) clients, just wide enough for the
// thumbs-down mechanism in pendingdelete.go — find the
// entry a GoFin item names, read and flip its monitored
// flag, and (only from the armed sweep) delete it with
// its files. Nothing else in GoFin talks to the arrs.
//
// A client is configured by a base URL and an API key
// from Settings; an empty either leaves it unconfigured,
// and every operation on an unconfigured client is a
// no-op error the caller logs and walks past — the
// mechanism must never break the thumbs themselves.

// arrHTTPTimeout bounds one arr call: the thumbs path
// runs these synchronously, and a hung arr must not hang
// a user's thumbs post with it.
const arrHTTPTimeout = 15 * time.Second

// arrClient is one arr app's transport: a base URL, the
// X-Api-Key header every v3 call carries, and a bounded
// HTTP client.
type arrClient struct {
	baseURL string
	apiKey  string
	http    *http.Client
}

// newArrClient builds a client from settings values. The
// base URL's trailing slash is trimmed so paths join
// cleanly.
func newArrClient(baseURL, apiKey string) *arrClient {
	return &arrClient{
		baseURL: strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		apiKey:  strings.TrimSpace(apiKey),
		http:    &http.Client{Timeout: arrHTTPTimeout},
	}
}

// configured reports whether the client has both halves
// of a link (URL and key).
func (c *arrClient) configured() bool {
	return c != nil && c.baseURL != "" && c.apiKey != ""
}

// do runs one v3 call: path is the API path below the
// base ("/api/v3/..."), body (when non-nil) is sent as
// JSON, and a non-2xx answer is an error carrying the
// status and a slice of the response body.
func (c *arrClient) do(method, path string, body any) ([]byte, error) {
	if !c.configured() {
		return nil, fmt.Errorf("arr client not configured")
	}
	var rdr io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		rdr = bytes.NewReader(data)
	}
	req, err := http.NewRequest(method, c.baseURL+path, rdr)
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-Api-Key", c.apiKey)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, fmt.Errorf("%s %s: %s: %s", method, path, resp.Status, strings.TrimSpace(string(data)))
	}
	return data, nil
}

// getJSON runs a GET and decodes the answer into out.
func (c *arrClient) getJSON(path string, out any) error {
	data, err := c.do(http.MethodGet, path, nil)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, out)
}

// getResource fetches one resource as a raw field map, so
// a monitored flip can PUT the whole resource back with
// every field the arr owns carried through untouched
// (the v3 update routes want the full resource, not a
// patch).
func (c *arrClient) getResource(path string) (map[string]any, error) {
	var m map[string]any
	if err := c.getJSON(path, &m); err != nil {
		return nil, err
	}
	return m, nil
}

// setResourceMonitored flips one resource's monitored
// flag by the full-resource round trip: GET the resource,
// set the flag, PUT it back to putPath.
func (c *arrClient) setResourceMonitored(getPath, putPath string, monitored bool) error {
	res, err := c.getResource(getPath)
	if err != nil {
		return err
	}
	res["monitored"] = monitored
	_, err = c.do(http.MethodPut, putPath, res)
	return err
}

// arrPathMatches reports whether an arr entry's path
// names one of the candidate filesystem paths: cleaned
// equality, so a trailing slash or a redundant separator
// never defeats the match.
func arrPathMatches(arrPath string, candidates ...string) bool {
	if arrPath == "" {
		return false
	}
	want := filepath.Clean(arrPath)
	for _, cand := range candidates {
		if cand != "" && filepath.Clean(cand) == want {
			return true
		}
	}
	return false
}

// --- Sonarr ---

// sonarrSeries is the slice of a Sonarr series resource
// the mechanism reads: identity (id / tvdbId / path) and
// the monitored flag.
type sonarrSeries struct {
	ID        int    `json:"id"`
	Title     string `json:"title"`
	TvdbID    int    `json:"tvdbId"`
	Path      string `json:"path"`
	Monitored bool   `json:"monitored"`
}

// sonarrEpisode is the slice of a Sonarr episode resource
// the mechanism reads: identity, season/episode numbers,
// the file id a delete names, and the monitored flag.
type sonarrEpisode struct {
	ID            int  `json:"id"`
	SeriesID      int  `json:"seriesId"`
	EpisodeFileID int  `json:"episodeFileId"`
	SeasonNumber  int  `json:"seasonNumber"`
	EpisodeNumber int  `json:"episodeNumber"`
	Monitored     bool `json:"monitored"`
	HasFile       bool `json:"hasFile"`
}

// sonarrFindSeries locates one series in Sonarr: by
// TvdbId when the item carries one, else by path. A
// missing entry is (nil, false, nil) — a normal answer,
// not an error.
func (c *arrClient) sonarrFindSeries(tvdbID int, path string) (*sonarrSeries, bool, error) {
	var all []sonarrSeries
	if err := c.getJSON("/api/v3/series", &all); err != nil {
		return nil, false, err
	}
	if tvdbID > 0 {
		for i := range all {
			if all[i].TvdbID == tvdbID {
				return &all[i], true, nil
			}
		}
	}
	for i := range all {
		if arrPathMatches(all[i].Path, path) {
			return &all[i], true, nil
		}
	}
	return nil, false, nil
}

// sonarrSetSeriesMonitored flips a series' monitored
// flag (Sonarr's v3 series update takes the full
// resource at the collection path, id in the body).
func (c *arrClient) sonarrSetSeriesMonitored(id int, monitored bool) error {
	p := fmt.Sprintf("/api/v3/series/%d", id)
	return c.setResourceMonitored(p, "/api/v3/series", monitored)
}

// sonarrDeleteSeries deletes a series WITH its files —
// the armed sweep's one irreversible call on the TV side.
func (c *arrClient) sonarrDeleteSeries(id int) error {
	_, err := c.do(http.MethodDelete, fmt.Sprintf("/api/v3/series/%d?deleteFiles=true&addImportListExclusion=false", id), nil)
	return err
}

// sonarrFindEpisode locates one episode of a series by
// season and episode number. A missing episode is
// (nil, false, nil).
func (c *arrClient) sonarrFindEpisode(seriesID, season, number int) (*sonarrEpisode, bool, error) {
	var eps []sonarrEpisode
	if err := c.getJSON(fmt.Sprintf("/api/v3/episode?seriesId=%d", seriesID), &eps); err != nil {
		return nil, false, err
	}
	for i := range eps {
		if eps[i].SeasonNumber == season && eps[i].EpisodeNumber == number {
			return &eps[i], true, nil
		}
	}
	return nil, false, nil
}

// sonarrSetEpisodeMonitored flips one episode's
// monitored flag through Sonarr's episode/monitor route
// (the route the UI's per-episode toggle uses; it takes
// ids, not a full resource).
func (c *arrClient) sonarrSetEpisodeMonitored(episodeID int, monitored bool) error {
	_, err := c.do(http.MethodPost, "/api/v3/episode/monitor", map[string]any{
		"episodeIds": []int{episodeID},
		"monitored":  monitored,
	})
	return err
}

// sonarrDeleteEpisodeFile deletes one episode's file by
// its episodeFileId — the episode-level delete: the
// series and its other episodes are untouched.
func (c *arrClient) sonarrDeleteEpisodeFile(episodeFileID int) error {
	_, err := c.do(http.MethodDelete, fmt.Sprintf("/api/v3/episodefile/%d", episodeFileID), nil)
	return err
}

// --- Radarr ---

// radarrMovie is the slice of a Radarr movie resource the
// mechanism reads: identity (id / tmdbId / path) and the
// monitored flag.
type radarrMovie struct {
	ID        int    `json:"id"`
	Title     string `json:"title"`
	TmdbID    int    `json:"tmdbId"`
	Path      string `json:"path"`
	Monitored bool   `json:"monitored"`
}

// radarrFindMovie locates one movie in Radarr: by TmdbId
// when the item carries one, else by path — the item's
// own path (a file inside the movie folder) or its
// directory both name the entry. A missing entry is
// (nil, false, nil).
func (c *arrClient) radarrFindMovie(tmdbID int, itemPath string) (*radarrMovie, bool, error) {
	var all []radarrMovie
	if err := c.getJSON("/api/v3/movie", &all); err != nil {
		return nil, false, err
	}
	if tmdbID > 0 {
		for i := range all {
			if all[i].TmdbID == tmdbID {
				return &all[i], true, nil
			}
		}
	}
	for i := range all {
		if arrPathMatches(all[i].Path, itemPath, filepath.Dir(itemPath)) {
			return &all[i], true, nil
		}
	}
	return nil, false, nil
}

// radarrSetMovieMonitored flips a movie's monitored flag
// (Radarr's v3 movie update takes the full resource at
// the item path).
func (c *arrClient) radarrSetMovieMonitored(id int, monitored bool) error {
	p := fmt.Sprintf("/api/v3/movie/%d", id)
	return c.setResourceMonitored(p, p, monitored)
}

// radarrDeleteMovie deletes a movie WITH its files — the
// armed sweep's one irreversible call on the movie side.
func (c *arrClient) radarrDeleteMovie(id int) error {
	_, err := c.do(http.MethodDelete, fmt.Sprintf("/api/v3/movie/%d?deleteFiles=true&addImportListExclusion=false", id), nil)
	return err
}
