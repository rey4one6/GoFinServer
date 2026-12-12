package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gofin/internal/catalog"
	"gofin/internal/config"
	"gofin/internal/model"
	"gofin/internal/server"
	"gofin/internal/webui"
)

// Phase 2ay: the second door. serveHTTP must bind every
// non-empty address — the 8097 iPhone-client door is
// the same server behind a second socket — and skip
// empty addresses, so the single-door run is unchanged.
// Phase 2az gives each door its own handler: the same
// server, the second door's wrapped in the iPhone-face
// stamp, so the doors share every answer except the
// web UI's face.

// freeAddr reserves an ephemeral port and releases it,
// returning its address for serveHTTP to bind.
func freeAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	if err := ln.Close(); err != nil {
		t.Fatal(err)
	}
	return addr
}

func getBody(t *testing.T, url string) string {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		resp, err := http.Get(url)
		if err == nil {
			body, rerr := io.ReadAll(resp.Body)
			resp.Body.Close()
			if rerr != nil {
				t.Fatalf("read %s: %v", url, rerr)
			}
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("GET %s: status %d", url, resp.StatusCode)
			}
			return string(body)
		}
		if time.Now().After(deadline) {
			t.Fatalf("GET %s never answered: %v", url, err)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestServeHTTPTwoPortsSameHandler(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = io.WriteString(w, "gofin:"+r.URL.Path)
	})
	addr1, addr2 := freeAddr(t), freeAddr(t)
	errCh := make(chan error, 1)
	// The empty middle address is the -addr2-off shape:
	// skipped, not an error.
	go func() {
		errCh <- serveHTTP(
			door{addr: addr1, handler: handler},
			door{addr: "", handler: handler},
			door{addr: addr2, handler: handler},
		)
	}()

	for _, path := range []string{"/", "/Items"} {
		body1 := getBody(t, "http://"+addr1+path)
		body2 := getBody(t, "http://"+addr2+path)
		if body1 != body2 {
			t.Errorf("path %s: door bodies differ: %q vs %q", path, body1, body2)
		}
		if body1 != "gofin:"+path {
			t.Errorf("path %s: body = %q, want the shared handler's answer", path, body1)
		}
	}

	// serveHTTP runs until a server fails; it must still
	// be running now.
	select {
	case err := <-errCh:
		t.Fatalf("serveHTTP returned early: %v", err)
	default:
	}
}

func TestServeHTTPNoAddresses(t *testing.T) {
	handler := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})
	if err := serveHTTP(door{addr: "", handler: handler}, door{addr: "", handler: handler}); err == nil {
		t.Error("serveHTTP with only empty addresses: got nil error, want the no-addresses error")
	}
	if err := serveHTTP(); err == nil {
		t.Error("serveHTTP with no doors: got nil error, want the no-addresses error")
	}
}

// Phase 2az: a door answers with its OWN handler. The
// iPhone door's handler is the same server wrapped in
// webui.WithIPhoneFace; this pins the mechanism at the
// binary's own layer — the stamp is present on the
// second door's requests and absent on the first's.
func TestServeHTTPDoorsCarryTheirOwnHandlers(t *testing.T) {
	echo := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if webui.IPhoneFace(r) {
			_, _ = io.WriteString(w, "iphone=true")
			return
		}
		_, _ = io.WriteString(w, "iphone=false")
	})
	addr1, addr2 := freeAddr(t), freeAddr(t)
	errCh := make(chan error, 1)
	go func() {
		errCh <- serveHTTP(
			door{addr: addr1, handler: echo},
			door{addr: addr2, handler: webui.WithIPhoneFace(echo)},
		)
	}()
	if body := getBody(t, "http://"+addr1+"/"); body != "iphone=false" {
		t.Errorf("first door body = %q, want iphone=false (no stamp)", body)
	}
	if body := getBody(t, "http://"+addr2+"/"); body != "iphone=true" {
		t.Errorf("second door body = %q, want iphone=true (the stamp)", body)
	}
	select {
	case err := <-errCh:
		t.Fatalf("serveHTTP returned early: %v", err)
	default:
	}
}

// Phase 2az, the invariant the whole phase stands on:
// the two doors differ ONLY in the web UI's face. The
// API — item answers and the PlaybackInfo negotiation
// — is byte-identical across doors (the negotiation's
// per-request PlaySessionId aside), while the pages
// themselves render each door's own composition.
func TestTwoDoorsAPIIdentical(t *testing.T) {
	lib := &model.Item{ID: "lib-movies", Name: "Movies", Type: model.KindCollectionFolder, CollectionType: model.CollectionMovies, IsFolder: true, ChildCount: 1}
	movie := &model.Item{
		ID: "movie-door", Name: "Door Test Film", Type: model.KindMovie, MediaType: "Video",
		ParentID: "lib-movies", ProductionYear: 2024, Container: "mkv",
		MediaSources: []model.MediaSource{{
			ID: "ms-door", Protocol: "File", Path: "/films/door.mkv", Container: "mkv", Bitrate: 4_000_000,
			MediaStreams: []model.MediaStream{
				{Type: "Video", Index: 0, Codec: "h264", Width: 1920, Height: 1080},
				{Type: "Audio", Index: 1, Codec: "aac", Channels: 2, IsDefault: true},
			},
		}},
	}
	store := catalog.New("")
	if err := store.Replace([]*model.Item{lib}, []*model.Item{movie}); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Open(filepath.Join(t.TempDir(), "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	srv := server.New(store, cfg, "test")
	addr1, addr2 := freeAddr(t), freeAddr(t)
	errCh := make(chan error, 1)
	go func() {
		errCh <- serveHTTP(
			door{addr: addr1, handler: srv},
			door{addr: addr2, handler: webui.WithIPhoneFace(srv)},
		)
	}()

	// The API item answer is the same bytes on both.
	item1 := getBody(t, "http://"+addr1+"/Items/movie-door")
	item2 := getBody(t, "http://"+addr2+"/Items/movie-door")
	if item1 != item2 {
		t.Errorf("GET /Items/{id} differs across doors:\n door1: %s\n door2: %s", item1, item2)
	}

	// The negotiation answers identically too, the
	// per-request session id aside.
	profile := []byte(`{"DeviceProfile":{"Name":"vlc","DirectPlayProfiles":[{"Container":"mkv","Type":"Video","VideoCodec":"h264","AudioCodec":"aac"}]}}`)
	negotiate := func(addr string) map[string]any {
		resp, err := http.Post("http://"+addr+"/Items/movie-door/PlaybackInfo", "application/json", bytes.NewReader(profile))
		if err != nil {
			t.Fatalf("POST PlaybackInfo on %s: %v", addr, err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("POST PlaybackInfo on %s: status %d", addr, resp.StatusCode)
		}
		var out map[string]any
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			t.Fatalf("decode PlaybackInfo from %s: %v", addr, err)
		}
		delete(out, "PlaySessionId")
		return out
	}
	n1, n2 := negotiate(addr1), negotiate(addr2)
	b1, _ := json.Marshal(n1)
	b2, _ := json.Marshal(n2)
	if string(b1) != string(b2) {
		t.Errorf("PlaybackInfo differs across doors:\n door1: %s\n door2: %s", b1, b2)
	}
	// And the answer itself is the direct-play verdict
	// the profile earns (the fixture is an H.264 MKV
	// the posted profile declares) — the doors agree
	// because the negotiation never saw the stamp.
	sources, _ := n1["MediaSources"].([]any)
	if len(sources) != 1 {
		t.Fatalf("PlaybackInfo carries %d media sources, want 1", len(sources))
	}
	if src, _ := sources[0].(map[string]any); src["SupportsDirectPlay"] != true {
		t.Errorf("PlaybackInfo SupportsDirectPlay = %v, want true for the declared profile", src["SupportsDirectPlay"])
	}

	// The pages differ by door: the tab bar stands on
	// the iPhone door's renders and nowhere on the
	// first door's.
	home1 := getBody(t, "http://"+addr1+"/")
	home2 := getBody(t, "http://"+addr2+"/")
	if strings.Contains(home1, `class="tabbar"`) {
		t.Error("first door's home renders the iPhone tab bar")
	}
	if !strings.Contains(home2, `class="tabbar"`) {
		t.Error("second door's home does not render the iPhone tab bar")
	}
	itemPage1 := getBody(t, "http://"+addr1+"/web/item/movie-door")
	itemPage2 := getBody(t, "http://"+addr2+"/web/item/movie-door")
	if strings.Contains(itemPage1, `class="tabbar"`) {
		t.Error("first door's item page renders the iPhone tab bar")
	}
	if !strings.Contains(itemPage2, `class="tabbar"`) {
		t.Error("second door's item page does not render the iPhone tab bar")
	}

	select {
	case err := <-errCh:
		t.Fatalf("serveHTTP returned early: %v", err)
	default:
	}
}
