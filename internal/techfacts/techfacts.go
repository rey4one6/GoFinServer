// Package techfacts probes an item's media file for the
// tech facts the under-poster badge row prints (Phase
// 2cr, WO 052): the video codec's proper name, the
// resolution tier, the audio tier and the channel layout.
//
// The facts are stream truth, like chapters: they live in
// the file, not in anything the scan records (the scan's
// stream list carries no profile, and the audio tier —
// Atmos above all — is a profile fact). So they are
// probed on demand, ffprobe -show_streams the first time
// an item is served, and cached in memory keyed by file
// path + modtime, the chapters.go shape. A replaced file
// re-probes; a failed probe answers nil and is cached the
// same way — no facts is an honest answer, never an
// error, and the faces simply draw no badge row.
//
// The tier ladder never fakes a tier the probe cannot
// support. Atmos is claimed only on ffprobe's own
// evidence: an eac3 or truehd stream whose profile names
// Atmos ("Dolby Digital Plus + Dolby Atmos", "Dolby
// TrueHD + Dolby Atmos" — what ffprobe 8.1 reports for
// JOC and TrueHD-Atmos streams, verified against the
// house library). Everything else falls to the highest
// tier its codec + profile honestly names.
package techfacts

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"sort"
	"strings"
	"sync"
	"time"

	"gofin/internal/catalog"
	"gofin/internal/model"
)

// Audio tier slugs (model.TechInfo.AudioTier values).
const (
	TierAtmos            = "Atmos"
	TierDolbyDigitalPlus = "DolbyDigitalPlus"
	TierDolbyDigital     = "DolbyDigital"
	TierDTSHD            = "DTSHD"
	TierDTS              = "DTS"
)

// Audio family slugs (model.TechInfo.AudioFamily
// values) — the badge row's unit under the WO 052
// symbol standard: one mark per family, never a tier
// lockup.
const (
	FamilyDolby = "Dolby"
	FamilyDTS   = "DTS"
)

// AudioFamilyLabel maps an audio codec to its badge
// family. Every Dolby codec is the Dolby family —
// plain TrueHD included, though the tier ladder names
// no tier for it: the family is a codec fact, not a
// tier fact.
func AudioFamilyLabel(codec string) string {
	switch strings.ToLower(codec) {
	case "eac3", "ac3", "truehd":
		return FamilyDolby
	case "dts":
		return FamilyDTS
	}
	return ""
}

// AudioFamilyOf reads a TechInfo's badge family: the
// probed family when present, else the family its
// tier belongs to (a named tier is family evidence on
// its own).
func AudioFamilyOf(ti *model.TechInfo) string {
	if ti == nil {
		return ""
	}
	if ti.AudioFamily != "" {
		return ti.AudioFamily
	}
	switch ti.AudioTier {
	case TierAtmos, TierDolbyDigitalPlus, TierDolbyDigital:
		return FamilyDolby
	case TierDTSHD, TierDTS:
		return FamilyDTS
	}
	return ""
}

var (
	ffprobeOnce sync.Once
	ffprobePath string
)

// ffprobe resolves the ffprobe binary once; empty means
// unavailable, and every probe then answers nil.
func ffprobe() string {
	ffprobeOnce.Do(func() {
		if p, err := exec.LookPath("ffprobe"); err == nil {
			ffprobePath = p
		}
	})
	return ffprobePath
}

// ProbeFunc, when set, replaces the ffprobe probe — the
// test seam, nil in production (the chapterProbeHook
// shape).
var ProbeFunc func(path string) *model.TechInfo

type cacheEntry struct {
	modTime time.Time
	info    *model.TechInfo
}

var (
	cacheMu sync.Mutex
	cache   = map[string]cacheEntry{}
)

// Stream is one ffprobe -show_streams entry, the subset
// the facts are read from.
type Stream struct {
	CodecType  string `json:"codec_type"`
	CodecName  string `json:"codec_name"`
	Profile    string `json:"profile"`
	Width      int    `json:"width"`
	Height     int    `json:"height"`
	Channels   int    `json:"channels"`
	Dispositon struct {
		Default     int `json:"default"`
		AttachedPic int `json:"attached_pic"`
	} `json:"disposition"`
}

// VideoCodecLabel names a video codec the way the badge
// row prints it: the proper name, never a build's name
// (HEVC, not x265; AVC, not x264/H.264).
func VideoCodecLabel(codec string) string {
	switch strings.ToLower(codec) {
	case "hevc":
		return "HEVC"
	case "h264":
		return "AVC"
	case "av1":
		return "AV1"
	case "vp9":
		return "VP9"
	case "vp8":
		return "VP8"
	case "mpeg2video":
		return "MPEG-2"
	case "mpeg4":
		return "MPEG-4"
	case "vc1":
		return "VC1"
	case "":
		return ""
	}
	return strings.ToUpper(codec)
}

// ResolutionLabel tiers a frame: 4K on either axis's 4K
// evidence (a scope crop of a 2160 master stands 1608
// tall but 3840 wide — the width leg carries it), HD from
// 700 tall, else SD.
func ResolutionLabel(width, height int) string {
	switch {
	case height >= 2000 || width >= 3800:
		return "4K"
	case height >= 700:
		return "HD"
	case height > 0 || width > 0:
		return "SD"
	}
	return ""
}

// AudioTierLabel maps a codec + profile to the badge
// row's audio tier ("" = no logo). Atmos needs the
// profile's own word — a codec alone never claims it.
func AudioTierLabel(codec, profile string) string {
	codec = strings.ToLower(codec)
	switch codec {
	case "eac3", "truehd":
		if strings.Contains(profile, "Atmos") {
			return TierAtmos
		}
		if codec == "eac3" {
			return TierDolbyDigitalPlus
		}
		return "" // plain TrueHD: no logo the ladder names
	case "ac3":
		return TierDolbyDigital
	case "dts":
		if strings.HasPrefix(profile, "DTS-HD") {
			return TierDTSHD
		}
		return TierDTS
	}
	return ""
}

// ChannelsLabel names a channel count the way players
// print it; counts the table does not name print nothing.
func ChannelsLabel(channels int) string {
	switch channels {
	case 8:
		return "7.1"
	case 6:
		return "5.1"
	case 2:
		return "2.0"
	case 1:
		return "1.0"
	}
	return ""
}

// InfoFromStreams maps probed streams to display facts:
// the first real video stream (an attached cover picture
// is not the video) and the default audio stream (the
// flagged one, else the first — the player's own rule).
// Nil when neither stream proves anything.
func InfoFromStreams(streams []Stream) *model.TechInfo {
	var video, audio *Stream
	for i := range streams {
		st := &streams[i]
		switch st.CodecType {
		case "video":
			if video == nil && st.Dispositon.AttachedPic != 1 {
				video = st
			}
		case "audio":
			if audio == nil || (st.Dispositon.Default == 1 && audio.Dispositon.Default != 1) {
				audio = st
			}
		}
	}
	info := &model.TechInfo{}
	if video != nil {
		info.VideoCodec = VideoCodecLabel(video.CodecName)
		info.Resolution = ResolutionLabel(video.Width, video.Height)
	}
	if audio != nil {
		info.AudioTier = AudioTierLabel(audio.CodecName, audio.Profile)
		info.AudioFamily = AudioFamilyLabel(audio.CodecName)
		info.Channels = ChannelsLabel(audio.Channels)
	}
	if info.VideoCodec == "" && info.Resolution == "" && info.AudioTier == "" && info.AudioFamily == "" && info.Channels == "" {
		return nil
	}
	return info
}

// probeFile runs ffprobe -show_streams on one file and
// maps the answer. Errors are swallowed whole: no facts
// is a complete answer.
func probeFile(path string) *model.TechInfo {
	bin := ffprobe()
	if bin == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin,
		"-v", "quiet", "-print_format", "json",
		"-show_streams", path)
	out, err := cmd.Output()
	if err != nil {
		return nil
	}
	var parsed struct {
		Streams []Stream `json:"streams"`
	}
	if err := json.Unmarshal(out, &parsed); err != nil {
		return nil
	}
	return InfoFromStreams(parsed.Streams)
}

// probe returns the file's facts, cached by path +
// modtime.
func probe(path string) *model.TechInfo {
	fi, err := os.Stat(path)
	if err != nil {
		return nil
	}
	modTime := fi.ModTime()
	cacheMu.Lock()
	if ent, ok := cache[path]; ok && ent.modTime.Equal(modTime) {
		info := ent.info
		cacheMu.Unlock()
		return info
	}
	cacheMu.Unlock()

	probeFn := probeFile
	if ProbeFunc != nil {
		probeFn = ProbeFunc
	}
	info := probeFn(path)

	cacheMu.Lock()
	cache[path] = cacheEntry{modTime: modTime, info: info}
	cacheMu.Unlock()
	return info
}

// playableFilePath returns the item's own playable local
// file (the chapters.go rule): the first File-protocol
// media source's path, falling back to the item's own
// path for video items that carry one.
func playableFilePath(it *model.Item) string {
	for _, src := range it.MediaSources {
		if src.Protocol == "File" && src.Path != "" {
			return src.Path
		}
	}
	if it.MediaType == "Video" {
		return it.Path
	}
	return ""
}

func indexOr(v *int, missing int) int {
	if v == nil {
		return missing
	}
	return *v
}

// firstEpisodeFile finds the file a folder item's facts
// are read from: its first episode's file — the lowest
// season, then the lowest episode, that carries one.
func firstEpisodeFile(store *catalog.Store, it *model.Item) string {
	if store == nil {
		return ""
	}
	var eps []*model.Item
	switch it.Type {
	case model.KindSeason:
		eps = store.Query(catalog.Query{ParentID: it.ID, IncludeItemTypes: []string{model.KindEpisode}}).Items
	case model.KindSeries:
		eps = store.Query(catalog.Query{ParentID: it.ID, Recursive: true, IncludeItemTypes: []string{model.KindEpisode}}).Items
	default:
		return ""
	}
	sort.SliceStable(eps, func(i, j int) bool {
		si, sj := indexOr(eps[i].ParentIndexNumber, 1<<30), indexOr(eps[j].ParentIndexNumber, 1<<30)
		if si != sj {
			return si < sj
		}
		return indexOr(eps[i].IndexNumber, 1<<30) < indexOr(eps[j].IndexNumber, 1<<30)
	})
	for _, ep := range eps {
		if p := playableFilePath(ep); p != "" {
			return p
		}
	}
	return ""
}

// ForItem returns the item's tech facts: from its own
// file for playable items, from its first episode's file
// for series and seasons. Nil when nothing can be
// proved.
func ForItem(store *catalog.Store, it *model.Item) *model.TechInfo {
	if it == nil {
		return nil
	}
	path := playableFilePath(it)
	if path == "" {
		path = firstEpisodeFile(store, it)
	}
	if path == "" {
		return nil
	}
	return probe(path)
}

// Attach returns the item to serve: the item itself when
// no facts can be proved (no copy is made), else a copy
// carrying them. The stored item is never mutated — the
// facts live on DTO copies only, like chapters.
func Attach(store *catalog.Store, it *model.Item) *model.Item {
	info := ForItem(store, it)
	if info == nil {
		return it
	}
	out := *it
	out.TechInfo = info
	return &out
}
