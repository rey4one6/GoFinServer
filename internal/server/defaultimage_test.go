package server

// Phase 2cp: the default poster — the serve-layer
// fallback for missing art. The pins: an item with no
// Primary is served the default at exactly the
// standard canvas, wearing the fin at the converged
// placeholder geometry (top-right, never centred);
// an episode with no capture is served the default
// capture at 640×360; an item WITH art is untouched;
// a slot with no default defined (Backdrop) keeps
// its 404; and the default's serve is no-cache, so
// it disappears the moment real art lands.

import (
	"bytes"
	"image"
	"image/color"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"gofin/internal/catalog"
	"gofin/internal/model"
)

// defaultFixture builds a store with a bare movie (no
// images at all), a bare episode (no still, no thumb),
// and one movie carrying a real poster file.
func defaultFixture(t *testing.T) (*Server, map[string][]byte, string, string, string) {
	t.Helper()
	dir := t.TempDir()
	poster := gradientJPEG(t, 2000, 3000)
	posterPath := filepath.Join(dir, "poster.jpg")
	if err := os.WriteFile(posterPath, poster, 0o644); err != nil {
		t.Fatal(err)
	}
	bare := &model.Item{ID: "bare-movie", Name: "Bare Movie", Type: model.KindMovie}
	ep := &model.Item{ID: "bare-episode", Name: "Bare Episode", Type: model.KindEpisode}
	art := &model.Item{ID: "art-movie", Name: "Art Movie", Type: model.KindMovie}
	art.SetImages([]model.ImageRef{{Type: "Primary", Index: 0, Path: posterPath, Tag: "tag-art"}})
	store := catalog.New("")
	if err := store.Replace(nil, []*model.Item{bare, ep, art}); err != nil {
		t.Fatal(err)
	}
	srv := New(store, testConfigStore(t), "test")
	srv.ImageRenditionDir = filepath.Join(t.TempDir(), "imagecache")
	return srv, map[string][]byte{"poster.jpg": poster}, bare.ID, ep.ID, art.ID
}

// finPixelAt maps a fin viewBox point (64×48) into a
// w×h canvas at the placeholder geometry — width 26%,
// top 8%, right 7% — and returns the pixel there.
func finPixelAt(t *testing.T, body []byte, w, h int, vx, vy float64) color.Color {
	t.Helper()
	img, _, err := image.Decode(bytes.NewReader(body))
	if err != nil {
		t.Fatalf("served body does not decode: %v", err)
	}
	finW := 0.26 * float64(w)
	finH := finW * 48 / 64
	x := int(float64(w) - 0.07*float64(w) - finW + vx/64*finW)
	y := int(0.08*float64(h) + vy/48*finH)
	return img.At(x, y)
}

// gradientOnly renders the default's background with
// no fin, for the same canvas — the fin's pixels must
// stand off it by the white blend.
func gradientOnly(t *testing.T, w, h int, sheenH, sheenA float64) *image.RGBA {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	paintDefaultGradient(img, sheenH, sheenA)
	return img
}

func TestDefaultPosterServedForMissingPrimary(t *testing.T) {
	srv, _, bareID, _, _ := defaultFixture(t)
	rec := getImage(t, srv, "/Items/"+bareID+"/Images/Primary?maxWidth=500&maxHeight=750")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (the default answers, not a 404)", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "image/jpeg" {
		t.Errorf("Content-Type = %q, want image/jpeg", ct)
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "no-cache" {
		t.Errorf("Cache-Control = %q, want no-cache (the default must vanish when real art lands)", cc)
	}
	if w, h := decodeDims(t, rec.Body.Bytes()); w != 500 || h != 750 {
		t.Fatalf("default poster dims = %dx%d, want exactly 500x750", w, h)
	}
	// The fin stands at the top right: a point inside
	// the mark (viewBox 30,24) is lifted well off the
	// bare gradient by the white blend, and a point at
	// the canvas centre carries no fin at all.
	fin := finPixelAt(t, rec.Body.Bytes(), 500, 750, 30, 24)
	bare := gradientOnly(t, 500, 750, 0.70, 0.20)
	pw, ph := 500, 750
	finW := 0.26 * float64(pw)
	fx := int(float64(pw) - 0.07*float64(pw) - finW + 30.0/64*finW)
	fy := int(0.08*float64(ph) + 24.0/48*(finW*48/64))
	br, _, _, _ := bare.At(fx, fy).RGBA()
	fr, _, _, _ := fin.RGBA()
	if fr <= br+0x2000 {
		t.Errorf("fin pixel R = %#x, bare gradient R = %#x — the mark is not visibly drawn", fr, br)
	}
	img, _, err := image.Decode(bytes.NewReader(rec.Body.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	cr, _, _, _ := img.At(250, 375).RGBA()
	gr, _, _, _ := bare.At(250, 375).RGBA()
	diff := int64(cr) - int64(gr)
	if diff < 0 {
		diff = -diff
	}
	if diff > 0x800 {
		t.Errorf("centre pixel R = %#x, bare gradient = %#x — the fin must sit top-right, not centred", cr, gr)
	}
	// No size params: the same default answers.
	rec = getImage(t, srv, "/Items/"+bareID+"/Images/Primary")
	if rec.Code != http.StatusOK {
		t.Fatalf("no-params status = %d, want 200", rec.Code)
	}
	if w, h := decodeDims(t, rec.Body.Bytes()); w != 500 || h != 750 {
		t.Errorf("no-params default dims = %dx%d, want 500x750", w, h)
	}
}

func TestDefaultCaptureServedForMissingThumb(t *testing.T) {
	srv, _, _, epID, _ := defaultFixture(t)
	rec := getImage(t, srv, "/Items/"+epID+"/Images/Thumb?maxWidth=640&maxHeight=360")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if w, h := decodeDims(t, rec.Body.Bytes()); w != 640 || h != 360 {
		t.Fatalf("default capture dims = %dx%d, want exactly 640x360", w, h)
	}
	fin := finPixelAt(t, rec.Body.Bytes(), 640, 360, 30, 24)
	bare := gradientOnly(t, 640, 360, 0.80, 0.18)
	cw, ch := 640, 360
	finW := 0.26 * float64(cw)
	fx := int(float64(cw) - 0.07*float64(cw) - finW + 30.0/64*finW)
	fy := int(0.08*float64(ch) + 24.0/48*(finW*48/64))
	br, _, _, _ := bare.At(fx, fy).RGBA()
	fr, _, _, _ := fin.RGBA()
	if fr <= br+0x2000 {
		t.Errorf("capture fin pixel R = %#x, bare gradient R = %#x — the mark is not visibly drawn", fr, br)
	}
}

func TestDefaultNeverShadowsRealArt(t *testing.T) {
	srv, files, bareID, _, artID := defaultFixture(t)
	// The movie WITH a poster serves its own bytes,
	// exactly as before the default existed.
	rec := getImage(t, srv, "/Items/"+artID+"/Images/Primary")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if !bytes.Equal(rec.Body.Bytes(), files["poster.jpg"]) {
		t.Error("an item with art does not serve its original bytes")
	}
	// A slot with no default defined keeps its 404.
	rec = getImage(t, srv, "/Items/"+bareID+"/Images/Backdrop")
	if rec.Code != http.StatusNotFound {
		t.Errorf("missing Backdrop status = %d, want 404 (no default is defined for backdrops)", rec.Code)
	}
	// An unknown item keeps its 404 too.
	rec = getImage(t, srv, "/Items/no-such-item/Images/Primary")
	if rec.Code != http.StatusNotFound {
		t.Errorf("unknown item status = %d, want 404", rec.Code)
	}
}

// TestFinPathFlattening pins the rasterizer against
// the mark's known geometry: points the fin covers,
// and points it cannot.
func TestFinPathFlattening(t *testing.T) {
	poly := flattenFinPath(finPathData)
	if len(poly) < 60 {
		t.Fatalf("flattened fin has %d points, want the subdivided outline", len(poly))
	}
	inside := [][2]float64{{30, 24}, {35, 15}, {26, 30}}
	for _, p := range inside {
		if !pointInPolygon(p[0], p[1], poly) {
			t.Errorf("point %v should be inside the fin", p)
		}
	}
	outside := [][2]float64{{4, 4}, {58, 44}, {30, 44}, {12, 10}}
	for _, p := range outside {
		if pointInPolygon(p[0], p[1], poly) {
			t.Errorf("point %v should be outside the fin", p)
		}
	}
}
