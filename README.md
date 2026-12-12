# GoFin

GoFin is a media server written in Go. It scans movie and TV libraries on
disk, builds a catalog from the filenames and folders it finds, and serves
that catalog through a web UI, a TV app, and an iPhone face — including
direct-play and transcoded streaming.

GoFin is a study and port of Jellyfin's design, re-implemented in Go. It is
not a fork, and no C# source is copied. The look follows the OSMC skin:
calm, minimal, all the info you need and nothing you don't. See
[ARCHITECTURE.md](ARCHITECTURE.md) for how each part maps to the Jellyfin
component it corresponds to.

## Who it's for

People who run their own media server and want one small binary they
control. GoFin is a single Go binary — no runtime to install, no
third-party dependencies — and it runs on the OS you pick. The public
reference platform is Fedora Minimal on Linux. Optional extras: ffmpeg
for transcoding, ffprobe for media probing, and an Intel GPU with VA-API
for hardware transcoding.

## AV1

AV1 gets first-class treatment. It was one of the headaches that shaped
this build: plenty of servers will store an AV1 file and then fumble it
at playback time — every screen differs in what it can decode, so the
server has to decide, per file and per screen, what goes as-is and what
gets transcoded. GoFin probes AV1 properly, badges it like any other
codec, and the faces know the difference between an AV1 file a screen
can direct-play and one that needs transcoding — and say which they're
doing. Where a file can't go as-is, transcoding runs through VA-API
hardware acceleration when the GPU offers it.

## See it

![Detail page](docs/images/detail.png)

![Playing](docs/images/player.png)

## Build

Requires Go (the module targets Go 1.27). From the project root:

```sh
go build ./cmd/gofin
```

## Run

Libraries are declared on the command line with the repeatable `-lib`
flag, in the form `Name:type:path`. Library types are `movies`,
`tvshows`, `mixed`, and `homevideos`.

```sh
./gofin \
  -lib "Movies:movies:/media/movies" \
  -lib "Shows:tvshows:/media/shows"
```

| Flag | Default | Meaning |
|---|---|---|
| `-addr` | `:8096` | Listen address (8096 is Jellyfin's default port) |
| `-data` | `data/catalog.json` | Catalog snapshot file |
| `-config` | `data/config.json` | Settings file |
| `-rescan` | off | Force a rescan even if a catalog snapshot exists |
| `-lib` | — | Library definition `Name:type:path`, repeatable |

Then:

- Web UI: `http://localhost:8096/` — browse libraries, search, and play
  items in the browser.
- API: Jellyfin-shaped routes such as `http://localhost:8096/Items`,
  `/UserViews`, and `/Videos/{id}/stream`.

## Licence

GoFin's own code is licensed under the GNU Affero General Public License
v3.0 (AGPLv3) — see the LICENSE file at the root of this repository.
Anyone who runs a modified GoFin as a network service must offer their
users that version's source.

GoFin is an independent Go re-implementation informed by studying
Jellyfin's source and documented behaviour. No Jellyfin code is included
in, or relicensed by, this repository. Jellyfin itself is licensed under
GPLv2: https://github.com/jellyfin/jellyfin
