package scan

import (
	"os"
	"path/filepath"
	"strings"

	"gofin/internal/model"
)

// Sidecar subtitle discovery (WO 071). Bazarr and friends
// drop subtitle files NEXT TO the media file —
// "Show - S01E03.en.srt" beside "Show - S01E03.mkv" — and
// until now the scanner never looked at them: the probe
// reads only the streams inside the file, so a show whose
// English subtitles exist solely as a sidecar (Medici S3,
// Dec 4 2026: embedded Russian only, English in .en.srt)
// served no English track at all, and a show with no
// embedded subtitles at all (We Own This City) served
// none. Jellyfin reads sidecars at scan time the same
// way: they join the source's stream list as external
// streams, indexed after the file's own, and the
// subtitle routes convert the sidecar file itself.
//
// Filename grammar (the Jellyfin/Bazarr convention):
//
//	<media base>[.<lang>][.<flag>...].<ext>
//
// with ext srt/vtt/ass/ssa and flags forced, hi/sdh
// (hearing-impaired), default. The language token is the
// first dotted token when it reads as one (2–3 letters);
// it is normalised to the ISO 639-2 codes ffprobe emits
// ("en" → "eng") so a sidecar and an embedded track of
// one language compare equal. Dedupe: a sidecar whose
// (language, forced, sdh) an embedded track or an
// earlier sidecar already covers is skipped — the file's
// own track wins, the way the house's mux fix for Medici
// S3 (embedded English added, sidecar kept on disk) must
// not double the menu.

var sidecarCodecs = map[string]string{
	".srt": "subrip",
	".vtt": "webvtt",
	".ass": "ass",
	".ssa": "ssa",
}

// langAliases maps the two-letter codes sidecar names
// carry to the three-letter codes ffprobe reports.
var langAliases = map[string]string{
	"en": "eng", "fr": "fre", "de": "ger", "es": "spa",
	"it": "ita", "pt": "por", "ru": "rus", "ja": "jpn",
	"ko": "kor", "zh": "chi", "nl": "nld", "sv": "swe",
	"da": "dan", "no": "nor", "nb": "nor", "fi": "fin",
	"pl": "pol", "cs": "ces", "sk": "slk", "hu": "hun",
	"el": "ell", "tr": "tur", "ar": "ara", "he": "heb",
	"hi": "hin", "uk": "ukr", "ro": "ron", "bg": "bul",
	"hr": "hrv", "sr": "srp", "id": "ind", "ms": "msa",
	"th": "tha", "vi": "vie", "fa": "fas", "ur": "urd",
}

// normalizeLang folds a sidecar language token to the
// ffprobe spelling. Unknown three-letter tokens pass
// through lowercased; anything else yields "".
func normalizeLang(tok string) string {
	tok = strings.ToLower(tok)
	if a, ok := langAliases[tok]; ok {
		return a
	}
	if len(tok) == 3 && isLetters(tok) {
		return tok
	}
	return ""
}

func isLetters(s string) bool {
	for _, r := range s {
		if r < 'a' || r > 'z' {
			return false
		}
	}
	return len(s) > 0
}

// sidecarInfo is one parsed sidecar candidate.
type sidecarInfo struct {
	path   string
	codec  string
	lang   string
	forced bool
	sdh    bool
	def    bool
}

// parseSidecar reports whether name (a directory entry)
// is a subtitle sidecar for the media file base (its
// filename without extension), and if so what it says.
func parseSidecar(base, name string) (sidecarInfo, bool) {
	ext := strings.ToLower(filepath.Ext(name))
	codec, ok := sidecarCodecs[ext]
	if !ok {
		return sidecarInfo{}, false
	}
	stem := name[:len(name)-len(ext)]
	if stem == base {
		// "<base>.srt" — a sidecar with no language or
		// flags stated.
		return sidecarInfo{codec: codec}, true
	}
	if !strings.HasPrefix(stem, base+".") {
		return sidecarInfo{}, false
	}
	info := sidecarInfo{codec: codec}
	tokens := strings.Split(stem[len(base)+1:], ".")
	for i, tok := range tokens {
		switch strings.ToLower(tok) {
		case "forced":
			info.forced = true
		case "hi", "sdh":
			info.sdh = true
		case "default":
			info.def = true
		default:
			if i == 0 {
				info.lang = normalizeLang(tok)
			}
		}
	}
	return info, true
}

// attachSidecars appends the source's sidecar subtitle
// files to its stream list as external streams. It runs
// at the end of Probe; a directory it cannot read simply
// leaves the embedded list as it was.
func attachSidecars(src *model.MediaSource) {
	dir := filepath.Dir(src.Path)
	base := strings.TrimSuffix(filepath.Base(src.Path), filepath.Ext(src.Path))
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	type key struct {
		lang   string
		forced bool
		sdh    bool
	}
	seen := map[key]bool{}
	next := 0
	for _, st := range src.MediaStreams {
		if st.Index >= next {
			next = st.Index + 1
		}
		if st.Type == "Subtitle" {
			seen[key{lang: strings.ToLower(st.Language)}] = true
		}
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		info, ok := parseSidecar(base, e.Name())
		if !ok {
			continue
		}
		k := key{lang: info.lang, forced: info.forced, sdh: info.sdh}
		if seen[k] {
			continue
		}
		seen[k] = true
		ms := model.MediaStream{
			Type:       "Subtitle",
			Index:      next,
			Codec:      info.codec,
			Language:   info.lang,
			IsExternal: true,
			Path:       filepath.Join(dir, e.Name()),
			IsForced:   info.forced,
			IsDefault:  info.def,
		}
		if info.sdh {
			ms.Title = "SDH"
		}
		next++
		src.MediaStreams = append(src.MediaStreams, ms)
	}
}
