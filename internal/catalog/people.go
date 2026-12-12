package catalog

import (
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// PeopleIndex is GoFin's own index of person (cast/crew)
// photos (Phase 2bv): a name → photo-file map built at
// scan time from a harvested Jellyfin People tree placed
// in the data dir at <data>/people/, keeping the tree's
// original shape —
//
//	people/<FirstLetter>/<Person Name>/folder.jpg
//
// Jellyfin-era NFO <thumb> values in this library are
// local paths into a Jellyfin install that no longer
// serves them, so the browser was handed a dead path.
// GoFin instead resolves a person to a photo it holds
// itself and serves it (see PersonImageURL and the
// server's GET /People/{name}/Images/Primary route).
// A person with no photo in the tree keeps an empty
// ImageURL and renders as the initials tile — the
// designed fallback.
type PeopleIndex struct {
	// mu guards photos: the resolver adds entries
	// (freshly cached downloads) during a scan or
	// refresh pass while the server may be reading.
	mu     sync.RWMutex
	photos map[string]string // normalized name -> photo file path
}

// NormalizePersonName is the index key shape: trimmed
// and case-folded, so a lookup hits however the NFO
// capitalised the name.
func NormalizePersonName(name string) string {
	return strings.ToLower(strings.TrimSpace(name))
}

// BuildPeopleIndex walks root in the harvested tree's
// shape and indexes every <Letter>/<Name>/folder.jpg
// by the person's name. A missing or unreadable tree
// is not an error: the index is simply empty and
// behaviour is unchanged (initials tiles, remote
// thumbs untouched).
func BuildPeopleIndex(root string) *PeopleIndex {
	ix := &PeopleIndex{photos: map[string]string{}}
	if root == "" {
		return ix
	}
	letters, err := os.ReadDir(root)
	if err != nil {
		return ix
	}
	for _, letter := range letters {
		if !letter.IsDir() {
			continue
		}
		people, err := os.ReadDir(filepath.Join(root, letter.Name()))
		if err != nil {
			continue
		}
		for _, person := range people {
			if !person.IsDir() {
				continue
			}
			dir := filepath.Join(root, letter.Name(), person.Name())
			entries, err := os.ReadDir(dir)
			if err != nil {
				continue
			}
			for _, e := range entries {
				if !e.IsDir() && strings.EqualFold(e.Name(), "folder.jpg") {
					ix.photos[NormalizePersonName(person.Name())] = filepath.Join(dir, e.Name())
					break
				}
			}
		}
	}
	return ix
}

// Lookup returns the photo file for a person's name
// (normalized before lookup), or false when the tree
// holds no photo for them.
func (ix *PeopleIndex) Lookup(name string) (string, bool) {
	if ix == nil {
		return "", false
	}
	ix.mu.RLock()
	defer ix.mu.RUnlock()
	path, ok := ix.photos[NormalizePersonName(name)]
	return path, ok
}

// Add records a photo file for a person — the
// resolver's freshly cached downloads join the index
// the moment they land, so the same person resolves
// from the tree for the rest of the pass (and the
// serve route answers for them immediately).
func (ix *PeopleIndex) Add(name, path string) {
	if ix == nil {
		return
	}
	ix.mu.Lock()
	defer ix.mu.Unlock()
	ix.photos[NormalizePersonName(name)] = path
}

// Len reports how many people the index holds photos for.
func (ix *PeopleIndex) Len() int {
	if ix == nil {
		return 0
	}
	ix.mu.RLock()
	defer ix.mu.RUnlock()
	return len(ix.photos)
}

// PersonImageURL is the serve path a scanned person's
// ImageURL takes when the index holds their photo:
// GoFin's own route, the name URL-escaped. The scan
// writes exactly this; the server's People route
// answers it.
func PersonImageURL(name string) string {
	return "/People/" + url.PathEscape(name) + "/Images/Primary"
}

// SetPeopleIndex installs the index a scan built, so
// the server's People route serves from the same index
// the scan resolved against.
func (s *Store) SetPeopleIndex(ix *PeopleIndex) {
	s.peopleMu.Lock()
	defer s.peopleMu.Unlock()
	s.people = ix
}

// PeopleIndex returns the store's current person-photo
// index. When no scan has installed one (a snapshot-only
// start), it is built lazily from the people tree beside
// the catalog snapshot and cached.
func (s *Store) PeopleIndex() *PeopleIndex {
	s.peopleMu.Lock()
	defer s.peopleMu.Unlock()
	if s.people == nil {
		root := ""
		if dir := s.Dir(); dir != "" {
			root = filepath.Join(dir, "people")
		}
		s.people = BuildPeopleIndex(root)
	}
	return s.people
}

// PeoplePhoto returns the photo file for a person's
// name from the current index, or false when the index
// holds none.
func (s *Store) PeoplePhoto(name string) (string, bool) {
	return s.PeopleIndex().Lookup(name)
}
