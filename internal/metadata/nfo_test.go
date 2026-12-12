package metadata

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"gofin/internal/model"
)

func writeNFO(t *testing.T, name, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestParseMovieNFO(t *testing.T) {
	p := writeNFO(t, "movie.nfo", `<?xml version="1.0" encoding="UTF-8"?>
<movie>
  <title>The Big Movie</title>
  <plot>A very big movie.</plot>
  <genre>Action</genre>
  <genre>Drama</genre>
  <mpaa>PG-13</mpaa>
  <rating>7.5</rating>
  <year>2020</year>
  <premiered>2020-05-17</premiered>
  <uniqueid type="tmdb">12345</uniqueid>
  <uniqueid type="imdb">tt9999999</uniqueid>
</movie>`)
	md, err := ParseNFO(p)
	if err != nil {
		t.Fatal(err)
	}
	if md.Name != "The Big Movie" {
		t.Errorf("Name = %q", md.Name)
	}
	if md.Overview != "A very big movie." {
		t.Errorf("Overview = %q", md.Overview)
	}
	if len(md.Genres) != 2 || md.Genres[0] != "Action" || md.Genres[1] != "Drama" {
		t.Errorf("Genres = %v", md.Genres)
	}
	if md.OfficialRating != "PG-13" {
		t.Errorf("OfficialRating = %q", md.OfficialRating)
	}
	if md.CommunityRating != 7.5 {
		t.Errorf("CommunityRating = %v", md.CommunityRating)
	}
	if md.ProductionYear != 2020 {
		t.Errorf("ProductionYear = %d", md.ProductionYear)
	}
	wantDate := time.Date(2020, 5, 17, 0, 0, 0, 0, time.UTC)
	if md.PremiereDate == nil || !md.PremiereDate.Equal(wantDate) {
		t.Errorf("PremiereDate = %v, want %v", md.PremiereDate, wantDate)
	}
	if md.ProviderIds["Tmdb"] != "12345" || md.ProviderIds["Imdb"] != "tt9999999" {
		t.Errorf("ProviderIds = %v", md.ProviderIds)
	}
}

func TestParseTVShowNFO(t *testing.T) {
	p := writeNFO(t, "tvshow.nfo", `<tvshow>
  <title>The Show</title>
  <plot>A show about shows.</plot>
  <genre>Comedy</genre>
  <mpaa>TV-PG</mpaa>
  <rating>8.25</rating>
  <premiered>2019-09-01</premiered>
  <uniqueid type="tvdb">777</uniqueid>
</tvshow>`)
	md, err := ParseNFO(p)
	if err != nil {
		t.Fatal(err)
	}
	if md.Name != "The Show" || md.Overview != "A show about shows." {
		t.Errorf("Name/Overview = %q / %q", md.Name, md.Overview)
	}
	if md.ProductionYear != 2019 {
		t.Errorf("ProductionYear = %d, want 2019 (from premiered)", md.ProductionYear)
	}
	if md.ProviderIds["Tvdb"] != "777" {
		t.Errorf("ProviderIds = %v", md.ProviderIds)
	}
}

func TestParseEpisodeNFO(t *testing.T) {
	p := writeNFO(t, "ep.nfo", `<episodedetails>
  <title>The Pilot</title>
  <plot>It begins.</plot>
  <aired>2021-03-04</aired>
  <rating>9.0</rating>
</episodedetails>`)
	md, err := ParseNFO(p)
	if err != nil {
		t.Fatal(err)
	}
	wantDate := time.Date(2021, 3, 4, 0, 0, 0, 0, time.UTC)
	if md.PremiereDate == nil || !md.PremiereDate.Equal(wantDate) {
		t.Errorf("PremiereDate = %v, want %v (from aired)", md.PremiereDate, wantDate)
	}
	if md.ProductionYear != 2021 {
		t.Errorf("ProductionYear = %d, want 2021", md.ProductionYear)
	}
}

func TestParseRatingsBlockFallback(t *testing.T) {
	p := writeNFO(t, "movie.nfo", `<movie>
  <title>Rated</title>
  <ratings><rating name="themoviedb" value="6.5" max="10"/></ratings>
</movie>`)
	md, err := ParseNFO(p)
	if err != nil {
		t.Fatal(err)
	}
	if md.CommunityRating != 6.5 {
		t.Errorf("CommunityRating = %v, want 6.5 from ratings block", md.CommunityRating)
	}
}

func TestParseNFOMalformed(t *testing.T) {
	p := writeNFO(t, "bad.nfo", `<movie><title>Oops</movie>`)
	if _, err := ParseNFO(p); err == nil {
		t.Error("malformed XML: want error, got nil")
	}
}

func TestParseNFOMissingFile(t *testing.T) {
	if _, err := ParseNFO(filepath.Join(t.TempDir(), "nope.nfo")); err == nil {
		t.Error("missing file: want error, got nil")
	}
}

func TestApplyToFillsOnlyEmpty(t *testing.T) {
	it := &model.Item{
		Name:           "Existing",
		Overview:       "Keep me",
		ProductionYear: 1999,
		ProviderIds:    map[string]string{"Tmdb": "keep"},
	}
	premiere := time.Date(2020, 1, 2, 0, 0, 0, 0, time.UTC)
	md := &Metadata{
		Name:            "New Name",
		Overview:        "New overview",
		Genres:          []string{"Action"},
		OfficialRating:  "R",
		CommunityRating: 5.5,
		ProductionYear:  2020,
		PremiereDate:    &premiere,
		ProviderIds:     map[string]string{"Tmdb": "new", "Imdb": "tt1"},
	}
	md.ApplyTo(it)
	if it.Name != "Existing" || it.Overview != "Keep me" || it.ProductionYear != 1999 {
		t.Errorf("ApplyTo overwrote existing fields: %+v", it)
	}
	if len(it.Genres) != 1 || it.OfficialRating != "R" || it.CommunityRating != 5.5 || it.PremiereDate == nil {
		t.Errorf("ApplyTo did not fill empty fields: %+v", it)
	}
	if it.ProviderIds["Tmdb"] != "keep" || it.ProviderIds["Imdb"] != "tt1" {
		t.Errorf("ProviderIds merge wrong: %v", it.ProviderIds)
	}
}
