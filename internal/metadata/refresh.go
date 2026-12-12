// TMDB refresh orchestration: fills missing metadata and artwork
// on library items from TMDB, never overwriting what an item
// already has (the Metadata.ApplyTo fill-only-empty rule, extended
// to images). Every failure — search, details, a single image —
// skips silently; a refresh never fails an item over one bad call.

package metadata

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	_ "image/gif" // register for image.DecodeConfig
	"image/jpeg"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"gofin/internal/catalog"
	"gofin/internal/model"
)

// Refresher refreshes items through a TMDBClient, caching
// downloaded artwork under CacheDir/<itemID>/.
type Refresher struct {
	Client   *TMDBClient
	CacheDir string
	// People, when set, is the person-photo resolution
	// pass (Phase 2bv — catalog.PeopleResolver, the
	// same one the library scan runs): cast the
	// refresher fills carries TMDB profile URLs, and
	// resolving them downloads each photo into the
	// people cache and rewrites the person to GoFin's
	// own serve path (a failed download keeps the
	// remote URL). Nil leaves filled cast with its
	// remote URLs, the pre-2bv behaviour. The server
	// wires it wherever it builds a Refresher; the
	// refresher's key gating is untouched by it.
	People *catalog.PeopleResolver
	// ArtworkSkipped and ArtworkPulled count this
	// refresher's WO 041 conformance decisions:
	// existing artwork that already meets the house
	// standard is skipped (never re-pulled), and only
	// missing or off-standard artwork is pulled. The
	// Refresher stays silent — the counts are here for
	// callers and tests that want them.
	ArtworkSkipped int
	ArtworkPulled  int
}

// resolvePeople runs the wired resolution pass over
// one item's People and reports whether any ImageURL
// changed. Unwired, it is a no-op.
func (r *Refresher) resolvePeople(it *model.Item) bool {
	if r.People == nil {
		return false
	}
	return r.People.ResolvePeople(it)
}

// NewRefresher builds a Refresher for c with its image cache in
// cacheDir.
func NewRefresher(c *TMDBClient, cacheDir string) *Refresher {
	return &Refresher{Client: c, CacheDir: cacheDir}
}

func (r *Refresher) enabled() bool {
	return r != nil && r.Client != nil && r.Client.APIKey != ""
}

// needsRefresh: an item needs TMDB data when it has no overview or
// no Primary image. Libraries are never refreshed.
func needsRefresh(it *model.Item) bool {
	if it == nil || it.Type == model.KindCollectionFolder {
		return false
	}
	return it.Overview == "" || !it.HasImage(model.ImagePrimary)
}

// needsPeople (Phase 2al): an item needs a credits pass when it
// carries no People yet. It stands beside needsRefresh rather
// than inside it — an item can be complete in every field the
// older rule reads and still have an empty cast row, and the
// credits ride the same details fetches, so admitting it costs
// one call it would have made anyway. Only the kinds TMDB
// credits cover: movies, series, episodes.
//
// Admission is the fleet pass's alone (RefreshAll, which the
// server runs after every load): a per-item RefreshItem keeps
// the older gate, so an item TMDB genuinely has no credits
// for is retried once per fleet pass — never in a loop, and
// never by a single-item refresh that changed nothing else.
func needsPeople(it *model.Item) bool {
	if it == nil || len(it.People) > 0 {
		return false
	}
	switch it.Type {
	case model.KindMovie, model.KindSeries, model.KindEpisode:
		return true
	}
	return false
}

// needsPosterStandard (Phase 2co): an item needs the
// poster-standard pass when its recorded Primary image
// is on disk, decodable, and fails the exact WO 051
// judgment (posterConforms) — the 680×1000-class art
// the one-standard rule pulls once at w500. It stands
// beside needsRefresh and needsPeople rather than
// inside either: an item can be complete in every field
// both older rules read and still carry an off-standard
// poster, because neither older rule ever opens the
// file — the WO 051 landing pass proved it, re-pulling
// only the posters of items admitted for other reasons
// and leaving the complete items' art unjudged. The
// judging itself is the DecodeConfig probe
// posterConforms already makes: a header read, never a
// pixel decode, so admitting on it stays cheap.
//
// The recorded ref must be there and the file must
// actually judge: no ref is needsRefresh's ground, and
// a file gone from disk or undecodable is NOT this
// rule's admission. posterConforms reads those as
// non-conforming, but a vanished file is a different
// fault than an off-standard one — and the pulled
// replacement a refresh writes must never re-trigger
// the rule on a technicality. Only the kinds whose
// Primary is a poster slot count — movies, series,
// seasons. An episode's Primary is a still, judged by
// the tolerance rule in ensureEpisodeStill; it is
// never exact 2:3 and must never be admitted here.
//
// Admission is the fleet pass's alone (RefreshAll,
// which the server runs after every load): a per-item
// RefreshItem keeps the older gates, so an off-standard
// poster is re-judged once per fleet pass — and once
// pulled, the replacement is exactly 2:3, this rule no
// longer admits the item, and the guard stays silent
// forever after (no-churn holds).
func needsPosterStandard(it *model.Item) bool {
	if it == nil {
		return false
	}
	switch it.Type {
	case model.KindMovie, model.KindSeries, model.KindSeason:
	default:
		return false
	}
	ref, ok := it.ImageByType(model.ImagePrimary, 0)
	if !ok {
		return false
	}
	f, err := os.Open(ref.Path)
	if err != nil {
		return false
	}
	defer f.Close()
	cfg, _, err := image.DecodeConfig(f)
	if err != nil {
		return false
	}
	return !posterDimsConforms(cfg.Width, cfg.Height)
}

// RefreshAll refreshes every item that needs it and returns how
// many items actually changed (series cascades count their
// seasons/episodes individually).
func (r *Refresher) RefreshAll(items []*model.Item) int {
	if !r.enabled() {
		return 0
	}
	before := make(map[*model.Item]string, len(items))
	for _, it := range items {
		before[it] = itemFingerprint(it)
	}
	for _, it := range items {
		if needsRefresh(it) || needsPeople(it) || needsPosterStandard(it) {
			r.refreshItem(it, items, true, true)
		}
	}
	changed := 0
	for _, it := range items {
		if it != nil && itemFingerprint(it) != before[it] {
			changed++
		}
	}
	return changed
}

// itemFingerprint is a cheap change detector over the fields a
// refresh can touch.
func itemFingerprint(it *model.Item) string {
	if it == nil {
		return ""
	}
	var b strings.Builder
	var premiereUnix int64
	if it.PremiereDate != nil {
		premiereUnix = it.PremiereDate.Unix()
	}
	fmt.Fprintf(&b, "%q|%q|%v|%q|%v|%d|%d|%v",
		it.Name, it.Overview, it.Genres, it.OfficialRating,
		it.CommunityRating, it.ProductionYear, premiereUnix, it.ProviderIds)
	for _, p := range it.People {
		// The ImageURL rides the fingerprint (Phase
		// 2bv): a refresh pass that only resolves
		// cast photos — names untouched — still
		// counts as a change, so the caller saves.
		fmt.Fprintf(&b, "|p:%q:%q", p.Name, p.ImageURL)
	}
	for _, img := range it.Images {
		fmt.Fprintf(&b, "|%s:%d:%s", img.Type, img.Index, img.Path)
	}
	return b.String()
}

// RefreshItem refreshes one item. A Series refresh cascades to its
// seasons and episodes; a Season or Episode refresh resolves its
// series from all and borrows the series' TMDB id. Returns whether
// anything changed.
func (r *Refresher) RefreshItem(it *model.Item, all []*model.Item) bool {
	return r.refreshItem(it, all, false, false)
}

// refreshItem is RefreshItem with the fleet pass's extra
// admissions: castPass (Phase 2al) lets an otherwise-complete
// item in on needsPeople alone, and posterPass (Phase 2co)
// lets one in on needsPosterStandard alone. RefreshAll
// passes both; a single-item refresh passes neither (see
// needsPeople / needsPosterStandard). Either way, a refresh
// that does run fills People from the same details fetch —
// the credits ride along, ApplyTo keeps them fill-only.
func (r *Refresher) refreshItem(it *model.Item, all []*model.Item, castPass, posterPass bool) bool {
	if !r.enabled() || it == nil {
		return false
	}
	switch it.Type {
	case model.KindMovie:
		if !needsRefresh(it) && !(castPass && needsPeople(it)) && !(posterPass && needsPosterStandard(it)) {
			return false
		}
		return r.refreshMovie(it)
	case model.KindSeries:
		changed := false
		if needsRefresh(it) || (castPass && needsPeople(it)) || (posterPass && needsPosterStandard(it)) {
			changed = r.refreshSeries(it)
		}
		// Cascade runs even when the series itself was complete:
		// its children may still need data.
		if r.cascadeSeries(it, all, castPass, posterPass) {
			changed = true
		}
		return changed
	case model.KindSeason:
		if !needsRefresh(it) && !(posterPass && needsPosterStandard(it)) {
			return false
		}
		_, tvID, ok := r.resolveSeries(it, all)
		if !ok {
			return false
		}
		return r.refreshSeason(it, tvID)
	case model.KindEpisode:
		if !needsRefresh(it) && !(castPass && needsPeople(it)) {
			return false
		}
		_, tvID, ok := r.resolveSeries(it, all)
		if !ok {
			return false
		}
		return r.refreshEpisode(it, tvID)
	}
	return false
}

// --- id resolution ---

// tmdbIDOf returns the item's stored TMDB id, if it parses as a
// positive integer (a foreign id filed under the Tmdb key is
// treated as "no id", mirroring TmdbUtils.TryParseTmdbId).
func tmdbIDOf(it *model.Item) (int, bool) {
	if it == nil || it.ProviderIds == nil {
		return 0, false
	}
	id, err := strconv.Atoi(strings.TrimSpace(it.ProviderIds["Tmdb"]))
	if err != nil || id <= 0 {
		return 0, false
	}
	return id, true
}

// resolveID returns the item's TMDB id: the stored one when present,
// otherwise the best search match for its name + year.
func (r *Refresher) resolveID(it *model.Item, tv bool) (int, bool) {
	if id, ok := tmdbIDOf(it); ok {
		return id, true
	}
	if tv {
		return r.Client.searchTV(it.Name, it.ProductionYear)
	}
	return r.Client.searchMovie(it.Name, it.ProductionYear)
}

func setTmdbID(it *model.Item, id int) bool {
	s := strconv.Itoa(id)
	if it.ProviderIds == nil {
		it.ProviderIds = map[string]string{}
	}
	if it.ProviderIds["Tmdb"] == s {
		return false
	}
	it.ProviderIds["Tmdb"] = s
	return true
}

// resolveSeries finds it's series in all and that series' TMDB id,
// searching for the series when it has none stored. If the series
// cannot be found or matched, ok is false.
func (r *Refresher) resolveSeries(it *model.Item, all []*model.Item) (*model.Item, int, bool) {
	var series *model.Item
	if it.SeriesID != "" {
		series = findItem(all, it.SeriesID)
	}
	if series == nil && it.Type == model.KindSeason && it.ParentID != "" {
		series = findItem(all, it.ParentID)
	}
	if series == nil && it.SeasonID != "" {
		if season := findItem(all, it.SeasonID); season != nil && season.ParentID != "" {
			series = findItem(all, season.ParentID)
		}
	}
	if series == nil || series.Type != model.KindSeries {
		return nil, 0, false
	}
	id, ok := r.resolveID(series, true)
	if !ok {
		return nil, 0, false
	}
	setTmdbID(series, id)
	return series, id, true
}

func findItem(all []*model.Item, id string) *model.Item {
	for _, it := range all {
		if it != nil && it.ID == id {
			return it
		}
	}
	return nil
}

// --- movie / series ---

func (r *Refresher) refreshMovie(it *model.Item) bool {
	id, ok := r.resolveID(it, false)
	if !ok {
		return false
	}
	d, ok := r.Client.movieDetails(id)
	if !ok {
		return false
	}
	changed := setTmdbID(it, id)
	md := &Metadata{
		Name:            d.Title,
		Overview:        d.Overview,
		Genres:          tmdbGenreNames(d.Genres),
		OfficialRating:  d.officialRating(),
		CommunityRating: d.VoteAverage,
		PremiereDate:    tmdbDatePtr(d.ReleaseDate),
		ProviderIds:     map[string]string{"Tmdb": strconv.Itoa(id)},
		People:          d.Credits.people(r.Client),
	}
	if md.PremiereDate != nil {
		md.ProductionYear = md.PremiereDate.Year()
	}
	before := itemFingerprint(it)
	md.ApplyTo(it)
	if itemFingerprint(it) != before {
		changed = true
	}
	// Cast the refresh just filled resolves through
	// the people cache (Phase 2bv).
	if r.resolvePeople(it) {
		changed = true
	}
	if r.ensureImage(it, model.ImagePrimary, "w500", d.PosterPath, "primary") {
		changed = true
	}
	if r.ensureImage(it, model.ImageBackdrop, "w1280", d.BackdropPath, "backdrop") {
		changed = true
	}
	return changed
}

func (r *Refresher) refreshSeries(it *model.Item) bool {
	id, ok := r.resolveID(it, true)
	if !ok {
		return false
	}
	d, ok := r.Client.tvDetails(id)
	if !ok {
		return false
	}
	changed := setTmdbID(it, id)
	// The series cast (Phase 2al): the aggregate credits
	// cast when TMDB returned one — the plugin's own
	// preference — else the plain credits cast; the kept
	// crew rides after, from the plain credits either way.
	people := r.Client.mapAggregateCast(d.AggregateCredits.Cast)
	if len(people) == 0 {
		people = r.Client.mapCast(d.Credits.Cast, "Actor")
	}
	people = append(people, r.Client.mapCrew(d.Credits.Crew)...)
	md := &Metadata{
		Name:            d.Name,
		Overview:        d.Overview,
		Genres:          tmdbGenreNames(d.Genres),
		OfficialRating:  d.officialRating(),
		CommunityRating: d.VoteAverage,
		PremiereDate:    tmdbDatePtr(d.FirstAirDate),
		ProviderIds:     map[string]string{"Tmdb": strconv.Itoa(id)},
		People:          people,
	}
	if md.PremiereDate != nil {
		md.ProductionYear = md.PremiereDate.Year()
	}
	before := itemFingerprint(it)
	md.ApplyTo(it)
	if itemFingerprint(it) != before {
		changed = true
	}
	// Cast the refresh just filled resolves through
	// the people cache (Phase 2bv).
	if r.resolvePeople(it) {
		changed = true
	}
	if r.ensureImage(it, model.ImagePrimary, "w500", d.PosterPath, "primary") {
		changed = true
	}
	if r.ensureImage(it, model.ImageBackdrop, "w1280", d.BackdropPath, "backdrop") {
		changed = true
	}
	return changed
}

// cascadeSeries refreshes the seasons and episodes of series that
// still need it, using the series' TMDB id. castPass is the fleet
// pass's credits admission, threaded from refreshItem: an episode
// counts as needing the cascade on its missing People only then.
// posterPass is the fleet pass's poster-standard admission,
// threaded the same way: a season counts as needing the cascade
// on its off-standard poster only then (Phase 2co — a season's
// poster is judged at its own slot, and the cascade is one of
// the two roads that reach it).
func (r *Refresher) cascadeSeries(series *model.Item, all []*model.Item, castPass, posterPass bool) bool {
	anyChildNeeds := false
	for _, child := range all {
		if child == nil {
			continue
		}
		if (child.Type == model.KindSeason && child.ParentID == series.ID) ||
			(child.Type == model.KindEpisode && child.SeriesID == series.ID) {
			if needsRefresh(child) || (castPass && needsPeople(child)) ||
				(posterPass && child.Type == model.KindSeason && needsPosterStandard(child)) {
				anyChildNeeds = true
				break
			}
		}
	}
	if !anyChildNeeds {
		return false
	}
	tvID, ok := tmdbIDOf(series)
	if !ok {
		// The series may have been complete (so never searched)
		// while a child still needs data: try to match it now.
		id, found := r.Client.searchTV(series.Name, series.ProductionYear)
		if !found {
			return false
		}
		setTmdbID(series, id)
		tvID = id
	}
	changed := false
	for _, child := range all {
		if child == nil {
			continue
		}
		switch {
		case child.Type == model.KindSeason && child.ParentID == series.ID:
			if (needsRefresh(child) || (posterPass && needsPosterStandard(child))) && r.refreshSeason(child, tvID) {
				changed = true
			}
		case child.Type == model.KindEpisode && child.SeriesID == series.ID:
			if (needsRefresh(child) || (castPass && needsPeople(child))) && r.refreshEpisode(child, tvID) {
				changed = true
			}
		}
	}
	return changed
}

// --- season / episode ---

func (r *Refresher) refreshSeason(season *model.Item, tvID int) bool {
	if season.IndexNumber == nil {
		return false
	}
	d, ok := r.Client.seasonDetails(tvID, *season.IndexNumber)
	if !ok {
		return false
	}
	changed := false
	if season.Name == "" && d.Name != "" {
		season.Name = d.Name
		changed = true
	}
	if season.Overview == "" && d.Overview != "" {
		season.Overview = d.Overview
		changed = true
	}
	if season.PremiereDate == nil {
		if air := parseTMDBDate(d.AirDate); !air.IsZero() {
			season.PremiereDate = &air
			changed = true
		}
	}
	if r.ensureImage(season, model.ImagePrimary, "w500", d.PosterPath, "primary") {
		changed = true
	}
	return changed
}

func (r *Refresher) refreshEpisode(ep *model.Item, tvID int) bool {
	if ep.IndexNumber == nil || ep.ParentIndexNumber == nil {
		return false
	}
	d, ok := r.Client.episodeDetails(tvID, *ep.ParentIndexNumber, *ep.IndexNumber)
	if !ok {
		return false
	}
	changed := false
	if ep.Name == "" && d.Name != "" {
		ep.Name = d.Name
		changed = true
	}
	if ep.Overview == "" && d.Overview != "" {
		ep.Overview = d.Overview
		changed = true
	}
	if ep.PremiereDate == nil {
		if air := parseTMDBDate(d.AirDate); !air.IsZero() {
			ep.PremiereDate = &air
			changed = true
		}
	}
	if ep.CommunityRating == 0 && d.VoteAverage != 0 {
		ep.CommunityRating = d.VoteAverage
		changed = true
	}
	// The episode's people (Phase 2al), the episode
	// provider's own assembly: the episode's cast, then
	// its guest stars under their own kind, then the kept
	// crew — filled whole, only when the episode has none.
	if len(ep.People) == 0 {
		people := r.Client.mapCast(d.Credits.Cast, "Actor")
		people = append(people, r.Client.mapCast(d.Credits.GuestStars, "GuestStar")...)
		people = append(people, r.Client.mapCrew(d.Credits.Crew)...)
		if len(people) > 0 {
			ep.People = people
			// The filled cast resolves through the
			// people cache (Phase 2bv).
			r.resolvePeople(ep)
			changed = true
		}
	}
	if r.ensureEpisodeStill(ep, d.StillPath) {
		changed = true
	}
	return changed
}

// --- image cache ---

// imageExt picks the cache file extension from a TMDB image path.
func imageExt(remotePath string) string {
	switch strings.ToLower(filepath.Ext(remotePath)) {
	case ".jpg", ".png", ".webp":
		return strings.ToLower(filepath.Ext(remotePath))
	}
	return ".jpg"
}

// attachImage adds (or replaces, by type+index) one image ref,
// preserving the item's other images.
func attachImage(it *model.Item, ref model.ImageRef) {
	images := make([]model.ImageRef, 0, len(it.Images)+1)
	replaced := false
	for _, img := range it.Images {
		if img.Type == ref.Type && img.Index == ref.Index {
			images = append(images, ref)
			replaced = true
			continue
		}
		images = append(images, img)
	}
	if !replaced {
		images = append(images, ref)
	}
	it.SetImages(images)
}

// cacheImage makes sure CacheDir/<itemID>/<base><ext> holds the
// TMDB image at remotePath (reusing the file when it is already on
// disk) and returns its path. ok is false when the download failed.
func (r *Refresher) cacheImage(it *model.Item, remotePath, size, base string) (string, bool) {
	if remotePath == "" || r.CacheDir == "" {
		return "", false
	}
	dest := filepath.Join(r.CacheDir, it.ID, base+imageExt(remotePath))
	if fileExists(dest) {
		return dest, true
	}
	body, ok := r.Client.getBytes(r.Client.ImageBaseURL + "/" + size + remotePath)
	if !ok {
		return "", false
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return "", false
	}
	if err := os.WriteFile(dest, body, 0o644); err != nil {
		return "", false
	}
	return dest, true
}

// --- artwork conformance (WO 041 refinement) ---
//
// The rule: don't pull anything that is already
// the right size and art for the standardized boxes.
// The standards are the Phase 2cd rendition boxes the
// faces serve: Primary posters are 2:3, served at
// maxWidth=500; Backdrops are 16:9, served at
// maxWidth=1280; episode stills are 16:9 and pulled at
// w500. An existing image conforms when its aspect
// matches its slot's standard within aspectTolerance
// and its width reaches the served box. Anything else
// — no image, a file gone from disk, an undecodable
// file, the wrong aspect, a below-box resolution — is
// pulled (or replaced) as before. The check is per
// image: a conforming poster never blocks a needed
// backdrop pull, and vice versa.
//
// WO 051 tightened one judgment: Primary posters no
// longer pass on the tolerance — posterConforms below
// wants exactly 2:3, so the 680×1000 show art the
// tolerance used to wave through re-pulls once at
// w500 and is exact thereafter. Backdrops and stills
// keep the tolerance rule as written above.
const (
	posterAspect     = 2.0 / 3.0
	backdropAspect   = 16.0 / 9.0
	posterMinWidth   = 500
	backdropMinWidth = 1280
	stillMinWidth    = 500
	// aspectTolerance is the relative slack around a
	// slot's standard aspect: real-world art is
	// near-standard rather than exact (a 680x1000
	// poster is 2% off 2:3), while a true mismatch
	// (4:3 fanart, a landscape still in the poster
	// slot) is off by far more than this.
	aspectTolerance = 0.08
)

// artworkConforms reports whether the image file at
// path meets the given standard: decodable (the
// DecodeConfig probe imageresize.go uses), at least
// minWidth wide, and aspect within tolerance of the
// standard. A missing or undecodable file does not
// conform.
func artworkConforms(path string, aspect float64, minWidth int) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	cfg, _, err := image.DecodeConfig(f)
	if err != nil || cfg.Width < minWidth || cfg.Height <= 0 {
		return false
	}
	got := float64(cfg.Width) / float64(cfg.Height)
	return math.Abs(got-aspect)/aspect <= aspectTolerance
}

// posterConforms is the WO 051 tightening of the
// Primary judgment: a poster conforms only at EXACTLY
// 2:3 — judged in integers, |3w − 2h| ≤ 3, which is
// exactness within pixel rounding (the library's real
// 2:3 files run 2000×3000, 1334×2000, 1365×2048,
// 533×800; their cross-products differ by a pixel or
// two) — and at least posterMinWidth wide. The WO 041
// tolerance judged the shows' 680×1000 (0.68, 2% off)
// as conforming, so it never re-pulled; under the
// one-standard rule that art is off-standard and pulls
// once at w500, after which the pulled file is exact
// and no refresh ever pulls it again (no-churn holds
// on the far side of the one pass) — exactly, for the
// titles whose TMDB art is itself off-ratio, by the
// pull-layer conform of Phase 2cp below. The tightening is
// the posters' alone: backdrops and episode stills
// keep the tolerance check above — a still's ratio is
// its source's and no re-pull can fix it; serve-time
// conform (Phase 2cn) owns stills.
func posterConforms(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	cfg, _, err := image.DecodeConfig(f)
	if err != nil {
		return false
	}
	return posterDimsConforms(cfg.Width, cfg.Height)
}

// posterDimsConforms judges raw pixel dimensions by the
// exact standard posterConforms states: at least
// posterMinWidth wide and exactly 2:3 within pixel
// rounding (|3w − 2h| ≤ 3). It is the one judgment both
// the ensureImage gate (through posterConforms) and the
// fleet pass's poster admission (needsPosterStandard)
// read, so the two can never drift apart.
func posterDimsConforms(w, h int) bool {
	if w < posterMinWidth || h <= 0 {
		return false
	}
	diff := w*3 - h*2
	if diff < 0 {
		diff = -diff
	}
	return diff <= 3
}

// --- pulled-poster conformance (Phase 2cp) ---
//
// Round 2 closed the admission gap, and the 2co
// landing pass exposed the last wrinkle: TMDB's own
// art is not always exact 2:3 at source. A 680×1000-
// native poster pulls at w500 as 500×735; Maisy's
// poster is 500×666 at source. Those files land
// off-standard, so needsPosterStandard re-admits
// their items on every fleet pass forever — the pull
// works, the judgment never passes, no-churn breaks.
// The serve layer has padded such art onto the
// standard canvas since Phase 2cn; the pull layer
// now does the same at write time: a pulled poster
// that fails posterDimsConforms is rewritten onto
// the exact 500×750 canvas (fit-inside, never
// cropped, centred over the pad tone) before it is
// attached, so the recorded file IS the standard and
// the admission can never fire on it again. A poster
// that already conforms is never re-encoded — its
// bytes land exactly as TMDB sent them. Backdrops
// and stills are untouched: their slots keep the
// tolerance rule, and serve-time conform owns their
// shape.
//
// Phase 2cq (WO 051 round 4) changes the fit rule in
// both layers: conform FILLs the canvas — fitCanvas
// upscales a smaller source fit-inside until one
// side binds — so a small pulled poster (a sub-500px
// TMDB size) lands full-fit on the canvas instead of
// native-size in its middle, matching the serve
// conform pixel for pixel.
const (
	posterCanvasW = 500
	posterCanvasH = 750
)

// posterPadColor mirrors internal/server's padColor
// (#04182B — the solid deep-blue the faces sit on).
// metadata cannot import server (server imports
// metadata to build its Refreshers), so the tone is
// restated here; the two are one colour by
// definition, and a poster padded at pull time must
// be indistinguishable from the same poster padded
// at serve time.
var posterPadColor = color.RGBA{R: 0x04, G: 0x18, B: 0x2B, A: 0xFF}

// isPosterKind reports whether a kind's Primary slot
// is a poster (movie, series, season — the same
// kinds needsPosterStandard judges). An episode's
// Primary is a still; the poster pull path never
// fires for it, in the refresh flow (episodes pull
// through ensureEpisodeStill) and at this gate alike.
func isPosterKind(kind string) bool {
	switch kind {
	case model.KindMovie, model.KindSeries, model.KindSeason:
		return true
	}
	return false
}

// conformPulledPoster rewrites the poster file at
// path onto the standard canvas when it fails the
// exact judgment. Every failure — unreadable,
// undecodable, unwritable — leaves the file exactly
// as pulled: a conform miss must never cost the item
// its art (the serve layer pads it on the way out
// regardless). The write is temp-file + rename in
// the same directory, so a crash mid-write never
// leaves a torn poster behind.
func conformPulledPoster(path string) {
	body, err := os.ReadFile(path)
	if err != nil {
		return
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(body))
	if err != nil || posterDimsConforms(cfg.Width, cfg.Height) {
		return
	}
	src, format, err := image.Decode(bytes.NewReader(body))
	if err != nil {
		return
	}
	b := src.Bounds()
	nw, nh := fitCanvas(b.Dx(), b.Dy(), posterCanvasW, posterCanvasH)
	scaled := scaleBilinear(src, nw, nh)
	canvas := image.NewRGBA(image.Rect(0, 0, posterCanvasW, posterCanvasH))
	draw.Draw(canvas, canvas.Bounds(), &image.Uniform{posterPadColor}, image.Point{}, draw.Src)
	off := image.Pt((posterCanvasW-nw)/2, (posterCanvasH-nh)/2)
	draw.Draw(canvas, image.Rectangle{Min: off, Max: off.Add(image.Pt(nw, nh))}, scaled, image.Point{}, draw.Src)
	var buf bytes.Buffer
	switch format {
	case "png":
		err = png.Encode(&buf, canvas)
	default:
		err = jpeg.Encode(&buf, canvas, &jpeg.Options{Quality: 85})
	}
	if err != nil {
		return
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, buf.Bytes(), 0o644); err != nil {
		return
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
	}
}

// fitCanvas returns the dimensions of a w×h image
// scaled to fit inside canvasW×canvasH, aspect
// preserved, upscaling allowed (Phase 2cq): a source
// smaller than the canvas is scaled UP until one
// side binds, so conformed art fills its standard
// canvas as much as its shape allows. The result
// never exceeds the canvas and never changes the
// aspect: no cropping, ever. (The metadata port of
// internal/server's fitCanvas — the pull conform and
// the serve conform share the one fill rule, so a
// poster lands identically by either road. This was
// fitBox — downscale-only — until 2cq; the pull
// conform was its only caller.)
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
// interpolation — the metadata port of
// internal/server's scaleBilinear (the pull conform
// and the serve conform resample the same way, so a
// poster's pixels land identically by either road).
// The source is first normalised to *image.RGBA, and
// destination pixel centres are mapped into source
// space and clamped to the edges.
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

// artStandard returns the conformance standard for an
// ensureImage slot. ok is false for a type with no
// standard, where mere presence is enough (the
// pre-WO 041 rule).
func artStandard(imageType string) (aspect float64, minWidth int, ok bool) {
	switch imageType {
	case model.ImagePrimary:
		return posterAspect, posterMinWidth, true
	case model.ImageBackdrop:
		return backdropAspect, backdropMinWidth, true
	}
	return 0, 0, false
}

// ensureImage attaches the TMDB image at remotePath as imageType
// when the item has none of that type yet — or replaces
// the existing one when it fails the WO 041 conformance
// check. Existing art that conforms is left exactly as
// it is: no download, no re-attach.
func (r *Refresher) ensureImage(it *model.Item, imageType, size, remotePath, base string) bool {
	if remotePath == "" {
		return false
	}
	if ref, ok := it.ImageByType(imageType, 0); ok {
		aspect, minWidth, hasStandard := artStandard(imageType)
		conforms := !hasStandard || artworkConforms(ref.Path, aspect, minWidth)
		if imageType == model.ImagePrimary {
			// WO 051: posters are judged exactly
			// (posterConforms), not by the tolerance.
			conforms = posterConforms(ref.Path)
		}
		if conforms {
			r.ArtworkSkipped++
			return false
		}
		// Present but off-standard (or gone, or
		// undecodable): fall through and pull a
		// replacement. A failed pull keeps the old
		// art — the replace only lands with its file.
	}
	dest, ok := r.cacheImage(it, remotePath, size, base)
	if !ok {
		return false
	}
	if imageType == model.ImagePrimary && isPosterKind(it.Type) {
		// Phase 2cp: a pulled poster lands ON the
		// standard, not just near it — TMDB's own art
		// is sometimes off-ratio at source, and an
		// off-standard file would re-admit this item
		// on every fleet pass forever.
		conformPulledPoster(dest)
	}
	ref, ok := makeRef(imageType, 0, dest)
	if !ok {
		return false
	}
	attachImage(it, ref)
	r.ArtworkPulled++
	return true
}

// ensureEpisodeStill attaches an episode still as BOTH Primary and
// Thumb (the same file), when the episode has neither — Jellyfin
// serves episode stills as the Primary image. An existing
// still that meets the still standard (16:9, at least
// the w500 pull width) is kept as it is (WO 041); one
// that does not is replaced by the pull.
func (r *Refresher) ensureEpisodeStill(ep *model.Item, stillPath string) bool {
	if stillPath == "" {
		return false
	}
	if ref, ok := ep.ImageByType(model.ImagePrimary, 0); ok {
		if artworkConforms(ref.Path, backdropAspect, stillMinWidth) {
			r.ArtworkSkipped++
			return false
		}
	} else if ep.HasImage(model.ImageThumb) {
		return false
	}
	dest, ok := r.cacheImage(ep, stillPath, "w500", "primary")
	if !ok {
		return false
	}
	primary, ok := makeRef(model.ImagePrimary, 0, dest)
	if !ok {
		return false
	}
	thumb := primary
	thumb.Type = model.ImageThumb
	attachImage(ep, primary)
	attachImage(ep, thumb)
	r.ArtworkPulled++
	return true
}
