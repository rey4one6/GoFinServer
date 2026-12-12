# GoFin HLS bake-off

A one-round experiment to bisect the last open question in the
iPhone/HLS fault: GoFin's HLS transcodes measure clean on every
property the desk can probe (MIME, CODECS honesty, timestamps at
the 1.42 s muxer floor, stereo AAC, TARGETDURATION ceiling, A/V
alignment, DTS/PTS order) and AVFoundation still refuses them in
both Safari and Vivaldi. What remains different from Jellyfin —
whose HLS the same phone accepts — is a pair of suspects that
travel together:

1. **No video rate control.** GoFin's ffmpeg lines carry no
   `-b:v` / `-maxrate` / `-bufsize` / `-rc_mode` at all; the
   encode runs at the encoder's default rate behaviour.
   Jellyfin's `EncodingHelper.GetVideoBitrateParam`
   (EncodingHelper.cs:1635) rate-controls *every* encode, per
   encoder.
2. **A thin, source-derived master declaration.** GoFin's master
   carries only `BANDWIDTH` (= the *source file's* bitrate) and a
   constant `CODECS` string (hls.go:105). Jellyfin's
   `DynamicHlsHelper.AppendPlaylist` (DynamicHlsHelper.cs:345-375)
   writes `BANDWIDTH` + `AVERAGE-BANDWIDTH` (both = the declared
   output bitrate), `VIDEO-RANGE`, a `CODECS` string computed
   from the actual output, `RESOLUTION`, and `FRAME-RATE`.

In Jellyfin these two are one design: the bitrate comes from the
negotiated profile, the encoder is rate-controlled to exactly
that number, and the master declares that same number —
**declaration and production agree by construction.** In GoFin
the master declares a bitrate the encode never agreed to. This
pair is the prime suspect (the cross-reference,
`~/workspace/gofin-tv-stage/player-cross-reference.md` §2, §5.1–2).
The third ranked delta — the h264_vaapi encoder's own SPS/VUI
particulars — is unproven either way; the bake-off splits it from
the pair.

## The three renditions

All three are the **same 60 seconds** of the same source file,
cut once (stream copy) and encoded side by side.

| | Encoder | Rate control | Master playlist |
|---|---|---|---|
| **A — CONTROL** | GoFin's shipped VA-API recipe, verbatim (`vaapiHLSArgs`, hls.go) | none (as shipped) | GoFin's shipped shape, verbatim (`buildMasterPlaylist`): `BANDWIDTH` = source bitrate, constant `CODECS="avc1.640028,mp4a.40.2"`, no other fields |
| **B — ALL-JELLYFIN** | libx264, Jellyfin's `GetVideoQualityParam` shape | `-maxrate N -bufsize 2N` (the libx264 branch of `GetVideoBitrateParam`, exactly as written — that branch sets no `-b:v`; the rate target comes from `-crf 23`, the default `H264Crf`, with `-preset veryfast`, plus forced `-profile:v:0` / `-level`) | Jellyfin-faithful (below) |
| **C — DECLARATION ONLY** | recipe A, verbatim | none | the *same* faithful master as B, byte-identical |

**N (the profile bitrate)** is the clip video stream's own
bitrate, probed by the script — the value Jellyfin's min/scale
pipeline starts from. The exact client-requested cap a real
Jellyfin negotiation would land on is unknowable at this desk
and is not the variable under test; what is under test is
*whether rate control + a computed declaration change the
verdict at all*.

**The faithful master** (B and C share one file, written
identically to both) follows `AppendPlaylist`'s construction:
`BANDWIDTH` and `AVERAGE-BANDWIDTH` both carry the declared
total bitrate — N plus the produced audio bitrate (probed from
B's seg0; the shared recipe sets no `-b:a`) — then
`VIDEO-RANGE=SDR` (AppendPlaylist's transcode branch: "we only
encode to SDR"), then `CODECS` derived from B's actual output
via Jellyfin's `GetH264String` mapping, `RESOLUTION` and
`FRAME-RATE` (rounded to 3 decimals, as Jellyfin rounds) probed
from B's seg0. B's encoder forces the profile/level that A's
encode actually produced, so declared == actual there too, and
profile/level cannot confound the A/B comparison.

## Held constant — deliberately

- **The HLS tail** (everything from `-force_key_frames` on:
  `-c:a aac -ac 2`, `-copyts -avoid_negative_ts disabled`, the
  HLS muxer settings) is byte-identical in all three renditions.
  B differs from GoFin's CPU list only in the encoder core —
  Jellyfin's quality params replace `-preset veryfast` alone.
- **The media playlist** (`main.m3u8`) is GoFin's
  `buildMainPlaylist` shape in all three: generated up front
  from the clip duration, nominal EXTINFs, `TARGETDURATION` =
  ceiling of (longest segment + 0.05 s). Only the master and
  the encode vary.
- **No `-max_delay`, no `-hls_playlist_type vod`** anywhere —
  Jellyfin's literal tokens, already convicted on this ffmpeg
  (8.x) by phases 2s/2t: `-max_delay` shifts the timeline ~10 s,
  the VOD playlist type starves the segment waiter. Re-adding
  them would re-test a settled question and poison B.
- **Audio** is the shipped `-c:a aac -ac 2` everywhere (the 2v
  Apple-spec channel gate). Audio is not a variable in this
  round.
- The bake script **measures** every rendition's real peak and
  average segment bitrates and prints them in its summary —
  as report data, never declared in a playlist. Watch B's
  measured peak sit at/under its declared BANDWIDTH while A's
  and C's uncontrolled production lands wherever it lands.

## Reading the outcome

Each master gets tapped in **Safari** (browser already
eliminated; Safari is the clean AVFoundation path) and reports
play / no-play per letter.

| A | B | C | Verdict |
|---|---|---|---|
| ✗ | ✓ | ✓ | **The declaration was the wall.** The uncontrolled VA-API encode was acceptable all along; AVFoundation refused the thin/source-derived master. Fix list: compute the master from the output (steal 2). Rate control still worth adding for honesty, but it is not the fault. |
| ✗ | ✓ | ✗ | **The encoder/rate-control side was the wall.** The faithful master cannot rescue the uncontrolled VA-API encode. Next round splits rate control (add Jellyfin's VA-API shape `-rc_mode VBR -b:v N -maxrate N -bufsize 2N` to recipe A) from the encoder itself (h264_vaapi SPS/VUI). |
| ✗ | ✗ | ✗ | **Deeper than all three deltas.** Declaration and rate control are both exonerated; the flaw sits below the segment level (TS internals, SPS/VUI as produced by both encoders, or the serving shape). The hunt goes below the segment level with B as the new control. |
| ✓ | * | * | **The static shape differs from the live path somehow.** A's recipe + A's master play when served as static files — so the fault is not in the recipe or the declaration at all, but in something the live server does differently (session timing, waiter behaviour, response details). THAT difference becomes the question. |
| ✗ | ✗ | ✓ | Pathological: declaration rescues VA-API but the all-Jellyfin rendition fails — re-check B's bake before concluding anything (a broken B bake is the likeliest cause). |

If the bake-off convicts the prime-suspect pair, the fix list is
exactly those two items (rate control in Jellyfin's per-encoder
shapes + a computed master) — the ordering verdict, and the
scope of the next phase.

## Running it (on the GoFin VM)

The desk has no GPU, so A and C must be baked where the Intel
device and the real file are: the GoFin VM. The kit is three files —
`bake.sh`, `serve.py`, this README. Copy them to the VM (or run
from a checkout), then:

```sh
# 1. Bake. Point --source at Dune Prophecy S01E01 in the library
#    mounts; --offset is seconds into the episode (0 is fine;
#    pick a dialogue scene, not the black opening, so "playing"
#    is unmistakable). --device defaults to /dev/dri/renderD128.
./bake.sh --source "/path/to/Dune Prophecy S01E01.mkv" --offset 120
#    -> writes ./bakeoff-out/{a,b,c}/ + index.html + clip.mkv
#    The script exits non-zero if any rendition's playlist and
#    segment count disagree — a failed bake announces itself
#    instead of reaching the phone.

# 2. Serve (explicit .m3u8/.ts MIME types + Range support —
#    do not substitute a plain static server; a wrong MIME
#    would poison the test).
python3 serve.py --root bakeoff-out --port 8097 &

# 3. Open, in Safari on the iPhone:
#      http://127.0.0.1:8097/            (index page, three links)
#      http://127.0.0.1:8097/a/master.m3u8
#      http://127.0.0.1:8097/b/master.m3u8
#      http://127.0.0.1:8097/c/master.m3u8
#    and reports play / no-play per letter.
```

## Desk verification (already done, CPU dry run)

`./bake.sh --source <fixture> --offset 5 --cpu-dry-run` was run
at the desk against a synthetic HEVC + EAC3 5.1(side) fixture.
`--cpu-dry-run` swaps A/C's VA-API device tokens for GoFin's CPU
core (documented in the script) — it proves the arg tails, the
playlist generation and the master math; it does **not**
reproduce the VA-API encoder, and its output lands in
`bakeoff-out-dryrun/`, clearly labelled. Verified there: all
renditions' seg0 probe as AAC 2ch stereo with start_time ≈ 1.46
(the muxer floor), playlist segment counts match the files on
disk, declared numbers recompute from the media, and `serve.py`
answers `.m3u8` as `application/vnd.apple.mpegurl`, segments
with 206 + Content-Range on Range requests, byte-identical full
GETs. The real A/C bakes happen only on the GoFin VM.
