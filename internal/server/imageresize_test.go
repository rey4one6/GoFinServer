package server

// Phase 2cd: right-sized image renditions (WO 029).
// The pins: no size params — or a source that already
// fits the box — serves the original bytes untouched;
// an oversized JPEG comes back downscaled at the
// box's aspect with a fraction of the bytes; a PNG
// keeps its format and its alpha; an undecodable file
// with size params still serves its original bytes
// (a resize never breaks a working image); a repeat
// request is answered from the on-disk cache; and the
// People route resizes through the same helper.

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"gofin/internal/catalog"
	"gofin/internal/model"
)

// gradientJPEG renders a w×h JPEG with enough per-pixel
// variation that the encoded bytes scale with the pixel
// count (a flat colour would compress to nothing and
// prove nothing about rendition sizes).
func gradientJPEG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			i := img.PixOffset(x, y)
			img.Pix[i+0] = uint8((x*7 + y*3) % 251)
			img.Pix[i+1] = uint8((x*5 + y*11) % 241)
			img.Pix[i+2] = uint8((x*13 + y*17) % 239)
			img.Pix[i+3] = 0xff
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 90}); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// alphaPNG renders a w×h PNG: left half opaque red,
// right half half-transparent blue, and a fully
// transparent patch in the top-left corner.
func alphaPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			if x < 16 && y < 16 {
				img.SetNRGBA(x, y, color.NRGBA{0, 0, 0, 0})
			} else if x < w/2 {
				img.SetNRGBA(x, y, color.NRGBA{200, 30, 30, 0xff})
			} else {
				img.SetNRGBA(x, y, color.NRGBA{30, 30, 200, 0x80})
			}
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// resizeFixture writes the art files and builds a store
// of one movie per file, each carrying the file as its
// Primary image. The server's rendition cache sits in a
// temp dir the test can inspect.
func resizeFixture(t *testing.T) (*Server, map[string][]byte, map[string]string, string) {
	t.Helper()
	dir := t.TempDir()
	files := map[string][]byte{
		"big.jpg":     gradientJPEG(t, 2000, 3000),
		"small.jpg":   gradientJPEG(t, 100, 150),
		"alpha.png":   alphaPNG(t, 800, 1200),
		"garbage.jpg": []byte("this is not an image, it just has the extension"),
	}
	ids := map[string]string{}
	var items []*model.Item
	for name, data := range files {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, data, 0o644); err != nil {
			t.Fatal(err)
		}
		it := &model.Item{ID: "id-" + name, Name: name, Type: model.KindMovie}
		it.SetImages([]model.ImageRef{{Type: "Primary", Index: 0, Path: path, Tag: "tag-" + name}})
		ids[name] = it.ID
		items = append(items, it)
	}
	store := catalog.New("")
	if err := store.Replace(nil, items); err != nil {
		t.Fatal(err)
	}
	srv := New(store, testConfigStore(t), "test")
	cacheDir := filepath.Join(t.TempDir(), "imagecache")
	srv.ImageRenditionDir = cacheDir
	return srv, files, ids, cacheDir
}

func getImage(t *testing.T, srv *Server, url string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest("GET", url, nil))
	return rec
}

func decodeDims(t *testing.T, data []byte) (int, int) {
	t.Helper()
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("served body does not decode: %v", err)
	}
	b := img.Bounds()
	return b.Dx(), b.Dy()
}

func TestImageResize(t *testing.T) {
	srv, files, ids, cacheDir := resizeFixture(t)
	bigURL := "/Items/" + ids["big.jpg"] + "/Images/Primary"

	// (a) No params → the original bytes, untouched,
	// with the source's ETag.
	rec := getImage(t, srv, bigURL)
	if rec.Code != http.StatusOK {
		t.Fatalf("no-params status = %d, want 200", rec.Code)
	}
	if !bytes.Equal(rec.Body.Bytes(), files["big.jpg"]) {
		t.Error("no-params body is not the original file bytes")
	}
	if et := rec.Header().Get("ETag"); et != `"tag-big.jpg"` {
		t.Errorf("no-params ETag = %q, want %q", et, `"tag-big.jpg"`)
	}

	// (b) maxWidth=500 on the 2000×3000 poster → 500×750,
	// a fraction of the bytes, still JPEG, same ETag.
	rec = getImage(t, srv, bigURL+"?maxWidth=500")
	if rec.Code != http.StatusOK {
		t.Fatalf("resized status = %d, want 200", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "image/jpeg" {
		t.Errorf("resized Content-Type = %q, want image/jpeg", ct)
	}
	if w, h := decodeDims(t, rec.Body.Bytes()); w != 500 || h != 750 {
		t.Errorf("resized dims = %dx%d, want 500x750", w, h)
	}
	if got, want := rec.Body.Len(), len(files["big.jpg"]); got >= want/3 {
		t.Errorf("resized body = %d bytes, want well under the original %d", got, want)
	}
	if et := rec.Header().Get("ETag"); et != `"tag-big.jpg"` {
		t.Errorf("resized ETag = %q, want the source tag", et)
	}
	resized := append([]byte(nil), rec.Body.Bytes()...)

	// (f) The identical request again → the same bytes,
	// and exactly one rendition file in the cache dir.
	rec = getImage(t, srv, bigURL+"?maxWidth=500")
	if !bytes.Equal(rec.Body.Bytes(), resized) {
		t.Error("repeat request body differs from the first rendition")
	}
	entries, err := os.ReadDir(cacheDir)
	if err != nil {
		t.Fatalf("read rendition cache dir: %v", err)
	}
	if len(entries) != 1 {
		t.Errorf("rendition cache holds %d files, want 1", len(entries))
	}

	// A different box is a different rendition.
	rec = getImage(t, srv, bigURL+"?maxHeight=300")
	if w, h := decodeDims(t, rec.Body.Bytes()); w != 200 || h != 300 {
		t.Errorf("maxHeight rendition dims = %dx%d, want 200x300", w, h)
	}

	// (c) A source that already fits a NON-standard box
	// → original bytes, no re-encode, no upscale.
	rec = getImage(t, srv, "/Items/"+ids["small.jpg"]+"/Images/Primary?maxWidth=200&maxHeight=300")
	if !bytes.Equal(rec.Body.Bytes(), files["small.jpg"]) {
		t.Error("fits-the-box body is not the original file bytes")
	}

	// (c2) WO 051: at the STANDARD poster box the same
	// small source is conformed onto the exact canvas —
	// the standard request is the one exception to
	// "fits the box serves the original".
	rec = getImage(t, srv, "/Items/"+ids["small.jpg"]+"/Images/Primary?maxWidth=500&maxHeight=750")
	if w, h := decodeDims(t, rec.Body.Bytes()); w != 500 || h != 750 {
		t.Errorf("standard-box small poster dims = %dx%d, want the exact 500x750 canvas", w, h)
	}

	// (e) An undecodable file with size params → still
	// 200 with the original bytes.
	rec = getImage(t, srv, "/Items/"+ids["garbage.jpg"]+"/Images/Primary?maxWidth=500")
	if rec.Code != http.StatusOK {
		t.Fatalf("garbage status = %d, want 200", rec.Code)
	}
	if !bytes.Equal(rec.Body.Bytes(), files["garbage.jpg"]) {
		t.Error("garbage body is not the original file bytes")
	}
}

func TestImageResizePNGKeepsAlpha(t *testing.T) {
	srv, _, ids, _ := resizeFixture(t)
	rec := getImage(t, srv, "/Items/"+ids["alpha.png"]+"/Images/Primary?maxWidth=400")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "image/png" {
		t.Fatalf("Content-Type = %q, want image/png", ct)
	}
	img, err := png.Decode(bytes.NewReader(rec.Body.Bytes()))
	if err != nil {
		t.Fatalf("served body does not decode as PNG: %v", err)
	}
	if b := img.Bounds(); b.Dx() != 400 || b.Dy() != 600 {
		t.Fatalf("dims = %dx%d, want 400x600", b.Dx(), b.Dy())
	}
	// The transparent corner stays transparent and the
	// half-transparent half keeps its alpha (16-bit
	// premultiplied: 0x80 → ~0x8080).
	if _, _, _, a := img.At(2, 2).RGBA(); a != 0 {
		t.Errorf("transparent corner alpha = %#x, want 0", a)
	}
	if _, _, _, a := img.At(300, 300).RGBA(); a < 0x7000 || a > 0x9000 {
		t.Errorf("half-transparent alpha = %#x, want ~0x8080", a)
	}
	if _, _, _, a := img.At(100, 300).RGBA(); a != 0xffff {
		t.Errorf("opaque alpha = %#x, want 0xffff", a)
	}
}

func TestPersonImageResize(t *testing.T) {
	peopleRoot := t.TempDir()
	photoDir := filepath.Join(peopleRoot, "J", "Jon Bernthal")
	if err := os.MkdirAll(photoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	photo := gradientJPEG(t, 1000, 1500)
	if err := os.WriteFile(filepath.Join(photoDir, "folder.jpg"), photo, 0o644); err != nil {
		t.Fatal(err)
	}
	store := catalog.New("")
	store.SetPeopleIndex(catalog.BuildPeopleIndex(peopleRoot))
	srv := New(store, testConfigStore(t), "test")
	srv.ImageRenditionDir = filepath.Join(t.TempDir(), "imagecache")

	// (g) The People route resizes through the same
	// helper: 1000×1500 asked at maxWidth=500 → 500×750.
	rec := getImage(t, srv, "/People/Jon%20Bernthal/Images/Primary?maxWidth=500")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %q)", rec.Code, rec.Body.String())
	}
	if w, h := decodeDims(t, rec.Body.Bytes()); w != 500 || h != 750 {
		t.Errorf("person rendition dims = %dx%d, want 500x750", w, h)
	}
	// And without params it is still the original bytes.
	rec = getImage(t, srv, "/People/Jon%20Bernthal/Images/Primary")
	if !bytes.Equal(rec.Body.Bytes(), photo) {
		t.Error("person no-params body is not the original photo bytes")
	}
}

// solidJPEG renders a w×h JPEG in one flat colour, so
// a test can tell image pixels from pad pixels exactly.
func solidJPEG(t *testing.T, w, h int, c color.RGBA) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 92}); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// pxNear reports whether the decoded pixel at (x, y)
// is within tol per channel of want (JPEG is lossy;
// flat areas survive within a few units).
func pxNear(t *testing.T, data []byte, x, y int, want color.RGBA) {
	t.Helper()
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("decode for pixel check: %v", err)
	}
	r, g, b, _ := img.At(x, y).RGBA()
	got := color.RGBA{uint8(r >> 8), uint8(g >> 8), uint8(b >> 8), 0xff}
	const tol = 10
	diff := func(a, b uint8) int {
		d := int(a) - int(b)
		if d < 0 {
			return -d
		}
		return d
	}
	if diff(got.R, want.R) > tol || diff(got.G, want.G) > tol || diff(got.B, want.B) > tol {
		t.Errorf("pixel (%d,%d) = %v, want ~%v", x, y, got, want)
	}
}

var (
	conformGreen  = color.RGBA{20, 160, 60, 0xff}
	conformBlue   = color.RGBA{30, 60, 200, 0xff}
	conformPurple = color.RGBA{120, 30, 160, 0xff}
	conformRed    = color.RGBA{200, 40, 40, 0xff}
	conformOrange = color.RGBA{230, 130, 30, 0xff}
	conformTeal   = color.RGBA{30, 170, 170, 0xff}
)

// conformFixture builds a store whose items carry the
// WO 051 proof shapes: a show poster at the library's
// real 680×1000 (0.68, off-standard), a movie poster at
// exact 2:3 print size, a poster already exactly
// 500×750, an episode still at 4:3 (Primary and Thumb,
// the same file, as the library records them), a scope
// capture at 640×266 (Thumb), a TMDB w500 still at
// 500×281 (Thumb — the round-4 small-still shape), a
// small poster at 400×578 (Primary — the Oswald shape),
// and a 2:1 backdrop.
func conformFixture(t *testing.T) (*Server, map[string]string, map[string][]byte, string) {
	t.Helper()
	dir := t.TempDir()
	green := solidJPEG(t, 680, 1000, conformGreen)
	red := solidJPEG(t, 2000, 3000, conformRed)
	exact := solidJPEG(t, 500, 750, conformBlue)
	still := solidJPEG(t, 400, 300, conformBlue)
	scope := solidJPEG(t, 640, 266, conformPurple)
	wide := solidJPEG(t, 500, 281, conformOrange)
	small := solidJPEG(t, 400, 578, conformTeal)
	backdrop := gradientJPEG(t, 2000, 1000)
	write := func(name string, data []byte) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, data, 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	show := &model.Item{ID: "show-680", Name: "Show", Type: model.KindSeries}
	show.SetImages([]model.ImageRef{{Type: "Primary", Index: 0, Path: write("show.jpg", green), Tag: "tag-show"}})
	movie := &model.Item{ID: "movie-23", Name: "Movie", Type: model.KindMovie}
	movie.SetImages([]model.ImageRef{
		{Type: "Primary", Index: 0, Path: write("movie.jpg", red), Tag: "tag-movie"},
		{Type: "Backdrop", Index: 0, Path: write("back.jpg", backdrop), Tag: "tag-back"},
	})
	exactItem := &model.Item{ID: "movie-exact", Name: "Exact", Type: model.KindMovie}
	exactItem.SetImages([]model.ImageRef{{Type: "Primary", Index: 0, Path: write("exact.jpg", exact), Tag: "tag-exact"}})
	ep := &model.Item{ID: "ep-43", Name: "Episode", Type: model.KindEpisode}
	stillPath := write("still.jpg", still)
	ep.SetImages([]model.ImageRef{
		{Type: "Primary", Index: 0, Path: stillPath, Tag: "tag-still"},
		{Type: "Thumb", Index: 0, Path: stillPath, Tag: "tag-still"},
	})
	epScope := &model.Item{ID: "ep-scope", Name: "Scope Episode", Type: model.KindEpisode}
	scopePath := write("scope.jpg", scope)
	epScope.SetImages([]model.ImageRef{
		{Type: "Primary", Index: 0, Path: scopePath, Tag: "tag-scope"},
		{Type: "Thumb", Index: 0, Path: scopePath, Tag: "tag-scope"},
	})
	epWide := &model.Item{ID: "ep-wide", Name: "Wide Still Episode", Type: model.KindEpisode}
	widePath := write("wide.jpg", wide)
	epWide.SetImages([]model.ImageRef{
		{Type: "Primary", Index: 0, Path: widePath, Tag: "tag-wide"},
		{Type: "Thumb", Index: 0, Path: widePath, Tag: "tag-wide"},
	})
	smallItem := &model.Item{ID: "movie-small", Name: "Small Poster Movie", Type: model.KindMovie}
	smallItem.SetImages([]model.ImageRef{
		{Type: "Primary", Index: 0, Path: write("small.jpg", small), Tag: "tag-small"},
	})
	store := catalog.New("")
	if err := store.Replace(nil, []*model.Item{show, movie, exactItem, ep, epScope, epWide, smallItem}); err != nil {
		t.Fatal(err)
	}
	srv := New(store, testConfigStore(t), "test")
	cacheDir := filepath.Join(t.TempDir(), "imagecache")
	srv.ImageRenditionDir = cacheDir
	files := map[string][]byte{"exact.jpg": exact}
	return srv, map[string]string{
		"show": show.ID, "movie": movie.ID, "exact": exactItem.ID, "ep": ep.ID, "scope": epScope.ID,
		"wide": epWide.ID, "small": smallItem.ID,
	}, files, cacheDir
}

// TestImageConformPoster pins WO 051's poster standard:
// the standard request (Primary at 500×750) is answered
// on the exact canvas — off-ratio art fit whole with
// pad bands, exact art as a pure resize with no pad
// anywhere, and art already at the canvas served as
// the original bytes.
func TestImageConformPoster(t *testing.T) {
	srv, ids, files, cacheDir := conformFixture(t)

	// The 0.68 show poster: exact 500×750 out, the whole
	// image preserved — it spans the full width (fit,
	// not crop) with pad bands above and below (the
	// scaled image is 500×735, centred: ~7px bands).
	rec := getImage(t, srv, "/Items/"+ids["show"]+"/Images/Primary?maxWidth=500&maxHeight=750")
	if rec.Code != http.StatusOK {
		t.Fatalf("show poster status = %d, want 200", rec.Code)
	}
	body := rec.Body.Bytes()
	if w, h := decodeDims(t, body); w != 500 || h != 750 {
		t.Fatalf("show poster dims = %dx%d, want the exact 500x750 canvas", w, h)
	}
	pxNear(t, body, 250, 2, padColor)        // top pad band
	pxNear(t, body, 250, 748, padColor)      // bottom pad band
	pxNear(t, body, 250, 375, conformGreen)  // the image itself
	pxNear(t, body, 2, 375, conformGreen)    // full width: fit, not crop
	pxNear(t, body, 497, 375, conformGreen)  // full width, right edge

	// A repeat request answers from the cache: exactly
	// one rendition file for the two identical asks.
	rec = getImage(t, srv, "/Items/"+ids["show"]+"/Images/Primary?maxWidth=500&maxHeight=750")
	if !bytes.Equal(rec.Body.Bytes(), body) {
		t.Error("repeat standard request body differs from the first conform rendition")
	}
	entries, err := os.ReadDir(cacheDir)
	if err != nil {
		t.Fatalf("read rendition cache dir: %v", err)
	}
	if len(entries) != 1 {
		t.Errorf("rendition cache holds %d files, want 1", len(entries))
	}

	// The exact-2:3 movie poster: a pure resize — every
	// sampled pixel, corners included, is image, no pad.
	rec = getImage(t, srv, "/Items/"+ids["movie"]+"/Images/Primary?maxWidth=500&maxHeight=750")
	body = rec.Body.Bytes()
	if w, h := decodeDims(t, body); w != 500 || h != 750 {
		t.Fatalf("movie poster dims = %dx%d, want 500x750", w, h)
	}
	for _, pt := range [][2]int{{2, 2}, {497, 2}, {2, 747}, {497, 747}, {250, 375}} {
		pxNear(t, body, pt[0], pt[1], conformRed)
	}

	// Already exactly the canvas → the original bytes.
	rec = getImage(t, srv, "/Items/"+ids["exact"]+"/Images/Primary?maxWidth=500&maxHeight=750")
	if !bytes.Equal(rec.Body.Bytes(), files["exact.jpg"]) {
		t.Error("exact-canvas poster body is not the original file bytes")
	}
}

// TestImageConformStill pins the capture standard: a
// Thumb at 640×360 is answered on the exact canvas,
// fit-and-pad, whatever the source's ratio — and the
// same file asked as a poster (an episode's Primary in
// a poster slot) conforms to the poster canvas instead.
func TestImageConformStill(t *testing.T) {
	srv, ids, _, _ := conformFixture(t)

	// 4:3 still → 640×360 canvas: the still is upscaled
	// to 480×360 (Phase 2cq — height-full, was centred
	// at native 400×300 with pad on all four sides),
	// pad on the sides only.
	rec := getImage(t, srv, "/Items/"+ids["ep"]+"/Images/Thumb?maxWidth=640&maxHeight=360")
	body := rec.Body.Bytes()
	if w, h := decodeDims(t, body); w != 640 || h != 360 {
		t.Fatalf("4:3 still dims = %dx%d, want the exact 640x360 canvas", w, h)
	}
	pxNear(t, body, 10, 180, padColor)     // left pad
	pxNear(t, body, 630, 180, padColor)    // right pad
	pxNear(t, body, 320, 5, conformBlue)   // top edge is art now (height-full)
	pxNear(t, body, 320, 180, conformBlue) // the still itself

	// Scope capture (640×266) → full width, pad above
	// and below.
	rec = getImage(t, srv, "/Items/"+ids["scope"]+"/Images/Thumb?maxWidth=640&maxHeight=360")
	body = rec.Body.Bytes()
	if w, h := decodeDims(t, body); w != 640 || h != 360 {
		t.Fatalf("scope still dims = %dx%d, want the exact 640x360 canvas", w, h)
	}
	pxNear(t, body, 320, 10, padColor)       // top pad band
	pxNear(t, body, 320, 350, padColor)      // bottom pad band
	pxNear(t, body, 320, 180, conformPurple) // the capture itself
	pxNear(t, body, 2, 180, conformPurple)   // full width

	// The same 4:3 file as a Primary at the poster
	// standard → the poster canvas, whole still kept.
	rec = getImage(t, srv, "/Items/"+ids["ep"]+"/Images/Primary?maxWidth=500&maxHeight=750")
	body = rec.Body.Bytes()
	if w, h := decodeDims(t, body); w != 500 || h != 750 {
		t.Fatalf("episode still as poster dims = %dx%d, want 500x750", w, h)
	}
	pxNear(t, body, 250, 375, conformBlue) // the still, centred
	pxNear(t, body, 250, 10, padColor)     // pad above it
}

// TestImageConformFillsSmallArt pins Phase 2cq (WO 051
// round 4): conform FILLs the standard canvas — a
// source smaller than the canvas is upscaled fit-inside
// until one side binds, so the picture inside the box
// is itself standard-sized. Before 2cq these sources
// sat at native size in the middle of the canvas (the
// round-4 measurement: TMDB w500 stills at ~80% of the
// capture frame). Never crop stands: the off-aspect
// poster keeps its pad bands, at full fit width.
func TestImageConformFillsSmallArt(t *testing.T) {
	srv, ids, _, _ := conformFixture(t)

	// TMDB w500 still (500×281) → the art spans the
	// whole 640×360 canvas: 640 wide, 360 tall,
	// full-bleed, no pad anywhere.
	rec := getImage(t, srv, "/Items/"+ids["wide"]+"/Images/Thumb?maxWidth=640&maxHeight=360")
	body := rec.Body.Bytes()
	if w, h := decodeDims(t, body); w != 640 || h != 360 {
		t.Fatalf("w500 still dims = %dx%d, want the exact 640x360 canvas", w, h)
	}
	pxNear(t, body, 2, 180, conformOrange)   // left edge is art
	pxNear(t, body, 638, 180, conformOrange) // right edge is art
	pxNear(t, body, 320, 2, conformOrange)   // top edge is art
	pxNear(t, body, 320, 357, conformOrange) // bottom edge is art

	// Small poster (400×578) → 500-wide fit (500×723
	// of art), centred on the 500×750 canvas: full
	// width, pad bands above and below only.
	rec = getImage(t, srv, "/Items/"+ids["small"]+"/Images/Primary?maxWidth=500&maxHeight=750")
	body = rec.Body.Bytes()
	if w, h := decodeDims(t, body); w != 500 || h != 750 {
		t.Fatalf("small poster dims = %dx%d, want the exact 500x750 canvas", w, h)
	}
	pxNear(t, body, 2, 375, conformTeal)   // full width: fit, not crop
	pxNear(t, body, 497, 375, conformTeal) // full width, right edge
	pxNear(t, body, 250, 375, conformTeal) // the poster itself
	pxNear(t, body, 250, 2, padColor)      // top pad band
	pxNear(t, body, 250, 748, padColor)    // bottom pad band
}

// TestImageConformLeavesBackdropAndPeopleAlone pins
// the scope: the Backdrop path is the Phase 2cd
// fit-inside serve, unchanged (a 2:1 backdrop at
// maxWidth=1280 comes back 1280×640, NOT padded onto
// a 16:9 canvas), and the People route never conforms
// (a person photo at the poster box keeps fit-inside).
func TestImageConformLeavesBackdropAndPeopleAlone(t *testing.T) {
	srv, ids, _, _ := conformFixture(t)
	rec := getImage(t, srv, "/Items/"+ids["movie"]+"/Images/Backdrop?maxWidth=1280")
	if w, h := decodeDims(t, rec.Body.Bytes()); w != 1280 || h != 640 {
		t.Errorf("backdrop dims = %dx%d, want 1280x640 (fit-inside, unchanged)", w, h)
	}

	peopleRoot := t.TempDir()
	photoDir := filepath.Join(peopleRoot, "J", "Jane Doe")
	if err := os.MkdirAll(photoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(photoDir, "folder.jpg"), solidJPEG(t, 1000, 1400, conformRed), 0o644); err != nil {
		t.Fatal(err)
	}
	store := catalog.New("")
	store.SetPeopleIndex(catalog.BuildPeopleIndex(peopleRoot))
	psrv := New(store, testConfigStore(t), "test")
	psrv.ImageRenditionDir = filepath.Join(t.TempDir(), "imagecache")
	rec = getImage(t, psrv, "/People/Jane%20Doe/Images/Primary?maxWidth=500&maxHeight=750")
	if w, h := decodeDims(t, rec.Body.Bytes()); w != 500 || h != 700 {
		t.Errorf("person photo dims = %dx%d, want 500x700 (fit-inside; people never conform)", w, h)
	}
}

func TestFitBox(t *testing.T) {
	cases := []struct {
		w, h, maxW, maxH int
		wantW, wantH     int
	}{
		{2000, 3000, 500, 0, 500, 750},   // width binds
		{2000, 3000, 0, 300, 200, 300},   // height binds
		{2000, 3000, 500, 500, 333, 500}, // height binds under both
		{100, 150, 500, 750, 100, 150},   // fits: unchanged
		{2000, 3000, 0, 0, 2000, 3000},   // no box: unchanged
		{3, 3, 2, 2, 2, 2},               // tiny: never zero
	}
	for _, c := range cases {
		if w, h := fitBox(c.w, c.h, c.maxW, c.maxH); w != c.wantW || h != c.wantH {
			t.Errorf("fitBox(%d,%d,%d,%d) = %dx%d, want %dx%d", c.w, c.h, c.maxW, c.maxH, w, h, c.wantW, c.wantH)
		}
	}
}

// TestFitCanvas pins the Phase 2cq fill rule: fit
// inside the canvas with upscaling allowed — the
// result always touches the canvas on at least one
// axis and never exceeds it on either.
func TestFitCanvas(t *testing.T) {
	cases := []struct {
		w, h, canvasW, canvasH int
		wantW, wantH           int
	}{
		{2000, 3000, 500, 750, 500, 750}, // downscale, exact 2:3
		{680, 1000, 500, 750, 500, 735},  // downscale, width binds
		{500, 281, 640, 360, 640, 360},   // upscale to full-bleed
		{400, 300, 640, 360, 480, 360},   // upscale, height binds (4:3)
		{400, 578, 500, 750, 500, 723},   // upscale, width binds
		{640, 266, 640, 360, 640, 266},   // already full width: unchanged
		{500, 750, 500, 750, 500, 750},   // exact canvas: unchanged
	}
	for _, c := range cases {
		if w, h := fitCanvas(c.w, c.h, c.canvasW, c.canvasH); w != c.wantW || h != c.wantH {
			t.Errorf("fitCanvas(%d,%d,%d,%d) = %dx%d, want %dx%d", c.w, c.h, c.canvasW, c.canvasH, w, h, c.wantW, c.wantH)
		}
	}
}
