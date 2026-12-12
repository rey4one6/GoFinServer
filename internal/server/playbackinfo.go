package server

import (
	"encoding/json"
	"io"
	"log"
	"net/http"
	"strings"

	"gofin/internal/model"
)

// Phase 2ay — PlaybackInfo negotiation.
//
// Jellyfin clients (Swiftfin class) negotiate playback by
// POST /Items/{id}/PlaybackInfo with a DeviceProfile; the
// response carries the server's per-source decision
// (DirectPlay, or Transcode + the TranscodingUrl) instead
// of the client guessing a stream URL. Until this phase
// GoFin returned the raw sources with no decision at all —
// fine for its own web player and for JellyCon, which build
// stream URLs directly, but a negotiating client had
// nothing to negotiate with.
//
// The decision comes from the same core the stream route
// uses (playabilityVerdict, server.go): a posted profile
// supplies the canPlay predicate, and with no profile the
// user agent decides through the Phase 2ax browser guard —
// so this answer and the stream route's behaviour can
// never disagree about a source.

// playbackInfoRequest mirrors Jellyfin's PlaybackInfoDto
// (Jellyfin.Api/Models/MediaInfoDtos/PlaybackInfoDto.cs).
// Pointer scalars distinguish "absent" from "zero", which
// the fallbacks below depend on. Fields GoFin decodes but
// does not act on are kept so a real client's body
// round-trips without loss or error.
type playbackInfoRequest struct {
	UserId               string         `json:"UserId"`
	MaxStreamingBitrate  *int           `json:"MaxStreamingBitrate"`
	StartTimeTicks       *int64         `json:"StartTimeTicks"`
	AudioStreamIndex     *int           `json:"AudioStreamIndex"`
	SubtitleStreamIndex  *int           `json:"SubtitleStreamIndex"`
	MaxAudioChannels     *int           `json:"MaxAudioChannels"`
	MediaSourceId        string         `json:"MediaSourceId"`
	EnableDirectPlay     *bool          `json:"EnableDirectPlay"`
	EnableDirectStream   *bool          `json:"EnableDirectStream"`
	EnableTranscoding    *bool          `json:"EnableTranscoding"`
	AllowVideoStreamCopy *bool          `json:"AllowVideoStreamCopy"`
	AllowAudioStreamCopy *bool          `json:"AllowAudioStreamCopy"`
	DeviceProfile        *deviceProfile `json:"DeviceProfile"`
}

// deviceProfile mirrors the consumed part of Jellyfin's
// DeviceProfile (MediaBrowser.Model/Dlna/DeviceProfile.cs).
// The container/codec/subtitle profile lists are decoded
// as raw messages and tolerated unused: this phase does
// not evaluate CodecProfile conditions or subtitle
// profiles (see HANDOVER.md).
type deviceProfile struct {
	Name                string               `json:"Name"`
	MaxStreamingBitrate *int                 `json:"MaxStreamingBitrate"`
	DirectPlayProfiles  []directPlayProfile  `json:"DirectPlayProfiles"`
	TranscodingProfiles []transcodingProfile `json:"TranscodingProfiles"`
	ContainerProfiles   []json.RawMessage    `json:"ContainerProfiles"`
	CodecProfiles       []json.RawMessage    `json:"CodecProfiles"`
	SubtitleProfiles    []json.RawMessage    `json:"SubtitleProfiles"`
}

// directPlayProfile mirrors Jellyfin's DirectPlayProfile:
// comma-delimited container/codec lists, matched with
// ContainerHelper semantics (containsContainer).
type directPlayProfile struct {
	Container  string `json:"Container"`
	AudioCodec string `json:"AudioCodec"`
	VideoCodec string `json:"VideoCodec"`
	Type       string `json:"Type"`
}

// transcodingProfile mirrors Jellyfin's TranscodingProfile
// (the fields the negotiation consumes).
type transcodingProfile struct {
	Container  string `json:"Container"`
	Type       string `json:"Type"`
	VideoCodec string `json:"VideoCodec"`
	AudioCodec string `json:"AudioCodec"`
	Protocol   string `json:"Protocol"`
}

// playbackMediaSource is the response DTO: the persisted
// model.MediaSource plus the per-request fields Jellyfin's
// MediaSourceInfo carries (TranscodingUrl and friends).
// The persisted model stays untouched — these values exist
// only for one negotiation answer.
type playbackMediaSource struct {
	model.MediaSource
	TranscodingUrl         string `json:"TranscodingUrl,omitempty"`
	TranscodingContainer   string `json:"TranscodingContainer,omitempty"`
	TranscodingSubProtocol string `json:"TranscodingSubProtocol,omitempty"`
}

// containsContainer ports Jellyfin's
// ContainerHelper.ContainsContainer semantics
// (MediaBrowser.Model/Extensions/ContainerHelper.cs):
// the profile list is comma-delimited and matched
// case-insensitively; an empty profile list accepts
// everything; a leading "-" makes it a negative list
// (match = reject, no match = accept); an empty input
// answers with the negative flag, as Jellyfin's does.
func containsContainer(profileList, input string) bool {
	negative := false
	if strings.HasPrefix(profileList, "-") {
		negative = true
		profileList = profileList[1:]
	}
	if input == "" {
		return negative
	}
	if strings.TrimSpace(profileList) == "" {
		return true
	}
	for _, entry := range strings.Split(profileList, ",") {
		if strings.EqualFold(strings.TrimSpace(entry), input) {
			return !negative
		}
	}
	return negative
}

// defaultAudioCodec returns the codec of the source's
// default audio stream (the first audio stream when none
// is marked default), lowercased like the video codec in
// playabilityVerdict.
func defaultAudioCodec(src model.MediaSource) string {
	first := ""
	for _, st := range src.MediaStreams {
		if st.Type != "Audio" {
			continue
		}
		if st.IsDefault {
			return strings.ToLower(st.Codec)
		}
		if first == "" {
			first = strings.ToLower(st.Codec)
		}
	}
	return first
}

// profileCanPlay builds the canPlay predicate for a posted
// device profile: a source direct-plays iff some
// Video-type DirectPlayProfile accepts its container, its
// video codec and its default audio codec — Jellyfin's
// DirectPlayProfile.SupportsContainer/SupportsVideoCodec/
// SupportsAudioCodec checks, each a containsContainer.
func profileCanPlay(p *deviceProfile, src model.MediaSource) func(container, videoCodec string) bool {
	audioCodec := defaultAudioCodec(src)
	return func(container, videoCodec string) bool {
		for _, dp := range p.DirectPlayProfiles {
			if !strings.EqualFold(dp.Type, "Video") {
				continue
			}
			if containsContainer(dp.Container, container) &&
				containsContainer(dp.VideoCodec, videoCodec) &&
				containsContainer(dp.AudioCodec, audioCodec) {
				return true
			}
		}
		return false
	}
}

// videoTranscodingProfile returns the profile's first
// Video-type transcoding profile, or nil.
func (p *deviceProfile) videoTranscodingProfile() *transcodingProfile {
	if p == nil {
		return nil
	}
	for i := range p.TranscodingProfiles {
		if strings.EqualFold(p.TranscodingProfiles[i].Type, "Video") {
			return &p.TranscodingProfiles[i]
		}
	}
	return nil
}

// handlePlaybackInfo answers GET and POST
// /Items/{itemId}/PlaybackInfo. A POST body is decoded as
// a PlaybackInfoDto; a malformed or absent body is treated
// as no profile posted, never an error — the negotiation
// then falls back to the user agent, which is also what a
// plain GET gets.
func (s *Server) handlePlaybackInfo(w http.ResponseWriter, r *http.Request) {
	it, ok := s.Store.Get(r.PathValue("itemId"))
	if !ok {
		http.Error(w, "Item not found", http.StatusNotFound)
		return
	}
	var req playbackInfoRequest
	if r.Method == http.MethodPost && r.Body != nil {
		body, err := io.ReadAll(io.LimitReader(r.Body, 4<<20))
		if err == nil && len(body) > 0 {
			// A decode failure leaves req zero: no profile.
			_ = json.Unmarshal(body, &req)
		}
	}
	profile := req.DeviceProfile

	// The effective bitrate cap: the request's own value
	// wins, then the profile's, then no cap.
	bitrateCap := 0
	if profile != nil && profile.MaxStreamingBitrate != nil {
		bitrateCap = *profile.MaxStreamingBitrate
	}
	if req.MaxStreamingBitrate != nil {
		bitrateCap = *req.MaxStreamingBitrate
	}

	sessionID := newSessionID()
	sources := make([]playbackMediaSource, 0, len(it.MediaSources))
	for _, src := range it.MediaSources {
		sources = append(sources, s.negotiateSource(r, it, src, &req, profile, bitrateCap, sessionID))
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"MediaSources":  sources,
		"PlaySessionId": sessionID,
		"ErrorCode":     nil,
	})
}

// negotiateSource computes one source's answer: the direct
// verdict, the transcoding availability, and — when the
// answer is a transcode — the URL that serves it.
func (s *Server) negotiateSource(r *http.Request, it *model.Item, src model.MediaSource, req *playbackInfoRequest, profile *deviceProfile, bitrateCap int, sessionID string) playbackMediaSource {
	out := playbackMediaSource{MediaSource: src}
	out.MediaStreams = englishOnlyStreams(out.MediaStreams)

	// The direct verdict, from the one decision core.
	var label string
	var direct bool
	if profile != nil {
		l, unplayable := playabilityVerdict(it, src, profileCanPlay(profile, src))
		label, direct = l, !unplayable
	} else {
		// No profile: the user agent decides, through the
		// Phase 2ax guard itself — a browser gets the
		// guard's verdict, any other client direct play.
		l, unplayable := browserUnplayable(r.UserAgent(), it, src)
		label, direct = l, !unplayable
	}
	// A probed bitrate over the cap answers as a
	// transcode (Jellyfin's BitrateLimit reason), even
	// for a source the client could otherwise play.
	if direct && bitrateCap > 0 && src.Bitrate > bitrateCap {
		log.Printf("gofin: playback decision for %s: Transcode (reason: BitrateLimit — source bitrate %d exceeds the client's cap %d)", it.ID, src.Bitrate, bitrateCap)
		direct = false
	}
	if req.EnableDirectPlay != nil && !*req.EnableDirectPlay {
		direct = false
	}

	transcoding := s.settings().TranscodingEnabled &&
		(req.EnableTranscoding == nil || *req.EnableTranscoding) &&
		(profile == nil || profile.videoTranscodingProfile() != nil)

	out.SupportsDirectPlay = direct
	out.SupportsDirectStream = direct && (req.EnableDirectStream == nil || *req.EnableDirectStream)
	out.SupportsTranscoding = transcoding

	if !direct && transcoding {
		tp := profile.videoTranscodingProfile()
		if tp != nil && strings.EqualFold(tp.Protocol, "hls") {
			container := tp.Container
			if container == "" {
				container = "ts"
			}
			out.TranscodingContainer = container
			out.TranscodingSubProtocol = "hls"
			out.TranscodingUrl = "/Videos/" + it.ID + "/master.m3u8?mediaSourceId=" + src.ID + "&PlaySessionId=" + sessionID
		} else {
			// GoFin's proven progressive path: the same
			// static=false stream the web player's fallback
			// and the 2ax guard serve.
			out.TranscodingContainer = "mp4"
			out.TranscodingSubProtocol = "http"
			out.TranscodingUrl = "/Videos/" + it.ID + "/stream.mp4?static=false&mediaSourceId=" + src.ID + "&PlaySessionId=" + sessionID
		}
		log.Printf("gofin: playback decision for %s: Transcode (reason: PlaybackInfo negotiation — %s via %s)", it.ID, label, out.TranscodingSubProtocol)
	} else if direct {
		log.Printf("gofin: playback decision for %s: DirectPlay (reason: PlaybackInfo negotiation — %s)", it.ID, label)
	}
	return out
}
