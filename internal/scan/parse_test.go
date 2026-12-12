package scan

import "testing"

func TestParseEpisodeSE(t *testing.T) {
	cases := []struct {
		file            string
		series          string
		season, episode int
		end             int
	}{
		{"The Show S01E02.mkv", "The Show", 1, 2, -1},
		{"The.Show.S02E10.1080p.WEB-DL.x264.mkv", "The Show", 2, 10, -1},
		{"Show S01E02-E03.mkv", "Show", 1, 2, 3},
		{"Show S01E02E03.mkv", "Show", 1, 2, 3},
		{"Dark.S03E07.German.2160p.WEB.H265.mkv", "Dark", 3, 7, -1},
	}
	for _, c := range cases {
		got := ParseEpisode(c.file)
		if !got.IsEpisode {
			t.Errorf("%s: not parsed as episode", c.file)
			continue
		}
		if got.SeriesName != c.series || got.SeasonNumber != c.season || got.EpisodeNumber != c.episode || got.EpisodeEnd != c.end {
			t.Errorf("%s: got {%q S%d E%d end %d}, want {%q S%d E%d end %d}",
				c.file, got.SeriesName, got.SeasonNumber, got.EpisodeNumber, got.EpisodeEnd,
				c.series, c.season, c.episode, c.end)
		}
	}
}

func TestParseEpisodeXStyle(t *testing.T) {
	got := ParseEpisode("My Show 1x05.mkv")
	if !got.IsEpisode || got.SeasonNumber != 1 || got.EpisodeNumber != 5 {
		t.Errorf("1x05: got %+v", got)
	}
	// A resolution must not parse as an episode.
	got = ParseEpisode("Some Movie 1920x1080.mkv")
	if got.IsEpisode {
		t.Errorf("1920x1080 wrongly parsed as episode: %+v", got)
	}
}

func TestParseEpisodeVerboseAndBare(t *testing.T) {
	got := ParseEpisode("Show Season 3 Episode 9.mkv")
	if !got.IsEpisode || got.SeasonNumber != 3 || got.EpisodeNumber != 9 {
		t.Errorf("verbose: got %+v", got)
	}
	got = ParseEpisode("Anime Show EP12.mkv")
	if !got.IsEpisode || got.EpisodeNumber != 12 || got.SeasonNumber != -1 {
		t.Errorf("bare EP: got %+v", got)
	}
}

func TestCleanDateTime(t *testing.T) {
	name, year := CleanDateTime("The Movie (2019)")
	if name != "The Movie" || year != 2019 {
		t.Errorf("got %q %d", name, year)
	}
	name, year = CleanDateTime("Movie.2021.1080p.BluRay")
	if year != 2021 || name != "Movie" {
		t.Errorf("got %q %d", name, year)
	}
	_, year = CleanDateTime("No Year Here")
	if year != 0 {
		t.Errorf("phantom year %d", year)
	}
}

func TestParseMovieTitle(t *testing.T) {
	title, year := ParseMovieTitle("The.Big.Movie.2020.1080p.BluRay.x264-GROUP")
	if title != "The Big Movie" || year != 2020 {
		t.Errorf("got %q %d", title, year)
	}
	title, year = ParseMovieTitle("Plain Title (1999)")
	if title != "Plain Title" || year != 1999 {
		t.Errorf("got %q %d", title, year)
	}
}

func TestParseSeasonFolder(t *testing.T) {
	cases := map[string]int{
		"Season 2": 2, "Season 12": 12, "S03": 3, "Specials": 0,
		"Season 02": 2, "Extras": 0, "Random Folder": -1, "The Show": -1,
	}
	for name, want := range cases {
		if got := ParseSeasonFolder(name); got != want {
			t.Errorf("ParseSeasonFolder(%q) = %d, want %d", name, got, want)
		}
	}
}

func TestIsExtraAndVideo(t *testing.T) {
	if !IsExtra("Movie-trailer.mkv") {
		t.Error("trailer not detected")
	}
	if !IsExtra("Movie.sample.mkv") {
		t.Error("sample not detected")
	}
	if IsExtra("Movie.mkv") {
		t.Error("plain movie flagged as extra")
	}
	if !IsVideoFile("a/b.MKV") || IsVideoFile("a/b.txt") || IsVideoFile("a/b.srt") {
		t.Error("extension check wrong")
	}
}
