// Package metadata holds GoFin's metadata sources: local NFO files
// and local artwork discovery (this file set), plus remote providers.
// Metadata from any source is merged onto items with ApplyTo, which
// only fills fields the item does not already have.
package metadata

import (
	"time"

	"gofin/internal/model"
)

// Metadata is the provider-neutral metadata record every source
// (NFO, TMDB, ...) produces.
type Metadata struct {
	Name            string
	Overview        string
	Genres          []string
	OfficialRating  string
	CommunityRating float64
	ProductionYear  int
	PremiereDate    *time.Time
	ProviderIds     map[string]string
	// People is the item's cast and kept crew (Phase 2al):
	// <actor>/<director>/<credits> from NFO files, credits
	// from TMDB — mapped the way Jellyfin's sources map
	// them (see nfo.go and tmdb.go).
	People []model.Person
}

// person builds one model.Person, dropping the image URL when
// empty so the record stays in Jellyfin's shape (no key at all
// rather than an empty one the page would render as a broken
// picture instead of the initial disc).
func person(name, role, kind, imageURL string) model.Person {
	p := model.Person{Name: name, Role: role, Type: kind}
	if imageURL != "" {
		p.ImageURL = imageURL
	}
	return p
}

// ApplyTo fills only the empty/zero fields of it from m; existing
// values always win. ProviderIds are merged per key, with keys the
// item already has taking precedence.
func (m *Metadata) ApplyTo(it *model.Item) {
	if m == nil || it == nil {
		return
	}
	if it.Name == "" && m.Name != "" {
		it.Name = m.Name
	}
	if it.Overview == "" && m.Overview != "" {
		it.Overview = m.Overview
	}
	if len(it.Genres) == 0 && len(m.Genres) > 0 {
		it.Genres = append([]string(nil), m.Genres...)
	}
	if it.OfficialRating == "" && m.OfficialRating != "" {
		it.OfficialRating = m.OfficialRating
	}
	if it.CommunityRating == 0 && m.CommunityRating != 0 {
		it.CommunityRating = m.CommunityRating
	}
	if it.ProductionYear == 0 && m.ProductionYear != 0 {
		it.ProductionYear = m.ProductionYear
	}
	if it.PremiereDate == nil && m.PremiereDate != nil {
		it.PremiereDate = m.PremiereDate
	}
	// People fill as one block, like Genres: a source that
	// carries cast lands it whole on an item that has none;
	// an item already carrying people keeps its own (the
	// local file beats the provider, as everywhere here).
	if len(it.People) == 0 && len(m.People) > 0 {
		it.People = append([]model.Person(nil), m.People...)
	}
	if len(m.ProviderIds) > 0 {
		if it.ProviderIds == nil {
			it.ProviderIds = map[string]string{}
		}
		for k, v := range m.ProviderIds {
			if _, ok := it.ProviderIds[k]; !ok {
				it.ProviderIds[k] = v
			}
		}
	}
}
