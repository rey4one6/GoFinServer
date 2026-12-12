package catalog

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"gofin/internal/model"
)

const fakePersonJPEG = "\xff\xd8\xff\xe0FAKE-JPEG-BYTES"

// personPhotoServer serves one working image and
// counts how often it was fetched.
func personPhotoServer(t *testing.T) (*httptest.Server, *int) {
	t.Helper()
	hits := new(int)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*hits++
		w.Header().Set("Content-Type", "image/jpeg")
		_, _ = w.Write([]byte(fakePersonJPEG))
	}))
	t.Cleanup(srv.Close)
	return srv, hits
}

// filesUnder walks dir and returns every file path
// below it, relative to dir.
func filesUnder(t *testing.T, dir string) []string {
	t.Helper()
	var found []string
	err := filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if !info.IsDir() {
			rel, relErr := filepath.Rel(dir, path)
			if relErr != nil {
				return relErr
			}
			found = append(found, rel)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", dir, err)
	}
	return found
}

// TestPeopleResolverUnsafeNamesNeverCached pins the
// path-escape hole: a person name that is unsafe as a
// single path segment must never be written to disk
// and never indexed. "../escaped" would land outside
// the cache root (filepath.Join cleans the ..), ".."
// in the root's parent, and "AC/DC Member" nested
// below the <Letter>/<Name> shape BuildPeopleIndex
// reads back, so its cache could never persist. For
// each, with a WORKING image source: nothing is
// fetched, nothing is written inside or outside the
// root, no index entry appears, and the person's
// ImageURL keeps the remote URL verbatim — the
// standing non-cached behaviour.
func TestPeopleResolverUnsafeNamesNeverCached(t *testing.T) {
	for _, name := range []string{"../escaped", "..", "AC/DC Member"} {
		t.Run(name, func(t *testing.T) {
			srv, hits := personPhotoServer(t)
			parent := t.TempDir()
			root := filepath.Join(parent, "people")
			if err := os.MkdirAll(root, 0o755); err != nil {
				t.Fatal(err)
			}
			ix := BuildPeopleIndex(root)
			resolver := NewPeopleResolver(ix, root)
			remote := srv.URL + "/photo.jpg"
			p := &model.Person{Name: name, ImageURL: remote}

			resolver.ResolvePerson(p)

			if p.ImageURL != remote {
				t.Errorf("ImageURL = %q, want the remote verbatim %q", p.ImageURL, remote)
			}
			if *hits != 0 {
				t.Errorf("photo fetched %d times, want 0 — an unsafe name skips the download entirely", *hits)
			}
			if _, ok := ix.Lookup(name); ok {
				t.Errorf("index holds an entry for unsafe name %q", name)
			}
			if n := ix.Len(); n != 0 {
				t.Errorf("index holds %d entries, want 0", n)
			}
			if files := filesUnder(t, parent); len(files) != 0 {
				t.Errorf("files written under the cache parent: %v, want none inside or outside the root", files)
			}
		})
	}
}

// TestPeopleResolverCachesSafeName is the control:
// an ordinary name still downloads once into
// <root>/<FirstLetter>/<Name>/folder.jpg, joins the
// index, and rewrites to GoFin's serve path — the
// guard did not close the road it protects.
func TestPeopleResolverCachesSafeName(t *testing.T) {
	srv, hits := personPhotoServer(t)
	root := t.TempDir()
	ix := BuildPeopleIndex(root)
	resolver := NewPeopleResolver(ix, root)
	p := &model.Person{Name: "Cache Actor", ImageURL: srv.URL + "/photo.jpg"}

	resolver.ResolvePerson(p)

	if got, want := p.ImageURL, PersonImageURL("Cache Actor"); got != want {
		t.Errorf("ImageURL = %q, want the serve path %q", got, want)
	}
	cached, err := os.ReadFile(filepath.Join(root, "C", "Cache Actor", "folder.jpg"))
	if err != nil {
		t.Fatalf("safe name's photo not cached: %v", err)
	}
	if string(cached) != fakePersonJPEG {
		t.Errorf("cached photo = %q, want %q", cached, fakePersonJPEG)
	}
	if _, ok := ix.Lookup("Cache Actor"); !ok {
		t.Error("index holds no entry for the cached safe name")
	}
	if *hits != 1 {
		t.Errorf("photo fetched %d times, want exactly 1", *hits)
	}
}
