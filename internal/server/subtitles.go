package server

import (
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"gofin/internal/model"
)

// Embedded subtitle delivery for the web player (Phase
// 2aj). The item page's Subtitles control lists the tracks
// the file itself carries (the probe's Subtitle streams);
// the browser player needs those tracks as WebVTT
// sidecars — a <track> element cannot read an embedded
// stream out of a raw file or a transcode. So this route
// extracts one embedded text subtitle stream to WebVTT
// with ffmpeg, caches the result in the item's transcode
// scratch directory (keyed by the source file's identity,
// so a replaced file re-extracts), and serves it as
// text/vtt. It is the same job Jellyfin's subtitle
// extraction does for its web client, at GoFin's scale.
//
// Honesty limits, stated rather than papered over:
//   - Only TEXT subtitle codecs can become WebVTT (SubRip,
//     ASS/SSA, mov_text, WebVTT itself, plain text). Bitmap
//     tracks (PGS, VobSub, DVB) carry pictures, not text —
//     turning them into text is OCR, which GoFin does not
//     do; the route answers 415 and the item page disables
//     those tracks in its menu with the reason named.
//   - The extraction is of the file's own stream, whole:
//     no offset or styling survives beyond what ffmpeg's
//     WebVTT muxer keeps (ASS styling is flattened to
//     plain cues).

// textSubtitleCodecs are the embedded subtitle codecs
// ffmpeg can convert to WebVTT text.
var textSubtitleCodecs = map[string]bool{
	"subrip":   true,
	"srt":      true,
	"ass":      true,
	"ssa":      true,
	"mov_text": true,
	"tx3g":     true,
	"webvtt":   true,
	"text":     true,
}

// subtitleExtractable reports whether a probed subtitle
// stream can be served as WebVTT (see the package note).
func subtitleExtractable(st model.MediaStream) bool {
	return st.Type == "Subtitle" && textSubtitleCodecs[strings.ToLower(st.Codec)]
}

// subtitleMu serialises extractions: two requests for the
// same track extract once, not twice.
var subtitleMu sync.Mutex

// handleSubtitleTrack serves GET
// /Videos/{itemId}/Subtitles/{index}: the item's embedded
// subtitle stream with the given (file-level) stream index,
// as WebVTT.
func (s *Server) handleSubtitleTrack(w http.ResponseWriter, r *http.Request) {
	it, ok := s.Store.Get(r.PathValue("itemId"))
	if !ok || len(it.MediaSources) == 0 {
		http.Error(w, "Item not found or has no media source", http.StatusNotFound)
		return
	}
	index, err := strconv.Atoi(r.PathValue("index"))
	if err != nil || index < 0 {
		http.Error(w, "Invalid subtitle index", http.StatusBadRequest)
		return
	}
	src := it.MediaSources[0]
	var stream *model.MediaStream
	for i := range src.MediaStreams {
		if src.MediaStreams[i].Type == "Subtitle" && src.MediaStreams[i].Index == index {
			stream = &src.MediaStreams[i]
			break
		}
	}
	if stream == nil {
		http.Error(w, "Subtitle stream not found", http.StatusNotFound)
		return
	}
	if !subtitleExtractable(*stream) {
		http.Error(w, "Subtitle stream is a bitmap track (codec "+stream.Codec+"); it cannot be converted to text", http.StatusUnsupportedMediaType)
		return
	}
	if src.Protocol != "File" {
		http.Error(w, "Only file sources are supported", http.StatusBadRequest)
		return
	}
	vtt, err := s.subtitleVTT(it, src, *stream)
	if err != nil {
		http.Error(w, "Subtitle extraction failed: "+err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/vtt; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=86400")
	http.ServeFile(w, r, vtt)
}

// subtitleVTT returns the cached WebVTT path for one
// subtitle stream, extracting it first when the cache has
// no copy for the stream's current identity. Embedded
// streams extract out of the media file; external streams
// (WO 071 sidecars) convert from the sidecar file itself,
// whose single stream is stream 0.
func (s *Server) subtitleVTT(it *model.Item, src model.MediaSource, stream model.MediaStream) (string, error) {
	input, mapArg := src.Path, fmt.Sprintf("0:%d", stream.Index)
	if stream.IsExternal {
		input, mapArg = stream.Path, "0:0"
	}
	info, err := os.Stat(input)
	if err != nil {
		return "", err
	}
	tag := model.NewImageTag(input, info.Size(), info.ModTime())
	dir := filepath.Join(s.transcodeRoot(), it.ID)
	out := filepath.Join(dir, fmt.Sprintf("sub-%d-%s.vtt", stream.Index, tag))
	if _, err := os.Stat(out); err == nil {
		return out, nil
	}
	ffmpeg, ok := s.resolveFFmpeg()
	if !ok {
		return "", fmt.Errorf("no ffmpeg available")
	}
	subtitleMu.Lock()
	defer subtitleMu.Unlock()
	if _, err := os.Stat(out); err == nil {
		return out, nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	tmp := out + ".tmp"
	cmd := exec.Command(ffmpeg,
		"-nostdin", "-v", "error", "-i", input,
		"-map", mapArg,
		"-f", "webvtt", "-y", tmp)
	if err := cmd.Run(); err != nil {
		_ = os.Remove(tmp)
		return "", fmt.Errorf("ffmpeg: %w", err)
	}
	if err := os.Rename(tmp, out); err != nil {
		_ = os.Remove(tmp)
		return "", err
	}
	return out, nil
}
