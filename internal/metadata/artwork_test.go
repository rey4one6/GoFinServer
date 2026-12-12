package metadata

import (
	"image"
	"image/jpeg"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gofin/internal/model"
)

// writeJPEG writes a real, decodable JPEG of exactly
// w x h pixels — the WO 041 conformance check decodes
// dimensions, so the fake byte strings the other
// refresh tests serve cannot stand in for existing art.
func writeJPEG(t *testing.T, path string, w, h int) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := jpeg.Encode(f, image.NewRGBA(image.Rect(0, 0, w, h)), nil); err != nil {
		t.Fatal(err)
	}
}

// artTransport serves the Test Movie details and both
// image sizes; the stored Tmdb id on the test items
// keeps searches out of the picture.
func artTransport() *fakeTransport {
	return &fakeTransport{respond: func(url string) (string, int) {
		switch {
		case strings.Contains(url, "/movie/222"):
			return movieDetailsJSON, 200
		case strings.Contains(url, "/t/p/w500/poster.jpg"):
			return "POSTERBYTES", 200
		case strings.Contains(url, "/t/p/w1280/backdrop.png"):
			return "BACKDROPBYTES", 200
		}
		return `{}`, 404
	}}
}

func artMovie() *model.Item {
	return &model.Item{
		ID: "movie-1", Name: "Test Movie", Type: model.KindMovie,
		ProductionYear: 2020,
		ProviderIds:    map[string]string{"Tmdb": "222"},
	}
}

// TestRefreshKeepsConformingPoster: a poster already
// at the house standard (2:3, 500 wide) is never
// re-pulled — and its conformance does not block the
// backdrop the item is missing.
func TestRefreshKeepsConformingPoster(t *testing.T) {
	dir := t.TempDir()
	poster := filepath.Join(dir, "poster.jpg")
	writeJPEG(t, poster, 500, 750)

	ft := artTransport()
	r := NewRefresher(testClient(ft), t.TempDir())
	it := artMovie()
	it.SetImages([]model.ImageRef{{Type: model.ImagePrimary, Index: 0, Path: poster}})

	if !r.RefreshItem(it, []*model.Item{it}) {
		t.Fatal("RefreshItem returned false, want change (overview + backdrop)")
	}
	if n := ft.count("/t/p/w500/poster.jpg"); n != 0 {
		t.Errorf("poster downloaded %d times, want 0 (conforming art is never re-pulled)", n)
	}
	if ref, _ := it.ImageByType(model.ImagePrimary, 0); ref.Path != poster {
		t.Errorf("Primary = %q, want the untouched local file %q", ref.Path, poster)
	}
	if n := ft.count("/t/p/w1280/backdrop.png"); n != 1 {
		t.Errorf("backdrop downloaded %d times, want 1 (a conforming poster blocks nothing)", n)
	}
	if r.ArtworkSkipped != 1 || r.ArtworkPulled != 1 {
		t.Errorf("ArtworkSkipped/ArtworkPulled = %d/%d, want 1/1", r.ArtworkSkipped, r.ArtworkPulled)
	}
}

// TestRefreshReplacesNearStandardPoster pins the
// WO 051 tightening: a 680×1000 poster (0.68 — the
// shows pipeline's shape, 2% off 2:3) passed the
// WO 041 tolerance and was kept forever; under the
// exact standard it is off-standard and re-pulls once
// at w500 (TMDB's exact-2:3 canvas).
func TestRefreshReplacesNearStandardPoster(t *testing.T) {
	dir := t.TempDir()
	poster := filepath.Join(dir, "poster.jpg")
	writeJPEG(t, poster, 680, 1000)

	ft := artTransport()
	cacheDir := t.TempDir()
	r := NewRefresher(testClient(ft), cacheDir)
	it := artMovie()
	it.SetImages([]model.ImageRef{{Type: model.ImagePrimary, Index: 0, Path: poster}})

	if !r.RefreshItem(it, []*model.Item{it}) {
		t.Fatal("RefreshItem returned false, want change")
	}
	if n := ft.count("/t/p/w500/poster.jpg"); n != 1 {
		t.Errorf("poster downloaded %d times, want 1 (0.68 art is off-standard under WO 051)", n)
	}
	ref, _ := it.ImageByType(model.ImagePrimary, 0)
	if ref.Path == poster || !strings.HasPrefix(ref.Path, cacheDir) {
		t.Errorf("Primary = %q, want the pulled cache copy under %q", ref.Path, cacheDir)
	}
	if r.ArtworkSkipped != 0 {
		t.Errorf("ArtworkSkipped = %d, want 0", r.ArtworkSkipped)
	}
}

// TestRefreshKeepsExactPosterAtPrintSize: exactness
// is judged within pixel rounding — a 1334×2000
// poster (a real library size, cross-product off by
// two) is exactly 2:3 for the gate's purposes and is
// never re-pulled.
func TestRefreshKeepsExactPosterAtPrintSize(t *testing.T) {
	dir := t.TempDir()
	poster := filepath.Join(dir, "poster.jpg")
	writeJPEG(t, poster, 1334, 2000)

	ft := artTransport()
	r := NewRefresher(testClient(ft), t.TempDir())
	it := artMovie()
	it.SetImages([]model.ImageRef{{Type: model.ImagePrimary, Index: 0, Path: poster}})

	if !r.RefreshItem(it, []*model.Item{it}) {
		t.Fatal("RefreshItem returned false, want change (backdrop)")
	}
	if n := ft.count("/t/p/w500/poster.jpg"); n != 0 {
		t.Errorf("poster downloaded %d times, want 0 (exact 2:3 within rounding is never re-pulled)", n)
	}
	if ref, _ := it.ImageByType(model.ImagePrimary, 0); ref.Path != poster {
		t.Errorf("Primary = %q, want the untouched local file %q", ref.Path, poster)
	}
}

// TestRefreshReplacesWrongAspectPoster: a square image
// in the poster slot is off-standard and is replaced
// by the TMDB pull.
func TestRefreshReplacesWrongAspectPoster(t *testing.T) {
	dir := t.TempDir()
	poster := filepath.Join(dir, "poster.jpg")
	writeJPEG(t, poster, 500, 500)

	ft := artTransport()
	cacheDir := t.TempDir()
	r := NewRefresher(testClient(ft), cacheDir)
	it := artMovie()
	it.SetImages([]model.ImageRef{{Type: model.ImagePrimary, Index: 0, Path: poster}})

	if !r.RefreshItem(it, []*model.Item{it}) {
		t.Fatal("RefreshItem returned false, want change")
	}
	if n := ft.count("/t/p/w500/poster.jpg"); n != 1 {
		t.Errorf("poster downloaded %d times, want 1 (wrong aspect is replaced)", n)
	}
	ref, _ := it.ImageByType(model.ImagePrimary, 0)
	if ref.Path == poster || !strings.HasPrefix(ref.Path, cacheDir) {
		t.Errorf("Primary = %q, want the pulled cache copy under %q", ref.Path, cacheDir)
	}
	if r.ArtworkSkipped != 0 {
		t.Errorf("ArtworkSkipped = %d, want 0", r.ArtworkSkipped)
	}
}

// TestRefreshReplacesUndersizedPoster: right aspect,
// below the served box — still wrong-sized, still
// replaced.
func TestRefreshReplacesUndersizedPoster(t *testing.T) {
	dir := t.TempDir()
	poster := filepath.Join(dir, "poster.jpg")
	writeJPEG(t, poster, 200, 300)

	ft := artTransport()
	r := NewRefresher(testClient(ft), t.TempDir())
	it := artMovie()
	it.SetImages([]model.ImageRef{{Type: model.ImagePrimary, Index: 0, Path: poster}})

	if !r.RefreshItem(it, []*model.Item{it}) {
		t.Fatal("RefreshItem returned false, want change")
	}
	if n := ft.count("/t/p/w500/poster.jpg"); n != 1 {
		t.Errorf("poster downloaded %d times, want 1 (below-box art is replaced)", n)
	}
	if ref, _ := it.ImageByType(model.ImagePrimary, 0); ref.Path == poster {
		t.Errorf("Primary still %q, want the pulled replacement", ref.Path)
	}
}

// TestRefreshReplacesMissingPosterFile: the catalog
// points at a file that is gone from disk — treated
// as missing and pulled.
func TestRefreshReplacesMissingPosterFile(t *testing.T) {
	gone := filepath.Join(t.TempDir(), "gone.jpg")

	ft := artTransport()
	r := NewRefresher(testClient(ft), t.TempDir())
	it := artMovie()
	it.SetImages([]model.ImageRef{{Type: model.ImagePrimary, Index: 0, Path: gone}})

	if !r.RefreshItem(it, []*model.Item{it}) {
		t.Fatal("RefreshItem returned false, want change")
	}
	if n := ft.count("/t/p/w500/poster.jpg"); n != 1 {
		t.Errorf("poster downloaded %d times, want 1 (a vanished file is pulled)", n)
	}
	if ref, _ := it.ImageByType(model.ImagePrimary, 0); ref.Path == gone {
		t.Errorf("Primary still %q, want the pulled replacement", ref.Path)
	}
}

// TestRefreshKeepsConformingBackdrop: the mirror
// image — a 16:9 backdrop at full served width is
// kept while the missing poster is pulled.
func TestRefreshKeepsConformingBackdrop(t *testing.T) {
	dir := t.TempDir()
	backdrop := filepath.Join(dir, "fanart.jpg")
	writeJPEG(t, backdrop, 1920, 1080)

	ft := artTransport()
	r := NewRefresher(testClient(ft), t.TempDir())
	it := artMovie()
	it.SetImages([]model.ImageRef{{Type: model.ImageBackdrop, Index: 0, Path: backdrop}})

	if !r.RefreshItem(it, []*model.Item{it}) {
		t.Fatal("RefreshItem returned false, want change (poster)")
	}
	if n := ft.count("/t/p/w1280/backdrop.png"); n != 0 {
		t.Errorf("backdrop downloaded %d times, want 0 (conforming art is never re-pulled)", n)
	}
	if ref, _ := it.ImageByType(model.ImageBackdrop, 0); ref.Path != backdrop {
		t.Errorf("Backdrop = %q, want the untouched local file %q", ref.Path, backdrop)
	}
	if n := ft.count("/t/p/w500/poster.jpg"); n != 1 {
		t.Errorf("poster downloaded %d times, want 1 (a conforming backdrop blocks nothing)", n)
	}
	if r.ArtworkSkipped != 1 || r.ArtworkPulled != 1 {
		t.Errorf("ArtworkSkipped/ArtworkPulled = %d/%d, want 1/1", r.ArtworkSkipped, r.ArtworkPulled)
	}
}

// TestRefreshKeepsConformingStill: an episode still
// already at the still standard (16:9, the w500 pull
// width) is not re-pulled when the episode refreshes.
func TestRefreshKeepsConformingStill(t *testing.T) {
	dir := t.TempDir()
	still := filepath.Join(dir, "still.jpg")
	writeJPEG(t, still, 500, 281)

	ft := tvTransport()
	r := NewRefresher(testClient(ft), t.TempDir())
	series := &model.Item{
		ID: "series-1", Name: "Test Show", Type: model.KindSeries,
		Overview:    "Show overview.",
		ProviderIds: map[string]string{"Tmdb": "999"},
	}
	episode := &model.Item{
		ID: "ep-1", Type: model.KindEpisode, SeriesID: "series-1",
		IndexNumber: model.IntPtr(3), ParentIndexNumber: model.IntPtr(1),
	}
	episode.SetImages([]model.ImageRef{
		{Type: model.ImagePrimary, Index: 0, Path: still},
		{Type: model.ImageThumb, Index: 0, Path: still},
	})
	items := []*model.Item{series, episode}

	if !r.RefreshItem(episode, items) {
		t.Fatal("RefreshItem returned false, want change (episode fields)")
	}
	if n := ft.count("/t/p/w500/still.jpg"); n != 0 {
		t.Errorf("still downloaded %d times, want 0 (conforming still is kept)", n)
	}
	if ref, _ := episode.ImageByType(model.ImagePrimary, 0); ref.Path != still {
		t.Errorf("episode Primary = %q, want the untouched still %q", ref.Path, still)
	}
	if r.ArtworkSkipped != 1 {
		t.Errorf("ArtworkSkipped = %d, want 1", r.ArtworkSkipped)
	}
}
