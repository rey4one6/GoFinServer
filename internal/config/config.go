// Package config is GoFin's persisted settings system.
//
// Settings live in a single JSON file (default data/config.json),
// guarded by a file-backed Store. The JSON field names are part of
// the API contract: GET/POST /System/Configuration exchanges this
// shape directly, and the web UI settings page renders from it.
package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"gofin/internal/model"
)

// Library is one configured library root in the settings file.
type Library struct {
	Name string `json:"Name"`
	Type string `json:"Type"` // movies | tvshows | mixed | homevideos
	Path string `json:"Path"`
}

// Hardware acceleration values for Settings.HardwareAcceleration,
// mirroring Jellyfin's EncodingOptions.HardwareAccelerationType.
const (
	HWAccelNone  = "none"
	HWAccelVAAPI = "vaapi"
)

// DefaultVaapiDevice is the default VA-API render device, matching
// Jellyfin's VaapiDevice default.
const DefaultVaapiDevice = "/dev/dri/renderD128"

// Settings is GoFin's persisted server configuration.
type Settings struct {
	ServerName           string    `json:"ServerName"`
	Libraries            []Library `json:"Libraries"`
	TranscodingEnabled   bool      `json:"TranscodingEnabled"`
	FFmpegPath           string    `json:"FFmpegPath"`           // "" = find "ffmpeg" on PATH
	HardwareAcceleration string    `json:"HardwareAcceleration"` // "none" | "vaapi"
	VaapiDevice          string    `json:"VaapiDevice"`          // VA-API render device, used only when HardwareAcceleration is "vaapi"
	TMDBAPIKey           string    `json:"TMDBAPIKey"`           // "" = TMDB metadata lookup disabled
	// The arr links (Phase 2ce): Sonarr/Radarr base URLs
	// and API keys for the thumbs-down mechanism (unmonitor
	// now, delete after a week's grace — see the server's
	// pendingdelete.go). An empty URL or key leaves that
	// app unlinked and the mechanism inert for its items:
	// thumbs then behave exactly as they did before 2ce.
	SonarrURL    string `json:"SonarrURL"`    // "" = Sonarr not linked
	SonarrAPIKey string `json:"SonarrAPIKey"` // "" = Sonarr not linked
	RadarrURL    string `json:"RadarrURL"`    // "" = Radarr not linked
	RadarrAPIKey string `json:"RadarrAPIKey"` // "" = Radarr not linked
	// PendingDeleteArmed is the arming switch for the
	// Phase 2ce sweep (default false — the phase ships
	// disarmed): only when true does a pending deletion
	// whose grace week has run out actually delete
	// anything. Marking and cancelling work either way.
	PendingDeleteArmed bool   `json:"PendingDeleteArmed"`
	Theme              string `json:"Theme"`  // "dark" | "light"
	Accent             string `json:"Accent"` // one of the preset hex values
	// The one user (Phase 2d): Jellyfin clients sign in as
	// this user. UserPasswordHash is the hex SHA-256 of the
	// password — the hash is what persists, never the
	// password; "" means no password is configured and the
	// account is passwordless.
	UserName         string `json:"UserName"`
	UserPasswordHash string `json:"UserPasswordHash"`
}

// AccentPreset is one named accent colour choice.
type AccentPreset struct {
	Name string
	Hex  string
}

// AccentPresetList is the ordered list of accent presets; the UI
// renders its select from these.
var AccentPresetList = []AccentPreset{
	{Name: "Blue", Hex: "#00C8FF"}, // OSMC skin SelectedColor
	{Name: "Purple", Hex: "#7c5cff"},
	{Name: "Orange", Hex: "#e8862e"},
	{Name: "Green", Hex: "#43a047"},
	{Name: "Red", Hex: "#d64545"},
}

// AccentPresets maps preset name -> hex value.
var AccentPresets = func() map[string]string {
	m := make(map[string]string, len(AccentPresetList))
	for _, p := range AccentPresetList {
		m[p.Name] = p.Hex
	}
	return m
}()

// DefaultUserName is the one user's out-of-the-box name
// (Phase 2d).
const DefaultUserName = "User"

// Defaults returns the out-of-the-box settings.
func Defaults() Settings {
	return Settings{
		ServerName:           "GoFin",
		Libraries:            []Library{},
		TranscodingEnabled:   true,
		FFmpegPath:           "",
		HardwareAcceleration: HWAccelNone,
		VaapiDevice:          DefaultVaapiDevice,
		Theme:                "dark",
		Accent:               "#00C8FF",
		UserName:             DefaultUserName,
	}
}

// Validate checks the settings are internally consistent.
func (s Settings) Validate() error {
	if strings.TrimSpace(s.ServerName) == "" {
		return fmt.Errorf("ServerName must not be empty")
	}
	if strings.TrimSpace(s.UserName) == "" {
		return fmt.Errorf("UserName must not be empty")
	}
	switch s.Theme {
	case "dark", "light":
	default:
		return fmt.Errorf("Theme must be \"dark\" or \"light\", got %q", s.Theme)
	}
	if !validAccent(s.Accent) {
		return fmt.Errorf("Accent %q is not one of the preset accent colours", s.Accent)
	}
	switch s.HardwareAcceleration {
	case HWAccelNone, HWAccelVAAPI:
	default:
		return fmt.Errorf("HardwareAcceleration must be \"none\" or \"vaapi\", got %q", s.HardwareAcceleration)
	}
	if s.HardwareAcceleration == HWAccelVAAPI && strings.TrimSpace(s.VaapiDevice) == "" {
		return fmt.Errorf("VaapiDevice must not be empty when HardwareAcceleration is \"vaapi\"")
	}
	if s.VaapiDevice != "" && !filepath.IsAbs(s.VaapiDevice) {
		return fmt.Errorf("VaapiDevice must be an absolute path, got %q", s.VaapiDevice)
	}
	for i, lib := range s.Libraries {
		if strings.TrimSpace(lib.Name) == "" {
			return fmt.Errorf("Libraries[%d]: Name must not be empty", i)
		}
		// Library types are model.Collection* values (literals used
		// here via the constants; config does not import scan).
		switch lib.Type {
		case model.CollectionMovies, model.CollectionTVShows, model.CollectionMixed, model.CollectionHomeVideos:
		default:
			return fmt.Errorf("Libraries[%d]: Type must be movies, tvshows, mixed or homevideos, got %q", i, lib.Type)
		}
		if strings.TrimSpace(lib.Path) == "" {
			return fmt.Errorf("Libraries[%d]: Path must not be empty", i)
		}
	}
	return nil
}

func validAccent(accent string) bool {
	for _, p := range AccentPresetList {
		if strings.EqualFold(accent, p.Hex) {
			return true
		}
	}
	return false
}

// Store is a file-backed, mutex-guarded holder for Settings.
type Store struct {
	mu       sync.RWMutex
	path     string
	settings Settings
}

// Open loads settings from path. If the file does not exist, the
// store holds Defaults() in memory; the file is not written until
// the first Update. Corrupt JSON or invalid settings are an error.
func Open(path string) (*Store, error) {
	s := &Store{path: path, settings: Defaults()}
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return s, nil
		}
		return nil, fmt.Errorf("read settings %s: %w", path, err)
	}
	var loaded Settings
	if err := json.Unmarshal(data, &loaded); err != nil {
		return nil, fmt.Errorf("parse settings %s: %w", path, err)
	}
	if loaded.Libraries == nil {
		loaded.Libraries = []Library{}
	}
	// Legacy migration: the pre-OSMC "Blue" preset was #00a4dc. It is
	// no longer a valid preset, so a settings file saved with it would
	// fail validation and the server would refuse to start. Rewrite it
	// to the current Blue (#00C8FF, OSMC's SelectedColor) on load.
	if strings.EqualFold(loaded.Accent, "#00a4dc") {
		loaded.Accent = "#00C8FF"
	}
	// Legacy migration: settings files written before hardware
	// acceleration existed carry no HardwareAcceleration/VaapiDevice;
	// fill in the defaults so they still validate on load.
	if loaded.HardwareAcceleration == "" {
		loaded.HardwareAcceleration = HWAccelNone
	}
	if loaded.VaapiDevice == "" {
		loaded.VaapiDevice = DefaultVaapiDevice
	}
	// Legacy migration: settings files written before the
	// user existed (Phase 2d) carry no UserName; the one
	// user gets the default name.
	if loaded.UserName == "" {
		loaded.UserName = DefaultUserName
	}
	if err := loaded.Validate(); err != nil {
		return nil, fmt.Errorf("invalid settings %s: %w", path, err)
	}
	s.settings = loaded
	return s, nil
}

// Path returns the settings file path.
func (s *Store) Path() string { return s.path }

// Get returns a copy of the current settings (the Libraries slice
// is deep-copied).
func (s *Store) Get() Settings {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return copySettings(s.settings)
}

// Update validates next, persists it atomically (temp file in the
// same directory + rename, creating the parent dir if needed), then
// swaps it in memory.
func (s *Store) Update(next Settings) error {
	if next.Libraries == nil {
		next.Libraries = []Library{}
	}
	if err := next.Validate(); err != nil {
		return err
	}
	data, err := json.MarshalIndent(next, "", "  ")
	if err != nil {
		return fmt.Errorf("encode settings: %w", err)
	}
	data = append(data, '\n')
	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create settings dir %s: %w", dir, err)
	}
	tmp, err := os.CreateTemp(dir, ".config-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp settings file: %w", err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName) // no-op after a successful rename
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return fmt.Errorf("write settings: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("write settings: %w", err)
	}
	if err := os.Rename(tmpName, s.path); err != nil {
		return fmt.Errorf("save settings %s: %w", s.path, err)
	}
	s.mu.Lock()
	s.settings = copySettings(next)
	s.mu.Unlock()
	return nil
}

func copySettings(in Settings) Settings {
	out := in
	if in.Libraries != nil {
		out.Libraries = make([]Library, len(in.Libraries))
		copy(out.Libraries, in.Libraries)
	}
	return out
}
