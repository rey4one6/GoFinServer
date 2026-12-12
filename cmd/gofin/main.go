// GoFin — a Jellyfin-style media server written in Go.
//
// GoFin is a study/port of Jellyfin's design (Jellyfin is GPLv2,
// github.com/jellyfin/jellyfin): its library scanning and filename
// parsing rules, its API route shapes, its item model and its
// streaming approach, re-implemented in Go. See README.md and
// ARCHITECTURE.md in the project root.
package main

import (
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"gofin/internal/catalog"
	"gofin/internal/config"
	"gofin/internal/model"
	"gofin/internal/scan"
	"gofin/internal/server"
	"gofin/internal/webui"
)

const version = "0.107.1-phase2di"

// libFlags collects repeatable -lib "Name:type:path" flags.
type libFlags []scan.LibraryDef

func (l *libFlags) String() string { return fmt.Sprint(*l) }

func (l *libFlags) Set(v string) error {
	parts := strings.SplitN(v, ":", 3)
	if len(parts) != 3 {
		return fmt.Errorf("want Name:type:path, got %q", v)
	}
	typ := strings.ToLower(parts[1])
	switch typ {
	case model.CollectionMovies, model.CollectionTVShows, model.CollectionMixed, model.CollectionHomeVideos:
	default:
		return fmt.Errorf("unknown library type %q (want movies|tvshows|mixed|homevideos)", parts[1])
	}
	*l = append(*l, scan.LibraryDef{Name: parts[0], Type: typ, Path: parts[2]})
	return nil
}

func main() {
	var libs libFlags
	addr := flag.String("addr", ":8096", "listen address (Jellyfin's default port is 8096)")
	addr2 := flag.String("addr2", "", "second listen address — the iPhone-client door (Phase 2ay); empty = off. Same server, same handler, same state: one process serving both doors.")
	dataFile := flag.String("data", "data/catalog.json", "catalog snapshot file")
	configFile := flag.String("config", "data/config.json", "settings file")
	rescan := flag.Bool("rescan", false, "force a rescan even if a catalog snapshot exists")
	flag.Var(&libs, "lib", `library definition "Name:type:path" (repeatable), e.g. -lib "Movies:movies:/media/movies"`)
	flag.Parse()

	cfg, err := config.Open(*configFile)
	if err != nil {
		log.Fatalf("could not load settings: %v", err)
	}

	// Effective libraries: -lib flags win for this run and are
	// written into the settings so the UI/API reflect them;
	// otherwise the persisted settings' libraries are used.
	var effective []scan.LibraryDef
	if len(libs) > 0 {
		effective = []scan.LibraryDef(libs)
		next := cfg.Get()
		next.Libraries = make([]config.Library, len(libs))
		for i, def := range libs {
			next.Libraries[i] = config.Library{Name: def.Name, Type: def.Type, Path: def.Path}
		}
		if err := cfg.Update(next); err != nil {
			log.Printf("warning: could not save -lib libraries into settings: %v (continuing with the in-memory settings)", err)
		}
	} else {
		for _, lib := range cfg.Get().Libraries {
			effective = append(effective, scan.LibraryDef{Name: lib.Name, Type: lib.Type, Path: lib.Path})
		}
	}

	store := catalog.New(*dataFile)
	if !*rescan {
		if err := store.Load(); err != nil {
			log.Printf("warning: could not load catalog snapshot: %v", err)
		}
	}

	srv := server.New(store, cfg, version)
	srv.ImageCacheDir = filepath.Join(filepath.Dir(*dataFile), "images")
	// HLS transcode scratch lives beside the catalog snapshot
	// too (Phase 2u): disk-backed, under the same data dir the
	// service already writes catalog/config/images to — never
	// the OS temp dir, which on the GoFin VM is a 1.9G tmpfs that
	// full-length sessions filled completely. The startup
	// sweep clears any previous run's dead session dirs
	// before they can accumulate on disk.
	srv.TranscodeDir = filepath.Join(filepath.Dir(*dataFile), "transcode")
	srv.SweepStaleTranscodeScratch()
	// Poster/face renditions (Phase 2cd) cache beside
	// the transcode scratch: downscaled art a client
	// asked for with a size box, kept under the data
	// dir so the cache survives restarts on real disk.
	srv.ImageRenditionDir = filepath.Join(filepath.Dir(*dataFile), "imagecache")
	// User state (Phase 2am): watched flags, resume points,
	// likes and sign-in tokens persist beside the catalog
	// snapshot, so a restart costs the household nothing.
	// LoadUserState never fails startup — a missing file is
	// a first run, a corrupt one is moved aside and logged.
	srv.UserStateFile = filepath.Join(filepath.Dir(*dataFile), "userdata.json")
	srv.LoadUserState()
	// Encoder error reports (Phase 2bi): the filed
	// reports persist beside the user state, so the
	// evidence of a failed transcode survives the
	// restart that might follow it. LoadErrorReports
	// never fails startup — a missing file is a first
	// run, a corrupt one is moved aside and logged.
	srv.ErrorReportsFile = filepath.Join(filepath.Dir(*dataFile), "errorreports.json")
	srv.LoadErrorReports()
	// Pending deletions (Phase 2ce): the thumbs-down
	// records persist beside the error reports, so a
	// grace week survives the restarts inside it.
	// LoadPendingDeletions never fails startup — a
	// missing file is a first run, a corrupt one is
	// moved aside and logged.
	srv.PendingDeleteFile = filepath.Join(filepath.Dir(*dataFile), "pending-deletions.json")
	srv.LoadPendingDeletions()

	if len(effective) > 0 {
		start := time.Now()
		if err := srv.RescanLibraries(); err != nil {
			log.Fatalf("scan failed: %v", err)
		}
		log.Printf("scanned %d libraries, %d items in %s", len(effective), store.Count(), time.Since(start).Round(time.Millisecond))
	} else if store.Count() == 0 {
		log.Printf("no libraries configured and no snapshot found; serving an empty catalog (add -lib flags or configure libraries in Settings)")
	}
	// Phase 2ch (WO 041): the server refreshes itself
	// every 12 hours from here — the same full refresh
	// POST /Library/Refresh runs, on a timer, so the
	// catalog and its TMDB metadata never sit stale.
	// Started after the startup scan; the first timed
	// fire is one interval out.
	srv.StartAutoRefresh()
	// Phase 2ay: one server, two doors. Everything above —
	// the settings, the catalog scan, the user-state load,
	// the transcode sweep — happened exactly once, before
	// any listener starts; the second door is only a second
	// socket bound to the same handler, never a second
	// server with state of its own.
	//
	// Phase 2az: the second door also gets its own FACE.
	// Its handler is the same server wrapped in
	// webui.WithIPhoneFace, which stamps each request's
	// context; the web UI renders the iPhone composition
	// (the settled GoFin — iPhone Preview) for stamped
	// requests and today's face for unstamped ones. The
	// stamp is the ONLY difference between the doors:
	// every API route answers identically on both,
	// because the API never reads the stamp to decide
	// anything. Selection is by door — never by user
	// agent or width — so a phone on 8096 gets today's
	// face and a desktop window on 8097 gets the iPhone
	// face. The one read the API does make (Phase 2bi)
	// is a label, not a decision: a filed error report
	// names the door it came through, from the stamp.
	if *addr2 != "" {
		log.Printf("GoFin %s listening on %s and %s (web UI at /, API at /Items, /UserViews, /Videos/{id}/stream; %s is the iPhone door, serving the iPhone face)", version, *addr, *addr2, *addr2)
	} else {
		log.Printf("GoFin %s listening on %s (web UI at /, API at /Items, /UserViews, /Videos/{id}/stream)", version, *addr)
	}
	doors := []door{
		{addr: *addr, handler: srv},
		{addr: *addr2, handler: webui.WithIPhoneFace(srv)},
	}
	if err := serveHTTP(doors...); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// door is one listen address with the handler that
// answers on it. The two doors share the one server;
// the second door's handler is the same server behind
// the iPhone-face stamp (Phase 2az — see main).
type door struct {
	addr    string
	handler http.Handler
}

// serveHTTP binds one HTTP server per door with a
// non-empty address and serves them concurrently.
// Every listener is bound synchronously before any
// serving starts, so a bind failure surfaces before
// the process looks up (and tests get real, bound
// ports). Empty addresses are skipped, so a run with
// no second door is the old single-listener behaviour.
// It blocks until the first server fails and returns
// that error.
func serveHTTP(doors ...door) error {
	type boundServer struct {
		srv *http.Server
		ln  net.Listener
	}
	var bound []boundServer
	for _, d := range doors {
		if d.addr == "" {
			continue
		}
		ln, err := net.Listen("tcp", d.addr)
		if err != nil {
			for _, b := range bound {
				b.ln.Close()
			}
			return fmt.Errorf("listen on %s: %w", d.addr, err)
		}
		bound = append(bound, boundServer{
			srv: &http.Server{Handler: d.handler, ReadHeaderTimeout: 10 * time.Second},
			ln:  ln,
		})
	}
	if len(bound) == 0 {
		return fmt.Errorf("no listen addresses given")
	}
	errs := make(chan error, len(bound))
	for _, b := range bound {
		go func() { errs <- b.srv.Serve(b.ln) }()
	}
	return <-errs
}
