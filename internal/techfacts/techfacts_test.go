package techfacts

import (
	"os"
	"path/filepath"
	"testing"

	"gofin/internal/catalog"
	"gofin/internal/model"
)

// Phase 2cr (WO 052) — the badge facts. The fixtures are
// ffprobe -show_streams shapes as ffprobe 8.1 actually
// reports them against the house library (measured on VM
// 113): the Atmos profiles are ffprobe's own strings —
// "Dolby Digital Plus + Dolby Atmos" for an E-AC-3 JOC
// stream (a test film's default audio), "Dolby
// TrueHD + Dolby Atmos" for the Spider-Verse TrueHD
// streams.

func stream(codecType, codec, profile string, w, h, ch, def, pic int) Stream {
	var s Stream
	s.CodecType = codecType
	s.CodecName = codec
	s.Profile = profile
	s.Width = w
	s.Height = h
	s.Channels = ch
	s.Dispositon.Default = def
	s.Dispositon.AttachedPic = pic
	return s
}

func TestInfoFromStreamsTiers(t *testing.T) {
	video := stream("video", "hevc", "Main 10", 3840, 2160, 0, 1, 0)
	cases := []struct {
		name  string
		audio Stream
		tier  string
		ch    string
		fam   string
	}{
		{"eac3 atmos (test film)", stream("audio", "eac3", "Dolby Digital Plus + Dolby Atmos", 0, 0, 6, 1, 0), TierAtmos, "5.1", FamilyDolby},
		{"truehd atmos (Spider-Verse)", stream("audio", "truehd", "Dolby TrueHD + Dolby Atmos", 0, 0, 8, 1, 0), TierAtmos, "7.1", FamilyDolby},
		{"eac3 plain", stream("audio", "eac3", "", 0, 0, 6, 1, 0), TierDolbyDigitalPlus, "5.1", FamilyDolby},
		{"ac3 (We Own This City)", stream("audio", "ac3", "", 0, 0, 6, 1, 0), TierDolbyDigital, "5.1", FamilyDolby},
		{"dts-hd ma", stream("audio", "dts", "DTS-HD MA", 0, 0, 8, 1, 0), TierDTSHD, "7.1", FamilyDTS},
		{"dts-hd hra", stream("audio", "dts", "DTS-HD HRA", 0, 0, 6, 1, 0), TierDTSHD, "5.1", FamilyDTS},
		{"dts plain", stream("audio", "dts", "DTS", 0, 0, 6, 1, 0), TierDTS, "5.1", FamilyDTS},
		{"aac stereo (MobLand)", stream("audio", "aac", "HE-AAC", 0, 0, 2, 1, 0), "", "2.0", ""},
		{"aac 5.1", stream("audio", "aac", "LC", 0, 0, 6, 1, 0), "", "5.1", ""},
		{"truehd plain — no tier the ladder names, still Dolby family", stream("audio", "truehd", "", 0, 0, 8, 1, 0), "", "7.1", FamilyDolby},
		{"flac", stream("audio", "flac", "", 0, 0, 2, 1, 0), "", "2.0", ""},
	}
	for _, c := range cases {
		info := InfoFromStreams([]Stream{video, c.audio})
		if info == nil {
			t.Fatalf("%s: nil info", c.name)
		}
		if info.AudioTier != c.tier || info.Channels != c.ch {
			t.Errorf("%s: tier/channels = %q/%q, want %q/%q", c.name, info.AudioTier, info.Channels, c.tier, c.ch)
		}
		if info.AudioFamily != c.fam {
			t.Errorf("%s: family = %q, want %q", c.name, info.AudioFamily, c.fam)
		}
		if got := AudioFamilyOf(info); got != c.fam {
			t.Errorf("%s: AudioFamilyOf = %q, want %q", c.name, got, c.fam)
		}
		if info.VideoCodec != "HEVC" || info.Resolution != "4K" {
			t.Errorf("%s: video = %q/%q, want HEVC/4K", c.name, info.VideoCodec, info.Resolution)
		}
	}
}

func TestResolutionLabel(t *testing.T) {
	cases := []struct {
		w, h int
		want string
	}{
		{3840, 2160, "4K"},
		{3840, 1608, "4K"}, // scope crop: the width leg carries it
		{1920, 2160, "4K"}, // height leg alone
		{3840, 1920, "4K"}, // a measured 4K frame
		{1920, 1080, "HD"},
		{1416, 1080, "HD"},
		{1920, 800, "HD"},
		{720, 576, "SD"}, // Kipper / Maisy PAL frames
		{640, 480, "SD"},
		{0, 0, ""},
	}
	for _, c := range cases {
		if got := ResolutionLabel(c.w, c.h); got != c.want {
			t.Errorf("ResolutionLabel(%d,%d) = %q, want %q", c.w, c.h, got, c.want)
		}
	}
}

func TestVideoCodecLabel(t *testing.T) {
	cases := map[string]string{
		"hevc": "HEVC", "h264": "AVC", "av1": "AV1", "vp9": "VP9",
		"mpeg2video": "MPEG-2", "mpeg4": "MPEG-4", "vc1": "VC1", "": "",
	}
	for in, want := range cases {
		if got := VideoCodecLabel(in); got != want {
			t.Errorf("VideoCodecLabel(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestChannelsLabel(t *testing.T) {
	cases := map[int]string{8: "7.1", 6: "5.1", 2: "2.0", 1: "1.0", 0: "", 3: "", 7: ""}
	for in, want := range cases {
		if got := ChannelsLabel(in); got != want {
			t.Errorf("ChannelsLabel(%d) = %q, want %q", in, got, want)
		}
	}
}

// The default audio stream is the flagged one, not the
// first: a commentary track listed first must not name
// the item's tier.
func TestDefaultAudioSelection(t *testing.T) {
	streams := []Stream{
		stream("video", "h264", "High", 1920, 1080, 0, 1, 0),
		stream("audio", "aac", "LC", 0, 0, 2, 0, 0),                                // commentary, not default
		stream("audio", "eac3", "Dolby Digital Plus + Dolby Atmos", 0, 0, 6, 1, 0), // the default
		stream("audio", "ac3", "", 0, 0, 6, 0, 0),                                  // a later dub
	}
	info := InfoFromStreams(streams)
	if info == nil || info.AudioTier != TierAtmos || info.Channels != "5.1" {
		t.Fatalf("info = %+v, want Atmos/5.1 from the default stream", info)
	}
	if info.VideoCodec != "AVC" || info.Resolution != "HD" {
		t.Fatalf("video = %q/%q, want AVC/HD", info.VideoCodec, info.Resolution)
	}
}

// An attached cover picture rides as a video stream in
// some containers; it is not the item's video.
func TestAttachedPicSkipped(t *testing.T) {
	streams := []Stream{
		stream("video", "mjpeg", "", 500, 750, 0, 0, 1),
		stream("video", "hevc", "Main 10", 3840, 2160, 0, 1, 0),
		stream("audio", "aac", "LC", 0, 0, 2, 1, 0),
	}
	info := InfoFromStreams(streams)
	if info == nil || info.VideoCodec != "HEVC" || info.Resolution != "4K" {
		t.Fatalf("info = %+v, want HEVC/4K (attached pic skipped)", info)
	}
}

func TestNoStreamsNoFacts(t *testing.T) {
	if info := InfoFromStreams(nil); info != nil {
		t.Fatalf("info = %+v, want nil", info)
	}
	if info := InfoFromStreams([]Stream{stream("subtitle", "subrip", "", 0, 0, 0, 0, 0)}); info != nil {
		t.Fatalf("info = %+v, want nil for subtitle-only", info)
	}
}

// ForItem through a real store: a movie reads its own
// file; a series and a season read their FIRST episode's
// file (lowest season, then lowest episode).
func TestForItemFileResolution(t *testing.T) {
	dir := t.TempDir()
	mk := func(name string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	movieFile := mk("movie.mkv")
	ep102File := mk("s01e02.mkv")
	ep201File := mk("s02e01.mkv")
	ep101File := mk("s01e01.mkv")

	one, two := 1, 2
	series := &model.Item{ID: "series", Name: "S", Type: model.KindSeries, IsFolder: true}
	season1 := &model.Item{ID: "season1", Name: "Season 1", Type: model.KindSeason, ParentID: "series", IndexNumber: &one, IsFolder: true}
	season2 := &model.Item{ID: "season2", Name: "Season 2", Type: model.KindSeason, ParentID: "series", IndexNumber: &two, IsFolder: true}
	ep := func(id string, season *model.Item, sn, en int, file string) *model.Item {
		s, e := sn, en
		return &model.Item{
			ID: id, Name: id, Type: model.KindEpisode, MediaType: "Video",
			ParentID: season.ID, SeriesID: "series", SeasonID: season.ID,
			ParentIndexNumber: &s, IndexNumber: &e,
			MediaSources: []model.MediaSource{{ID: id + "-src", Path: file, Protocol: "File"}},
		}
	}
	movie := &model.Item{
		ID: "movie", Name: "M", Type: model.KindMovie, MediaType: "Video",
		MediaSources: []model.MediaSource{{ID: "movie-src", Path: movieFile, Protocol: "File"}},
	}
	store := catalog.New("")
	err := store.Replace(nil, []*model.Item{
		series, season1, season2, movie,
		ep("ep201", season2, 2, 1, ep201File),
		ep("ep102", season1, 1, 2, ep102File),
		ep("ep101", season1, 1, 1, ep101File),
	})
	if err != nil {
		t.Fatal(err)
	}

	var probed []string
	old := ProbeFunc
	ProbeFunc = func(path string) *model.TechInfo {
		probed = append(probed, path)
		return &model.TechInfo{VideoCodec: "HEVC", Resolution: "4K", AudioTier: TierAtmos, Channels: "5.1"}
	}
	defer func() { ProbeFunc = old }()

	if info := ForItem(store, movie); info == nil || len(probed) != 1 || probed[0] != movieFile {
		t.Fatalf("movie: info=%+v probed=%v, want its own file", info, probed)
	}
	probed = nil
	if info := ForItem(store, series); info == nil || len(probed) != 1 || probed[0] != ep101File {
		t.Fatalf("series: info=%+v probed=%v, want first episode %s", info, probed, ep101File)
	}
	probed = nil
	if info := ForItem(store, season2); info == nil || len(probed) != 1 || probed[0] != ep201File {
		t.Fatalf("season2: info=%+v probed=%v, want %s", info, probed, ep201File)
	}

	// Attach copies; the stored item is never mutated.
	out := Attach(store, movie)
	if out == movie || out.TechInfo == nil || movie.TechInfo != nil {
		t.Fatalf("Attach: out=%p movie=%p out.Tech=%+v movie.Tech=%+v", out, movie, out.TechInfo, movie.TechInfo)
	}
}
