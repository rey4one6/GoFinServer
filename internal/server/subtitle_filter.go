package server

import (
	"strings"

	"gofin/internal/model"
)

// English-alone subtitles (Dec 5, 2026): the CC
// menu shows English and nothing else. The filter is presentational: it runs where
// the server hands stream lists to clients, so every face
// and every future arrival gets the same treatment with
// the files and the catalog untouched. A library census the
// same day found every subtitled item carries an eng/en
// track, so nothing is orphaned by the cut.
//
// v0.105 filtered PlaybackInfo and the HLS subtitle
// renditions — but the faces build their CC and subtitle
// menus from the ITEM DTO's MediaSources, which went out
// unfiltered (proven on the set the same day: one show's
// S01E01 DTO carried 38 subtitle streams while its
// PlaybackInfo carried 2). v0.106 adds the third surface:
// itemEnglishOnly runs inside itemServed, the enrichment
// chain every item answer flows through, so the DTO itself
// is English-alone on every endpoint that serves one.

// isEnglishSubtitle reports whether a subtitle stream is
// tagged English (ISO 639 "eng"/"en", any case). Untagged
// tracks are not English for this purpose: in this library
// they only ever ride beside a tagged English track.
func isEnglishSubtitle(st model.MediaStream) bool {
	if st.Type != "Subtitle" {
		return false
	}
	return strings.EqualFold(st.Language, "eng") || strings.EqualFold(st.Language, "en")
}

// englishOnlyStreams returns the stream list with every
// non-English subtitle stream removed. Video and audio
// streams pass through untouched, in order, and each kept
// stream keeps its true Index (the subtitle routes key on
// it).
func englishOnlyStreams(streams []model.MediaStream) []model.MediaStream {
	out := make([]model.MediaStream, 0, len(streams))
	for _, st := range streams {
		if st.Type == "Subtitle" && !isEnglishSubtitle(st) {
			continue
		}
		out = append(out, st)
	}
	return out
}

// itemEnglishOnly returns a copy of the item whose media
// sources carry English subtitles alone (englishOnlyStreams
// per source). The catalog item is never mutated: the item,
// the sources slice and every stream slice are rebuilt.
func itemEnglishOnly(it *model.Item) *model.Item {
	if it == nil || len(it.MediaSources) == 0 {
		return it
	}
	out := *it
	srcs := make([]model.MediaSource, len(it.MediaSources))
	for i, src := range it.MediaSources {
		cp := src
		cp.MediaStreams = englishOnlyStreams(src.MediaStreams)
		srcs[i] = cp
	}
	out.MediaSources = srcs
	return &out
}
