package webui

import (
	"fmt"
	"net/http"
	"sort"
	"strings"

	"gofin/internal/auth"
	"gofin/internal/catalog"
	"gofin/internal/config"
	"gofin/internal/model"
)

// WO 034 — the iPhone face's clock and its Continue
// Watching view (WO 038 renamed it from Unfinished;
// the route and the identifiers kept the old word):
// the one-stop shop for "where was I?" and
// "what's next?", approved in the GoFin — iPhone
// Preview and ported in its adaptation. A lone clock
// button stands at the head of the library view (the
// right end of the "← Libraries" row — this face's
// "above Movies"); it opens the Continue Watching page: a
// single-column list in the face's own row pattern
// holding both kinds — the part-watched titles (the
// API's resume list, most recent first) and the next
// unwatched episode of every series in progress.
// Each row wears the view's own description line:
// the time in, in normal weight, then the codec in a
// lighter weight. A tap plays the title on the spot,
// resumed at its time in — no detail screen between
// the list and the player.

// ResumeEntry is one in-progress item on the
// Unfinished list: the item and its standing resume
// point, in the order the server's resume list
// stands (most recently watched first — the API's
// own GET /Users/{userId}/Items/Resume order).
type ResumeEntry struct {
	Item                  *model.Item
	PlaybackPositionTicks int64
}

// ResumeFunc lists the user's in-progress items. The
// server wires it to its per-user store (the same
// facts the Resume endpoint serves); a nil func
// renders the part-watched half of the list empty —
// the next-episode half still stands on UserDataFunc.
type ResumeFunc func() []ResumeEntry

// iphoneUnfinishedRow is one Unfinished row's view
// data: the item, its composed title, the time in
// ("43 min in"; a next episode's is "0 min in"), the
// video codec's display name ("" when the probe
// recorded none — the segment is omitted, never
// guessed), and the resume point the tap starts
// from (0 for a next episode).
type iphoneUnfinishedRow struct {
	Item        *model.Item
	Title       string
	TimeIn      string
	Codec       string
	ResumeTicks int64
	Next        bool
}

// iphoneUnfinishedTitle composes a row's title: an
// episode reads as its locator plus its name —
// "Series · S2 E5 · Episode name", the preview's own
// order — and anything else reads as its name. The
// series name comes from the item's own record, with
// the catalog's series as the fallback.
func iphoneUnfinishedTitle(store *catalog.Store, it *model.Item) string {
	if it.Type != model.KindEpisode {
		return it.Name
	}
	var parts []string
	seriesName := it.SeriesName
	if seriesName == "" && it.SeriesID != "" {
		if series, ok := store.Get(it.SeriesID); ok {
			seriesName = series.Name
		}
	}
	if seriesName != "" {
		parts = append(parts, seriesName)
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
	parts = append(parts, it.Name)
	return strings.Join(parts, " · ")
}

// iphoneTimeIn formats a resume point the way the
// preview's rows print it: "43 min in" — whole
// minutes, an hour-plus point in the face's runtime
// words ("1h 5m in"), and a standing start as
// "0 min in".
func iphoneTimeIn(ticks int64) string {
	if ticks <= 0 {
		return "0 min in"
	}
	if int(model.DurationFromTicks(ticks).Minutes()) >= 60 {
		return runtimeText(ticks) + " in"
	}
	return fmt.Sprintf("%d min in", int(model.DurationFromTicks(ticks).Minutes()))
}

// iphoneVideoCodec names an item's video codec the
// way the detail view's specs line names it (the
// first media source's video stream, through
// codecDisplay); an item with no probed video stream
// yields "", and the row omits the segment.
func iphoneVideoCodec(it *model.Item) string {
	if it == nil || len(it.MediaSources) == 0 {
		return ""
	}
	for _, st := range it.MediaSources[0].MediaStreams {
		if st.Type == "Video" && st.Codec != "" {
			return codecDisplay(st.Codec)
		}
	}
	return ""
}

// iphoneSeriesEpisodes flattens a series' episodes in
// play order — seasons in index order, episodes in
// index order inside them — the same walk the item
// page's season groups take.
func iphoneSeriesEpisodes(store *catalog.Store, series *model.Item) []*model.Item {
	var out []*model.Item
	seasons := store.Query(catalog.Query{ParentID: series.ID, SortBy: "IndexNumber"}).Items
	for _, season := range seasons {
		if season.Type != model.KindSeason {
			continue
		}
		out = append(out, store.Query(catalog.Query{ParentID: season.ID, SortBy: "IndexNumber"}).Items...)
	}
	return out
}

// iphoneNextEpisodes computes the Up Next half of the
// list: for every series in progress — one with a
// played or part-watched episode standing — the
// first unwatched episode after the last one the
// user touched. A series nobody has started and a
// series watched to its end contribute nothing. The
// rows stand in series-name order.
func iphoneNextEpisodes(store *catalog.Store, userData UserDataFunc) []*model.Item {
	if userData == nil {
		return nil
	}
	var series []*model.Item
	for _, lib := range store.Libraries() {
		for _, top := range topLevel(store, lib.ID) {
			if top.Type == model.KindSeries {
				series = append(series, top)
			}
		}
	}
	sort.Slice(series, func(i, j int) bool { return series[i].Name < series[j].Name })
	var out []*model.Item
	for _, s := range series {
		eps := iphoneSeriesEpisodes(store, s)
		last := -1
		for i, ep := range eps {
			ud := userData(ep.ID)
			if ud.Played || ud.PlaybackPositionTicks > 0 {
				last = i
			}
		}
		if last < 0 || last+1 >= len(eps) {
			continue
		}
		next := eps[last+1]
		ud := userData(next.ID)
		if ud.Played || ud.PlaybackPositionTicks > 0 {
			continue // already standing in the resume half
		}
		if len(next.MediaSources) == 0 {
			continue // nothing to play
		}
		out = append(out, next)
	}
	return out
}

// iphoneUnfinishedRows assembles the page's list:
// the resume half first, in the server's own order,
// then the next episodes. Only playable titles
// stand — a row's tap goes straight to the player,
// so a title with no media source has no place here.
func iphoneUnfinishedRows(store *catalog.Store, userData UserDataFunc, resume ResumeFunc) []iphoneUnfinishedRow {
	var rows []iphoneUnfinishedRow
	seen := map[string]bool{}
	if resume != nil {
		for _, e := range resume() {
			it := e.Item
			if it == nil || seen[it.ID] || len(it.MediaSources) == 0 {
				continue
			}
			seen[it.ID] = true
			rows = append(rows, iphoneUnfinishedRow{
				Item:        it,
				Title:       iphoneUnfinishedTitle(store, it),
				TimeIn:      iphoneTimeIn(e.PlaybackPositionTicks),
				Codec:       iphoneVideoCodec(it),
				ResumeTicks: e.PlaybackPositionTicks,
			})
		}
	}
	for _, ep := range iphoneNextEpisodes(store, userData) {
		if seen[ep.ID] {
			continue
		}
		seen[ep.ID] = true
		rows = append(rows, iphoneUnfinishedRow{
			Item:   ep,
			Title:  iphoneUnfinishedTitle(store, ep),
			TimeIn: iphoneTimeIn(0),
			Codec:  iphoneVideoCodec(ep),
			Next:   true,
		})
	}
	return rows
}

// UnfinishedHandler renders the iPhone face's
// Continue Watching page. It exists only on the iPhone
// door: an unstamped request is a 404, so the first
// door's face never grows the page. The back link
// names the Shows library — the library view the
// clock stands over — and falls back to the
// libraries list when no Shows library stands.
func UnfinishedHandler(store *catalog.Store, cfg *config.Store, userData UserDataFunc, resume ResumeFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		noCachePage(w)
		if !IPhoneFace(r) {
			http.NotFound(w, r)
			return
		}
		data := themeData(cfg)
		data["Rows"] = iphoneUnfinishedRows(store, userData, resume)
		data["Tabs"] = iphoneTabsFor(store, "")
		userName := config.Defaults().UserName
		if cfg != nil && cfg.Get().UserName != "" {
			userName = cfg.Get().UserName
		}
		data["UserID"] = auth.UserID(userName)
		if showsID := iphoneTabsFor(store, "").ShowsID; showsID != "" {
			data["BackHref"] = "/web/library/" + showsID
			data["BackLabel"] = "← Shows"
		} else {
			data["BackHref"] = "/"
			data["BackLabel"] = "← Libraries"
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_ = iphonePageTemplate(store).ExecuteTemplate(w, "unfinished.html", data)
	}
}
