package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestDefaults(t *testing.T) {
	d := Defaults()
	if d.ServerName != "GoFin" {
		t.Errorf("ServerName = %q, want GoFin", d.ServerName)
	}
	if d.Libraries == nil || len(d.Libraries) != 0 {
		t.Errorf("Libraries = %v, want empty non-nil slice", d.Libraries)
	}
	if !d.TranscodingEnabled {
		t.Error("TranscodingEnabled = false, want true")
	}
	if d.FFmpegPath != "" {
		t.Errorf("FFmpegPath = %q, want empty", d.FFmpegPath)
	}
	if d.HardwareAcceleration != "none" {
		t.Errorf("HardwareAcceleration = %q, want none", d.HardwareAcceleration)
	}
	if d.VaapiDevice != "/dev/dri/renderD128" {
		t.Errorf("VaapiDevice = %q, want /dev/dri/renderD128", d.VaapiDevice)
	}
	if d.Theme != "dark" {
		t.Errorf("Theme = %q, want dark", d.Theme)
	}
	if d.Accent != "#00C8FF" {
		t.Errorf("Accent = %q, want #00C8FF", d.Accent)
	}
	if err := d.Validate(); err != nil {
		t.Errorf("Defaults should validate: %v", err)
	}
	// Every preset accent must validate.
	for name, hex := range AccentPresets {
		s := d
		s.Accent = hex
		if err := s.Validate(); err != nil {
			t.Errorf("preset %s (%s) should validate: %v", name, hex, err)
		}
	}
}

func TestOpenMissingFileReturnsDefaults(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	got := store.Get()
	want := Defaults()
	if got.ServerName != want.ServerName || got.Theme != want.Theme || got.Accent != want.Accent ||
		got.TranscodingEnabled != want.TranscodingEnabled || got.FFmpegPath != want.FFmpegPath ||
		len(got.Libraries) != 0 {
		t.Errorf("Get() = %+v, want defaults %+v", got, want)
	}
	if store.Path() != path {
		t.Errorf("Path() = %q, want %q", store.Path(), path)
	}
	// Open must not write the file.
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("Open created the file; stat err = %v", err)
	}
}

func TestUpdateRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "config.json") // parent dir created by Update
	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	next := Defaults()
	next.ServerName = "My Server"
	next.Theme = "light"
	next.Accent = "#7c5cff"
	next.TranscodingEnabled = false
	next.FFmpegPath = "/usr/bin/ffmpeg"
	next.Libraries = []Library{
		{Name: "Movies", Type: "movies", Path: "/media/movies"},
		{Name: "Shows", Type: "tvshows", Path: "/media/tv"},
	}
	if err := store.Update(next); err != nil {
		t.Fatal(err)
	}
	if got := store.Get(); !settingsEqual(got, next) {
		t.Errorf("Get() after Update = %+v, want %+v", got, next)
	}
	reopened, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := reopened.Get(); !settingsEqual(got, next) {
		t.Errorf("re-Open Get() = %+v, want %+v", got, next)
	}
}

func TestUpdateWritesValidJSON(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	next := Defaults()
	next.ServerName = "Written"
	if err := store.Update(next); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var decoded Settings
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("file is not valid JSON: %v", err)
	}
	if decoded.ServerName != "Written" {
		t.Errorf("decoded ServerName = %q, want Written", decoded.ServerName)
	}
}

func TestOpenCorruptJSONErrors(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(path); err == nil {
		t.Error("Open on corrupt JSON: want error, got nil")
	}
}

func TestOpenInvalidSettingsErrors(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	bad := Defaults()
	bad.Theme = "neon"
	raw, _ := json.Marshal(bad)
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(path); err == nil {
		t.Error("Open on invalid settings: want error, got nil")
	}
}

func TestValidateRejects(t *testing.T) {
	cases := map[string]func(*Settings){
		"bad theme":                 func(s *Settings) { s.Theme = "neon" },
		"bad accent":                func(s *Settings) { s.Accent = "#123456" },
		"bad library type":          func(s *Settings) { s.Libraries = []Library{{Name: "X", Type: "books", Path: "/x"}} },
		"empty server name":         func(s *Settings) { s.ServerName = "  " },
		"bad hardware acceleration": func(s *Settings) { s.HardwareAcceleration = "nvenc" },
		"vaapi with empty device": func(s *Settings) {
			s.HardwareAcceleration = "vaapi"
			s.VaapiDevice = ""
		},
		"vaapi with relative device": func(s *Settings) {
			s.HardwareAcceleration = "vaapi"
			s.VaapiDevice = "dev/dri/renderD128"
		},
		"relative device with acceleration none": func(s *Settings) {
			s.HardwareAcceleration = "none"
			s.VaapiDevice = "dev/dri/renderD128"
		},
		"empty library name": func(s *Settings) {
			s.Libraries = []Library{{Name: "", Type: "movies", Path: "/x"}}
		},
		"empty library path": func(s *Settings) {
			s.Libraries = []Library{{Name: "X", Type: "movies", Path: ""}}
		},
	}
	for name, mutate := range cases {
		s := Defaults()
		mutate(&s)
		if err := s.Validate(); err == nil {
			t.Errorf("%s: Validate() = nil, want error", name)
		}
	}
}

func TestUpdateRejectsInvalidAndKeepsOld(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	bad := Defaults()
	bad.Theme = "neon"
	if err := store.Update(bad); err == nil {
		t.Fatal("Update with bad theme: want error, got nil")
	}
	if got := store.Get(); got.Theme != "dark" {
		t.Errorf("settings changed after failed Update: Theme = %q", got.Theme)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("failed Update wrote the file; stat err = %v", err)
	}
}

func TestGetReturnsCopy(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	s := Defaults()
	s.Libraries = []Library{{Name: "Movies", Type: "movies", Path: "/media/movies"}}
	if err := store.Update(s); err != nil {
		t.Fatal(err)
	}
	got := store.Get()
	got.Libraries[0].Name = "Mutated"
	if again := store.Get(); again.Libraries[0].Name != "Movies" {
		t.Errorf("Get did not deep-copy Libraries: name = %q", again.Libraries[0].Name)
	}
}

func settingsEqual(a, b Settings) bool {
	if a.ServerName != b.ServerName || a.TranscodingEnabled != b.TranscodingEnabled ||
		a.FFmpegPath != b.FFmpegPath || a.HardwareAcceleration != b.HardwareAcceleration ||
		a.VaapiDevice != b.VaapiDevice || a.Theme != b.Theme || a.Accent != b.Accent ||
		len(a.Libraries) != len(b.Libraries) {
		return false
	}
	for i := range a.Libraries {
		if a.Libraries[i] != b.Libraries[i] {
			return false
		}
	}
	return true
}

func TestHardwareAccelerationRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	next := Defaults()
	next.HardwareAcceleration = "vaapi"
	next.VaapiDevice = "/dev/dri/renderD129"
	if err := store.Update(next); err != nil {
		t.Fatal(err)
	}
	if got := store.Get(); !settingsEqual(got, next) {
		t.Errorf("Get() after Update = %+v, want %+v", got, next)
	}
	reopened, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	got := reopened.Get()
	if got.HardwareAcceleration != "vaapi" {
		t.Errorf("reopened HardwareAcceleration = %q, want vaapi", got.HardwareAcceleration)
	}
	if got.VaapiDevice != "/dev/dri/renderD129" {
		t.Errorf("reopened VaapiDevice = %q, want /dev/dri/renderD129", got.VaapiDevice)
	}
	if !settingsEqual(got, next) {
		t.Errorf("re-Open Get() = %+v, want %+v", got, next)
	}
}

func TestTMDBAPIKeyRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := store.Get().TMDBAPIKey; got != "" {
		t.Errorf("default TMDBAPIKey = %q, want empty", got)
	}
	next := Defaults()
	next.TMDBAPIKey = "test-key-123"
	if err := store.Update(next); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var asMap map[string]any
	if err := json.Unmarshal(raw, &asMap); err != nil {
		t.Fatal(err)
	}
	if asMap["TMDBAPIKey"] != "test-key-123" {
		t.Errorf("marshalled JSON TMDBAPIKey = %v, want test-key-123", asMap["TMDBAPIKey"])
	}
	reopened, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := reopened.Get().TMDBAPIKey; got != "test-key-123" {
		t.Errorf("reopened TMDBAPIKey = %q, want test-key-123", got)
	}
}

// Phase 2ce: the arr links and the pending-delete arming
// switch round-trip through the settings file, and the
// switch defaults OFF — the phase ships disarmed.
func TestArrSettingsRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := store.Get(); got.SonarrURL != "" || got.RadarrURL != "" || got.PendingDeleteArmed {
		t.Errorf("defaults = sonarr %q radarr %q armed %v, want empty/empty/false", got.SonarrURL, got.RadarrURL, got.PendingDeleteArmed)
	}
	next := Defaults()
	next.SonarrURL = "http://sonarr.test:8989"
	next.SonarrAPIKey = "sonarr-key"
	next.RadarrURL = "http://radarr.test:7878"
	next.RadarrAPIKey = "radarr-key"
	next.PendingDeleteArmed = true
	if err := store.Update(next); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	got := reopened.Get()
	if got.SonarrURL != next.SonarrURL || got.SonarrAPIKey != next.SonarrAPIKey ||
		got.RadarrURL != next.RadarrURL || got.RadarrAPIKey != next.RadarrAPIKey ||
		!got.PendingDeleteArmed {
		t.Errorf("reopened arr settings = %+v, want %+v", got, next)
	}
}

func TestOpenMigratesLegacyAccent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	legacy := []byte(`{"ServerName":"GoFin","Libraries":[],"TranscodingEnabled":true,"FFmpegPath":"","Theme":"dark","Accent":"#00a4dc"}`)
	if err := os.WriteFile(path, legacy, 0o644); err != nil {
		t.Fatal(err)
	}
	s, err := Open(path)
	if err != nil {
		t.Fatalf("Open with legacy accent: %v", err)
	}
	if got := s.Get().Accent; got != "#00C8FF" {
		t.Fatalf("Accent = %q, want migrated #00C8FF", got)
	}
}

// TestUserNameDefaultAndMigration pins Phase 2d's one user:
// the defaults carry the name, and a settings file written
// before the user existed loads with the default name
// rather than failing validation.
func TestUserNameDefaultAndMigration(t *testing.T) {
	if got := Defaults().UserName; got != DefaultUserName {
		t.Errorf("Defaults().UserName = %q, want %q", got, DefaultUserName)
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	legacy := `{"ServerName":"GoFin","Libraries":[],"TranscodingEnabled":true,"HardwareAcceleration":"none","VaapiDevice":"/dev/dri/renderD128","Theme":"dark","Accent":"#00C8FF"}`
	if err := os.WriteFile(path, []byte(legacy), 0o644); err != nil {
		t.Fatal(err)
	}
	store, err := Open(path)
	if err != nil {
		t.Fatalf("legacy settings refused: %v", err)
	}
	if got := store.Get().UserName; got != DefaultUserName {
		t.Errorf("migrated UserName = %q, want %q", got, DefaultUserName)
	}
}
