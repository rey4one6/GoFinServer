package server

// Phase 2cp (WO 051): the default poster — the serve-layer
// fallback for missing art. The rule: wherever any
// face falls back for a poster it does not have, the
// fallback is the DEFAULT GOFIN POSTER — one branded
// placeholder, identical everywhere. The faces used to
// each draw their own (the web faces' typographic
// placeholder, the TV app's palette tile); the placeholder
// look itself was already converged (Phase 2z put the
// same composition on both: the 168° deep gradient, the
// white fin at top 8% / right 7% / width 26% / opacity
// .5, the sheen at the top right), so the server now
// renders THAT composition once, at the standard
// canvases, and answers any Primary request whose item
// has no poster — and any Thumb request whose episode
// has no capture — with it.
//
// Serve-layer ONLY (a refinement): the default
// is never written into the catalog as an item's
// Primary, never attached as pulled art, and never
// satisfies an admission gate — the metadata gates read
// the catalog, where a poster-less item still has no
// image, so needsRefresh keeps re-admitting it every
// fleet pass until a proper standard poster is pulled;
// the moment one lands, it takes the slot and the
// default disappears for that item. The serve carries
// Cache-Control: no-cache for the same reason: a cached
// default must never outlive the art it stands in for.
// Real art that EXISTS but is off-ratio is found art —
// it keeps showing, server-conformed (Phase 2cn); the
// default is only for art that is missing: no recorded
// image, or a recorded file gone from disk.

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"math"
	"net/http"
	"strconv"
	"sync"
	"time"

	"gofin/internal/model"
)

// The default compositions' tones: the placeholder
// gradient of the faces (--deep-3 → --deep-1 at 62% →
// the black shade), stated here as values because the
// server renders pixels, not CSS.
var (
	defaultDeep3 = color.RGBA{R: 0x0A, G: 0x3D, B: 0x54, A: 0xFF}
	defaultDeep1 = color.RGBA{R: 0x04, G: 0x1A, B: 0x26, A: 0xFF}
)

// finPathData is the house fin's outline — the path of
// internal/webui/static/logo.svg (viewBox 0 0 64 48),
// restated because the server cannot import the webui
// package that embeds the SVG. The two are one mark by
// definition; if the logo's path ever changes, this
// string changes with it.
const finPathData = "M10 36c4-14 14-26 30-32-2 10-1 20 6 32-6-3-12-4-18-4s-12 1-18 4Z"

var (
	defaultPosterBytes  = sync.OnceValues(func() ([]byte, error) { return renderDefaultImage(posterCanvasW, posterCanvasH, 0.70, 0.20) })
	defaultCaptureBytes = sync.OnceValues(func() ([]byte, error) { return renderDefaultImage(captureCanvasW, captureCanvasH, 0.80, 0.18) })
)

// serveDefaultImage answers a missing-art request with
// the default for its slot: the poster canvas for a
// Primary, the capture canvas for a Thumb. It reports
// false for any other image type — a missing backdrop
// keeps its 404; no default is defined for it.
func (s *Server) serveDefaultImage(w http.ResponseWriter, r *http.Request, imageType string) bool {
	var data []byte
	var err error
	var name string
	switch imageType {
	case model.ImagePrimary:
		data, err = defaultPosterBytes()
		name = "default-poster.jpg"
	case model.ImageThumb:
		data, err = defaultCaptureBytes()
		name = "default-capture.jpg"
	default:
		return false
	}
	if err != nil {
		return false
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "no-cache")
	http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(data))
	return true
}

// renderDefaultImage draws the placeholder composition
// on a w×h canvas: the 168° deep gradient, the radial
// sheen at the top right (its ellipse height and
// strength are the canvas's own — the poster tile
// wears 70%/.20, the capture tile 80%/.18), and the
// fin at the converged geometry (top 8%, right 7%,
// width 26%, white at opacity .5). Encoded as JPEG at
// the rendition quality, like every other canvas the
// server builds.
func renderDefaultImage(w, h int, sheenH, sheenA float64) ([]byte, error) {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	paintDefaultGradient(img, sheenH, sheenA)
	paintDefaultFin(img)
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 85}); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// paintDefaultGradient fills the canvas with the
// placeholder's background: a CSS 168° linear gradient
// (deep-3 → deep-1 at 62% → deep-1 shaded 38% toward
// black at the foot — the rgba(0,0,0,.38) end stop the
// faces composite over their own deep page), with the
// radial sheen composited over it.
func paintDefaultGradient(img *image.RGBA, sheenH, sheenA float64) {
	b := img.Bounds()
	w, h := float64(b.Dx()), float64(b.Dy())
	// The CSS gradient line: through the centre, at
	// 168° (0° = to top, clockwise), its length the
	// box's projection onto the axis.
	ang := 168 * math.Pi / 180
	dx, dy := math.Sin(ang), -math.Cos(ang)
	length := math.Abs(w*math.Sin(ang)) + math.Abs(h*math.Cos(ang))
	end := color.RGBA{
		R: uint8(float64(defaultDeep1.R) * 0.62),
		G: uint8(float64(defaultDeep1.G) * 0.62),
		B: uint8(float64(defaultDeep1.B) * 0.62),
		A: 0xFF,
	}
	// The sheen's ellipse: centred at (80% w, 0),
	// radii (120% w, sheenH·h), white fading to
	// transparent at 55% of the radius.
	cx, cy := 0.80*w, 0.0
	rx, ry := 1.20*w, sheenH*h
	for y := 0; y < b.Dy(); y++ {
		for x := 0; x < b.Dx(); x++ {
			t := 0.5 + ((float64(x)+0.5-w/2)*dx+(float64(y)+0.5-h/2)*dy)/length
			c := gradientStop(t, end)
			ex := (float64(x) + 0.5 - cx) / rx
			ey := (float64(y) + 0.5 - cy) / ry
			if d := math.Sqrt(ex*ex + ey*ey); d < 0.55 {
				a := sheenA * (1 - d/0.55)
				c = color.RGBA{
					R: uint8(float64(c.R) + (255-float64(c.R))*a),
					G: uint8(float64(c.G) + (255-float64(c.G))*a),
					B: uint8(float64(c.B) + (255-float64(c.B))*a),
					A: 0xFF,
				}
			}
			img.SetRGBA(x, y, c)
		}
	}
}

// gradientStop resolves the placeholder gradient's
// colour at t: deep-3 at the head, deep-1 at 62%, the
// black-shaded deep-1 at the foot.
func gradientStop(t float64, end color.RGBA) color.RGBA {
	switch {
	case t <= 0:
		return defaultDeep3
	case t < 0.62:
		return lerpColor(defaultDeep3, defaultDeep1, t/0.62)
	case t < 1:
		return lerpColor(defaultDeep1, end, (t-0.62)/0.38)
	default:
		return end
	}
}

func lerpColor(a, b color.RGBA, f float64) color.RGBA {
	return color.RGBA{
		R: uint8(math.Round(float64(a.R) + (float64(b.R)-float64(a.R))*f)),
		G: uint8(math.Round(float64(a.G) + (float64(b.G)-float64(a.G))*f)),
		B: uint8(math.Round(float64(a.B) + (float64(b.B)-float64(a.B))*f)),
		A: 0xFF,
	}
}

// paintDefaultFin draws the fin mark at the converged
// placeholder geometry — width 26% of the canvas, its
// top edge at 8% of the height, its right edge 7% from
// the canvas's right — in white at opacity .5, blended
// over the gradient. The outline is flattened from the
// SVG path and filled by 4×4-supersampled coverage, so
// the curves land smooth.
func paintDefaultFin(img *image.RGBA) {
	b := img.Bounds()
	w, h := float64(b.Dx()), float64(b.Dy())
	finW := 0.26 * w
	finH := finW * 48 / 64
	x0 := w - 0.07*w - finW
	y0 := 0.08 * h
	poly := flattenFinPath(finPathData)
	for i := range poly {
		poly[i] = imagePoint{
			x: x0 + poly[i].x/64*finW,
			y: y0 + poly[i].y/48*finH,
		}
	}
	// Only the fin's box can change; walk just it.
	minX, minY := int(x0), int(y0)
	maxX, maxY := int(math.Ceil(x0+finW)), int(math.Ceil(y0+finH))
	for y := minY; y < maxY && y < b.Dy(); y++ {
		for x := minX; x < maxX && x < b.Dx(); x++ {
			var inside int
			for sy := 0; sy < 4; sy++ {
				for sx := 0; sx < 4; sx++ {
					if pointInPolygon(float64(x)+(float64(sx)+0.5)/4, float64(y)+(float64(sy)+0.5)/4, poly) {
						inside++
					}
				}
			}
			if inside == 0 {
				continue
			}
			a := 0.5 * float64(inside) / 16
			c := img.RGBAAt(x, y)
			img.SetRGBA(x, y, color.RGBA{
				R: uint8(float64(c.R) + (255-float64(c.R))*a),
				G: uint8(float64(c.G) + (255-float64(c.G))*a),
				B: uint8(float64(c.B) + (255-float64(c.B))*a),
				A: 0xFF,
			})
		}
	}
}

type imagePoint struct{ x, y float64 }

// flattenFinPath flattens an SVG path of the fin's
// command set (M/c/s/Z, absolute and relative) into a
// polygon: cubic segments subdivided, smooth-cubic
// control points reflected, the close explicit. It is
// a renderer for the one house path, not a general SVG
// engine — the commands the mark uses are the commands
// it speaks.
func flattenFinPath(data string) []imagePoint {
	var tokens []string
	for i := 0; i < len(data); {
		c := data[i]
		switch {
		case c == ' ' || c == ',' || c == '\t' || c == '\n':
			i++
		case (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z'):
			tokens = append(tokens, data[i:i+1])
			i++
		default: // a number: sign, digits, dots
			j := i
			if data[j] == '-' || data[j] == '+' {
				j++
			}
			seenDot := false
			for j < len(data) {
				d := data[j]
				if d >= '0' && d <= '9' {
					j++
				} else if d == '.' && !seenDot {
					seenDot = true
					j++
				} else {
					break
				}
			}
			tokens = append(tokens, data[i:j])
			i = j
		}
	}
	num := func(s string) float64 {
		v, _ := strconv.ParseFloat(s, 64)
		return v
	}

	var poly []imagePoint
	var cur, start, prevC2 imagePoint
	havePrevC2 := false
	cmd := byte(0)
	i := 0
	for i < len(tokens) {
		if len(tokens[i]) == 1 && (tokens[i][0] < '0' || tokens[i][0] > '9') && tokens[i][0] != '-' && tokens[i][0] != '+' && tokens[i][0] != '.' {
			cmd = tokens[i][0]
			i++
			if cmd == 'Z' || cmd == 'z' {
				poly = append(poly, start)
				cur = start
				havePrevC2 = false
			}
			continue
		}
		switch cmd {
		case 'M', 'm':
			x, y := num(tokens[i]), num(tokens[i+1])
			i += 2
			if cmd == 'm' {
				x, y = x+cur.x, y+cur.y
			}
			cur, start = imagePoint{x, y}, imagePoint{x, y}
			poly = append(poly, cur)
			if cmd == 'M' {
				cmd = 'L'
			} else {
				cmd = 'l'
			}
			havePrevC2 = false
		case 'L', 'l':
			x, y := num(tokens[i]), num(tokens[i+1])
			i += 2
			if cmd == 'l' {
				x, y = x+cur.x, y+cur.y
			}
			cur = imagePoint{x, y}
			poly = append(poly, cur)
			havePrevC2 = false
		case 'C', 'c':
			x1, y1 := num(tokens[i]), num(tokens[i+1])
			x2, y2 := num(tokens[i+2]), num(tokens[i+3])
			x3, y3 := num(tokens[i+4]), num(tokens[i+5])
			i += 6
			if cmd == 'c' {
				x1, y1 = x1+cur.x, y1+cur.y
				x2, y2 = x2+cur.x, y2+cur.y
				x3, y3 = x3+cur.x, y3+cur.y
			}
			poly = appendCubic(poly, cur, imagePoint{x1, y1}, imagePoint{x2, y2}, imagePoint{x3, y3})
			prevC2, havePrevC2 = imagePoint{x2, y2}, true
			cur = imagePoint{x3, y3}
		case 'S', 's':
			x2, y2 := num(tokens[i]), num(tokens[i+1])
			x3, y3 := num(tokens[i+2]), num(tokens[i+3])
			i += 4
			if cmd == 's' {
				x2, y2 = x2+cur.x, y2+cur.y
				x3, y3 = x3+cur.x, y3+cur.y
			}
			c1 := cur
			if havePrevC2 {
				c1 = imagePoint{2*cur.x - prevC2.x, 2*cur.y - prevC2.y}
			}
			poly = appendCubic(poly, cur, c1, imagePoint{x2, y2}, imagePoint{x3, y3})
			prevC2, havePrevC2 = imagePoint{x2, y2}, true
			cur = imagePoint{x3, y3}
		default:
			i++
		}
	}
	return poly
}

// appendCubic appends a cubic Bézier's subdivided
// points (its start is already the polygon's tail).
func appendCubic(poly []imagePoint, p0, p1, p2, p3 imagePoint) []imagePoint {
	const steps = 24
	for k := 1; k <= steps; k++ {
		t := float64(k) / steps
		u := 1 - t
		poly = append(poly, imagePoint{
			x: u*u*u*p0.x + 3*u*u*t*p1.x + 3*u*t*t*p2.x + t*t*t*p3.x,
			y: u*u*u*p0.y + 3*u*u*t*p1.y + 3*u*t*t*p2.y + t*t*t*p3.y,
		})
	}
	return poly
}

// pointInPolygon is the even-odd ray cast; the fin is
// a single simple contour, where even-odd and nonzero
// agree.
func pointInPolygon(x, y float64, poly []imagePoint) bool {
	inside := false
	j := len(poly) - 1
	for i := 0; i < len(poly); i++ {
		xi, yi := poly[i].x, poly[i].y
		xj, yj := poly[j].x, poly[j].y
		if (yi > y) != (yj > y) && x < (xj-xi)*(y-yi)/(yj-yi)+xi {
			inside = !inside
		}
		j = i
	}
	return inside
}
