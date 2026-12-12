package metadata

import (
	"io"
	"net/http"
	"strings"
	"testing"
)

// fakeTransport is a canned TMDB: it records every request URL and
// answers through respond(url) -> (body, status).
type fakeTransport struct {
	calls   []string
	respond func(url string) (string, int)
}

func (t *fakeTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	u := req.URL.String()
	t.calls = append(t.calls, u)
	body, status := t.respond(u)
	return &http.Response{
		StatusCode: status,
		Body:       io.NopCloser(strings.NewReader(body)),
		Header:     make(http.Header),
		Request:    req,
	}, nil
}

func (t *fakeTransport) count(substr string) int {
	n := 0
	for _, c := range t.calls {
		if strings.Contains(c, substr) {
			n++
		}
	}
	return n
}

func testClient(ft *fakeTransport) *TMDBClient {
	c := NewTMDBClient("test-key")
	c.BaseURL = "http://tmdb.test/3"
	c.ImageBaseURL = "http://tmdb.test/t/p"
	c.HTTPClient = &http.Client{Transport: ft}
	return c
}

func TestSearchMovieExactTitleAndYearWins(t *testing.T) {
	ft := &fakeTransport{respond: func(url string) (string, int) {
		return `{"results":[
			{"id":111,"title":"Mulan","release_date":"1998-06-19"},
			{"id":222,"title":"Mulan","release_date":"2020-09-04"},
			{"id":333,"title":"Mulan Returns","release_date":"2020-01-01"}
		]}`, 200
	}}
	c := testClient(ft)

	id, ok := c.searchMovie("Mulan", 2020)
	if !ok {
		t.Fatal("searchMovie returned no match")
	}
	// 222 is exact title (8) + year (2) = 10; the first result is
	// exact title only (8), the third is prefix (4) + year (2).
	if id != 222 {
		t.Errorf("searchMovie id = %d, want 222", id)
	}
	if got := ft.calls[0]; !strings.Contains(got, "/search/movie?") ||
		!strings.Contains(got, "query=Mulan") || !strings.Contains(got, "year=2020") ||
		!strings.Contains(got, "api_key=test-key") {
		t.Errorf("search URL = %q, want query/year/api_key params", got)
	}
}

func TestSearchTVPrefixBeatsUnrelated(t *testing.T) {
	ft := &fakeTransport{respond: func(url string) (string, int) {
		return `{"results":[
			{"id":10,"name":"Something Else","first_air_date":"2021-01-01"},
			{"id":20,"name":"Dune Prophecy","first_air_date":"2024-11-17"}
		]}`, 200
	}}
	c := testClient(ft)

	id, ok := c.searchTV("Dune", 0)
	if !ok || id != 20 {
		t.Errorf("searchTV = %d, %v; want 20, true (prefix match)", id, ok)
	}
	if strings.Contains(ft.calls[0], "first_air_date_year") {
		t.Errorf("search URL %q should omit the year param when year is 0", ft.calls[0])
	}
}

func TestSearchNoResults(t *testing.T) {
	ft := &fakeTransport{respond: func(url string) (string, int) {
		return `{"results":[]}`, 200
	}}
	c := testClient(ft)
	if id, ok := c.searchMovie("Nothing", 2000); ok {
		t.Errorf("searchMovie = %d, true; want no match", id)
	}
}

func TestSearchMalformedJSONDoesNotPanic(t *testing.T) {
	ft := &fakeTransport{respond: func(url string) (string, int) {
		return `this is not json`, 200
	}}
	c := testClient(ft)
	if _, ok := c.searchTV("Broken", 2020); ok {
		t.Error("searchTV on malformed JSON should report no match")
	}
}

func TestScoreTMDBTitle(t *testing.T) {
	cases := []struct {
		name, title string
		want        int
	}{
		{"Dune", "dune", 8},
		{" Dune ", "Dune", 8},
		{"Dune", "Dune Part Two", 4},
		{"Dune", "Dunebuggy", 4}, // plain prefix per the scoring contract
		{"Dune", "Arrakis", 0},
		{"", "Dune", 0},
		{"Dune", "", 0},
	}
	for _, tc := range cases {
		if got := scoreTMDBTitle(tc.name, tc.title); got != tc.want {
			t.Errorf("scoreTMDBTitle(%q, %q) = %d, want %d", tc.name, tc.title, got, tc.want)
		}
	}
}
