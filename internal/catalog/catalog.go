// Package catalog is GoFin's catalog store.
//
// Jellyfin persists items in a relational store behind its item
// repository; for Phase 1 GoFin keeps the catalog in memory with a
// JSON file snapshot (load on start, save after each scan). The
// query surface mirrors Jellyfin's /Items parameters.
package catalog

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"gofin/internal/model"
)

// Store holds all catalog items, keyed by ID.
type Store struct {
	mu        sync.RWMutex
	items     map[string]*model.Item
	libraries []*model.Item
	path      string // JSON snapshot path; empty = in-memory only

	// Phase 2bv: the person-photo index the last scan
	// built (see people.go), guarded by its own mutex —
	// the item lock does not cover it.
	peopleMu sync.Mutex
	people   *PeopleIndex
}

// New creates an empty store persisting to path ("" = no persistence).
func New(path string) *Store {
	return &Store{items: map[string]*model.Item{}, path: path}
}

// Dir returns the directory holding the snapshot file — the
// server's data dir, beside which the image cache and the HLS
// transcode scratch also live. It returns "" when the store is
// in-memory only.
func (s *Store) Dir() string {
	if s.path == "" {
		return ""
	}
	return filepath.Dir(s.path)
}

// Replace swaps the whole catalog (a fresh scan) and saves a snapshot.
func (s *Store) Replace(libraries []*model.Item, items []*model.Item) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.items = make(map[string]*model.Item, len(items)+len(libraries))
	s.libraries = libraries
	for _, lib := range libraries {
		s.items[lib.ID] = lib
	}
	for _, it := range items {
		s.items[it.ID] = it
	}
	return s.saveLocked()
}

// Get returns one item by ID.
func (s *Store) Get(id string) (*model.Item, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	it, ok := s.items[id]
	return it, ok
}

// Libraries returns the library (CollectionFolder) items.
func (s *Store) Libraries() []*model.Item {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]*model.Item, len(s.libraries))
	copy(out, s.libraries)
	return out
}

// Query mirrors Jellyfin's /Items query behaviour for the Phase 1
// parameter subset.
type Query struct {
	ParentID         string
	Recursive        bool
	IncludeItemTypes []string // empty = all
	SearchTerm       string
	IDs              []string
	SortBy           string // "SortName", "ProductionYear", "DateCreated"
	SortDescending   bool
	StartIndex       int
	Limit            int // 0 = no limit
}

func (s *Store) Query(q Query) model.QueryResult {
	s.mu.RLock()
	defer s.mu.RUnlock()

	var matched []*model.Item
	idSet := map[string]bool{}
	for _, id := range q.IDs {
		idSet[id] = true
	}
	typeSet := map[string]bool{}
	for _, t := range q.IncludeItemTypes {
		typeSet[t] = true
	}
	search := strings.ToLower(q.SearchTerm)

	for _, it := range s.items {
		if len(idSet) > 0 && !idSet[it.ID] {
			continue
		}
		if len(typeSet) > 0 && !typeSet[it.Type] {
			continue
		}
		if q.ParentID != "" {
			if q.Recursive {
				if !s.isDescendantLocked(it, q.ParentID) {
					continue
				}
			} else if it.ParentID != q.ParentID {
				continue
			}
		}
		if search != "" && !strings.Contains(strings.ToLower(it.Name), search) &&
			!strings.Contains(strings.ToLower(it.SeriesName), search) {
			continue
		}
		matched = append(matched, it)
	}

	sortItems(matched, q)
	total := len(matched)
	start := q.StartIndex
	if start > total {
		start = total
	}
	end := total
	if q.Limit > 0 && start+q.Limit < end {
		end = start + q.Limit
	}
	page := matched[start:end]
	if page == nil {
		page = []*model.Item{}
	}
	return model.QueryResult{Items: page, TotalRecordCount: total, StartIndex: start}
}

// Children returns the direct children of an item.
func (s *Store) Children(parentID string) []*model.Item {
	return s.Query(Query{ParentID: parentID, SortBy: "SortName"}).Items
}

func (s *Store) isDescendantLocked(it *model.Item, ancestorID string) bool {
	seen := map[string]bool{}
	cur := it
	for cur != nil {
		if cur.ID == ancestorID {
			return true
		}
		if cur.ParentID == "" || seen[cur.ID] {
			return false
		}
		seen[cur.ID] = true
		cur = s.items[cur.ParentID]
	}
	return false
}

func sortItems(items []*model.Item, q Query) {
	less := func(i, j int) bool {
		a, b := items[i], items[j]
		switch q.SortBy {
		case "ProductionYear":
			if a.ProductionYear != b.ProductionYear {
				return a.ProductionYear < b.ProductionYear
			}
		case "DateCreated":
			if !a.DateCreated.Equal(b.DateCreated) {
				return a.DateCreated.Before(b.DateCreated)
			}
		case "IndexNumber":
			ai, bi := intVal(a.ParentIndexNumber)*10000+intVal(a.IndexNumber), intVal(b.ParentIndexNumber)*10000+intVal(b.IndexNumber)
			if ai != bi {
				return ai < bi
			}
		}
		// Default and tiebreak: Jellyfin's SortName ordering.
		return strings.ToLower(a.Name) < strings.ToLower(b.Name)
	}
	if q.SortDescending {
		sort.SliceStable(items, func(i, j int) bool { return less(j, i) })
	} else {
		sort.SliceStable(items, less)
	}
}

func intVal(p *int) int {
	if p == nil {
		return 0
	}
	return *p
}

// --- JSON snapshot persistence ---

type snapshot struct {
	Libraries []*model.Item `json:"libraries"`
	Items     []*model.Item `json:"items"`
}

func (s *Store) saveLocked() error {
	if s.path == "" {
		return nil
	}
	snap := snapshot{Libraries: s.libraries}
	for _, it := range s.items {
		isLib := false
		for _, lib := range s.libraries {
			if it.ID == lib.ID {
				isLib = true
				break
			}
		}
		if !isLib {
			snap.Items = append(snap.Items, it)
		}
	}
	data, err := json.MarshalIndent(snap, "", "  ")
	if err != nil {
		return err
	}
	if dir := filepath.Dir(s.path); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}

// Load reads a snapshot written by a previous run. Missing file is
// not an error (first run).
func (s *Store) Load() error {
	if s.path == "" {
		return nil
	}
	data, err := os.ReadFile(s.path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	var snap snapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.items = make(map[string]*model.Item, len(snap.Items)+len(snap.Libraries))
	s.libraries = snap.Libraries
	for _, lib := range snap.Libraries {
		s.items[lib.ID] = lib
	}
	for _, it := range snap.Items {
		s.items[it.ID] = it
	}
	return nil
}

// All returns a snapshot slice of all item pointers (libraries included).
func (s *Store) All() []*model.Item {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]*model.Item, 0, len(s.items))
	for _, it := range s.items {
		out = append(out, it)
	}
	return out
}

// Save persists the current state via the existing saveLocked.
func (s *Store) Save() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.saveLocked()
}

// Count returns the total number of items in the catalog.
func (s *Store) Count() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.items)
}
