package server

import (
	"gofin/internal/model"
	"gofin/internal/techfacts"
)

// Phase 2cr (WO 052) — tech facts on the item DTO: the
// badge row's facts (video codec, resolution tier, audio
// tier, channels), probed on demand from the item's file
// by the techfacts package — the chapters pattern, shared
// with the web face, which reads the same facts for the
// same row. A series or season carries its first
// episode's facts.

// itemWithTech returns the item to serve with its tech
// facts attached (techfacts.Attach copies only when
// facts can be proved).
func (s *Server) itemWithTech(it *model.Item) *model.Item {
	return techfacts.Attach(s.Store, it)
}

// itemServed is the DTO enrichment chain every item
// answer runs: chapters, then the English-alone subtitle
// filter, then tech facts — all living on copies only.
func (s *Server) itemServed(it *model.Item) *model.Item {
	return s.itemWithTech(itemEnglishOnly(s.itemWithChapters(it)))
}
