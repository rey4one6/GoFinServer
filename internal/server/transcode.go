package server

import (
	"context"
	"log"
	"net/http"
	"os"
	"os/exec"
	"time"
)

// cpuTranscodeArgs returns the ffmpeg arguments for the software
// (libx264) progressive MP4 transcode. The video carries the
// plan's quality block (Phase 2w — GetVideoQualityParam's
// assembly: encoder param, per-encoder rate control, forced
// profile/level; see videoQualityArgs), and the audio the
// plan's -b:a: the progressive path had the same
// declaration-vs-production gap as HLS — no rate control
// anywhere — and GetVideoBitrateParam applies to every
// encode Jellyfin runs, not just HLS ones. The audio keeps
// its source channels (no -ac): the channel gate exempts
// Progressive jobs (Phase 2v). The video also carries the
// Phase 2x colour forcing (videoColourArgs): an SDR encode
// declares BT.709, never the source's inherited HDR tags.
func cpuTranscodeArgs(input string, plan encodePlan) []string {
	args := []string{
		"-hide_banner", "-loglevel", "error",
		"-i", input,
		"-map", "0:v:0", "-map", "0:a:0?",
		"-c:v", "libx264", "-pix_fmt", "yuv420p",
	}
	args = append(args, videoQualityArgs(plan, false)...)
	args = append(args, videoColourArgs()...)
	if plan.tonemap {
		// Phase 2x: genuinely HDR pixels are converted
		// into the declared BT.709 SDR range (see
		// cpuTonemapFilter).
		args = append(args, "-vf", cpuTonemapFilter)
	}
	args = append(args, "-c:a", "aac")
	args = append(args, audioBitrateArgs(plan)...)
	args = append(args,
		"-movflags", "frag_keyframe+empty_moov+default_base_moof",
		"-f", "mp4", "pipe:1",
	)
	return args
}

// vaapiTranscodeArgs returns the ffmpeg arguments for a VA-API
// hardware transcode, mirroring Jellyfin's EncodingHelper VA-API
// path: initialise the VA-API device (Intel iHD driver), decode
// with VA-API hardware acceleration keeping surfaces in VA-API
// format, convert with scale_vaapi to nv12 (what h264_vaapi
// consumes), and encode with h264_vaapi. The video carries the
// plan's VA-API quality block and the audio the plan's -b:a
// (Phase 2w — see cpuTranscodeArgs). The colour forcing
// rides in the video filter alone (vaapiVideoFilter: the
// scale filter's out_color_* stamps on the retag branch,
// tonemap_vaapi's p/t/m targets on the tonemap branch) —
// the codec-context colour options Phase 2x also carried
// here are gone (Phase 2y: h264_vaapi rejects the
// -color_* triple with -22 on this stack; see the colour
// note on videoColourArgs).
func vaapiTranscodeArgs(input, device string, plan encodePlan) []string {
	args := []string{
		"-hide_banner", "-loglevel", "error",
		"-init_hw_device", "vaapi=va:" + device + ",driver=iHD",
		"-filter_hw_device", "va",
		"-hwaccel", "vaapi", "-hwaccel_device", "va", "-hwaccel_output_format", "vaapi",
		"-i", input,
		"-map", "0:v:0", "-map", "0:a:0?",
		"-vf", vaapiVideoFilter(plan),
		"-c:v", "h264_vaapi",
	}
	args = append(args, videoQualityArgs(plan, true)...)
	args = append(args, "-c:a", "aac")
	args = append(args, audioBitrateArgs(plan)...)
	args = append(args,
		"-movflags", "frag_keyframe+empty_moov+default_base_moof",
		"-f", "mp4", "pipe:1",
	)
	return args
}

// vaapiUsable reports whether VA-API transcoding works with the
// given ffmpeg binary and device. The result is probed once per
// (ffmpeg, device) pair and cached on the Server, mirroring
// Jellyfin's MediaEncoder probing and caching encoder/hwaccel
// support once.
func (s *Server) vaapiUsable(ffmpeg, device string) bool {
	key := ffmpeg + "\x00" + device

	s.vaapiMu.Lock()
	if s.vaapiCache == nil {
		s.vaapiCache = make(map[string]bool)
	}
	if usable, ok := s.vaapiCache[key]; ok {
		s.vaapiMu.Unlock()
		return usable
	}
	s.vaapiMu.Unlock()

	usable := false
	if _, err := os.Stat(device); err == nil {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		args := []string{
			"-hide_banner", "-loglevel", "error",
			"-init_hw_device", "vaapi=va:" + device + ",driver=iHD",
			"-filter_hw_device", "va",
			"-f", "lavfi",
			"-i", "nullsrc=s=64x64:r=10:d=1",
			"-vf", "format=nv12,hwupload",
			"-c:v", "h264_vaapi",
			"-frames:v", "1",
			"-f", "null", "-",
		}
		if err := exec.CommandContext(ctx, ffmpeg, args...).Run(); err != nil {
			log.Printf("gofin: VA-API probe failed for device %s: %v", device, err)
		} else {
			usable = true
		}
		cancel()
	}

	s.vaapiMu.Lock()
	if s.vaapiCache == nil {
		s.vaapiCache = make(map[string]bool)
	}
	s.vaapiCache[key] = usable
	s.vaapiMu.Unlock()
	return usable
}

// streamTranscode runs ffmpeg with args and streams its stdout to
// w. It reads the first chunk before committing any response
// header: if ffmpeg produces no output at all, it returns
// (false, nil, waitErr) so the caller may fall back to another
// attempt; if ffmpeg cannot even be started, it returns
// (false, err, nil). Once output has been seen, it writes the
// 200 headers and streams the remainder, returning
// (true, nil, waitErr).
//
// waitErr is the encoder's exit result once it has finished
// (Phase 2bi): the error-report wiring reads it to tell an
// instant death (no output, non-zero exit) from a mid-stream
// one (committed, then non-zero exit) — both used to be
// discarded here. A non-nil waitErr is not always a failure:
// the command runs under the request's context, so a client
// that walked away kills it too; the caller checks the
// context before calling anything a failure.
//
// The encoder's stderr goes to the tail writer (Phase 2bi):
// passive capture for the report a failure may file — a
// healthy encode's tail is simply never read.
func streamTranscode(w http.ResponseWriter, r *http.Request, ffmpeg string, args []string, stderr *tailWriter) (committed bool, startErr, waitErr error) {
	cmd := exec.CommandContext(r.Context(), ffmpeg, args...)
	if stderr != nil {
		cmd.Stderr = stderr
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return false, err, nil
	}
	if err := cmd.Start(); err != nil {
		return false, err, nil
	}
	buf := make([]byte, 64*1024)
	n, _ := stdout.Read(buf)
	if n == 0 {
		return false, nil, cmd.Wait()
	}
	w.Header().Set("Content-Type", "video/mp4")
	w.Header().Set("Accept-Ranges", "none") // transcoded streams are not seekable
	w.WriteHeader(http.StatusOK)
	if _, err := w.Write(buf[:n]); err != nil {
		return true, nil, cmd.Wait()
	}
	for {
		n, rerr := stdout.Read(buf)
		if n > 0 {
			if _, werr := w.Write(buf[:n]); werr != nil {
				break
			}
		}
		if rerr != nil {
			break
		}
	}
	return true, nil, cmd.Wait()
}
