package server

import (
	"fmt"
	"math"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"gofin/internal/model"
)

// Subtitles inside the HLS stream (Phase 2ao).
//
// Phase 2aj's stated limit: on the native-HLS path
// (WebKit/Apple) the page's <track> sidecars do not apply —
// AVFoundation builds its caption menu from the playlist,
// not the page — so subtitles have to ride INSIDE the
// playlist. This is Jellyfin's shape, ported from
// DynamicHlsHelper.AddSubtitles and SubtitleController's
// playlist/segment endpoints:
//
//   - The computed master playlist gains one EXT-X-MEDIA
//     subtitle rendition per TEXT subtitle stream (the
//     same subtitleExtractable gate 2aj's menu uses —
//     bitmap tracks stay listed-but-disabled on the page
//     and never enter the playlist), GROUP-ID "subs", and
//     the variant's STREAM-INF names the group.
//   - Each rendition points at a generated WebVTT media
//     playlist whose segments are cut on the SAME grid
//     the encode plan already produces (segmentLengths:
//     the video playlist's own windows), so a subtitle
//     segment and its video segment span the same seconds.
//   - A segment's cues are cut from the whole-track WebVTT
//     2aj's extraction already caches (subtitleVTT) — no
//     second extraction — filtered with Jellyfin's
//     FilterEvents overlap rule, timestamps kept absolute
//     (their CopyTimestamps shape), under a constant
//     X-TIMESTAMP-MAP header that anchors media time zero
//     to the TS timeline the segments actually carry.

// hlsVttTimestampMapMpegts is the MPEGTS value (90 kHz
// units) that media time zero maps to in every HLS WebVTT
// segment's X-TIMESTAMP-MAP. Jellyfin's flat constant is
// 900000 — its legacy TS offset of 10s. GoFin's segments
// carry no such offset (Phase 2t removed the token that
// caused it); their timeline starts at the MPEG-TS muxer's
// standard 1.4s floor, desk-measured as seg0's first DTS
// of exactly 1.400000. So GoFin's constant is its own
// measured floor: 1.4 * 90000 = 126000. LOCAL stays
// 00:00:00.000 and cue times stay absolute, so the one
// constant serves every segment of every rendition.
const hlsVttTimestampMapMpegts = 126000

// hlsSubtitle is one text subtitle stream of a media
// source, with the display name its master-playlist
// rendition carries.
type hlsSubtitle struct {
	stream model.MediaStream
	name   string
}

// hlsSubtitles lists a media source's TEXT subtitle
// streams in probe order — the renditions the master
// playlist declares. Bitmap streams are excluded by the
// same subtitleExtractable gate the item page's menu
// disables them with: a rendition the segment route
// would refuse (415) is never advertised.
func hlsSubtitles(src model.MediaSource) []hlsSubtitle {
	var out []hlsSubtitle
	seen := make(map[string]int)
	for _, st := range src.MediaStreams {
		if !subtitleExtractable(st) || !isEnglishSubtitle(st) {
			continue
		}
		name := hlsSubtitleLanguageName(st.Language)
		if name == "" {
			name = fmt.Sprintf("Track %d", st.Index)
		}
		seen[name]++
		if n := seen[name]; n > 1 {
			// Two tracks of one language would collide
			// as rendition NAMEs; number the repeats,
			// the way a player menu would.
			name = fmt.Sprintf("%s %d", name, n)
		}
		out = append(out, hlsSubtitle{stream: st, name: name})
	}
	return out
}

// hlsSubtitleLanguageName mirrors webui's
// subtitleLanguageName (the item page's Subtitles menu),
// so a track wears the same name in the HLS rendition
// group as in the page menu.
func hlsSubtitleLanguageName(code string) string {
	switch strings.ToLower(code) {
	case "eng":
		return "English"
	case "spa":
		return "Spanish"
	case "fra", "fre":
		return "French"
	case "deu", "ger":
		return "German"
	case "jpn":
		return "Japanese"
	case "kor":
		return "Korean"
	case "zho", "chi":
		return "Chinese"
	case "por":
		return "Portuguese"
	case "ita":
		return "Italian"
	case "rus":
		return "Russian"
	case "und", "":
		return ""
	}
	return code
}

// subtitleMediaLine renders one EXT-X-MEDIA subtitle
// rendition in DynamicHlsHelper.AddSubtitles' literal
// format. Posture: DEFAULT is YES only for the stream
// the probe marks default (Jellyfin marks the client's
// selected stream; GoFin's HLS path has no per-request
// selection, so the file's own default is the honest
// stand-in), AUTOSELECT is YES on every rendition (the
// player may match the device language), FORCED is NO —
// GoFin's probe records no forced flag, so none is
// claimed. LANGUAGE is the probe's code as recorded,
// "Unknown" when it recorded none (Jellyfin's fallback).
// The URI is relative to the master playlist's own URL,
// Jellyfin's shape: Subtitles/{index}/subtitles.m3u8.
func subtitleMediaLine(sub hlsSubtitle) string {
	def := "NO"
	if sub.stream.IsDefault {
		def = "YES"
	}
	lang := sub.stream.Language
	if lang == "" {
		lang = "Unknown"
	}
	return fmt.Sprintf("#EXT-X-MEDIA:TYPE=SUBTITLES,GROUP-ID=\"subs\",NAME=%q,DEFAULT=%s,FORCED=NO,AUTOSELECT=YES,URI=\"Subtitles/%d/subtitles.m3u8\",LANGUAGE=%q",
		sub.name, def, sub.stream.Index, lang)
}

// buildSubtitlePlaylist renders one rendition's VOD media
// playlist: the video playlist's own segment windows
// (segmentLengths), one WebVTT segment per window, in
// SubtitleController.GetSubtitlePlaylist's shape on
// GoFin's main-playlist header order. TARGETDURATION is
// the ceiling of the longest window — no audio-tail
// allowance (the main playlist's overshoot is an audio
// frame artefact; text cues are cut exactly on the grid).
func buildSubtitlePlaylist(lengths []float64) string {
	maxLen := 0.0
	for _, l := range lengths {
		if l > maxLen {
			maxLen = l
		}
	}
	var b strings.Builder
	b.WriteString("#EXTM3U\n")
	b.WriteString("#EXT-X-PLAYLIST-TYPE:VOD\n")
	b.WriteString("#EXT-X-VERSION:3\n")
	fmt.Fprintf(&b, "#EXT-X-TARGETDURATION:%d\n", int(math.Ceil(maxLen)))
	b.WriteString("#EXT-X-MEDIA-SEQUENCE:0\n")
	for i, l := range lengths {
		fmt.Fprintf(&b, "#EXTINF:%.6f,\nseg%d.vtt\n", l, i)
	}
	b.WriteString("#EXT-X-ENDLIST\n")
	return b.String()
}

// --- WebVTT cutting ---

// vttCue is one cue of an extracted WebVTT track: its
// timing in ticks and its block text verbatim (identifier
// line, timing line with any settings, payload lines),
// without the blank line that separates blocks.
type vttCue struct {
	startTicks int64
	endTicks   int64
	text       string
}

// parseVTTTime parses a WebVTT timestamp (MM:SS.mmm or
// HH:MM:SS.mmm) to ticks.
func parseVTTTime(s string) (int64, bool) {
	parts := strings.Split(strings.TrimSpace(s), ":")
	if len(parts) < 2 || len(parts) > 3 {
		return 0, false
	}
	var h, m int64
	secPart := parts[len(parts)-1]
	if len(parts) == 3 {
		v, err := strconv.ParseInt(parts[0], 10, 64)
		if err != nil {
			return 0, false
		}
		h = v
	}
	mv, err := strconv.ParseInt(parts[len(parts)-2], 10, 64)
	if err != nil {
		return 0, false
	}
	m = mv
	dot := strings.IndexByte(secPart, '.')
	if dot < 0 {
		return 0, false
	}
	sec, err := strconv.ParseInt(secPart[:dot], 10, 64)
	if err != nil {
		return 0, false
	}
	msStr := secPart[dot+1:]
	for len(msStr) < 3 {
		msStr += "0"
	}
	ms, err := strconv.ParseInt(msStr[:3], 10, 64)
	if err != nil {
		return 0, false
	}
	d := time.Duration(h)*time.Hour + time.Duration(m)*time.Minute +
		time.Duration(sec)*time.Second + time.Duration(ms)*time.Millisecond
	return int64(d / 100), true // 1 tick = 100ns
}

// parseVTTCues reads an extracted WebVTT track into its
// cues. Header, NOTE, STYLE and REGION blocks are
// dropped — only cue blocks (a timing line containing
// " --> ") survive, kept verbatim.
func parseVTTCues(data string) []vttCue {
	data = strings.ReplaceAll(data, "\r\n", "\n")
	var cues []vttCue
	for _, block := range strings.Split(data, "\n\n") {
		block = strings.Trim(block, "\n")
		if block == "" {
			continue
		}
		lines := strings.Split(block, "\n")
		timing := -1
		for i, line := range lines {
			if strings.Contains(line, " --> ") {
				timing = i
				break
			}
		}
		if timing < 0 {
			continue
		}
		arrow := strings.SplitN(lines[timing], " --> ", 2)
		start, ok1 := parseVTTTime(arrow[0])
		endFields := strings.Fields(arrow[1])
		if len(endFields) == 0 {
			continue
		}
		end, ok2 := parseVTTTime(endFields[0])
		if !ok1 || !ok2 {
			continue
		}
		cues = append(cues, vttCue{startTicks: start, endTicks: end, text: block})
	}
	return cues
}

// cutVTTSegment renders the WebVTT segment covering the
// tick window [startTicks, endTicks): the constant
// X-TIMESTAMP-MAP header, then every cue overlapping the
// window, verbatim, at its absolute time — Jellyfin's
// FilterEvents overlap rule in spirit (a cue is dropped
// only when it has fully elapsed before the window or
// starts at/after its end; the window is half-open, so a
// cue starting exactly on a boundary belongs to the
// segment it starts in) under their CopyTimestamps
// posture.
func cutVTTSegment(cues []vttCue, startTicks, endTicks int64) string {
	var b strings.Builder
	b.WriteString("WEBVTT\n")
	fmt.Fprintf(&b, "X-TIMESTAMP-MAP=MPEGTS:%d,LOCAL:00:00:00.000\n\n", hlsVttTimestampMapMpegts)
	for _, c := range cues {
		if c.endTicks <= startTicks || c.startTicks >= endTicks {
			continue
		}
		b.WriteString(c.text)
		b.WriteString("\n\n")
	}
	return b.String()
}

// --- Handlers ---

// hlsSubtitleGate resolves the rendition playlist and
// segment requests' shared gates, in handleSubtitleTrack's
// order: the item (404), the stream index (400 malformed,
// 404 unknown), a text codec (415 — bitmap refused by
// name, exactly as 2aj left it), a file source (400), and
// a known runtime (501 — the playlist grid is computed
// from it, as hlsPreamble rules the video playlists).
func (s *Server) hlsSubtitleGate(w http.ResponseWriter, r *http.Request) (*model.Item, model.MediaSource, *model.MediaStream, []float64, bool) {
	it, ok := s.Store.Get(r.PathValue("itemId"))
	if !ok || len(it.MediaSources) == 0 {
		http.Error(w, "Item not found or has no media source", http.StatusNotFound)
		return nil, model.MediaSource{}, nil, nil, false
	}
	index, err := strconv.Atoi(r.PathValue("index"))
	if err != nil || index < 0 {
		http.Error(w, "Invalid subtitle index", http.StatusBadRequest)
		return nil, model.MediaSource{}, nil, nil, false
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
		return nil, model.MediaSource{}, nil, nil, false
	}
	if !subtitleExtractable(*stream) {
		http.Error(w, "Subtitle stream is a bitmap track (codec "+stream.Codec+"); it cannot be converted to text", http.StatusUnsupportedMediaType)
		return nil, model.MediaSource{}, nil, nil, false
	}
	if src.Protocol != "File" {
		http.Error(w, "Only file sources are supported", http.StatusBadRequest)
		return nil, model.MediaSource{}, nil, nil, false
	}
	ticks := itemRuntimeTicks(it)
	if ticks <= 0 {
		http.Error(w, "HLS subtitles unavailable: the item's runtime is unknown, so the playlist cannot be computed", http.StatusNotImplemented)
		return nil, model.MediaSource{}, nil, nil, false
	}
	return it, src, stream, segmentLengths(ticks), true
}

// handleHLSSubtitlePlaylist serves GET
// /Videos/{itemId}/Subtitles/{index}/subtitles.m3u8: the
// rendition playlist the master's EXT-X-MEDIA points at.
// It is computed from the runtime alone — no encode
// session is started; the segments materialise from the
// extraction cache as the player asks for them.
func (s *Server) handleHLSSubtitlePlaylist(w http.ResponseWriter, r *http.Request) {
	_, _, _, lengths, ok := s.hlsSubtitleGate(w, r)
	if !ok {
		return
	}
	w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
	_, _ = w.Write([]byte(buildSubtitlePlaylist(lengths)))
}

var hlsSubtitleSegmentRe = regexp.MustCompile(`^seg([0-9]+)\.vtt$`)

// parseSubtitleSegmentName validates a subtitle segment
// path value with parseSegmentName's strictness: exactly
// seg<digits>.vtt in canonical form.
func parseSubtitleSegmentName(name string) (int, bool) {
	m := hlsSubtitleSegmentRe.FindStringSubmatch(name)
	if m == nil {
		return 0, false
	}
	idx, err := strconv.Atoi(m[1])
	if err != nil || strconv.Itoa(idx) != m[1] {
		return 0, false
	}
	return idx, true
}

// handleHLSSubtitleSegment serves GET
// /Videos/{itemId}/Subtitles/{index}/seg{n}.vtt: window n
// of the rendition, cut from the cached whole-track
// extraction (subtitleVTT — the same cache 2aj's track
// route fills) on the video playlist's own grid: window
// n starts at n segment lengths into the runtime.
func (s *Server) handleHLSSubtitleSegment(w http.ResponseWriter, r *http.Request) {
	idx, ok := parseSubtitleSegmentName(r.PathValue("segment"))
	if !ok {
		http.NotFound(w, r)
		return
	}
	it, src, stream, lengths, ok := s.hlsSubtitleGate(w, r)
	if !ok {
		return
	}
	if idx >= len(lengths) {
		http.NotFound(w, r)
		return
	}
	vtt, err := s.subtitleVTT(it, src, *stream)
	if err != nil {
		http.Error(w, "Subtitle extraction failed: "+err.Error(), http.StatusInternalServerError)
		return
	}
	data, err := os.ReadFile(vtt)
	if err != nil {
		http.Error(w, "Subtitle extraction unavailable: "+err.Error(), http.StatusInternalServerError)
		return
	}
	totalTicks := itemRuntimeTicks(it)
	startTicks := int64(idx) * hlsSegmentTicks
	if startTicks > totalTicks {
		startTicks = totalTicks
	}
	endTicks := startTicks + hlsSegmentTicks
	if endTicks > totalTicks {
		endTicks = totalTicks
	}
	w.Header().Set("Content-Type", "text/vtt; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=86400")
	_, _ = w.Write([]byte(cutVTTSegment(parseVTTCues(string(data)), startTicks, endTicks)))
}
