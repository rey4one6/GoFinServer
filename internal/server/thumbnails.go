package server

// Phase 2an: generated episode thumbnails.
//
// On the real library, dozens of episodes carry no image at
// all: no still beside the file, no TMDB still, nothing — so
// every client that asks for the episode's Primary/Thumb
// image gets a 404 and shows a blank. Jellyfin closes that
// gap by extracting a frame from the video itself
// (MediaBrowser.Providers' VideoImageProvider over
// MediaEncoder.ExtractVideoImage): grab a frame 10% into
// the runtime (10 seconds in when the runtime is unknown),
// with ffmpeg's -ss ahead of the input.
//
// GoFin's port follows that shape, with the house rules the
// rest of the server already lives by:
//
//   - The frame is written into the image cache
//     (ImageCacheDir/<itemID>/thumb.jpg) — the same layout
//     the TMDB Refresher caches downloaded artwork in —
//     never beside the media file: library mounts may be
//     read-only, and server-generated files belong to the
//     server's own data dir (Jellyfin likewise keeps
//     extracted images under its metadata paths, not in the
//     library).
//   - It is recorded on the item exactly the way an episode
//     still is recorded (the Refresher's ensureEpisodeStill,
//     and local discovery's thumb promotion): one file,
//     attached as BOTH Primary and Thumb at index 0, so the
//     existing image routes serve it with no route changes.
//   - It never overwrites: an episode that already has a
//     Primary or Thumb image whose file exists on disk is
//     skipped whole, and an already-generated cache file is
//     re-attached without re-extracting — so the pass is
//     idempotent and cheap to re-run after every rescan
//     (a rescan rebuilds items from local discovery alone,
//     and this pass simply re-records the generated refs).
//   - It never fails its caller: one corrupt file costs one
//     Failed count, not the scan. No ffmpeg at all makes the
//     whole pass a quiet no-op, like probing without
//     ffprobe.
//
// The web UI's episode art is untouched by design: episode
// pages and rows wear the season's cover (Phase 2ad, pinned
// by webui tests) regardless of the episode's own images.
// These thumbnails serve the API and the clients that ask
// for them (JellyCon and friends), which is where the blank
// pictures were.

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"time"

	"gofin/internal/model"
)

// ThumbnailStats is the outcome of one thumbnail pass, and
// the JSON answer of POST /Library/Thumbnails.
type ThumbnailStats struct {
	Considered int `json:"Considered"` // episodes looked at
	Generated  int `json:"Generated"`  // frames extracted this pass
	Reused     int `json:"Reused"`     // cache file already on disk, refs re-attached
	Skipped    int `json:"Skipped"`    // already imaged, no video, or no ffmpeg
	Failed     int `json:"Failed"`     // extraction attempted and failed
}

// thumbnailDest is the generated thumbnail's home: the image
// cache layout the Refresher established, <cache>/<itemID>/.
func (s *Server) thumbnailDest(itemID string) string {
	cacheDir := s.ImageCacheDir
	if cacheDir == "" {
		cacheDir = "data/images"
	}
	return filepath.Join(cacheDir, itemID, "thumb.jpg")
}

// GenerateEpisodeThumbnails runs one pass over the catalog:
// every episode with no usable image gets a frame extracted
// from its own file. It returns the pass's statistics; it
// never returns an error, by the house rule above. When at
// least one episode changed, the catalog snapshot is saved
// so the recorded refs survive a restart.
func (s *Server) GenerateEpisodeThumbnails() ThumbnailStats {
	var stats ThumbnailStats
	ffmpeg, ok := s.resolveFFmpeg()
	if !ok {
		return stats
	}
	changed := false
	for _, it := range s.Store.All() {
		if it == nil || it.Type != model.KindEpisode {
			continue
		}
		stats.Considered++
		if episodeHasUsableImage(it) {
			stats.Skipped++
			continue
		}
		if it.Path == "" || !episodeHasVideo(it) {
			stats.Skipped++
			continue
		}
		dest := s.thumbnailDest(it.ID)
		if fileOnDisk(dest) {
			// A previous pass (or a previous run of the
			// server) already extracted this frame; the
			// rescan just dropped the refs. Re-attach
			// without touching ffmpeg.
			if attachThumbnail(it, dest) {
				stats.Reused++
				changed = true
			} else {
				stats.Failed++
			}
			continue
		}
		if err := extractEpisodeFrame(ffmpeg, it, dest); err != nil {
			stats.Failed++
			continue
		}
		if attachThumbnail(it, dest) {
			stats.Generated++
			changed = true
		} else {
			stats.Failed++
		}
	}
	if changed {
		_ = s.Store.Save()
	}
	return stats
}

// generateThumbnailsPass is the rescan-time wrapper: run the
// pass, log one summary line when it did anything worth
// reporting. Wired into RescanLibraries beside the TMDB
// metadata pass, which it follows (a TMDB still, when one
// lands, is a real still and wins — the episode is then
// imaged and this pass skips it).
func (s *Server) generateThumbnailsPass() {
	stats := s.GenerateEpisodeThumbnails()
	if stats.Generated > 0 || stats.Reused > 0 || stats.Failed > 0 {
		log.Printf("episode thumbnails: %d generated, %d reused, %d skipped, %d failed (of %d episodes)",
			stats.Generated, stats.Reused, stats.Skipped, stats.Failed, stats.Considered)
	}
}

// handleLibraryThumbnails runs the thumbnail pass on demand
// — the maintenance trigger (POST /Library/Thumbnails),
// answering the pass's statistics as JSON. It mirrors
// /Library/Refresh's place in the API: an operator can run it
// against a live server after a deploy without forcing a
// full rescan.
func (s *Server) handleLibraryThumbnails(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.GenerateEpisodeThumbnails())
}

// episodeHasUsableImage reports whether the episode already
// carries a Primary or Thumb image whose file is actually
// on disk. A recorded ref whose file has vanished does not
// count — that is precisely the gap this pass exists to
// close.
func episodeHasUsableImage(it *model.Item) bool {
	for _, img := range it.Images {
		if img.Type != model.ImagePrimary && img.Type != model.ImageThumb {
			continue
		}
		if fileOnDisk(img.Path) {
			return true
		}
	}
	return false
}

// episodeHasVideo reports whether the episode's probed
// streams include a video stream (Jellyfin's
// VideoImageProvider skips extraction when there is none).
// When nothing was probed — probing off, or a source with
// no recorded streams — it answers true and lets ffmpeg be
// the judge; a file with no video simply fails extraction
// and costs one Failed count.
func episodeHasVideo(it *model.Item) bool {
	for _, src := range it.MediaSources {
		if len(src.MediaStreams) == 0 {
			return true
		}
		for _, st := range src.MediaStreams {
			if st.Type == "Video" {
				return true
			}
		}
	}
	return len(it.MediaSources) == 0
}

func fileOnDisk(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir() && info.Size() > 0
}

// thumbnailOffset is Jellyfin's VideoImageProvider rule,
// verbatim: "If we know the duration, grab it from 10% into
// the video. Otherwise just 10 seconds in." Ten percent is
// well past the black opening seconds and studio logos,
// without landing so deep it spoils or misses short files.
func thumbnailOffset(runTimeTicks int64) time.Duration {
	if runTimeTicks > 0 {
		return model.DurationFromTicks(runTimeTicks / 10)
	}
	return 10 * time.Second
}

// thumbnailFilter renders the extracted frame onto the
// exact capture-standard canvas (WO 051): the frame
// scaled to fit inside 640×360 — never cropped, aspect
// kept — then padded out to exactly 640×360 with the
// faces' deep-blue (padColor, the serve conform's
// tone). A 4:3 or scope episode's capture now carries
// the standard 16:9 shape instead of its source's, the
// same fit-and-pad the serve path applies to stills it
// did not generate. Phase 2cq (round 4): the scale
// fills the box — upscaling allowed, the same fill
// rule as the serve conform's fitCanvas — so a frame
// from a small source (an SD episode) lands full-fit
// (480×360 for 4:3) instead of native-size in the
// middle of the canvas. (The pre-2cq filter clamped
// w/h to the input size with min(), which forbade the
// upscale; force_original_aspect_ratio=decrease on
// the full box scales either way.)
const thumbnailFilter = "scale=w=640:h=360:force_original_aspect_ratio=decrease,pad=w=640:h=360:x='(ow-iw)/2':y='(oh-ih)/2':color=0x04182B"

// extractEpisodeFrame runs ffmpeg once to pull a single
// frame out of the episode's file into dest, in
// MediaEncoder.ExtractVideoImage's shape: -ss ahead of the
// input (fast seek, decoded accurately by modern ffmpeg),
// one frame, rendered onto the exact 640×360 capture
// canvas (thumbnailFilter). The frame lands in a temp file
// in the destination directory and is renamed into place,
// so the image route can never serve a half-written file.
func extractEpisodeFrame(ffmpeg string, it *model.Item, dest string) error {
	dir := filepath.Dir(dest)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "thumb-*.jpg")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	tmp.Close()
	defer os.Remove(tmpPath) // no-op after a successful rename

	offset := thumbnailOffset(it.RunTimeTicks)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, ffmpeg,
		"-nostdin", "-v", "error",
		"-ss", strconv.FormatFloat(offset.Seconds(), 'f', 3, 64),
		"-i", it.Path,
		"-frames:v", "1",
		"-vf", thumbnailFilter,
		"-q:v", "3",
		"-y", tmpPath)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("ffmpeg thumbnail %s: %w: %s", it.Path, err, out)
	}
	if !fileOnDisk(tmpPath) {
		return fmt.Errorf("ffmpeg thumbnail %s: no frame produced", it.Path)
	}
	return os.Rename(tmpPath, dest)
}

// attachThumbnail records dest on the episode as both its
// Primary and its Thumb image at index 0 — the recording
// shape ensureEpisodeStill established for episode stills —
// replacing any same-type/index refs (which can only be
// stale ones whose files vanished; usable images are
// skipped before this is reached). It reports whether the
// file could be stat'd into a ref.
func attachThumbnail(it *model.Item, dest string) bool {
	info, err := os.Stat(dest)
	if err != nil || info.IsDir() {
		return false
	}
	primary := model.ImageRef{
		Type:  model.ImagePrimary,
		Index: 0,
		Path:  dest,
		Tag:   model.NewImageTag(dest, info.Size(), info.ModTime()),
	}
	thumb := primary
	thumb.Type = model.ImageThumb
	images := make([]model.ImageRef, 0, len(it.Images)+2)
	for _, img := range it.Images {
		if img.Index == 0 && (img.Type == model.ImagePrimary || img.Type == model.ImageThumb) {
			continue // replaced below
		}
		images = append(images, img)
	}
	images = append(images, primary, thumb)
	it.SetImages(images)
	return true
}
