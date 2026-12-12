package scan

import (
	"context"
	"encoding/json"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"

	"gofin/internal/model"
)

var (
	ffprobeOnce sync.Once
	ffprobePath string
)

// FFProbeAvailable reports whether ffprobe is on PATH. Media probing
// is Jellyfin's MediaInfo step (ffprobe); when it is absent, items
// are still cataloged, just without runtime/stream details.
func FFProbeAvailable() bool {
	ffprobeOnce.Do(func() {
		if p, err := exec.LookPath("ffprobe"); err == nil {
			ffprobePath = p
		}
	})
	return ffprobePath != ""
}

type ffprobeOutput struct {
	Streams []struct {
		Index     int    `json:"index"`
		CodecType string `json:"codec_type"`
		CodecName string `json:"codec_name"`
		Width     int    `json:"width"`
		Height    int    `json:"height"`
		// Frame rates arrive as rational strings
		// ("24000/1001"); r_frame_rate is the rate
		// Jellyfin's MediaStream.RealFrameRate mirrors.
		AvgFrameRate  string `json:"avg_frame_rate"`
		RealFrameRate string `json:"r_frame_rate"`
		Channels      int    `json:"channels"`
		BitRate       string `json:"bit_rate"`
		// The stream's colour description (Phase 2x),
		// mirroring Jellyfin's MediaStream colour
		// properties.
		ColorPrimaries string `json:"color_primaries"`
		ColorTransfer  string `json:"color_transfer"`
		ColorSpace     string `json:"color_space"`
		Tags           struct {
			Language string `json:"language"`
		} `json:"tags"`
		Disposition struct {
			Default int `json:"default"`
		} `json:"disposition"`
	} `json:"streams"`
	// Frames carries the first packets' frames (the probe
	// bounds them with -read_intervals): HDR side data on
	// MKV sources lives in the bitstream's SEI messages,
	// which surface only at frame level — Jellyfin's probe
	// reads the first video frame (-show_frames
	// -only_first_vframe, a jellyfin-ffprobe flag) for
	// exactly this; the stock-ffprobe spelling is
	// -show_frames with a short -read_intervals window.
	Frames []struct {
		MediaType   string `json:"media_type"`
		StreamIndex int    `json:"stream_index"`
		SideData    []struct {
			SideDataType string `json:"side_data_type"`
		} `json:"side_data_list"`
	} `json:"frames"`
	Format struct {
		Duration string `json:"duration"`
		BitRate  string `json:"bit_rate"`
	} `json:"format"`
}

// hdrSideDataStreams returns the set of stream indexes
// whose first video frame carries HDR side data — a
// mastering display or content light level entry (Phase
// 2x: the mark of a genuinely HDR source, as against one
// merely wearing HDR tags).
func hdrSideDataStreams(probe *ffprobeOutput) map[int]bool {
	out := map[int]bool{}
	for _, fr := range probe.Frames {
		if fr.MediaType != "video" {
			continue
		}
		for _, sd := range fr.SideData {
			if sd.SideDataType == "Mastering display metadata" ||
				sd.SideDataType == "Content light level metadata" {
				out[fr.StreamIndex] = true
			}
		}
	}
	return out
}

// parseFrameRate converts ffprobe's rational frame-rate
// strings ("24000/1001") to frames per second, taking the
// first parseable candidate. ffprobe reports "0/0" for
// streams with no rate; that and any malformed value yield
// 0 (unknown).
func parseFrameRate(candidates ...string) float64 {
	for _, c := range candidates {
		num, den, ok := strings.Cut(c, "/")
		if !ok {
			// A bare number is a valid rate on its own.
			if v, err := strconv.ParseFloat(c, 64); err == nil && v > 0 {
				return v
			}
			continue
		}
		n, err1 := strconv.ParseFloat(num, 64)
		d, err2 := strconv.ParseFloat(den, 64)
		if err1 == nil && err2 == nil && d != 0 && n > 0 {
			return n / d
		}
	}
	return 0
}

// Probe runs ffprobe on a file and fills a MediaSource's runtime,
// bitrate and stream list. Errors are swallowed: probing is
// best-effort, as a failed probe must not fail a scan.
func Probe(src *model.MediaSource) {
	if !FFProbeAvailable() {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, ffprobePath,
		"-v", "quiet", "-print_format", "json",
		"-show_format", "-show_streams",
		// First video frame for its HDR side data (see
		// the Frames field): ten packets from the start
		// is the stock-ffprobe approximation of
		// Jellyfin's -only_first_vframe.
		"-show_frames", "-read_intervals", "%+#10",
		src.Path)
	out, err := cmd.Output()
	if err != nil {
		return
	}
	var probe ffprobeOutput
	if err := json.Unmarshal(out, &probe); err != nil {
		return
	}
	if secs, err := strconv.ParseFloat(probe.Format.Duration, 64); err == nil && secs > 0 {
		src.RunTimeTicks = model.TicksFromDuration(time.Duration(secs * float64(time.Second)))
	}
	if br, err := strconv.Atoi(probe.Format.BitRate); err == nil {
		src.Bitrate = br
	}
	hdrStreams := hdrSideDataStreams(&probe)
	for _, st := range probe.Streams {
		ms := model.MediaStream{
			Index:          st.Index,
			Codec:          st.CodecName,
			Language:       st.Tags.Language,
			Width:          st.Width,
			Height:         st.Height,
			RealFrameRate:  parseFrameRate(st.RealFrameRate, st.AvgFrameRate),
			ColorPrimaries: st.ColorPrimaries,
			ColorTransfer:  st.ColorTransfer,
			ColorSpace:     st.ColorSpace,
			HasHDRSideData: hdrStreams[st.Index],
			Channels:       st.Channels,
			IsDefault:      st.Disposition.Default == 1,
		}
		switch st.CodecType {
		case "video":
			ms.Type = "Video"
		case "audio":
			ms.Type = "Audio"
		case "subtitle":
			ms.Type = "Subtitle"
		default:
			ms.Type = "Data"
		}
		if br, err := strconv.Atoi(st.BitRate); err == nil {
			ms.BitRate = br
		}
		src.MediaStreams = append(src.MediaStreams, ms)
	}
	// Sidecar subtitle files beside the media file join
	// the stream list as external streams (WO 071).
	attachSidecars(src)
}
