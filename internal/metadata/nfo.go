package metadata

import (
	"encoding/xml"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

// nfoFile is a flexible capture of the three NFO document shapes
// Jellyfin/Kodi write: <movie>, <tvshow> and <episodedetails>. The
// field names follow MediaBrowser.XbmcMetadata's parsers.
type nfoFile struct {
	XMLName   xml.Name
	Title     string        `xml:"title"`
	Plot      string        `xml:"plot"`
	Genres    []string      `xml:"genre"`
	MPAA      string        `xml:"mpaa"`
	Rating    float64       `xml:"rating"`
	Ratings   nfoRatings    `xml:"ratings"`
	Year      int           `xml:"year"`
	Premiered string        `xml:"premiered"`
	Aired     string        `xml:"aired"`
	UniqueIDs []nfoUniqueID `xml:"uniqueid"`
	TMDBID    string        `xml:"tmdbid"`
	LegacyID  string        `xml:"id"`
	// People (Phase 2al), the way MediaBrowser.XbmcMetadata
	// reads them: <actor> blocks carry name/role/thumb,
	// <director> and <credits> (writers) are bare names.
	Actors    []nfoActor `xml:"actor"`
	Directors []string   `xml:"director"`
	Writers   []string   `xml:"credits"`
}

// nfoActor is one <actor> element of an NFO file.
type nfoActor struct {
	Name  string `xml:"name"`
	Role  string `xml:"role"`
	Thumb string `xml:"thumb"`
}

type nfoRatings struct {
	Entries []nfoRating `xml:"rating"`
}

type nfoRating struct {
	Name  string  `xml:"name,attr"`
	Value float64 `xml:"value,attr"`
}

type nfoUniqueID struct {
	Type  string `xml:"type,attr"`
	Value string `xml:",chardata"`
}

// ParseNFO reads an NFO file at path and returns its metadata. The
// root element (<movie>, <tvshow> or <episodedetails>) is accepted
// generically since all three share the fields GoFin consumes.
// A missing file or malformed XML is an error.
func ParseNFO(path string) (*Metadata, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var doc nfoFile
	if err := xml.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("parse NFO %s: %w", path, err)
	}

	md := &Metadata{
		Name:           strings.TrimSpace(doc.Title),
		Overview:       strings.TrimSpace(doc.Plot),
		OfficialRating: strings.TrimSpace(doc.MPAA),
		ProductionYear: doc.Year,
		ProviderIds:    map[string]string{},
	}
	for _, g := range doc.Genres {
		if g = strings.TrimSpace(g); g != "" {
			md.Genres = append(md.Genres, g)
		}
	}
	md.CommunityRating = doc.Rating
	if md.CommunityRating == 0 {
		for _, r := range doc.Ratings.Entries {
			if r.Value != 0 {
				md.CommunityRating = r.Value
				break
			}
		}
	}

	// People (Phase 2al): actors in file order — the NFO is
	// the owner's own curation, so no cap and no reordering;
	// the thumb rides verbatim as the person's image URL,
	// as Jellyfin carries it. Directors and writers follow
	// as bare-name credits.
	for _, a := range doc.Actors {
		name := strings.TrimSpace(a.Name)
		if name == "" {
			continue
		}
		md.People = append(md.People, person(name, strings.TrimSpace(a.Role), "Actor", strings.TrimSpace(a.Thumb)))
	}
	for _, d := range doc.Directors {
		if name := strings.TrimSpace(d); name != "" {
			md.People = append(md.People, person(name, "", "Director", ""))
		}
	}
	for _, w := range doc.Writers {
		if name := strings.TrimSpace(w); name != "" {
			md.People = append(md.People, person(name, "", "Writer", ""))
		}
	}

	// Premiere date: <premiered> (movies/series) or <aired> (episodes).
	dateStr := strings.TrimSpace(doc.Premiered)
	if dateStr == "" {
		dateStr = strings.TrimSpace(doc.Aired)
	}
	if dateStr != "" {
		if d, err := time.Parse("2006-01-02", dateStr); err == nil {
			md.PremiereDate = &d
			if md.ProductionYear == 0 {
				md.ProductionYear = d.Year()
			}
		}
	}

	for _, u := range doc.UniqueIDs {
		v := strings.TrimSpace(u.Value)
		if v == "" {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(u.Type)) {
		case "tmdb":
			md.ProviderIds["Tmdb"] = v
		case "imdb":
			md.ProviderIds["Imdb"] = v
		case "tvdb":
			md.ProviderIds["Tvdb"] = v
		}
	}
	if id := strings.TrimSpace(doc.TMDBID); id != "" {
		if _, ok := md.ProviderIds["Tmdb"]; !ok {
			md.ProviderIds["Tmdb"] = id
		}
	}
	if id := strings.TrimSpace(doc.LegacyID); id != "" {
		// Legacy Kodi <id> is an IMDb id when it looks like one,
		// otherwise a TMDB numeric id.
		if strings.HasPrefix(id, "tt") {
			if _, ok := md.ProviderIds["Imdb"]; !ok {
				md.ProviderIds["Imdb"] = id
			}
		} else if _, err := strconv.Atoi(id); err == nil {
			if _, ok := md.ProviderIds["Tmdb"]; !ok {
				md.ProviderIds["Tmdb"] = id
			}
		}
	}
	if len(md.ProviderIds) == 0 {
		md.ProviderIds = nil
	}
	return md, nil
}
