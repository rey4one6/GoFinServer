package webui

import (
	"html/template"
	"strings"

	"gofin/internal/catalog"
	"gofin/internal/model"
	"gofin/internal/techfacts"
)

// attachTechFacts returns the items with their tech
// facts attached (probed on demand by the techfacts
// package) — the copies the browse and item templates
// render badge rows from. The stored items are never
// mutated.
func attachTechFacts(store *catalog.Store, items []*model.Item) []*model.Item {
	out := make([]*model.Item, len(items))
	for i, it := range items {
		out[i] = techfacts.Attach(store, it)
	}
	return out
}

// Phase 2cr (WO 052) — the under-poster badge row. Where
// the browse pane and the item page used to repeat the
// focused item's title / year · duration · genre · ★
// rating under its poster, the row now carries the item's
// tech facts: the real audio logo (Dolby / dts), the
// video codec's proper name, the resolution tier and the
// channel layout — white on the GoFin blue, no chips, no
// boxes, per the approved mock. The facts are the
// DTO's TechInfo (probed from the file by the techfacts
// package); the title text lives on the list side only
// now.
//
// The logo renditions are embedded here once for the
// web face; the TV app's badgeRowHTML embeds the
// identical artwork (see the sourcing note at the logo
// constants below). Pure currentColor — the row's
// white — no background.

// The marks are the vendors' own artwork, not drawn
// here (WO 052 — "Don't invent — take from
// real sources"), under the SYMBOL STANDARD
// (Nov 28, ecosystem-wide, every face): one mark per
// family, symbol only. Any Dolby format shows ONLY
// the double-D symbol — extracted from the genuine
// Atmos artwork (Commons File:Dolby Atmos (logo).svg):
// that file's single path carries the symbol as two
// discrete subpaths ahead of the "Dolby" letterforms,
// and the two subpaths are embedded below character-
// for-character, the viewBox cropped tight to the
// symbol (x 0-17.088, y 0-12.017). Any DTS format shows
// ONLY the current lowercase dts wordmark (Commons
// File:DTS (2020).svg, from dts.com). Tier lockups —
// the Atmos / Digital Plus / Digital / DTS-HD words —
// are out. The TV app's badgeRowHTML embeds the
// identical strings.

const dolbySymbolSVG = `<svg class="badge-logo badge-dolby" viewBox="0 0 17.088 12.017" fill="currentColor" aria-hidden="true"><path d="M0,12.0169983h1.772995c3.3100128,0,6.006012-2.697998,6.006012-6.0039978c0-3.3089905-2.6959991-6.0079956-6.006012-6.0079956H0 V12.0169983z M17.0879974,0.0050049h-1.7709961c-3.3099976,0-6.0079956,2.6990051-6.0079956,6.0079956 c0,3.3059998,2.697998,6.0039978,6.0079956,6.0039978h1.7709961V0.0050049z"/></svg>`

const dtsLogoSVG = `<svg class="badge-logo badge-dts" viewBox="0 0 344.61862 135.127" fill="currentColor" aria-hidden="true"><g transform="translate(88.54177,-80.698349)" ><g transform="matrix(0.65880063,0,0,0.66141458,-548.71401,-86.308832)" ><path d="m 1183.1,403.5 -24.6,-24.6 c -3.2,-3.2 -5.2,-7.6 -5.2,-12.5 0,-9.8 7.9,-17.7 17.7,-17.7 h 12.2 c 4,0 7.2,-3.2 7.2,-7.2 v -13.3 h -101.5 c -17.2,0 -31.1,13.9 -31.1,31.1 0,8.6 3.5,16.3 9.1,22 l 24.6,24.6 c 3.2,3.2 5.2,7.6 5.2,12.5 0,9.8 -7.9,17.7 -17.7,17.7 h -38 c -15,0 -27.1,-12.1 -27.1,-27.1 v -60.2 h 23.3 c 4,0 7.2,-3.2 7.2,-7.2 V 328.3 H 1014 V 262 l -79.5,35 v 31.3 H 896 v -75.8 h -59 c -11.3,0 -20.5,9.2 -20.5,20.5 v 55.3 H 774 c -44.4,0 -75.5,24.1 -75.5,64.2 0,35.9 36.5,64.2 75.6,64.2 H 869 c 15,0 27.1,-12.1 27.1,-27.1 v -80.7 h 38.5 c 0,0 0,41.6 0,52.5 0,29.7 18,55.4 54.6,55.4 h 172.1 c 17.2,0 31.1,-13.9 31.1,-31.1 -0.2,-8.9 -3.6,-16.6 -9.3,-22.2 z m -366.7,28 c 0,2.5 -2,4.4 -4.4,4.4 h -2.7 c -27.6,0 -37.8,-19 -38,-43.7 0.3,-25.5 10.9,-43.7 38,-43.7 0,0 7.2,0 7.2,0 v 83 z" /><g ><path d="m 1213.6,447.2 c 1.5,-0.4 2.5,-1.5 2.5,-3.2 v -0.1 c 0,-0.9 -0.3,-1.7 -0.9,-2.2 -0.7,-0.7 -1.8,-1.2 -3.3,-1.2 h -4.8 v 10.7 h 2 v -3.7 h 2.2 0.1 l 2.6,3.7 h 2.4 z m -4.3,-1.4 v -3.4 h 2.7 c 1.3,0 2.1,0.6 2.1,1.7 v 0.1 c 0,1 -0.8,1.7 -2.1,1.7 h -2.7 z" /><path d="m 1211.4,436 c -5.8,0 -10.3,4.7 -10.3,10.3 v 0.1 c 0,5.6 4.5,10.2 10.2,10.2 5.8,0 10.3,-4.7 10.3,-10.3 v -0.1 c 0,-5.6 -4.5,-10.2 -10.2,-10.2 z m 8.6,10.2 c 0,4.8 -3.7,8.7 -8.7,8.7 -4.9,0 -8.6,-3.9 -8.6,-8.7 v -0.1 c 0,-4.8 3.7,-8.7 8.7,-8.7 4.9,0.1 8.6,4 8.6,8.8 z" /></g></g></g></svg>`

// audioLogo returns the row's mark for a TechInfo:
// the FAMILY decides, never the tier — the Dolby
// family (every Dolby tier, and plain TrueHD, whose
// tier the ladder leaves unnamed) draws the double-D;
// the DTS family draws the dts wordmark; anything
// else (AAC & friends) draws none.
func audioLogo(ti *model.TechInfo) string {
	switch techfacts.AudioFamilyOf(ti) {
	case techfacts.FamilyDolby:
		return dolbySymbolSVG
	case techfacts.FamilyDTS:
		return dtsLogoSVG
	}
	return ""
}

// badgesHTML renders the item's whole badge row, or ""
// when the item carries no provable facts. Element
// order per the mock: logo, codec, resolution, channels.
func badgesHTML(it *model.Item) template.HTML {
	if it == nil || it.TechInfo == nil {
		return ""
	}
	ti := it.TechInfo
	var parts []string
	if logo := audioLogo(ti); logo != "" {
		parts = append(parts, logo)
	}
	for _, txt := range []string{ti.VideoCodec, ti.Resolution, ti.Channels} {
		if txt != "" {
			parts = append(parts, `<span class="badge-txt">`+txt+`</span>`)
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return template.HTML(`<span class="badge-row">` + strings.Join(parts, "") + `</span>`)
}
