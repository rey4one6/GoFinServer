package server

import (
	"net/http"
	"os"
)

// handlePersonImage serves one person's photo from
// GoFin's own harvested People tree (Phase 2bv):
// GET /People/{name}/Images/Primary. The name is the
// index key — the handler looks it up in the current
// catalog's index (the one the last scan built and
// resolved against) and serves the folder.jpg bytes.
// Person photos never change once harvested, so they
// carry the same long cache header as other static
// art. An unknown name is a plain 404, and the faces
// fall back to the initials tile for anyone whose
// ImageURL stayed empty at scan time.
func (s *Server) handlePersonImage(w http.ResponseWriter, r *http.Request) {
	path, ok := s.Store.PeoplePhoto(r.PathValue("name"))
	if !ok {
		http.Error(w, "Person image not found", http.StatusNotFound)
		return
	}
	f, err := os.Open(path)
	if err != nil {
		http.Error(w, "Person image not found", http.StatusNotFound)
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		http.Error(w, "Person image not found", http.StatusNotFound)
		return
	}
	// Phase 2cd: the same sized-serve path as item art —
	// a maxWidth/maxHeight box may swap this serve for a
	// cached downscaled rendition; without one it is the
	// original serve. Person photos carry no ETag.
	identity := "person:" + r.PathValue("name")
	s.serveImageSized(w, r, identity, f, path, info, "", "")
}
