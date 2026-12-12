package server

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"gofin/internal/catalog"
)

// TestPersonImageRoute pins Phase 2bv's serve route:
// a known person's photo comes back byte-for-byte with
// an image content type and the long cache header; an
// unknown name is a 404. The request path carries the
// URL-escaped name, exactly as the scan writes it into
// Person.ImageURL.
func TestPersonImageRoute(t *testing.T) {
	peopleRoot := t.TempDir()
	photoDir := filepath.Join(peopleRoot, "J", "Jon Bernthal")
	if err := os.MkdirAll(photoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	photo := []byte("fake jpeg bytes for jon")
	if err := os.WriteFile(filepath.Join(photoDir, "folder.jpg"), photo, 0o644); err != nil {
		t.Fatal(err)
	}

	store := catalog.New("")
	store.SetPeopleIndex(catalog.BuildPeopleIndex(peopleRoot))
	srv := New(store, testConfigStore(t), "test")

	req := httptest.NewRequest("GET", "/People/Jon%20Bernthal/Images/Primary", nil)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("known person status = %d, want 200 (body %q)", rec.Code, rec.Body.String())
	}
	if got := rec.Body.Bytes(); string(got) != string(photo) {
		t.Errorf("served bytes = %q, want the folder.jpg bytes %q", got, photo)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "image/jpeg" {
		t.Errorf("Content-Type = %q, want image/jpeg", ct)
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "public, max-age=86400" {
		t.Errorf("Cache-Control = %q, want public, max-age=86400", cc)
	}

	req = httptest.NewRequest("GET", "/People/Nobody%20Here/Images/Primary", nil)
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Errorf("unknown person status = %d, want 404", rec.Code)
	}
}
