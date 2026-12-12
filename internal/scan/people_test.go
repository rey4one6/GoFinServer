package scan

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"gofin/internal/catalog"
	"gofin/internal/model"
)

// TestScanPeopleResolution pins Phase 2bv's scan-time
// resolution, one actor per rule:
//
//   - an index hit rewrites a dead Jellyfin-era local
//     thumb to GoFin's own serve path — the index wins
//     on the person's NAME, even when the NFO path's
//     letter/name folders disagree with the tree's;
//   - an https thumb with no index hit rides verbatim;
//   - a local thumb with no index hit is dropped, so
//     the person renders as the initials tile;
//   - no thumb stays no thumb.
func TestScanPeopleResolution(t *testing.T) {
	// The harvested People tree: Jon Bernthal filed
	// under B, NOT the J the NFO path below claims —
	// the name is the key, the folders are not.
	peopleRoot := t.TempDir()
	photoDir := filepath.Join(peopleRoot, "B", "Jon Bernthal")
	if err := os.MkdirAll(photoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(photoDir, "folder.jpg"), []byte("berthal photo"), 0o644); err != nil {
		t.Fatal(err)
	}

	root := t.TempDir()
	dir := filepath.Join(root, "The Film (2024)")
	writeFile(t, filepath.Join(dir, "The Film (2024).mkv"))
	nfo := `<movie>
  <title>The Film</title>
  <actor>
    <name>Jon Bernthal</name>
    <role>The Punisher</role>
    <thumb>/var/lib/jellyfin/metadata/People/J/Jon Bernthal/folder.jpg</thumb>
  </actor>
  <actor>
    <name>Remote Actor</name>
    <role>Visitor</role>
    <thumb>https://example.test/remote.jpg</thumb>
  </actor>
  <actor>
    <name>Local Ghost</name>
    <role>Missing</role>
    <thumb>/var/lib/jellyfin/metadata/People/L/Local Ghost/folder.jpg</thumb>
  </actor>
  <actor>
    <name>No Thumb</name>
    <role>Extra</role>
  </actor>
</movie>`
	if err := os.WriteFile(filepath.Join(dir, "movie.nfo"), []byte(nfo), 0o644); err != nil {
		t.Fatal(err)
	}

	sc := NewScanner()
	sc.ProbeMedia = false
	sc.People = catalog.BuildPeopleIndex(peopleRoot)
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
		{Name: "Jon Bernthal", Role: "The Punisher", Type: "Actor", ImageURL: "/People/Jon%20Bernthal/Images/Primary"},
		{Name: "Remote Actor", Role: "Visitor", Type: "Actor", ImageURL: "https://example.test/remote.jpg"},
		{Name: "Local Ghost", Role: "Missing", Type: "Actor"},
		{Name: "No Thumb", Role: "Extra", Type: "Actor"},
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

// TestScanPeopleDownloadsRemoteThumb pins the
// new-title road (Phase 2bv amendment): an https thumb
// with no index hit is downloaded ONCE into the people
// cache — the tree's own shape — and the person
// rewrites to GoFin's serve path. The same actor on a
// second movie costs no second download: the cached
// photo joins the index, and the index hit resolves.
func TestScanPeopleDownloadsRemoteThumb(t *testing.T) {
	photo := []byte("\xff\xd8\xff\xe0fake-jpeg-bytes")
	var hits atomic.Int32
	imgSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "image/jpeg")
		_, _ = w.Write(photo)
	}))
	defer imgSrv.Close()

	cacheDir := t.TempDir()
	root := t.TempDir()
	for _, film := range []string{"Film One (2024)", "Film Two (2024)"} {
		dir := filepath.Join(root, film)
		writeFile(t, filepath.Join(dir, film+".mkv"))
		nfo := `<movie>
  <title>` + film + `</title>
  <actor>
    <name>New Face</name>
    <role>Lead</role>
    <thumb>` + imgSrv.URL + `/newface.jpg</thumb>
  </actor>
</movie>`
		if err := os.WriteFile(filepath.Join(dir, "movie.nfo"), []byte(nfo), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	sc := NewScanner()
	sc.ProbeMedia = false
	sc.People = catalog.BuildPeopleIndex(cacheDir) // empty: nothing harvested yet
	sc.PeopleCacheDir = cacheDir
	_, items, err := sc.ScanLibrary(LibraryDef{Name: "Movies", Type: model.CollectionMovies, Path: root})
	if err != nil {
		t.Fatal(err)
	}
	movies := 0
	for _, it := range items {
		if it.Type != model.KindMovie {
			continue
		}
		movies++
		if len(it.People) != 1 {
			t.Fatalf("%s People = %v, want the one actor", it.Name, it.People)
		}
		if got, want := it.People[0].ImageURL, "/People/New%20Face/Images/Primary"; got != want {
			t.Errorf("%s actor ImageURL = %q, want the serve path %q", it.Name, got, want)
		}
	}
	if movies != 2 {
		t.Fatalf("scanned %d movies, want 2", movies)
	}
	if got := hits.Load(); got != 1 {
		t.Errorf("image server hits = %d, want exactly 1 (one attempt per person per scan)", got)
	}
	cached, err := os.ReadFile(filepath.Join(cacheDir, "N", "New Face", "folder.jpg"))
	if err != nil {
		t.Fatalf("cached photo missing: %v", err)
	}
	if string(cached) != string(photo) {
		t.Errorf("cached photo = %q, want the served bytes %q", cached, photo)
	}
}

// TestScanPeopleDownloadFailureKeepsRemote pins the
// failure rule: a download that fails — a non-200, or
// a 200 that is not an image — never blanks a working
// remote. The URL rides verbatim, and nothing is
// cached.
func TestScanPeopleDownloadFailureKeepsRemote(t *testing.T) {
	imgSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/html.jpg" {
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte("<html>not a photo</html>"))
			return
		}
		http.NotFound(w, r)
	}))
	defer imgSrv.Close()

	cacheDir := t.TempDir()
	root := t.TempDir()
	dir := filepath.Join(root, "The Film (2024)")
	writeFile(t, filepath.Join(dir, "The Film (2024).mkv"))
	nfo := `<movie>
  <title>The Film</title>
  <actor>
    <name>Html Actor</name>
    <thumb>` + imgSrv.URL + `/html.jpg</thumb>
  </actor>
  <actor>
    <name>Gone Actor</name>
    <thumb>` + imgSrv.URL + `/gone.jpg</thumb>
  </actor>
</movie>`
	if err := os.WriteFile(filepath.Join(dir, "movie.nfo"), []byte(nfo), 0o644); err != nil {
		t.Fatal(err)
	}

	sc := NewScanner()
	sc.ProbeMedia = false
	sc.People = catalog.BuildPeopleIndex(cacheDir)
	sc.PeopleCacheDir = cacheDir
	_, items, err := sc.ScanLibrary(LibraryDef{Name: "Movies", Type: model.CollectionMovies, Path: root})
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range items {
		if it.Type != model.KindMovie {
			continue
		}
		if len(it.People) != 2 {
			t.Fatalf("People = %v, want both actors", it.People)
		}
		if got, want := it.People[0].ImageURL, imgSrv.URL+"/html.jpg"; got != want {
			t.Errorf("non-image download ImageURL = %q, want the remote verbatim %q", got, want)
		}
		if got, want := it.People[1].ImageURL, imgSrv.URL+"/gone.jpg"; got != want {
			t.Errorf("404 download ImageURL = %q, want the remote verbatim %q", got, want)
		}
	}
	for _, name := range []string{"Html Actor", "Gone Actor"} {
		dest := filepath.Join(cacheDir, string(name[0]), name, "folder.jpg")
		if _, err := os.Stat(dest); !os.IsNotExist(err) {
			t.Errorf("failed download cached a file at %s", dest)
		}
	}
}

// TestScanPeopleResolutionNoIndex pins the absent-tree
// behaviour: with no index at all, remote thumbs still
// ride and local thumbs still drop — nothing about the
// rest of the scan changes.
func TestScanPeopleResolutionNoIndex(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "The Film (2024)")
	writeFile(t, filepath.Join(dir, "The Film (2024).mkv"))
	nfo := `<movie>
  <title>The Film</title>
  <actor>
    <name>Remote Actor</name>
    <thumb>https://example.test/remote.jpg</thumb>
  </actor>
  <actor>
    <name>Local Ghost</name>
    <thumb>/var/lib/jellyfin/metadata/People/L/Local Ghost/folder.jpg</thumb>
  </actor>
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
	for _, it := range items {
		if it.Type != model.KindMovie {
			continue
		}
		if len(it.People) != 2 {
			t.Fatalf("scanned People = %v, want 2", it.People)
		}
		if got := it.People[0].ImageURL; got != "https://example.test/remote.jpg" {
			t.Errorf("remote thumb = %q, want it verbatim", got)
		}
		if got := it.People[1].ImageURL; got != "" {
			t.Errorf("local thumb with no index = %q, want empty (initials tile)", got)
		}
	}
}
