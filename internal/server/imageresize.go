package server

// Phase 2cd: right-sized image renditions. The image
// handlers originally served the original art files
// untouched — posters run 94 KB–2.3 MB at up to
// 2000×3000 px, and the TV app (WO 029) painted slowly
// hauling and decoding print-resolution art into
// thumbnail-sized slots. A client may now ask for a
// box with Jellyfin's maxWidth/maxHeight query params;
// when the source overflows the box, the server serves
// a downscaled rendition, cached on disk under the
// data dir's "imagecache" directory. No params — or a
// source that already fits — keeps the original bytes
// and the original serve path, byte for byte.
//
// Pure stdlib, like the rest of the module: the scaler
// below is a small bilinear resampler over RGBA pixels,
// and the only formats are the ones image.Decode knows
// (JPEG, PNG, GIF). Anything else (WebP, a corrupt
// file) is served as the original — a resize must never
// turn a working image into an error.
//
// Phase 2cn (WO 051): the standard canvases. The
// rule — box and art the same shape everywhere — makes
// two rendition requests standards rather than sizes:
// an item Primary asked at exactly 500×750 (the poster
// standard, 2:3) and an item Thumb asked at exactly
// 640×360 (the capture standard, 16:9) are answered on
// an EXACT canvas of that size: the source scaled to
// fit entirely inside (never cropped) and the
// remainder padded with the faces' deep-blue.
// Off-standard art — the shows' 680×1000 posters are
// the standing example — keeps every pixel and still
// lands on the standard canvas, so a 2:3 box wearing
// object-fit:cover has nothing left to trim. Any other
// box keeps the Phase 2cd fit-inside behaviour, and
// the Backdrop path is untouched.
//
// Phase 2cq (WO 051 round 4): the standard is the
// DISPLAYED size. Round 3's measurement found the
// conform's never-upscale rule left small art small
// inside its canvas — a TMDB w500 still (500×281)
// reached the screen at ~80% of the capture frame,
// an SD still smaller still — so the picture inside
// the standard box was not itself standard. Conform
// now means FILL: fitCanvas scales fit-inside with
// upscaling allowed, so the art always fills the
// canvas as much as its own shape allows. Never crop
// stands — off-aspect art keeps its pads, at full fit
// size (a 4:3 still lands 480×360, height-full). The
// rendition cache mode changed pad→fill with the
// rule, so no pre-2cq rendition can answer a standard
// request.

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	_ "image/gif" // register for image.Decode/DecodeConfig
	"image/jpeg"
	"image/png"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"gofin/internal/model"
)

// The standard canvases (WO 051): posters are 2:3,
// served at 500×750 (TMDB's w500 canvas, the pull
// size); captures are 16:9, served at 640×360 (the
// thumbnail generator's canvas).
const (
	posterCanvasW, posterCanvasH   = 500, 750
	captureCanvasW, captureCanvasH = 640, 360
)

// padColor is the pad tone for the standard canvases:
// #04182B — the solid deep-blue the faces sit on (the
// iPhone face declares it outright as its page
// background-colour; it is the brand's canvas colour,
// and a hair from the --deep-1 #041A26 the other faces
// gradient through), so a pad reads as more of the
// page, never as a frame.
var padColor = color.RGBA{R: 0x04, G: 0x18, B: 0x2B, A: 0xFF}

// conformCanvas returns the standard canvas a request
// conforms to, when it is one: an item Primary at the
// poster box, an item Thumb at the capture box.
// Anything else — other image types, other boxes, the
// People route (which passes no type) — is not a
// standard request and keeps the fit-inside serve.
func conformCanvas(imageType string, maxW, maxH int) (int, int, bool) {
	switch imageType {
	case model.ImagePrimary:
		if maxW == posterCanvasW && maxH == posterCanvasH {
			return posterCanvasW, posterCanvasH, true
		}
	case model.ImageThumb:
		if maxW == captureCanvasW && maxH == captureCanvasH {
			return captureCanvasW, captureCanvasH, true
		}
	}
	return 0, 0, false
}

// imageBoxFromQuery reads Jellyfin's maxWidth/maxHeight
// size params. Absent, malformed or non-positive values
// mean "no constraint" (0), matching how Jellyfin treats
// them: a request with neither is a request for the
// original.
func imageBoxFromQuery(r *http.Request) (maxW, maxH int) {
	q := r.URL.Query()
	if v, err := strconv.Atoi(q.Get("maxWidth")); err == nil && v > 0 {
		maxW = v
	}
	if v, err := strconv.Atoi(q.Get("maxHeight")); err == nil && v > 0 {
		maxH = v
	}
	return maxW, maxH
}

// serveImageSized is the one serve path both image
// handlers (item art, person photos) funnel into. The
// caller has already resolved the source: f is the open
// file, info its stat, etag the source's cache-busting
// tag ("" when it has none). identity names the source
// for the rendition cache key (item id + type + index,
// or the person's name). imageType is the item image's
// type for item art and "" for person photos: it is
// what lets a standard request (Phase 2cn) conform —
// see conformCanvas.
//
// With no size box, or a source that fits the box, the
// serve is exactly the pre-2cd behaviour: the original
// file through http.ServeContent with the long cache
// header and the source's ETag. A standard request is
// the one exception to "fits the box": a source that is
// not already exactly the canvas is conformed onto it
// (padded, never cropped), however small it is.
func (s *Server) serveImageSized(w http.ResponseWriter, r *http.Request, identity string, f *os.File, path string, info os.FileInfo, etag string, imageType string) {
	maxW, maxH := imageBoxFromQuery(r)
	if maxW <= 0 && maxH <= 0 {
		s.serveOriginalImage(w, r, f, path, info, etag)
		return
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		s.serveOriginalImage(w, r, f, path, info, etag)
		return
	}
	cfg, format, err := image.DecodeConfig(f)
	if err != nil || (format != "jpeg" && format != "png") {
		// Undecodable here (WebP, garbage) or a format
		// renditions don't cover (GIF): the original
		// bytes are the right answer, as before 2cd.
		s.serveOriginalImage(w, r, f, path, info, etag)
		return
	}
	canvasW, canvasH, conform := conformCanvas(imageType, maxW, maxH)
	if conform && cfg.Width == canvasW && cfg.Height == canvasH {
		// Already exactly the standard canvas: the
		// original bytes ARE the standard rendition.
		s.serveOriginalImage(w, r, f, path, info, etag)
		return
	}
	if !conform && (maxW <= 0 || cfg.Width <= maxW) && (maxH <= 0 || cfg.Height <= maxH) {
		// Already inside the box: never upscale, never
		// re-encode — the original serve.
		s.serveOriginalImage(w, r, f, path, info, etag)
		return
	}

	// A rendition is needed. The cache file's name keys
	// on the source's size + modtime, so a replaced
	// poster invalidates its renditions naturally.
	mode := "fit"
	if conform {
		mode = fmt.Sprintf("fill%dx%d", canvasW, canvasH)
	}
	cachePath := s.renditionCachePath(identity, info, maxW, maxH, format, mode)
	if cachePath != "" {
		if cf, err := os.Open(cachePath); err == nil {
			defer cf.Close()
			if cinfo, err := cf.Stat(); err == nil {
				s.serveRendition(w, r, cf, filepath.Base(cachePath), cinfo.ModTime(), format, etag)
				return
			}
		}
	}
	var data []byte
	if conform {
		data, err = buildConformRendition(f, format, canvasW, canvasH)
	} else {
		data, err = buildRendition(f, format, maxW, maxH)
	}
	if err != nil {
		s.serveOriginalImage(w, r, f, path, info, etag)
		return
	}
	if cachePath != "" {
		// Best effort: a failed cache write (disk full,
		// read-only) must not cost the client the image.
		_ = writeFileAtomic(cachePath, data)
	}
	s.serveRendition(w, r, bytes.NewReader(data), filepath.Base(cachePath), info.ModTime(), format, etag)
}

// serveOriginalImage is the pre-2cd serve, unchanged:
// the source file itself, its own content type, the
// long cache header, and the source's ETag when it has
// one.
func (s *Server) serveOriginalImage(w http.ResponseWriter, r *http.Request, f *os.File, path string, info os.FileInfo, etag string) {
	w.Header().Set("Content-Type", imageContentType(path))
	w.Header().Set("Cache-Control", "public, max-age=86400")
	if etag != "" {
		w.Header().Set("ETag", `"`+etag+`"`)
	}
	http.ServeContent(w, r, filepath.Base(path), info.ModTime(), f)
}

// serveRendition answers with rendition bytes: the
// encoded format's content type, the same long cache
// header and the source's ETag (the tag already
// versions the art, so it versions its renditions too).
func (s *Server) serveRendition(w http.ResponseWriter, r *http.Request, content io.ReadSeeker, name string, modTime time.Time, format, etag string) {
	ct := "image/jpeg"
	if format == "png" {
		ct = "image/png"
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Cache-Control", "public, max-age=86400")
	if etag != "" {
		w.Header().Set("ETag", `"`+etag+`"`)
	}
	http.ServeContent(w, r, name, modTime, content)
}

// renditionRoot is where rendition cache files live:
// the explicit ImageRenditionDir when set, else an
// "imagecache" directory beside the catalog snapshot
// (the data dir), else — for in-memory stores only —
// the OS temp dir. The transcodeRoot shape, for the
// same reason: renditions are disk scratch and belong
// under the data dir, not on a tmpfs.
func (s *Server) renditionRoot() string {
	if s.ImageRenditionDir != "" {
		return s.ImageRenditionDir
	}
	if dir := s.Store.Dir(); dir != "" {
		return filepath.Join(dir, "imagecache")
	}
	return filepath.Join(os.TempDir(), "gofin-imagecache")
}

// renditionCachePath names the cache file for one
// (source, box) pair. The name is a hash of the source
// identity, the source file's size and modtime, the
// box, and the rendition mode ("fit" for the Phase 2cd
// fit-inside rendition, "fill<w>x<h>" for a standard-
// canvas conform — "pad<w>x<h>" before Phase 2cq) —
// flat, collision-safe, and
// immune to any odd characters in item ids or person
// names. The mode segment matters: a standard request
// must never be answered by a fit rendition cached
// before the standard existed (the key change orphans
// those files; the cache is scratch and they rebuild
// on demand).
func (s *Server) renditionCachePath(identity string, info os.FileInfo, maxW, maxH int, format string, mode string) string {
	ext := ".jpg"
	if format == "png" {
		ext = ".png"
	}
	key := fmt.Sprintf("%s|%d|%d|%dx%d|%s", identity, info.Size(), info.ModTime().UnixNano(), maxW, maxH, mode)
	sum := sha256.Sum256([]byte(key))
	return filepath.Join(s.renditionRoot(), hex.EncodeToString(sum[:])+ext)
}

// writeFileAtomic writes data to path via a temp file
// in the same directory + rename, so concurrent
// requests building the same rendition can never leave
// a torn cache file behind — each rename lands a
// complete file, last writer wins.
func writeFileAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".rendition-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		os.Remove(tmpName)
		return err
	}
	return nil
}

// buildRendition decodes the source from f and encodes
// a downscaled copy: PNG in → PNG out (alpha survives —
// the Logo art rides this route), JPEG in → JPEG out
// at quality 85.
func buildRendition(f io.ReadSeeker, format string, maxW, maxH int) ([]byte, error) {
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	src, _, err := image.Decode(f)
	if err != nil {
		return nil, err
	}
	b := src.Bounds()
	nw, nh := fitBox(b.Dx(), b.Dy(), maxW, maxH)
	scaled := scaleBilinear(src, nw, nh)
	var buf bytes.Buffer
	switch format {
	case "png":
		err = png.Encode(&buf, scaled)
	default:
		err = jpeg.Encode(&buf, scaled, &jpeg.Options{Quality: 85})
	}
	if err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// buildConformRendition is buildRendition onto a
// standard canvas (Phase 2cn): the source scaled to
// fit entirely inside the canvas (fitCanvas — never
// cropped; upscaled when smaller than the canvas,
// Phase 2cq) and drawn centred over padColor. An
// exact-standard source fills its canvas edge to edge
// and the pad never shows; an off-ratio source keeps
// every pixel, with the pad taking the slack. PNG in
// → PNG out, JPEG in → JPEG out, as buildRendition.
func buildConformRendition(f io.ReadSeeker, format string, canvasW, canvasH int) ([]byte, error) {
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	src, _, err := image.Decode(f)
	if err != nil {
		return nil, err
	}
	b := src.Bounds()
	nw, nh := fitCanvas(b.Dx(), b.Dy(), canvasW, canvasH)
	scaled := scaleBilinear(src, nw, nh)
	canvas := image.NewRGBA(image.Rect(0, 0, canvasW, canvasH))
	draw.Draw(canvas, canvas.Bounds(), &image.Uniform{padColor}, image.Point{}, draw.Src)
	off := image.Pt((canvasW-nw)/2, (canvasH-nh)/2)
	draw.Draw(canvas, image.Rectangle{Min: off, Max: off.Add(image.Pt(nw, nh))}, scaled, image.Point{}, draw.Src)
	var buf bytes.Buffer
	switch format {
	case "png":
		err = png.Encode(&buf, canvas)
	default:
		err = jpeg.Encode(&buf, canvas, &jpeg.Options{Quality: 85})
	}
	if err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// fitBox returns the dimensions of a w×h image scaled
// DOWN to fit inside maxW×maxH (a 0 side is
// unconstrained), aspect preserved. The result never
// exceeds the source: no upscaling.
func fitBox(w, h, maxW, maxH int) (int, int) {
	scale := 1.0
	if maxW > 0 {
		scale = math.Min(scale, float64(maxW)/float64(w))
	}
	if maxH > 0 {
		scale = math.Min(scale, float64(maxH)/float64(h))
	}
	if scale >= 1 {
		return w, h
	}
	nw := int(math.Round(float64(w) * scale))
	nh := int(math.Round(float64(h) * scale))
	if nw < 1 {
		nw = 1
	}
	if nh < 1 {
		nh = 1
	}
	return nw, nh
}

// fitCanvas returns the dimensions of a w×h image
// scaled to fit inside canvasW×canvasH, aspect
// preserved — fitBox without the no-upscale rule
// (Phase 2cq): a source smaller than the canvas is
// scaled UP until one side binds, so conformed art
// fills its standard canvas as much as its shape
// allows. The result never exceeds the canvas and
// never changes the aspect: no cropping, ever.
func fitCanvas(w, h, canvasW, canvasH int) (int, int) {
	scale := math.Min(float64(canvasW)/float64(w), float64(canvasH)/float64(h))
	nw := int(math.Round(float64(w) * scale))
	nh := int(math.Round(float64(h) * scale))
	if nw < 1 {
		nw = 1
	}
	if nh < 1 {
		nh = 1
	}
	if nw > canvasW {
		nw = canvasW
	}
	if nh > canvasH {
		nh = canvasH
	}
	return nw, nh
}

// scaleBilinear resamples src to nw×nh with bilinear
// interpolation. The source is first normalised to
// *image.RGBA (draw.Draw has the fast paths), and the
// interpolation runs over RGBA's premultiplied
// channels, which is the correct space for blending
// pixels with alpha. Destination pixel centres are
// mapped into source space and clamped to the edges,
// the standard align-corners-off sampling.
func scaleBilinear(src image.Image, nw, nh int) *image.RGBA {
	sb := src.Bounds()
	sw, sh := sb.Dx(), sb.Dy()
	flat := image.NewRGBA(image.Rect(0, 0, sw, sh))
	draw.Draw(flat, flat.Bounds(), src, sb.Min, draw.Src)

	dst := image.NewRGBA(image.Rect(0, 0, nw, nh))
	xRatio := float64(sw) / float64(nw)
	yRatio := float64(sh) / float64(nh)
	for dy := 0; dy < nh; dy++ {
		sy := (float64(dy)+0.5)*yRatio - 0.5
		if sy < 0 {
			sy = 0
		}
		if sy > float64(sh-1) {
			sy = float64(sh - 1)
		}
		y0 := int(math.Floor(sy))
		y1 := y0 + 1
		if y1 >= sh {
			y1 = sh - 1
		}
		fy := sy - float64(y0)
		for dx := 0; dx < nw; dx++ {
			sx := (float64(dx)+0.5)*xRatio - 0.5
			if sx < 0 {
				sx = 0
			}
			if sx > float64(sw-1) {
				sx = float64(sw - 1)
			}
			x0 := int(math.Floor(sx))
			x1 := x0 + 1
			if x1 >= sw {
				x1 = sw - 1
			}
			fx := sx - float64(x0)
			c00 := flat.RGBAAt(x0, y0)
			c10 := flat.RGBAAt(x1, y0)
			c01 := flat.RGBAAt(x0, y1)
			c11 := flat.RGBAAt(x1, y1)
			dst.SetRGBA(dx, dy, lerpRGBA(c00, c10, c01, c11, fx, fy))
		}
	}
	return dst
}

// lerpRGBA blends four corner pixels: across by fx on
// each row, then down by fy between the rows.
func lerpRGBA(c00, c10, c01, c11 color.RGBA, fx, fy float64) color.RGBA {
	return color.RGBA{
		R: lerpChannel(c00.R, c10.R, c01.R, c11.R, fx, fy),
		G: lerpChannel(c00.G, c10.G, c01.G, c11.G, fx, fy),
		B: lerpChannel(c00.B, c10.B, c01.B, c11.B, fx, fy),
		A: lerpChannel(c00.A, c10.A, c01.A, c11.A, fx, fy),
	}
}

func lerpChannel(v00, v10, v01, v11 uint8, fx, fy float64) uint8 {
	top := float64(v00) + (float64(v10)-float64(v00))*fx
	bottom := float64(v01) + (float64(v11)-float64(v01))*fx
	return uint8(math.Round(top + (bottom-top)*fy))
}
