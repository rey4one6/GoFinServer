package scan

import (
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"gofin/internal/catalog"
	"gofin/internal/metadata"
	"gofin/internal/model"
)

// attachNFO parses the NFO file at nfoPath ("" = none) and merges it
// onto the item. Parse errors are ignored: local metadata must never
// fail a scan.
func attachNFO(item *model.Item, nfoPath string) {
	if nfoPath == "" {
		return
	}
	if md, err := metadata.ParseNFO(nfoPath); err == nil {
		md.ApplyTo(item)
	}
}

func attachImages(item *model.Item, images []model.ImageRef) {
	if len(images) > 0 {
		item.SetImages(images)
	}
}

// LibraryDef defines one library: a named root folder with a
// collection type, mirroring Jellyfin's CollectionFolder +
// LibraryOptions (Name, CollectionType, Paths).
type LibraryDef struct {
	Name string
	Type string // model.CollectionMovies / CollectionTVShows / CollectionMixed
	Path string
}

// ignoredDirs are folder names Jellyfin's scan ignores
// (from its global ignore rules), plus hidden folders.
var ignoredDirs = map[string]bool{
	"metadata": true, "subs": true, "subtitles": true,
	"@eadir": true, ".@__thumb": true, "extrafanart": true,
}

// Scanner walks library roots and builds catalog items.
type Scanner struct {
	// ProbeMedia runs ffprobe on each file when true (default).
	ProbeMedia bool
	// People is the person-photo index scanned cast
	// resolves against (Phase 2bv — see people.go).
	// Nil resolves as an empty index.
	People *catalog.PeopleIndex
	// PeopleCacheDir is the people tree directory
	// remote cast thumbs are downloaded into during
	// the scan's resolution pass (the same tree the
	// index was built from). Empty disables downloads:
	// remote thumbs then ride verbatim.
	PeopleCacheDir string
}

func NewScanner() *Scanner { return &Scanner{ProbeMedia: true} }

type videoFile struct {
	path string
	info os.FileInfo
}

// ScanLibrary scans one library root and returns the library item
// plus all items found under it (series, seasons, episodes, movies).
func (s *Scanner) ScanLibrary(def LibraryDef) (*model.Item, []*model.Item, error) {
	lib := &model.Item{
		ID:             model.NewItemID(model.KindCollectionFolder, def.Path),
		Name:           def.Name,
		Type:           model.KindCollectionFolder,
		CollectionType: def.Type,
		Path:           def.Path,
		IsFolder:       true,
	}

	var files []videoFile
	err := filepath.WalkDir(def.Path, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil // unreadable entries are skipped, as in Jellyfin
		}
		if d.IsDir() {
			name := strings.ToLower(d.Name())
			if path != def.Path && (strings.HasPrefix(d.Name(), ".") || ignoredDirs[name]) {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasPrefix(d.Name(), ".") {
			return nil // hidden files are ignored
		}
		if !IsVideoFile(path) || IsExtra(d.Name()) {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		files = append(files, videoFile{path: path, info: info})
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	sort.Slice(files, func(i, j int) bool { return files[i].path < files[j].path })

	var items []*model.Item
	switch def.Type {
	case model.CollectionTVShows:
		items = s.scanShows(def, lib, files)
	default: // movies and mixed: episodes are still recognised in mixed libraries
		items = s.scanMovies(def, lib, files)
	}
	// Cast photos resolve once, over the whole tree
	// (Phase 2bv — see people.go).
	resolvePeople(items, catalog.NewPeopleResolver(s.People, s.PeopleCacheDir))
	lib.ChildCount = countDirectChildren(lib.ID, items)
	return lib, items, nil
}

func countDirectChildren(parentID string, items []*model.Item) int {
	n := 0
	for _, it := range items {
		if it.ParentID == parentID {
			n++
		}
	}
	return n
}

func (s *Scanner) mediaSource(f videoFile) model.MediaSource {
	src := model.MediaSource{
		ID:                   model.NewItemID("MediaSource", f.path),
		Path:                 f.path,
		Protocol:             "File",
		Container:            strings.TrimPrefix(strings.ToLower(filepath.Ext(f.path)), "."),
		Size:                 f.info.Size(),
		SupportsDirectPlay:   true,
		SupportsDirectStream: true,
		SupportsTranscoding:  true,
	}
	if s.ProbeMedia {
		Probe(&src)
	}
	return src
}

// scanMovies builds Movie items. Jellyfin rule: a folder containing
// exactly one video file is a movie folder — the movie takes the
// folder's name. Otherwise the filename rules.
func (s *Scanner) scanMovies(def LibraryDef, lib *model.Item, files []videoFile) []*model.Item {
	byDir := map[string][]videoFile{}
	for _, f := range files {
		dir := filepath.Dir(f.path)
		byDir[dir] = append(byDir[dir], f)
	}
	var items []*model.Item
	for _, f := range files {
		dir := filepath.Dir(f.path)
		var title string
		var year int
		if dir != def.Path && len(byDir[dir]) == 1 {
			title, year = ParseMovieTitle(filepath.Base(dir))
		} else {
			title, year = ParseMovieTitle(strings.TrimSuffix(filepath.Base(f.path), filepath.Ext(f.path)))
		}
		if title == "" {
			title = filepath.Base(f.path)
		}
		src := s.mediaSource(f)
		item := &model.Item{
			ID:             model.NewItemID(model.KindMovie, f.path),
			Name:           title,
			Type:           model.KindMovie,
			MediaType:      "Video",
			ParentID:       lib.ID,
			Path:           f.path,
			Container:      src.Container,
			Size:           f.info.Size(),
			ProductionYear: year,
			RunTimeTicks:   src.RunTimeTicks,
			MediaSources:   []model.MediaSource{src},
			DateCreated:    f.info.ModTime(),
		}
		base := strings.TrimSuffix(filepath.Base(f.path), filepath.Ext(f.path))
		attachNFO(item, metadata.MovieNFO(dir, base))
		attachImages(item, metadata.MovieImages(dir, base))
		items = append(items, item)
	}
	return items
}

// scanShows builds Series -> Season -> Episode trees. Series name
// comes from the episode parse, falling back to the top-level folder
// name (Jellyfin's series-folder behaviour); season comes from the
// parse, then the season folder, then defaults to 1 — the same
// fallback order Jellyfin's EpisodeResolver uses.
func (s *Scanner) scanShows(def LibraryDef, lib *model.Item, files []videoFile) []*model.Item {
	seriesByKey := map[string]*model.Item{}
	seasonByKey := map[string]*model.Item{}
	seasonDirByID := map[string]string{} // season ID -> folder of its first episode file
	var items []*model.Item

	getSeries := func(name, folderPath string) *model.Item {
		key := strings.ToLower(name)
		if existing, ok := seriesByKey[key]; ok {
			return existing
		}
		idKey := folderPath
		if idKey == "" {
			idKey = filepath.Join(def.Path, name)
		}
		series := &model.Item{
			ID:       model.NewItemID(model.KindSeries, idKey),
			Name:     name,
			Type:     model.KindSeries,
			ParentID: lib.ID,
			Path:     folderPath,
			IsFolder: true,
		}
		seriesByKey[key] = series
		items = append(items, series)
		return series
	}
	getSeason := func(series *model.Item, num int) *model.Item {
		key := series.ID + "/" + itoa(num)
		if existing, ok := seasonByKey[key]; ok {
			return existing
		}
		season := &model.Item{
			ID:          model.NewItemID(model.KindSeason, series.Path+"/season-"+itoa(num)),
			Name:        seasonName(num),
			Type:        model.KindSeason,
			ParentID:    series.ID,
			SeriesID:    series.ID,
			SeriesName:  series.Name,
			IndexNumber: model.IntPtr(num),
			IsFolder:    true,
		}
		seasonByKey[key] = season
		items = append(items, season)
		return season
	}

	for _, f := range files {
		ep := ParseEpisode(filepath.Base(f.path))

		// Folder context: <root>/<Series>/Season N/file
		rel, _ := filepath.Rel(def.Path, f.path)
		parts := strings.Split(rel, string(filepath.Separator))
		folderSeries := ""
		folderSeason := -1
		if len(parts) >= 3 {
			folderSeries = CleanTitle(parts[0], true)
			folderSeason = ParseSeasonFolder(parts[1])
		} else if len(parts) == 2 {
			folderSeries = CleanTitle(parts[0], true)
		}

		seriesName := ep.SeriesName
		if seriesName == "" {
			seriesName = folderSeries
		}
		if seriesName == "" {
			seriesName = "Unknown Series"
		}
		seasonNum := ep.SeasonNumber
		if seasonNum < 0 {
			seasonNum = folderSeason
		}
		if seasonNum < 0 {
			seasonNum = 1 // Jellyfin defaults an unparsed season to 1
		}
		seriesFolder := ""
		if len(parts) >= 2 {
			seriesFolder = filepath.Join(def.Path, parts[0])
		}
		series := getSeries(seriesName, seriesFolder)
		season := getSeason(series, seasonNum)

		src := s.mediaSource(f)
		item := &model.Item{
			ID:                model.NewItemID(model.KindEpisode, f.path),
			Name:              episodeDisplayName(f.path),
			Type:              model.KindEpisode,
			MediaType:         "Video",
			ParentID:          season.ID,
			SeriesID:          series.ID,
			SeasonID:          season.ID,
			SeriesName:        series.Name,
			SeasonName:        season.Name,
			ParentIndexNumber: model.IntPtr(seasonNum),
			Path:              f.path,
			Container:         src.Container,
			Size:              f.info.Size(),
			RunTimeTicks:      src.RunTimeTicks,
			MediaSources:      []model.MediaSource{src},
			DateCreated:       f.info.ModTime(),
		}
		if ep.EpisodeNumber >= 0 {
			item.IndexNumber = model.IntPtr(ep.EpisodeNumber)
		}
		if ep.EpisodeEnd > 0 {
			item.IndexNumberEnd = model.IntPtr(ep.EpisodeEnd)
		}
		if _, ok := seasonDirByID[season.ID]; !ok {
			seasonDirByID[season.ID] = filepath.Dir(f.path)
		}
		attachNFO(item, metadata.EpisodeNFO(f.path))
		attachImages(item, metadata.EpisodeImages(f.path))
		items = append(items, item)
	}
	// Series and season local metadata, once the tree is built.
	byID := map[string]*model.Item{}
	for _, it := range items {
		byID[it.ID] = it
	}
	for _, it := range items {
		switch it.Type {
		case model.KindSeries:
			if it.Path == "" {
				continue
			}
			attachNFO(it, metadata.SeriesNFO(it.Path))
			attachImages(it, metadata.SeriesImages(it.Path))
		case model.KindSeason:
			series := byID[it.SeriesID]
			if series == nil || series.Path == "" {
				continue
			}
			num := 0
			if it.IndexNumber != nil {
				num = *it.IndexNumber
			}
			attachImages(it, metadata.SeasonImages(series.Path, num, seasonDirByID[it.ID]))
		}
	}
	for _, it := range items {
		if it.IsFolder {
			it.ChildCount = countDirectChildren(it.ID, items)
		}
	}
	return items
}

func episodeDisplayName(path string) string {
	base := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	name := CleanString(base)
	name = strings.Map(func(r rune) rune {
		if r == '.' || r == '_' {
			return ' '
		}
		return r
	}, name)
	return strings.Join(strings.Fields(name), " ")
}

func seasonName(num int) string {
	if num == 0 {
		return "Specials"
	}
	return "Season " + itoa(num)
}

func itoa(i int) string {
	if i == 0 {
		return "0"
	}
	neg := i < 0
	if neg {
		i = -i
	}
	var b [8]byte
	pos := len(b)
	for i > 0 {
		pos--
		b[pos] = byte('0' + i%10)
		i /= 10
	}
	if neg {
		pos--
		b[pos] = '-'
	}
	return string(b[pos:])
}
