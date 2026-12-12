package server

import (
	"errors"
	"fmt"
	"log"
	"math"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"gofin/internal/config"
	"gofin/internal/model"
)

// HLS transcoding for clients that natively support it (Phase 2r).
//
// This mirrors Jellyfin's Dynamic HLS (see
// reference/jellyfin/Jellyfin.Api/Controllers/DynamicHlsController.cs
// and src/Jellyfin.MediaEncoding.Hls/Playlist/
// DynamicHlsPlaylistGenerator.cs): a master playlist pointing at a
// generated VOD media playlist, and MPEG-TS segments produced by
// one ffmpeg run per item behind it. The media playlist is
// generated up front from the item's runtime with equal-length
// segments, complete and stable from the first byte; the segments
// materialise behind it as ffmpeg encodes.
//
// WebKit's media loader refuses GoFin's progressive transcode
// (it ignores byte ranges: Range -> 200, Accept-Ranges: none),
// which is why Jellyfin serves iOS over HLS instead. Clients
// whose canPlayType answers for application/vnd.apple.mpegurl
// get HLS; everyone else keeps the paths they already had.

const (
	// hlsSegmentLength is the HLS segment length in seconds:
	// Jellyfin's StreamState convention — 3 s for transcodes,
	// 6 s for stream-copy (remux). GoFin's HLS pipeline is
	// transcode-only (libx264 / h264_vaapi video, AAC audio;
	// no stream-copy path exists anywhere in the server),
	// so the single constant takes the transcode value
	// (Phase 2cl, WO 049: 3 s segments halve the unit of
	// wait at start/seek against the 6 s this was).
	hlsSegmentLength = 3
	// hlsSegmentTicks is hlsSegmentLength in .NET ticks.
	hlsSegmentTicks = hlsSegmentLength * 10_000_000
	// hlsDefaultBandwidth is the encode plan's video bitrate
	// when the media source carries no bitrate of its own:
	// the rate control's target and the master's declared
	// video term both fall back to it.
	hlsDefaultBandwidth = 5_000_000
	// hlsFirstSegmentTimeout bounds the commit-or-fallback wait
	// for a session's first segment.
	hlsFirstSegmentTimeout = 20 * time.Second
	// hlsIdleTimeout is how long a session may go untouched
	// before the reaper removes it.
	hlsIdleTimeout = 15 * time.Minute
	// hlsRestartGapSeconds is the wait window ahead of the
	// encode head (Phase 2cj): a requested segment whose
	// start is within this much runtime of the head is
	// waited for; beyond it, the encode restarts at the
	// requested segment. It is Jellyfin's gap —
	// DynamicHlsController's
	// segmentGapRequiringTranscodingChange = 24 /
	// SegmentLength segments — expressed in seconds.
	hlsRestartGapSeconds = 24.0
)

// segmentLengths computes the HLS segment lengths (in seconds)
// for a runtime, exactly like Jellyfin's
// DynamicHlsPlaylistGenerator.ComputeEqualLengthSegments (the
// GetSegmentLengthsInternal shape): whole segments of
// hlsSegmentLength plus a final remainder segment when the
// runtime is not an exact multiple. A zero runtime yields no
// segments.
func segmentLengths(totalTicks int64) []float64 {
	if totalTicks <= 0 {
		return nil
	}
	whole := totalTicks / hlsSegmentTicks
	rem := totalTicks % hlsSegmentTicks
	n := whole
	if rem != 0 {
		n++
	}
	lengths := make([]float64, n)
	for i := int64(0); i < whole; i++ {
		lengths[i] = float64(hlsSegmentLength)
	}
	if rem != 0 {
		lengths[n-1] = float64(rem) / 1e7
	}
	return lengths
}

// itemRuntimeTicks returns the runtime the playlists are computed
// from: the media source's RunTimeTicks, falling back to the
// item's own RunTimeTicks. Zero means unknown.
func itemRuntimeTicks(it *model.Item) int64 {
	if len(it.MediaSources) > 0 && it.MediaSources[0].RunTimeTicks > 0 {
		return it.MediaSources[0].RunTimeTicks
	}
	return it.RunTimeTicks
}

// buildMasterPlaylist renders the master playlist: one
// variant pointing at the (relative) media playlist,
// computed from the encode plan in DynamicHlsHelper's
// AppendPlaylist shape (Phase 2w): BANDWIDTH and
// AVERAGE-BANDWIDTH both carry the declared total bitrate
// (OutputVideoBitrate + OutputAudioBitrate — here, the
// plan's video and audio bitrates), then VIDEO-RANGE, then
// CODECS built from the output's actual profile/level via
// the HlsCodecStringHelpers port, then RESOLUTION and
// FRAME-RATE when known. Every number in it is a number the
// encode is controlled to (see encodePlan): the declared
// bitrate is the rate control's target, and the declared
// profile/level are forced on the encoder.
//
// VIDEO-RANGE=SDR is declared unconditionally: Jellyfin
// appends it when the source's probed range is known (and,
// for a transcode, always as SDR — "currently we only
// encode to SDR"); GoFin probes no range, but its encode is
// SDR by construction (8-bit output, metadata stripped), so
// the field is honest for every GoFin transcode. The audio
// codec joins CODECS only when the source has an audio
// stream, as AppendPlaylistCodecsField composes it.
//
// When the source carries TEXT subtitle streams, the
// master also declares them (Phase 2ao, see
// hls_subtitles.go): one EXT-X-MEDIA rendition per stream
// ahead of the variant — AddSubtitles' position — and
// SUBTITLES="subs" closing the STREAM-INF attributes,
// AppendPlaylist's position. With no text subtitle
// streams the output is byte-for-byte what it was before
// 2ao.
func buildMasterPlaylist(plan encodePlan, src model.MediaSource) string {
	total := plan.videoBitrate + plan.audioBitrate
	codecs := h264CodecString(plan.profile, plan.level)
	if plan.audioBitrate > 0 {
		codecs += "," + aacCodecString("")
	}
	subs := hlsSubtitles(src)
	var b strings.Builder
	b.WriteString("#EXTM3U\n")
	for _, sub := range subs {
		b.WriteString(subtitleMediaLine(sub))
		b.WriteString("\n")
	}
	fmt.Fprintf(&b, "#EXT-X-STREAM-INF:BANDWIDTH=%d,AVERAGE-BANDWIDTH=%d,VIDEO-RANGE=SDR,CODECS=\"%s\"", total, total, codecs)
	if plan.width > 0 && plan.height > 0 {
		fmt.Fprintf(&b, ",RESOLUTION=%dx%d", plan.width, plan.height)
	}
	if plan.frameRate > 0 {
		fmt.Fprintf(&b, ",FRAME-RATE=%s", formatFrameRate(plan.frameRate))
	}
	if len(subs) > 0 {
		b.WriteString(",SUBTITLES=\"subs\"")
	}
	b.WriteString("\nmain.m3u8\n")
	return b.String()
}

// hlsTargetDurationAllowance is the overshoot (in seconds) an
// encoded segment can run past its generated length: ffmpeg cuts
// on the forced video keyframe, and the audio tail — whole AAC
// frames re-encoded from whole input frames — can land past the
// nominal boundary. Measured: 6.021s at the desk and 6.027s live
// on the GoFin VM under a 6.000000 EXTINF. The allowance covers one
// output AAC frame at 44.1kHz (1024/44100 ≈ 0.023s) plus the
// input frame granularity feeding the cut, with margin.
const hlsTargetDurationAllowance = 0.05

// buildMainPlaylist renders the generated VOD media playlist for
// the given segment lengths, in DynamicHlsPlaylistGenerator's
// CreateMainPlaylist shape (ts segments, so version 3).
//
// TARGETDURATION follows Jellyfin's rule — the ceiling of the
// longest segment (CreateMainPlaylist: Ceiling(segments.Max()))
// — applied to the longest segment ffmpeg will actually
// produce, not just the generated length: the generated lengths
// are nominal (see segmentLengths), and a segment's true
// duration can exceed its nominal length by the audio tail
// (hlsTargetDurationAllowance), so the ceiling is taken over
// maxLen + allowance. For the standard 3s segments that yields
// 4, where the nominal-only ceiling yielded 3 — a value the
// real segments already exceeded (the overshoot was measured
// at 6.021–6.027s against the old 6s nominal, Phase 2v). The EXTINF values stay
// nominal: true per-segment durations depend on where audio
// frames land at each cut and are only knowable after encoding,
// and the up-front playlist (complete and stable from the first
// byte) is the Phase 2r design — the same position as
// Jellyfin's equal-length path, whose EXTINFs are likewise the
// computed lengths. (Jellyfin's keyframe-derived path carries
// measured lengths in the numbers themselves; GoFin has no
// keyframe extraction, so the overshoot is carried in
// TARGETDURATION instead.)
func buildMainPlaylist(lengths []float64) string {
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
	fmt.Fprintf(&b, "#EXT-X-TARGETDURATION:%d\n", int(math.Ceil(maxLen+hlsTargetDurationAllowance)))
	b.WriteString("#EXT-X-MEDIA-SEQUENCE:0\n")
	for i, l := range lengths {
		// The ", nodesc" title is CreateMainPlaylist's
		// literal suffix on every EXTINF line.
		fmt.Fprintf(&b, "#EXTINF:%.6f, nodesc\nhls/seg%d.ts\n", l, i)
	}
	b.WriteString("#EXT-X-ENDLIST\n")
	return b.String()
}

// cpuHLSArgs returns the ffmpeg arguments for a software
// (libx264) HLS transcode: the Phase 2e CPU encoder core plus
// Jellyfin's HLS tail and forced keyframes at segment
// boundaries (EncodingHelper.GetHlsVideoKeyFrameArguments:
// -force_key_frames for both encoders, -sc_threshold 0 only
// for libx264).
//
// The scratch playlist is deliberately NOT given
// -hls_playlist_type vod (Phase 2s): with a VOD playlist type,
// ffmpeg defers writing the playlist file until the encode
// finishes, so the completion ledger segmentListed polls is
// never written mid-run and every encode longer than
// hlsFirstSegmentTimeout fails its commit wait even though
// the segments are landing on disk. Untyped, ffmpeg rewrites
// the playlist as each segment closes — the ledger behaviour
// the waiter is built on. The playlist GoFin SERVES is its
// own generated VOD playlist (buildMainPlaylist); ffmpeg's
// scratch playlist is never served, so its type is invisible
// to clients.
//
// The HLS tail deliberately omits Jellyfin's -max_delay
// 5000000 (Phase 2t): Jellyfin's dynamic-HLS template carries
// it, but on this stack's ffmpeg (8.x) -max_delay in output
// position shifts the whole MPEG-TS timeline — measured at
// the desk, it alone moves seg0's first DTS from the muxer's
// standard 1.400000 to 10.000000 (live VA-API seg0 start_time
// 10.020378), so segments begin ~10s into a timeline the
// served playlist declares from zero, and AVFoundation
// refuses the stream. jellyfin-ffmpeg (7.x) does not shift
// for the same token; the faithful shape is Jellyfin's
// output — segments anchored at the ~1.4s muxer floor — not
// the literal token. -copyts was measured innocent of the
// offset on this build and stays, as in the reference.
//
// The audio carries -ac 2 (Phase 2v): the HLS channel gate,
// mirroring EncodingHelper.GetNumAudioChannelsParam's
// Apple-spec guard. Without a channel step, a surround source
// goes out with its channels and no layout — measured live on
// the GoFin VM, an EAC3 5.1(side) source produced seg0 probing as
// AAC, 6 channels, channel_layout=unknown, a shape Apple's
// HLS Authoring Specification (cited verbatim in Jellyfin's
// gate) does not accept and AVFoundation refuses. Jellyfin's
// gate resolves channels from the client's device profile —
// an iPhone asks for stereo — capped per-encoder and by
// TranscodingMaxAudioChannels, and downmixes "weird layouts"
// to stereo for HLS compatibility. GoFin's web client has no
// device-profile negotiation, so the HLS path takes the
// gate's endpoint directly: stereo AAC-LC with a proper
// stereo layout, on both encoder lists.
//
// The video carries the plan's quality block (Phase 2w):
// GetVideoQualityParam's assembly — encoder param, per-
// encoder rate control fed with the bitrate the master
// declares, and the forced profile/level the master's
// CODECS names — plus the plan's -b:a (GetAudioBitrateParam)
// beside the channel gate. Before 2w the encode ran at the
// encoder's default rate behaviour while the master
// declared the source's bitrate; declaration and production
// now agree by construction (see encodePlan).
//
// The video also carries the Phase 2x colour forcing
// (videoColourArgs): the encode declares BT.709 rather than
// inheriting an HDR-tagged source's BT.2020/PQ tags — SDR
// pixels under an HDR name tag, served under the master's
// VIDEO-RANGE=SDR, are what AVFoundation refused all along
// (see the colour note on videoColourArgs).
func cpuHLSArgs(input, segmentPattern, playlistPath string, plan encodePlan) []string {
	return cpuHLSArgsAt(input, segmentPattern, playlistPath, plan, 0, 0)
}

// cpuHLSArgsAt is cpuHLSArgs for an encode starting at
// segment startIdx (Phase 2cj): when startIdx > 0 the run
// carries an input-side -ss at the segment's start (before
// -i, so the demuxer seeks) and -start_number startIdx, so
// ffmpeg writes the run's segments under their playlist
// indices; -copyts in the tail keeps the output on the
// source timeline, so segment boundaries stay where the
// served playlist puts them. At startIdx 0 the argument
// list is exactly cpuHLSArgs'.
func cpuHLSArgsAt(input, segmentPattern, playlistPath string, plan encodePlan, startIdx int, seekSeconds float64) []string {
	args := []string{"-hide_banner", "-loglevel", "error"}
	if startIdx > 0 {
		args = append(args, "-ss", formatSeekSeconds(seekSeconds))
	}
	args = append(args,
		"-i", input,
		"-map", "0:v:0", "-map", "0:a:0?",
		"-c:v", "libx264", "-pix_fmt", "yuv420p",
	)
	args = append(args, videoQualityArgs(plan, false)...)
	args = append(args, videoColourArgs()...)
	if plan.tonemap {
		// Phase 2x: genuinely HDR pixels are converted
		// into the declared BT.709 SDR range (see
		// cpuTonemapFilter).
		args = append(args, "-vf", cpuTonemapFilter)
	}
	args = append(args,
		"-force_key_frames:0", "expr:gte(t,n_forced*"+strconv.Itoa(hlsSegmentLength)+")",
		"-sc_threshold:v:0", "0",
		"-c:a", "aac", "-ac", "2")
	args = append(args, audioBitrateArgs(plan)...)
	args = append(args,
		"-map_metadata", "-1", "-map_chapters", "-1",
		"-copyts", "-avoid_negative_ts", "disabled",
		"-max_muxing_queue_size", "1024",
		"-f", "hls",
		"-hls_time", strconv.Itoa(hlsSegmentLength), "-hls_segment_type", "mpegts",
		"-start_number", strconv.Itoa(startIdx),
		"-hls_segment_filename", segmentPattern,
		"-hls_list_size", "0",
		"-y", playlistPath,
	)
	return args
}

// formatSeekSeconds renders an input-seek offset for -ss:
// whole seconds without a fraction (segment starts are
// whole seconds by construction), fractions only when a
// computed start ever carries one.
func formatSeekSeconds(sec float64) string {
	return strconv.FormatFloat(sec, 'f', -1, 64)
}

// segmentStartSeconds returns the timeline start, in
// seconds, of segment idx under the given segment lengths:
// the sum of the lengths before it. Out-of-range indices
// clamp to the ends.
func segmentStartSeconds(lengths []float64, idx int) float64 {
	if idx < 0 {
		idx = 0
	}
	if idx > len(lengths) {
		idx = len(lengths)
	}
	total := 0.0
	for _, l := range lengths[:idx] {
		total += l
	}
	return total
}

// vaapiHLSArgs is cpuHLSArgs' VA-API twin: the Phase 2e VA-API
// encoder core (device init, hwaccel decode, scale_vaapi,
// h264_vaapi) plus the same HLS tail and forced keyframes —
// but no -sc_threshold, which is libx264-only in Jellyfin's
// GetHlsVideoKeyFrameArguments. The scratch playlist is
// untyped for the same Phase 2s reason as cpuHLSArgs, and the
// audio carries the same -ac 2 channel gate (Phase 2v — see
// cpuHLSArgs): the live fault was measured on this list's
// VA-API output. The video carries the plan's VA-API quality
// block (Phase 2w — see cpuHLSArgs and videoQualityArgs).
// The colour forcing rides in the video filter alone
// (vaapiVideoFilter: the scale filter's out_color_* stamps
// on the retag branch, tonemap_vaapi's p/t/m targets on
// the tonemap branch) — the codec-context colour options
// Phase 2x also carried here are gone (Phase 2y:
// h264_vaapi rejects the -color_* triple with -22 on this
// stack; see the colour note on videoColourArgs).
func vaapiHLSArgs(input, device, segmentPattern, playlistPath string, plan encodePlan) []string {
	return vaapiHLSArgsAt(input, device, segmentPattern, playlistPath, plan, 0, 0)
}

// vaapiHLSArgsAt is vaapiHLSArgs for an encode starting at
// segment startIdx (Phase 2cj — see cpuHLSArgsAt): the
// input-side -ss rides before -i, after the hardware
// device init, and -start_number names the first segment.
func vaapiHLSArgsAt(input, device, segmentPattern, playlistPath string, plan encodePlan, startIdx int, seekSeconds float64) []string {
	args := []string{
		"-hide_banner", "-loglevel", "error",
		"-init_hw_device", "vaapi=va:" + device + ",driver=iHD",
		"-filter_hw_device", "va",
		"-hwaccel", "vaapi", "-hwaccel_device", "va", "-hwaccel_output_format", "vaapi",
	}
	if startIdx > 0 {
		args = append(args, "-ss", formatSeekSeconds(seekSeconds))
	}
	args = append(args,
		"-i", input,
		"-map", "0:v:0", "-map", "0:a:0?",
		"-vf", vaapiVideoFilter(plan),
		"-c:v", "h264_vaapi",
	)
	args = append(args, videoQualityArgs(plan, true)...)
	args = append(args,
		"-force_key_frames:0", "expr:gte(t,n_forced*"+strconv.Itoa(hlsSegmentLength)+")",
		"-c:a", "aac", "-ac", "2")
	args = append(args, audioBitrateArgs(plan)...)
	args = append(args,
		"-map_metadata", "-1", "-map_chapters", "-1",
		"-copyts", "-avoid_negative_ts", "disabled",
		"-max_muxing_queue_size", "1024",
		"-f", "hls",
		"-hls_time", strconv.Itoa(hlsSegmentLength), "-hls_segment_type", "mpegts",
		"-start_number", strconv.Itoa(startIdx),
		"-hls_segment_filename", segmentPattern,
		"-hls_list_size", "0",
		"-y", playlistPath,
	)
	return args
}

// --- HLS sessions ---

type hlsSessionState int

const (
	hlsStarting hlsSessionState = iota
	hlsRunning
	hlsDone
	hlsFailed
)

// hlsSession is one item's HLS transcode: a directory of
// segments and the ffmpeg run producing them. State is guarded
// by the session's own mutex; the Server's map by Server.hlsMu.
type hlsSession struct {
	// id is the session's own Id, minted at creation
	// (Phase 2bi): sessions were keyed by item alone
	// until error reports needed a session to name.
	id       string
	itemID   string
	dir      string
	segCount int
	// attr is the creating request's error-report
	// attribution (Phase 2bi): the runner files a failed
	// encode's report under it, long after the request
	// itself is gone.
	attr encodeAttribution

	// segLengths is the item's segment layout (immutable
	// after creation): the seek offsets and the decision
	// window are computed from it.
	segLengths []float64

	mu         sync.Mutex
	state      hlsSessionState
	err        error
	lastAccess time.Time
	cmd        *exec.Cmd
	reaped     bool
	// encodeStart is the segment index the current (or
	// most recent) ffmpeg run started at (Phase 2cj).
	encodeStart int
	// completed is the set of segment indices proven
	// complete across ALL of this session's runs, harvested
	// from each run's ledger before the next run replaces
	// it: ffmpeg's scratch playlist only ever lists the
	// current run's segments, so without this set a restart
	// would orphan every segment the earlier runs finished.
	// It is the SERVABILITY record only — it never feeds
	// the encode head (see runHead): a segment an earlier
	// run finished far ahead says nothing about where the
	// current run is.
	completed map[int]bool
	// runHead is the current run's frontier: the highest
	// segment index the current run (the encode at
	// encodeStart) has itself produced. beginRun resets
	// it to encodeStart-1 when a run begins, and
	// harvestCompleted advances it — only from a ledger
	// that belongs to the current run (its earliest
	// listed segment is the run's start), and only
	// contiguously, one index at a time from the
	// frontier, matching the order ffmpeg produces
	// segments in. The wait/restart decision measures
	// its gap from this head and no other: the proof's
	// phantom head came from reading the max of the
	// cross-run completed set instead, which after a
	// backward restart left the decision waiting on a
	// segment an earlier run had finished far ahead
	// while the live encode ground away minutes behind
	// it (WO 045 round 2).
	runHead int
	// restartPending/restartTarget carry a segment
	// handler's restart request to the runner, which
	// performs it at a decision point (Phase 2cj).
	restartPending bool
	restartTarget  int
	// freshStart is true until the session's first encode
	// attempt prepares the scratch dir: that one
	// preparation resets the dir (a previous session's
	// leftovers are not this session's to keep); every
	// later preparation — fallback attempts and restarts
	// alike — keeps the finished segments.
	freshStart bool
	// stopped marks a Phase 2cc encode stop: the viewer
	// left and the encode was terminated on purpose. The
	// runner checks it at every decision point and files
	// no error report for the death it caused.
	stopped  bool
	finished chan struct{} // closed when the runner goroutine exits
}

func (sess *hlsSession) touch() {
	sess.mu.Lock()
	sess.lastAccess = time.Now()
	sess.mu.Unlock()
}

func (sess *hlsSession) getState() hlsSessionState {
	sess.mu.Lock()
	defer sess.mu.Unlock()
	return sess.state
}

func (sess *hlsSession) failure() error {
	sess.mu.Lock()
	defer sess.mu.Unlock()
	return sess.err
}

func (sess *hlsSession) setState(st hlsSessionState, err error) {
	sess.mu.Lock()
	sess.state = st
	if err != nil {
		sess.err = err
	}
	sess.mu.Unlock()
}

func (sess *hlsSession) isReaped() bool {
	sess.mu.Lock()
	defer sess.mu.Unlock()
	return sess.reaped
}

func (sess *hlsSession) isStopped() bool {
	sess.mu.Lock()
	defer sess.mu.Unlock()
	return sess.stopped
}

// transcodeRoot is the directory HLS session dirs live under:
// the explicit TranscodeDir when set, else a "transcode"
// directory beside the catalog snapshot (the data dir), else —
// for in-memory stores only — the OS temp dir. The shipped
// binary always resolves to the data dir (main sets the field
// from the -data flag, and the snapshot lives there too):
// HLS scratch is gigabytes of segments per session and must
// sit on disk, not on a tmpfs (Phase 2u — the GoFin VM's 1.9G /tmp
// tmpfs filled 100% under two full-length sessions).
func (s *Server) transcodeRoot() string {
	if s.TranscodeDir != "" {
		return s.TranscodeDir
	}
	if dir := s.Store.Dir(); dir != "" {
		return filepath.Join(dir, "transcode")
	}
	return filepath.Join(os.TempDir(), "gofin-transcode")
}

// SweepStaleTranscodeScratch removes leftover HLS session
// directories under the transcode root that no live session
// owns, and returns how many were removed. main calls it once
// at startup, before serving: a previous run's sessions died
// with its process, but their segment directories survive on
// disk — harmless on tmpfs (they mostly vanished with
// reboots), permanent accumulation now that the scratch is
// disk-backed (Phase 2u). The idle reaper only ever sees
// sessions in this process's map, so dead-process leftovers
// are this sweep's whole job. Only directories are session
// scratch (session dirs are named by item ID); anything else
// in the root is left alone, as is any live session's dir.
func (s *Server) SweepStaleTranscodeScratch() int {
	root := s.transcodeRoot()
	entries, err := os.ReadDir(root)
	if err != nil {
		return 0
	}
	s.hlsMu.Lock()
	live := make(map[string]bool, len(s.hlsSessions))
	for id := range s.hlsSessions {
		live[id] = true
	}
	s.hlsMu.Unlock()
	removed := 0
	for _, e := range entries {
		if !e.IsDir() || live[e.Name()] {
			continue
		}
		if err := os.RemoveAll(filepath.Join(root, e.Name())); err == nil {
			removed++
		}
	}
	if removed > 0 {
		log.Printf("gofin: swept %d stale HLS session directories from %s", removed, root)
	}
	return removed
}

// getHLSSession returns the live session for an item, if any.
func (s *Server) getHLSSession(itemID string) *hlsSession {
	s.hlsMu.Lock()
	defer s.hlsMu.Unlock()
	return s.hlsSessions[itemID]
}

// resolveFFmpeg mirrors serveTranscode's ffmpeg resolution:
// the configured path when set, else a PATH lookup. ok is false
// (with the user-facing message) when no ffmpeg can be found.
func (s *Server) resolveFFmpeg() (ffmpeg string, ok bool) {
	settings := s.settings()
	if settings.FFmpegPath != "" {
		return settings.FFmpegPath, true
	}
	p, err := exec.LookPath("ffmpeg")
	if err != nil {
		return "", false
	}
	return p, true
}

// ensureHLSSession returns the item's live HLS session, starting
// one when none is live. A failed session is returned as-is for
// segment requests (they report the failure); a playlist request
// (fresh=true) clears a failed session and starts over, per the
// lifecycle in the Phase 2r brief. The returned status/message
// are set when no session could be started at all.
//
// The request rides along for one purpose (Phase 2bi): a
// session created here carries its creator's error-report
// attribution — door, client, device — so the runner can
// file a failed encode's report under the name of the
// request that started it. An existing session keeps the
// attribution it was created with.
func (s *Server) ensureHLSSession(r *http.Request, it *model.Item, src model.MediaSource, lengths []float64, fresh bool) (*hlsSession, int, string) {
	if existing := s.getHLSSession(it.ID); existing != nil {
		if existing.getState() != hlsFailed {
			existing.touch()
			return existing, 0, ""
		}
		if !fresh {
			existing.touch()
			return existing, 0, ""
		}
		s.hlsMu.Lock()
		if s.hlsSessions[it.ID] == existing {
			delete(s.hlsSessions, it.ID)
		}
		s.hlsMu.Unlock()
	}
	ffmpeg, ok := s.resolveFFmpeg()
	if !ok {
		return nil, http.StatusNotImplemented, "Transcoding unavailable: ffmpeg not found on this system"
	}
	sess := &hlsSession{
		id:         newSessionID(),
		itemID:     it.ID,
		dir:        filepath.Join(s.transcodeRoot(), it.ID),
		segCount:   len(lengths),
		segLengths: lengths,
		state:      hlsStarting,
		lastAccess: time.Now(),
		finished:   make(chan struct{}),
		completed:  make(map[int]bool),
		runHead:    -1,
		freshStart: true,
	}
	sess.attr = attributionForRequest(r, it, sess.id)
	s.hlsMu.Lock()
	if s.hlsSessions == nil {
		s.hlsSessions = make(map[string]*hlsSession)
	}
	if live := s.hlsSessions[it.ID]; live != nil && live.getState() != hlsFailed {
		s.hlsMu.Unlock()
		live.touch()
		return live, 0, ""
	}
	s.hlsSessions[it.ID] = sess
	s.hlsMu.Unlock()
	s.startHLSReaper()
	s.startScratchSweeper()
	go s.runHLSSession(sess, src.Path, ffmpeg, hlsPlanForSource(src))
	return sess, 0, ""
}

// reviveDoneHLSSession replaces a DONE session whose dir
// has a hole at segment idx — a segment an earlier
// restarted run started past and no run ever produced
// (WO 045 round 2: the fourth case fired only for live
// sessions, so once the run finished, the hole was
// permanent — the wait loop timed out at 60 s on every
// retry, and the retries' touches kept the idle reaper
// from ever clearing the session). The replacement is a
// fresh session in the SAME directory, its completed set
// seeded from what the finished encode left on disk
// (seedCompletedFromDisk), wiping nothing, with its first
// run starting at idx: the commit wait targets seg{idx}
// (awaitFirstSegment's generalized target), and from
// there the session is an ordinary one — Phase 2cc stops
// it, the reapers reap it, restarts move it. A FAILED
// session never comes here: it keeps ensureHLSSession's
// behaviour (segment requests report the failure).
//
// If the map no longer holds the done session — a racing
// request already replaced it, or the reaper took it —
// the session found there (or a plain fresh one) is
// returned instead, and no second encode starts.
func (s *Server) reviveDoneHLSSession(r *http.Request, it *model.Item, src model.MediaSource, lengths []float64, idx int, done *hlsSession) (*hlsSession, int, string) {
	ffmpeg, ok := s.resolveFFmpeg()
	if !ok {
		return nil, http.StatusNotImplemented, "Transcoding unavailable: ffmpeg not found on this system"
	}
	dir := filepath.Join(s.transcodeRoot(), it.ID)
	sess := &hlsSession{
		id:          newSessionID(),
		itemID:      it.ID,
		dir:         dir,
		segCount:    len(lengths),
		segLengths:  lengths,
		state:       hlsStarting,
		lastAccess:  time.Now(),
		finished:    make(chan struct{}),
		completed:   seedCompletedFromDisk(dir),
		encodeStart: idx,
		runHead:     idx - 1,
		// freshStart stays false: the dir is the done
		// session's, and its finished segments are
		// this session's to keep — the first
		// prepareRunDir must harvest, never reset.
		freshStart: false,
	}
	sess.attr = attributionForRequest(r, it, sess.id)
	s.hlsMu.Lock()
	if s.hlsSessions == nil {
		s.hlsSessions = make(map[string]*hlsSession)
	}
	if cur := s.hlsSessions[it.ID]; cur != done {
		s.hlsMu.Unlock()
		if cur != nil {
			cur.touch()
			return cur, 0, ""
		}
		return s.ensureHLSSession(r, it, src, lengths, false)
	}
	s.hlsSessions[it.ID] = sess
	s.hlsMu.Unlock()
	s.startHLSReaper()
	s.startScratchSweeper()
	log.Printf("gofin: HLS session for %s finished with a hole at segment %d; starting a fresh encode there", it.ID, idx)
	go s.runHLSSessionAt(sess, src.Path, ffmpeg, hlsPlanForSource(src), idx)
	return sess, 0, ""
}

// runHLSSession is the session's ffmpeg runner and its
// restart loop (Phase 2cj): it runs one encode at a time
// for the session, starting at segment 0, and whenever a
// segment request lands too far from the encode head (see
// decideForSegment) it restarts the encode at the
// requested segment — Jellyfin's dynamic-HLS shape, where
// one job per playlist is likewise restarted at the
// requested index rather than left to encode up to it.
// A restart is not a stop: it files no error report and
// the Phase 2cc bookkeeping never sees it.
func (s *Server) runHLSSession(sess *hlsSession, input, ffmpeg string, plan encodePlan) {
	s.runHLSSessionAt(sess, input, ffmpeg, plan, 0)
}

// runHLSSessionAt is runHLSSession with the first run's
// starting segment given: reviveDoneHLSSession's fresh
// encode starts at the segment whose request found the
// previous session done with a hole (WO 045 round 2).
func (s *Server) runHLSSessionAt(sess *hlsSession, input, ffmpeg string, plan encodePlan, startIdx int) {
	defer close(sess.finished)
	// The Phase 2x HDR verdict rides with the transcode
	// decision (see hdrDecisionNote): a genuinely HDR
	// source is a log line, not a future hunt.
	if plan.hdrNote != "" {
		log.Printf("gofin: HDR decision for %s: %s", sess.itemID, plan.hdrNote)
	}
	for {
		if sess.isReaped() || sess.isStopped() {
			return
		}
		outcome := s.runHLSEncode(sess, input, ffmpeg, plan, startIdx)
		if !outcome.restart {
			return
		}
		startIdx = outcome.target
	}
}

// hlsEncodeOutcome is how one encode run ended, as the
// restart loop reads it: restart set means the run was
// abandoned on purpose for a far segment request and the
// session's next run starts at target; unset means the
// session reached a terminal state (done, failed, stopped
// or reaped) and the runner is finished.
type hlsEncodeOutcome struct {
	restart bool
	target  int
}

// runHLSEncode runs the encode attempts for one starting
// segment: VA-API first when configured and usable, CPU as
// the fallback — the same commit-or-fallback discipline as
// streamTranscode, with the offset carried through every
// attempt (Phase 2cj: a failed VA-API restart falls back
// to CPU at the same offset). An attempt commits only once
// its first segment — seg{startIdx}.ts, not seg0 — is
// produced and listed in ffmpeg's own playlist; otherwise
// the process is killed and the next attempt runs. No
// attempt after the session's first wipes the directory:
// preparation harvests the outgoing run's ledger into the
// session's completed set and deletes only the one partial
// segment, so segments finished by earlier runs (and by a
// failed attempt) survive.
func (s *Server) runHLSEncode(sess *hlsSession, input, ffmpeg string, plan encodePlan, startIdx int) hlsEncodeOutcome {
	sess.beginRun(startIdx)
	settings := s.settings()
	attempts := []bool{false} // CPU
	if settings.HardwareAcceleration == config.HWAccelVAAPI && s.vaapiUsable(ffmpeg, settings.VaapiDevice) {
		attempts = []bool{true, false} // VA-API, then CPU
	}
	var lastErr error
	// Phase 2bi: how the most recent attempt died, and
	// what its encoder said — the report the final
	// failure below files. Attempts superseded by a
	// healthy fallback never reach it.
	var failKind string
	var failTail *tailWriter
	for _, vaapi := range attempts {
		if sess.isReaped() || sess.isStopped() {
			return hlsEncodeOutcome{}
		}
		if err := sess.prepareRunDir(); err != nil {
			lastErr = err
			continue
		}
		segPattern := filepath.Join(sess.dir, "seg%d.ts")
		playlistPath := filepath.Join(sess.dir, "ffmpeg.m3u8")
		seek := segmentStartSeconds(sess.segLengths, startIdx)
		var args []string
		if vaapi {
			args = vaapiHLSArgsAt(input, settings.VaapiDevice, segPattern, playlistPath, plan, startIdx, seek)
		} else {
			args = cpuHLSArgsAt(input, segPattern, playlistPath, plan, startIdx, seek)
		}
		tail := &tailWriter{}
		cmd := exec.Command(ffmpeg, args...)
		cmd.Stderr = tail
		if err := cmd.Start(); err != nil {
			lastErr = err
			failKind = errKindStartFailed
			failTail = tail
			continue
		}
		sess.mu.Lock()
		sess.cmd = cmd
		sess.mu.Unlock()

		waitCh := make(chan error, 1)
		go func() { waitCh <- cmd.Wait() }()

		if sess.isStopped() {
			// Phase 2cc: the stop landed while this
			// attempt was starting — before cmd was
			// assigned, so the stop had no process to
			// kill. Kill it here instead.
			_ = cmd.Process.Kill()
			<-waitCh
			sess.mu.Lock()
			sess.cmd = nil
			sess.mu.Unlock()
			return hlsEncodeOutcome{}
		}

		committed, exited, waitErr, restart, hasRestart := awaitFirstSegment(sess, cmd, waitCh, startIdx)
		if hasRestart {
			// Phase 2cj: a far segment request landed
			// while this attempt was starting. Abandon
			// the attempt — and the attempts loop for
			// this offset — and restart at the
			// requested segment. Not a failure: no
			// report, no fallback at the old offset.
			if !exited {
				_ = cmd.Process.Kill()
				<-waitCh
			}
			sess.mu.Lock()
			sess.cmd = nil
			sess.mu.Unlock()
			// The abandoned attempt's partial goes
			// here, while encodeStart still names
			// this attempt's start: the next run's
			// prepareRunDir scans from the NEW
			// start and would never reach back for
			// it (WO 045 round 2 — beginRun now
			// records the new start up front).
			sess.deletePartialSegment()
			if sess.isReaped() || sess.isStopped() {
				return hlsEncodeOutcome{}
			}
			return hlsEncodeOutcome{restart: true, target: restart}
		}
		if !committed {
			if sess.isStopped() {
				// Phase 2cc: the stop's kill is what
				// ended this attempt — not a failure,
				// and no fallback attempt follows a
				// departed viewer.
				if !exited {
					_ = cmd.Process.Kill()
					<-waitCh
				}
				sess.mu.Lock()
				sess.cmd = nil
				sess.mu.Unlock()
				return hlsEncodeOutcome{}
			}
			if !exited {
				_ = cmd.Process.Kill()
				<-waitCh
			}
			if waitErr != nil {
				lastErr = waitErr
				failKind = errKindExitedEarly
			} else {
				lastErr = fmt.Errorf("ffmpeg produced no HLS segment within %s", hlsFirstSegmentTimeout)
				failKind = errKindHLSNoSegment
			}
			failTail = tail
			sess.mu.Lock()
			sess.cmd = nil
			sess.mu.Unlock()
			continue
		}
		// Committed: the run's first segment exists and
		// is listed.
		if exited {
			sess.mu.Lock()
			sess.cmd = nil
			sess.mu.Unlock()
			if sess.isStopped() {
				// Phase 2cc: killed on departure after
				// committing — the stop owns the
				// session's terminal state and files
				// nothing.
				return hlsEncodeOutcome{}
			}
			sess.harvestCompleted()
			if target, ok := sess.takeRestart(); ok && !sess.isCompleted(target) {
				// The run ended before a pending
				// far request's segment existed
				// (a seek back to a region this
				// run never covered): the restart
				// supersedes the death — no report.
				// Its partial goes here, while
				// encodeStart still names this
				// run's start (see the commit-wait
				// restart in runHLSEncode).
				sess.deletePartialSegment()
				return hlsEncodeOutcome{restart: true, target: target}
			}
			if waitErr != nil {
				// The encoder produced its first
				// segment and died anyway — a
				// mid-stream death, filed like one
				// (Phase 2bi). A reaper kill is the
				// one death that files nothing.
				if !sess.isReaped() {
					s.fileErrorReport(sess.attr, errKindDiedMidStream, tail.String())
				}
				sess.setState(hlsFailed, waitErr)
			} else {
				sess.setState(hlsDone, nil)
			}
			// Phase 2bw: a terminal session makes its
			// scratch eligible for the reaper.
			s.reapItemScratch(sess.itemID, time.Now())
			return hlsEncodeOutcome{}
		}
		if !sess.isStopped() {
			sess.setState(hlsRunning, nil)
		}
		return s.waitHLSEncodeEnd(sess, cmd, waitCh, tail)
	}
	if sess.isReaped() || sess.isStopped() {
		return hlsEncodeOutcome{}
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("ffmpeg produced no HLS output")
	}
	log.Printf("gofin: HLS session for %s failed: %v", sess.itemID, lastErr)
	if failKind != "" {
		out := ""
		if failTail != nil {
			out = failTail.String()
		}
		s.fileErrorReport(sess.attr, failKind, out)
	}
	sess.setState(hlsFailed, lastErr)
	// Phase 2bw: a terminal session makes its scratch
	// eligible for the reaper.
	s.reapItemScratch(sess.itemID, time.Now())
	return hlsEncodeOutcome{}
}

// waitHLSEncodeEnd owns a committed, still-running encode:
// it returns when the process exits (the session's
// terminal handling) or when a restart request lands
// (Phase 2cj). The restart sequence is the careful one:
// harvest the run's ledger into the completed set FIRST
// (the next run's ffmpeg overwrites the scratch playlist),
// then kill, drain, and delete only the one partial
// segment the killed run was mid-write — the first segment
// from the run's start that the completed set does not
// vouch for. Every finished segment file is kept.
func (s *Server) waitHLSEncodeEnd(sess *hlsSession, cmd *exec.Cmd, waitCh chan error, tail *tailWriter) hlsEncodeOutcome {
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case err := <-waitCh:
			sess.mu.Lock()
			sess.cmd = nil
			sess.mu.Unlock()
			if sess.isReaped() || sess.isStopped() {
				return hlsEncodeOutcome{}
			}
			sess.harvestCompleted()
			if target, ok := sess.takeRestart(); ok && !sess.isCompleted(target) {
				// The encode ended (cleanly at the
				// file's end, or dead) before a
				// pending far request's segment
				// existed: restart supersedes.
				// Its partial goes here, while
				// encodeStart still names this
				// run's start (see the commit-wait
				// restart in runHLSEncode).
				sess.deletePartialSegment()
				return hlsEncodeOutcome{restart: true, target: target}
			}
			if err != nil {
				s.fileErrorReport(sess.attr, errKindDiedMidStream, tail.String())
				sess.setState(hlsFailed, err)
			} else {
				sess.setState(hlsDone, nil)
			}
			// Phase 2bw: a terminal session makes its
			// scratch eligible for the reaper.
			s.reapItemScratch(sess.itemID, time.Now())
			return hlsEncodeOutcome{}
		case <-ticker.C:
			target, ok := sess.takeRestart()
			if !ok {
				continue
			}
			if sess.isReaped() || sess.isStopped() {
				return hlsEncodeOutcome{}
			}
			sess.harvestCompleted()
			if sess.isCompleted(target) || target == sess.currentEncodeStart() {
				// Already on disk, or the segment
				// this run is already producing:
				// waiting is the right answer.
				continue
			}
			_ = cmd.Process.Kill()
			<-waitCh
			sess.mu.Lock()
			sess.cmd = nil
			sess.mu.Unlock()
			sess.deletePartialSegment()
			log.Printf("gofin: HLS encode for %s restarting at segment %d (far segment request)", sess.itemID, target)
			return hlsEncodeOutcome{restart: true, target: target}
		}
	}
}

// awaitFirstSegment polls ffmpeg's own playlist for the
// attempt's first segment — seg{target}.ts, which is seg0
// for a fresh session and the restart target for a
// restarted one (Phase 2cj) — until it is listed, the
// process exits, the commit timeout elapses, or a restart
// request for a different segment lands. It reports
// whether the attempt committed, whether the process has
// exited (consuming waitCh in that case), the process's
// exit error when it exited, and a pending restart target
// when one superseded the attempt.
func awaitFirstSegment(sess *hlsSession, cmd *exec.Cmd, waitCh chan error, target int) (committed, exited bool, waitErr error, restart int, hasRestart bool) {
	deadline := time.Now().Add(hlsFirstSegmentTimeout)
	for {
		if segmentListed(sess.dir, target) {
			sess.harvestCompleted()
			// The process may have already exited (a short
			// file encodes faster than one poll interval).
			select {
			case waitErr = <-waitCh:
				return true, true, waitErr, 0, false
			default:
			}
			return true, false, nil, 0, false
		}
		if rt, ok := sess.takeRestart(); ok && rt != target {
			// A request for this very segment is not a
			// restart (rt == target, consumed above):
			// this attempt is already producing it.
			return false, false, nil, rt, true
		}
		select {
		case waitErr = <-waitCh:
			// One last look: the final flush may have
			// listed the segment just before exit.
			return segmentListed(sess.dir, target), true, waitErr, 0, false
		default:
		}
		if time.Now().After(deadline) {
			return false, false, nil, 0, false
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func resetSessionDir(dir string) error {
	if err := os.RemoveAll(dir); err != nil {
		return err
	}
	return os.MkdirAll(dir, 0o755)
}

// segmentListed reports whether ffmpeg's own playlist in dir
// lists seg{idx}.ts — ffmpeg's playlist is the completion
// ledger: a segment appears there only once it is fully
// written. (The scratch playlist is never served; GoFin's own
// generated playlist is.) The ledger only fills mid-run
// because the scratch playlist is untyped — see the Phase 2s
// note on cpuHLSArgs: a VOD-typed scratch playlist is not
// written until the encode ends, which is what starved this
// check on the GoFin VM.
func segmentListed(dir string, idx int) bool {
	data, err := os.ReadFile(filepath.Join(dir, "ffmpeg.m3u8"))
	if err != nil {
		return false
	}
	return strings.Contains(string(data), segName(idx))
}

// segmentComplete reports whether seg{idx}.ts in dir is fully
// written and safe to serve: it exists, and some ledger
// vouches for it — the current run's ledger (segmentListed),
// the session's completed set (Phase 2cj: every run's ledger,
// harvested before each replacement, so segments finished by
// earlier runs stay servable after a restart swaps the
// ledger), or the session state itself (a done session's
// whole dir; a nil session's pre-written dir).
func segmentComplete(sess *hlsSession, dir string, idx int) bool {
	if _, err := os.Stat(filepath.Join(dir, segName(idx))); err != nil {
		return false
	}
	if sess != nil {
		sess.harvestCompleted()
		if sess.isCompleted(idx) {
			return true
		}
	}
	if segmentListed(dir, idx) {
		return true
	}
	if sess == nil {
		return true
	}
	if sess.getState() == hlsDone {
		return true
	}
	// Starting/running and not yet vouched for, or failed
	// with no ledger vouching: a bare file is not proof of
	// completeness.
	return false
}

func segName(idx int) string { return fmt.Sprintf("seg%d.ts", idx) }

// hlsLedgerSegRe matches segment names in ffmpeg's scratch
// playlist (the completion ledger).
var hlsLedgerSegRe = regexp.MustCompile(`seg([0-9]+)\.ts`)

// listedSegments parses every segment index ffmpeg's ledger
// in dir currently lists.
func listedSegments(dir string) []int {
	data, err := os.ReadFile(filepath.Join(dir, "ffmpeg.m3u8"))
	if err != nil {
		return nil
	}
	var out []int
	for _, m := range hlsLedgerSegRe.FindAllStringSubmatch(string(data), -1) {
		if idx, err := strconv.Atoi(m[1]); err == nil {
			out = append(out, idx)
		}
	}
	return out
}

// harvestCompleted merges the current run's ledger into the
// session's completed set. It must run before a run is
// killed or replaced: the next run's ffmpeg overwrites the
// scratch playlist, and the set is the only record that the
// earlier run ever finished those segments (Phase 2cj).
//
// It also advances the current run's frontier (runHead) —
// under two guards that keep the head THIS run's own
// (WO 045 round 2). Belonging: the ledger is the current
// run's only when its earliest listed segment is the run's
// start (a run's ledger lists from its -start_number up);
// a stale ledger left by an earlier run at a different
// start must not move this run's head. Contiguity: the
// frontier advances one index at a time from where it
// stands, in the order ffmpeg produces segments — a far
// segment an earlier run finished, listed in a ledger this
// run inherited, is skipped, never leapt to.
func (sess *hlsSession) harvestCompleted() {
	listed := listedSegments(sess.dir)
	if len(listed) == 0 {
		return
	}
	sort.Ints(listed)
	sess.mu.Lock()
	if sess.completed == nil {
		sess.completed = make(map[int]bool)
	}
	for _, idx := range listed {
		sess.completed[idx] = true
	}
	if listed[0] == sess.encodeStart {
		for _, idx := range listed {
			if idx == sess.runHead+1 {
				sess.runHead = idx
			}
		}
	}
	sess.mu.Unlock()
}

// seedCompletedFromDisk builds a completed set from what
// a finished session left in its directory: the last run's
// ledger, plus every segment file present. A present file
// is trustworthy here for the reason segmentComplete's
// done-session rule states — the encode that owned this
// dir ran to completion, and the restart discipline
// deleted each killed run's one partial before the next
// run started, so what remains on disk is finished
// segments. reviveDoneHLSSession seeds a fresh session
// with this so the kept segments stay servable under the
// new session's name (WO 045 round 2).
func seedCompletedFromDisk(dir string) map[int]bool {
	completed := make(map[int]bool)
	for _, idx := range listedSegments(dir) {
		completed[idx] = true
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return completed
	}
	for _, e := range entries {
		idx, ok := parseSegmentName(e.Name())
		if !ok {
			continue
		}
		if info, err := e.Info(); err == nil && !info.IsDir() && info.Size() > 0 {
			completed[idx] = true
		}
	}
	return completed
}

// isCompleted reports whether the session's completed set
// vouches for segment idx (any run of this session).
func (sess *hlsSession) isCompleted(idx int) bool {
	sess.mu.Lock()
	defer sess.mu.Unlock()
	return sess.completed[idx]
}

// setEncodeStart records the segment index a run starts at.
func (sess *hlsSession) setEncodeStart(idx int) {
	sess.mu.Lock()
	sess.encodeStart = idx
	sess.mu.Unlock()
}

// currentEncodeStart returns the segment index the current
// (or most recent) run started at.
func (sess *hlsSession) currentEncodeStart() int {
	sess.mu.Lock()
	defer sess.mu.Unlock()
	return sess.encodeStart
}

// beginRun records a run's start on the session: the
// encode start, and the frontier reset to just before it
// (the new run has produced nothing yet). runHLSEncode
// calls it once per run, before the attempts loop — the
// attempts of one run (VA-API, then the CPU fallback at
// the same offset) share the one frontier.
func (sess *hlsSession) beginRun(startIdx int) {
	sess.mu.Lock()
	sess.encodeStart = startIdx
	sess.runHead = startIdx - 1
	sess.mu.Unlock()
}

// headIndexLocked returns the encode head: the current
// run's frontier — the highest segment index the current
// run itself has produced (see the runHead field), or
// encodeStart-1 when it has produced none yet. The
// completed set is never consulted here: it spans every
// run the session has had, and its max is a phantom head
// after a backward restart (WO 045 round 2). The caller
// holds sess.mu.
func (sess *hlsSession) headIndexLocked() int {
	if sess.runHead < sess.encodeStart-1 {
		return sess.encodeStart - 1
	}
	return sess.runHead
}

// prepareRunDir readies the scratch dir for one encode
// attempt. The session's FIRST attempt resets the dir (a
// previous, dead session's leftovers are not this session's
// to keep). Every later preparation — the VA-API→CPU
// fallback and every restart — keeps finished segments: it
// harvests the outgoing run's ledger into the completed
// set and deletes only the one partial segment (see
// deletePartialSegment). Nothing else is removed.
func (sess *hlsSession) prepareRunDir() error {
	sess.mu.Lock()
	fresh := sess.freshStart
	sess.freshStart = false
	sess.mu.Unlock()
	if fresh {
		return resetSessionDir(sess.dir)
	}
	if err := os.MkdirAll(sess.dir, 0o755); err != nil {
		return err
	}
	sess.harvestCompleted()
	sess.deletePartialSegment()
	return nil
}

// deletePartialSegment removes the one segment a killed
// run may have been mid-write on: the first segment from
// the run's start that the completed set does not vouch
// for. Segments the set vouches for are finished and kept;
// segments past the partial are the killed run's future
// and do not exist yet (ffmpeg writes in order).
func (sess *hlsSession) deletePartialSegment() {
	sess.mu.Lock()
	start := sess.encodeStart
	done := make(map[int]bool, len(sess.completed))
	for idx := range sess.completed {
		done[idx] = true
	}
	count := sess.segCount
	sess.mu.Unlock()
	for idx := start; idx < count; idx++ {
		if !done[idx] {
			_ = os.Remove(filepath.Join(sess.dir, segName(idx)))
			return
		}
	}
}

// requestRestart asks the session's runner to restart the
// encode at segment idx (Phase 2cj). It only records the
// request; the runner performs it at a decision point, so
// the harvest-then-delete-partial sequence always runs
// before the kill. Sessions are one-per-item, shared by
// every viewer of the item (Phase 2r): a restart moves the
// shared encode head, so a second viewer's upcoming
// segments will be produced from the new position and their
// playback position may jump — the accepted Jellyfin shape,
// whose dynamic HLS likewise runs one job per playlist.
func (sess *hlsSession) requestRestart(idx int) bool {
	sess.mu.Lock()
	defer sess.mu.Unlock()
	if sess.stopped || sess.reaped {
		return false
	}
	if sess.state != hlsStarting && sess.state != hlsRunning {
		return false
	}
	sess.restartTarget = idx
	sess.restartPending = true
	return true
}

// takeRestart consumes a pending restart request, if any.
// A stopped or reaped session's request is discarded with
// it: a Phase 2cc stop always wins over a restart.
func (sess *hlsSession) takeRestart() (int, bool) {
	sess.mu.Lock()
	defer sess.mu.Unlock()
	if !sess.restartPending {
		return 0, false
	}
	sess.restartPending = false
	if sess.stopped || sess.reaped {
		return 0, false
	}
	return sess.restartTarget, true
}

// segmentAction is the three-way decision a segment
// request resolves to (Phase 2cj).
type segmentAction int

const (
	segmentServe segmentAction = iota
	segmentWait
	segmentRestart
)

// decideForSegment resolves the three-way segment decision
// for a request that found segment idx not yet servable:
//
//   - serve: the segment is complete on disk (the caller
//     re-checks via segmentComplete; this is the fast path
//     the handler already took — decide is only consulted
//     after it, and answers serve if the segment landed in
//     the meantime).
//   - restart, behind: idx is behind the current run's
//     encode-start. The encode only moves forward, so it
//     can NEVER produce this segment; waiting could never
//     resolve. This is the fourth case stated plainly: a
//     behind-start request that is not complete on disk
//     restarts the encode at idx, always — never a wait.
//     The same holds behind the head generally: any index
//     below the encode-start is behind the head by
//     construction, and indices between start and head are
//     complete (the run passed them) or are the one partial
//     the head is writing, which is a wait.
//   - restart, far ahead: idx's start on the timeline is
//     at least hlsRestartGapSeconds (24 s, Jellyfin's gap)
//     ahead of the encode head — the encode would take at
//     least that much runtime to reach it, so it restarts
//     at idx instead of making the request wait the whole
//     distance out.
//   - wait: idx is within the gap of the head; the running
//     encode reaches it shortly.
//
// A session that is not starting/running (done, failed)
// never restarts from here: its terminal handling in the
// wait loop answers. The one exception is handled before
// the decision is consulted: the segment handler revives
// a done session whose requested segment is missing
// (reviveDoneHLSSession), so by the time a live decision
// happens the session is starting/running again.
func (sess *hlsSession) decideForSegment(idx int) segmentAction {
	if segmentComplete(sess, sess.dir, idx) {
		return segmentServe
	}
	st := sess.getState()
	if st != hlsStarting && st != hlsRunning {
		return segmentWait
	}
	sess.harvestCompleted()
	sess.mu.Lock()
	start := sess.encodeStart
	head := sess.headIndexLocked()
	lengths := sess.segLengths
	sess.mu.Unlock()
	if idx < start {
		return segmentRestart
	}
	gap := segmentStartSeconds(lengths, idx) - segmentStartSeconds(lengths, head+1)
	if gap >= hlsRestartGapSeconds {
		return segmentRestart
	}
	return segmentWait
}

// errEncodeStopped is the terminal error a session carries
// when Phase 2cc stopped its encode: the viewer left. It is
// a state marker, not a failure — the runner files no error
// report for a stop.
var errEncodeStopped = errors.New("HLS encode stopped: the viewer left")

// stopHLSSession terminates the session's ffmpeg run when
// one is live (starting or running). The session is marked
// stopped — the runner sees the mark at every decision
// point and files no error report for the death — evicted
// from the map, so a later play starts a fresh encode
// rather than joining the dying one, and the process is
// killed (SIGKILL via Process.Kill, the same delivery the
// idle reaper uses; ffmpeg is a single process). When the
// stop lands before the runner has assigned cmd, the
// runner's own stopped check delivers the kill instead.
// The scratch dir is left in place: the Phase 2bw reaper
// owns it under its existing gates, and the terminal state
// set here is what makes the dir eligible once its files
// age past the grace window. Reports whether it acted.
func (s *Server) stopHLSSession(sess *hlsSession) bool {
	sess.mu.Lock()
	if sess.stopped || (sess.state != hlsStarting && sess.state != hlsRunning) {
		sess.mu.Unlock()
		return false
	}
	sess.stopped = true
	cmd := sess.cmd
	sess.mu.Unlock()
	s.hlsMu.Lock()
	if s.hlsSessions[sess.itemID] == sess {
		delete(s.hlsSessions, sess.itemID)
	}
	s.hlsMu.Unlock()
	sess.setState(hlsFailed, errEncodeStopped)
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
	log.Printf("gofin: stopped HLS encode for %s (viewer left)", sess.itemID)
	return true
}

// stopAbandonedHLSEncodes is Phase 2cc's backstop, run on
// the HLS reaper's minute tick beside the idle reaper: an
// item's encode dies when nobody is watching it any more.
// The liveness word is the playback registries'
// (itemPlaybackActive): a client-reported session inside
// the Phase 2bd ghost window (reportedStale, five minutes)
// keeps the encode alive — a paused viewer reports its
// pause and is not a departed viewer — and so does a
// stream session inside its own window. The HLS session
// must also be untouched past the stream window, which
// closes the startup gap (a playlist request starts the
// encode just before it registers its stream session).
// When every window has passed with no activity, the
// viewer is gone whether or not their Stopped report ever
// arrived, and the encode stops instead of running to the
// end of the file.
func (s *Server) stopAbandonedHLSEncodes(now time.Time) {
	s.hlsMu.Lock()
	sessions := make([]*hlsSession, 0, len(s.hlsSessions))
	for _, sess := range s.hlsSessions {
		sessions = append(sessions, sess)
	}
	s.hlsMu.Unlock()
	for _, sess := range sessions {
		st := sess.getState()
		if st != hlsStarting && st != hlsRunning {
			continue
		}
		sess.mu.Lock()
		untouched := now.Sub(sess.lastAccess) > playSessionStale
		sess.mu.Unlock()
		if !untouched {
			continue
		}
		if s.itemPlaybackActive(sess.itemID, now) {
			continue
		}
		s.stopHLSSession(sess)
	}
}

// startHLSReaper lazily starts the session reaper: a per-Server
// goroutine ticking every minute, removing sessions idle for
// longer than hlsIdleTimeout (killing ffmpeg if still running).
func (s *Server) startHLSReaper() {
	s.hlsReaperOnce.Do(func() {
		go func() {
			ticker := time.NewTicker(time.Minute)
			defer ticker.Stop()
			for range ticker.C {
				s.stopAbandonedHLSEncodes(time.Now())
				s.reapHLSSessions()
			}
		}()
	})
}

func (s *Server) reapHLSSessions() {
	now := time.Now()
	type staleSession struct {
		sess      *hlsSession
		tombstone string // "" when the rename failed: fall back to removing the dir itself
	}
	var stale []staleSession
	s.hlsMu.Lock()
	for id, sess := range s.hlsSessions {
		sess.mu.Lock()
		idle := now.Sub(sess.lastAccess) > hlsIdleTimeout
		sess.mu.Unlock()
		if idle {
			delete(s.hlsSessions, id)
			// Phase 2bw: the dir is renamed to a
			// tombstone in the same critical section
			// as the eviction, so a session created
			// after this moment builds a fresh dir at
			// the original path and never has the
			// renamed one pulled from under it.
			tombstone := sess.dir + scratchTombstoneMark + strconv.FormatInt(now.UnixNano(), 10)
			if err := os.Rename(sess.dir, tombstone); err != nil {
				tombstone = ""
			}
			stale = append(stale, staleSession{sess: sess, tombstone: tombstone})
		}
	}
	s.hlsMu.Unlock()
	for _, st := range stale {
		sess := st.sess
		sess.mu.Lock()
		sess.reaped = true
		cmd := sess.cmd
		sess.mu.Unlock()
		if cmd != nil && cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		if st.tombstone != "" {
			s.removeTombstone(sess.itemID, st.tombstone)
		} else {
			_ = os.RemoveAll(sess.dir)
		}
	}
}

// --- Handlers ---

// hlsPreamble resolves the playlist requests' shared gates:
// the item and its file source (404), transcoding enabled
// (501, like the progressive path), and a known runtime (501 —
// the playlist cannot be computed without one).
func (s *Server) hlsPreamble(w http.ResponseWriter, r *http.Request) (*model.Item, model.MediaSource, []float64, bool) {
	it, ok := s.Store.Get(r.PathValue("itemId"))
	if !ok || len(it.MediaSources) == 0 {
		http.Error(w, "Item not found or has no media source", http.StatusNotFound)
		return nil, model.MediaSource{}, nil, false
	}
	src := it.MediaSources[0]
	if src.Protocol != "File" {
		http.Error(w, "Only file sources are supported in Phase 1", http.StatusBadRequest)
		return nil, model.MediaSource{}, nil, false
	}
	if !s.settings().TranscodingEnabled {
		http.Error(w, "Transcoding is disabled in Settings", http.StatusNotImplemented)
		return nil, model.MediaSource{}, nil, false
	}
	ticks := itemRuntimeTicks(it)
	if ticks <= 0 {
		http.Error(w, "HLS unavailable: the item's runtime is unknown, so the playlist cannot be computed", http.StatusNotImplemented)
		return nil, model.MediaSource{}, nil, false
	}
	return it, src, segmentLengths(ticks), true
}

// handleHLSMaster serves GET /Videos/{itemId}/master.m3u8 and
// starts the item's HLS session if none is live.
func (s *Server) handleHLSMaster(w http.ResponseWriter, r *http.Request) {
	it, src, lengths, ok := s.hlsPreamble(w, r)
	if !ok {
		return
	}
	if _, status, msg := s.ensureHLSSession(r, it, src, lengths, true); status != 0 {
		http.Error(w, msg, status)
		return
	}
	// The board's word (Phase 2ag): the playlist request is
	// the playback session's registration.
	s.notePlayback(r, it, "Transcode", transForPlan(hlsPlanForSource(src)), -1)
	w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
	_, _ = w.Write([]byte(buildMasterPlaylist(hlsPlanForSource(src), src)))
}

// handleHLSMain serves GET /Videos/{itemId}/main.m3u8: the
// generated VOD media playlist, complete from the first byte,
// and starts the item's HLS session if none is live.
func (s *Server) handleHLSMain(w http.ResponseWriter, r *http.Request) {
	it, src, lengths, ok := s.hlsPreamble(w, r)
	if !ok {
		return
	}
	if _, status, msg := s.ensureHLSSession(r, it, src, lengths, true); status != 0 {
		http.Error(w, msg, status)
		return
	}
	s.notePlayback(r, it, "Transcode", transForPlan(hlsPlanForSource(src)), -1)
	w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
	_, _ = w.Write([]byte(buildMainPlaylist(lengths)))
}

var hlsSegmentRe = regexp.MustCompile(`^seg([0-9]+)\.ts$`)

// parseSegmentName validates a segment path value strictly:
// exactly seg<digits>.ts in canonical form (no leading zeros,
// no traversal, no other extension).
func parseSegmentName(name string) (int, bool) {
	m := hlsSegmentRe.FindStringSubmatch(name)
	if m == nil {
		return 0, false
	}
	idx, err := strconv.Atoi(m[1])
	if err != nil || strconv.Itoa(idx) != m[1] {
		return 0, false
	}
	return idx, true
}

// handleHLSSegment serves GET /Videos/{itemId}/hls/{segment}
// from the item's session directory via http.ServeContent, so
// Range works (206 + Content-Range) — the property WebKit's
// loader needs and the progressive transcode cannot give it.
// A segment that is still being encoded is waited for; a
// segment request can be a session's first touch.
func (s *Server) handleHLSSegment(w http.ResponseWriter, r *http.Request) {
	idx, ok := parseSegmentName(r.PathValue("segment"))
	if !ok {
		http.NotFound(w, r)
		return
	}
	it, ok := s.Store.Get(r.PathValue("itemId"))
	if !ok || len(it.MediaSources) == 0 {
		http.Error(w, "Item not found or has no media source", http.StatusNotFound)
		return
	}
	src := it.MediaSources[0]
	if src.Protocol != "File" {
		http.Error(w, "Only file sources are supported in Phase 1", http.StatusBadRequest)
		return
	}
	if !s.settings().TranscodingEnabled {
		http.Error(w, "Transcoding is disabled in Settings", http.StatusNotImplemented)
		return
	}
	ticks := itemRuntimeTicks(it)
	if ticks <= 0 {
		http.Error(w, "HLS unavailable: the item's runtime is unknown, so the playlist cannot be computed", http.StatusNotImplemented)
		return
	}
	lengths := segmentLengths(ticks)
	if idx >= len(lengths) {
		http.NotFound(w, r)
		return
	}
	dir := filepath.Join(s.transcodeRoot(), it.ID)

	// The board's word (Phase 2ag): a served segment is
	// stream activity, and the newest segment's start on
	// the timeline is the position estimate.
	serve := func() {
		s.notePlayback(r, it, "Transcode", transForPlan(hlsPlanForSource(src)), int64(idx)*hlsSegmentTicks)
		s.serveHLSSegmentFile(w, r, dir, idx)
	}

	sess := s.getHLSSession(it.ID)
	if sess != nil {
		sess.touch()
	}
	if segmentComplete(sess, dir, idx) {
		serve()
		return
	}
	sess, status, msg := s.ensureHLSSession(r, it, src, lengths, false)
	if status != 0 {
		http.Error(w, msg, status)
		return
	}
	// Phase 2cj round 2 (WO 045): a DONE session with a
	// hole at this segment — one its restarted runs
	// started past and never produced — is revived
	// before the decision: a fresh encode starts at
	// this segment in the same dir, seeded with the
	// finished session's segments. Without this the
	// request could only wait forever: the fourth
	// case fires only for live sessions, and a done
	// session never produces anything again. A segment
	// that IS complete never reaches here (the fast
	// path above served it — no spurious encode), and a
	// failed session is untouched: it is not done, so
	// it keeps its behaviour and the wait loop below
	// reports its failure.
	if sess.getState() == hlsDone && !segmentComplete(sess, dir, idx) {
		sess, status, msg = s.reviveDoneHLSSession(r, it, src, lengths, idx, sess)
		if status != 0 {
			http.Error(w, msg, status)
			return
		}
	}
	// Phase 2cj: the three-way decision. A segment the
	// encode head cannot reach in reasonable time — far
	// ahead of it, or behind the run's start (which the
	// forward-only encode can never produce) — restarts
	// the encode at the requested segment instead of
	// parking the request on a hopeless wait. This is
	// also how a cold resume lands: no new plumbing —
	// the player's first far segment request is what
	// moves the encode.
	if sess.decideForSegment(idx) == segmentRestart {
		sess.requestRestart(idx)
	}
	// Phase 2cl (WO 049): the wait has no fixed deadline.
	// It is bounded by the session's life — Jellyfin's
	// shape (DynamicHlsController's GetSegmentResult
	// polls at 100 ms while the job lives, with no
	// timeout in the loop). A failed session answers
	// 500 on the next pass; a session that finishes
	// with this segment still missing is revived in
	// the loop; a departed client ends the wait via
	// its context. The old 60 s cap could only ever
	// fire on a LIVE encode — a dead one already trips
	// the failed check on the same pass — and a live
	// encode slower than realtime (the CPU fallback on
	// 4K HDR runs at a fraction of realtime) covering
	// the decision's 24 s wait window takes longer
	// than 60 s of wall time to arrive, so the cap
	// converted healthy waits into 504s.
	for {
		if segmentComplete(sess, dir, idx) {
			serve()
			return
		}
		if sess.getState() == hlsFailed {
			err := sess.failure()
			http.Error(w, fmt.Sprintf("HLS transcode failed: %v", err), http.StatusInternalServerError)
			return
		}
		if sess.getState() == hlsDone {
			// The encode finished while this request
			// waited and never produced the segment:
			// a hole the finished run started past (a
			// restart moved the head beyond it
			// mid-wait). Revive a fresh encode at the
			// segment, exactly as the pre-loop path
			// does for a done session found at entry,
			// and keep waiting on the new session.
			sess, status, msg = s.reviveDoneHLSSession(r, it, src, lengths, idx, sess)
			if status != 0 {
				http.Error(w, msg, status)
				return
			}
			// The session landed on may not be the
			// fresh encode at idx (a racing request
			// replaced the done one first): re-run
			// the decision for it, as at entry. For
			// the fresh encode itself the decision
			// answers wait by construction (it starts
			// at idx), so nothing spurious fires.
			if sess.decideForSegment(idx) == segmentRestart {
				sess.requestRestart(idx)
			}
		}
		select {
		case <-r.Context().Done():
			return
		case <-time.After(100 * time.Millisecond):
		}
		// Phase 2cj: a parked waiter IS a watching viewer.
		// Re-touch the session on every pass so the Phase
		// 2cc abandoned-encode sweep (which reads the
		// session's lastAccess against the 90 s stream
		// window) and the idle reaper never kill the
		// encode out from under a long restart wait: the
		// entry touch alone ages out mid-wait, and the
		// playback registry only refreshes when a segment
		// is actually served.
		sess.touch()
	}
}

// serveHLSSegmentFile serves one completed segment with
// http.ServeContent (range-capable). The path is rebuilt from
// the validated index, never from request input.
func (s *Server) serveHLSSegmentFile(w http.ResponseWriter, r *http.Request, dir string, idx int) {
	name := segName(idx)
	f, err := os.Open(filepath.Join(dir, name))
	if err != nil {
		http.Error(w, "Segment unavailable", http.StatusNotFound)
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		http.Error(w, "Segment unavailable", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "video/mp2t")
	http.ServeContent(w, r, name, info.ModTime(), f)
}
