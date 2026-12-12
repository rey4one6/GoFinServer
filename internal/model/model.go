// Package model defines GoFin's item model.
//
// This mirrors Jellyfin's design (see reference/notes/item-model.md):
// a single flat item type discriminated by Kind (Jellyfin's BaseItem /
// BaseItemKind), libraries as items themselves (CollectionFolder),
// episodes carrying denormalised Series/Season links, deterministic
// IDs derived from MD5(kind + path), and runtimes stored in .NET-style
// ticks (10,000 ticks = 1 ms) exactly like Jellyfin's RunTimeTicks.
package model

import (
	"crypto/md5"
	"fmt"
	"sort"
	"strings"
	"time"
)

// Item kinds, mirroring Jellyfin's BaseItemKind names.
const (
	KindCollectionFolder = "CollectionFolder" // a library
	KindMovie            = "Movie"
	KindSeries           = "Series"
	KindSeason           = "Season"
	KindEpisode          = "Episode"
)

// Image types, mirroring Jellyfin's ImageType names.
const (
	ImagePrimary  = "Primary"
	ImageBackdrop = "Backdrop"
	ImageLogo     = "Logo"
	ImageThumb    = "Thumb"
	ImageBanner   = "Banner"
	ImageArt      = "Art"
)

// ImageRef is one image attached to an item: a local file path plus
// the cache-busting tag derived from it.
type ImageRef struct {
	Type  string `json:"Type"`
	Index int    `json:"Index"`
	Path  string `json:"Path"`
	Tag   string `json:"Tag"`
}

// Collection types, mirroring Jellyfin's CollectionType values.
const (
	CollectionMovies     = "movies"
	CollectionTVShows    = "tvshows"
	CollectionMixed      = "mixed"
	CollectionHomeVideos = "homevideos"
)

// MediaStream mirrors Jellyfin's MediaStream (Phase 1 subset).
type MediaStream struct {
	Type     string `json:"Type"` // Video, Audio, Subtitle, Data
	Index    int    `json:"Index"`
	Codec    string `json:"Codec,omitempty"`
	Language string `json:"Language,omitempty"`
	Width    int    `json:"Width,omitempty"`
	Height   int    `json:"Height,omitempty"`
	// RealFrameRate is the stream's frame rate (frames per
	// second), probed from ffprobe's r_frame_rate (falling
	// back to avg_frame_rate). Jellyfin's MediaStream carries
	// both rates; GoFin keeps the one the HLS master
	// playlist's FRAME-RATE and the H.264 level computation
	// consume (Phase 2w). Zero means unprobed.
	RealFrameRate float64 `json:"RealFrameRate,omitempty"`
	// ColorPrimaries / ColorTransfer / ColorSpace are the
	// stream's probed colour fields (ffprobe's
	// color_primaries / color_transfer / color_space),
	// mirroring Jellyfin's MediaStream colour properties.
	// They drive the Phase 2x HDR decision: a PQ
	// (smpte2084) or HLG (arib-std-b67) transfer marks the
	// stream HDR-tagged. Empty means unprobed.
	ColorPrimaries string `json:"ColorPrimaries,omitempty"`
	ColorTransfer  string `json:"ColorTransfer,omitempty"`
	ColorSpace     string `json:"ColorSpace,omitempty"`
	// HasHDRSideData records whether the stream's first
	// video frame carries HDR side data (a mastering
	// display or content light level entry in ffprobe's
	// frame side_data_list — where MKV HDR metadata lives;
	// Jellyfin's probe reads the first video frame for the
	// same reason). It is the Phase 2x line between a
	// genuinely HDR source (PQ/HLG pixels + side data:
	// tonemap) and a merely mis-tagged one (tags alone:
	// the pixels are already SDR-range and only the
	// declaration is forced).
	HasHDRSideData bool `json:"HasHDRSideData,omitempty"`
	Channels       int  `json:"Channels,omitempty"`
	BitRate        int  `json:"BitRate,omitempty"`
	IsDefault      bool `json:"IsDefault,omitempty"`
	// IsExternal marks a subtitle stream that lives in a
	// sidecar file beside the media file instead of inside
	// it (WO 071); Path is that file's path. Jellyfin's
	// MediaStream carries the same pair. Embedded streams
	// leave both unset.
	IsExternal bool   `json:"IsExternal,omitempty"`
	Path       string `json:"Path,omitempty"`
	// IsForced marks a forced subtitle track (the sidecar
	// filename's "forced" token); Title carries a variant
	// label the filename stated ("SDH" for .hi/.sdh files).
	IsForced bool   `json:"IsForced,omitempty"`
	Title    string `json:"Title,omitempty"`
}

// Person is one credit on an item, mirroring Jellyfin's
// BaseItemPerson: a name, the role played (or the job, for
// crew), and — when the metadata source carried one — the
// person's image URL. Phase 2aj added the field and the
// item page's rendering (names and pictures, no
// click-through); Phase 2al populates it from the real
// sources, mapped the way Jellyfin's own sources map
// them: NFO <actor>/<director>/<credits> elements at scan
// time, and TMDB credits (cast in billing order capped at
// the plugin's 15, aggregate cast preferred for series,
// episode guest stars under their own kind, crew kept to
// Director/Writer/Producer) in the refresher.
type Person struct {
	Name     string `json:"Name"`
	Role     string `json:"Role,omitempty"`
	Type     string `json:"Type,omitempty"` // "Actor", "Director", ... (Jellyfin's PersonType words)
	ImageURL string `json:"ImageUrl,omitempty"`
}

// Chapter mirrors Jellyfin's ChapterInfo (MediaBrowser.Model/
// Entities/ChapterInfo.cs): one chapter mark in a playable
// item's file, its start in ticks, plus the mark's title when
// the file carries one. Chapters are stream truth, not scan
// truth: the server probes them from the file on demand and
// serves them on the item DTO (Phase 2ci — the TV app's Skip
// Intro reads StartPositionTicks); the stored item never
// carries them, so they are neither scanned nor persisted.
type Chapter struct {
	StartPositionTicks int64  `json:"StartPositionTicks"`
	Name               string `json:"Name,omitempty"`
}

// TechInfo carries one item's display-ready tech facts
// (Phase 2cr, WO 052): the labels the under-poster badge
// row prints, already mapped from the probed streams by
// the techfacts package — the faces render, they never
// re-derive. AudioTier names the logo the row draws:
// "Atmos", "DolbyDigitalPlus", "DolbyDigital", "DTSHD" or
// "DTS"; empty means no logo (the channels then stand as
// the row's only audio fact). Every field is omitempty:
// an unprobed or streamless item carries nil TechInfo,
// and a partial probe carries only what it proved.
type TechInfo struct {
	VideoCodec string `json:"VideoCodec,omitempty"` // HEVC, AVC, AV1, …
	Resolution string `json:"Resolution,omitempty"` // 4K, HD, SD
	AudioTier  string `json:"AudioTier,omitempty"`  // Atmos, DolbyDigitalPlus, DolbyDigital, DTSHD, DTS
	AudioFamily string `json:"AudioFamily,omitempty"` // Dolby, DTS — the badge family (WO 052 symbol standard)
	Channels   string `json:"Channels,omitempty"`   // 7.1, 5.1, 2.0, 1.0
}

// MediaSource mirrors Jellyfin's MediaSourceInfo (Phase 1 subset).
// In Phase 1 every item has exactly one media source: its file.
type MediaSource struct {
	ID                   string        `json:"Id"`
	Path                 string        `json:"Path"`
	Protocol             string        `json:"Protocol"` // "File"
	Container            string        `json:"Container,omitempty"`
	Size                 int64         `json:"Size"`
	RunTimeTicks         int64         `json:"RunTimeTicks,omitempty"`
	Bitrate              int           `json:"Bitrate,omitempty"`
	SupportsDirectPlay   bool          `json:"SupportsDirectPlay"`
	SupportsDirectStream bool          `json:"SupportsDirectStream"`
	SupportsTranscoding  bool          `json:"SupportsTranscoding"`
	MediaStreams         []MediaStream `json:"MediaStreams,omitempty"`
}

// Item is GoFin's flat item, mirroring Jellyfin's BaseItem/BaseItemDto.
type Item struct {
	ID   string `json:"Id"`
	Name string `json:"Name"`
	Type string `json:"Type"` // one of the Kind* constants
	// MediaType is Jellyfin's coarse discriminator: "Video" for playable items.
	MediaType string `json:"MediaType,omitempty"`

	// Tree linkage (Jellyfin: ParentId + denormalised TV links).
	ParentID string `json:"ParentId,omitempty"`
	SeriesID string `json:"SeriesId,omitempty"`
	SeasonID string `json:"SeasonId,omitempty"`

	// SeriesName/SeasonName are denormalised like Jellyfin's Episode fields.
	SeriesName string `json:"SeriesName,omitempty"`
	SeasonName string `json:"SeasonName,omitempty"`

	// IndexNumber is the episode number for episodes, the season number
	// for seasons. ParentIndexNumber is the season number for episodes.
	// IndexNumberEnd is the last episode of a multi-episode file.
	IndexNumber       *int `json:"IndexNumber,omitempty"`
	ParentIndexNumber *int `json:"ParentIndexNumber,omitempty"`
	IndexNumberEnd    *int `json:"IndexNumberEnd,omitempty"`

	Path           string `json:"Path,omitempty"`
	Container      string `json:"Container,omitempty"`
	Size           int64  `json:"Size,omitempty"`
	ProductionYear int    `json:"ProductionYear,omitempty"`
	RunTimeTicks   int64  `json:"RunTimeTicks,omitempty"`
	Overview       string `json:"Overview,omitempty"`

	// Metadata + artwork (Phase 2c).
	People            []Person          `json:"People,omitempty"`
	Genres            []string          `json:"Genres,omitempty"`
	OfficialRating    string            `json:"OfficialRating,omitempty"`
	CommunityRating   float64           `json:"CommunityRating,omitempty"`
	PremiereDate      *time.Time        `json:"PremiereDate,omitempty"`
	ProviderIds       map[string]string `json:"ProviderIds,omitempty"`
	ImageTags         map[string]string `json:"ImageTags,omitempty"`
	BackdropImageTags []string          `json:"BackdropImageTags,omitempty"`
	Images            []ImageRef        `json:"Images,omitempty"`

	CollectionType string `json:"CollectionType,omitempty"` // libraries only
	IsFolder       bool   `json:"IsFolder"`
	ChildCount     int    `json:"ChildCount,omitempty"`

	MediaSources []MediaSource `json:"MediaSources,omitempty"`

	// Chapters is DTO-only (Phase 2ci): the server fills it
	// on the copies it serves, from an on-demand probe of
	// the item's file; the catalog's stored items leave it
	// empty.
	Chapters []Chapter `json:"Chapters,omitempty"`

	// CreditsStartTicks is the measured point where the
	// item's end credits begin (Phase 2df, WO 072 — the
	// Plex way: measure the tail once, store the point).
	// Zero means no credits point is known (unmeasured, or
	// measured and none found); clients that autoplay fall
	// back to the file's end. Unlike Chapters it is stored
	// on the item: the measurement is a background pass
	// over the file (black-frame analysis of the tail),
	// cached server-side by file identity and re-attached
	// after every rescan.
	CreditsStartTicks int64 `json:"CreditsStartTicks,omitempty"`

	// TechInfo is DTO-only (Phase 2cr, WO 052): the item's
	// tech facts for the under-poster badge row — the video
	// codec's proper name, the resolution tier, the audio
	// tier and the channel layout, all display-ready. Like
	// Chapters, the facts are stream truth: they are probed
	// from the file on demand (the techfacts package) and
	// served on copies; the catalog's stored items leave
	// the field nil. A series' or season's facts come from
	// its first episode's file.
	TechInfo *TechInfo `json:"TechInfo,omitempty"`

	DateCreated time.Time `json:"DateCreated,omitempty"`
}

// QueryResult mirrors Jellyfin's QueryResult<T> response wrapper.
type QueryResult struct {
	Items            []*Item `json:"Items"`
	TotalRecordCount int     `json:"TotalRecordCount"`
	StartIndex       int     `json:"StartIndex"`
}

// NewItemID reproduces Jellyfin's GetNewItemId: MD5 over
// (type name + key), where the key is the full path, lower-cased by
// default. Same path + kind => same ID across rescans; renaming a
// file creates a new item, exactly as in Jellyfin.
func NewItemID(kind, key string) string {
	sum := md5.Sum([]byte(kind + strings.ToLower(key)))
	// Format the 16 MD5 bytes as a GUID string, like Jellyfin's Guid.
	return fmt.Sprintf("%x-%x-%x-%x-%x", sum[0:4], sum[4:6], sum[6:8], sum[8:10], sum[10:16])
}

// TicksFromDuration converts a Go duration to .NET ticks
// (1 tick = 100 ns), the unit of Jellyfin's RunTimeTicks.
func TicksFromDuration(d time.Duration) int64 {
	return int64(d / 100) // time.Duration is ns; 1 tick = 100ns
}

// DurationFromTicks converts .NET ticks back to a Go duration.
func DurationFromTicks(ticks int64) time.Duration {
	return time.Duration(ticks) * 100
}

func IntPtr(i int) *int { return &i }

// NewImageTag derives a short cache-busting tag for an image file
// from its path, size and modification time: the first 16 hex chars
// of the MD5 of those values.
func NewImageTag(path string, size int64, modTime time.Time) string {
	sum := md5.Sum([]byte(fmt.Sprintf("%s|%d|%d", path, size, modTime.UnixNano())))
	return fmt.Sprintf("%x", sum)[:16]
}

// SetImages replaces the item's images and rebuilds the Jellyfin-style
// tag projections: ImageTags holds one tag per non-backdrop image type
// (the lowest-index image of each type), and BackdropImageTags holds
// the backdrop tags ordered by Index.
func (it *Item) SetImages(images []ImageRef) {
	it.Images = images
	it.ImageTags = nil
	it.BackdropImageTags = nil
	if len(images) == 0 {
		return
	}
	tags := map[string]string{}
	best := map[string]int{}
	var backdrops []ImageRef
	for _, img := range images {
		if strings.EqualFold(img.Type, ImageBackdrop) {
			backdrops = append(backdrops, img)
			continue
		}
		if cur, ok := best[img.Type]; !ok || img.Index < cur {
			best[img.Type] = img.Index
			tags[img.Type] = img.Tag
		}
	}
	if len(tags) > 0 {
		it.ImageTags = tags
	}
	sort.Slice(backdrops, func(i, j int) bool { return backdrops[i].Index < backdrops[j].Index })
	for _, b := range backdrops {
		it.BackdropImageTags = append(it.BackdropImageTags, b.Tag)
	}
}

// ImageByType returns the image of the given type at the given index.
// The type match is case-insensitive.
func (it *Item) ImageByType(imageType string, index int) (ImageRef, bool) {
	for _, img := range it.Images {
		if img.Index == index && strings.EqualFold(img.Type, imageType) {
			return img, true
		}
	}
	return ImageRef{}, false
}

// HasImage reports whether the item has any image of the given type
// (case-insensitive).
func (it *Item) HasImage(imageType string) bool {
	for _, img := range it.Images {
		if strings.EqualFold(img.Type, imageType) {
			return true
		}
	}
	return false
}
