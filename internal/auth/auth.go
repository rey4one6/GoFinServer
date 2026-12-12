// Package auth is GoFin's Jellyfin client-compatibility
// layer (Phase 2d): the MediaBrowser header parsing, the
// one user's identity, password hashing, and the
// access-token store that Jellyfin clients (JellyCon on
// Kodi first) sign in against.
//
// The design lives in reference/notes/auth-clients.md. The
// shape of the thing, briefly: one user (from settings), a
// stable GUID-shaped user Id derived from the name, tokens
// minted per sign-in. The store itself is in memory; since
// Phase 2am the server layer snapshots it to disk (see
// Sessions/Restore below and internal/server/userstate.go),
// so a restart no longer signs every client out. Without a
// state file wired, the store is memory-only, as in 2d.
package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"net/http"
	"strings"
	"sync"
	"time"

	"gofin/internal/model"
)

// ClientInfo is the identity a client declares in its
// MediaBrowser authorization header, plus the token it
// carries once signed in.
type ClientInfo struct {
	Client   string
	Device   string
	DeviceID string
	Version  string
	Token    string
}

// ParseMediaBrowserHeader parses an Authorization (or
// X-Emby-Authorization) header value of Jellyfin's shape:
//
//	MediaBrowser Client="JellyCon", Device="TV", DeviceId="…", Version="…", Token="…"
//
// Pairs are comma-separated key="value"; a quoted value may
// itself contain commas. ok is false when the value is not
// a MediaBrowser header at all.
func ParseMediaBrowserHeader(v string) (info ClientInfo, ok bool) {
	v = strings.TrimSpace(v)
	if !strings.HasPrefix(v, "MediaBrowser ") {
		return info, false
	}
	rest := strings.TrimSpace(strings.TrimPrefix(v, "MediaBrowser "))
	for _, pair := range splitPairs(rest) {
		k, val, found := strings.Cut(pair, "=")
		if !found {
			continue
		}
		val = strings.TrimSpace(val)
		if len(val) >= 2 && val[0] == '"' && val[len(val)-1] == '"' {
			val = val[1 : len(val)-1]
		}
		switch strings.ToLower(strings.TrimSpace(k)) {
		case "client":
			info.Client = val
		case "device":
			info.Device = val
		case "deviceid":
			info.DeviceID = val
		case "version":
			info.Version = val
		case "token":
			info.Token = val
		}
	}
	return info, true
}

// splitPairs splits a MediaBrowser pair list on commas that
// are not inside quotes.
func splitPairs(s string) []string {
	var out []string
	var cur strings.Builder
	inQuote := false
	for _, c := range s {
		switch {
		case c == '"':
			inQuote = !inQuote
			cur.WriteRune(c)
		case c == ',' && !inQuote:
			out = append(out, cur.String())
			cur.Reset()
		default:
			cur.WriteRune(c)
		}
	}
	if strings.TrimSpace(cur.String()) != "" {
		out = append(out, cur.String())
	}
	return out
}

// ClientFromRequest reads the client's declared identity
// from the request: the Authorization header first, then
// X-Emby-Authorization (the header JellyCon sends). The
// token may also ride alone in X-Emby-Token or
// X-MediaBrowser-Token; those fill Token when the
// authorization header carried none.
func ClientFromRequest(r *http.Request) ClientInfo {
	info, _ := ParseMediaBrowserHeader(r.Header.Get("Authorization"))
	if info.Client == "" && info.Token == "" {
		if alt, ok := ParseMediaBrowserHeader(r.Header.Get("X-Emby-Authorization")); ok {
			info = alt
		}
	}
	if info.Token == "" {
		if t := r.Header.Get("X-Emby-Token"); t != "" {
			info.Token = t
		} else if t := r.Header.Get("X-MediaBrowser-Token"); t != "" {
			info.Token = t
		}
	}
	return info
}

// TokenFromRequest is ClientFromRequest's token alone.
func TokenFromRequest(r *http.Request) string {
	return ClientFromRequest(r).Token
}

// HashPassword is the stored form of a password: hex
// SHA-256. The settings file holds the hash, never the
// password.
func HashPassword(pw string) string {
	sum := sha256.Sum256([]byte(pw))
	return hex.EncodeToString(sum[:])
}

// CheckPassword reports whether pw matches the stored hash,
// in constant time. An empty stored hash means no password
// is configured, and any password attempt succeeds — the
// account is passwordless until one is set, mirroring a
// fresh Jellyfin install's first user.
func CheckPassword(hash, pw string) bool {
	if hash == "" {
		return true
	}
	candidate := HashPassword(pw)
	return subtle.ConstantTimeCompare([]byte(candidate), []byte(hash)) == 1
}

// UserID is the one user's stable Id: GUID-shaped, derived
// from the lower-cased name, the way item Ids are derived.
func UserID(userName string) string {
	return model.NewItemID("User", strings.ToLower(userName))
}

// Session is one signed-in client's token record. The
// JSON tags are the on-disk shape (Phase 2am): the server
// layer persists sessions in its user-state file.
type Session struct {
	Token     string    `json:"Token"`
	UserID    string    `json:"UserId"`
	UserName  string    `json:"UserName"`
	Client    string    `json:"Client"`
	Device    string    `json:"Device"`
	DeviceID  string    `json:"DeviceId"`
	CreatedAt time.Time `json:"CreatedAt"`
}

// Store is the token store. It is in-memory; persistence
// is the server layer's job, driven through the Sessions
// and Restore snapshots below (Phase 2am).
type Store struct {
	mu       sync.Mutex
	sessions map[string]*Session
}

// NewStore builds an empty token store.
func NewStore() *Store {
	return &Store{sessions: make(map[string]*Session)}
}

// Create mints a token for a freshly authenticated client
// and records its session.
func (s *Store) Create(userName string, info ClientInfo) (*Session, error) {
	tok, err := newToken()
	if err != nil {
		return nil, err
	}
	sess := &Session{
		Token:     tok,
		UserID:    UserID(userName),
		UserName:  userName,
		Client:    info.Client,
		Device:    info.Device,
		DeviceID:  info.DeviceID,
		CreatedAt: time.Now(),
	}
	s.mu.Lock()
	s.sessions[tok] = sess
	s.mu.Unlock()
	return sess, nil
}

// Lookup finds the session a token belongs to.
func (s *Store) Lookup(token string) (*Session, bool) {
	if token == "" {
		return nil, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, ok := s.sessions[token]
	return sess, ok
}

// Sessions returns a snapshot of every live session, as
// copies the caller may marshal or mutate freely (Phase
// 2am: the server layer's persistence writes this).
func (s *Store) Sessions() []Session {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Session, 0, len(s.sessions))
	for _, sess := range s.sessions {
		out = append(out, *sess)
	}
	return out
}

// Restore loads sessions minted by a previous run back
// into the store (Phase 2am). Entries with no token are
// skipped; a token already live keeps its live record.
func (s *Store) Restore(sessions []Session) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range sessions {
		sess := sessions[i]
		if sess.Token == "" {
			continue
		}
		if _, ok := s.sessions[sess.Token]; ok {
			continue
		}
		s.sessions[sess.Token] = &sess
	}
}

func newToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}
