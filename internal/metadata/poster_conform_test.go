package metadata

import (
	"bytes"
	"image"
	"image/jpeg"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gofin/internal/model"
)

// Phase 2cp, round 3b: the pull conform's discriminating
// pin. The shipped suite served undecodable byte strings
// ("POSTERBYTES") for every pull, so conformPulledPoster
// — which opens the pulled file and decodes it — no-oped
// in every test that exercised the pull path, and the
// round-3 claim of a shipped pin was hollow: disabling
// the conform changed no test outcome. These tests serve
// REAL JPEG bytes through the fake transport, so the
// conform really runs on the pulled file — and removing
// its call in ensureImage fails the first test below.

// bandedJPEGBytes renders a real JPEG of exactly w×h
// whose rows fall in 15-row horizontal bands, band b a
// flat gray of 20+b*4. Gray bands survive JPEG encoding
// (no chroma to subsample away) and make the source's
// rows identifiable in the conformed output: a crop
// would drop or shift bands, a reorder would break the
// rising sequence, and the pad is visible above and
// below the centred image.
func bandedJPEGBytes(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		v := uint8(20 + (y/15)*4)
		for x := 0; x < w; x++ {
			i := img.PixOffset(x, y)
			img.Pix[i+0] = v
			img.Pix[i+1] = v
			img.Pix[i+2] = v
			img.Pix[i+3] = 0xff
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 95}); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// posterConformTransport serves the Test Movie details
// with the given real bytes as the w500 poster pull.
func posterConformTransport(poster []byte) *fakeTransport {
	return &fakeTransport{respond: func(url string) (string, int) {
		switch {
		case strings.Contains(url, "/movie/222"):
			return movieDetailsJSON, 200
		case strings.Contains(url, "/t/p/w500/poster.jpg"):
			return string(poster), 200
		case strings.Contains(url, "/t/p/w1280/backdrop.png"):
			return "BACKDROPBYTES", 200
		}
		return `{}`, 404
	}}
}

func decodeImageFile(t *testing.T, path string) image.Image {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	img, _, err := image.Decode(f)
	if err != nil {
		t.Fatalf("decode %q: %v", path, err)
	}
	return img
}

// assertConformedPoster checks the pulled 500×735
// banded poster after the pull conform: exactly
// 500×750, the pad tone above and below, and every one
// of the source's 49 bands present, in order, at its
// centred position — the whole image, nothing cropped.
func assertConformedPoster(t *testing.T, path string) {
	t.Helper()
	img := decodeImageFile(t, path)
	if b := img.Bounds(); b.Dx() != 500 || b.Dy() != 750 {
		t.Fatalf("conformed poster = %dx%d, want exactly 500x750", b.Dx(), b.Dy())
	}
	// The 500×735 source centres at y=7: rows 0–6 and
	// 742–749 are pad (#04182B, within JPEG tolerance).
	// Sampled clear of the image boundary rows — the
	// DCT block that straddles the edge bleeds a few
	// units into the pad row right beside it.
	for _, y := range []int{0, 1, 3, 743, 746, 749} {
		for _, x := range []int{8, 250, 490} {
			r, g, bl, _ := img.At(x, y).RGBA()
			if d := int(r>>8) - 0x04; d < -10 || d > 10 {
				t.Errorf("pad pixel (%d,%d) R = %d, want ~0x04", x, y, r>>8)
			}
			if d := int(g>>8) - 0x18; d < -10 || d > 10 {
				t.Errorf("pad pixel (%d,%d) G = %d, want ~0x18", x, y, g>>8)
			}
			if d := int(bl>>8) - 0x2B; d < -10 || d > 10 {
				t.Errorf("pad pixel (%d,%d) B = %d, want ~0x2B", x, y, bl>>8)
			}
		}
	}
	// Every band present and in order at its centred
	// row, edges included: band 0's first row lands at
	// y=7, band 48's last at y=741 — a crop at either
	// end moves or loses them.
	prev := -1
	for band := 0; band < 49; band++ {
		y := 7 + band*15 + 7
		r, g, bl, _ := img.At(250, y).RGBA()
		v := int(r >> 8)
		if want := 20 + band*4; v < want-12 || v > want+12 {
			t.Errorf("band %d at y=%d: gray = %d, want ~%d", band, y, v, want)
		}
		if int(g>>8) < v-12 || int(g>>8) > v+12 || int(bl>>8) < v-12 || int(bl>>8) > v+12 {
			t.Errorf("band %d at y=%d: channels %d/%d/%d, want flat gray", band, y, v, g>>8, bl>>8)
		}
		if v <= prev {
			t.Errorf("band %d gray = %d, want rising past %d (bands out of order)", band, v, prev)
		}
		prev = v
	}
	if r, _, _, _ := img.At(250, 7).RGBA(); int(r>>8) > 20+12 {
		t.Errorf("first image row gray = %d, want band 0 (~20) — the top of the source is gone", r>>8)
	}
	if r, _, _, _ := img.At(250, 741).RGBA(); int(r>>8) < 20+48*4-12 {
		t.Errorf("last image row gray = %d, want band 48 (~%d) — the bottom of the source is gone", r>>8, 20+48*4)
	}
}

// pullOffRatioMoviePoster drives the fleet scenario:
// a complete movie carrying a 680×1000 poster, whose
// w500 pull serves a real 500×735 JPEG (TMDB's own
// off-ratio shape — the Kipper case from the 2co
// landing). It returns the refresher, transport, and
// item after the pass.
func pullOffRatioMoviePoster(t *testing.T) (*Refresher, *fakeTransport, *model.Item) {
	t.Helper()
	served := bandedJPEGBytes(t, 500, 735)
	ft := posterConformTransport(served)
	cacheDir := t.TempDir()
	r := NewRefresher(testClient(ft), cacheDir)
	it, _ := completeMovie(t, 680, 1000)

	if got := r.RefreshAll([]*model.Item{it}); got != 1 {
		t.Fatalf("RefreshAll changed = %d, want 1 (the poster re-pull)", got)
	}
	if n := ft.count("/t/p/w500/poster.jpg"); n != 1 {
		t.Fatalf("poster downloaded %d times, want 1", n)
	}
	return r, ft, it
}

// TestPulledPosterConformsOntoStandardCanvas: the
// pulled 500×735 poster lands attached at exactly
// 500×750 — whole image preserved, padded, never
// cropped. (The discriminating test: with the
// conformPulledPoster call disabled in ensureImage,
// the attached file stays 500×735 and this fails.)
func TestPulledPosterConformsOntoStandardCanvas(t *testing.T) {
	_, _, it := pullOffRatioMoviePoster(t)
	ref, ok := it.ImageByType(model.ImagePrimary, 0)
	if !ok {
		t.Fatal("no Primary attached after the pull")
	}
	assertConformedPoster(t, ref.Path)
}

// TestPulledSmallPosterFillsTheCanvas pins Phase 2cq
// (WO 051 round 4) on the pull road: a pulled poster
// smaller than the canvas — 400×600, exact 2:3 but
// under the 500px floor, so the pull conform fires —
// lands FULL-FIT at 500×750, upscaled until the sides
// bind, with no pad rows at either edge. Before 2cq
// it sat centred at native 400×600 inside the canvas.
// The banded source makes the fill provable: band 0
// touches the top edge, band 39 the bottom.
func TestPulledSmallPosterFillsTheCanvas(t *testing.T) {
	served := bandedJPEGBytes(t, 400, 600)
	ft := posterConformTransport(served)
	r := NewRefresher(testClient(ft), t.TempDir())
	it, _ := completeMovie(t, 680, 1000)

	if got := r.RefreshAll([]*model.Item{it}); got != 1 {
		t.Fatalf("RefreshAll changed = %d, want 1 (the poster re-pull)", got)
	}
	ref, ok := it.ImageByType(model.ImagePrimary, 0)
	if !ok {
		t.Fatal("no Primary attached after the pull")
	}
	img := decodeImageFile(t, ref.Path)
	if b := img.Bounds(); b.Dx() != 500 || b.Dy() != 750 {
		t.Fatalf("filled poster = %dx%d, want exactly 500x750", b.Dx(), b.Dy())
	}
	grayAt := func(x, y int) (int, int) {
		r, _, bl, _ := img.At(x, y).RGBA()
		return int(r >> 8), int(bl >> 8)
	}
	// Top edge: band 0's flat gray (~20), not the pad
	// tone (R 0x04, B 0x2B — the blue channel separates
	// them: gray sits ~20, the pad ~43).
	if r, b := grayAt(250, 2); r < 8 || r > 32 || b > 35 {
		t.Errorf("top edge pixel R,B = %d,%d, want band 0 gray (~20,~20) — pad or crop at the top", r, b)
	}
	// Bottom edge: band 39 (~176).
	if r, _ := grayAt(250, 747); r < 164 || r > 188 {
		t.Errorf("bottom edge gray = %d, want band 39 (~176) — the fill stops short of the bottom", r)
	}
	// Middle: band 20 (~100) at its scaled centre.
	if r, _ := grayAt(250, 380); r < 88 || r > 112 {
		t.Errorf("centre gray = %d, want band 20 (~100)", r)
	}
	// The filled file IS the standard: admission ends.
	if got := r.RefreshAll([]*model.Item{it}); got != 0 {
		t.Errorf("second RefreshAll changed = %d, want 0", got)
	}
	if n := ft.count("/t/p/w500/poster.jpg"); n != 1 {
		t.Errorf("poster downloaded %d times in total, want 1 (no churn)", n)
	}
}

// TestPulledPosterConformEndsAdmission: because the
// conformed file IS the standard, the fleet pass's
// poster admission can never fire on the item again —
// the second pass changes nothing and downloads
// nothing. (With real decodable bytes this is the
// conform's doing; the shipped suite's undecodable
// pulls were silent for the wrong reason — a file
// that cannot decode is never admitted either.)
func TestPulledPosterConformEndsAdmission(t *testing.T) {
	r, ft, it := pullOffRatioMoviePoster(t)

	calls := len(ft.calls)
	if got := r.RefreshAll([]*model.Item{it}); got != 0 {
		t.Errorf("second RefreshAll changed = %d, want 0", got)
	}
	if len(ft.calls) != calls {
		t.Errorf("second RefreshAll made %d calls, want 0: %v", len(ft.calls)-calls, ft.calls[calls:])
	}
	if n := ft.count("/t/p/w500/poster.jpg"); n != 1 {
		t.Errorf("poster downloaded %d times in total, want 1 (no churn)", n)
	}
}

// TestPulledSeriesPosterConformsOntoStandardCanvas:
// the series road lands the same way — a complete
// series' off-ratio pull is conformed onto the canvas
// before it is attached.
func TestPulledSeriesPosterConformsOntoStandardCanvas(t *testing.T) {
	served := bandedJPEGBytes(t, 500, 735)
	ft := &fakeTransport{respond: func(url string) (string, int) {
		switch {
		case strings.Contains(url, "/tv/999"):
			return `{
				"id":999,"name":"Test Show","overview":"Show overview.",
				"first_air_date":"2021-03-02","vote_average":8.25,
				"poster_path":"/showposter.jpg","backdrop_path":"/showbackdrop.jpg",
				"genres":[{"id":18,"name":"Drama"}],
				"content_ratings":{"results":[{"iso_3166_1":"US","rating":"TV-MA"}]}
			}`, 200
		case strings.Contains(url, "/t/p/w500/showposter.jpg"):
			return string(served), 200
		case strings.Contains(url, "/t/p/w1280/showbackdrop.jpg"):
			return "SHOWBG", 200
		}
		return `{}`, 404
	}}

	dir := t.TempDir()
	poster := filepath.Join(dir, "poster.jpg")
	writeJPEG(t, poster, 680, 1000)
	backdrop := filepath.Join(dir, "fanart.jpg")
	writeJPEG(t, backdrop, 1920, 1080)
	series := &model.Item{
		ID: "series-1", Name: "Test Show", Type: model.KindSeries,
		Overview:    "Show overview.",
		ProviderIds: map[string]string{"Tmdb": "999"},
		People:      []model.Person{{Name: "Agg Cast", Type: "Actor"}},
	}
	series.SetImages([]model.ImageRef{
		{Type: model.ImagePrimary, Index: 0, Path: poster},
		{Type: model.ImageBackdrop, Index: 0, Path: backdrop},
	})

	r := NewRefresher(testClient(ft), t.TempDir())
	if got := r.RefreshAll([]*model.Item{series}); got != 1 {
		t.Fatalf("RefreshAll changed = %d, want 1 (the poster re-pull)", got)
	}
	if n := ft.count("/t/p/w500/showposter.jpg"); n != 1 {
		t.Fatalf("series poster downloaded %d times, want 1", n)
	}
	ref, ok := series.ImageByType(model.ImagePrimary, 0)
	if !ok {
		t.Fatal("no Primary attached after the pull")
	}
	assertConformedPoster(t, ref.Path)
}

// TestExactPulledPosterLandsByteIdentical: a pull
// that already meets the standard is never
// re-encoded — the attached file is the served bytes,
// exactly.
func TestExactPulledPosterLandsByteIdentical(t *testing.T) {
	served := bandedJPEGBytes(t, 500, 750)
	ft := posterConformTransport(served)
	r := NewRefresher(testClient(ft), t.TempDir())
	it, _ := completeMovie(t, 680, 1000)

	if got := r.RefreshAll([]*model.Item{it}); got != 1 {
		t.Fatalf("RefreshAll changed = %d, want 1 (the poster re-pull)", got)
	}
	ref, ok := it.ImageByType(model.ImagePrimary, 0)
	if !ok {
		t.Fatal("no Primary attached after the pull")
	}
	got, err := os.ReadFile(ref.Path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, served) {
		t.Errorf("exact pull was re-encoded: attached %d bytes, served %d — want byte-identical", len(got), len(served))
	}
}

// TestOffRatioBackdropAndStillLandByteIdentical: the
// conform owns the poster slot only. An off-ratio
// backdrop pull and an episode still pull — both real
// JPEGs, both off their slots' aspects — attach
// exactly as served; serve-time conform owns their
// shape, the pull layer never touches them.
func TestOffRatioBackdropAndStillLandByteIdentical(t *testing.T) {
	// Backdrop: a square 1000×1000 pull (16:9 is the
	// slot's standard) attaches byte-identical.
	backdropBytes := bandedJPEGBytes(t, 1000, 1000)
	ft := &fakeTransport{respond: func(url string) (string, int) {
		switch {
		case strings.Contains(url, "/movie/222"):
			return movieDetailsJSON, 200
		case strings.Contains(url, "/t/p/w500/poster.jpg"):
			return "POSTERBYTES", 200
		case strings.Contains(url, "/t/p/w1280/backdrop.png"):
			return string(backdropBytes), 200
		}
		return `{}`, 404
	}}
	r := NewRefresher(testClient(ft), t.TempDir())
	it := artMovie()
	if !r.RefreshItem(it, []*model.Item{it}) {
		t.Fatal("RefreshItem returned false, want change")
	}
	ref, ok := it.ImageByType(model.ImageBackdrop, 0)
	if !ok {
		t.Fatal("no Backdrop attached after the pull")
	}
	got, err := os.ReadFile(ref.Path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, backdropBytes) {
		t.Errorf("backdrop pull was rewritten: attached %d bytes, served %d — want byte-identical", len(got), len(backdropBytes))
	}
	if img := decodeImageFile(t, ref.Path); img.Bounds().Dx() != 1000 || img.Bounds().Dy() != 1000 {
		t.Errorf("backdrop dims = %v, want the served 1000x1000", img.Bounds())
	}

	// Episode still: a 4:3 500×375 pull attaches
	// byte-identical as both Primary and Thumb.
	stillBytes := bandedJPEGBytes(t, 500, 375)
	ft2 := &fakeTransport{respond: func(url string) (string, int) {
		switch {
		case strings.Contains(url, "/tv/999/season/1/episode/3"):
			return `{"name":"The Third One","overview":"Episode overview.","air_date":"2021-03-16","still_path":"/still.jpg","vote_average":9.0}`, 200
		case strings.Contains(url, "/t/p/w500/still.jpg"):
			return string(stillBytes), 200
		}
		return `{}`, 404
	}}
	r2 := NewRefresher(testClient(ft2), t.TempDir())
	series := &model.Item{
		ID: "series-1", Name: "Test Show", Type: model.KindSeries,
		Overview:    "Show overview.",
		ProviderIds: map[string]string{"Tmdb": "999"},
	}
	series.SetImages([]model.ImageRef{{Type: model.ImagePrimary, Index: 0, Path: "/elsewhere/poster.jpg", Tag: "x"}})
	episode := &model.Item{
		ID: "ep-1", Type: model.KindEpisode, SeriesID: "series-1",
		IndexNumber: model.IntPtr(3), ParentIndexNumber: model.IntPtr(1),
	}
	items := []*model.Item{series, episode}
	if !r2.RefreshItem(episode, items) {
		t.Fatal("episode RefreshItem returned false, want change")
	}
	epRef, ok := episode.ImageByType(model.ImagePrimary, 0)
	if !ok {
		t.Fatal("episode still not attached as Primary")
	}
	got, err = os.ReadFile(epRef.Path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, stillBytes) {
		t.Errorf("still pull was rewritten: attached %d bytes, served %d — want byte-identical", len(got), len(stillBytes))
	}
	if img := decodeImageFile(t, epRef.Path); img.Bounds().Dx() != 500 || img.Bounds().Dy() != 375 {
		t.Errorf("still dims = %v, want the served 500x375", img.Bounds())
	}
}
