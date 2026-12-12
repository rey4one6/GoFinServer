# GoFin Architecture

GoFin re-implements the shape of Jellyfin in Go, package by package. This
document maps each GoFin component to the Jellyfin component it
corresponds to, and describes the system as it stands.

Ground rules for the whole design:

- **Go standard library only.** No third-party dependencies.
- **One flat item model.** Jellyfin has one abstract `BaseItem` and one
  flat wire DTO discriminated by a `Type` field; GoFin does the same with
  a single struct instead of a class hierarchy.
- **Deterministic IDs.** An item ID is `MD5(kind + lower-cased path)`,
  formatted as a GUID. Same path and kind, same ID, across rescans.
- **Ticks everywhere.** Runtimes are .NET ticks (100 ns units) in storage
  and on the wire, as `RunTimeTicks`.

## Component map

| GoFin | Jellyfin counterpart | Notes |
|---|---|---|
| `internal/scan/parse.go` | Emby.Naming (`VideoResolver`, `EpisodePathParser`, `SeasonPathParser`, `CleanDateTime` / `CleanString`) | The parsing rules are the port: video extension set, year extraction, junk-tag cutting, episode expressions, season folders, extras/samples. |
| `internal/scan/scan.go` | Library resolvers + `LibraryManager` (`MovieResolver`, `SeriesResolver`, `SeasonResolver`, `EpisodeResolver`) | Walks each library and builds Movie items and Series / Season / Episode trees directly, instead of Jellyfin's priority-ordered resolver chain. |
| `internal/scan/probe.go` | ffprobe-based MediaInfo probing (`MediaBrowser.MediaEncoding` / ProbeManager) | Runs `ffprobe` when it is on the `PATH` and fills each media source's streams, runtime, and bitrate. Skipped silently when ffprobe is absent. |
| `internal/model` | `BaseItem` / `BaseItemDto`, `MediaSourceInfo`, `MediaStream` (`MediaBrowser.Controller`, `MediaBrowser.Model`) | One flat `Item` struct discriminated by `Type`, plus `MediaSource` and `MediaStream`. See below. |
| `internal/catalog` | Item repository (`Jellyfin.Data` / EF Core over SQLite) | In-memory store plus a JSON snapshot file, and the `/Items`-style query engine. **This is the biggest simplification** — see below. |
| `internal/config` | `ServerConfiguration` + `ConfigurationController` + `ServerConfigurationManager`; `EncodingOptions` for the transcoding fields | One JSON settings file instead of Jellyfin's XML configuration files; the transcoding fields Jellyfin keeps in a separate named configuration are folded in. See below and `reference/notes/config-settings.md`. |
| `internal/metadata` | `MediaBrowser.LocalMetadata` (local image providers) + `MediaBrowser.XbmcMetadata` (NFO parsers) + the TMDB plugin (`MediaBrowser.Providers/Plugins/Tmdb`) | NFO parsing and local artwork discovery run at scan time; the TMDB client + refresher run after a scan when an API key is configured. See below and `reference/notes/metadata-images.md`. |
| `internal/server` image routes | `ImageController` (`/Items/{id}/Images/{imageType}/{index}`) | Serves the bytes behind an item's image refs with cache headers and ETags. See below. |
| `internal/server` routes | Jellyfin.Api controllers (`ItemsController`, `LibraryController`, `UserViewsController`, `SearchController`, `VideosController`, `ConfigurationController`, …) | Same route shapes and query parameter names; user-scoped routes gate on the one user's token. See the route table below. |
| `internal/server` stream handlers | `StreamingHelpers` + `ProgressiveFileStream` | `static=true` serves the file directly; `static=false` pipes a progressive ffmpeg transcode. See below. |
| `internal/webui` | Jellyfin web client (jellyfin-web) for function; the **OSMC skin** (osmc/skin.osmc) for the look | Server-rendered pages: home library menu/search, per-library browse pages, item page with an HTML5 player, and a Settings page. Design tokens derived from the OSMC skin's own values — see the token table below. Not a client app. |
| `cmd/gofin/main.go` | Jellyfin.Server startup / host | Flags (`-addr`, `-data`, `-config`, `-rescan`, repeatable `-lib "Name:type:path"`) seed the settings system; after first run the settings file is the source of truth for libraries. A second door (`-addr2`) serves the iPhone face from the same process. |

## internal/model

`Item` is one flat struct. A `Type` field discriminates:
`CollectionFolder`, `Movie`, `Series`, `Season`, `Episode`. Fields that
only apply to some kinds (series/season IDs and names, episode and season
index numbers) sit on every item and are simply empty when irrelevant —
the same superset pattern as `BaseItemDto`.

TV linkage is denormalised at scan time, as in Jellyfin: an Episode
carries its `SeriesId`, `SeasonId`, `SeriesName`, `SeasonName`,
`IndexNumber` (episode number), and `ParentIndexNumber` (season number),
so serving an episode never needs a tree walk.

Each playable item has one `MediaSource` (exactly one), and each
source has its `MediaStream` list (video / audio / subtitle …) as filled
in by ffprobe.

IDs come from `NewItemID(kind, path)`: MD5 of the kind plus the
lower-cased path, formatted as a GUID. This mirrors Jellyfin's
`LibraryManager.GetNewItemId`. The accepted consequence is Jellyfin's
too: moving or renaming a file creates a new item with a new ID.

## internal/scan

`parse.go` is a port of the Emby.Naming rules:

- A file is a video if its extension is in Jellyfin's video extension set.
- `CleanDateTime` extracts a separator-delimited year (1900–2099) and
  returns the title before it.
- `CleanString` cuts the title at the first junk tag — resolution
  (`1080p`, `2160p`), source (`WEB-DL`, `BluRay`), codec (`x264`, `x265`),
  and similar — and strips trailing bracket groups.
- Episode expressions, tried in order: `S01E02`, `1x02`,
  "Season N Episode M", and bare `EPnn`. Multi-episode files
  (`S01E02-E03`) record an ending episode number.
- Season folders: `Season 1`, `S01`, plain numbers, and `Specials` /
  `Extras` meaning season 0.
- Extras and samples (for example `-trailer`, `-sample`, a file named
  `sample`) are excluded rather than catalogued as items.

`scan.go` walks a library definition (name, type, path):

- `movies`: each video file is a Movie; a folder containing a single
  movie takes the folder's name/year (the movie-folder rule).
- `tvshows` (and TV content in `mixed`): folders become Series, season
  folders become Seasons, and episode files become Episodes under them,
  with all TV links set at scan time.
- `homevideos`: files are catalogued with minimal name parsing.

`probe.go` runs `ffprobe` per file when available and populates the
media source: container, runtime (converted to ticks), bitrate, and one
`MediaStream` per elementary stream. The probe also records each video
stream's frame rate and colour facts (primaries / transfer / space and
any HDR side data on the first frame), which the encode plan reads.

## internal/catalog

The store holds all items in memory, keyed by ID, with children looked up
by `ParentId`. After a scan it writes the whole catalog to a JSON
snapshot file; at startup it loads the snapshot instead of rescanning
(unless `-rescan` is given or new `-lib` flags force a scan).

**Simplification, stated plainly:** Jellyfin stores its catalog in a
relational database (EF Core over SQLite), with per-item rows, migrations,
and incremental updates. GoFin replaces all of that with a map in memory
and one JSON file. That is fine at this scale and keeps the store in
~250 lines, but it means every scan rewrites the whole snapshot and the
catalog must fit in memory.

`Query` implements the `/Items`-style query the API exposes:

- `ParentId` — children of one item, or with `Recursive`, its descendants
- `Recursive`
- `IncludeItemTypes` — filter on `Type`
- `SearchTerm` — case-insensitive name match
- `Ids` — fetch exactly these items
- `SortBy`, `StartIndex`, `Limit` — ordering and paging, with the
  un-paged total returned alongside the page, in the `QueryResult` shape
  (`Items`, `TotalRecordCount`, `StartIndex`)

## internal/config

The settings store. One `Settings` struct — server name, libraries,
transcoding fields, TMDB key, the Sonarr/Radarr links and the
pending-delete arming switch, theme/accent, and the one user's name and
password hash — held in memory behind a mutex and persisted to a single
JSON file in the data directory (`data/config.json` by default, `-config`
moves it). Writes are atomic (temp file in the same directory, then
rename), and every update is validated whole before it is applied: a
bad value refuses the update and the previous settings stay in force.

Everything applies live, with no restart: the server reads settings
per request (the header and `/System/Info` show the current
`ServerName`; the transcode handler checks `TranscodingEnabled` and
`FFmpegPath` on each call), and saving a changed library list triggers
an immediate rescan. Legacy migrations run at load: a settings file
saved when the Blue accent preset was `#00a4dc` is rewritten to the
current Blue (`#00C8FF`) instead of failing validation, and a file
predating the hardware-acceleration keys loads with
`HardwareAcceleration: "none"` and the default VA-API device.

Mapping to Jellyfin (details in `reference/notes/config-settings.md`):
`ServerName` is `ServerConfiguration.ServerName`, served at
`/System/Configuration` by `ConfigurationController` and persisted by
`ServerConfigurationManager` as XML; GoFin uses JSON and accepts PUT
as an alias for Jellyfin's POST. The transcoding fields correspond to
Jellyfin's separate `EncodingOptions` named configuration
(`EncoderAppPath` is the ffmpeg path; `HardwareAccelerationType` and
`VaapiDevice` — default `/dev/dri/renderD128` there too — are the
hardware-acceleration pair). The deliberate divergences:
library definitions live in GoFin's settings file, where Jellyfin
keeps them in each CollectionFolder's `LibraryOptions` against its
database; and `Theme`/`Accent` are server settings, where Jellyfin's
web theme is a per-user client preference.

## internal/metadata

Three sources, one rule — **fill only empty fields**, so
local data always wins over provider data (Jellyfin's local-metadata
priority, simplified):

- **NFO** (`nfo.go`): parses Kodi-format `<movie>` / `<tvshow>` /
  `<episodedetails>` XML into a `Metadata` value (title, plot,
  genres, MPAA, rating, year, premiered/aired, `uniqueid` provider
  IDs). The counterpart of MediaBrowser.XbmcMetadata's parsers.
- **Local artwork** (`local.go`): finds image files beside the
  media in Jellyfin's `LocalImageProvider` conventions — `poster`,
  `folder`, `cover` (+ `movie` / `show`), `fanart` / `backdrop`
  (numbered files become indexed backdrops), `logo` / `clearlogo`,
  `season01-poster` in the series folder, episode stills sharing
  the episode's basename and `<base>-thumb`. Each found file
  becomes a `model.ImageRef` {Type, Index, Path, Tag}; the tag is a
  short hash of path + size + modtime, standing in for Jellyfin's
  image tags.
- **TMDB** (`tmdb.go`, `refresh.go`): a small TMDB API v3 client
  (search by title + year with Jellyfin's scoring idea — exact
  title 8, prefix 4, year 2 — then movie/TV details with
  `release_dates` / `content_ratings` for the certification, plus
  season and episode endpoints) and a `Refresher` that walks the
  catalog after a scan and fills what is still missing. Downloaded
  posters (w500), backdrops (w780) and episode stills land in
  `data/images/<itemId>/` and are attached as ordinary image refs.
  The provider exists only when `TMDBAPIKey` is set in Settings;
  Jellyfin ships a built-in key, GoFin deliberately does not — no
  key, no calls, no fake data.

Cast and crew arrive from the same two sources: NFO
`<actor>`/`<director>`/`<credits>` at scan time, TMDB credits in the
refresher. Provider fills never overwrite names parsed from filenames.

On the item, images live in `Images []ImageRef` (the backing
store); `Item.SetImages` projects them onto the wire as Jellyfin's
`ImageTags` map (single images) and `BackdropImageTags` list.
`PremiereDate` is a `*time.Time` so items without one omit the
field entirely instead of serialising a year-1 zero date.

## internal/server

Routes, mirroring the Jellyfin.Api shapes:

| Route | Purpose |
|---|---|
| `GET /System/Info/Public` | Server name, version, ID — the unauthenticated info endpoint clients probe first. Its `Version` is the Jellyfin-compatible `10.11.11` and its `Id` is stable per install (derived from the settings path): clients gate features on the server version, and GoFin's API is a port of that line. GoFin's own build version rides as `_GoFinVersion` and in `ProductName` — a documented compatibility shim, not a claim |
| `POST /Users/AuthenticateByName` | Client sign-in: MediaBrowser header in, AuthenticationResult (user + access token + server Id) out |
| `GET /Users/Public` | The user picker list — the one user |
| `GET /Users/Me` | The signed-in user; requires a valid token |
| `GET /Users/{id}/Views`, `/Items`, `/Items/{itemId}`, `/Items/Resume` | User-scoped browsing; items carry `UserData` |
| `POST` / `DELETE /Users/{id}/PlayedItems/{itemId}` | Mark watched / unwatched |
| `POST /Sessions/Playing`, `/Progress`, `/Stopped` | Client playback reporting; feeds `GET /Sessions` (honest `IsPaused`, user name) and the watched/resume store; the web player reports on the same contract |
| `POST /Users/{id}/Items/{itemId}/UserData` | UpdateUserItemData: honours `Likes` only — the item page's thumbs |
| `GET /Videos/{itemId}/Subtitles/{index}` | One embedded text subtitle stream extracted to WebVTT (ffmpeg, cached in the transcode scratch); bitmap tracks refuse 415 |
| `GET /Videos/{itemId}/Subtitles/{index}/subtitles.m3u8` | The HLS subtitle rendition playlist for one text stream, on the video playlist's segment grid; the master's `EXT-X-MEDIA` group points here |
| `GET /Videos/{itemId}/Subtitles/{index}/seg{n}.vtt` | One window of the rendition, cut from the cached extraction under a constant `X-TIMESTAMP-MAP` |
| `GET /UserViews` | The libraries, as `CollectionFolder` items |
| `GET /Library/MediaFolders` | Same library list, Jellyfin's other route for it |
| `GET /Items` | The catalog query above |
| `GET /Items/{id}` | One item |
| `GET /Items/{id}/Images/{imageType}` | The item's image bytes; `Cache-Control` + ETag |
| `GET /Items/{id}/Images/{imageType}/{index}` | Same, addressing the backdrop list by index |
| `POST /Items/{id}/Refresh` | Refresh one item's metadata from TMDB when a key is set (204) |
| `GET /Items/{id}/PlaybackInfo` | The item's media sources plus a fresh play session ID |
| `GET /Search/Hints` | Lightweight search hints (ID, name, type, year) for type-ahead |
| `GET /Videos/{id}/stream` | Stream the item's media source |
| `GET /Videos/{id}/stream.{container}` | Same, with the container in the path suffix (e.g. `stream.mp4`) |
| `GET /System/Configuration` | The current settings object |
| `POST` / `PUT /System/Configuration` | Replace the settings (validated; a changed library list rescans) |
| `POST /Library/Refresh` | Rescan the configured libraries now (204 on success) |
| `POST /Library/Thumbnails` | Generate episode thumbnails for imageless episodes now: one ffmpeg frame at 10% of the runtime into the image cache, recorded as Primary + Thumb; answers the pass statistics as JSON. The same pass runs at the end of every rescan |
| `GET /` | Web UI home (from `internal/webui`) |
| `GET /web/library/{id}` | Web UI library page (from `internal/webui`) |
| `GET /web/item/{id}` | Web UI item page (from `internal/webui`) |
| `GET /web/settings` | Web UI Settings page (from `internal/webui`) |
| `POST /web/settings` | Save settings from the Settings form, then rescan |
| `POST /web/settings/rescan` | Rescan from the Settings page's Rescan button |

### Streaming

Both stream routes funnel into one handler, branching on `static`:

- **`static=true` — direct play.** The original file is served with
  `http.ServeContent`. Range requests are handled by the standard
  library: `206 Partial Content`, `Content-Range`, and
  `Accept-Ranges: bytes`, with exactly the requested bytes sent. This is
  the counterpart of Jellyfin's static physical-file result.
- **`static=false` — progressive transcode.** `ffmpeg` transcodes the
  file to MP4 and its output is streamed to the client as it is produced.
  The response sets `Accept-Ranges: none` — a growing transcode cannot be
  range-seeked; seeking means restarting with a start offset. When
  `ffmpeg` is not available, the handler returns `501 Not Implemented`.
  Jellyfin's equivalent is `ProgressiveFileStream` over an ffmpeg output
  file; GoFin streams the process output instead of tailing a file.
  The ffmpeg arguments are built in `internal/server/transcode.go`.
  With `HardwareAcceleration: vaapi`, the command mirrors
  Jellyfin's VA-API construction (details in
  `reference/notes/vaapi-transcoding.md`): `-init_hw_device
  vaapi=va:<device>,driver=iHD` + `-filter_hw_device va`, decode with
  `-hwaccel vaapi -hwaccel_output_format vaapi`, `-vf
  scale_vaapi=format=nv12`, encode with `h264_vaapi`. Two safety nets
  keep the GPU from ever failing a stream: a cached smoke test
  (device init + one uploaded frame + one `h264_vaapi` encode,
  mirroring Jellyfin's startup capability probe) decides whether
  VA-API is attempted at all, and the streaming helper reads the
  first output chunk before writing any response header — a GPU
  attempt that produces nothing is retried with the CPU arguments.
  GoFin's transcode takes no scaling/deinterlace options on either
  path, so no other VA-API filters are wired yet.

### Playback decisions

One decision core, `playabilityVerdict` in `server.go`, answers
whether a source can be played as-is, and every playback surface
reads from it:

- **The stream-route guard.** A static ask (the client asking for
  the file itself) from a browser user agent for a source no browser
  can decode is answered with the progressive-MP4 transcode instead
  of the raw file — same URL, the transcode's bytes. The rule is
  kept tight to proven shapes: a container on the known non-web list
  (mkv, mka, avi, ts, m2ts, mov) is unplayable whatever the codec,
  and HEVC/H.265 is unplayable outside the MP4 family (mp4/m4v);
  anything unlisted keeps direct play. Non-browser clients asking
  for the file itself still get it byte for byte, and an absent UA
  is not a browser. The decision site logs its choice with its
  reason (DirectPlay / Transcode), and the guarded transcode is
  registered with the session store, so a client report for the
  same client and item cannot downgrade it to DirectPlay in
  `/Sessions`.
- **PlaybackInfo negotiation.** `handlePlaybackInfo` decodes a
  POSTed PlaybackInfoDto/DeviceProfile and answers in Jellyfin's
  MediaInfoHelper shape — per source SupportsDirectPlay /
  DirectStream / Transcoding plus a TranscodingUrl (the HLS master
  playlist for an HLS transcoding profile, the progressive
  stream.mp4 URL otherwise), carried on a server-side DTO, never on
  the persisted model. The verdict comes from the same core, fed
  either by the browser truth table (`browserCanPlay`) or by the
  posted profile — some Video-type DirectPlayProfile whose
  container/video-codec/default-audio-codec lists accept the
  source, matched by `containsContainer`, a port of Jellyfin's
  ContainerHelper (comma lists, case-insensitive, empty accepts
  all, leading "-" negates). With no profile the UA decides through
  the guard itself; a probed bitrate over the effective
  MaxStreamingBitrate cap answers as a transcode (BitrateLimit);
  EnableDirectPlay and EnableTranscoding request switches are
  honoured. CodecProfiles, ContainerProfiles and SubtitleProfiles
  are decoded as raw messages and tolerated unused.

### HLS

WebKit will not drink from a progressive transcode (it is served
with `Accept-Ranges: none`, and WebKit's media loader refuses a
stream with no seekable length), so Apple clients are fed HLS —
the same road Jellyfin takes, in Jellyfin's shapes:

- **Routes** mirror `DynamicHlsController`:
  `GET /Videos/{itemId}/master.m3u8` returns a master playlist with
  one variant; `GET /Videos/{itemId}/main.m3u8` returns the media
  playlist; segments live under `GET /Videos/{itemId}/hls/seg{n}.ts`
  and are served with `http.ServeContent`, so they answer Range
  requests with 206 + Content-Range like any static file.
- **The media playlist is generated, not captured** — the
  `DynamicHlsPlaylistGenerator` approach: segment lengths are
  computed up front from the item's runtime as equal 6-second
  segments plus a remainder (`#EXT-X-PLAYLIST-TYPE:VOD`,
  `#EXT-X-ENDLIST` from the first byte), so the playlist WebKit
  loads is complete and stable while the segments materialise
  behind it. An item with no probed runtime cannot be given a
  playlist and answers 501, rather than lying. The EXTINF lines
  carry `CreateMainPlaylist`'s literal ", nodesc" suffix.
- **ffmpeg** runs once per item session with Jellyfin's HLS tail
  (`-f hls -hls_time 6 -hls_segment_type mpegts -hls_list_size 0
  -copyts -avoid_negative_ts disabled …`) and its keyframe
  discipline (`-force_key_frames "expr:gte(t,n_forced*6)"`,
  `-sc_threshold 0` for libx264), reusing the encoder cores —
  VA-API first when configured and usable, with the same
  commit-or-fallback discipline as the progressive path.
  Segments land in a per-item directory under the server's
  transcode dir; ffmpeg's own playlist file is kept as the
  completion ledger (a segment is served once the ledger lists
  it) and never served itself. Idle sessions are reaped after
  15 minutes.
- **Two Jellyfin tokens are deliberately not ported:**
  `-hls_playlist_type vod` (on this stack's ffmpeg 8.x it
  withholds ffmpeg's scratch playlist until the encode ends,
  which starves the ledger the design reads) and
  `-max_delay 5000000` (on ffmpeg 8.x it is consumed as a muxing
  delay that shifts every output timestamp ~8.6s off the served
  playlist's from-zero timeline). The port takes Jellyfin's logic
  and output shape, not those tokens. The scratch playlist stays
  untyped, so ffmpeg rewrites it as each segment closes; the
  playlist GoFin serves is generated itself and remains VOD with
  ENDLIST.
- **The transcode scratch is disk-backed.** Session directories
  live under the data dir (`<data dir>/transcode`, beside the
  catalog snapshot), never the OS temp dir — a session keeps every
  segment of its encode, gigabytes for an hour-long episode, and
  tmpfs has no room for that. A startup sweep
  (`SweepStaleTranscodeScratch`, called by main before serving)
  removes session dirs no live session owns. No size or
  concurrency cap bounds the scratch: the 15-minute idle reaper
  is the bound, and a cap that evicted segments mid-playback
  would break the VOD seeking the full segment set exists for.
- **HLS audio is gated to stereo.** Both HLS encoder lists carry
  `-ac 2` beside `-c:a aac`: the port of
  EncodingHelper.GetNumAudioChannelsParam's Apple-spec guard,
  which allows only 1/2/6/8 channels for HLS and downmixes other
  layouts to stereo for compatibility. GoFin's web client
  negotiates no device profile, so the HLS path takes the gate's
  endpoint directly (stereo AAC-LC, proper stereo layout); the
  progressive path is untouched, as Jellyfin's guard itself
  exempts Progressive jobs. The served playlist's TARGETDURATION
  is the ceiling of the longest segment ffmpeg will actually
  produce — nominal length plus the measured audio-tail overshoot
  — while EXTINF values stay nominal, true durations being
  unknowable before encoding.
- **Rate control and the computed master.** An **encode plan**
  (`internal/server/encode.go`) is computed once from the media
  source and shared by the ffmpeg args and the master playlist:
  `GetVideoBitrateParam`'s per-encoder shapes fed with the
  declared bitrate (VA-API: `-rc_mode VBR -b:v N -maxrate N
  -bufsize 2N` — the CBR variant is i965-only and GoFin pins iHD;
  libx264: `-maxrate N -bufsize 2N` beside `GetEncoderParam`'s
  `-preset veryfast -crf 23`, no `-b:v`),
  `GetAudioBitrateParam`'s AAC branch for `-b:a` (stereo-gated
  HLS resolves 2×128k; the progressive path, which keeps
  channels, resolves surround to 640k), and the profile/level
  `GetVideoQualityParam` forces (`-profile:v:0`, `-level` for
  libx264 and Intel VA-API) — the very values the master's CODECS
  names via the `HlsCodecStringHelpers` port (`GetH264String` /
  `GetAACString`). The master itself is
  `DynamicHlsHelper.AppendPlaylist`'s shape: BANDWIDTH +
  AVERAGE-BANDWIDTH = video + audio bitrate, VIDEO-RANGE, CODECS,
  RESOLUTION, FRAME-RATE — all computed, nothing constant. Where
  Jellyfin resolves from a client request GoFin has no equivalent
  of, the plan resolves from the source: the video bitrate is the
  video stream's probed bitrate (then overall-minus-audio, then
  overall, then the standing default); the profile is Jellyfin's
  h264-transcode fallback, "high"; the level is the minimum H.264
  level the output's frame size, frame rate and bitrate satisfy,
  rather than a requested level. VIDEO-RANGE=SDR is declared
  unconditionally — GoFin's encode is SDR by construction (8-bit
  output, metadata stripped), so the field is honest for every
  transcode.
- **Colour: the declaration tells the truth, and the pixels match
  it.** Every SDR encode declares BT.709, never the source's
  inherited tags, with per-encoder spellings (`videoColourArgs`):
  libx264 reads its VUI colour from its own parameter layer, so
  the declaration rides in `-x264-params
  colorprim=bt709:transfer=bt709:colormatrix=bt709`. h264_vaapi's
  declaration rides on its video filter alone: scale_vaapi's
  `out_color_primaries / out_color_transfer / out_color_matrix`
  stamps on the retag branch, tonemap_vaapi's p/t/m targets on
  the tonemap branch. Genuinely HDR pixels are tonemapped, not
  just retagged: the plan splits HDR-tagged sources on Jellyfin's
  range basis (`MediaStream.GetVideoColorRange`: a smpte2084 (PQ)
  or arib-std-b67 (HLG) transfer is HDR) plus HDR side data
  (mastering display or content light level entries on the first
  video frame, recorded by the catalogue probe). Tags without
  side data are a mis-tagged SDR source — its pixels are already
  SDR-range, and the tag force is the whole truth. Tags with side
  data are real HDR pixels: the encode tonemaps in Jellyfin's
  shape for SDR targets. CPU: the zscale chain (linearise at
  npl=100, float RGB, BT.709 primaries, tonemap with desat=0 —
  Jellyfin's TonemappingDesat default — and re-encode to BT.709
  tv range); Jellyfin's current build runs that chain through
  tonemapx, which stock ffmpeg does not have, so the native
  tonemap filter takes the mobius algorithm (chosen by
  measurement against a genuine-HDR fixture). VA-API:
  `GetHwTonemapFilter`'s vaapi branch —
  `tonemap_vaapi=format=nv12:p=bt709:t=bt709:m=bt709:
  extra_hw_frames=32` — which replaces the scale filter's format
  conversion when tonemapping. The verdict is recorded on the
  encode plan and logged at both transcode decision sites
  (`gofin: HDR decision for ...`). Items catalogued before the
  colour probe carry no colour fields and take the tags-only path
  until a rescan. Out of scope, recorded: HDR output profiles
  (GoFin has none) and Dolby Vision reshaping.

One property is carried knowingly: the segments' internal
timestamps bear a uniform ~10s offset from the ffmpeg TS encode
chain on this stack. An A/B run with and without `-copyts`
produced byte-identical start times, so the offset is not the
flag's doing, and `-copyts` stays because Jellyfin carries source
timestamps the same way; players build the VOD timeline from the
first segment. What this design does *not* establish is WebKit
playback itself — no WebKit engine exists on the build machine to
test with. The evidence is protocol-level (playlist arithmetic
against real runtimes, segment codecs and contiguity, range
answers); the closing proof is the phone.

### Sync surface and error reports

Three Jellyfin routes exist for Seerr's sync, in
`internal/server/seerr.go`, all gated on `requireSyncToken` (the
token store, accepting the MediaBrowser header and X-Emby-Token
forms plus, on these routes only, the api_key parameter Jellyfin
accepts):

- `GET /System/Info` — the authenticated full sibling of
  /System/Info/Public, from one shared body builder
  (`systemInfoBody`): the public subset plus SystemInfo's extra
  fields at Jellyfin's declared defaults or GoFin's truthful
  values (real paths where it has them, null where it has none,
  SupportsLibraryMonitor false, WebSocketPortNumber from the
  request's Host).
- `GET /Library/VirtualFolders` — one VirtualFolderInfo per
  library: ItemId the same view Id /UserViews serves,
  CollectionType in Jellyfin's words, LibraryOptions at
  Jellyfin's constructor defaults with the real path in
  PathInfos, refresh state at its idle values.
- `GET /Library/Media/Updated` — the MediaUpdateInfoDto envelope
  with an empty Updates list: GoFin keeps no change-feed, so the
  empty list is the endpoint's honest knowledge, not a stub.

The same surface covers `GET /Users` (the one user in the DTO
/Users/Me serves, Policy.IsAdministrator true), `GET /Items/Latest`
and its user-scoped form `GET /Users/{userId}/Items/Latest`
(GetLatestMedia's bare array, newest first by DateCreated,
episodes grouping under their series at the default, the two
forms sharing `serveLatest`), and `GET /Shows/{seriesId}/Seasons`
and `/Episodes` (TvShowsController's QueryResult envelopes from
the catalog's ParentId tree, with Jellyfin's 404s).
`queryFromRequest` accepts the lowercase `ids` Seerr sends on
/Items alongside `Ids` (Ids wins when both arrive). One gap
stands by design: Seerr's login flow would mint a dedicated key
via /Auth/Keys, which GoFin does not grow — a token minted via
/Users/AuthenticateByName is pasted into Seerr's key field
instead, so that flow is never exercised.

Failed encodes carry a memory (`internal/server/errorreports.go`).
A mutex-guarded tail writer keeps the last 8 KB of ffmpeg's
stderr on the two shared encode paths — `streamTranscode`
(progressive) and `runHLSSession` (HLS) — and a failure that is
final files one report: Id, Time (UTC), ItemId, ItemName,
SessionId, Kind in plain terms, Source, Client/Device and the
stderr tail verbatim. Three deaths file nothing by design: a
client disconnect (the encode runs under the request's context),
a VA-API attempt superseded by a healthy CPU fallback (the report
waits until every attempt has failed, and carries the last
attempt's words), and an idle-reaper kill. Source names the door
by role — "8097" when the request carries the iPhone-face stamp,
else "8096"; the stamp is read as a label, never as a decision.
The store is in-memory, newest-first, capped at 50, and persists
to `errorreports.json` beside `userdata.json` (atomic temp +
rename at 0600, a synchronous save per filing, a corrupt file
moved aside and logged). Retrieval is `GET /System/ErrorReports`,
gated like `/Users/Me`. Subtitle extraction, thumbnails, the
VA-API probe and ffprobe run ffmpeg too and are deliberately not
wired: they are not playback.

Client-reported sessions prune fast: `reportedStale` in
`internal/server/reporting.go` is five minutes, and
`reportedSnapshot()` drops reported sessions whose last report is
older than the window, lazily at read, for the /Sessions listing.
A matching Stopped still deletes its session instantly; the
stream sessions' 90-second window and the HLS idle reaper's
fifteen minutes are separate.

## internal/webui

Server-side templates, embedded in the binary with `embed`, sharing
one stylesheet (a `{{define "styles"}}` block in `base.html`) driven
by CSS variables, so the theme and accent from settings restyle every
page at once. The web UI exists so the server is usable in a browser
without any client app. Every rendered page is served
`Cache-Control: no-cache` — the pages carry the whole UI inline, and
a browser holding a page fetched under an older build would never
see a fix; static assets keep their long cache.

- **Home** — the library menu, composed as the Look Preview's Home
  screen: one text entry per library in config order plus Settings
  last, beside the focused library's preview. The search box is
  backed by the catalog query; search results render as a
  Viewtype 51 list.
- **Library** — one library's Viewtype 51 list on its own page,
  reached from the home menu, with a "← Libraries" link (and
  Escape) back to it. Non-library IDs 404; an empty library
  renders the calm empty state.
- **Item** — the detail composition: the item's poster in the rail
  at the left, title / meta / plot / actions to its right, the
  backdrop (when present) darkened under the page background, its
  children as a Viewtype 51 list, and, for playable items, the
  play screen (below). A season's item page renders a compact
  header (`season-head`: poster thumb, name, series, episode
  count) with its episode list as the page, instead of the detail
  composition.
- **Settings** — the form over `internal/config`, composed as the
  preview's settings screen: a side panel (title + blurb) and
  quiet name/value rows; the transcoding toggle renders as the
  skin's switch. Plain HTML forms — every save flow works with
  JavaScript disabled. Settings stands in one place: the home
  page's own Settings row is the one road in, and no header
  carries a Settings link.

**The list: Viewtype 51.** The face matches the approved Look
Preview, which was itself built from the OSMC skin's measurements:

- A **poster rail** at the left (the skin's 405×600 frame) shows
  the focused item's real poster, crossfading in 200ms as focus
  moves; items without artwork get a typographic placeholder in
  the same frame. The item's name and a meta line sit under the
  poster; the placeholder carries a year line the driver fills
  from the focused row's data.
- **Rows** are one unit tall (72 on the skin's 1080 canvas; here
  `--u: clamp(40px, 6.7vh, 72px)`) in Font36-light at TextColorNF.
  The **focused row swells to two units**, its title steps up to
  Font48-bold in full white, and a Font27 sub-line (year · runtime
  · rating · genres) fades in underneath — all on the skin's 240ms
  sine-out curve. The S/E badge in a row is an episode locator,
  gated on the item being an Episode.
- The list sits in a **10-unit window** with faded edges; a small
  vanilla-JS driver (the `{{define "scripts"}}` block in
  `base.html`, no frameworks, no external assets) listens at
  document level, moves focus with the arrow keys, holds the
  focused row at the **fifth slot** (`focusposition 4`) by gliding
  the window's scroll over 240ms sine-out, mirrors focus on hover
  (with a still-pointer guard so the list gliding under the mouse
  doesn't steal it), and swaps the rail poster. Rows stay real
  links, so Enter and click simply follow them. On narrow screens
  the stage composition drops away: rows go full-width with their
  sub-lines always visible.

**Home preview and keyboard.** The home side is the focused
library's preview (OSMC's home model: the menu owns the content
beside it): the home handler's view-model carries one
`homePreview` per library — the library plus up to five of its
top-level titles, page-data shape only, no new endpoints — and the
template renders every set server-side, keyed by the menu row's
`data-preview` attribute. The menu driver's `apply()` toggles each
set's `hidden` flag off that same focus, so keyboard, hover and
Tab swap the preview identically; the Settings row's set is a
Settings-shaped panel, and an empty library's set is a "Nothing
here yet" note. The home page shows only the focused library's
shelf on every face, and the incoming shelf slides in when the
menu focus moves (a keyframe glide on the wide faces, off under
`prefers-reduced-motion`). The keyboard model is converged across
every surface: the list driver and the item pages' actions driver
both listen at document level with the shared `inFormField` guard;
the actions driver walks the `data-actions` row with ←/→, Play
focused by default on playable pages, Enter activating the focused
action and Escape following Back; a script-scope `keyZone`
variable arbitrates Enter when a list and an action row share a
page. Search results have an Escape step back to the plain home
page; home-page Escape is a no-op. Back navigation is per-surface:
item pages ride the actions driver's Escape to their Back anchor,
the library page's own script sends Escape home, and the Settings
page has a page-local back driver (Escape and Backspace navigate
to `/`, with Backspace spared inside text entry).

**Typeface and static assets.** Static assets ride in the binary
via `//go:embed static` in `internal/webui`: besides `logo.svg`,
`static/fonts/` carries Source Sans 3 woff2 files (latin subset,
weights 300/400/600/700, from the Fontsource packages), served by
`webui.StaticHandler` at `GET /static/{path...}`. Four @font-face
rules (font-display: swap) in the base styles point at
`/static/fonts/…` under the family name "Source Sans 3", so the
font stack resolves to the embedded face with no runtime CDN
dependency — the binary carries its own face for LAN clients.

**The Settings arrow flow.** A document-level stepping driver in
the base scripts, inert on any page without a `.set-body`, steps
↑/↓ between the settings controls whose arrows mean nothing
natively — checkbox inputs (the switches, the library-remove
boxes) and buttons — clamping at the ends; keys starting on text
inputs, selects or textareas are never intercepted, and
Enter/Space are untouched. Focus visibility is the shipped CSS:
`.set-row`'s `:focus-within` name light fires for every control
type in a row, the switch track has its `:focus-visible` outline,
and `.set-actions` buttons have their `:focus-visible` treatment.

**The phone seam.** Below the stylesheet's `max-width: 760px`
seam the face composes for the phone — everything in the seam,
nothing outside it but two display rules for elements that only
exist there. Library browse and search sections carry a
`v51-wall` class: inside the seam their windows become a
two-column grid of poster tiles, the artwork built by the list
driver from each row's `data-poster` attribute on a
`matchMedia("(max-width: 760px)")` load (wider loads never build
it, and `.row-art` / `.row-thumb` are `display: none` outside the
seam, so the desktop face is untouched). Item-page children
sections carry `v51-children`, so the phone row can set a square
artwork thumbnail beside the text while season rows keep their
button treatment. The home menu has the touch form of its one
focus model: a click handler gated on `matchMedia("(hover:
none)")` that decides on the focus index captured at
`pointerdown` — first tap on an unfocused row focuses it instead
of navigating, a tap on the focused row opens it. The seam also
carries the phone's type sizes, its 2.75rem touch targets, the
enlarged settings switch, and the item detail rail's 62% poster;
the player element carries `playsinline` so iPhones keep it in
the page. Inside the seam the detail rail is `position: static`,
in flow above the readout it belongs to (the desktop rail is
sticky); no element inside the phone block is sticky or fixed
over scrolling content. The accent `:focus-visible` outline box
is suppressed for touch behind `@media (hover: none)` — a
tap-driven DOM focus paints it around rows, over the `.focused`
treatment that already carries focus there; the fine-pointer
rules are untouched, so keyboard focus keeps its full outline.

**Playback on the web face.** The item page holds a hidden
`#play-config` and an empty `#play-screen` mount at body level
(a CSS container would be the containing block for the fixed
screen, so the mount cannot live inside `.wrap`), and Play
builds the video fresh into the fullscreen screen — black, a
small state label, and the preview's bottom cluster (title →
.22em track with a solid white fill → time over its scrim
gradient). The track is `box-sizing: content-box`: the height is
the preview's .22em strip, the padding stands around it as the
pointer target. Fullscreen is requested on the screen element;
native controls are never enabled. The chrome is real: click
toggles pause, the bar seeks by press and drag, chrome fades on
5 s idle and returns on any movement. Exit is one function,
`teardownPlayer` — Stopped reported, timers cleared, element
removed, screen hidden — leaving the page exactly as it was;
Resume is page markup throughout, re-pointed by `offerResume`
at the position reached, and never touched by teardown.

The player starts on the direct-play stream (`static=true`) —
zero server cost when the browser can decode the file — and
decides by capability before any failure: the item's container
rides on the config as `data-container` with the probed codecs,
and the script probes `video.canPlayType(...)` at startup. An
unplayable answer runs the one-time swap immediately; a browser
that claims the container starts on direct play, with an error
listener and a 6-second watchdog (plus a progress watch
comparing playhead advance with painted frames) behind it as the
backstop. The swap target is chosen by capability, once: the HLS
master playlist when
`canPlayType("application/vnd.apple.mpegurl")` answers non-empty
(WebKit, desktop Safari), the progressive transcode otherwise.
The note under the player says which mode is in use, and the
one-shot flag means a failed transcode can't loop. A transcoded
stream is unbounded — the browser reports its duration as
Infinity — so the bar's only duration source is one helper,
`mediaDuration()`: the element's own when finite, else the
config's probed `RunTimeTicks`; painting and seek arithmetic
both read it, and direct play is unchanged.

**TV scale.** A wide-screen treatment exists only under an
`html.tv` class and changes nothing when it is off. TV mode is
the browser's stored word alone: the `tvhead` template block (a
style element and a small script injected into every page's head,
before the body paints) turns TV mode on only when localStorage
`gofin.tvmode` holds "always", set by the Settings override
(Display → TV scale: Always TV / Never TV). There is no
user-agent detection and no vendor-bridge guessing — the ruling:
"auto detect is crazy", no guessing off the browser's name tag —
and no width or resolution breakpoint gates it; the phone face
under 760px is untouched. Under `.tv` the root font steps to
`clamp(28px, 2.96vh, 44px)` (≈32px at 1080p, the DISCAS
legibility target, with 28px as the hard floor under every
secondary size), the header takes a 5vh top inset for the TV
safe area, the home menu rail slims to 19% while the preview
shelves stack down the frame at five posters across, browse and
detail type rise to the floor, and the cast band's tiles become
standardized squares (1:1, 11cqw of the page wrap). Home preview
sets carry five titles; tiles past the third carry a `tv-tile`
class parked by the one rule in the TV block that is not
class-gated, so the wide faces render exactly as before and the
phone face still shows two. The byte identity of the TV-off
render is pinned by golden files in
`internal/webui/testdata/tv_golden/` (see `tvmode_test.go`).

**The cast band.** On the TV face the squares take the full
13cqw rung (≈250px at a 1920 wrap, 1:1 as before), and the
paging window pays: the shared cast driver reads its page size
off the detector's class — four on the TV face, five elsewhere —
so a paged band shows four larger tiles beside the untouched
detail rail, while a cast of five or fewer still stands whole.
On the desk face the standardized portrait card is 9.3em, the
2:3 rectangle kept, with the strip's row gap, band gap and arrow
width narrowed a step each to house the wider cards five across
at a 1440px viewport; a gate spanning 761–1423px steps the desk
card to 8em, so five across fit the column at 1280px. The size
stands on the cast slot (`.cast-person`), never on the face
element: an em width on the face resolves against the element's
own font-size, and the placeholder's larger font-size would
inflate its box against the photo's — with the size on the slot,
whose font-size is the column's for both card kinds, the two
cannot drift apart. The TV face's cast rules (13cqw squares)
are font-independent; the iPhone template set carries its own.

**The iPhone face.** A second door: `-addr2` (default empty =
off) binds another listener to the same handler via `serveHTTP`,
which binds all listeners synchronously before serving any; the
catalog scan, settings, user-state load and transcode sweep
still happen once, before listeners start, so both doors share
one store, one config and one transcode scratch — 8096 (the
TV/laptop browser build) is behaviour-identical, and 8097 serves
the same routes for the iPhone client lane. The second door's
handler is the server wrapped in `webui.WithIPhoneFace`, which
sets an unexported context value on each request; the page
handlers branch on it at render time only: a stamped request
renders from the separate template set in
`internal/webui/templates/iphone/` (home, library, item,
settings, plus a base file carrying the preview's styles, brand
row, tab bar and clock), an unstamped request takes the standard
path untouched — the API never sees the stamp. The composition
is one column: the library page is a fixed full-height column
(`.app.fixed`: height 100dvh, overflow hidden) whose poster
presentation is a one-row slide (`.shelf`: a horizontal flex
scroll flexing to fill the column down to the tab bar, bleeding
to the screen edge so the next poster peeks); the column is a
size container (`container-type:size`) and the cards size from
its height in the single 2:3 `object-fit:cover` box. The slide
is the library's only browser — there is no titles list and no
vertical scroll on the page; its driver wires selection (the
underlined title only) on press, the ‹ › arrows' one-card scroll
step, and live search filtering the slide cards alone. The slide
bar is its arrows only, lifted clear of the tab bar by
`calc(.35rem + env(safe-area-inset-bottom))`, and the card
formula carries the same allowance, so shelf height and card
height are computed from one column. The item page puts the
same fixed column under its hero and scrolls only the
`.detail-scroll` region holding seasons, episodes and cast, the
in-place season swap resetting that region's scroll; the hero
stands Play and an ⓘ in one row (`.playrow`), and the ⓘ opens
the synopsis sheet (`.sheetwrap`) carrying the item's name, hero
meta and `Overview`. Settings stands in one place on this face
too: the bottom tab bar's Settings tab is the only road to
/web/settings, and the brand row ends at the clock. Play goes
fullscreen in the same press: on iPhone the only fullscreen
entry is the video's `webkitEnterFullscreen`, silently dropped
while the video has no data, so the iPhone copy's `goFullscreen`
enters at once when data is already there and otherwise stands
a single one-time `loadeddata` watch and enters as the data
lands. The face is an installable web app: one shared
`iphone-webapp` define (manifest link, theme-color, the capable
metas, the Apple title and touch icon) stands in the four page
heads; the manifest is a static file (`static/manifest.json` —
"GoFin", standalone, start_url "/") riding the embedded static
handler. The 8096 face carries none of it.

### Design tokens — derived from the OSMC skin

The values come from the OSMC skin's own code (osmc/skin.osmc,
GPL-licensed; cloned for study under `reference/skin.osmc/` — no
assets, textures, or fonts were copied; the look is re-implemented in
GoFin's CSS). Source values are from its `colors/defaults.xml`,
`xml/Font.xml`, `xml/Viewtype51.xml` and the Viewtype 51
coordinates. The tokens are the skin's own values, not mixes
derived from them:

| CSS var / token | Final value | OSMC skin source |
|---|---|---|
| `--blue` | `#009CC7` | BackgroundColor `E6009CC7` (at 90% over darkened fanart in the skin; here it also layers the page gradient) |
| `--selected` (`--accent` default, "Blue" preset) | `#00C8FF` | SelectedColor `FF00C8FF` |
| `--fo` | `#ffffff` | TextColorFO `FFFFFFFF` |
| `--nf` | `rgba(255, 255, 255, 0.5)` | TextColorNF `80FFFFFF` |
| `--nf-soft` | `rgba(241, 241, 241, 0.33)` | OverlayColorNF `55F1F1F1` |
| `--disabled` | `rgba(140, 140, 140, 0.65)` | DisabledColor `88555555` |
| Page background | diagonal gradient `#0A3D54 → #07293A → #041A26 → #030F16` + two blue radial glows, fixed | The skin's BackgroundColor laid over fanart darkened by DarkenColor `66000000` (40% black), flattened to a gradient |
| `font-family` | `"Source Sans 3", "Source Sans Pro", system-ui, sans-serif` | Skin typeface SourceSansPro; Source Sans 3 is embedded in the binary (woff2, latin, 300/400/600/700) and loaded via @font-face from `/static/fonts/` |
| Type scale (cqw of the page wrap; 1920-canvas px in brackets) | list title `1.77cqw` [34]; focused title `2.4cqw` [46]; sub-line `1.3cqw` [25]; detail title `3.54cqw` [68]; body `1.2cqw` [23] at 1.3 line spacing | Font36-light, Font48-bold, Font27, Font72-bold, Font25 in `xml/Font.xml` |
| Row unit `--u` | `clamp(40px, 6.7vh, 72px)`; focused row `2 × --u` | Viewtype 51 row 72, focused row 144 |
| List window | `10 × --u` tall, edges masked | Viewtype 51 list height 720 |
| Poster rail | aspect `405 / 600`, sticky | Viewtype 51 poster frame at left 120, top 225 |
| Motion | height/transform `240ms cubic-bezier(.61, 1, .88, 1)`; poster fade `200ms`; focus held at slot 5 | The skin's 240ms sine-out scroll, 200ms poster fade, `focusposition 4` |

The light theme keeps the same geometry with the TextColorNF
principle inverted (dark text at reduced alpha on a pale blue
gradient); the preview — like the skin — is dark only.

The logo is a single-path shark fin SVG (`internal/webui/static/logo.svg`,
viewBox 64×48) — the exact fin from the approved Look Preview, drawn in
`currentColor` so the header renders it white (the dark theme's
`--fo`), matching the preview's stage mark. The header lockup is the
fin plus the wordmark `GO`**`FIN`** — light weight, `FIN` bold,
letterspaced `.16em` — on every page (home, item, settings), from the
same embedded asset bytes, so the product mark and the preview can
never drift apart. The favicon is built per-request from those
same bytes with the current accent substituted in.

The series page's pane resolves its picture through two
chains (the poster functions in `internal/webui`).
`posterurl` (`storePoster`) is the row art: an episode
shows its season's cover, then its series' art, never
its own still. `paneposter` (`storePanePoster`) is the wide
pane's picture at the episodes level: the focused episode's own
chapter capture first — the Primary image the scanner and the
thumbnail pass record — then the same display chain as fallback.
Episode rows in the series page's episodes windows carry both
attributes; the shared Viewtype 51 driver's `apply()` prefers
`data-pane-poster` for the rail when a row carries it, so the
pane picture follows focus on the same path as the pop, inside
the wide frame — whose geometry (42% / 680px, 16:9, the 240ms
glide) the picture never touches.

## Data flow

```
-lib flags ──> config (settings file; flags seed it) ──> scan (parse + walk + ffprobe) ──> catalog (memory + JSON snapshot)
                                                        │
browser / client ──> internal/server ──> catalog.Query / Get
                          │        └───> config.Get (per request: name, theme, transcoding)
                          │        └───> /Items/{id}/Images ──> image file on disk (library folder or data/images cache)
                          └──> scan ──> metadata (NFO + local artwork attach)
                          └──> rescan ──> metadata.Refresher (TMDB, only when TMDBAPIKey set) ──> data/images/<itemId>/
                          │
                          └──> /Videos/{id}/stream ──> file on disk (direct play)
                                                     └> ffmpeg (transcode; path/toggle from config)
                          └──> internal/webui ──> embedded templates
                          └──> /System/Configuration, /web/settings ──> config.Update ──> rescan
```
