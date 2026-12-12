package scan

import (
	"os"
	"path/filepath"
	"testing"

	"gofin/internal/model"
)

func writeFile(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("fake video bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestScanMoviesLibrary(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "The Big Movie (2020)", "The Big Movie (2020).mkv"))
	writeFile(t, filepath.Join(root, "Loose Film 2021.1080p.WEB-DL.mkv"))
	writeFile(t, filepath.Join(root, "Loose Film 2021-trailer.mkv")) // extra: excluded
	writeFile(t, filepath.Join(root, "notes.txt"))                   // not a video

	sc := NewScanner()
	sc.ProbeMedia = false
	lib, items, err := sc.ScanLibrary(LibraryDef{Name: "Movies", Type: model.CollectionMovies, Path: root})
	if err != nil {
		t.Fatal(err)
	}
	if lib.Type != model.KindCollectionFolder {
		t.Fatalf("library type = %s", lib.Type)
	}
	movies := 0
	byName := map[string]*model.Item{}
	for _, it := range items {
		if it.Type == model.KindMovie {
			movies++
			byName[it.Name] = it
		}
	}
	if movies != 2 {
		t.Fatalf("expected 2 movies, got %d (%v)", movies, items)
	}
	// Folder rule: the single file in a folder takes the folder's name.
	if m := byName["The Big Movie"]; m == nil || m.ProductionYear != 2020 {
		t.Errorf("folder movie wrong: %+v", byName["The Big Movie"])
	}
	if m := byName["Loose Film"]; m == nil || m.ProductionYear != 2021 {
		t.Errorf("loose movie wrong: %+v", byName["Loose Film"])
	}
	// Deterministic IDs: a rescan produces the same IDs.
	_, items2, err := sc.ScanLibrary(LibraryDef{Name: "Movies", Type: model.CollectionMovies, Path: root})
	if err != nil {
		t.Fatal(err)
	}
	ids := map[string]bool{}
	for _, it := range items {
		ids[it.ID] = true
	}
	for _, it := range items2 {
		if !ids[it.ID] {
			t.Errorf("rescan produced a different ID for %s", it.Name)
		}
	}
}

func TestScanMovieLocalMetadata(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "The Big Movie (2020)")
	writeFile(t, filepath.Join(dir, "The Big Movie (2020).mkv"))
	if err := os.WriteFile(filepath.Join(dir, "poster.jpg"), []byte("fake poster"), 0o644); err != nil {
		t.Fatal(err)
	}
	nfo := `<movie>
  <title>The Big Movie</title>
  <plot>An epic overview from the NFO.</plot>
  <genre>Action</genre>
  <genre>Drama</genre>
  <mpaa>PG-13</mpaa>
</movie>`
	if err := os.WriteFile(filepath.Join(dir, "movie.nfo"), []byte(nfo), 0o644); err != nil {
		t.Fatal(err)
	}

	sc := NewScanner()
	sc.ProbeMedia = false
	_, items, err := sc.ScanLibrary(LibraryDef{Name: "Movies", Type: model.CollectionMovies, Path: root})
	if err != nil {
		t.Fatal(err)
	}
	var movie *model.Item
	for _, it := range items {
		if it.Type == model.KindMovie {
			movie = it
		}
	}
	if movie == nil {
		t.Fatal("no movie scanned")
	}
	if movie.Overview != "An epic overview from the NFO." {
		t.Errorf("Overview = %q, want NFO plot", movie.Overview)
	}
	if len(movie.Genres) != 2 || movie.Genres[0] != "Action" || movie.Genres[1] != "Drama" {
		t.Errorf("Genres = %v, want [Action Drama]", movie.Genres)
	}
	if movie.OfficialRating != "PG-13" {
		t.Errorf("OfficialRating = %q, want PG-13", movie.OfficialRating)
	}
	if !movie.HasImage(model.ImagePrimary) {
		t.Errorf("movie should have a Primary image: %+v", movie.Images)
	}
	if movie.ImageTags[model.ImagePrimary] == "" {
		t.Errorf("ImageTags[Primary] empty: %v", movie.ImageTags)
	}
	// The scanned name/year from the folder must not be overwritten by NFO.
	if movie.Name != "The Big Movie" || movie.ProductionYear != 2020 {
		t.Errorf("Name/Year = %q/%d, want folder-derived values kept", movie.Name, movie.ProductionYear)
	}
}

// Phase 2al: a movie whose NFO carries people comes out of
// the scan with them on the item — the whole local road
// (file -> parser -> ApplyTo -> item) in one walk, in the
// NFO's own order, the actor's thumb riding as the image.
func TestScanMovieNFOPeople(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "The Cast Movie (2021)")
	writeFile(t, filepath.Join(dir, "The Cast Movie (2021).mkv"))
	nfo := `<movie>
  <title>The Cast Movie</title>
  <plot>An epic overview from the NFO.</plot>
  <actor>
    <name>First Actor</name>
    <role>Hero</role>
    <thumb>https://example.test/first.jpg</thumb>
  </actor>
  <actor>
    <name>Second Actor</name>
    <role>Villain</role>
  </actor>
  <director>Dee Director</director>
</movie>`
	if err := os.WriteFile(filepath.Join(dir, "movie.nfo"), []byte(nfo), 0o644); err != nil {
		t.Fatal(err)
	}

	sc := NewScanner()
	sc.ProbeMedia = false
	_, items, err := sc.ScanLibrary(LibraryDef{Name: "Movies", Type: model.CollectionMovies, Path: root})
	if err != nil {
		t.Fatal(err)
	}
	var movie *model.Item
	for _, it := range items {
		if it.Type == model.KindMovie {
			movie = it
		}
	}
	if movie == nil {
		t.Fatal("no movie scanned")
	}
	want := []model.Person{
		{Name: "First Actor", Role: "Hero", Type: "Actor", ImageURL: "https://example.test/first.jpg"},
		{Name: "Second Actor", Role: "Villain", Type: "Actor"},
		{Name: "Dee Director", Type: "Director"},
	}
	if len(movie.People) != len(want) {
		t.Fatalf("scanned People = %v, want %v", movie.People, want)
	}
	for i, w := range want {
		if movie.People[i] != w {
			t.Errorf("People[%d] = %+v, want %+v", i, movie.People[i], w)
		}
	}
}

// Regression (Phase 2h Fault 2): an episode whose only still is a
// "-thumb.jpg" beside the video must come out of the scan with a
// Primary image (the still), so the image endpoint can serve it.
// An episode with no artwork at all must carry no images.
func TestScanShowsEpisodeThumbOnly(t *testing.T) {
	root := t.TempDir()
	epDir := filepath.Join(root, "The Show", "Season 1")
	writeFile(t, filepath.Join(epDir, "The Show S01E01.mkv"))
	writeFile(t, filepath.Join(epDir, "The Show S01E02.mkv")) // no artwork
	thumbBytes := []byte("fake episode still")
	if err := os.WriteFile(filepath.Join(epDir, "The Show S01E01-thumb.jpg"), thumbBytes, 0o644); err != nil {
		t.Fatal(err)
	}

	sc := NewScanner()
	sc.ProbeMedia = false
	_, items, err := sc.ScanLibrary(LibraryDef{Name: "Shows", Type: model.CollectionTVShows, Path: root})
	if err != nil {
		t.Fatal(err)
	}
	var withArt, withoutArt *model.Item
	for _, it := range items {
		if it.Type != model.KindEpisode {
			continue
		}
		switch it.Name {
		case "The Show S01E01":
			withArt = it
		case "The Show S01E02":
			withoutArt = it
		}
	}
	if withArt == nil || withoutArt == nil {
		t.Fatalf("episodes not scanned: %v", items)
	}
	if !withArt.HasImage(model.ImagePrimary) {
		t.Fatalf("thumb-only episode has no Primary image: %+v", withArt.Images)
	}
	ref, ok := withArt.ImageByType(model.ImagePrimary, 0)
	if !ok || filepath.Base(ref.Path) != "The Show S01E01-thumb.jpg" {
		t.Errorf("Primary ref = %+v (ok=%v), want the -thumb file", ref, ok)
	}
	if withArt.ImageTags[model.ImagePrimary] == "" {
		t.Errorf("ImageTags[Primary] empty: %v", withArt.ImageTags)
	}
	if !withArt.HasImage(model.ImageThumb) {
		t.Errorf("thumb-only episode lost its Thumb image: %+v", withArt.Images)
	}
	if len(withoutArt.Images) != 0 {
		t.Errorf("artwork-less episode should have no images, got %+v", withoutArt.Images)
	}
}

func TestScanShowsLibrary(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "The Show", "Season 1", "The Show S01E01.mkv"))
	writeFile(t, filepath.Join(root, "The Show", "Season 1", "The Show S01E02-E03.mkv"))
	writeFile(t, filepath.Join(root, "The Show", "Season 2", "The Show S02E01.mkv"))
	writeFile(t, filepath.Join(root, "Other Show", "Other Show 1x01.mkv"))

	sc := NewScanner()
	sc.ProbeMedia = false
	_, items, err := sc.ScanLibrary(LibraryDef{Name: "Shows", Type: model.CollectionTVShows, Path: root})
	if err != nil {
		t.Fatal(err)
	}
	var series, seasons, episodes int
	var multi *model.Item
	for _, it := range items {
		switch it.Type {
		case model.KindSeries:
			series++
		case model.KindSeason:
			seasons++
		case model.KindEpisode:
			episodes++
			if it.IndexNumberEnd != nil {
				multi = it
			}
		}
	}
	if series != 2 || seasons != 3 || episodes != 4 {
		t.Fatalf("series=%d seasons=%d episodes=%d, want 2/3/4", series, seasons, episodes)
	}
	if multi == nil || *multi.IndexNumber != 2 || *multi.IndexNumberEnd != 3 {
		t.Errorf("multi-episode file not linked right: %+v", multi)
	}
	if multi != nil && (multi.SeriesName != "The Show" || *multi.ParentIndexNumber != 1) {
		t.Errorf("episode denormalised fields wrong: %+v", multi)
	}
}
