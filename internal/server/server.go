// Package server is GoFin's HTTP layer.
//
// Routes mirror Jellyfin's API shapes (see
// reference/notes/api-streaming.md):
//
//	GET /UserViews                    the user's libraries
//	GET /Library/MediaFolders         same list (Jellyfin's admin view)
//	GET /Items                        browse/search with Jellyfin's params
//	GET /Items/{itemId}               one item
//	GET /Items/{itemId}/PlaybackInfo  media sources + play session
//	GET /Videos/{itemId}/stream       direct play / transcode
//	GET /Videos/{itemId}/stream.{ext} same, container in the path
//	GET /Videos/{itemId}/Subtitles/{index}  one embedded subtitle
//	                              stream extracted to WebVTT (Phase 2aj)
//	GET /Videos/{itemId}/master.m3u8   HLS master playlist (Phase 2r)
//	GET /Videos/{itemId}/main.m3u8     HLS media playlist (Phase 2r)
//	GET /Videos/{itemId}/hls/{segment} HLS segment (Phase 2r)
//	GET /System/Info/Public           server identity
//	GET /System/Info                  full server info (Phase 2be, authenticated)
//	GET /System/ErrorReports          filed encoder error reports (Phase 2bi, authenticated)
//	GET /System/PendingDeletions      thumbs-down pending deletions (Phase 2ce, authenticated)
//	GET /Library/VirtualFolders       library enumeration (Phase 2be, authenticated)
//	GET /Library/Media/Updated        library change envelope (Phase 2be, authenticated)
//	POST /Library/Thumbnails          generate episode thumbnails
//	                              for imageless episodes (Phase 2an)
//	GET /Sessions                     active playback sessions (Phase 2ag)
//	GET /People/{name}/Images/Primary one person's photo from GoFin's
//	                              own harvested People tree (Phase 2bv)
//
// Direct play (static=true, the default) serves the original file
// with range processing — the same thing Jellyfin does for a local
// file source. static=false runs a progressive ffmpeg transcode,
// mirroring Jellyfin's ProgressiveFileStream approach.
package server

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"mime"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"gofin/internal/auth"
	"gofin/internal/catalog"
	"gofin/internal/config"
	"gofin/internal/metadata"
	"gofin/internal/model"
	"gofin/internal/scan"
	"gofin/internal/webui"
)

// Server wires the catalog store to HTTP.
type Server struct {
	Store         *catalog.Store
	Config        *config.Store
	Version       string
	ImageCacheDir string
	// TranscodeDir is the root under which HLS sessions keep
	// their segment directories (one per item). When empty it
	// defaults to a "transcode" directory beside the catalog
	// snapshot — disk-backed storage under the data dir, never
	// the OS temp dir (Phase 2u: on the GoFin VM /tmp is a small
	// tmpfs that full-length HLS sessions filled completely).
	// The temp-dir fallback remains only for in-memory stores.
	// main sets the field explicitly from the -data flag.
	TranscodeDir string
	// ImageRenditionDir is the root of the Phase 2cd
	// rendition cache (see imageresize.go): downscaled
	// copies of item art and person photos, keyed by
	// source file + requested size box. When empty it
	// defaults to an "imagecache" directory beside the
	// catalog snapshot, with the same temp-dir fallback
	// as TranscodeDir for in-memory stores. main sets
	// the field explicitly from the -data flag.
	ImageRenditionDir string
	mux               *http.ServeMux

	vaapiMu    sync.Mutex
	vaapiCache map[string]bool

	hlsMu            sync.Mutex
	hlsSessions      map[string]*hlsSession
	hlsReaperOnce    sync.Once
	scratchSweepOnce sync.Once

	// Playback sessions for GET /Sessions (Phase 2ag — see
	// sessions.go). Guarded by playMu.
	playMu       sync.Mutex
	playSessions map[string]*playSession

	// Phase 2d: client sign-in (see auth.go, reporting.go,
	// userdata.go). authStore holds the minted tokens in
	// memory; serverID is the install's stable Id;
	// reportedSessions are the client-reported playback
	// sessions (guarded by playMu, like the stream ones);
	// userData is the one user's watched/resume store.
	authStore        *auth.Store
	serverID         string
	reportedSessions map[string]*playSession
	userDataMu       sync.Mutex
	userData         map[string]*itemUserData

	// Phase 2am: user-state persistence (see userstate.go).
	// UserStateFile names the JSON file in the data
	// directory the userData records and auth tokens are
	// persisted to; main sets it from the -data flag and
	// calls LoadUserState, like TranscodeDir. Empty (tests,
	// embedders) keeps the Phase 2d memory-only posture.
	UserStateFile    string
	userStateMu      sync.Mutex
	userStateFlushMu sync.Mutex
	userStateLoaded  bool
	userStateDirty   bool
	userStateGen     uint64
	userStateTimer   *time.Timer

	// Phase 2bi: encoder error reports (see
	// errorreports.go). ErrorReportsFile names the JSON
	// file in the data directory the filed reports are
	// persisted to; main sets it beside UserStateFile
	// and calls LoadErrorReports. Empty (tests,
	// embedders) keeps the reports memory-only.
	ErrorReportsFile   string
	errorReportsMu     sync.Mutex
	errorReports       []ErrorReport
	errorReportsLoaded bool

	// Phase 2ce: pending deletions (see
	// pendingdelete.go). PendingDeleteFile names the
	// JSON file in the data directory the records are
	// persisted to; main sets it beside UserStateFile
	// and calls LoadPendingDeletions. Empty (tests,
	// embedders) keeps the records memory-only.
	PendingDeleteFile string
	pendingMu         sync.Mutex
	pending           []PendingDeletion
	pendingLoaded     bool
	pendingSweepOnce  sync.Once

	// Phase 2ch (WO 041): the 12-hour self-refresh
	// (see autorefresh.go). refreshMu is the overlap
	// guard every full refresh — manual or timed —
	// runs under; autoRefreshOnce starts the timer
	// exactly once, the sweepers' shape. rescanHook,
	// when set, replaces the body of a full refresh:
	// the test seam the timer and guard tests drive,
	// nil in production.
	refreshMu       sync.Mutex
	autoRefreshOnce sync.Once
	rescanHook      func() error

	// Phase 2ci (WO 044): on-demand chapter probing (see
	// chapters.go). chapterCache holds one probed answer
	// per media file path; chapterProbeHook, when set,
	// replaces the ffprobe probe — the test seam the
	// chapter tests drive, nil in production.
	chapterMu        sync.Mutex
	chapterCache     map[string]chapterCacheEntry
	chapterProbeHook func(path string) []model.Chapter
	chapterWarmMu    sync.Mutex
}

// New builds a Server with all routes registered.
func New(store *catalog.Store, cfg *config.Store, version string) *Server {
	cfgPath := ""
	if cfg != nil {
		cfgPath = cfg.Path()
	}
	s := &Server{Store: store, Config: cfg, Version: version, mux: http.NewServeMux(), vaapiCache: make(map[string]bool), hlsSessions: make(map[string]*hlsSession), playSessions: make(map[string]*playSession), authStore: auth.NewStore(), serverID: computeServerID(cfgPath), reportedSessions: make(map[string]*playSession), userData: make(map[string]*itemUserData)}
	s.routes()
	return s
}

// settings returns the current settings (defaults if no config
// store was wired, which should not happen outside old tests).
func (s *Server) settings() config.Settings {
	if s.Config == nil {
		return config.Defaults()
	}
	return s.Config.Get()
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mux.ServeHTTP(w, r)
}

func (s *Server) routes() {
	s.mux.HandleFunc("GET /System/Info/Public", s.handleSystemInfo)
	// The Jellyfin routes Seerr's sync polls (Phase 2be —
	// see seerr.go). Authenticated, unlike the public
	// sibling above.
	s.mux.HandleFunc("GET /System/Info", s.handleSystemInfoFull)
	s.mux.HandleFunc("GET /System/ErrorReports", s.handleErrorReports)
	s.mux.HandleFunc("GET /System/PendingDeletions", s.handlePendingDeletions)
	s.mux.HandleFunc("GET /Library/VirtualFolders", s.handleVirtualFolders)
	s.mux.HandleFunc("GET /Library/Media/Updated", s.handleMediaUpdated)
	// The 2be delta: the rest of Seerr's sync surface
	// (same file, same gate). /Items/Latest is a
	// literal segment, so it wins over /Items/{itemId}
	// below while real item Ids still resolve there.
	s.mux.HandleFunc("GET /Users", s.handleUsersList)
	s.mux.HandleFunc("GET /Items/Latest", s.handleItemsLatest)
	s.mux.HandleFunc("GET /Shows/{seriesId}/Seasons", s.handleShowSeasons)
	s.mux.HandleFunc("GET /Shows/{seriesId}/Episodes", s.handleShowEpisodes)
	s.mux.HandleFunc("GET /Sessions", s.handleSessions)
	// Client sign-in and user scope (Phase 2d).
	s.mux.HandleFunc("POST /Users/AuthenticateByName", s.handleAuthenticateByName)
	s.mux.HandleFunc("GET /Users/Public", s.handleUsersPublic)
	s.mux.HandleFunc("GET /Users/Me", s.handleUsersMe)
	s.mux.HandleFunc("GET /Users/{userId}", s.handleUserByID)
	s.mux.HandleFunc("GET /Users/{userId}/Views", s.handleUserViews)
	s.mux.HandleFunc("GET /Users/{userId}/Items", s.handleUserItems)
	s.mux.HandleFunc("GET /Users/{userId}/Items/Latest", s.handleUserItemsLatest)
	s.mux.HandleFunc("GET /Users/{userId}/Items/Resume", s.handleUserResume)
	s.mux.HandleFunc("GET /Users/{userId}/Items/{itemId}", s.handleUserItem)
	s.mux.HandleFunc("POST /Users/{userId}/PlayedItems/{itemId}", s.handlePlayedItem)
	s.mux.HandleFunc("DELETE /Users/{userId}/PlayedItems/{itemId}", s.handlePlayedItem)
	s.mux.HandleFunc("POST /Users/{userId}/Items/{itemId}/UserData", s.handleUpdateUserData)
	// Client playback reporting (Phase 2d).
	s.mux.HandleFunc("POST /Sessions/Playing", s.handlePlayingReport)
	s.mux.HandleFunc("POST /Sessions/Playing/Progress", s.handleProgressReport)
	s.mux.HandleFunc("POST /Sessions/Playing/Stopped", s.handleStoppedReport)
	s.mux.HandleFunc("GET /UserViews", s.handleLibraries)
	s.mux.HandleFunc("GET /Library/MediaFolders", s.handleLibraries)
	s.mux.HandleFunc("GET /Items", s.handleItems)
	s.mux.HandleFunc("GET /Items/{itemId}", s.handleItem)
	s.mux.HandleFunc("GET /Items/{itemId}/Images/{imageType}", s.handleImage)
	s.mux.HandleFunc("GET /Items/{itemId}/Images/{imageType}/{imageIndex}", s.handleImage)
	// Person photos from GoFin's own harvested People
	// tree (Phase 2bv — see people.go).
	s.mux.HandleFunc("GET /People/{name}/Images/Primary", s.handlePersonImage)
	s.mux.HandleFunc("POST /Items/{itemId}/Refresh", s.handleItemRefresh)
	s.mux.HandleFunc("GET /Items/{itemId}/PlaybackInfo", s.handlePlaybackInfo)
	// Jellyfin clients POST PlaybackInfo with a device
	// profile; Phase 2ay negotiates it (playbackinfo.go).
	s.mux.HandleFunc("POST /Items/{itemId}/PlaybackInfo", s.handlePlaybackInfo)
	s.mux.HandleFunc("GET /Videos/{itemId}/stream", s.handleStream)
	s.mux.HandleFunc("GET /Videos/{itemId}/Subtitles/{index}", s.handleSubtitleTrack)
	s.mux.HandleFunc("GET /Videos/{itemId}/Subtitles/{index}/subtitles.m3u8", s.handleHLSSubtitlePlaylist)
	s.mux.HandleFunc("GET /Videos/{itemId}/Subtitles/{index}/{segment}", s.handleHLSSubtitleSegment)
	s.mux.HandleFunc("GET /Videos/{itemId}/master.m3u8", s.handleHLSMaster)
	s.mux.HandleFunc("GET /Videos/{itemId}/main.m3u8", s.handleHLSMain)
	s.mux.HandleFunc("GET /Videos/{itemId}/hls/{segment}", s.handleHLSSegment)
	// The stream.{container} form: Go's mux requires a wildcard
	// segment to start with '{', so the dotted form is matched as a
	// {file} segment and validated in the handler.
	s.mux.HandleFunc("GET /Videos/{itemId}/{file}", s.handleStreamFile)
	s.mux.HandleFunc("GET /Search/Hints", s.handleSearchHints)
	s.mux.HandleFunc("GET /System/Configuration", s.handleGetConfiguration)
	s.mux.HandleFunc("POST /System/Configuration", s.handleUpdateConfiguration)
	s.mux.HandleFunc("PUT /System/Configuration", s.handleUpdateConfiguration)
	s.mux.HandleFunc("POST /Library/Refresh", s.handleLibraryRefresh)
	s.mux.HandleFunc("POST /Library/Thumbnails", s.handleLibraryThumbnails)
	s.mux.HandleFunc("POST /Library/Credits", s.handleLibraryCredits)
	// Web UI (served by the binary itself). The per-user
	// funcs are shared by every face element that reads
	// standing progress: the item page, the Continue
	// Watching page, and the iPhone home's Continue
	// Watching row (WO 056).
	userDataFunc := func(itemID string) webui.ItemUserData {
		rec := s.userDataFor(itemID)
		return webui.ItemUserData{
			PlaybackPositionTicks: rec.PlaybackPositionTicks,
			Played:                rec.Played,
			Likes:                 rec.Likes,
		}
	}
	resumeFunc := func() []webui.ResumeEntry {
		items := s.resumeItems()
		entries := make([]webui.ResumeEntry, 0, len(items))
		for _, it := range items {
			entries = append(entries, webui.ResumeEntry{
				Item:                  it,
				PlaybackPositionTicks: s.userDataFor(it.ID).PlaybackPositionTicks,
			})
		}
		return entries
	}
	s.mux.HandleFunc("GET /", webui.HomeHandlerWithUserData(s.Store, s.Config, userDataFunc, resumeFunc))
	s.mux.HandleFunc("GET /web/library/{libraryId}", webui.LibraryHandler(s.Store, s.Config))
	s.mux.HandleFunc("GET /web/item/{itemId}", webui.ItemHandlerWithUserData(s.Store, s.Config, userDataFunc))
	// WO 034: the iPhone face's Continue Watching page — the
	// resume half wired to the same per-user store
	// the Resume endpoint serves, the next-episode
	// half read through the same user-data func the
	// item page uses. The handler itself answers 404
	// off the iPhone door.
	s.mux.HandleFunc("GET /web/unfinished", webui.UnfinishedHandler(s.Store, s.Config, userDataFunc, resumeFunc))
	s.mux.HandleFunc("GET /static/{path...}", webui.StaticHandler())
	s.mux.HandleFunc("GET /web/settings", webui.SettingsPageHandlerWithStore(s.Store, s.Config))
	s.mux.HandleFunc("POST /web/settings", webui.SettingsSaveHandler(s.Config, s.RescanLibraries))
	s.mux.HandleFunc("POST /web/settings/rescan", webui.SettingsRescanHandler(s.RescanLibraries))
}

// RescanLibraries rescans the libraries from the current settings
// into the catalog store. Exported because the web UI handlers
// receive it as a func() error.
//
// Every full refresh — this manual path (POST
// /Library/Refresh, the settings handlers) and the Phase
// 2ch timed one — runs under the refresh guard: a call
// that finds a refresh already in progress fails with
// errRefreshBusy instead of running a second scan over
// the same libraries. The timed fire treats that as a
// skip, never a queue.
func (s *Server) RescanLibraries() error {
	if !s.refreshMu.TryLock() {
		return errRefreshBusy
	}
	defer s.refreshMu.Unlock()
	if s.rescanHook != nil {
		return s.rescanHook()
	}
	return s.rescanLibraries()
}

// rescanLibraries is the full refresh itself: the rescan,
// the TMDB metadata/artwork pass, then the thumbnail
// pass. Callers go through RescanLibraries and its guard.
func (s *Server) rescanLibraries() error {
	settings := s.settings()
	defs := make([]scan.LibraryDef, len(settings.Libraries))
	for i, lib := range settings.Libraries {
		defs[i] = scan.LibraryDef{Name: lib.Name, Type: lib.Type, Path: lib.Path}
	}
	if err := ScanAndLoad(s.Store, defs); err != nil {
		return err
	}
	s.refreshMetadata()
	// Frame extraction for the episodes still imageless
	// after local discovery and TMDB (Phase 2an). Runs
	// after the metadata pass so a real still wins; never
	// fails the rescan.
	s.generateThumbnailsPass()
	// Tail analysis for the episodes still missing a
	// credits point (Phase 2df, WO 072): a bounded slice
	// per rescan, re-attaching stored measurements
	// wholesale; never fails the rescan.
	s.generateCreditsPass()
	// Chapter-cache warm-up in the background (Phase 2di):
	// the doors open on the rescan's return; the warm pass
	// refills the in-memory chapter cache behind them so
	// the first item answers after a restart never pay a
	// probe. See warmChaptersPass in chapters.go.
	go s.warmChaptersPass()
	return nil
}

// peopleResolver builds the one person-photo
// resolution pass over the store's current index,
// caching downloads into the people tree beside the
// catalog snapshot (Phase 2bv). The TMDB refresher
// resolves the cast it fills through this same pass.
func (s *Server) peopleResolver() *catalog.PeopleResolver {
	peopleRoot := ""
	if dir := s.Store.Dir(); dir != "" {
		peopleRoot = filepath.Join(dir, "people")
	}
	return catalog.NewPeopleResolver(s.Store.PeopleIndex(), peopleRoot)
}

// refreshMetadata runs a TMDB metadata/artwork pass over the whole
// catalog when a TMDB API key is configured. Errors never propagate:
// the Refresher is silent by design.
func (s *Server) refreshMetadata() {
	settings := s.settings()
	if settings.TMDBAPIKey == "" {
		return
	}
	cacheDir := s.ImageCacheDir
	if cacheDir == "" {
		cacheDir = "data/images"
	}
	r := metadata.NewRefresher(metadata.NewTMDBClient(settings.TMDBAPIKey), cacheDir)
	r.People = s.peopleResolver()
	if r.RefreshAll(s.Store.All()) > 0 {
		_ = s.Store.Save()
	}
}

// handleItemRefresh mirrors Jellyfin's per-item refresh shape:
// refresh one item's metadata (when TMDB is configured) and always
// answer 204 on success.
func (s *Server) handleItemRefresh(w http.ResponseWriter, r *http.Request) {
	it, ok := s.Store.Get(r.PathValue("itemId"))
	if !ok {
		http.Error(w, "Item not found", http.StatusNotFound)
		return
	}
	settings := s.settings()
	if settings.TMDBAPIKey != "" {
		cacheDir := s.ImageCacheDir
		if cacheDir == "" {
			cacheDir = "data/images"
		}
		r := metadata.NewRefresher(metadata.NewTMDBClient(settings.TMDBAPIKey), cacheDir)
		r.People = s.peopleResolver()
		if r.RefreshItem(it, s.Store.All()) {
			_ = s.Store.Save()
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleImage serves an item's image file, mirroring Jellyfin's
// GET /Items/{itemId}/Images/{imageType}/{imageIndex*} route.
func (s *Server) handleImage(w http.ResponseWriter, r *http.Request) {
	it, ok := s.Store.Get(r.PathValue("itemId"))
	if !ok {
		http.Error(w, "Item not found", http.StatusNotFound)
		return
	}
	index := 0
	if v := r.PathValue("imageIndex"); v != "" {
		parsed, err := strconv.Atoi(v)
		if err != nil {
			http.Error(w, "Invalid image index", http.StatusBadRequest)
			return
		}
		index = parsed
	}
	ref, ok := it.ImageByType(r.PathValue("imageType"), index)
	if !ok {
		// Phase 2cp: missing art in a poster or capture
		// slot is answered by the default image — the
		// one branded placeholder every face converges
		// on — never by an error the faces would each
		// paper over differently. Any other slot keeps
		// its 404.
		if s.serveDefaultImage(w, r, r.PathValue("imageType")) {
			return
		}
		http.Error(w, "Image not found", http.StatusNotFound)
		return
	}
	f, err := os.Open(ref.Path)
	if err != nil {
		// A recorded file gone from disk is missing
		// art in every way a screen can tell: the
		// default answers for it the same way. (Art
		// that exists — even off-ratio — is found
		// art and serves itself, conformed.)
		if s.serveDefaultImage(w, r, r.PathValue("imageType")) {
			return
		}
		http.Error(w, "Image not found", http.StatusNotFound)
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		http.Error(w, "Image not found", http.StatusNotFound)
		return
	}
	// Phase 2cd: a maxWidth/maxHeight box in the query
	// may swap this serve for a cached downscaled
	// rendition; without one it is the original serve.
	identity := "item:" + it.ID + ":" + r.PathValue("imageType") + ":" + strconv.Itoa(index)
	s.serveImageSized(w, r, identity, f, ref.Path, info, ref.Tag, r.PathValue("imageType"))
}

func imageContentType(path string) string {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".png":
		return "image/png"
	case ".webp":
		return "image/webp"
	case ".gif":
		return "image/gif"
	}
	if ct := mime.TypeByExtension(filepath.Ext(path)); ct != "" {
		return ct
	}
	return "application/octet-stream"
}

func (s *Server) handleGetConfiguration(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.settings())
}

// handleUpdateConfiguration saves new settings. If the libraries
// changed, it rescans; a rescan failure still returns 200 with the
// saved settings plus a RescanError field, since the settings
// themselves were persisted successfully.
func (s *Server) handleUpdateConfiguration(w http.ResponseWriter, r *http.Request) {
	if s.Config == nil {
		http.Error(w, "No configuration store configured", http.StatusInternalServerError)
		return
	}
	old := s.Config.Get()
	var next config.Settings
	if err := json.NewDecoder(r.Body).Decode(&next); err != nil {
		http.Error(w, "Invalid JSON: "+err.Error(), http.StatusBadRequest)
		return
	}
	if err := s.Config.Update(next); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	saved := s.Config.Get()
	if librariesEqual(old.Libraries, saved.Libraries) {
		writeJSON(w, http.StatusOK, saved)
		return
	}
	if err := s.RescanLibraries(); err != nil {
		writeJSON(w, http.StatusOK, struct {
			config.Settings
			RescanError string `json:"RescanError"`
		}{Settings: saved, RescanError: err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, saved)
}

func librariesEqual(a, b []config.Library) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// handleLibraryRefresh mirrors Jellyfin's POST /Library/Refresh:
// rescan all configured libraries.
func (s *Server) handleLibraryRefresh(w http.ResponseWriter, r *http.Request) {
	if err := s.RescanLibraries(); err != nil {
		http.Error(w, "Rescan failed: "+err.Error(), http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(v)
}

func (s *Server) handleSystemInfo(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.systemInfoBody(r, false))
}

func (s *Server) handleLibraries(w http.ResponseWriter, r *http.Request) {
	libs := s.Store.Libraries()
	items := make([]*model.Item, len(libs))
	copy(items, libs)
	writeJSON(w, http.StatusOK, model.QueryResult{
		Items: items, TotalRecordCount: len(items), StartIndex: 0,
	})
}

// handleItems implements Jellyfin's /Items for the Phase 1 parameter
// subset: ParentId, Recursive, IncludeItemTypes, SearchTerm, Ids,
// SortBy, SortOrder, StartIndex, Limit. A request carrying a
// valid token (a signed-in client browsing the unscoped
// route) gets its items with UserData attached, as the
// user-scoped form returns; without one the answer is the
// Phase 1 shape, unchanged.
func (s *Server) handleItems(w http.ResponseWriter, r *http.Request) {
	query := queryFromRequest(r)
	// With no parent and no search, Jellyfin returns the root view
	// (the libraries). Mirror that.
	if query.ParentID == "" && query.SearchTerm == "" && len(query.IDs) == 0 && !query.Recursive {
		s.handleLibraries(w, r)
		return
	}
	res := s.Store.Query(query)
	if _, _, hasToken := s.requestUser(r); hasToken {
		writeJSON(w, http.StatusOK, userQueryResult{
			Items: s.projectItems(res.Items), TotalRecordCount: res.TotalRecordCount, StartIndex: res.StartIndex,
		})
		return
	}
	items := make([]*model.Item, len(res.Items))
	for i, it := range res.Items {
		items[i] = s.itemServed(it)
	}
	writeJSON(w, http.StatusOK, model.QueryResult{
		Items: items, TotalRecordCount: res.TotalRecordCount, StartIndex: res.StartIndex,
	})
}

func (s *Server) handleItem(w http.ResponseWriter, r *http.Request) {
	it, ok := s.Store.Get(r.PathValue("itemId"))
	if !ok {
		http.Error(w, "Item not found", http.StatusNotFound)
		return
	}
	if _, _, hasToken := s.requestUser(r); hasToken {
		writeJSON(w, http.StatusOK, s.projectItem(it))
		return
	}
	writeJSON(w, http.StatusOK, s.itemServed(it))
}

// handleSearchHints mirrors Jellyfin's /Search/Hints type-ahead:
// a skinny result (Id, Name, Type, matched term) rather than full DTOs.
func (s *Server) handleSearchHints(w http.ResponseWriter, r *http.Request) {
	term := r.URL.Query().Get("searchTerm")
	res := s.Store.Query(catalog.Query{SearchTerm: term, Recursive: true, SortBy: "SortName"})
	type hint struct {
		ItemID      string `json:"ItemId"`
		Name        string `json:"Name"`
		Type        string `json:"Type"`
		MatchedTerm string `json:"MatchedTerm"`
	}
	hints := []hint{}
	for _, it := range res.Items {
		if it.Type == model.KindCollectionFolder {
			continue
		}
		hints = append(hints, hint{ItemID: it.ID, Name: it.Name, Type: it.Type, MatchedTerm: term})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"SearchHints":      hints,
		"TotalRecordCount": len(hints),
	})
}

// handleStreamFile serves the /Videos/{itemId}/stream.{container}
// form (Jellyfin allows the container as a path suffix).
func (s *Server) handleStreamFile(w http.ResponseWriter, r *http.Request) {
	file := r.PathValue("file")
	if file != "stream" && !strings.HasPrefix(file, "stream.") {
		http.NotFound(w, r)
		return
	}
	s.handleStream(w, r)
}

// handleStream serves /Videos/{itemId}/stream[.ext].
//
// static=true (default): direct play. The original file is served
// with range processing — byte ranges return 206 with Content-Range,
// exactly Jellyfin's behaviour for a local file media source.
// static=false: progressive transcode through ffmpeg (when present),
// served non-seekable with Accept-Ranges: none, like Jellyfin's
// ProgressiveFileStream. Without ffmpeg it reports 501 rather than
// failing obscurely.
func (s *Server) handleStream(w http.ResponseWriter, r *http.Request) {
	it, ok := s.Store.Get(r.PathValue("itemId"))
	if !ok || len(it.MediaSources) == 0 {
		http.Error(w, "Item not found or has no media source", http.StatusNotFound)
		return
	}
	src := it.MediaSources[0]
	if src.Protocol != "File" {
		http.Error(w, "Only file sources are supported in Phase 1", http.StatusBadRequest)
		return
	}
	static := true
	if v := r.URL.Query().Get("static"); v != "" {
		static = truthy(v)
	}
	// The playback decision is logged with its reason, in
	// the shape of Jellyfin's TranscodeReason reporting
	// (Phase 2w): the decision this server makes for a
	// stream is driven by the client's static flag, and
	// naming it in the log turns future playback faults
	// into a log line instead of a hunt. This is the one
	// decision site for the stream route.
	if static {
		// Phase 2ax — the playback guard: Jellyfin's
		// StreamBuilder shape, where the server decides by
		// what the client can actually play. A static ask
		// from a BROWSER for a source no browser can decode
		// is answered with the progressive transcode
		// instead of the raw file: served raw, an
		// HEVC-in-MKV file is unplayable in every browser,
		// and the client's own fallback may never engage
		// (the 2026-11-25 Broly fault: three static asks in
		// two seconds, the raw MKV served each time, no
		// playback). Non-browser clients are untouched —
		// Kodi/JellyCon ask for the file itself and play
		// it natively, and they keep getting it byte for
		// byte.
		if label, unplayable := browserUnplayable(r.UserAgent(), it, src); unplayable {
			log.Printf("gofin: playback decision for %s: Transcode (reason: static ask from a browser for an unplayable source — %s)", it.ID, label)
			s.serveGuardedTranscode(w, r, it, src)
			return
		}
		log.Printf("gofin: playback decision for %s: DirectPlay (reason: static=true — the client asked for the file itself)", it.ID)
		s.serveDirectPlay(w, r, it, src.Path)
		return
	}
	log.Printf("gofin: playback decision for %s: Transcode (reason: static=false — the client asked for a transcode)", it.ID)
	s.serveTranscode(w, r, it, src)
}

// isBrowserUserAgent reports whether a user agent is a web
// browser's, by the server's own client vocabulary:
// clientLabels calls a UA "GoFin Web" when it carries the
// Mozilla token and no known app (Moonfin, Jellyfin, Kodi,
// VLC) claimed it first. Phase 2ax reuses that test rather
// than inventing a second one, so an app added to
// clientLabels is automatically outside the playback
// guard, and an empty UA is not a browser.
func isBrowserUserAgent(ua string) bool {
	client, _ := clientLabels(ua)
	return client == "GoFin Web"
}

// playabilityVerdict is the one playback-decision core
// (Phase 2ay): given a source and a predicate saying what a
// client class can play, it returns the "container/codec"
// label for the decision log and whether the source is
// unplayable for that class. The Phase 2ax browser guard
// and the Phase 2ay PlaybackInfo negotiation are two
// adapters over this core, so the stream route and the
// negotiation can never disagree about a source.
func playabilityVerdict(it *model.Item, src model.MediaSource, canPlay func(container, videoCodec string) bool) (string, bool) {
	container := strings.ToLower(src.Container)
	if container == "" {
		container = strings.ToLower(it.Container)
	}
	codec := ""
	for _, st := range src.MediaStreams {
		if st.Type == "Video" {
			codec = strings.ToLower(st.Codec)
			break
		}
	}
	label := container
	if codec != "" {
		label = container + "/" + codec
	}
	return label, !canPlay(container, codec)
}

// browserCanPlay is the browser predicate for the shared
// verdict core — the proven Phase 2ax truth table, kept
// tight to proven shapes:
//
//   - a container outside the web set (mp4/m4v/webm) that
//     is on the known non-web list — mkv, mka, avi, ts,
//     m2ts, mov — is unplayable whatever the codec: no
//     browser plays an MKV wrapper in a page;
//   - HEVC/H.265 video is unplayable outside the MP4
//     family (mp4/m4v): HEVC-in-MP4 keeps direct play
//     (Safari plays it), HEVC anywhere else does not.
//
// Anything not listed — an unlisted container, an unprobed
// codec in a web container — is playable: the file is
// served.
func browserCanPlay(container, codec string) bool {
	hevc := codec == "hevc" || codec == "h265" || codec == "h.265"
	mp4Family := container == "mp4" || container == "m4v"
	if hevc && container != "" && !mp4Family {
		return false
	}
	switch container {
	case "mkv", "mka", "avi", "ts", "m2ts", "mov":
		return false
	}
	return true
}

// browserUnplayable applies the Phase 2ax guard rule: for a
// browser client, is this source one no browser can play?
// It returns a "container/codec" label for the decision log
// and whether the guard fires. A non-browser or absent UA
// is never unplayable — those clients keep the pre-2ax
// behaviour, the file itself.
func browserUnplayable(ua string, it *model.Item, src model.MediaSource) (string, bool) {
	if !isBrowserUserAgent(ua) {
		return "", false
	}
	label, unplayable := playabilityVerdict(it, src, browserCanPlay)
	if !unplayable {
		return "", false
	}
	return label, true
}

func (s *Server) serveDirectPlay(w http.ResponseWriter, r *http.Request, it *model.Item, path string) {
	f, err := os.Open(path)
	if err != nil {
		http.Error(w, "Media file unavailable", http.StatusNotFound)
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		http.Error(w, "Media file unavailable", http.StatusInternalServerError)
		return
	}
	// The board's word (Phase 2ag): this request is stream
	// activity for the item's session. A Range start estimates
	// the position; a plain read from the top starts at zero;
	// anything else leaves the last estimate standing.
	pos := int64(-1)
	if p, ok := rangePosition(r, info.Size(), itemRuntimeTicks(it)); ok {
		pos = p
	} else if r.Header.Get("Range") == "" {
		pos = 0
	}
	s.notePlayback(r, it, "DirectPlay", nil, pos)
	// ServeContent provides the range processing: Accept-Ranges,
	// 206 + Content-Range for Range requests, 416 for bad ranges.
	w.Header().Set("Content-Type", contentTypeFor(it.Container, path))
	http.ServeContent(w, r, filepath.Base(path), info.ModTime(), f)
}

// serveGuardedTranscode serves the same progressive
// transcode as serveTranscode for a request the Phase 2ax
// playback guard rerouted (a browser's static ask for an
// unplayable source). The stream is identical; only the
// session noting differs — see serveTranscodeImpl.
func (s *Server) serveGuardedTranscode(w http.ResponseWriter, r *http.Request, it *model.Item, src model.MediaSource) {
	s.serveTranscodeImpl(w, r, it, src, true)
}

func (s *Server) serveTranscode(w http.ResponseWriter, r *http.Request, it *model.Item, src model.MediaSource) {
	s.serveTranscodeImpl(w, r, it, src, false)
}

func (s *Server) serveTranscodeImpl(w http.ResponseWriter, r *http.Request, it *model.Item, src model.MediaSource, guarded bool) {
	path := src.Path
	settings := s.settings()
	if !settings.TranscodingEnabled {
		http.Error(w, "Transcoding is disabled in Settings", http.StatusNotImplemented)
		return
	}
	configured := settings.FFmpegPath != ""
	ffmpeg := settings.FFmpegPath
	if !configured {
		var err error
		ffmpeg, err = exec.LookPath("ffmpeg")
		if err != nil {
			http.Error(w, "Transcoding unavailable: ffmpeg not found on this system", http.StatusNotImplemented)
			return
		}
	}
	// Progressive MP4 transcode, mirroring Jellyfin's approach of
	// streaming ffmpeg's output as it is produced. When VA-API
	// hardware acceleration is configured and usable, try it
	// first and fall back to the CPU path if it produces no
	// output (streamTranscode only commits once ffmpeg has
	// actually produced bytes).
	plan := progressivePlanForSource(src)
	// The Phase 2x HDR verdict rides with the transcode
	// decision (see hdrDecisionNote).
	if plan.hdrNote != "" {
		log.Printf("gofin: HDR decision for %s: %s", it.ID, plan.hdrNote)
	}
	attempts := [][]string{cpuTranscodeArgs(path, plan)}
	if settings.HardwareAcceleration == config.HWAccelVAAPI && s.vaapiUsable(ffmpeg, settings.VaapiDevice) {
		attempts = [][]string{vaapiTranscodeArgs(path, settings.VaapiDevice, plan), cpuTranscodeArgs(path, plan)}
	}
	// The board's word (Phase 2ag): the streaming handler is
	// the session — it registers now, counts its own bytes
	// into a position estimate as they flow, and ends when
	// the handler returns (stream finished or client gone).
	// A guarded transcode (Phase 2ax session truth) is the
	// exception: it is noted the way HLS notes its sessions
	// — registered now and kept current by the same byte
	// counting, but neither held live nor ended on return,
	// so the server's Transcode word decays on the stale
	// window instead of vanishing with the handler. The
	// client beside it reports its own session as
	// DirectPlay (from its side the ask simply worked);
	// the report path defers to this stamp (reporting.go),
	// and the stamp must still be there to defer to after
	// a short stream has finished.
	ps := s.notePlayback(r, it, "Transcode", transForPlan(plan), 0)
	if !guarded {
		s.markLivePlayback(ps)
		defer s.endPlayback(ps)
	}
	cw := &playbackCountingWriter{
		ResponseWriter: w, srv: s, ps: ps,
		totalBitrate: int64(plan.videoBitrate + plan.audioBitrate),
	}
	// Phase 2bi: the encode's attribution, for the report
	// a failure files (see errorreports.go). The session
	// it belongs to is the one just noted.
	attr := attributionForRequest(r, it, ps.id)
	var lastStartErr error
	var failKind string
	var failTail *tailWriter
	for _, args := range attempts {
		tail := &tailWriter{}
		committed, startErr, waitErr := streamTranscode(cw, r, ffmpeg, args, tail)
		if committed {
			// Committed, then the encoder died mid-stream:
			// a failure even though the response is long
			// gone — unless the death is the client's own
			// walk-away (the command runs under the
			// request's context), which files nothing.
			if waitErr != nil && r.Context().Err() == nil {
				s.fileErrorReport(attr, errKindDiedMidStream, tail.String())
			}
			return
		}
		if startErr != nil {
			lastStartErr = startErr
			failKind = errKindStartFailed
			failTail = tail
			continue
		}
		if r.Context().Err() != nil {
			// The client went away before the encoder
			// produced anything: not a failure, and
			// nobody is listening for an error page.
			return
		}
		// No output at all from this attempt. Remember
		// how it died; the report is filed once, below,
		// only when every attempt has failed — a VA-API
		// attempt that falls back to a healthy CPU
		// attempt files nothing.
		if waitErr != nil {
			failKind = errKindExitedEarly
		} else {
			failKind = errKindNoOutput
		}
		failTail = tail
	}
	if failKind != "" {
		out := ""
		if failTail != nil {
			out = failTail.String()
		}
		s.fileErrorReport(attr, failKind, out)
	}
	if lastStartErr != nil {
		if configured {
			http.Error(w, fmt.Sprintf("Transcoding unavailable: configured ffmpeg path %q failed to start: %v", ffmpeg, lastStartErr), http.StatusNotImplemented)
			return
		}
		http.Error(w, "Transcode failed to start", http.StatusInternalServerError)
		return
	}
	http.Error(w, "Transcoding failed: ffmpeg produced no output", http.StatusInternalServerError)
}

func contentTypeFor(container, path string) string {
	switch strings.ToLower(container) {
	case "mp4", "m4v":
		return "video/mp4"
	case "webm":
		return "video/webm"
	case "mkv":
		return "video/x-matroska"
	case "avi":
		return "video/x-msvideo"
	case "mov":
		return "video/quicktime"
	case "ts", "m2ts":
		return "video/mp2t"
	}
	if ct := mimeByExt(path); ct != "" {
		return ct
	}
	return "application/octet-stream"
}

func mimeByExt(path string) string {
	// Minimal fallback; the container switch above covers the
	// common video types.
	return ""
}

func truthy(v string) bool {
	return strings.EqualFold(v, "true") || v == "1"
}

func newSessionID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "gofin-session"
	}
	return hex.EncodeToString(b)
}

// ScanAndLoad scans all configured libraries into the store.
// Used at startup and available to tests.
func ScanAndLoad(store *catalog.Store, defs []scan.LibraryDef) error {
	var libs []*model.Item
	var all []*model.Item
	// Phase 2bv: the person-photo index is built from
	// the harvested People tree beside the catalog
	// snapshot (<data>/people/), installed on the
	// store so the People route serves from it, and
	// handed to the scanner so cast resolves against
	// it. An absent tree yields an empty index.
	peopleRoot := ""
	if dir := store.Dir(); dir != "" {
		peopleRoot = filepath.Join(dir, "people")
	}
	peopleIndex := catalog.BuildPeopleIndex(peopleRoot)
	store.SetPeopleIndex(peopleIndex)
	sc := scan.NewScanner()
	sc.People = peopleIndex
	sc.PeopleCacheDir = peopleRoot
	for _, def := range defs {
		lib, items, err := sc.ScanLibrary(def)
		if err != nil {
			return fmt.Errorf("scan %s (%s): %w", def.Name, def.Path, err)
		}
		libs = append(libs, lib)
		all = append(all, items...)
	}
	return store.Replace(libs, all)
}
