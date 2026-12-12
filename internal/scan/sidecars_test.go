package scan

import (
	"os"
	"path/filepath"
	"testing"

	"gofin/internal/model"
)

func TestParseSidecar(t *testing.T) {
	base := "Show - S01E03 - Part Three WEBRip-1080p"
	cases := []struct {
		name   string
		lang   string
		forced bool
		sdh    bool
		ok     bool
	}{
		{"Show - S01E03 - Part Three WEBRip-1080p.en.srt", "eng", false, false, true},
		{"Show - S01E03 - Part Three WEBRip-1080p.eng.srt", "eng", false, false, true},
		{"Show - S01E03 - Part Three WEBRip-1080p.en.hi.srt", "eng", false, true, true},
		{"Show - S01E03 - Part Three WEBRip-1080p.en.forced.srt", "eng", true, false, true},
		{"Show - S01E03 - Part Three WEBRip-1080p.srt", "", false, false, true},
		{"Show - S01E03 - Part Three WEBRip-1080p.fr.vtt", "fre", false, false, true},
		{"Show - S01E03 - Part Three WEBRip-1080p.en.ass", "eng", false, false, true},
		{"Show - S01E03 - Part Three WEBRip-1080p.en.srt.bak", "", false, false, false},
		{"Other Show - S01E03.en.srt", "", false, false, false},
		{"Show - S01E03 - Part Three WEBRip-1080p-thumb.jpg", "", false, false, false},
	}
	for _, c := range cases {
		info, ok := parseSidecar(base, c.name)
		if ok != c.ok {
			t.Errorf("%s: ok=%v, want %v", c.name, ok, c.ok)
			continue
		}
		if !ok {
			continue
		}
		if info.lang != c.lang || info.forced != c.forced || info.sdh != c.sdh {
			t.Errorf("%s: got lang=%q forced=%v sdh=%v, want %q/%v/%v",
				c.name, info.lang, info.forced, info.sdh, c.lang, c.forced, c.sdh)
		}
	}
}

func TestAttachSidecars(t *testing.T) {
	dir := t.TempDir()
	media := filepath.Join(dir, "Show - S01E01.mkv")
	files := []string{
		"Show - S01E01.mkv",
		"Show - S01E01.en.srt",        // new: no embedded eng
		"Show - S01E01.en.hi.srt",     // new: SDH variant stands beside the plain one
		"Show - S01E01.ru.srt",        // dup: embedded rus covers it
		"Show - S01E01.en.forced.srt", // new: forced is its own track
		"Show - S01E02.en.srt",        // another episode's sidecar: ignored
		"Show - S01E01.nfo",
	}
	for _, f := range files {
		if err := os.WriteFile(filepath.Join(dir, f), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	src := model.MediaSource{
		Path: media,
		MediaStreams: []model.MediaStream{
			{Type: "Video", Index: 0, Codec: "h264"},
			{Type: "Audio", Index: 1, Codec: "aac", Language: "eng"},
			{Type: "Subtitle", Index: 2, Codec: "subrip", Language: "rus"},
		},
	}
	attachSidecars(&src)
	var subs []model.MediaStream
	for _, st := range src.MediaStreams {
		if st.Type == "Subtitle" {
			subs = append(subs, st)
		}
	}
	if len(subs) != 4 {
		t.Fatalf("want 4 subtitle streams (rus embedded + eng + eng SDH + eng forced), got %d: %+v", len(subs), subs)
	}
	ext := subs[1:]
	wantIdx := 3
	for i, st := range ext {
		if !st.IsExternal || st.Path == "" {
			t.Errorf("stream %d: not marked external with a path: %+v", i, st)
		}
		if st.Index != wantIdx+i {
			t.Errorf("stream %d: index %d, want %d", i, st.Index, wantIdx+i)
		}
		if st.Language != "eng" {
			t.Errorf("stream %d: language %q, want eng", i, st.Language)
		}
	}
	// Directory order is alphabetical: en.forced, en.hi, en.
	if !ext[0].IsForced {
		t.Errorf("forced sidecar: IsForced not set: %+v", ext[0])
	}
	if ext[1].Title != "SDH" {
		t.Errorf("hi sidecar: Title %q, want SDH", ext[1].Title)
	}
	if ext[2].IsForced || ext[2].Title != "" {
		t.Errorf("plain sidecar: unexpected flags: %+v", ext[2])
	}
}
