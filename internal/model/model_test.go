package model

import (
	"testing"
	"time"
)

func TestSetImagesProjection(t *testing.T) {
	it := &Item{}
	it.SetImages([]ImageRef{
		{Type: ImagePrimary, Index: 0, Path: "/x/poster.jpg", Tag: "ptag"},
		{Type: ImageBackdrop, Index: 1, Path: "/x/fanart-2.jpg", Tag: "btag2"},
		{Type: ImageBackdrop, Index: 0, Path: "/x/fanart.jpg", Tag: "btag1"},
		{Type: ImageLogo, Index: 0, Path: "/x/logo.png", Tag: "ltag"},
	})
	if len(it.Images) != 4 {
		t.Fatalf("Images = %d, want 4", len(it.Images))
	}
	if _, ok := it.ImageTags[ImageBackdrop]; ok {
		t.Errorf("ImageTags must exclude Backdrop: %v", it.ImageTags)
	}
	if it.ImageTags[ImagePrimary] != "ptag" || it.ImageTags[ImageLogo] != "ltag" {
		t.Errorf("ImageTags = %v", it.ImageTags)
	}
	if len(it.BackdropImageTags) != 2 || it.BackdropImageTags[0] != "btag1" || it.BackdropImageTags[1] != "btag2" {
		t.Errorf("BackdropImageTags = %v, want [btag1 btag2] ordered by Index", it.BackdropImageTags)
	}
}

func TestSetImagesEmptyClears(t *testing.T) {
	it := &Item{}
	it.SetImages([]ImageRef{{Type: ImagePrimary, Index: 0, Tag: "x"}})
	it.SetImages(nil)
	if it.Images != nil || it.ImageTags != nil || it.BackdropImageTags != nil {
		t.Errorf("SetImages(nil) should clear all projections: %+v", it)
	}
}

func TestImageByTypeCaseInsensitive(t *testing.T) {
	it := &Item{}
	it.SetImages([]ImageRef{
		{Type: ImagePrimary, Index: 0, Path: "/x/poster.jpg", Tag: "p"},
		{Type: ImageBackdrop, Index: 2, Path: "/x/fanart-3.jpg", Tag: "b"},
	})
	img, ok := it.ImageByType("primary", 0)
	if !ok || img.Tag != "p" {
		t.Errorf("ImageByType(primary, 0) = %+v, %v", img, ok)
	}
	img, ok = it.ImageByType("BACKDROP", 2)
	if !ok || img.Tag != "b" {
		t.Errorf("ImageByType(BACKDROP, 2) = %+v, %v", img, ok)
	}
	if _, ok := it.ImageByType("Primary", 1); ok {
		t.Error("ImageByType(Primary, 1) should not match index 0")
	}
	if it.HasImage("Thumb") {
		t.Error("HasImage(Thumb) = true, want false (no thumb set)")
	}
	if !it.HasImage("Primary") || it.HasImage("Banner") {
		t.Errorf("HasImage wrong: Primary=%v Banner=%v", it.HasImage("Primary"), it.HasImage("Banner"))
	}
}

func TestNewImageTag(t *testing.T) {
	mt := time.Unix(1700000000, 0)
	a := NewImageTag("/x/poster.jpg", 100, mt)
	if len(a) != 16 {
		t.Errorf("tag length = %d, want 16 (%q)", len(a), a)
	}
	if b := NewImageTag("/x/poster.jpg", 101, mt); b == a {
		t.Error("tag should change with size")
	}
	if b := NewImageTag("/x/poster.jpg", 100, mt.Add(time.Second)); b == a {
		t.Error("tag should change with modtime")
	}
	if b := NewImageTag("/x/poster.jpg", 100, mt); b != a {
		t.Error("tag should be deterministic")
	}
}
