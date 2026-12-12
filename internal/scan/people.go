package scan

import (
	"gofin/internal/catalog"
	"gofin/internal/model"
)

// resolvePeople is the scan's cast-photo post-pass
// (Phase 2bv): every built item's People go through
// the catalog's one resolution pass (see
// catalog.PeopleResolver for the rules — index hit to
// GoFin's serve path, remote thumb downloaded into
// the people cache or kept verbatim on failure, dead
// local path blanked to the initials tile). It runs
// once over the whole tree, so movies, series,
// seasons and episodes all resolve the same way.
func resolvePeople(items []*model.Item, resolver *catalog.PeopleResolver) {
	resolver.ResolveItems(items)
}
