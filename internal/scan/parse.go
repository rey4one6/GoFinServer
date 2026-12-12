// Package scan implements GoFin's library scanning and filename parsing.
//
// The parsing rules are a port of Jellyfin's Emby.Naming behaviour
// (see reference/notes/naming-scanning.md), re-implemented in Go from
// the documented rules — no C# code copied. In outline, matching
// Jellyfin's VideoResolver / EpisodeResolver:
//
//   - A file is a video iff its extension is in the video extension set.
//   - Episode expressions are tried in order, first success wins.
//   - Movie titles go through CleanDateTime (year extraction) then
//     CleanString (junk-tag cutting); series names additionally get
//     dot/underscore -> space treatment.
//   - Samples and extras (trailers etc.) are excluded from the catalog.
package scan

import (
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// VideoExtensions mirrors Jellyfin's NamingOptions.VideoFileExtensions
// (the commonly used subset plus the disc-image/stub forms).
var VideoExtensions = map[string]bool{
	".mkv": true, ".mp4": true, ".avi": true, ".mov": true, ".wmv": true,
	".flv": true, ".webm": true, ".mpg": true, ".mpeg": true, ".m4v": true,
	".ts": true, ".m2ts": true, ".mts": true, ".vob": true, ".ifo": true,
	".iso": true, ".img": true, ".ogv": true, ".3gp": true, ".asf": true,
	".rm": true, ".rmvb": true, ".divx": true, ".f4v": true, ".swf": true,
	".strm": true,
}

// IsVideoFile reports whether path has a video extension (case-insensitive).
func IsVideoFile(path string) bool {
	return VideoExtensions[strings.ToLower(filepath.Ext(path))]
}

// junkTags are the release-tag tokens Jellyfin's CleanString cuts at:
// the first separator-delimited occurrence ends the title.
var junkTags = []string{
	"480p", "576p", "720p", "1080p", "1080i", "2160p", "4k", "8k", "uhd",
	"bluray", "blu-ray", "bdrip", "brrip", "web-dl", "webdl", "webrip", "web",
	"dvdrip", "dvdscr", "hdtv", "hdrip", "cam", "ts", "tc", "r5",
	"x264", "x265", "h264", "h265", "hevc", "avc", "xvid", "divx",
	"hdr", "hdr10", "dolby", "dovi", "remux", "proper", "repack",
	"aac", "ac3", "dts", "truehd", "atmos", "flac", "mp3",
	"extended", "uncut", "unrated", "internal", "limited",
	"yify", "rarbg", "ettv", "fgt", "galaxyrg",
}

var (
	// Year: first separator-delimited 19xx/20xx, per CleanDateTime.
	yearRe = regexp.MustCompile(`(?:^|[ ._,()\[\]-])((?:19|20)\d{2})(?:$|[ ._,()\[\]-])`)
	// Primary episode expression: S01E02, S01 E02, S01.E02, with an
	// optional multi-episode tail S01E02-E03 / S01E02E03.
	episodeSE = regexp.MustCompile(`(?i)S(\d{1,4})[ ._-]*E(\d{1,4})(?:[ ._-]*E(\d{1,4})|-(?:E)?(\d{1,4}))?`)
	// 1x02 style.
	episodeX = regexp.MustCompile(`(?i)(?:^|[ ._-])(\d{1,2})x(\d{1,4})(?:x(\d{1,4}))?`)
	// "Season 3 Episode 9" verbose style.
	episodeVerbose = regexp.MustCompile(`(?i)Season[ ._-]?(\d{1,4})[ ._-]*Episode[ ._-]?(\d{1,4})`)
	// Bare EP01 / E01 (season comes from context, defaulting to 1).
	episodeBareE = regexp.MustCompile(`(?i)(?:^|[ ._-])EP?(\d{1,4})(?:[ ._-]|$)`)
	// Season folder names.
	seasonFolderRe    = regexp.MustCompile(`(?i)^Season[ ._-]?(\d{1,4})$`)
	seasonFolderShort = regexp.MustCompile(`(?i)^S(\d{1,4})$`)
	trailingBracketRe = regexp.MustCompile(`\[[^\]]*\]\s*$`)
	leadingBracketRe  = regexp.MustCompile(`^\[[^\]]*\]\s*`)
	extraSuffixRe     = regexp.MustCompile(`(?i)[-._ ](trailer|sample|behindthescenes|deletedscene|featurette|interview|extra)$`)
	sampleWordRe      = regexp.MustCompile(`(?i)\bsample\b`)
)

// CleanDateTime extracts the production year: the first
// separator-delimited 19xx/20xx token. The text before it is the name.
// Mirrors Jellyfin's CleanDateTime.
func CleanDateTime(s string) (name string, year int) {
	loc := yearRe.FindStringSubmatchIndex(s)
	if loc == nil {
		return s, 0
	}
	y, err := strconv.Atoi(s[loc[2]:loc[3]])
	if err != nil {
		return s, 0
	}
	// Reject if the year is really part of a yyyy.MM.dd style date:
	// Jellyfin guards against by-date episode names here.
	rest := s[loc[3]:]
	if len(rest) > 0 && rest[0] >= '0' && rest[0] <= '9' {
		return s, 0
	}
	name = strings.Trim(s[:loc[0]], " ._-()[]")
	return name, y
}

// CleanString cuts a raw filename at the first junk tag, strips
// bracket groups and extra suffixes. Mirrors Jellyfin's CleanString.
func CleanString(s string) string {
	// Strip trailing [...] groups and a leading [Group] tag.
	s = trailingBracketRe.ReplaceAllString(strings.TrimSpace(s), "")
	s = leadingBracketRe.ReplaceAllString(strings.TrimSpace(s), "")
	s = strings.TrimSpace(s)

	// Cut at the first separator-delimited junk tag; everything
	// after the tag is dropped, as in Jellyfin.
	lower := strings.ToLower(s)
	for _, tag := range junkTags {
		idx := indexDelimited(lower, tag)
		if idx > 0 {
			s = s[:idx]
			lower = lower[:idx]
		}
	}
	// Strip extra suffixes (-trailer, -sample, ...).
	if loc := extraSuffixRe.FindStringIndex(s); loc != nil {
		s = s[:loc[0]]
	}
	return strings.Trim(s, " ._-()[]")
}

// indexDelimited finds tag in s where it is bounded by separators
// (or string edges). Returns -1 if not found.
func indexDelimited(s, tag string) int {
	isSep := func(c byte) bool {
		switch c {
		case ' ', '.', '_', '-', '(', ')', '[', ']':
			return true
		}
		return false
	}
	for i := 0; i+len(tag) <= len(s); i++ {
		if s[i:i+len(tag)] != tag {
			continue
		}
		if i > 0 && !isSep(s[i-1]) {
			continue
		}
		if j := i + len(tag); j < len(s) && !isSep(s[j]) {
			continue
		}
		return i
	}
	return -1
}

// CleanTitle produces a display title from a raw name fragment:
// CleanString, then (for series/folder names) dot/underscore runs
// become spaces, per Jellyfin's series-name handling.
func CleanTitle(raw string, seriesStyle bool) string {
	name, _ := CleanDateTime(raw)
	name = CleanString(name)
	if seriesStyle {
		name = strings.Map(func(r rune) rune {
			if r == '.' || r == '_' {
				return ' '
			}
			return r
		}, name)
	}
	return strings.Join(strings.Fields(name), " ")
}

// EpisodeInfo is the result of parsing an episode filename,
// mirroring Jellyfin's EpisodeInfo.
type EpisodeInfo struct {
	SeriesName    string
	SeasonNumber  int // -1 if unknown
	EpisodeNumber int // -1 if unknown
	EpisodeEnd    int // -1 if not a multi-episode file
	IsEpisode     bool
}

// ParseEpisode tries Jellyfin's episode expressions in order against
// a filename (without directory). First success wins.
func ParseEpisode(filename string) EpisodeInfo {
	base := strings.TrimSuffix(filename, filepath.Ext(filename))

	if m := episodeSE.FindStringSubmatchIndex(base); m != nil {
		season, _ := strconv.Atoi(base[m[2]:m[3]])
		ep, _ := strconv.Atoi(base[m[4]:m[5]])
		end := -1
		// Multi-episode tail: group 3 (E03 form) or group 4 (-03 form).
		for _, g := range []int{6, 8} {
			if m[g] >= 0 {
				if v, err := strconv.Atoi(base[m[g]:m[g+1]]); err == nil && v > ep {
					end = v
				}
			}
		}
		return EpisodeInfo{
			SeriesName:    CleanTitle(base[:m[0]], true),
			SeasonNumber:  season,
			EpisodeNumber: ep,
			EpisodeEnd:    end,
			IsEpisode:     true,
		}
	}
	if m := episodeVerbose.FindStringSubmatchIndex(base); m != nil {
		season, _ := strconv.Atoi(base[m[2]:m[3]])
		ep, _ := strconv.Atoi(base[m[4]:m[5]])
		return EpisodeInfo{
			SeriesName:    CleanTitle(base[:m[0]], true),
			SeasonNumber:  season,
			EpisodeNumber: ep,
			EpisodeEnd:    -1,
			IsEpisode:     true,
		}
	}
	if m := episodeX.FindStringSubmatchIndex(base); m != nil {
		season, _ := strconv.Atoi(base[m[2]:m[3]])
		ep, _ := strconv.Atoi(base[m[4]:m[5]])
		// Guard: 1920x1080 is a resolution, not S1920E1080. Jellyfin
		// rejects implausible season numbers the same way.
		if season <= 99 && ep <= 999 {
			end := -1
			if m[6] >= 0 {
				if v, err := strconv.Atoi(base[m[6]:m[7]]); err == nil && v > ep {
					end = v
				}
			}
			return EpisodeInfo{
				SeriesName:    CleanTitle(base[:m[0]], true),
				SeasonNumber:  season,
				EpisodeNumber: ep,
				EpisodeEnd:    end,
				IsEpisode:     true,
			}
		}
	}
	if m := episodeBareE.FindStringSubmatchIndex(base); m != nil {
		ep, _ := strconv.Atoi(base[m[2]:m[3]])
		// Guard against resolutions like "1080" being read as an
		// episode: bare numbers above 999 are not episodes.
		if ep <= 999 {
			return EpisodeInfo{
				SeriesName:    CleanTitle(base[:m[0]], true),
				SeasonNumber:  -1,
				EpisodeNumber: ep,
				EpisodeEnd:    -1,
				IsEpisode:     true,
			}
		}
	}
	return EpisodeInfo{SeasonNumber: -1, EpisodeNumber: -1, EpisodeEnd: -1}
}

// ParseSeasonFolder returns the season number for a folder name
// ("Season 2" -> 2, "Specials" -> 0, "S03" -> 3), or -1 if the
// folder is not a season folder. Mirrors Jellyfin's season parsing.
func ParseSeasonFolder(name string) int {
	trimmed := strings.TrimSpace(name)
	switch strings.ToLower(trimmed) {
	case "specials", "extras":
		return 0
	}
	if m := seasonFolderRe.FindStringSubmatch(trimmed); m != nil {
		n, _ := strconv.Atoi(m[1])
		return n
	}
	if m := seasonFolderShort.FindStringSubmatch(trimmed); m != nil {
		n, _ := strconv.Atoi(m[1])
		return n
	}
	return -1
}

// IsExtra reports whether a filename is an extra (trailer, sample,
// featurette...) per Jellyfin's extra rules. Extras and samples are
// excluded from the Phase 1 catalog.
func IsExtra(filename string) bool {
	base := strings.TrimSuffix(filename, filepath.Ext(filename))
	if sampleWordRe.MatchString(base) {
		return true
	}
	if strings.HasSuffix(strings.ToLower(base), "trailer") {
		return true
	}
	return extraSuffixRe.MatchString(base)
}

// ParseMovieTitle extracts a movie title and year from a filename or
// folder name: CleanDateTime then CleanString, as in VideoResolver.
func ParseMovieTitle(raw string) (title string, year int) {
	name, year := CleanDateTime(raw)
	name = CleanString(name)
	// Movie file names commonly use dots as separators; Jellyfin's
	// resolver keeps them in the raw name, but a display title reads
	// better spaced. We normalise separators to spaces for display.
	name = strings.Map(func(r rune) rune {
		if r == '.' || r == '_' {
			return ' '
		}
		return r
	}, name)
	return strings.Join(strings.Fields(name), " "), year
}
