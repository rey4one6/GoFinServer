package server

import (
	"encoding/json"
	"net/http"
	"sort"
	"time"

	"gofin/internal/auth"
	"gofin/internal/model"
)

// Per-user item data (Phase 2d): watched state and resume
// positions — the facts Jellyfin hangs off UserData. One
// user, so the store is keyed by item alone; the user Id
// on the routes is validated against the one user before
// any of this is reached.
//
// The store lives in memory and, since Phase 2am, is
// persisted to the user-state file when the server wires
// one (see userstate.go): watched flags, resume points
// and likes survive restarts. Without a state file the
// store is memory-only, as in 2d. 2d's job was that the
// client contract works — Kodi can mark watched, stop
// mid-episode, and find the resume point where it left it.

// playedThreshold is the share of an item's runtime a
// stopped report must reach to count the item as played
// (Jellyfin's played-percentage rule, same idea).
const playedThreshold = 9 // tenths: 90%

type itemUserData struct {
	Played                bool      `json:"Played"`
	PlaybackPositionTicks int64     `json:"PlaybackPositionTicks"`
	PlayCount             int       `json:"PlayCount"`
	LastPlayedDate        time.Time `json:"LastPlayedDate"`
	UpdatedAt             time.Time `json:"UpdatedAt"`
	// Likes is the user's thumbs on the item (Phase 2aj):
	// true = thumbs up, false = thumbs down, nil = neither.
	// Jellyfin's UserItemDataDto carries the same nullable
	// Likes field; the web item page's thumb icons read and
	// write it "for my own records" (the spec's words).
	Likes *bool `json:"Likes,omitempty"`
}

// userDataDTO is Jellyfin's UserItemDataDto subset clients
// read: played, resume position, play count, last played,
// and the nullable Likes (Phase 2aj).
type userDataDTO struct {
	PlaybackPositionTicks int64      `json:"PlaybackPositionTicks"`
	PlayCount             int        `json:"PlayCount"`
	IsFavorite            bool       `json:"IsFavorite"`
	Likes                 *bool      `json:"Likes,omitempty"`
	Played                bool       `json:"Played"`
	LastPlayedDate        *time.Time `json:"LastPlayedDate,omitempty"`
}

// userDataDTOFrom renders a stored record as its wire DTO.
func userDataDTOFrom(rec itemUserData) userDataDTO {
	dto := userDataDTO{
		PlaybackPositionTicks: rec.PlaybackPositionTicks,
		PlayCount:             rec.PlayCount,
		Likes:                 rec.Likes,
		Played:                rec.Played,
	}
	if !rec.LastPlayedDate.IsZero() {
		t := rec.LastPlayedDate
		dto.LastPlayedDate = &t
	}
	return dto
}

// itemWithUserData is an item DTO carrying its UserData —
// the projection user-scoped (and token-bearing) reads
// answer with. The embedded Item flattens, so the wire
// shape is the item's own plus one UserData object.
type itemWithUserData struct {
	model.Item
	UserData userDataDTO `json:"UserData"`
}

type userQueryResult struct {
	Items            []itemWithUserData `json:"Items"`
	TotalRecordCount int                `json:"TotalRecordCount"`
	StartIndex       int                `json:"StartIndex"`
}

// userDataFor reads one item's record (zero value when the
// user has never touched it).
func (s *Server) userDataFor(itemID string) itemUserData {
	s.userDataMu.Lock()
	defer s.userDataMu.Unlock()
	if rec, ok := s.userData[itemID]; ok {
		return *rec
	}
	return itemUserData{}
}

func (s *Server) userDataRecord(itemID string) *itemUserData {
	if s.userData == nil {
		s.userData = make(map[string]*itemUserData)
	}
	rec, ok := s.userData[itemID]
	if !ok {
		rec = &itemUserData{}
		s.userData[itemID] = rec
	}
	return rec
}

// markPlayed records a completion: played, one more play,
// resume point cleared (a finished item has nothing to
// resume).
func (s *Server) markPlayed(itemID string) itemUserData {
	s.userDataMu.Lock()
	defer s.userDataMu.Unlock()
	defer s.noteUserStateChanged()
	rec := s.userDataRecord(itemID)
	rec.Played = true
	rec.PlayCount++
	rec.PlaybackPositionTicks = 0
	rec.LastPlayedDate = time.Now()
	rec.UpdatedAt = rec.LastPlayedDate
	return *rec
}

// markWatched records the user's own declaration that
// an item is finished (the PlayedItems route — Kodi's
// mark watched, the web faces' checkmark): the played
// flag stands and the play counts, but the resume
// point is KEPT, where markPlayed settles it. The
// difference is the road back: un-marking a declared
// finish restores the title to the resume lists at
// the point it left off, while a title played to its
// credits has nothing to restore.
func (s *Server) markWatched(itemID string) itemUserData {
	s.userDataMu.Lock()
	defer s.userDataMu.Unlock()
	defer s.noteUserStateChanged()
	rec := s.userDataRecord(itemID)
	rec.Played = true
	rec.PlayCount++
	rec.LastPlayedDate = time.Now()
	rec.UpdatedAt = rec.LastPlayedDate
	return *rec
}

// markUnplayed clears the played flag (the resume point,
// if any, stands).
func (s *Server) markUnplayed(itemID string) itemUserData {
	s.userDataMu.Lock()
	defer s.userDataMu.Unlock()
	defer s.noteUserStateChanged()
	rec := s.userDataRecord(itemID)
	rec.Played = false
	rec.UpdatedAt = time.Now()
	return *rec
}

// savePosition records a resume point from a playback
// progress report: the position stands as the place to
// continue from.
func (s *Server) savePosition(itemID string, positionTicks int64) {
	if positionTicks <= 0 {
		return
	}
	s.userDataMu.Lock()
	defer s.userDataMu.Unlock()
	defer s.noteUserStateChanged()
	rec := s.userDataRecord(itemID)
	rec.PlaybackPositionTicks = positionTicks
	rec.UpdatedAt = time.Now()
}

// finishPosition settles an item at playback stop: a
// position at or past the played threshold counts the
// item as played (the credits rule); anything less stands
// as the resume point.
func (s *Server) finishPosition(itemID string, positionTicks, runtimeTicks int64) {
	if positionTicks <= 0 {
		return
	}
	if runtimeTicks > 0 && positionTicks >= runtimeTicks*playedThreshold/10 {
		s.markPlayed(itemID)
		return
	}
	s.savePosition(itemID, positionTicks)
}

// projectItems wraps items with the requesting user's
// data for the wire.
func (s *Server) projectItems(items []*model.Item) []itemWithUserData {
	out := make([]itemWithUserData, len(items))
	for i, it := range items {
		out[i] = s.projectItem(it)
	}
	return out
}

func (s *Server) projectItem(it *model.Item) itemWithUserData {
	return itemWithUserData{Item: *s.itemServed(it), UserData: userDataDTOFrom(s.userDataFor(it.ID))}
}

// resumeItems lists the user's in-progress items: a resume
// point standing, not played — newest activity first, the
// Continue Watching order.
func (s *Server) resumeItems() []*model.Item {
	s.userDataMu.Lock()
	recs := make(map[string]itemUserData, len(s.userData))
	for id, rec := range s.userData {
		if rec.PlaybackPositionTicks > 0 && !rec.Played {
			recs[id] = *rec
		}
	}
	s.userDataMu.Unlock()
	items := make([]*model.Item, 0, len(recs))
	for id := range recs {
		if it, ok := s.Store.Get(id); ok {
			items = append(items, it)
		}
	}
	sort.Slice(items, func(i, j int) bool {
		return recs[items[i].ID].UpdatedAt.After(recs[items[j].ID].UpdatedAt)
	})
	return items
}

// --- PlayedItems routes: Kodi's mark watched / unwatched ---

// handlePlayedItem serves POST (mark watched) and DELETE
// (mark unwatched) /Users/{userId}/PlayedItems/{itemId},
// answering the item's UserDataDto, as Jellyfin does.
// Both directions keep the record's resume point:
// markWatched declares the finish without settling
// the point, and markUnplayed restores the title to
// the resume lists where it left off.
func (s *Server) handlePlayedItem(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.userScope(w, r); !ok {
		return
	}
	itemID := r.PathValue("itemId")
	it, ok := s.Store.Get(itemID)
	if !ok {
		http.Error(w, "Item not found", http.StatusNotFound)
		return
	}
	var rec itemUserData
	if r.Method == http.MethodDelete {
		rec = s.markUnplayed(itemID)
	} else {
		rec = s.markWatched(itemID)
	}
	_ = it
	writeJSON(w, http.StatusOK, userDataDTOFrom(rec))
}

// setLikes records the user's thumbs on an item (Phase
// 2aj): true up, false down, nil cleared. Phase 2ce
// hangs its hook off the transition (see
// pendingdelete.go): the before/after values are read
// under the lock, the hook runs after it is released —
// it makes arr calls, and the user-data lock is never
// held across the network. The thumb itself is saved
// first and stands whatever the hook's calls do.
func (s *Server) setLikes(itemID string, likes *bool) itemUserData {
	s.userDataMu.Lock()
	rec := s.userDataRecord(itemID)
	prev := rec.Likes
	rec.Likes = likes
	rec.UpdatedAt = time.Now()
	out := *rec
	s.userDataMu.Unlock()
	s.noteUserStateChanged()
	s.likesTransition(itemID, prev, likes)
	return out
}

// handleUpdateUserData serves POST
// /Users/{userId}/Items/{itemId}/UserData — Jellyfin's
// UpdateUserItemData route, the whole-DTO write clients
// post. GoFin honours the Likes field (Phase 2aj's thumbs);
// the DTO's other facts keep their own routes (PlayedItems
// for watched, the playback reports for positions), so a
// post carrying them changes nothing here. The answer is
// the item's updated UserDataDto, as Jellyfin answers.
func (s *Server) handleUpdateUserData(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.userScope(w, r); !ok {
		return
	}
	itemID := r.PathValue("itemId")
	if _, ok := s.Store.Get(itemID); !ok {
		http.Error(w, "Item not found", http.StatusNotFound)
		return
	}
	// The Likes key must be present to apply: the raw
	// message tells "field absent" (leave the record
	// alone) from "field null" (clear the thumbs) — a
	// plain *bool cannot, since JSON null and a missing
	// key both decode to nil. A body that does not parse
	// applies nothing; the current DTO is still the
	// answer either way.
	rec := s.userDataFor(itemID)
	if r.Body != nil {
		var fields map[string]json.RawMessage
		if err := json.NewDecoder(r.Body).Decode(&fields); err == nil {
			if raw, present := fields["Likes"]; present {
				var likes *bool
				if string(raw) != "null" {
					var v bool
					if err := json.Unmarshal(raw, &v); err == nil {
						likes = &v
					}
				}
				rec = s.setLikes(itemID, likes)
			}
		}
	}
	writeJSON(w, http.StatusOK, userDataDTOFrom(rec))
}

// authUserID resolves the user a request speaks for: the
// token's session when one is carried and valid, else the
// one configured user (GoFin has exactly one; see the
// additive-enforcement note in the design).
func (s *Server) requestUser(r *http.Request) (userID string, sess *auth.Session, hasToken bool) {
	if tok := auth.TokenFromRequest(r); tok != "" {
		if found, ok := s.authStore.Lookup(tok); ok {
			return found.UserID, found, true
		}
	}
	return auth.UserID(s.settings().UserName), nil, false
}
