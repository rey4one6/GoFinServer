package server

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"gofin/internal/catalog"
	"gofin/internal/model"
	"gofin/internal/techfacts"
)

// Phase 2cr (WO 052) — tech facts ride the item DTO: a
// movie carries its own file's facts, a series its first
// episode's, and an item with no provable facts carries
// no TechInfo at all. The probe is the techfacts seam
// (ProbeFunc), so no ffprobe runs here.

type techAnswer struct {
	TechInfo *model.TechInfo `json:"TechInfo"`
}

func techTestStore(t *testing.T) (*catalog.Store, string, string) {
	t.Helper()
	dir := t.TempDir()
	mk := func(name string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	movieFile := mk("movie.mkv")
	epFile := mk("ep.mkv")
	one := 1
	movie := &model.Item{
		ID: "movie", Name: "M", Type: model.KindMovie, MediaType: "Video",
		MediaSources: []model.MediaSource{{ID: "movie-src", Path: movieFile, Protocol: "File"}},
	}
	series := &model.Item{ID: "series", Name: "S", Type: model.KindSeries, IsFolder: true}
	season := &model.Item{ID: "season", Name: "Season 1", Type: model.KindSeason, ParentID: "series", IndexNumber: &one, IsFolder: true}
	ep := &model.Item{
		ID: "ep", Name: "E1", Type: model.KindEpisode, MediaType: "Video",
		ParentID: "season", SeriesID: "series", SeasonID: "season",
		ParentIndexNumber: &one, IndexNumber: &one,
		MediaSources: []model.MediaSource{{ID: "ep-src", Path: epFile, Protocol: "File"}},
	}
	bare := &model.Item{ID: "bare", Name: "B", Type: model.KindMovie, MediaType: "Video"}
	store := catalog.New("")
	if err := store.Replace(nil, []*model.Item{movie, series, season, ep, bare}); err != nil {
		t.Fatal(err)
	}
	return store, movieFile, epFile
}

func TestTechInfoOnItemDTO(t *testing.T) {
	store, movieFile, epFile := techTestStore(t)
	old := techfacts.ProbeFunc
	techfacts.ProbeFunc = func(path string) *model.TechInfo {
		switch path {
		case movieFile:
			return &model.TechInfo{VideoCodec: "HEVC", Resolution: "4K", AudioTier: "Atmos", Channels: "5.1"}
		case epFile:
			return &model.TechInfo{VideoCodec: "AVC", Resolution: "HD", AudioTier: "", Channels: "2.0"}
		}
		return nil
	}
	defer func() { techfacts.ProbeFunc = old }()

	srv := New(store, nil, "test")

	// The movie: its own file's facts.
	code, body := getItem(t, srv, "/Items/movie", "")
	if code != 200 {
		t.Fatalf("GET /Items/movie = %d", code)
	}
	var ma techAnswer
	if err := json.Unmarshal(body, &ma); err != nil {
		t.Fatal(err)
	}
	if ma.TechInfo == nil || ma.TechInfo.VideoCodec != "HEVC" || ma.TechInfo.AudioTier != "Atmos" || ma.TechInfo.Resolution != "4K" {
		t.Fatalf("movie TechInfo = %+v, want HEVC/4K/Atmos", ma.TechInfo)
	}

	// The series: its first episode's facts.
	code, body = getItem(t, srv, "/Items/series", "")
	if code != 200 {
		t.Fatalf("GET /Items/series = %d", code)
	}
	var sa techAnswer
	if err := json.Unmarshal(body, &sa); err != nil {
		t.Fatal(err)
	}
	if sa.TechInfo == nil || sa.TechInfo.VideoCodec != "AVC" || sa.TechInfo.Channels != "2.0" {
		t.Fatalf("series TechInfo = %+v, want the first episode's AVC/2.0", sa.TechInfo)
	}

	// The bare item: no file, no facts, no TechInfo key.
	code, body = getItem(t, srv, "/Items/bare", "")
	if code != 200 {
		t.Fatalf("GET /Items/bare = %d", code)
	}
	var ba techAnswer
	if err := json.Unmarshal(body, &ba); err != nil {
		t.Fatal(err)
	}
	if ba.TechInfo != nil {
		t.Fatalf("bare TechInfo = %+v, want nil", ba.TechInfo)
	}

	// The stored items are never mutated.
	if it, _ := store.Get("movie"); it.TechInfo != nil {
		t.Fatal("stored movie item carries TechInfo — DTO facts must live on copies")
	}
}
