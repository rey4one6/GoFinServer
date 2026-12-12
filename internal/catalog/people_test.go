package catalog

import (
	"os"
	"path/filepath"
	"testing"
)

// writePeopleTree builds a fixture harvested People
// tree in the original Jellyfin shape:
// <root>/<FirstLetter>/<Person Name>/folder.jpg.
func writePeopleTree(t *testing.T, root string) {
	t.Helper()
	for _, p := range []string{
		filepath.Join(root, "J", "Jon Bernthal", "folder.jpg"),
		filepath.Join(root, "A", "Ada Example", "folder.jpg"),
	} {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("photo of "+filepath.Base(filepath.Dir(p))), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// A person folder with no folder.jpg is not a photo.
	if err := os.MkdirAll(filepath.Join(root, "N", "No Photo"), 0o755); err != nil {
		t.Fatal(err)
	}
	// A stray file at the top level is ignored.
	if err := os.WriteFile(filepath.Join(root, "README.txt"), []byte("hi"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestBuildPeopleIndexHitMissAndCase(t *testing.T) {
	root := t.TempDir()
	writePeopleTree(t, root)
	ix := BuildPeopleIndex(root)
	if ix.Len() != 2 {
		t.Fatalf("index Len = %d, want 2 (only folders holding folder.jpg)", ix.Len())
	}
	path, ok := ix.Lookup("Jon Bernthal")
	if !ok {
		t.Fatal("Lookup(Jon Bernthal) missed a person in the tree")
	}
	if want := filepath.Join(root, "J", "Jon Bernthal", "folder.jpg"); path != want {
		t.Errorf("Lookup path = %q, want %q", path, want)
	}
	// The key is normalized: case and surrounding
	// whitespace do not matter.
	for _, name := range []string{"jon bernthal", "JON BERNTHAL", "  Jon Bernthal  "} {
		if _, ok := ix.Lookup(name); !ok {
			t.Errorf("Lookup(%q) missed; the key must be case-insensitive and trimmed", name)
		}
	}
	if _, ok := ix.Lookup("No Photo"); ok {
		t.Error("Lookup(No Photo) hit a folder with no folder.jpg")
	}
	if _, ok := ix.Lookup("Nobody Here"); ok {
		t.Error("Lookup(Nobody Here) hit a person who is not in the tree")
	}
}

func TestBuildPeopleIndexAbsentTree(t *testing.T) {
	for _, root := range []string{"", filepath.Join(t.TempDir(), "does-not-exist")} {
		ix := BuildPeopleIndex(root)
		if ix.Len() != 0 {
			t.Errorf("BuildPeopleIndex(%q) Len = %d, want 0 for an absent tree", root, ix.Len())
		}
		if _, ok := ix.Lookup("Jon Bernthal"); ok {
			t.Errorf("BuildPeopleIndex(%q) Lookup hit on an empty index", root)
		}
	}
}

func TestPersonImageURL(t *testing.T) {
	if got, want := PersonImageURL("Jon Bernthal"), "/People/Jon%20Bernthal/Images/Primary"; got != want {
		t.Errorf("PersonImageURL = %q, want %q", got, want)
	}
}

// TestStorePeoplePhotoLazyBuild pins the snapshot-only
// path: with no scan having installed an index, the
// store builds one from the people tree beside its
// snapshot file.
func TestStorePeoplePhotoLazyBuild(t *testing.T) {
	dir := t.TempDir()
	writePeopleTree(t, filepath.Join(dir, "people"))
	store := New(filepath.Join(dir, "catalog.json"))
	path, ok := store.PeoplePhoto("jon bernthal")
	if !ok {
		t.Fatal("PeoplePhoto missed on the lazily built index")
	}
	if want := filepath.Join(dir, "people", "J", "Jon Bernthal", "folder.jpg"); path != want {
		t.Errorf("PeoplePhoto path = %q, want %q", path, want)
	}
	if _, ok := store.PeoplePhoto("Nobody Here"); ok {
		t.Error("PeoplePhoto hit an unknown name")
	}
}
