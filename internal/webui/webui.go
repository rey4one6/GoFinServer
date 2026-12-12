// Package webui is GoFin's built-in web interface, served by the
// binary itself — the stand-in for Jellyfin's web client. Plain
// server-rendered pages: browse libraries, open an item, play video
// in an HTML5 player, and edit server settings. Deliberately simple:
// no carousels, no dashboards.
package webui

import (
	"embed"
	"fmt"
	"html/template"
	"io/fs"
	"net/http"
	"net/url"
	"path"
	"strings"
	"unicode"

	"gofin/internal/auth"
	"gofin/internal/catalog"
	"gofin/internal/config"
	"gofin/internal/model"
	"gofin/internal/techfacts"
)

//go:embed templates
var templatesFS embed.FS

// logoSVG is the canonical GoFin mark — the shark fin silhouette
// from the approved Look Preview — kept as a standalone asset in
// static/logo.svg and rendered into every page header from these
// same bytes, so the file and the header can never drift apart.
//
//go:embed static/logo.svg
var logoSVG string

// staticFS carries every file under static/ — the logo and,
// since Phase 2l, the embedded Source Sans 3 typeface
// (static/fonts/*.woff2, latin subset, weights 300/400/600/700).
// The binary ships its own face: no runtime CDN dependency,
// so LAN clients render the skin's typeface even offline.
//
//go:embed static
var staticFS embed.FS

// StaticHandler serves the embedded static assets at
// /static/{path...} — e.g. /static/fonts/source-sans-3-latin-400-normal.woff2,
// referenced by the @font-face rules in the base styles.
func StaticHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		name := path.Clean("/" + r.PathValue("path"))
		if name == "/" || strings.Contains(name, "..") {
			http.NotFound(w, r)
			return
		}
		data, err := fs.ReadFile(staticFS, "static"+name)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		switch path.Ext(name) {
		case ".woff2":
			w.Header().Set("Content-Type", "font/woff2")
		case ".svg":
			w.Header().Set("Content-Type", "image/svg+xml")
		case ".png":
			w.Header().Set("Content-Type", "image/png")
		case ".json":
			// The one JSON asset is the web app
			// manifest (Phase 2bj).
			w.Header().Set("Content-Type", "application/manifest+json")
		default:
			w.Header().Set("Content-Type", "application/octet-stream")
		}
		w.Header().Set("Cache-Control", "public, max-age=86400")
		_, _ = w.Write(data)
	}
}

// itemPoster is posterurl in its item-alone form: the item's
// own primary-image URL, asked at the standard poster
// rendition (500×750, the exact 2:3 canvas the server
// conforms onto — WO 051; the TV app has asked for exactly
// this since Phase 2cd, where these faces once downloaded
// print-resolution posters and cropped them client-side).
//
// Since Phase 2cp the URL is asked unconditionally: the
// server answers EVERY Primary request — the item's art
// when it has any, and the default GoFin poster (the one
// branded placeholder, rendered server-side) when it has
// none — so no face needs a placeholder of its own for a
// poster slot, and every face shows the identical
// fallback. "" survives only for a nil item.
func itemPoster(it *model.Item) string {
	if it == nil {
		return ""
	}
	return "/Items/" + it.ID + "/Images/Primary?maxWidth=500&maxHeight=750"
}

// episodeFamily resolves an episode's season and series
// items from the store (the season by SeasonID, falling
// back to ParentID; the series by SeriesID, falling back
// to the season's parent). Either may be nil.
func episodeFamily(store *catalog.Store, it *model.Item) (season, series *model.Item) {
	if s, ok := store.Get(it.SeasonID); ok && s.Type == model.KindSeason {
		season = s
	} else if s, ok := store.Get(it.ParentID); ok && s.Type == model.KindSeason {
		season = s
	}
	seriesID := it.SeriesID
	if seriesID == "" && season != nil {
		seriesID = season.ParentID
	}
	if p, ok := store.Get(seriesID); ok && p.Type == model.KindSeries {
		series = p
	}
	return season, series
}

// storePoster is posterurl with the catalog in reach, and it
// is where an episode's poster is decided (Phase 2ad): an
// episode shows its SEASON's cover art, never its own still
// or chapter capture — the stills are inconsistent grabs
// from inside the episode, and a season of them reads as
// noise next to the one composed cover. The chain walks the
// season first, then the series (a season with no art of its
// own borrows the show's), and only then the family's bare
// slot — whose serve is the server's default poster (Phase
// 2cp) — rather than ever falling back to the episode's own
// image. Everything that is not an episode keeps its own
// art, exactly as before. The catalog data is untouched:
// the episode keeps its still in the API and on disk; only
// this display resolution changes.
func storePoster(store *catalog.Store) func(*model.Item) string {
	return func(it *model.Item) string {
		if it == nil || it.Type != model.KindEpisode {
			return itemPoster(it)
		}
		season, series := episodeFamily(store, it)
		// The art chain, as Phase 2ad built it: the
		// season's own cover first, then the series'
		// art — real art wherever the family has it.
		if season != nil && season.HasImage(model.ImagePrimary) {
			return itemPoster(season)
		}
		if series != nil && series.HasImage(model.ImagePrimary) {
			return itemPoster(series)
		}
		// The chain's bottom (Phase 2cp): the family's
		// own slot. A Primary request for an art-less
		// season (or series) is answered by the server
		// with the default poster, so a bare family
		// wears the one branded placeholder on every
		// face instead of each face's typographic one.
		// The episode's own still is still never the
		// fallback: the episode's URL is asked only
		// when it has no Primary of its own to serve —
		// an orphan episode carrying a still, with no
		// season or series in the store at all, keeps
		// the template placeholder.
		if season != nil {
			return itemPoster(season)
		}
		if series != nil {
			return itemPoster(series)
		}
		if !it.HasImage(model.ImagePrimary) {
			return itemPoster(it)
		}
		return ""
	}
}

// storePanePoster is paneposter with the catalog in reach:
// the picture the series page's pane shows for a focused
// episode (Phase 2ar). The wide pane built at
// the episodes level (Phase 2ak) exists, in the spec's words, FOR
// the chapter art to fit — so at that level the pane shows
// the focused episode's own chapter capture, the still the
// scanner and the thumbnail pass (Phase 2an) record as its
// Primary image. The fallback chain is the display chain
// of Phase 2ad, walked after the episode's own still: the
// season's cover, then the series' art, then — since
// Phase 2cp — the episode's own capture slot, whose serve
// for a capture-less episode is the server's default
// capture (the default poster composition on the 640×360
// canvas). The order is unchanged; only the bottom is
// new, and it is the server's one placeholder rather
// than the pane's typographic tile. Only the pane reads
// this resolution; the episode ROW keeps posterurl (the
// season's cover) exactly as Phase 2ad built it, and the
// catalog data is untouched.
func storePanePoster(store *catalog.Store) func(*model.Item) string {
	return func(it *model.Item) string {
		if it == nil || it.Type != model.KindEpisode {
			return itemPoster(it)
		}
		if it.HasImage(model.ImageThumb) {
			// WO 051: the pane shows the episode's own
			// capture, so it asks for the capture
			// standard — the exact 640×360 canvas the
			// server conforms the still onto — not the
			// poster rendition of the still.
			return "/Items/" + it.ID + "/Images/Thumb?maxWidth=640&maxHeight=360"
		}
		if it.HasImage(model.ImagePrimary) {
			return itemPoster(it)
		}
		season, series := episodeFamily(store, it)
		if season != nil && season.HasImage(model.ImagePrimary) {
			return itemPoster(season)
		}
		if series != nil && series.HasImage(model.ImagePrimary) {
			return itemPoster(series)
		}
		// The chain's bottom: the episode's capture
		// slot itself, at the capture standard — the
		// server answers it with the default capture.
		return "/Items/" + it.ID + "/Images/Thumb?maxWidth=640&maxHeight=360"
	}
}

// templateFuncs builds the pages' function map around the
// given posterurl and paneposter implementations (see
// itemPoster, storePoster and storePanePoster).
func templateFuncs(poster, panePoster func(*model.Item) string) template.FuncMap {
	return template.FuncMap{
		"runtime": func(ticks int64) string {
			if ticks <= 0 {
				return ""
			}
			totalMin := int(model.DurationFromTicks(ticks).Minutes())
			h, m := totalMin/60, totalMin%60
			if h > 0 {
				return fmt.Sprintf("%dh %dm", h, m)
			}
			return fmt.Sprintf("%dm", m)
		},
		"streamurl": func(it *model.Item) string {
			return "/Videos/" + it.ID + "/stream?static=true"
		},
		"deref": func(p *int) int {
			if p == nil {
				return 0
			}
			return *p
		},
		// derefbool reads a *bool (the user's Likes) as a
		// plain bool; nil reads false. Callers that must
		// tell nil from false guard with the pointer
		// itself first (Phase 2aj's thumb state).
		"derefbool": func(p *bool) bool {
			return p != nil && *p
		},
		// posterurl returns the primary-image URL for an item.
		// Since Phase 2cp the server answers every such
		// request — real art or the default poster — so a
		// poster slot always has a picture and the templates'
		// typographic placeholder arms stand retired (they
		// remain only for the helper's "" corners: a nil
		// item, and storePoster's orphan-with-a-still).
		// The implementation is the map's parameter:
		// item-alone for the settings pages, store-aware
		// for the browse pages (Phase 2ad).
		// badges renders the item's under-poster badge row
		// (Phase 2cr — see badges.go): the audio logo, the
		// codec's proper name, the resolution tier and the
		// channels, from the item's probed TechInfo.
		"badges": func(it *model.Item) template.HTML {
			return badgesHTML(it)
		},
		"posterurl": poster,
		// paneposter returns the picture the series page's
		// pane shows for a focused episode (Phase 2ar — see
		// storePanePoster); since Phase 2cp its chain
		// bottoms at the default capture, so it likewise
		// always names a picture.
		"paneposter": panePoster,
		// backdropurl returns the backdrop-image URL for an item, or
		// "" when the item has no backdrop.
		"backdropurl": func(it *model.Item) string {
			if it != nil && it.HasImage(model.ImageBackdrop) {
				return "/Items/" + it.ID + "/Images/Backdrop"
			}
			return ""
		},
		// rating formats a community rating with one decimal, or ""
		// when there is no rating (0).
		"rating": func(r float64) string {
			if r == 0 {
				return ""
			}
			return fmt.Sprintf("%.1f", r)
		},
		"join": func(sep string, elems []string) string {
			return strings.Join(elems, sep)
		},
		// initial returns the first rune of a name, uppercased — used
		// for the typographic placeholder on cards with no artwork.
		"initial": func(name string) string {
			for _, r := range name {
				return string(unicode.ToUpper(r))
			}
			return "?"
		},
		// logo renders the shark fin mark inline. It uses currentColor,
		// so it takes the header's colour (white in the dark theme, per
		// the preview).
		"logo": func() template.HTML {
			return template.HTML(logoSVG)
		},
		// specs renders an item's tech lines for the item
		// page's left pane (Phase 2aj), in the OSMC tour
		// frames' own shape: the video line (codec •
		// resolution tier (height) • aspect), the audio
		// line (codec + channel layout), the runtime —
		// each line present only when the probe recorded
		// its facts. In the spec's words: the left pane holds
		// "the poster with the title under and the codec
		// as well as the resolution".
		"specs": itemSpecs,
	}
}

// codecDisplay names a probed codec the way a player
// would print it; unmapped codecs ride through uppercased.
func codecDisplay(codec string) string {
	switch strings.ToLower(codec) {
	case "h264":
		return "H.264"
	case "hevc":
		return "HEVC"
	case "vc1":
		return "VC1"
	case "mpeg2video":
		return "MPEG-2"
	case "mpeg4":
		return "MPEG-4"
	case "av1":
		return "AV1"
	case "vp9":
		return "VP9"
	case "aac":
		return "AAC"
	case "ac3":
		return "AC-3"
	case "eac3":
		return "E-AC-3"
	case "dts":
		return "DTS"
	case "truehd":
		return "TrueHD"
	case "flac":
		return "FLAC"
	case "mp3":
		return "MP3"
	case "opus":
		return "Opus"
	case "vorbis":
		return "Vorbis"
	}
	return strings.ToUpper(codec)
}

// itemSpecs builds the left pane's lines under the badge
// row (see the "specs" template func). The duration is the
// only line left (Nov 28): the video line (codec,
// resolution tier, aspect) and the audio line (codec,
// channels) duplicated what the badges already say —
// HEVC · 4K · 5.1 beside the family mark — so both are
// gone. End state of the rail: poster, badge row, duration.
func itemSpecs(it *model.Item) []string {
	if it == nil {
		return nil
	}
	var lines []string
	if it.RunTimeTicks > 0 {
		totalMin := int(model.DurationFromTicks(it.RunTimeTicks).Minutes())
		if totalMin >= 60 {
			lines = append(lines, fmt.Sprintf("%dh %dm", totalMin/60, totalMin%60))
		} else if totalMin > 0 {
			lines = append(lines, fmt.Sprintf("%dm", totalMin))
		}
	}
	return lines
}

// tmpl serves the pages that never resolve posters through
// the catalog (settings), with the item-alone posterurl;
// paneposter rides the same binding there — the settings
// pages render no episode rows for it to resolve.
var tmpl = template.Must(template.New("").Funcs(templateFuncs(itemPoster, itemPoster)).ParseFS(templatesFS, "templates/*.html"))

// pageTemplate parses the page templates with posterurl
// bound to the catalog (Phase 2ad — see storePoster) and
// paneposter bound alongside it (Phase 2ar — see
// storePanePoster). The browse handlers build it from the
// same store they serve, so an episode's poster resolves
// through its family.
func pageTemplate(store *catalog.Store) *template.Template {
	return template.Must(template.New("").Funcs(templateFuncs(storePoster(store), storePanePoster(store))).ParseFS(templatesFS, "templates/*.html"))
}

// pageSettings returns the current settings with sane defaults filled
// in for any zero values, so templates always get a usable server
// name, theme and accent.
func pageSettings(cfg *config.Store) config.Settings {
	s := config.Settings{ServerName: "GoFin", Theme: "dark", Accent: "#00C8FF"}
	if cfg == nil {
		return s
	}
	got := cfg.Get()
	if got.ServerName != "" {
		s.ServerName = got.ServerName
	}
	if got.Theme != "" {
		s.Theme = got.Theme
	}
	if got.Accent != "" {
		s.Accent = got.Accent
	}
	return s
}

// themeData is the template data every page shares.
func themeData(cfg *config.Store) map[string]any {
	s := pageSettings(cfg)
	return map[string]any{
		"ServerName": s.ServerName,
		"Theme":      s.Theme,
		"Accent":     s.Accent,
		// template.URL so html/template's URL filter lets the
		// data: URI through into the link href.
		"Favicon": template.URL("/static/icon-192-v2.png"),
	}
}

// topLevel returns a library's browsable top-level titles —
// movies and series, in the catalog's name order. Episodes never
// appear at top level.
func topLevel(store *catalog.Store, libID string) []*model.Item {
	var top []*model.Item
	for _, c := range store.Children(libID) {
		if c.Type == model.KindMovie || c.Type == model.KindSeries {
			top = append(top, c)
		}
	}
	return top
}

// homePreview is one library's home-page preview set (Phase 2j):
// the library itself plus up to five of its top-level titles, in
// the catalog's name order (three until Phase 2tv — the TV face's
// five-across shelf is the reason for five; the wide faces show
// the first three and keep the rest for the TV shelf, the phone
// shows two, each behind its own display rule). Every library's set renders into the
// home page; the menu driver shows the focused library's set and
// hides the rest, so scrolling the menu previews each library's
// content before Enter opens it. Key matches the menu row's
// data-preview attribute; First marks the set visible on load.
type homePreview struct {
	Key     string
	Library *model.Item
	Items   []*model.Item
	First   bool
}

// homePreviews builds the preview sets for the home page, one per
// library in menu (config) order.
func homePreviews(store *catalog.Store, libs []*model.Item) []homePreview {
	previews := make([]homePreview, 0, len(libs))
	for i, lib := range libs {
		items := topLevel(store, lib.ID)
		if len(items) > 5 {
			items = items[:5]
		}
		previews = append(previews, homePreview{
			Key:     "lib-" + lib.ID,
			Library: lib,
			Items:   items,
			First:   i == 0,
		})
	}
	return previews
}

// HomeHandler renders the home page: a menu of the libraries
// (Phase 2g — pick one and browse inside it), with the focused
// library's preview beside it (Phase 2j — every library's
// preview set renders server-side and the menu driver swaps
// which one is visible as focus moves). With ?q= it renders the
// global search results instead, as before.
// noCachePage marks a rendered page response
// no-cache (Phase 2bs): the pages carry the
// whole UI — styles and scripts ride inline —
// and they were served with no Cache-Control
// at all, so a browser could keep rendering a
// page it fetched under an older build (an
// open tab pressing Play again never sees a
// fix). no-cache still lets the browser store
// the page; it must revalidate before reuse,
// and with no validators sent, revalidation
// means a fresh fetch. Static assets keep
// their long cache (StaticHandler) — they
// are not the UI's code path.
func noCachePage(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "no-cache")
}

func HomeHandler(store *catalog.Store, cfg *config.Store) http.HandlerFunc {
	return HomeHandlerWithUserData(store, cfg, nil, nil)
}

// HomeHandlerWithUserData is HomeHandler with the
// per-user funcs the iPhone home's Continue Watching
// row reads (WO 056): the same wiring the Continue
// Watching page gets. Nil funcs leave the row empty.
func HomeHandlerWithUserData(store *catalog.Store, cfg *config.Store, userData UserDataFunc, resume ResumeFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		noCachePage(w)
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		search := r.URL.Query().Get("q")
		var results []*model.Item
		if search != "" {
			res := store.Query(catalog.Query{SearchTerm: search, Recursive: true, SortBy: "SortName"})
			for _, it := range res.Items {
				if it.Type == model.KindMovie || it.Type == model.KindEpisode || it.Type == model.KindSeries {
					results = append(results, it)
				}
			}
		}
		data := themeData(cfg)
		data["Search"] = search
		data["Results"] = attachTechFacts(store, results)
		if search == "" {
			libs := store.Libraries()
			data["Libraries"] = libs
			data["Previews"] = homePreviews(store, libs)
		}
		// Phase 2az: the iPhone door renders the iPhone
		// home — brand row, search, the libraries as full
		// rows, the tab bar — from the same facts.
		if IPhoneFace(r) {
			idata := themeData(cfg)
			idata["Search"] = search
			idata["Tabs"] = iphoneTabsFor(store, "home")
			if search != "" {
				idata["Results"] = iphoneCards(results)
			} else {
				idata["Libraries"] = iphoneLibraries(store, store.Libraries())
				idata["ContinueWatching"] = iphoneUnfinishedRows(store, userData, resume)
				userName := config.Defaults().UserName
				if cfg != nil && cfg.Get().UserName != "" {
					userName = cfg.Get().UserName
				}
				idata["UserID"] = auth.UserID(userName)
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_ = iphonePageTemplate(store).ExecuteTemplate(w, "home.html", idata)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_ = pageTemplate(store).ExecuteTemplate(w, "home.html", data)
	}
}

// LibraryHandler renders one library's browse page: the Viewtype
// 51 list that used to be a section of the home page, now on its
// own page per library (Phase 2g). Anything that is not a library
// (CollectionFolder) is a 404; an empty library is a calm 200.
func LibraryHandler(store *catalog.Store, cfg *config.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		noCachePage(w)
		lib, ok := store.Get(r.PathValue("libraryId"))
		if !ok || lib.Type != model.KindCollectionFolder {
			http.NotFound(w, r)
			return
		}
		items := topLevel(store, lib.ID)
		data := themeData(cfg)
		data["Library"] = lib
		data["Items"] = attachTechFacts(store, items)
		// Phase 2az: the iPhone door renders the preview's
		// library view — the full-width poster grid under
		// the brand row and the live search, no left pane.
		if IPhoneFace(r) {
			idata := themeData(cfg)
			idata["Library"] = lib
			idata["Items"] = iphoneCards(items)
			idata["Tabs"] = iphoneTabsFor(store, iphoneTabForLibrary(store, lib))
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_ = iphonePageTemplate(store).ExecuteTemplate(w, "library.html", idata)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_ = pageTemplate(store).ExecuteTemplate(w, "library.html", data)
	}
}

// ItemUserData is the slice of the one user's per-item data
// the item page renders (Phase 2aj): the standing resume
// point and its played flag (the Resume control shows when
// a point stands on an unplayed item — the same rule the
// API's resume list uses), and the user's thumbs (Likes:
// true up, false down, nil neither).
type ItemUserData struct {
	PlaybackPositionTicks int64
	Played                bool
	Likes                 *bool
}

// UserDataFunc reads one item's ItemUserData. The server
// wires it to its per-user store; a nil func renders every
// item untouched (no resume point, no thumbs).
type UserDataFunc func(itemID string) ItemUserData

// subTrack is one embedded subtitle stream of an item, as
// the item page's Subtitles menu lists it: the file-level
// stream index (the extraction route's key), a display
// label, and whether the web player can actually show it
// (text codecs extract to WebVTT; bitmap tracks cannot —
// the server's subtitleExtractable is the authority, this
// list mirrors it for the menu's disabled state).
type subTrack struct {
	Index       int
	Label       string
	Language    string
	Extractable bool
}

var textSubtitleCodecs = map[string]bool{
	"subrip": true, "srt": true, "ass": true, "ssa": true,
	"mov_text": true, "tx3g": true, "webvtt": true, "text": true,
}

// subtitleTracks lists an item's embedded subtitle streams
// from its (single) media source's probe.
func subtitleTracks(it *model.Item) []subTrack {
	if it == nil || len(it.MediaSources) == 0 {
		return nil
	}
	var out []subTrack
	for _, st := range it.MediaSources[0].MediaStreams {
		if st.Type != "Subtitle" {
			continue
		}
		label := subtitleLanguageName(st.Language)
		if label == "" {
			label = fmt.Sprintf("Track %d", st.Index)
		}
		if st.IsDefault {
			label += " (default)"
		}
		out = append(out, subTrack{
			Index:       st.Index,
			Label:       label,
			Language:    st.Language,
			Extractable: textSubtitleCodecs[strings.ToLower(st.Codec)],
		})
	}
	return out
}

// subtitleLanguageName names the common ISO codes the
// probe records; anything else rides through as-is.
func subtitleLanguageName(code string) string {
	switch strings.ToLower(code) {
	case "eng":
		return "English"
	case "spa":
		return "Spanish"
	case "fra", "fre":
		return "French"
	case "deu", "ger":
		return "German"
	case "jpn":
		return "Japanese"
	case "kor":
		return "Korean"
	case "zho", "chi":
		return "Chinese"
	case "por":
		return "Portuguese"
	case "ita":
		return "Italian"
	case "rus":
		return "Russian"
	case "und", "":
		return ""
	}
	return code
}

// seasonGroup is one season of a series page with its episodes
// (Phase 2ah): the series page's two-pane browser renders the
// seasons as the first list level and every season's episodes
// as a swappable second level, all server-side — Enter on a
// season swaps the pane to its episodes in place, the way the
// home previews render every set and let the driver show one.
type seasonGroup struct {
	Season   *model.Item
	Episodes []*model.Item
}

// ItemHandler renders one item's page: details, a video player for
// playable items, and child lists for folders/series/seasons.
func ItemHandler(store *catalog.Store, cfg *config.Store) http.HandlerFunc {
	return ItemHandlerWithUserData(store, cfg, nil)
}

// ItemHandlerWithUserData is ItemHandler with the per-user
// data source wired (Phase 2aj): the item page's Resume
// control and thumbs render from the one user's store,
// read through fn at render time.
func ItemHandlerWithUserData(store *catalog.Store, cfg *config.Store, userData UserDataFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		noCachePage(w)
		it, ok := store.Get(r.PathValue("itemId"))
		if !ok {
			http.NotFound(w, r)
			return
		}
		// A library root is not a detail page (Phase 2ab): the
		// folder item rendered the full detail composition — a
		// placeholder poster card titled "Movies" over a
		// Contents list — which is where Back from a movie
		// landed, a dead end instead of the browse list the
		// user came from. The library's own page is the browse
		// list; send the folder's URL there. The folder's
		// children keep their own item pages, untouched.
		if it.Type == model.KindCollectionFolder {
			http.Redirect(w, r, "/web/library/"+it.ID, http.StatusSeeOther)
			return
		}
		children := store.Children(it.ID)
		// Episodes sort by season/episode, everything else by name.
		if it.Type == model.KindSeason || it.Type == model.KindSeries {
			children = store.Query(catalog.Query{ParentID: it.ID, SortBy: "IndexNumber"}).Items
		}
		var parent *model.Item
		if it.ParentID != "" {
			parent, _ = store.Get(it.ParentID)
		}
		playable := len(it.MediaSources) > 0 && (it.Type == model.KindMovie || it.Type == model.KindEpisode)
		data := themeData(cfg)
		data["Item"] = it
		data["Children"] = children
		data["Parent"] = parent
		data["Playable"] = playable
		data["Crumb"] = crumb(store, it)
		// Phase 2aj: the controls row reads the user's own
		// data — the Resume control stands on a standing
		// resume point, the thumbs carry the recorded
		// Likes — and the Subtitles menu lists the file's
		// own subtitle streams. The user Id rides along so
		// the page's writes (thumbs, playback reports)
		// speak for the one user, the API's own shape.
		var ud ItemUserData
		if userData != nil {
			ud = userData(it.ID)
		}
		data["UserData"] = ud
		data["Subtitles"] = subtitleTracks(it)
		userName := config.Defaults().UserName
		if cfg != nil && cfg.Get().UserName != "" {
			userName = cfg.Get().UserName
		}
		data["UserID"] = auth.UserID(userName)
		var groups []seasonGroup
		if it.Type == model.KindSeries {
			groups = make([]seasonGroup, 0, len(children))
			for _, season := range children {
				if season.Type != model.KindSeason {
					continue
				}
				eps := store.Query(catalog.Query{ParentID: season.ID, SortBy: "IndexNumber"}).Items
				groups = append(groups, seasonGroup{Season: season, Episodes: eps})
			}
			data["SeasonGroups"] = groups
		}
		// Phase 2cr: the web item page's badge rows read
		// probed tech facts, so the rendered copies carry
		// them — the item, its children rail, and the
		// season groups' seasons and episodes. (The iPhone
		// face below renders from the plain items; its
		// layout has no under-poster zone.)
		data["Item"] = techfacts.Attach(store, it)
		data["Children"] = attachTechFacts(store, children)
		if groups != nil {
			gcopy := make([]seasonGroup, len(groups))
			for i, g := range groups {
				gcopy[i] = seasonGroup{
					Season:   techfacts.Attach(store, g.Season),
					Episodes: attachTechFacts(store, g.Episodes),
				}
			}
			data["SeasonGroups"] = gcopy
		}
		// Phase 2az: the iPhone door renders the preview's
		// detail view — single column, hero, seasons
		// swapping to episodes in place, the round cast
		// row — from the same facts this handler gathered.
		if IPhoneFace(r) {
			idata := themeData(cfg)
			idata["Item"] = it
			idata["Parent"] = parent
			idata["Children"] = children
			idata["Playable"] = playable
			idata["UserData"] = ud
			idata["Subtitles"] = subtitleTracks(it)
			idata["UserID"] = data["UserID"]
			idata["SeasonGroups"] = groups
			idata["Tabs"] = iphoneTabsFor(store, iphoneTabForItem(store, it))
			idata["HeroMeta"] = iphoneHeroMeta(it)
			idata["Cast"] = iphoneCast(it.People)
			idata["EpisodeRows"] = iphoneEpisodeRows(children)
			idata["IPhoneGroups"] = iphoneSeasonGroups(groups)
			backHref, backLabel := iphoneBack(store, it)
			idata["BackHref"] = backHref
			idata["BackLabel"] = backLabel
			if it.Type == model.KindSeries {
				idata["FirstEpisodeID"] = iphoneFirstEpisode(groups)
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_ = iphonePageTemplate(store).ExecuteTemplate(w, "item.html", idata)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_ = pageTemplate(store).ExecuteTemplate(w, "item.html", data)
	}
}

func crumb(store *catalog.Store, it *model.Item) string {
	parts := []string{it.Name}
	cur := it
	for cur.ParentID != "" {
		p, ok := store.Get(cur.ParentID)
		if !ok {
			break
		}
		parts = append([]string{p.Name}, parts...)
		cur = p
	}
	return strings.Join(parts, " / ")
}

// --- Settings ---

// SettingsPageHandler renders the settings form, prefilled from the
// current settings, with any flash message from the query string.
func SettingsPageHandler(cfg *config.Store) http.HandlerFunc {
	return settingsPageHandler(nil, cfg)
}

// SettingsPageHandlerWithStore is SettingsPageHandler with the
// catalog in reach (Phase 2az): the server route wires this
// one, so the iPhone door's settings page can point its tab
// bar's library tabs at the real libraries. The form, its
// fields and both POST routes are the same either way.
func SettingsPageHandlerWithStore(store *catalog.Store, cfg *config.Store) http.HandlerFunc {
	return settingsPageHandler(store, cfg)
}

func settingsPageHandler(store *catalog.Store, cfg *config.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		noCachePage(w)
		q := r.URL.Query()
		data := themeData(cfg)
		data["Settings"] = cfg.Get()
		data["Saved"] = q.Get("saved") == "1"
		data["Rescanned"] = q.Get("rescanned") == "1"
		data["Error"] = q.Get("error")
		// Phase 2az: the iPhone door renders the same
		// settings form — every field name and both POST
		// routes unchanged — inside the iPhone chrome.
		if IPhoneFace(r) {
			tabs := iphoneTabs{Active: "settings"}
			if store != nil {
				tabs = iphoneTabsFor(store, "settings")
			}
			data["Tabs"] = tabs
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_ = iphoneTmpl.ExecuteTemplate(w, "settings.html", data)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_ = tmpl.ExecuteTemplate(w, "settings.html", data)
	}
}

// SettingsSaveHandler applies the settings form: it rebuilds the
// Settings from the posted fields (keeping anything the form does
// not carry from the current settings), validates + persists via
// the config store, then rescans the libraries.
func SettingsSaveHandler(cfg *config.Store, rescan func() error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			redirectSettings(w, r, "error="+url.QueryEscape("Could not read the submitted form."))
			return
		}
		next := cfg.Get()
		next.ServerName = strings.TrimSpace(r.Form.Get("server_name"))
		// The one user (Phase 2d): the name edits plainly;
		// the password field is write-only — a non-empty
		// value replaces the stored hash, blank keeps it.
		// The hash is what persists, never the password.
		next.UserName = strings.TrimSpace(r.Form.Get("user_name"))
		if pw := r.Form.Get("user_password"); pw != "" {
			next.UserPasswordHash = auth.HashPassword(pw)
		}
		next.Theme = strings.TrimSpace(r.Form.Get("theme"))
		next.Accent = strings.TrimSpace(r.Form.Get("accent"))
		_, next.TranscodingEnabled = r.Form["transcoding_enabled"]
		next.FFmpegPath = strings.TrimSpace(r.Form.Get("ffmpeg_path"))
		next.HardwareAcceleration = strings.TrimSpace(r.Form.Get("hardware_acceleration"))
		next.VaapiDevice = strings.TrimSpace(r.Form.Get("vaapi_device"))
		next.TMDBAPIKey = strings.TrimSpace(r.Form.Get("tmdb_api_key"))

		libs, errMsg := parseLibraries(r)
		if errMsg != "" {
			redirectSettings(w, r, "error="+url.QueryEscape(errMsg))
			return
		}
		next.Libraries = libs

		if err := cfg.Update(next); err != nil {
			redirectSettings(w, r, "error="+url.QueryEscape(err.Error()))
			return
		}
		if rescan != nil {
			if err := rescan(); err != nil {
				redirectSettings(w, r, "error="+url.QueryEscape("Settings saved, but the rescan failed: "+err.Error()))
				return
			}
		}
		redirectSettings(w, r, "saved=1")
	}
}

// SettingsRescanHandler rescans the libraries without changing any
// settings.
func SettingsRescanHandler(rescan func() error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if rescan != nil {
			if err := rescan(); err != nil {
				redirectSettings(w, r, "error="+url.QueryEscape("Rescan failed: "+err.Error()))
				return
			}
		}
		redirectSettings(w, r, "rescanned=1")
	}
}

// parseLibraries reads the library rows out of the settings form.
// Rows are indexed 0..N and the scan stops at the first index whose
// fields are entirely absent. Rows marked remove and fully-empty
// rows are skipped; a partially-filled row is an error.
func parseLibraries(r *http.Request) ([]config.Library, string) {
	var libs []config.Library
	for i := 0; ; i++ {
		nameKey := fmt.Sprintf("lib_name_%d", i)
		typeKey := fmt.Sprintf("lib_type_%d", i)
		pathKey := fmt.Sprintf("lib_path_%d", i)
		_, hasName := r.Form[nameKey]
		_, hasType := r.Form[typeKey]
		_, hasPath := r.Form[pathKey]
		if !hasName && !hasType && !hasPath {
			break
		}
		if _, remove := r.Form[fmt.Sprintf("lib_remove_%d", i)]; remove {
			continue
		}
		name := strings.TrimSpace(r.Form.Get(nameKey))
		typ := strings.TrimSpace(r.Form.Get(typeKey))
		path := strings.TrimSpace(r.Form.Get(pathKey))
		if name == "" && typ == "" && path == "" {
			continue
		}
		if name == "" || typ == "" || path == "" {
			return nil, fmt.Sprintf("Library row %d is incomplete: name, type and path are all required.", i+1)
		}
		libs = append(libs, config.Library{Name: name, Type: typ, Path: path})
	}
	return libs, ""
}

func redirectSettings(w http.ResponseWriter, r *http.Request, query string) {
	http.Redirect(w, r, "/web/settings?"+query, http.StatusSeeOther)
}
