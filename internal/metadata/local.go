package metadata

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"gofin/internal/model"
)

// Local artwork discovery, following the file-name conventions of
// Jellyfin's LocalImageProvider / EpisodeLocalImageProvider.
// Image extensions in preference order.
var imageExts = []string{".jpg", ".jpeg", ".png", ".webp"}

// pngFirstExts is the extension preference for logos, which are
// usually transparent PNGs.
var pngFirstExts = []string{".png", ".jpg", ".jpeg", ".webp"}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

// findImage returns dir/name with the first matching image extension.
func findImage(dir, name string, pngFirst bool) (string, bool) {
	exts := imageExts
	if pngFirst {
		exts = pngFirstExts
	}
	for _, ext := range exts {
		p := filepath.Join(dir, name+ext)
		if fileExists(p) {
			return p, true
		}
	}
	return "", false
}

func makeRef(imageType string, index int, path string) (model.ImageRef, bool) {
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return model.ImageRef{}, false
	}
	return model.ImageRef{
		Type:  imageType,
		Index: index,
		Path:  path,
		Tag:   model.NewImageTag(path, info.Size(), info.ModTime()),
	}, true
}

// addFirst appends the first existing image among names as imageType.
func addFirst(images []model.ImageRef, dir string, names []string, imageType string, pngFirst bool) []model.ImageRef {
	for _, name := range names {
		if p, ok := findImage(dir, name, pngFirst); ok {
			if ref, ok := makeRef(imageType, 0, p); ok {
				return append(images, ref)
			}
			return images
		}
	}
	return images
}

// addBackdrops appends backdrop images for each stem: the plain file
// first, then numbered "<stem>-1", "<stem>-2", ... while present.
// Indexes are assigned in the order found.
func addBackdrops(images []model.ImageRef, dir string, stems []string) []model.ImageRef {
	next := 0
	for _, img := range images {
		if img.Type == model.ImageBackdrop {
			next++
		}
	}
	for _, stem := range stems {
		if p, ok := findImage(dir, stem, false); ok {
			if ref, ok := makeRef(model.ImageBackdrop, next, p); ok {
				images = append(images, ref)
				next++
			}
		}
		for i := 1; i <= 20; i++ {
			p, ok := findImage(dir, fmt.Sprintf("%s-%d", stem, i), false)
			if !ok {
				break
			}
			if ref, ok := makeRef(model.ImageBackdrop, next, p); ok {
				images = append(images, ref)
				next++
			}
		}
	}
	return images
}

// MovieImages discovers local artwork for a movie in dir, where base
// is the video filename without its extension.
func MovieImages(dir, base string) []model.ImageRef {
	var images []model.ImageRef
	images = addFirst(images, dir, []string{"poster", "folder", "cover", "movie", base + "-poster"}, model.ImagePrimary, false)
	images = addBackdrops(images, dir, []string{"fanart", "backdrop", base + "-fanart"})
	images = addFirst(images, dir, []string{"logo", "clearlogo"}, model.ImageLogo, true)
	return images
}

// SeriesImages discovers local artwork in a series folder.
func SeriesImages(dir string) []model.ImageRef {
	var images []model.ImageRef
	images = addFirst(images, dir, []string{"poster", "folder", "cover", "show"}, model.ImagePrimary, false)
	images = addBackdrops(images, dir, []string{"fanart", "backdrop"})
	images = addFirst(images, dir, []string{"logo", "clearlogo"}, model.ImageLogo, true)
	return images
}

// SeasonImages discovers a season poster. Jellyfin's convention puts
// season posters in the series folder ("season01-poster.jpg", season 0
// also "season-specials-poster.jpg"); a poster/folder/cover inside the
// season's own folder (seasonDir, "" when the season is virtual) is
// the fallback.
func SeasonImages(seriesDir string, seasonNum int, seasonDir string) []model.ImageRef {
	names := []string{
		fmt.Sprintf("season%02d-poster", seasonNum),
		fmt.Sprintf("season%d-poster", seasonNum),
	}
	if seasonNum == 0 {
		names = append(names, "season-specials-poster")
	}
	var images []model.ImageRef
	images = addFirst(images, seriesDir, names, model.ImagePrimary, false)
	if len(images) == 0 && seasonDir != "" {
		images = addFirst(images, seasonDir, []string{"poster", "folder", "cover"}, model.ImagePrimary, false)
	}
	return images
}

// EpisodeImages discovers artwork beside an episode video file:
// "<base>.<ext>" is the primary image, "<base>-thumb.<ext>" the thumb.
// An episode still IS the episode's Primary image in Jellyfin (the
// TMDB refresher's ensureEpisodeStill attaches stills the same way),
// and on real libraries the -thumb file is usually the only still
// present — so when there is no same-basename image, the thumb file
// is registered as Primary too. Without that, thumb-only episodes
// carried a Thumb tag but every Primary request 404'd and clients
// (which ask for Primary) showed blank episode pictures.
func EpisodeImages(videoPath string) []model.ImageRef {
	dir := filepath.Dir(videoPath)
	base := strings.TrimSuffix(filepath.Base(videoPath), filepath.Ext(videoPath))
	var images []model.ImageRef
	images = addFirst(images, dir, []string{base}, model.ImagePrimary, false)
	images = addFirst(images, dir, []string{base + "-thumb"}, model.ImageThumb, false)
	if !hasType(images, model.ImagePrimary) {
		for _, img := range images {
			if img.Type == model.ImageThumb {
				primary := img
				primary.Type = model.ImagePrimary
				images = append(images, primary)
				break
			}
		}
	}
	return images
}

func hasType(images []model.ImageRef, imageType string) bool {
	for _, img := range images {
		if img.Type == imageType {
			return true
		}
	}
	return false
}

// MovieNFO returns the NFO path for a movie: "<base>.nfo" beside the
// video, else "movie.nfo" in the same folder, else "".
func MovieNFO(dir, base string) string {
	if p := filepath.Join(dir, base+".nfo"); fileExists(p) {
		return p
	}
	if p := filepath.Join(dir, "movie.nfo"); fileExists(p) {
		return p
	}
	return ""
}

// SeriesNFO returns the "tvshow.nfo" path in a series folder, or "".
func SeriesNFO(dir string) string {
	if p := filepath.Join(dir, "tvshow.nfo"); fileExists(p) {
		return p
	}
	return ""
}

// EpisodeNFO returns the "<base>.nfo" path beside an episode video
// file, or "".
func EpisodeNFO(videoPath string) string {
	dir := filepath.Dir(videoPath)
	base := strings.TrimSuffix(filepath.Base(videoPath), filepath.Ext(videoPath))
	if p := filepath.Join(dir, base+".nfo"); fileExists(p) {
		return p
	}
	return ""
}
