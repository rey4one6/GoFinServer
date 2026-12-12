package server

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"gofin/internal/auth"
	"gofin/internal/catalog"
	"gofin/internal/model"
)

// Client sign-in and user-scoped browsing (Phase 2d) — the
// routes Jellyfin clients, JellyCon on Kodi first, need
// before anything else works. The contract and the
// enforcement stance (additive, not gating: existing routes
// stay open; tokens are honoured where carried and required
// only where Jellyfin's shape demands an identity) are
// designed in reference/notes/auth-clients.md.

// jellyfinCompatVersion is the Jellyfin release GoFin's
// /System/Info/Public reports. Clients gate features on the
// server version; 10.11.11 is the current stable Jellyfin
// line, and GoFin's API surface is a port of it. GoFin's
// own build version rides beside it as _GoFinVersion and in
// ProductName, so nothing is misrepresented to a human
// reader. This is a compatibility shim, documented here and
// in ARCHITECTURE.md.
const jellyfinCompatVersion = "10.11.11"

// serverID is the install's stable server Id: derived from
// the settings file's path, so it survives restarts and is
// the same Id sign-in results and /System/Info/Public carry.
func computeServerID(cfgPath string) string {
	seed := cfgPath
	if seed == "" {
		seed = "gofin"
	}
	return model.NewItemID("Server", seed)
}

// userDTO builds the one user's DTO from current settings.
func (s *Server) userDTO() auth.UserDTO {
	settings := s.settings()
	serverName := settings.ServerName
	if serverName == "" {
		serverName = "GoFin"
	}
	return auth.NewUserDTO(settings.UserName, s.serverID, serverName, settings.UserPasswordHash != "")
}

// handleAuthenticateByName serves POST
// /Users/AuthenticateByName: verify the one user's name
// (case-insensitive) and password, mint a token, and answer
// Jellyfin's AuthenticationResult.
func (s *Server) handleAuthenticateByName(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Username string `json:"Username"`
		Pw       string `json:"Pw"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, "Invalid request body", http.StatusBadRequest)
		return
	}
	settings := s.settings()
	if !strings.EqualFold(strings.TrimSpace(body.Username), settings.UserName) ||
		!auth.CheckPassword(settings.UserPasswordHash, body.Pw) {
		http.Error(w, "Invalid username or password", http.StatusUnauthorized)
		return
	}
	info := auth.ClientFromRequest(r)
	sess, err := s.authStore.Create(settings.UserName, info)
	if err != nil {
		http.Error(w, "Could not create a session", http.StatusInternalServerError)
		return
	}
	// A minted token is a persisted fact (Phase 2am): it
	// must survive the restart the client doesn't expect.
	s.noteUserStateChanged()
	writeJSON(w, http.StatusOK, auth.AuthenticationResult{
		User: s.userDTO(),
		SessionInfo: auth.SessionInfoDTO{
			ID:                 model.NewItemID("Session", sess.Token),
			UserID:             sess.UserID,
			UserName:           sess.UserName,
			Client:             sess.Client,
			DeviceName:         sess.Device,
			DeviceID:           sess.DeviceID,
			ApplicationVersion: info.Version,
			IsActive:           true,
			SupportsMediaControl: true,
		},
		AccessToken: sess.Token,
		ServerID:    s.serverID,
	})
}

// handleUsersPublic serves GET /Users/Public: the user
// picker list — the one user.
func (s *Server) handleUsersPublic(w http.ResponseWriter, r *http.Request) {
	settings := s.settings()
	writeJSON(w, http.StatusOK, []map[string]any{
		auth.PublicUserDTO(settings.UserName, s.serverID, settings.UserPasswordHash != ""),
	})
}

// handleUsersMe serves GET /Users/Me: the signed-in user,
// from the request's token. This route requires a valid
// token (401 without one) — it is the client's "who am I"
// check after sign-in.
func (s *Server) handleUsersMe(w http.ResponseWriter, r *http.Request) {
	sess, ok := s.authStore.Lookup(auth.TokenFromRequest(r))
	if !ok {
		http.Error(w, "A valid access token is required", http.StatusUnauthorized)
		return
	}
	_ = sess
	writeJSON(w, http.StatusOK, s.userDTO())
}

// handleUserByID serves GET /Users/{userId}: the one user's
// DTO, when the Id is the user's.
func (s *Server) handleUserByID(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.userScope(w, r); !ok {
		return
	}
	writeJSON(w, http.StatusOK, s.userDTO())
}

// userScope validates a /Users/{userId}/… request against
// the one user: an unknown user Id is a 404 (there is no
// other user to find), and a carried-but-unknown token is
// a 401 (a client holding a dead token should learn it
// here, not browse as a stranger). No token at all is
// accepted — the additive stance: the house routes were
// never gated, and the user in the path is the identity.
func (s *Server) userScope(w http.ResponseWriter, r *http.Request) (string, bool) {
	userID := auth.UserID(s.settings().UserName)
	if r.PathValue("userId") != userID {
		http.Error(w, "User not found", http.StatusNotFound)
		return "", false
	}
	if tok := auth.TokenFromRequest(r); tok != "" {
		if _, ok := s.authStore.Lookup(tok); !ok {
			http.Error(w, "Invalid access token", http.StatusUnauthorized)
			return "", false
		}
	}
	return userID, true
}

// handleUserViews serves GET /Users/{userId}/Views: the
// user's libraries, Jellyfin's user-scoped form of
// /UserViews.
func (s *Server) handleUserViews(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.userScope(w, r); !ok {
		return
	}
	libs := s.Store.Libraries()
	items := make([]*model.Item, len(libs))
	copy(items, libs)
	writeJSON(w, http.StatusOK, model.QueryResult{
		Items: items, TotalRecordCount: len(items), StartIndex: 0,
	})
}

// queryFromRequest builds the catalog query /Items speaks,
// shared by the plain and user-scoped forms.
func queryFromRequest(r *http.Request) catalog.Query {
	q := r.URL.Query()
	query := catalog.Query{
		ParentID:   q.Get("ParentId"),
		Recursive:  truthy(q.Get("Recursive")),
		SearchTerm: q.Get("SearchTerm"),
		SortBy:     q.Get("SortBy"),
	}
	if v := q.Get("IncludeItemTypes"); v != "" {
		query.IncludeItemTypes = strings.Split(v, ",")
	}
	if v := q.Get("Ids"); v != "" {
		query.IDs = strings.Split(v, ",")
	} else if v := q.Get("ids"); v != "" {
		// Seerr sends the lowercase spelling (its
		// getItemData passes params {ids: …}); Jellyfin's
		// binder is case-insensitive and reads it, so
		// GoFin accepts it too. Ids wins when both
		// arrive (Phase 2be delta).
		query.IDs = strings.Split(v, ",")
	}
	if strings.EqualFold(q.Get("SortOrder"), "Descending") {
		query.SortDescending = true
	}
	query.StartIndex, _ = strconv.Atoi(q.Get("StartIndex"))
	query.Limit, _ = strconv.Atoi(q.Get("Limit"))
	return query
}

// handleUserItems serves GET /Users/{userId}/Items: /Items
// under the user's scope, every item carrying its UserData.
func (s *Server) handleUserItems(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.userScope(w, r); !ok {
		return
	}
	query := queryFromRequest(r)
	if query.ParentID == "" && query.SearchTerm == "" && len(query.IDs) == 0 && !query.Recursive {
		libs := s.Store.Libraries()
		items := make([]*model.Item, len(libs))
		copy(items, libs)
		writeJSON(w, http.StatusOK, userQueryResult{
			Items: s.projectItems(items), TotalRecordCount: len(items), StartIndex: 0,
		})
		return
	}
	res := s.Store.Query(query)
	writeJSON(w, http.StatusOK, userQueryResult{
		Items: s.projectItems(res.Items), TotalRecordCount: res.TotalRecordCount, StartIndex: res.StartIndex,
	})
}

// handleUserItem serves GET /Users/{userId}/Items/{itemId}.
func (s *Server) handleUserItem(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.userScope(w, r); !ok {
		return
	}
	it, ok := s.Store.Get(r.PathValue("itemId"))
	if !ok {
		http.Error(w, "Item not found", http.StatusNotFound)
		return
	}
	writeJSON(w, http.StatusOK, s.projectItem(it))
}

// handleUserResume serves GET /Users/{userId}/Items/Resume:
// the Continue Watching list — items with a resume point
// standing and not played.
func (s *Server) handleUserResume(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.userScope(w, r); !ok {
		return
	}
	items := s.resumeItems()
	writeJSON(w, http.StatusOK, userQueryResult{
		Items: s.projectItems(items), TotalRecordCount: len(items), StartIndex: 0,
	})
}
