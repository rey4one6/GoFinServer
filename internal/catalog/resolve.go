package catalog

import (
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"gofin/internal/model"
)

// PeopleResolver is the ONE person-photo resolution
// pass (Phase 2bv), shared by the library scan and
// the TMDB refresher — a person resolves the same way
// however they arrived. Per person, in order:
//
//   - a name the index holds becomes GoFin's own
//     serve path (PersonImageURL) — the index wins
//     over the raw thumb, because the name is the key;
//   - an http(s) thumb with no index hit is downloaded
//     ONCE into the people cache — the same tree the
//     index was built from, <root>/<FirstLetter>/<Name>/
//     folder.jpg — added to the index, and rewritten
//     to the serve path. This is the new-title road:
//     Sonarr/Radarr NFOs and TMDB both carry cast with
//     remote thumbs, and GoFin ends up serving the
//     photo itself. On ANY download failure (network,
//     non-200, non-image) the remote URL stays verbatim
//     — a working remote is never blanked over a failed
//     download;
//   - anything else — a local path with no index hit
//     (a dead Jellyfin-era path), or empty — is blanked,
//     so the person renders as the initials tile.
//
// Downloads are bounded: only people actually appearing
// on the items being resolved, one attempt per person
// per resolver (a resolver is one pass — a scan or a
// refresh), a short client timeout, a size cap, and a
// failure never propagates: Resolve* report nothing but
// whether a URL changed.
type PeopleResolver struct {
	// Index is the person-photo index resolved
	// against; downloads that land join it.
	Index *PeopleIndex
	// Root is the people tree / cache directory
	// downloads are written into. Empty disables
	// downloading: remote thumbs then ride verbatim,
	// the pre-2bv behaviour.
	Root string
	// Client fetches the remote thumbs; nil uses a
	// default client with a 10-second timeout.
	Client *http.Client

	attempted map[string]bool // normalized names already tried this pass
}

// maxPersonPhotoBytes caps a single photo download.
const maxPersonPhotoBytes = 20 << 20

var defaultPeopleClient = &http.Client{Timeout: 10 * time.Second}

// NewPeopleResolver builds a resolver over ix writing
// downloads under root. A nil index starts from the
// tree at root itself (empty when root is empty or
// the tree absent).
func NewPeopleResolver(ix *PeopleIndex, root string) *PeopleResolver {
	if ix == nil {
		ix = BuildPeopleIndex(root)
	}
	return &PeopleResolver{Index: ix, Root: root, attempted: map[string]bool{}}
}

// ResolvePerson rewrites one person's ImageURL in
// place, per the rules above.
func (r *PeopleResolver) ResolvePerson(p *model.Person) {
	if r == nil || p == nil {
		return
	}
	if _, ok := r.Index.Lookup(p.Name); ok {
		p.ImageURL = PersonImageURL(p.Name)
		return
	}
	if isHTTPURL(p.ImageURL) {
		if r.download(p.Name, p.ImageURL) {
			p.ImageURL = PersonImageURL(p.Name)
		}
		return // failure keeps the remote verbatim
	}
	p.ImageURL = ""
}

// ResolvePeople resolves every person on one item and
// reports whether any ImageURL changed.
func (r *PeopleResolver) ResolvePeople(it *model.Item) bool {
	if r == nil || it == nil {
		return false
	}
	changed := false
	for i := range it.People {
		before := it.People[i].ImageURL
		r.ResolvePerson(&it.People[i])
		if it.People[i].ImageURL != before {
			changed = true
		}
	}
	return changed
}

// ResolveItems resolves the people of a whole item set
// (the scan's post-pass).
func (r *PeopleResolver) ResolveItems(items []*model.Item) {
	for _, it := range items {
		r.ResolvePeople(it)
	}
}

// download fetches rawURL once for this person and
// caches it in the tree as <FirstLetter>/<Name>/
// folder.jpg, adding it to the index. Any failure
// returns false and caches nothing. A name that is
// unsafe as a single path segment is never cached
// at all (see safePersonSegment).
func (r *PeopleResolver) download(name, rawURL string) bool {
	trimmed := strings.TrimSpace(name)
	if r.Root == "" || trimmed == "" || !safePersonSegment(trimmed) {
		return false
	}
	key := NormalizePersonName(name)
	if r.attempted[key] {
		return false
	}
	r.attempted[key] = true

	client := r.Client
	if client == nil {
		client = defaultPeopleClient
	}
	req, err := http.NewRequest(http.MethodGet, rawURL, nil)
	if err != nil {
		return false
	}
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return false
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxPersonPhotoBytes))
	if err != nil || len(body) == 0 {
		return false
	}
	if !isImageResponse(resp.Header.Get("Content-Type"), body) {
		return false
	}
	letter := strings.ToUpper(string([]rune(trimmed)[0]))
	dir := filepath.Join(r.Root, letter, trimmed)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return false
	}
	dest := filepath.Join(dir, "folder.jpg")
	if err := os.WriteFile(dest, body, 0o644); err != nil {
		return false
	}
	r.Index.Add(name, dest)
	return true
}

// safePersonSegment reports whether a trimmed person
// name can stand as ONE directory name in the people
// tree. A name carrying a path separator, and the dot
// segments, are not one segment: filepath.Join would
// clean "../escaped" out of the cache root entirely
// (and ".." into its parent), while a slash name like
// "AC/DC Member" would nest below the <Letter>/<Name>
// shape BuildPeopleIndex reads back, so its cache
// could never persist. Unsafe names are never written
// to disk and never indexed — download() skips them
// and the person's remote thumb rides verbatim, the
// standing failure behaviour.
func safePersonSegment(trimmed string) bool {
	if trimmed == "." || trimmed == ".." {
		return false
	}
	return !strings.ContainsAny(trimmed, `/\`)
}

// isImageResponse decides whether a download is a
// picture: a declared Content-Type must be an image
// type; an undeclared one is sniffed from the bytes.
func isImageResponse(contentType string, body []byte) bool {
	if contentType != "" {
		mediaType, _, err := mime.ParseMediaType(contentType)
		if err != nil {
			return false
		}
		return strings.HasPrefix(mediaType, "image/")
	}
	return strings.HasPrefix(http.DetectContentType(body), "image/")
}

func isHTTPURL(u string) bool {
	lower := strings.ToLower(u)
	return strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://")
}
