package server

import (
	"net"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"

	"gofin/internal/auth"
	"gofin/internal/catalog"
	"gofin/internal/model"
)

// The Jellyfin routes Seerr's sync polls (Phase 2be) —
// the three endpoints repointing the house request app
// from the paused Jellyfin VM to GoFin needs, each a
// port of Jellyfin's own shape (the reference clone is
// the source; nothing here is invented):
//
//	GET /System/Info            Jellyfin.Api SystemController.GetSystemInfo,
//	                            MediaBrowser.Model SystemInfo (the full,
//	                            authenticated sibling of /System/Info/Public)
//	GET /Library/VirtualFolders LibraryStructureController.GetVirtualFolders,
//	                            MediaBrowser.Model VirtualFolderInfo
//	GET /Library/Media/Updated  the MediaUpdateInfoDto envelope
//	                            (Jellyfin.Api LibraryDtos)
//
// The 2be delta — the further calls Seerr's sync makes,
// named by the first lane and closed here, same shapes,
// same gate:
//
//	GET /Users                  UserController.GetUsers — the
//	                            UserDto list Seerr's user import
//	                            reads Policy.IsAdministrator from
//	GET /Items/Latest           UserLibraryController.GetLatestMedia
//	                            over UserViewManager.GetLatestItems —
//	                            the recently-added scan's bare array,
//	                            newest first, episodes grouped under
//	                            their series the way Jellyfin groups
//	GET /Shows/{seriesId}/Seasons
//	                            TvShowsController.GetSeasons
//	GET /Shows/{seriesId}/Episodes
//	                            TvShowsController.GetEpisodes
//
// All of them are authenticated routes in Jellyfin, so
// they are authenticated here, with GoFin's existing
// token store: Seerr presents its key the Jellyfin way
// (Token="…" inside the X-Emby-Authorization /
// Authorization MediaBrowser header, or X-Emby-Token),
// and the api_key query parameter Jellyfin also
// accepts is honoured on these routes. An absent or
// unknown token gets the same 401 GoFin's other
// authenticated routes give (see handleUsersMe,
// userScope) — nothing anywhere else changes.

// requireSyncToken gates a Phase 2be route on a valid
// access token: the header forms auth.TokenFromRequest
// already reads, plus the api_key query parameter,
// which Jellyfin accepts and TokenFromRequest does not
// read. The fallback is local to these routes — no
// other route's auth behaviour moves.
func (s *Server) requireSyncToken(w http.ResponseWriter, r *http.Request) bool {
	tok := auth.TokenFromRequest(r)
	if tok == "" {
		tok = r.URL.Query().Get("api_key")
	}
	if tok == "" {
		http.Error(w, "A valid access token is required", http.StatusUnauthorized)
		return false
	}
	if _, ok := s.authStore.Lookup(tok); !ok {
		http.Error(w, "Invalid access token", http.StatusUnauthorized)
		return false
	}
	return true
}

// --- GET /System/Info ---

// systemInfoBody builds the /System/Info/Public body,
// extended with the full SystemInfo fields when full
// is set. The public subset is byte-for-byte what
// handleSystemInfo has always served; the full form
// adds the fields MediaBrowser.Model's SystemInfo
// carries beyond PublicSystemInfo, at the values
// Jellyfin's own defaults declare or the ones GoFin
// can answer truthfully (see the per-field notes).
func (s *Server) systemInfoBody(r *http.Request, full bool) map[string]any {
	hostname, _ := os.Hostname()
	serverName := s.settings().ServerName
	if serverName == "" {
		serverName = "GoFin"
	}
	body := map[string]any{
		"ServerName": serverName,
		// The Jellyfin-compatible version + stable Id
		// clients gate on (Phase 2d — see auth.go's note on
		// the shim); GoFin's own build rides as
		// _GoFinVersion so a human sees both truths.
		"Version":                jellyfinCompatVersion,
		"Id":                     s.serverID,
		"_GoFinVersion":          s.Version,
		"OperatingSystem":        "Linux",
		"Architecture":           "X64",
		"LocalAddress":           "http://" + r.Host,
		"StartupWizardCompleted": true,
		"ProductName":            "GoFin (a Go port study of Jellyfin)",
		"_HostName":              hostname,
	}
	if !full {
		return body
	}
	// The SystemInfo-only fields. Jellyfin's
	// SystemManager fills the path fields from its own
	// application paths; GoFin answers the ones it has
	// (its data directory, its image cache, its
	// transcode scratch) and leaves the rest null,
	// which is Jellyfin's own value for an unset string.
	body["OperatingSystemDisplayName"] = "" // obsolete in Jellyfin, no longer set
	body["PackageName"] = nil               // the '-package' argument; GoFin has none
	body["HasPendingRestart"] = false
	body["IsShuttingDown"] = false
	// Jellyfin reports true because it runs a realtime
	// library monitor; GoFin rescans on demand and has
	// no monitor to support, so the truthful answer is
	// false.
	body["SupportsLibraryMonitor"] = false
	body["WebSocketPortNumber"] = webPortOf(r.Host)
	body["CompletedInstallations"] = []any{}
	body["CanSelfRestart"] = true // Jellyfin's declared default ("always true")
	body["CanLaunchWebBrowser"] = false
	body["ProgramDataPath"] = nullableString(s.Store.Dir())
	body["WebPath"] = nil
	body["ItemsByNamePath"] = nil
	body["CachePath"] = nullableString(s.ImageCacheDir)
	body["LogPath"] = nil
	body["InternalMetadataPath"] = nil
	body["TranscodingTempPath"] = nullableString(s.TranscodeDir)
	body["CastReceiverApplications"] = []any{}
	body["HasUpdateAvailable"] = false
	body["EncoderLocation"] = "System" // Jellyfin's declared default
	body["SystemArchitecture"] = "X64" // Jellyfin's declared default
	return body
}

// nullableString renders an empty string as JSON null
// (Jellyfin's unset-string value) and a set one as-is.
func nullableString(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// webPortOf reads the port a request arrived on from
// its Host, for SystemInfo's WebSocketPortNumber
// (Jellyfin reports its HTTP port there). A Host with
// no port (a proxied name) falls back to GoFin's
// primary door.
func webPortOf(host string) int {
	if _, port, err := net.SplitHostPort(host); err == nil {
		if n, err := strconv.Atoi(port); err == nil {
			return n
		}
	}
	return 8096
}

// handleSystemInfoFull serves GET /System/Info: the
// authenticated full sibling of /System/Info/Public.
func (s *Server) handleSystemInfoFull(w http.ResponseWriter, r *http.Request) {
	if !s.requireSyncToken(w, r) {
		return
	}
	writeJSON(w, http.StatusOK, s.systemInfoBody(r, true))
}

// --- GET /Library/VirtualFolders ---

// mediaPathInfo mirrors MediaBrowser.Model's
// MediaPathInfo (this Jellyfin line carries Path only).
type mediaPathInfo struct {
	Path string `json:"Path"`
}

// libraryOptions mirrors MediaBrowser.Model's
// LibraryOptions at its constructor defaults — GoFin
// keeps no per-library options store, so every folder
// reports the defaults Jellyfin itself starts from,
// with PathInfos carrying the library's real paths.
type libraryOptions struct {
	Enabled                                 bool            `json:"Enabled"`
	EnablePhotos                            bool            `json:"EnablePhotos"`
	EnableRealtimeMonitor                   bool            `json:"EnableRealtimeMonitor"`
	EnableLUFSScan                          bool            `json:"EnableLUFSScan"`
	EnableChapterImageExtraction            bool            `json:"EnableChapterImageExtraction"`
	ExtractChapterImagesDuringLibraryScan   bool            `json:"ExtractChapterImagesDuringLibraryScan"`
	EnableTrickplayImageExtraction          bool            `json:"EnableTrickplayImageExtraction"`
	ExtractTrickplayImagesDuringLibraryScan bool            `json:"ExtractTrickplayImagesDuringLibraryScan"`
	PathInfos                               []mediaPathInfo `json:"PathInfos"`
	SaveLocalMetadata                       bool            `json:"SaveLocalMetadata"`
	EnableInternetProviders                 bool            `json:"EnableInternetProviders"`
	EnableAutomaticSeriesGrouping           bool            `json:"EnableAutomaticSeriesGrouping"`
	EnableEmbeddedTitles                    bool            `json:"EnableEmbeddedTitles"`
	EnableEmbeddedExtrasTitles              bool            `json:"EnableEmbeddedExtrasTitles"`
	EnableEmbeddedEpisodeInfos              bool            `json:"EnableEmbeddedEpisodeInfos"`
	AutomaticRefreshIntervalDays            int             `json:"AutomaticRefreshIntervalDays"`
	PreferredMetadataLanguage               *string         `json:"PreferredMetadataLanguage"`
	MetadataCountryCode                     *string         `json:"MetadataCountryCode"`
	SeasonZeroDisplayName                   string          `json:"SeasonZeroDisplayName"`
	MetadataSavers                          []string        `json:"MetadataSavers"`
	DisabledLocalMetadataReaders            []string        `json:"DisabledLocalMetadataReaders"`
	LocalMetadataReaderOrder                []string        `json:"LocalMetadataReaderOrder"`
	DisabledSubtitleFetchers                []string        `json:"DisabledSubtitleFetchers"`
	SubtitleFetcherOrder                    []string        `json:"SubtitleFetcherOrder"`
	DisabledMediaSegmentProviders           []string        `json:"DisabledMediaSegmentProviders"`
	MediaSegmentProviderOrder               []string        `json:"MediaSegmentProviderOrder"`
	SkipSubtitlesIfEmbeddedSubtitlesPresent bool            `json:"SkipSubtitlesIfEmbeddedSubtitlesPresent"`
	SkipSubtitlesIfAudioTrackMatches        bool            `json:"SkipSubtitlesIfAudioTrackMatches"`
	SubtitleDownloadLanguages               []string        `json:"SubtitleDownloadLanguages"`
	RequirePerfectSubtitleMatch             bool            `json:"RequirePerfectSubtitleMatch"`
	SaveSubtitlesWithMedia                  bool            `json:"SaveSubtitlesWithMedia"`
	SaveLyricsWithMedia                     bool            `json:"SaveLyricsWithMedia"`
	SaveTrickplayWithMedia                  bool            `json:"SaveTrickplayWithMedia"`
	DisabledLyricFetchers                   []string        `json:"DisabledLyricFetchers"`
	LyricFetcherOrder                       []string        `json:"LyricFetcherOrder"`
	PreferNonstandardArtistsTag             bool            `json:"PreferNonstandardArtistsTag"`
	UseCustomTagDelimiters                  bool            `json:"UseCustomTagDelimiters"`
	CustomTagDelimiters                     []string        `json:"CustomTagDelimiters"`
	DelimiterWhitelist                      []string        `json:"DelimiterWhitelist"`
	AutomaticallyAddToCollection            bool            `json:"AutomaticallyAddToCollection"`
	AllowEmbeddedSubtitles                  string          `json:"AllowEmbeddedSubtitles"`
	TypeOptions                             []any           `json:"TypeOptions"`
}

// defaultLibraryOptions is Jellyfin's LibraryOptions
// constructor, value for value: the bools it flips on
// (EnablePhotos, EnableAutomaticSeriesGrouping,
// SkipSubtitlesIfAudioTrackMatches,
// RequirePerfectSubtitleMatch, SaveSubtitlesWithMedia),
// the empty arrays it initializes, the nulls it leaves,
// "Specials", the default tag delimiters, and
// AllowEmbeddedSubtitles at its AllowAll default.
func defaultLibraryOptions(paths []string) libraryOptions {
	infos := make([]mediaPathInfo, len(paths))
	for i, p := range paths {
		infos[i] = mediaPathInfo{Path: p}
	}
	return libraryOptions{
		Enabled:                          true,
		EnablePhotos:                     true,
		PathInfos:                        infos,
		EnableAutomaticSeriesGrouping:    true,
		SeasonZeroDisplayName:            "Specials",
		DisabledLocalMetadataReaders:     []string{},
		DisabledSubtitleFetchers:         []string{},
		SubtitleFetcherOrder:             []string{},
		DisabledMediaSegmentProviders:    []string{},
		MediaSegmentProviderOrder:        []string{},
		SkipSubtitlesIfAudioTrackMatches: true,
		RequirePerfectSubtitleMatch:      true,
		SaveSubtitlesWithMedia:           true,
		DisabledLyricFetchers:            []string{},
		LyricFetcherOrder:                []string{},
		CustomTagDelimiters:              []string{"/", "|", ";", "\\"},
		DelimiterWhitelist:               []string{},
		AllowEmbeddedSubtitles:           "AllowAll",
		TypeOptions:                      []any{},
	}
}

// virtualFolderInfo mirrors MediaBrowser.Model's
// VirtualFolderInfo, field for field.
type virtualFolderInfo struct {
	Name               string         `json:"Name"`
	Locations          []string       `json:"Locations"`
	CollectionType     *string        `json:"CollectionType"`
	LibraryOptions     libraryOptions `json:"LibraryOptions"`
	ItemId             string         `json:"ItemId"`
	PrimaryImageItemId *string        `json:"PrimaryImageItemId"`
	RefreshProgress    *float64       `json:"RefreshProgress"`
	RefreshStatus      string         `json:"RefreshStatus"`
}

// jellyfinCollectionType maps a library's collection
// type to Jellyfin's CollectionTypeOptions word. GoFin
// names its types with Jellyfin's words already
// (model's Collection* constants); a word Jellyfin's
// enum does not carry maps to null, the enum's absent
// value.
func jellyfinCollectionType(t string) *string {
	switch t {
	case model.CollectionMovies, model.CollectionTVShows,
		model.CollectionMixed, model.CollectionHomeVideos,
		"music", "musicvideos", "boxsets", "books":
		return &t
	}
	return nil
}

// handleVirtualFolders serves GET
// /Library/VirtualFolders: one VirtualFolderInfo per
// library, the way LibraryManager.GetVirtualFolders
// builds them — ItemId is the library's view Id (the
// same Id /UserViews serves), and the refresh state
// stands at Jellyfin's idle values, since no refresh
// is running when the answer is built.
func (s *Server) handleVirtualFolders(w http.ResponseWriter, r *http.Request) {
	if !s.requireSyncToken(w, r) {
		return
	}
	libs := s.Store.Libraries()
	folders := make([]virtualFolderInfo, 0, len(libs))
	for _, lib := range libs {
		locations := []string{}
		if lib.Path != "" {
			locations = append(locations, lib.Path)
		}
		folder := virtualFolderInfo{
			Name:           lib.Name,
			Locations:      locations,
			CollectionType: jellyfinCollectionType(lib.CollectionType),
			LibraryOptions: defaultLibraryOptions(locations),
			ItemId:         lib.ID,
			RefreshStatus:  "Idle",
		}
		if lib.ImageTags["Primary"] != "" || hasPrimaryImage(lib) {
			folder.PrimaryImageItemId = &lib.ID
		}
		folders = append(folders, folder)
	}
	writeJSON(w, http.StatusOK, folders)
}

// hasPrimaryImage reports whether an item carries a
// Primary image among its image refs (the ImageTags
// map is the other place a primary tag lives).
func hasPrimaryImage(it *model.Item) bool {
	for _, img := range it.Images {
		if img.Type == "Primary" {
			return true
		}
	}
	return false
}

// --- GET /Library/Media/Updated ---

// mediaUpdateInfo mirrors Jellyfin.Api's
// MediaUpdateInfoDto: the envelope whose Updates list
// carries one entry per changed path.
type mediaUpdateInfo struct {
	Updates []mediaUpdateEntry `json:"Updates"`
}

// mediaUpdateEntry mirrors MediaUpdateInfoPathDto.
type mediaUpdateEntry struct {
	Path       *string `json:"Path"`
	UpdateType *string `json:"UpdateType"`
}

// handleMediaUpdated serves GET /Library/Media/Updated
// with the envelope and an empty update list. GoFin
// keeps no change-feed — nothing records "what changed
// in the library" between polls — so the empty list is
// the faithful answer from this endpoint's knowledge:
// it claims nothing new because it knows of nothing
// new, and it fabricates no updates to fill the shape.
func (s *Server) handleMediaUpdated(w http.ResponseWriter, r *http.Request) {
	if !s.requireSyncToken(w, r) {
		return
	}
	writeJSON(w, http.StatusOK, mediaUpdateInfo{Updates: []mediaUpdateEntry{}})
}

// --- GET /Users ---

// handleUsersList serves GET /Users: Jellyfin's
// UserController.GetUsers answers the UserDto list;
// GoFin's list is the one user, in the same DTO
// /Users/Me serves (auth.UserDTO — GoFin's UserDto
// port, Policy included). Seerr's getUsers imports
// from this list and checks Policy.IsAdministrator;
// the one user is the administrator, and the DTO
// already says so. Jellyfin's isHidden/isDisabled
// filters are not read: the one user is neither, so
// he matches the unfiltered call Seerr sends.
func (s *Server) handleUsersList(w http.ResponseWriter, r *http.Request) {
	if !s.requireSyncToken(w, r) {
		return
	}
	writeJSON(w, http.StatusOK, []auth.UserDTO{s.userDTO()})
}

// --- GET /Items/Latest ---

// handleItemsLatest serves GET /Items/Latest:
// UserLibraryController.GetLatestMedia's bare array
// of item DTOs, newest first — the call Seerr's
// getRecentlyAdded makes on its 5-minute scan
// (Latest?Limit=12&ParentId=…&userId=…). The
// selection and grouping port UserViewManager's
// GetLatestItems as far as GoFin's catalog carries
// them:
//
//   - The userId parameter, when sent and naming
//     the one user, scopes the DTOs to his data —
//     the same projection /Users/{id}/Items
//     returns. One that does not resolve falls
//     back to the authenticated caller instead of
//     failing (Jellyfin's GetLatestMedia resolves
//     an unknown userId against the request's own
//     authenticated user): Seerr sends the literal
//     "Me" when it stored no Id at connect time,
//     and a 404 here killed its sync every five
//     minutes. See latestUser.
//   - With no IncludeItemTypes, Jellyfin derives
//     the candidate types from the parents'
//     collection types — all-movies parents yield
//     movies, all-tvshows parents yield episodes —
//     and otherwise takes Video-media items, folders
//     excluded. ParentId localizes the search to
//     that item's subtree; absent, the search spans
//     the user's libraries.
//   - Order is Jellyfin's: DateCreated descending,
//     then SortName, then ProductionYear (both
//     descending).
//   - GroupItems (Jellyfin's default, and Seerr
//     does not send it) groups episodes under their
//     series — an episode's LatestItemsIndexContainer
//     is its Series: a group of two or more answers
//     with the series DTO carrying the group's
//     ChildCount, a lone episode answers as itself.
//     The Limit (Jellyfin's default 20) counts
//     groups, the way Jellyfin's walk stops.
//   - IsPlayed, when sent, filters on the user's
//     played flags. Fields is read by neither
//     Jellyfin's answer shape nor GoFin's DTO — the
//     full DTO always rides, as on /Items.
func (s *Server) handleItemsLatest(w http.ResponseWriter, r *http.Request) {
	if !s.requireSyncToken(w, r) {
		return
	}
	s.serveLatest(w, r)
}

// handleUserItemsLatest serves GET
// /Users/{userId}/Items/Latest: the same Latest
// answer under the user's scope — the form Seerr's
// Recently Added Scan actually calls (its Jellyfin
// client builds /Users/{userId}/Items/Latest, and
// the bare /Items/Latest it also knows went
// uncalled). The gate is the user-scoped routes'
// own — userScope: the path user must be the one
// user (404 otherwise), a carried-but-dead token
// 401s, and no token at all rides, the additive
// stance every /Users/{userId}/… route takes.
// Past the gate the answer is serveLatest,
// byte-for-byte the bare route's.
func (s *Server) handleUserItemsLatest(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.userScope(w, r); !ok {
		return
	}
	s.serveLatest(w, r)
}

// latestUser resolves the user a Latest answer is
// projected for: the userId query parameter when it
// names a known user, otherwise the authenticated
// caller — the user the request's token belongs to,
// read the way requireSyncToken reads it (the header
// forms auth.TokenFromRequest reads, then the
// api_key query parameter) and looked up in the same
// token store that route's gate checks. With no
// resolvable token — the user-scoped route's
// no-token ride, where userScope already validated
// the path user — the one user stands. Every road
// ends at GoFin's one user; the resolution exists so
// an unresolvable QUERY userId falls back instead of
// failing the call. The PATH user is not this
// function's business: userScope still 404s an
// unknown path user before serveLatest runs.
func (s *Server) latestUser(r *http.Request) string {
	oneUser := auth.UserID(s.settings().UserName)
	if uid := r.URL.Query().Get("userId"); uid == oneUser {
		return uid
	}
	// An absent userId, and one that does not
	// resolve, both land on the authenticated
	// caller.
	tok := auth.TokenFromRequest(r)
	if tok == "" {
		tok = r.URL.Query().Get("api_key")
	}
	if sess, ok := s.authStore.Lookup(tok); ok {
		return sess.UserID
	}
	return oneUser
}

// serveLatest is the Latest selection both routes
// answer with, past their gates (see
// handleItemsLatest for the port).
func (s *Server) serveLatest(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	// The answer's user, resolved once here: a
	// resolvable userId query parameter scopes to
	// its user; an unresolvable one (Seerr's "Me")
	// falls back to the authenticated caller rather
	// than 404ing, Jellyfin's behaviour on this
	// endpoint. The projection below serves the one
	// user on every road, so the resolved value
	// needs no further use — what the resolution
	// removes is the failure.
	s.latestUser(r)
	limit := 20 // GetLatestMedia's declared default
	if v, err := strconv.Atoi(q.Get("Limit")); err == nil && v > 0 {
		limit = v
	}
	parentID := q.Get("ParentId")

	// Candidate types: the client's IncludeItemTypes
	// verbatim, else Jellyfin's derivation from the
	// parents' collection types.
	var includeTypes []string
	videoOnly := false
	if v := q.Get("IncludeItemTypes"); v != "" {
		includeTypes = strings.Split(v, ",")
	} else {
		var parents []*model.Item
		if parentID != "" {
			if p, ok := s.Store.Get(parentID); ok {
				parents = append(parents, p)
			}
		} else {
			parents = s.Store.Libraries()
		}
		allMovies, allTV := len(parents) > 0, len(parents) > 0
		for _, p := range parents {
			if p.CollectionType != model.CollectionMovies {
				allMovies = false
			}
			if p.CollectionType != model.CollectionTVShows {
				allTV = false
			}
		}
		switch {
		case allMovies:
			includeTypes = []string{model.KindMovie}
		case allTV:
			includeTypes = []string{model.KindEpisode}
		default:
			videoOnly = true
		}
	}

	res := s.Store.Query(catalog.Query{
		ParentID: parentID, Recursive: true, IncludeItemTypes: includeTypes,
	})
	candidates := res.Items
	if videoOnly {
		kept := make([]*model.Item, 0, len(candidates))
		for _, it := range candidates {
			if it.MediaType == "Video" && !it.IsFolder {
				kept = append(kept, it)
			}
		}
		candidates = kept
	}
	if v := q.Get("IsPlayed"); v != "" {
		want := truthy(v)
		kept := make([]*model.Item, 0, len(candidates))
		for _, it := range candidates {
			if s.userDataFor(it.ID).Played == want {
				kept = append(kept, it)
			}
		}
		candidates = kept
	}

	// Jellyfin's order: DateCreated descending, then
	// SortName descending, then ProductionYear
	// descending.
	sort.SliceStable(candidates, func(i, j int) bool {
		a, b := candidates[i], candidates[j]
		if !a.DateCreated.Equal(b.DateCreated) {
			return a.DateCreated.After(b.DateCreated)
		}
		if an, bn := strings.ToLower(a.Name), strings.ToLower(b.Name); an != bn {
			return an > bn
		}
		return a.ProductionYear > b.ProductionYear
	})

	// The grouping walk: episodes fold into their
	// series' group at the position their newest
	// member earns; every other item is its own
	// group. The walk stops once Limit groups stand,
	// as Jellyfin's does.
	groupItems := true
	if v := q.Get("GroupItems"); v != "" {
		groupItems = truthy(v)
	}
	type latestGroup struct {
		container *model.Item // the series, for episode groups
		items     []*model.Item
	}
	var groups []*latestGroup
	byContainer := map[string]*latestGroup{}
	for _, it := range candidates {
		var container *model.Item
		if groupItems && it.Type == model.KindEpisode && it.SeriesID != "" {
			if series, ok := s.Store.Get(it.SeriesID); ok {
				container = series
			}
		}
		switch {
		case container == nil:
			groups = append(groups, &latestGroup{items: []*model.Item{it}})
		default:
			if g, ok := byContainer[container.ID]; ok {
				g.items = append(g.items, it)
			} else {
				g := &latestGroup{container: container, items: []*model.Item{it}}
				byContainer[container.ID] = g
				groups = append(groups, g)
			}
		}
		if len(groups) >= limit {
			break
		}
	}

	out := make([]itemWithUserData, 0, len(groups))
	for _, g := range groups {
		if g.container != nil && len(g.items) > 1 {
			// GetLatestMedia's resolution: a group of
			// two or more answers with its container,
			// the group size as its ChildCount.
			dto := s.projectItem(g.container)
			dto.ChildCount = len(g.items)
			out = append(out, dto)
			continue
		}
		out = append(out, s.projectItem(g.items[0]))
	}
	writeJSON(w, http.StatusOK, out)
}

// --- GET /Shows/{seriesId}/Seasons and /Episodes ---

// seriesItem resolves the {seriesId} path value to a
// series, answering 404 in Jellyfin's manner when the
// Id is unknown or names something that is not a
// series (TvShowsController's GetItemById<Series>
// yields null for both, and both actions NotFound).
func (s *Server) seriesItem(w http.ResponseWriter, r *http.Request) (*model.Item, bool) {
	it, ok := s.Store.Get(r.PathValue("seriesId"))
	if !ok || it.Type != model.KindSeries {
		http.Error(w, "Series not found", http.StatusNotFound)
		return nil, false
	}
	return it, true
}

// handleShowSeasons serves GET /Shows/{seriesId}/Seasons:
// TvShowsController.GetSeasons' QueryResult of the
// series' season DTOs, in season-number order.
// IsSpecialSeason, when sent, keeps only the specials
// (season 0) or only the numbered seasons, Jellyfin's
// filter on the same data GoFin carries.
func (s *Server) handleShowSeasons(w http.ResponseWriter, r *http.Request) {
	if !s.requireSyncToken(w, r) {
		return
	}
	series, ok := s.seriesItem(w, r)
	if !ok {
		return
	}
	res := s.Store.Query(catalog.Query{
		ParentID: series.ID, IncludeItemTypes: []string{model.KindSeason}, SortBy: "IndexNumber",
	})
	items := res.Items
	if v := r.URL.Query().Get("IsSpecialSeason"); v != "" {
		want := truthy(v)
		kept := make([]*model.Item, 0, len(items))
		for _, it := range items {
			special := it.IndexNumber != nil && *it.IndexNumber == 0
			if special == want {
				kept = append(kept, it)
			}
		}
		items = kept
	}
	writeJSON(w, http.StatusOK, userQueryResult{
		Items: s.projectItems(items), TotalRecordCount: len(items), StartIndex: 0,
	})
}

// handleShowEpisodes serves GET
// /Shows/{seriesId}/Episodes: TvShowsController's
// GetEpisodes — the QueryResult of episode DTOs in
// season/episode order. The season selection ports
// Jellyfin's branches: a seasonId (Seerr's spelling;
// SeasonId also accepted, as Jellyfin's binder is
// case-insensitive) names the season outright — an
// unknown or non-season Id 404s with Jellyfin's own
// message; a season number picks that season of the
// series (no such season: an empty list, Jellyfin's
// answer); neither returns every episode of the
// series. StartIndex/Limit page the list, the
// envelope carrying the full count. IsMissing is
// honoured to the extent of GoFin's data: its
// catalog holds only real files, so no episode is
// ever missing — IsMissing=true answers empty, as
// Jellyfin's filter would over the same truth.
func (s *Server) handleShowEpisodes(w http.ResponseWriter, r *http.Request) {
	if !s.requireSyncToken(w, r) {
		return
	}
	q := r.URL.Query()
	seasonID := q.Get("seasonId")
	if seasonID == "" {
		seasonID = q.Get("SeasonId")
	}
	seasonNum := q.Get("Season")
	if seasonNum == "" {
		seasonNum = q.Get("season")
	}

	var query catalog.Query
	switch {
	case seasonID != "":
		season, ok := s.Store.Get(seasonID)
		if !ok || season.Type != model.KindSeason {
			http.Error(w, "No season exists with Id "+seasonID, http.StatusNotFound)
			return
		}
		query = catalog.Query{
			ParentID: season.ID, IncludeItemTypes: []string{model.KindEpisode}, SortBy: "IndexNumber",
		}
	case seasonNum != "":
		series, ok := s.seriesItem(w, r)
		if !ok {
			return
		}
		n, err := strconv.Atoi(seasonNum)
		if err != nil {
			http.Error(w, "Invalid season number", http.StatusBadRequest)
			return
		}
		var parentID string
		for _, sn := range s.Store.Children(series.ID) {
			if sn.Type == model.KindSeason && sn.IndexNumber != nil && *sn.IndexNumber == n {
				parentID = sn.ID
			}
		}
		if parentID == "" {
			writeJSON(w, http.StatusOK, userQueryResult{
				Items: []itemWithUserData{}, TotalRecordCount: 0, StartIndex: 0,
			})
			return
		}
		query = catalog.Query{
			ParentID: parentID, IncludeItemTypes: []string{model.KindEpisode}, SortBy: "IndexNumber",
		}
	default:
		series, ok := s.seriesItem(w, r)
		if !ok {
			return
		}
		query = catalog.Query{
			ParentID: series.ID, Recursive: true, IncludeItemTypes: []string{model.KindEpisode}, SortBy: "IndexNumber",
		}
	}
	query.StartIndex, _ = strconv.Atoi(q.Get("StartIndex"))
	if v, err := strconv.Atoi(q.Get("Limit")); err == nil && v > 0 {
		query.Limit = v
	}
	res := s.Store.Query(query)
	items := res.Items
	total := res.TotalRecordCount
	if v := q.Get("IsMissing"); v != "" && truthy(v) {
		items = []*model.Item{}
		total = 0
	}
	writeJSON(w, http.StatusOK, userQueryResult{
		Items: s.projectItems(items), TotalRecordCount: total, StartIndex: res.StartIndex,
	})
}
