package server

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"gofin/internal/model"
)

// The encode plan (Phase 2w): the numbers an ffmpeg encode and
// its HLS declaration share, computed once from the media
// source so the two agree by construction.
//
// This is a wholesale port of the corresponding Jellyfin
// machinery, taken because the phone rounds convicted the gap
// between what GoFin declared and what it produced: the master
// playlist declared the *source's* bitrate in BANDWIDTH while
// the encode ran at the encoder's default rate behaviour —
// no -b:v, -maxrate or -bufsize anywhere — and its CODECS was
// a constant string. Jellyfin closes exactly that gap by
// construction: EncodingHelper.GetVideoQualityParam always
// appends GetVideoBitrateParam (per-encoder rate control fed
// from the same bitrate the master declares), forces the
// profile/level the master then names, and DynamicHlsHelper
// computes the master from the output (AppendPlaylist:
// BANDWIDTH + AVERAGE-BANDWIDTH = OutputVideoBitrate +
// OutputAudioBitrate, CODECS via HlsCodecStringHelpers from
// the output profile/level, RESOLUTION, FRAME-RATE).
//
// GoFin has no DeviceProfile negotiation, so the values
// Jellyfin resolves from the client's request are resolved
// here from the source itself: the video bitrate is the
// source video stream's own bitrate (the pipeline's starting
// value, as in the bake-off's all-Jellyfin rendition), the
// profile is Jellyfin's h264-transcode fallback ("high" —
// GetOutputVideoCodecProfile), and the level is the minimum
// H.264 level the output's frame size, frame rate and
// bitrate satisfy — the level a conforming encoder produces
// for that content, forced on the encoder and declared in
// the master, so the declaration names the production.
// (Jellyfin caps a *requested* level at 5.1 via
// NormalizeTranscodingLevel for compatibility; GoFin's level
// is not a request but a computation from the content, so
// there is no request to cap — content that needs 5.2 gets
// 5.2, and the forced encode stays feasible.)
type encodePlan struct {
	// videoBitrate is N: the rate-control target fed to
	// ffmpeg and the video term of the master's BANDWIDTH.
	videoBitrate int
	// audioBitrate is the -b:a value and the master's audio
	// term; 0 when the source has no audio stream.
	audioBitrate int
	// profile and level are the H.264 profile/level forced
	// on the encoder (-profile:v:0 / -level) and declared
	// in the master's CODECS. level is the level_idc
	// integer (40 = 4.0) — the form HlsCodecStringHelpers
	// consumes and the form h264_vaapi's integer -level
	// option parses (libx264 accepts it too).
	profile string
	level   int
	// width/height are the output's dimensions (the recipe
	// never scales, so they are the source video stream's),
	// and frameRate its rate; zero means unknown, and the
	// master omits the corresponding field, as
	// AppendPlaylistResolutionField /
	// AppendPlaylistFramerateField do.
	width     int
	height    int
	frameRate float64
	// tonemap is the Phase 2x HDR verdict: true when the
	// source is genuinely HDR (an HDR transfer plus HDR
	// side data) and the encode must convert the pixels
	// to BT.709 SDR, not merely declare it. hdrNote is
	// the verdict in words for the decision log; empty
	// when the source is not HDR-tagged at all.
	tonemap bool
	hdrNote string
}

// hlsPlanForSource computes the encode plan for an HLS
// transcode of src: the audio resolves to the Phase 2v
// channel gate's output (stereo), which is the
// outputAudioChannels GetAudioBitrateParam sees.
func hlsPlanForSource(src model.MediaSource) encodePlan {
	return planForSource(src, 2)
}

// progressivePlanForSource computes the encode plan for a
// progressive transcode of src: the progressive path has no
// channel step (Phase 2v — Jellyfin's gate exempts
// Progressive jobs), so the audio output channels are the
// input's own.
func progressivePlanForSource(src model.MediaSource) encodePlan {
	_, audio := splitStreams(src)
	inCh := 0
	if audio != nil {
		inCh = audio.Channels
	}
	return planForSource(src, inCh)
}

// planForSource resolves the plan for a transcode of src
// whose audio comes out with outputAudioChannels channels.
func planForSource(src model.MediaSource, outputAudioChannels int) encodePlan {
	video, audio := splitStreams(src)
	plan := encodePlan{
		videoBitrate: videoBitrateForSource(src, video, audio),
		profile:      "high",
	}
	if audio != nil {
		plan.audioBitrate = audioBitrateForAAC(audio.Channels, outputAudioChannels)
	}
	if video != nil {
		plan.width = video.Width
		plan.height = video.Height
		plan.frameRate = video.RealFrameRate
	}
	plan.level = h264LevelFor(plan.width, plan.height, plan.frameRate, plan.videoBitrate)
	plan.tonemap = isGenuinelyHDR(video)
	plan.hdrNote = hdrDecisionNote(video, plan.tonemap)
	return plan
}

// splitStreams returns the source's first video and first
// audio stream, either possibly nil.
func splitStreams(src model.MediaSource) (video, audio *model.MediaStream) {
	for i := range src.MediaStreams {
		switch src.MediaStreams[i].Type {
		case "Video":
			if video == nil {
				video = &src.MediaStreams[i]
			}
		case "Audio":
			if audio == nil {
				audio = &src.MediaStreams[i]
			}
		}
	}
	return video, audio
}

// videoBitrateForSource resolves the video bitrate the
// encode is rate-controlled to and the master declares: the
// video stream's own probed bitrate; failing that, the
// source's overall bitrate less the audio stream's (the
// bake-off's fallback); failing that, the source's overall
// bitrate; failing everything, the standing default.
func videoBitrateForSource(src model.MediaSource, video, audio *model.MediaStream) int {
	if video != nil && video.BitRate > 0 {
		return video.BitRate
	}
	if audio != nil && audio.BitRate > 0 && src.Bitrate > audio.BitRate {
		return src.Bitrate - audio.BitRate
	}
	if src.Bitrate > 0 {
		return src.Bitrate
	}
	return hlsDefaultBandwidth
}

// audioBitrateForAAC is EncodingHelper.GetAudioBitrateParam's
// AAC branch with no requested bitrate (GoFin only encodes
// AAC, and no client request exists to cap by): the per-
// channel defaults keyed on input/output channels. The
// caller passes audioBitrate 0 instead when the source has
// no audio stream at all (Jellyfin returns null there, and
// no -b:a is emitted).
func audioBitrateForAAC(inputChannels, outputChannels int) int {
	switch {
	case inputChannels >= 6 && (outputChannels >= 6 || outputChannels == 0):
		return 640_000
	case inputChannels > 0 && outputChannels > 0:
		return outputChannels * 128_000
	case inputChannels > 0:
		return inputChannels * 128_000
	default:
		return 384_000
	}
}

// h264Level is one row of the H.264 level table (Annex A):
// the maximum frame size in macroblocks, the maximum
// macroblock rate per second, and the maximum video bitrate
// for the base profiles (High profile — GoFin's output —
// raises the bitrate limit by 1.25).
type h264Level struct {
	idc   int
	maxFS int
	maxMB int
	maxBR int
}

var h264Levels = []h264Level{
	{10, 99, 1_485, 64_000},
	{11, 396, 3_000, 192_000},
	{12, 396, 6_000, 384_000},
	{13, 396, 11_880, 768_000},
	{20, 396, 11_880, 2_000_000},
	{21, 792, 19_800, 4_000_000},
	{22, 1_620, 23_760, 4_000_000},
	{30, 1_620, 40_500, 10_000_000},
	{31, 3_600, 108_000, 14_000_000},
	{32, 5_120, 216_000, 20_000_000},
	{40, 8_192, 245_760, 20_000_000},
	{41, 8_192, 245_760, 50_000_000},
	{42, 8_704, 522_240, 50_000_000},
	{50, 22_080, 589_824, 135_000_000},
	{51, 36_864, 983_040, 240_000_000},
	{52, 36_864, 2_073_600, 240_000_000},
	{60, 139_264, 4_177_920, 240_000_000},
	{61, 139_264, 8_355_840, 480_000_000},
	{62, 139_264, 16_711_680, 800_000_000},
}

// h264LevelFor returns the minimum H.264 level whose frame
// size, macroblock-rate and (High-profile) bitrate limits
// the output satisfies — the level a conforming encoder
// selects for the content, and the one the plan forces and
// declares. Unknown dimensions yield 41, Jellyfin's own
// fallback in GetOutputVideoCodecLevel ("41"); an unknown
// frame rate is assumed to be 60 for the macroblock-rate
// check (overestimating the rate only raises the level,
// which stays feasible and honestly declared, since the
// level is forced). Content beyond the table takes the
// highest level in it.
func h264LevelFor(width, height int, frameRate float64, bitrate int) int {
	if width <= 0 || height <= 0 {
		return 41
	}
	if frameRate <= 0 {
		frameRate = 60
	}
	frameMBs := ((width + 15) / 16) * ((height + 15) / 16)
	mbRate := float64(frameMBs) * frameRate
	for _, l := range h264Levels {
		if frameMBs > l.maxFS || mbRate > float64(l.maxMB) {
			continue
		}
		// High profile raises the bitrate limit by 1.25.
		if int64(bitrate) > int64(l.maxBR)*5/4 {
			continue
		}
		return l.idc
	}
	return 62
}

// h264CodecString is HlsCodecStringHelpers.GetH264String:
// avc1.<profile hex><level hex>, with the profile prefixes
// and the constrained-baseline default for anything
// unrecognised.
func h264CodecString(profile string, level int) string {
	prefix := "4240" // constrained baseline (the default)
	switch profile {
	case "high":
		prefix = "6400"
	case "main":
		prefix = "4D40"
	case "baseline":
		prefix = "42E0"
	}
	return fmt.Sprintf("avc1.%s%02X", prefix, level)
}

// aacCodecString is HlsCodecStringHelpers.GetAACString:
// HE-AAC names mp4a.40.5, everything else defaults to LC
// (mp4a.40.2) — which is what GoFin's encoder produces.
func aacCodecString(profile string) string {
	if profile == "HE-AAC" {
		return "mp4a.40.5"
	}
	return "mp4a.40.2"
}

// formatFrameRate renders a frame rate the way
// AppendPlaylistFramerateField does: rounded to three
// decimals, trailing zeros dropped (23.976, 29.97, 24).
func formatFrameRate(f float64) string {
	return strconv.FormatFloat(math.Round(f*1000)/1000, 'f', -1, 64)
}

// videoQualityArgs returns the encoder's video quality
// block — EncodingHelper.GetVideoQualityParam's assembly
// for GoFin's two encoders: the encoder param (libx264:
// -preset veryfast -crf 23, the auto-preset and default
// H264Crf of GetEncoderParam), then GetVideoBitrateParam's
// per-encoder rate control fed with the plan's bitrate,
// then the forced profile and level the master declares.
//
// libx264's bitrate branch carries NO -b:v (its rate target
// is the CRF, capped by -maxrate with a 2x buffer); the
// VA-API branch is "-rc_mode VBR -b:v N -maxrate N
// -bufsize 2N" (the CBR variant is for the i965 driver;
// GoFin pins iHD). The level is appended for libx264 and
// for Intel VA-API, as GetVideoQualityParam does (it
// withholds it from AMD VA-API, whose level option can
// corrupt frames; GoFin's device is Intel by construction,
// driver=iHD). The level token is the level_idc integer:
// h264_vaapi's -level is an integer option, and libx264
// accepts the same form (desk-verified: -level 41 yields a
// High@4.1 stream).
func videoQualityArgs(plan encodePlan, vaapi bool) []string {
	bufsize := plan.videoBitrate * 2
	level := strconv.Itoa(plan.level)
	if vaapi {
		return []string{
			"-rc_mode", "VBR",
			"-b:v", strconv.Itoa(plan.videoBitrate),
			"-maxrate", strconv.Itoa(plan.videoBitrate),
			"-bufsize", strconv.Itoa(bufsize),
			"-profile:v:0", plan.profile,
			"-level", level,
		}
	}
	return []string{
		"-preset", "veryfast",
		"-crf", "23",
		"-maxrate", strconv.Itoa(plan.videoBitrate),
		"-bufsize", strconv.Itoa(bufsize),
		"-profile:v:0", plan.profile,
		"-level", level,
	}
}

// The Phase 2x colour declaration: every GoFin encode is
// SDR, so every encode declares BT.709 — it never inherits
// the source's colour tags.
//
// The root cause this closes (convicted live on the GoFin VM,
// Nov 24): both encoders copy the source's colour metadata
// into the output SPS by default. An HDR-tagged source (the
// Dune Prophecy files are HEVC tagged bt2020 / smpte2084 /
// bt2020nc) therefore produced SDR pixels wearing an HDR
// name tag — seg0 probing colour_primaries=9,
// transfer_characteristics=16, matrix_coefficients=9 —
// served under a master playlist declaring VIDEO-RANGE=SDR
// (Phase 2w). AVFoundation reads that contradiction and
// refuses the stream after the first segment; every other
// player ignores SPS colour, which is why only Apple ever
// refused. The desk's synthetic fixtures were SDR-tagged,
// so no desk test could see it; the bake-off isolated
// it (rendition D: Apple's own video in GoFin's TS wrapper
// played; rendition G: GoFin's recipe with the output
// colour forced to BT.709 played flawlessly).
//
// The spellings are per-encoder, because the encoders take
// their VUI colour description from different places:
//   - libx264 reads its own parameter layer. The generic
//     -color_primaries / -color_trc / -colorspace output
//     options move only the matrix (measured at the desk:
//     an HDR-tagged fixture came out bt709 matrix with
//     smpte2084 transfer and bt2020 primaries still
//     attached); all three fields move only via
//     -x264-params (the live-proven spelling, desk-
//     verified: the same fixture comes out bt709 across).
//   - h264_vaapi is forced through its video filter
//     instead (vaapiVideoFilter): on the retag branch,
//     scale_vaapi's out_color_* properties stamp the
//     output surfaces BT.709; on the tonemap branch,
//     tonemap_vaapi's own p/t/m targets declare BT.709.
//     Phase 2x also sent the generic codec-context
//     options (-color_primaries / -color_trc /
//     -colorspace) on the VA-API lists, on the theory
//     that the encoder writes its VUI from the codec
//     context's colour fields; Phase 2y removed them on
//     live conviction: with the triple present,
//     h264_vaapi terminates instantly with -22 (Invalid
//     argument), zero frames — the bisection on
//     the GoFin VM's GPU during the 2x deploy (the session
//     fell back to CPU at 0.72× realtime; removing ONLY
//     the triple let tonemap_vaapi run at 5.8×). With
//     the triple gone, BOTH filter mechanisms SPS-trace
//     to 1/1/1 on their own, so the codec-context
//     options were never the carrier — the declaration
//     rides on the filter stamps/targets alone.
//
// The declaration is only half of honesty (the note on
// the first build of this phase: "Make sure the video
// file is what it is so it plays smoothly"): the output
// must genuinely BE what it declares, not merely be
// relabelled. So the plan splits HDR-tagged sources in
// two, on the basis Jellyfin's own range detection starts
// from (MediaStream.GetVideoColorRange: a smpte2084 (PQ)
// or arib-std-b67 (HLG) transfer is HDR) plus the mark
// that separates real HDR pixels from a tag job — HDR
// side data (mastering display / content light level) on
// the source's first frame:
//   - Tags only (no side data): the pixels are already
//     SDR-range, and the forced BT.709 declaration above
//     is the whole fix. The tag now tells the truth
//     about the pixels.
//   - Tags + side data: the pixels are genuinely HDR, and
//     a retag alone would swap one lie for another (PQ
//     pixel data under a 709 tag plays, but dark and
//     wrong). The encode TONEMAPS, in Jellyfin's shape
//     for SDR targets (see the tonemap filters below), so
//     the pixels themselves arrive in the BT.709 SDR
//     range the declaration names. The Dune Prophecy
//     source is in THIS branch, correcting the record:
//     a frame-level probe finds mastering-display and
//     content-light-level side data on it, so it is
//     genuinely HDR and the tonemap branch is its
//     correct live path. The Phase 2x-era aside calling
//     it mis-tagged came from a stream-level listing,
//     which does not surface frame side data; rendition
//     G played because its retag fixed the declaration,
//     not because the pixels were SDR.
// The verdict is recorded on the plan (tonemap, hdrNote)
// and logged where the transcode decision is made, beside
// the Phase 2w decision line. Items catalogued before the
// colour probe existed carry no colour fields; they take
// the tags-only path until a rescan fills the fields in —
// the Phase 2w RealFrameRate precedent.

// vaapiScaleFilter is the VA-API lists' scale filter: to
// nv12 (what h264_vaapi consumes), with the output surfaces
// stamped BT.709 (Phase 2x — see the colour note above).
const vaapiScaleFilter = "scale_vaapi=format=nv12:out_color_primaries=bt709:out_color_transfer=bt709:out_color_matrix=bt709"

// The tonemap filters (Phase 2x — see the colour note
// above). Each converts genuinely HDR pixels into the
// BT.709 SDR range the encode declares, per encoder, in
// Jellyfin's shape for SDR targets:
//
//   - CPU: Jellyfin's software tonemap is a zscale chain —
//     linearise the PQ/HLG signal (npl=100: linear 1.0 is
//     the 100-nit SDR reference), move to float RGB, set
//     BT.709 primaries, tonemap, and re-encode to BT.709
//     tv-range. Jellyfin's current build runs that chain
//     through tonemapx, its own ffmpeg fork's filter,
//     with the bt2390 algorithm as its default; stock
//     ffmpeg has no tonemapx and its native tonemap filter
//     has no bt2390. The stock chain therefore takes the
//     native filter with the mobius algorithm, chosen by
//     measurement at the desk: on a genuinely-HDR fixture
//     synthesised from a known SDR original (mean luma
//     122), mobius returned 109.9 — the picture back at
//     its true SDR levels — where the naive retag sat at
//     93.9 and hable, the filmic curve, crushed the same
//     content to 84.1. Mobius is linear through the
//     mid-tones and compresses only highlights, the
//     closest stock behaviour to bt2390's. desat=0 is
//     Jellyfin's TonemappingDesat default.
//   - VA-API: Jellyfin's hardware tonemap
//     (GetHwTonemapFilter's vaapi branch, verbatim):
//     tonemap_vaapi outputs the nv12 SDR surface itself,
//     declared p/t/m=bt709, so when tonemapping it
//     REPLACES the scale_vaapi format conversion — the
//     HDR surfaces must reach it unconverted (Jellyfin's
//     chain likewise leaves its scale step's output
//     format open when the VPP tonemap runs). The
//     procamp_vaapi prefix Jellyfin adds for non-default
//     brightness/contrast settings has no GoFin
//     counterpart and is omitted. This build's ffmpeg
//     parses the string (its failure at the desk is the
//     absent GPU, not the options); the live device on
//     the GoFin VM is its first real exercise.
const (
	cpuTonemapFilter   = "zscale=t=linear:npl=100,format=gbrpf32le,zscale=p=bt709,tonemap=tonemap=mobius:desat=0,zscale=t=bt709:m=bt709:r=tv,format=yuv420p"
	vaapiTonemapFilter = "tonemap_vaapi=format=nv12:p=bt709:t=bt709:m=bt709:extra_hw_frames=32"
)

// vaapiVideoFilter returns the VA-API lists' -vf value:
// the scale filter normally, the VPP tonemap when the
// plan tonemaps (Phase 2x — see the tonemap note above).
func vaapiVideoFilter(plan encodePlan) string {
	if plan.tonemap {
		return vaapiTonemapFilter
	}
	return vaapiScaleFilter
}

// isHDRTransfer reports whether a probed colour transfer
// marks an HDR signal — Jellyfin's basis in
// MediaStream.GetVideoColorRange: smpte2084 (PQ) or
// arib-std-b67 (HLG).
func isHDRTransfer(transfer string) bool {
	switch strings.ToLower(transfer) {
	case "smpte2084", "arib-std-b67":
		return true
	}
	return false
}

// isGenuinelyHDR reports whether the source's video
// stream is genuinely HDR (Phase 2x): an HDR transfer
// AND HDR side data. Tags without side data are a
// mis-tagged SDR source — its pixels need no tonemap,
// only the honest declaration.
func isGenuinelyHDR(video *model.MediaStream) bool {
	return video != nil && video.HasHDRSideData && isHDRTransfer(video.ColorTransfer)
}

// hdrDecisionNote renders the plan's HDR verdict for the
// decision log: empty when the source is not HDR-tagged
// at all, else the branch taken and its basis.
func hdrDecisionNote(video *model.MediaStream, tonemap bool) string {
	if video == nil || !isHDRTransfer(video.ColorTransfer) {
		return ""
	}
	if tonemap {
		return fmt.Sprintf("tonemap (genuine HDR: %s transfer + HDR side data — pixels converted to BT.709 SDR)", video.ColorTransfer)
	}
	return fmt.Sprintf("retag only (HDR-tagged %s transfer, no HDR side data — pixels already SDR-range, declaration forced to BT.709)", video.ColorTransfer)
}

// videoColourArgs returns the tokens forcing the libx264
// encode's colour declaration to BT.709 (Phase 2x — see
// the colour note above). It is plan-independent: every
// output GoFin produces is SDR. It is also libx264-only:
// the VA-API lists carry NO codec-context colour options
// at all (Phase 2y — h264_vaapi rejects the -color_*
// triple with -22 on this stack); their declaration
// rides on the video filter alone (vaapiVideoFilter:
// scale_vaapi's out_color_* stamps on the retag branch,
// tonemap_vaapi's p/t/m targets on the tonemap branch).
func videoColourArgs() []string {
	return []string{
		"-x264-params", "colorprim=bt709:transfer=bt709:colormatrix=bt709",
	}
}

// audioBitrateArgs returns the -b:a pair for the plan, or
// nothing when the source has no audio stream (no -b:a is
// emitted then, as in Jellyfin).
func audioBitrateArgs(plan encodePlan) []string {
	if plan.audioBitrate <= 0 {
		return nil
	}
	return []string{"-b:a", strconv.Itoa(plan.audioBitrate)}
}
