package metadata

import (
	"os"
	"path/filepath"
	"testing"

	"gofin/internal/model"
)

func touch(t *testing.T, dir, name string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte("fake image bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func byType(images []model.ImageRef, typ string) []model.ImageRef {
	var out []model.ImageRef
	for _, img := range images {
		if img.Type == typ {
			out = append(out, img)
		}
	}
	return out
}

func TestMovieImages(t *testing.T) {
	dir := t.TempDir()
	touch(t, dir, "poster.jpg")
	touch(t, dir, "fanart.jpg")
	touch(t, dir, "fanart-1.jpg")
	touch(t, dir, "logo.png")
	images := MovieImages(dir, "The Big Movie (2020)")
	primary := byType(images, model.ImagePrimary)
	if len(primary) != 1 || filepath.Base(primary[0].Path) != "poster.jpg" {
		t.Fatalf("Primary = %v", primary)
	}
	backdrops := byType(images, model.ImageBackdrop)
	if len(backdrops) != 2 || backdrops[0].Index != 0 || backdrops[1].Index != 1 {
		t.Fatalf("Backdrops = %v, want 2 indexed 0,1", backdrops)
	}
	logo := byType(images, model.ImageLogo)
	if len(logo) != 1 || filepath.Base(logo[0].Path) != "logo.png" {
		t.Fatalf("Logo = %v", logo)
	}
	for _, img := range images {
		if img.Tag == "" {
			t.Errorf("image %s has empty tag", img.Path)
		}
	}
}

func TestMovieImagesBasePosterFallback(t *testing.T) {
	dir := t.TempDir()
	touch(t, dir, "Film-poster.png")
	images := MovieImages(dir, "Film")
	primary := byType(images, model.ImagePrimary)
	if len(primary) != 1 || filepath.Base(primary[0].Path) != "Film-poster.png" {
		t.Fatalf("Primary = %v, want Film-poster.png", primary)
	}
}

func TestSeriesImages(t *testing.T) {
	dir := t.TempDir()
	touch(t, dir, "folder.jpg")
	touch(t, dir, "backdrop.jpg")
	images := SeriesImages(dir)
	if p := byType(images, model.ImagePrimary); len(p) != 1 || filepath.Base(p[0].Path) != "folder.jpg" {
		t.Fatalf("Primary = %v", p)
	}
	if b := byType(images, model.ImageBackdrop); len(b) != 1 {
		t.Fatalf("Backdrops = %v", b)
	}
}

func TestSeasonImages(t *testing.T) {
	seriesDir := t.TempDir()
	touch(t, seriesDir, "season01-poster.jpg")
	touch(t, seriesDir, "season-specials-poster.jpg")
	s1 := SeasonImages(seriesDir, 1, "")
	if len(s1) != 1 || filepath.Base(s1[0].Path) != "season01-poster.jpg" {
		t.Fatalf("season 1 = %v", s1)
	}
	s0 := SeasonImages(seriesDir, 0, "")
	if len(s0) != 1 || filepath.Base(s0[0].Path) != "season-specials-poster.jpg" {
		t.Fatalf("season 0 = %v, want season-specials-poster.jpg", s0)
	}
	if s2 := SeasonImages(seriesDir, 2, ""); len(s2) != 0 {
		t.Fatalf("season 2 = %v, want none", s2)
	}
	// Season-folder fallback.
	seasonDir := t.TempDir()
	touch(t, seasonDir, "poster.jpg")
	s3 := SeasonImages(seriesDir, 3, seasonDir)
	if len(s3) != 1 || filepath.Base(s3[0].Path) != "poster.jpg" {
		t.Fatalf("season 3 (folder fallback) = %v", s3)
	}
}

func TestEpisodeImages(t *testing.T) {
	dir := t.TempDir()
	video := filepath.Join(dir, "Show S01E01.mkv")
	touch(t, dir, "Show S01E01.jpg")
	touch(t, dir, "Show S01E01-thumb.jpg")
	images := EpisodeImages(video)
	if p := byType(images, model.ImagePrimary); len(p) != 1 {
		t.Fatalf("Primary = %v", p)
	}
	if th := byType(images, model.ImageThumb); len(th) != 1 || filepath.Base(th[0].Path) != "Show S01E01-thumb.jpg" {
		t.Fatalf("Thumb = %v", th)
	}
}

// Regression (Phase 2h Fault 2): on real libraries the -thumb file
// is usually the ONLY episode still. It must register as Primary as
// well as Thumb — registering it as Thumb alone left every episode
// Primary request at 404 while ImageTags looked populated.
func TestEpisodeImagesThumbOnlyIsAlsoPrimary(t *testing.T) {
	dir := t.TempDir()
	video := filepath.Join(dir, "Show S01E01.mkv")
	touch(t, dir, "Show S01E01-thumb.jpg")
	images := EpisodeImages(video)
	p := byType(images, model.ImagePrimary)
	if len(p) != 1 || filepath.Base(p[0].Path) != "Show S01E01-thumb.jpg" {
		t.Fatalf("Primary = %v, want the -thumb file promoted to Primary", p)
	}
	th := byType(images, model.ImageThumb)
	if len(th) != 1 || filepath.Base(th[0].Path) != "Show S01E01-thumb.jpg" {
		t.Fatalf("Thumb = %v, want the -thumb file", th)
	}
	if p[0].Tag == "" || p[0].Tag != th[0].Tag {
		t.Errorf("Primary/Thumb tags = %q/%q, want the same non-empty tag (same file)", p[0].Tag, th[0].Tag)
	}
}

// A same-basename still still wins Primary outright: the thumb is
// NOT promoted over it.
func TestEpisodeImagesSameBasenameWinsPrimary(t *testing.T) {
	dir := t.TempDir()
	video := filepath.Join(dir, "Show S01E01.mkv")
	touch(t, dir, "Show S01E01.jpg")
	touch(t, dir, "Show S01E01-thumb.jpg")
	images := EpisodeImages(video)
	p := byType(images, model.ImagePrimary)
	if len(p) != 1 || filepath.Base(p[0].Path) != "Show S01E01.jpg" {
		t.Fatalf("Primary = %v, want Show S01E01.jpg", p)
	}
	if th := byType(images, model.ImageThumb); len(th) != 1 {
		t.Fatalf("Thumb = %v", th)
	}
}

func TestNFOFinders(t *testing.T) {
	dir := t.TempDir()
	if MovieNFO(dir, "Film") != "" {
		t.Error("MovieNFO should be empty when no NFO exists")
	}
	touch(t, dir, "movie.nfo")
	if got := MovieNFO(dir, "Film"); filepath.Base(got) != "movie.nfo" {
		t.Errorf("MovieNFO = %q, want movie.nfo fallback", got)
	}
	touch(t, dir, "Film.nfo")
	if got := MovieNFO(dir, "Film"); filepath.Base(got) != "Film.nfo" {
		t.Errorf("MovieNFO = %q, want Film.nfo preferred", got)
	}
	if SeriesNFO(dir) != "" {
		t.Error("SeriesNFO should be empty without tvshow.nfo")
	}
	touch(t, dir, "tvshow.nfo")
	if got := SeriesNFO(dir); filepath.Base(got) != "tvshow.nfo" {
		t.Errorf("SeriesNFO = %q", got)
	}
	video := filepath.Join(dir, "Ep.mkv")
	if got := EpisodeNFO(video); filepath.Base(got) != "movie.nfo" && got != "" {
		t.Errorf("EpisodeNFO unexpected = %q", got)
	}
	touch(t, dir, "Ep.nfo")
	if got := EpisodeNFO(video); filepath.Base(got) != "Ep.nfo" {
		t.Errorf("EpisodeNFO = %q, want Ep.nfo", got)
	}
}
