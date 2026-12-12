package webui

import (
	"strings"
	"testing"

	"gofin/internal/model"
)

// Phase 2cr (WO 052) — the web face's badge row: the
// audio mark, then codec, resolution, channels;
// nothing at all without facts. SYMBOL STANDARD
// (Nov 28, ecosystem-wide): the badge choice
// collapses to FAMILY — any Dolby format (Atmos,
// Digital Plus, Digital, TrueHD incl. plain TrueHD)
// draws ONLY the double-D symbol extracted from the
// genuine Atmos artwork; any DTS format draws ONLY
// the current lowercase dts wordmark. Tier lockups
// are out, and no row may carry a <text> element —
// the marks are sourced paths, never re-typed.

func badgeItem(ti *model.TechInfo) *model.Item {
	return &model.Item{ID: "x", Name: "X", Type: model.KindMovie, TechInfo: ti}
}

// The two marks, by their viewBoxes: the double-D
// cropped tight to the symbol in File:Dolby Atmos
// (logo).svg, and File:DTS (2020).svg whole.
const (
	dolbySymbolViewBox = `viewBox="0 0 17.088 12.017"`
	dtsViewBox         = `viewBox="0 0 344.61862 135.127"`
	atmosLockupViewBox = `viewBox="0 0 110.7599945 15.6427517"` // retired — must never render
)

func TestBadgesHTMLAtmos(t *testing.T) {
	html := string(badgesHTML(badgeItem(&model.TechInfo{
		VideoCodec: "HEVC", Resolution: "4K", AudioTier: "Atmos", Channels: "5.1",
	})))
	for _, want := range []string{`class="badge-row"`, `class="badge-logo badge-dolby"`, dolbySymbolViewBox, ">HEVC<", ">4K<", ">5.1<"} {
		if !strings.Contains(html, want) {
			t.Errorf("Atmos badge row missing %q in %s", want, html)
		}
	}
	if strings.Contains(html, atmosLockupViewBox) {
		t.Errorf("Atmos badge row carries the retired lockup — symbol only: %s", html)
	}
	if strings.Contains(html, "<text") {
		t.Errorf("Atmos badge row carries a text element — the mark must be the sourced paths: %s", html)
	}
	// Order per the mock: mark, codec, resolution, channels.
	iLogo := strings.Index(html, "badge-logo")
	iCodec := strings.Index(html, ">HEVC<")
	iRes := strings.Index(html, ">4K<")
	iCh := strings.Index(html, ">5.1<")
	if !(iLogo < iCodec && iCodec < iRes && iRes < iCh) {
		t.Errorf("badge order wrong: logo %d codec %d res %d ch %d", iLogo, iCodec, iRes, iCh)
	}
}

func TestBadgesHTMLFamilies(t *testing.T) {
	// Every Dolby tier draws the one double-D; the
	// tier itself never reaches the row.
	for _, tier := range []string{"Atmos", "DolbyDigitalPlus", "DolbyDigital"} {
		html := string(badgesHTML(badgeItem(&model.TechInfo{AudioTier: tier, Channels: "5.1"})))
		if !strings.Contains(html, dolbySymbolViewBox) || !strings.Contains(html, `class="badge-logo badge-dolby"`) {
			t.Errorf("Dolby tier %s: missing the double-D symbol in %s", tier, html)
		}
		if strings.Contains(html, "<text") {
			t.Errorf("Dolby tier %s: badge row carries a text element — marks are sourced paths", tier)
		}
	}
	// Plain TrueHD: the tier ladder names no tier, but
	// the family is Dolby — the double-D stands.
	html := string(badgesHTML(badgeItem(&model.TechInfo{
		VideoCodec: "HEVC", Resolution: "4K", AudioFamily: "Dolby", Channels: "7.1",
	})))
	if !strings.Contains(html, dolbySymbolViewBox) {
		t.Errorf("plain TrueHD badge missing the double-D symbol: %s", html)
	}
	// Every DTS format draws the one dts wordmark —
	// DTS-HD claims no lockup of its own.
	for _, tier := range []string{"DTSHD", "DTS"} {
		html := string(badgesHTML(badgeItem(&model.TechInfo{AudioTier: tier, Channels: "5.1"})))
		if !strings.Contains(html, dtsViewBox) || !strings.Contains(html, `class="badge-logo badge-dts"`) {
			t.Errorf("DTS tier %s: missing the dts wordmark in %s", tier, html)
		}
		if strings.Contains(html, "<text") {
			t.Errorf("DTS tier %s: badge row carries a text element — marks are sourced paths", tier)
		}
	}
}

func TestBadgesHTMLNoLogoTier(t *testing.T) {
	// AAC & friends: no mark, the channels stand as the
	// row's only audio fact.
	html := string(badgesHTML(badgeItem(&model.TechInfo{
		VideoCodec: "AVC", Resolution: "HD", Channels: "2.0",
	})))
	if strings.Contains(html, "badge-logo") {
		t.Errorf("unbadged family drew a mark: %s", html)
	}
	for _, want := range []string{">AVC<", ">HD<", ">2.0<"} {
		if !strings.Contains(html, want) {
			t.Errorf("no-mark badge row missing %q in %s", want, html)
		}
	}
}

func TestBadgesHTMLEmpty(t *testing.T) {
	if got := badgesHTML(&model.Item{ID: "x"}); got != "" {
		t.Errorf("no TechInfo: got %q, want empty", got)
	}
	if got := badgesHTML(badgeItem(&model.TechInfo{})); got != "" {
		t.Errorf("empty TechInfo: got %q, want empty", got)
	}
	if got := badgesHTML(nil); got != "" {
		t.Errorf("nil item: got %q, want empty", got)
	}
}
