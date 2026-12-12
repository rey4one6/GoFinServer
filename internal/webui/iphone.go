package webui

import (
	"context"
	"fmt"
	"html/template"
	"net/http"
	"strings"

	"gofin/internal/catalog"
	"gofin/internal/model"
)

// Phase 2az — the iPhone face: the settled GoFin —
// iPhone Preview, served on the second door (8097).
// Phase 2ba re-settles the composition from the
// preview's current state: the grid is gone — the
// library wears a one-row poster slide that bleeds
// to the right edge (the next poster peeking as the
// scroll cue) and fills the screen down to the tab
// bar — the slide is the only browser; the Titles
// menu that stood under it in the phase's first
// draft is cut — the page itself is fixed with the
// vertical scroll confined to the detail view's
// seasons/episodes/cast region, and selection is
// the underlined title only, no growth.
//
// The preview is the bible: left pane gone, one tap
// opens, seasons swap to episodes in place, cast
// flush left in round portraits, and a bottom tab
// bar (Home · Shows · Movies · Settings). This file
// carries the mechanism and the view data; the
// composition itself lives in templates/iphone/, a
// separate template set parsed apart from today's
// face, so an unstamped request renders exactly the
// bytes it renders today (the TV goldens pin that)
// and the iPhone face can never leak into it.
//
// The face is chosen by DOOR, never by user agent or
// width: main binds the second listener's handler
// behind WithIPhoneFace, which stamps the request
// context, and the page handlers render the iPhone
// composition for stamped requests only. A phone on
// 8096 gets today's face; a desktop window on 8097
// gets the iPhone face. The API never reads the
// stamp, so every API answer is identical on both
// doors.

// iphoneFaceKey is the request-context key carrying
// the door stamp. Unexported and valueless beyond
// presence: nothing outside this package can forge
// or read it except through WithIPhoneFace and
// IPhoneFace.
type iphoneFaceKey struct{}

// WithIPhoneFace stamps every request it serves with
// the iPhone-face mark. main wraps the second door's
// handler in it; the first door's handler is the bare
// server.
func WithIPhoneFace(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := context.WithValue(r.Context(), iphoneFaceKey{}, true)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// IPhoneFace reports whether the request arrived on
// the iPhone door (it carries the stamp).
func IPhoneFace(r *http.Request) bool {
	stamped, _ := r.Context().Value(iphoneFaceKey{}).(bool)
	return stamped
}

// iphoneTmpl serves the iPhone settings page, with the
// item-alone posterurl — the same binding the settings
// pages use on today's face (they render no episode
// rows for the store-aware resolution to matter to).
var iphoneTmpl = template.Must(template.New("").Funcs(templateFuncs(itemPoster, itemPoster)).ParseFS(templatesFS, "templates/iphone/*.html"))

// iphonePageTemplate parses the iPhone page templates
// with posterurl bound to the catalog, exactly as
// pageTemplate binds today's face (Phase 2ad/2ar), so
// an episode's art resolves through its family the
// same way on this face.
func iphonePageTemplate(store *catalog.Store) *template.Template {
	return template.Must(template.New("").Funcs(templateFuncs(storePoster(store), storePanePoster(store))).ParseFS(templatesFS, "templates/iphone/*.html"))
}

// iphoneTabs is the bottom tab bar's data: which tab
// stands lit, and where the two named library tabs
// lead. The preview names four destinations — Home,
// Shows, Movies, Settings. Shows and Movies are
// libraries, found by name among the configured
// libraries (the tab exists only when its library
// does; Home and Settings always stand).
type iphoneTabs struct {
	Active   string // "home", "shows", "movies", "settings", or "" (none lit)
	ShowsID  string
	MoviesID string
}

// iphoneTabsFor computes the tab bar for a page. The
// caller names the lit tab: a page passes its own
// identity ("home", "settings"), a library or item
// page passes the tab of the library it belongs to
// (see iphoneTabForLibrary / iphoneTabForItem).
func iphoneTabsFor(store *catalog.Store, active string) iphoneTabs {
	tabs := iphoneTabs{Active: active}
	for _, lib := range store.Libraries() {
		switch {
		case tabs.ShowsID == "" && strings.EqualFold(lib.Name, "Shows"):
			tabs.ShowsID = lib.ID
		case tabs.MoviesID == "" && strings.EqualFold(lib.Name, "Movies"):
			tabs.MoviesID = lib.ID
		}
	}
	return tabs
}

// iphoneTabForLibrary names the lit tab for a library
// page: the tab whose destination the library is.
func iphoneTabForLibrary(store *catalog.Store, lib *model.Item) string {
	tabs := iphoneTabsFor(store, "")
	switch lib.ID {
	case tabs.ShowsID:
		return "shows"
	case tabs.MoviesID:
		return "movies"
	}
	return ""
}

// iphoneTabForItem names the lit tab for an item page:
// the tab of the library the item lives in, found by
// walking its parents to the library root (the same
// walk the crumb takes). An item outside the two
// named libraries lights no tab.
func iphoneTabForItem(store *catalog.Store, it *model.Item) string {
	cur := it
	for cur != nil && cur.Type != model.KindCollectionFolder {
		if cur.ParentID == "" {
			return ""
		}
		parent, ok := store.Get(cur.ParentID)
		if !ok {
			return ""
		}
		cur = parent
	}
	if cur == nil {
		return ""
	}
	return iphoneTabForLibrary(store, cur)
}

// iphoneCard is one poster-slide card: the item and its
// composed meta line. The line follows the preview's
// own order — year · items · kind, with the rating
// star appended by the template where the preview
// appends it — composed here because the conditional
// joins are Go work, not template work. A movie's
// runtime stands where a series' item count stands:
// the one duration fact each kind carries.
type iphoneCard struct {
	Item *model.Item
	Meta string
}

func iphoneMeta(it *model.Item) string {
	var parts []string
	if it.ProductionYear > 0 {
		parts = append(parts, fmt.Sprintf("%d", it.ProductionYear))
	}
	switch it.Type {
	case model.KindSeries:
		if it.ChildCount > 0 {
			parts = append(parts, fmt.Sprintf("%d items", it.ChildCount))
		}
	case model.KindMovie, model.KindEpisode:
		if it.RunTimeTicks > 0 {
			parts = append(parts, runtimeText(it.RunTimeTicks))
		}
	}
	parts = append(parts, it.Type)
	return strings.Join(parts, " · ")
}

// runtimeText formats a runtime the way the shared
// "runtime" template func does (1h 5m / 45m), for the
// Go-composed meta lines.
func runtimeText(ticks int64) string {
	totalMin := int(model.DurationFromTicks(ticks).Minutes())
	h, m := totalMin/60, totalMin%60
	if h > 0 {
		return fmt.Sprintf("%dh %dm", h, m)
	}
	return fmt.Sprintf("%dm", m)
}

func iphoneCards(items []*model.Item) []iphoneCard {
	cards := make([]iphoneCard, 0, len(items))
	for _, it := range items {
		cards = append(cards, iphoneCard{Item: it, Meta: iphoneMeta(it)})
	}
	return cards
}

// iphoneLibrary is one home-page library row: the
// library and its top-level title count (the row's
// sub line, in the preview's "N titles" words).
type iphoneLibrary struct {
	Library *model.Item
	Count   int
}

func iphoneLibraries(store *catalog.Store, libs []*model.Item) []iphoneLibrary {
	out := make([]iphoneLibrary, 0, len(libs))
	for _, lib := range libs {
		out = append(out, iphoneLibrary{Library: lib, Count: len(topLevel(store, lib.ID))})
	}
	return out
}


// iphoneCastMember is one cast-row entry: the person
// and the initials the preview's portrait circle
// wears when there is no picture (the first letters
// of the first two words, uppercased — the preview's
// own initials rule).
type iphoneCastMember struct {
	Person   model.Person
	Initials string
}

func iphoneInitials(name string) string {
	words := strings.Fields(name)
	var b strings.Builder
	for i, w := range words {
		if i == 2 {
			break
		}
		for _, r := range w {
			b.WriteString(strings.ToUpper(string(r)))
			break
		}
	}
	if b.Len() == 0 {
		return "?"
	}
	return b.String()
}

func iphoneCast(people []model.Person) []iphoneCastMember {
	out := make([]iphoneCastMember, 0, len(people))
	for _, p := range people {
		out = append(out, iphoneCastMember{Person: p, Initials: iphoneInitials(p.Name)})
	}
	return out
}

// iphoneEpisodeSub composes an episode row's sub line
// in the preview's shape: "Series · S1 E5" — the
// series name, then the season/episode numbers
// unpadded, as the preview prints them. Absent facts
// drop out; a row with neither prints "".
func iphoneEpisodeSub(it *model.Item) string {
	var parts []string
	if it.SeriesName != "" {
		parts = append(parts, it.SeriesName)
	}
	var se string
	if it.ParentIndexNumber != nil {
		se = fmt.Sprintf("S%d", *it.ParentIndexNumber)
	}
	if it.IndexNumber != nil {
		if se != "" {
			se += " "
		}
		se += fmt.Sprintf("E%d", *it.IndexNumber)
	}
	if se != "" {
		parts = append(parts, se)
	}
	return strings.Join(parts, " · ")
}

// iphoneSeasonSub composes a season row's sub line:
// "N episodes" — the preview's words, pluralized the
// way the preview pluralizes them (1 episode).
func iphoneSeasonSub(season *model.Item) string {
	if season.ChildCount == 1 {
		return "1 episode"
	}
	return fmt.Sprintf("%d episodes", season.ChildCount)
}

// iphoneBack names an iPhone item page's top back
// link: where it leads and what it says. The preview
// models one case — the series page, whose back link
// reads "← Seasons" and returns to the library grid —
// and the port keeps that case literal. The cases the
// preview does not model wear the same link in the
// face's own pattern: a movie names its library, an
// episode or season names its series.
func iphoneBack(store *catalog.Store, it *model.Item) (href, label string) {
	parent, _ := store.Get(it.ParentID)
	switch it.Type {
	case model.KindSeries:
		if parent != nil && parent.Type == model.KindCollectionFolder {
			return "/web/library/" + parent.ID, "← Seasons"
		}
		return "/", "← Seasons"
	case model.KindEpisode, model.KindSeason:
		if parent != nil {
			// An episode's parent is its season; the
			// link names and leads to the series.
			if series, ok := store.Get(it.SeriesID); ok && it.SeriesID != "" {
				return "/web/item/" + series.ID, "← " + series.Name
			}
			return "/web/item/" + parent.ID, "← " + parent.Name
		}
		return "/", "← Libraries"
	default:
		if parent != nil && parent.Type == model.KindCollectionFolder {
			return "/web/library/" + parent.ID, "← " + parent.Name
		}
		if parent != nil {
			return "/web/item/" + parent.ID, "← " + parent.Name
		}
		return "/", "← Libraries"
	}
}

// iphoneFirstEpisode returns the first episode of a
// series' first season that has one — the series
// page's Play target. The preview's Play button is a
// mock there (it toasts); in the build it leads to
// the first episode's own page, where Play lives.
func iphoneFirstEpisode(groups []seasonGroup) string {
	for _, g := range groups {
		if len(g.Episodes) > 0 {
			return g.Episodes[0].ID
		}
	}
	return ""
}

// iphoneHeroMeta composes the detail hero's meta line
// per kind, in the preview's shape (its parts joined
// by " · "): a series or movie wears the card line
// (year · items/runtime · kind); an episode wears
// its locator line (series · S1 E5) with year and
// runtime behind it; a season wears its series and
// its episode count.
func iphoneHeroMeta(it *model.Item) string {
	switch it.Type {
	case model.KindEpisode:
		var parts []string
		if sub := iphoneEpisodeSub(it); sub != "" {
			parts = append(parts, sub)
		}
		if it.ProductionYear > 0 {
			parts = append(parts, fmt.Sprintf("%d", it.ProductionYear))
		}
		if it.RunTimeTicks > 0 {
			parts = append(parts, runtimeText(it.RunTimeTicks))
		}
		return strings.Join(parts, " · ")
	case model.KindSeason:
		var parts []string
		if it.SeriesName != "" {
			parts = append(parts, it.SeriesName)
		}
		parts = append(parts, iphoneSeasonSub(it))
		return strings.Join(parts, " · ")
	default:
		return iphoneMeta(it)
	}
}

// iphoneEpisodeRow is one episode row's view data:
// the item and its composed sub line.
type iphoneEpisodeRow struct {
	Item *model.Item
	Sub  string
}

func iphoneEpisodeRows(items []*model.Item) []iphoneEpisodeRow {
	rows := make([]iphoneEpisodeRow, 0, len(items))
	for _, it := range items {
		sub := iphoneEpisodeSub(it)
		if it.Type != model.KindEpisode {
			sub = iphoneMeta(it)
		}
		rows = append(rows, iphoneEpisodeRow{Item: it, Sub: sub})
	}
	return rows
}

// iphoneSeasonGroup is one season of the iPhone
// series page: the season, its row sub line, and its
// episodes as rows — the seasons list and every
// season's episode list render server-side, and the
// page's driver swaps which stands in the one column,
// the preview's own in-place swap.
type iphoneSeasonGroup struct {
	Season    *model.Item
	SeasonSub string
	Episodes  []iphoneEpisodeRow
}

func iphoneSeasonGroups(groups []seasonGroup) []iphoneSeasonGroup {
	out := make([]iphoneSeasonGroup, 0, len(groups))
	for _, g := range groups {
		out = append(out, iphoneSeasonGroup{
			Season:    g.Season,
			SeasonSub: iphoneSeasonSub(g.Season),
			Episodes:  iphoneEpisodeRows(g.Episodes),
		})
	}
	return out
}
