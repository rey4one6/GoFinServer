package server

import (
	"testing"

	"gofin/internal/model"
)

func TestEnglishOnlyStreams(t *testing.T) {
	in := []model.MediaStream{
		{Index: 0, Type: "Video", Codec: "av1"},
		{Index: 1, Type: "Audio", Codec: "aac", Language: "eng"},
		{Index: 2, Type: "Subtitle", Codec: "subrip", Language: "rus"},
		{Index: 3, Type: "Subtitle", Codec: "subrip", Language: "eng"},
		{Index: 4, Type: "Subtitle", Codec: "ass", Language: "EN"},
		{Index: 5, Type: "Subtitle", Codec: "subrip", Language: ""},
		{Index: 6, Type: "Subtitle", Codec: "subrip", Language: "ara"},
	}
	out := englishOnlyStreams(in)
	want := []int{0, 1, 3, 4}
	if len(out) != len(want) {
		t.Fatalf("kept %d streams, want %d: %+v", len(out), len(want), out)
	}
	for i, idx := range want {
		if out[i].Index != idx {
			t.Errorf("out[%d].Index = %d, want %d", i, out[i].Index, idx)
		}
	}
}

func TestItemEnglishOnly(t *testing.T) {
	it := &model.Item{MediaSources: []model.MediaSource{{Container: "mkv", MediaStreams: []model.MediaStream{
		{Index: 0, Type: "Video", Codec: "av1"},
		{Index: 1, Type: "Audio", Codec: "aac", Language: "eng"},
		{Index: 2, Type: "Subtitle", Codec: "subrip", Language: "nor"},
		{Index: 3, Type: "Subtitle", Codec: "subrip", Language: "eng"},
		{Index: 4, Type: "Subtitle", Codec: "subrip", Language: "chi"},
	}}}}
	out := itemEnglishOnly(it)
	got := out.MediaSources[0].MediaStreams
	want := []int{0, 1, 3}
	if len(got) != len(want) {
		t.Fatalf("kept %d streams, want %d: %+v", len(got), len(want), got)
	}
	for i, idx := range want {
		if got[i].Index != idx {
			t.Errorf("got[%d].Index = %d, want %d", i, got[i].Index, idx)
		}
	}
	if n := len(it.MediaSources[0].MediaStreams); n != 5 {
		t.Errorf("catalog item mutated: %d streams, want 5", n)
	}
}
