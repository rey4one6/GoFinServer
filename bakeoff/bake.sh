#!/usr/bin/env bash
# GoFin HLS bake-off — render three static HLS renditions of the same
# 60-second clip so a phone can bisect "encoder" vs "declaration".
#
#   A (CONTROL)       GoFin's shipped VA-API HLS recipe verbatim
#                     (internal/server/hls.go vaapiHLSArgs, post-2v)
#                     under GoFin's shipped master-playlist shape
#                     (buildMasterPlaylist: BANDWIDTH + CODECS only).
#   B (ALL-JELLYFIN)  libx264 with Jellyfin's GetVideoQualityParam
#                     shape (preset + CRF + -maxrate/-bufsize rate
#                     control + forced profile/level) under a
#                     Jellyfin-faithful master (AppendPlaylist's
#                     construction: declared total bitrate in both
#                     bandwidth fields; CODECS / RESOLUTION /
#                     FRAME-RATE derived from the actual output).
#   C (DECLARATION)   Recipe A verbatim under the same faithful
#                     master as B.
#
# The HLS tail (segmenting, keyframes, -copyts, audio -ac 2) and the
# media playlist (GoFin's buildMainPlaylist shape) are held constant
# across all three renditions — only the encoder core and the master
# vary. See README.md for the reasoning and the outcome table.
#
# Usage:
#   ./bake.sh --source "/path/to/Dune Prophecy S01E01.mkv" [--offset 120]
#             [--out DIR] [--device /dev/dri/renderD128] [--cpu-dry-run]
#
# --cpu-dry-run swaps the VA-API device/core tokens of A and C for
# GoFin's CPU core (libx264) so the script can be syntax-proven on a
# machine with no GPU. A dry run proves the tail, the playlists and
# the math — it does NOT reproduce the VA-API encoder. Dry-run
# output goes to ./bakeoff-out-dryrun unless --out says otherwise
# and every dry-run rendition is labelled in the summary.
set -euo pipefail

SOURCE=""
OFFSET=0
OUT=""
DEVICE="/dev/dri/renderD128"
DRYRUN=0
CLIP_LEN=60
SEG_LEN=6

while [ $# -gt 0 ]; do
  case "$1" in
    --source) SOURCE="$2"; shift 2 ;;
    --offset) OFFSET="$2"; shift 2 ;;
    --out) OUT="$2"; shift 2 ;;
    --device) DEVICE="$2"; shift 2 ;;
    --cpu-dry-run) DRYRUN=1; shift ;;
    *) echo "unknown argument: $1" >&2; exit 2 ;;
  esac
done

[ -n "$SOURCE" ] || { echo "error: --source is required" >&2; exit 2; }
[ -f "$SOURCE" ] || { echo "error: source not found: $SOURCE" >&2; exit 2; }
if [ -z "$OUT" ]; then
  if [ "$DRYRUN" = 1 ]; then OUT="$(pwd)/bakeoff-out-dryrun"; else OUT="$(pwd)/bakeoff-out"; fi
fi

probe() { # probe <file> <stream-spec> <entries>
  ffprobe -v error -select_streams "$2" -show_entries "$3" \
    -of default=noprint_wrappers=1:nokey=1 "$1" 2>/dev/null | head -1
}
fmtprobe() { # fmtprobe <file> <entry>
  ffprobe -v error -show_entries format="$2" \
    -of default=noprint_wrappers=1:nokey=1 "$1" 2>/dev/null | head -1
}
fps_decimal() { # "24000/1001" -> 23.976 (3dp, trailing zeros trimmed, .NET-style)
  awk -F/ '{ if ($2 == 0 || $2 == "") { v = $1 } else { v = $1 / $2 }
             s = sprintf("%.3f", v); sub(/\.?0+$/, "", s); print s }' <<<"$1"
}
ceil_int() { awk -v x="$1" '{ print int(x) + (x > int(x) ? 1 : 0) }' <<<""; }

echo "== GoFin HLS bake-off =="
echo "source : $SOURCE"
echo "offset : ${OFFSET}s   clip: ${CLIP_LEN}s   out: $OUT"
[ "$DRYRUN" = 1 ] && echo "MODE   : CPU DRY RUN — A/C use the libx264 core swap (see README)"
mkdir -p "$OUT"

# ---------------------------------------------------------------- clip
CLIP="$OUT/clip.mkv"
echo "-- cutting clip (stream copy, same window for all renditions)"
ffmpeg -hide_banner -loglevel error -ss "$OFFSET" -i "$SOURCE" \
  -t "$CLIP_LEN" -map 0:v:0 -map 0:a:0? -c copy -y "$CLIP"

CLIP_DUR="$(fmtprobe "$CLIP" duration)"
SRC_FMT_BR="$(fmtprobe "$SOURCE" bit_rate)"
CLIP_V_BR="$(probe "$CLIP" v:0 stream=bit_rate)"
CLIP_A_BR="$(probe "$CLIP" a:0 stream=bit_rate)"
CLIP_FMT_BR="$(fmtprobe "$CLIP" bit_rate)"
echo "   clip duration: ${CLIP_DUR}s"

# A's BANDWIDTH: GoFin's buildMasterPlaylist uses the media source's
# own bitrate (the full file's overall bitrate), default 5000000.
A_BANDWIDTH="$SRC_FMT_BR"
case "$A_BANDWIDTH" in ''|N/A) A_BANDWIDTH=5000000 ;; esac

# B's profile bitrate: the value fed to Jellyfin's quality-param
# shape — the clip video stream's own bitrate (the pipeline's
# starting value; see README for why this is the honest choice).
VB="$CLIP_V_BR"
if [ -z "$VB" ] || [ "$VB" = "N/A" ]; then
  if [ -n "$CLIP_FMT_BR" ] && [ "$CLIP_FMT_BR" != "N/A" ] && [ -n "$CLIP_A_BR" ] && [ "$CLIP_A_BR" != "N/A" ]; then
    VB=$(( CLIP_FMT_BR - CLIP_A_BR ))
    echo "   note: video stream bit_rate absent; profile bitrate = format - audio = $VB"
  else
    VB=8000000
    echo "   WARNING: no usable bitrate metadata; profile bitrate defaulted to $VB" >&2
  fi
fi
BUFSIZE=$(( VB * 2 ))
echo "   B profile bitrate: $VB (maxrate $VB, bufsize $BUFSIZE)"

# ------------------------------------------------------- encoder cores
# A/C video core: vaapiHLSArgs verbatim — device tokens before -i
# (added inside bake()), then -vf scale_vaapi + -c:v h264_vaapi
# after -i (passed by the caller). In dry-run, the documented CPU
# swap (README): device/hwaccel tokens dropped, scale_vaapi ->
# -pix_fmt yuv420p, h264_vaapi -> libx264 veryfast (GoFin's CPU core
# shape, minus -sc_threshold which belongs to the CPU list only).
#
# B's video core is assembled after A is baked and probed, because
# it forces the profile/level A actually produced (declared ==
# actual, so profile/level cannot confound the comparison).

# The shared HLS tail: byte-identical to the shipped lists from
# -force_key_frames on (audio gate, metadata strip, -copyts, HLS
# muxer). $1 = segment pattern, $2 = scratch playlist path.
hls_tail() {
  printf '%s\n' \
    -force_key_frames:0 "expr:gte(t,n_forced*${SEG_LEN})" \
    -c:a aac -ac 2 \
    -map_metadata -1 -map_chapters -1 \
    -copyts -avoid_negative_ts disabled \
    -max_muxing_queue_size 1024 \
    -f hls -hls_time "$SEG_LEN" -hls_segment_type mpegts \
    -start_number 0 \
    -hls_segment_filename "$1" \
    -hls_list_size 0 \
    -y "$2"
}

bake() { # bake <name> <video-core args...>
  local name="$1"; shift
  local dir="$OUT/$name"
  mkdir -p "$dir/hls"
  echo "-- baking $name"
  local -a args=(-hide_banner -loglevel error)
  # VA-API device init precedes -i in the shipped list; only the
  # real (non-dry-run) A and C renditions carry it.
  if [ "$name" != b ] && [ "$DRYRUN" != 1 ]; then
    args+=(-init_hw_device "vaapi=va:${DEVICE},driver=iHD" -filter_hw_device va
           -hwaccel vaapi -hwaccel_device va -hwaccel_output_format vaapi)
  fi
  args+=(-i "$CLIP" -map 0:v:0 -map 0:a:0?)
  args+=("$@")
  mapfile -t tail_args < <(hls_tail "$dir/hls/seg%d.ts" "$dir/hls/ffmpeg.m3u8")
  args+=("${tail_args[@]}")
  ffmpeg "${args[@]}"
}

# ---------------------------------------------------------------- A
# Video core after -i, in shipped order: -vf scale_vaapi..., -c:v.
if [ "$DRYRUN" = 1 ]; then
  bake a -c:v libx264 -preset veryfast -pix_fmt yuv420p
else
  bake a -vf scale_vaapi=format=nv12 -c:v h264_vaapi
fi

# Probe A's seg0: profile/level/resolution/framerate — the values B
# forces and the faithful masters declare (so declared == actual).
A_SEG0="$OUT/a/hls/seg0.ts"
V_PROFILE="$(probe "$A_SEG0" v:0 stream=profile)"
V_LEVEL="$(probe "$A_SEG0" v:0 stream=level)"
echo "   A seg0 video: profile=$V_PROFILE level=$V_LEVEL"

profile_token() { # ffprobe profile -> ffmpeg -profile:v token (Jellyfin's forcing rules)
  case "$1" in
    High|"High 10") echo high ;;
    Main) echo main ;;
    *Baseline*) echo baseline ;;
    *) echo high ;;
  esac
}
avc1_string() { # Jellyfin HlsCodecStringHelpers.GetH264String(profile, level)
  local hex
  hex="$(printf '%02X' "$2")"
  case "$1" in
    High|"High 10") echo "avc1.6400${hex}" ;;
    Main) echo "avc1.4D40${hex}" ;;
    Baseline) echo "avc1.42E0${hex}" ;;
    *) echo "avc1.4240${hex}" ;;
  esac
}
P_TOKEN="$(profile_token "$V_PROFILE")"
L_DECIMAL="$(awk -v l="$V_LEVEL" '{ printf "%d.%d", int(l/10), l%10 }' <<<"")"
CODECS_STR="$(avc1_string "$V_PROFILE" "$V_LEVEL"),mp4a.40.2"
echo "   B will force: -profile:v:0 $P_TOKEN -level $L_DECIMAL ; CODECS=$CODECS_STR"

# ---------------------------------------------------------------- B
# Jellyfin GetVideoQualityParam for libx264, in its assembly order:
# GetEncoderParam (-preset veryfast for auto/default, -crf 23 the
# default H264Crf), GetVideoBitrateParam (libx264: -maxrate +
# -bufsize 2x, NO -b:v), then -profile:v:0 and -level. Plus GoFin's
# CPU-list keyframe shape (-force_key_frames + -sc_threshold 0 —
# GetHlsVideoKeyFrameArguments, already mirrored in cpuHLSArgs).
bake b -c:v libx264 -preset veryfast -pix_fmt yuv420p \
  -crf 23 -maxrate "$VB" -bufsize "$BUFSIZE" \
  -profile:v:0 "$P_TOKEN" -level "$L_DECIMAL" \
  -sc_threshold:v:0 0

# ---------------------------------------------------------------- C
if [ "$DRYRUN" = 1 ]; then
  bake c -c:v libx264 -preset veryfast -pix_fmt yuv420p
else
  bake c -vf scale_vaapi=format=nv12 -c:v h264_vaapi
fi

# ------------------------------------------------------------ playlists
# Media playlist: GoFin's buildMainPlaylist shape, computed from the
# clip duration by segmentLengths' algorithm (whole 6s segments +
# remainder), TARGETDURATION = ceil(maxLen + 0.05) (Phase 2v rule).
read -r -a LENGTHS <<<"$(awk -v d="$CLIP_DUR" -v s="$SEG_LEN" 'BEGIN{
  whole = int(d / s); rem = d - whole * s;
  n = whole; if (rem > 0.0005) n++;
  for (i = 0; i < whole; i++) printf "%.6f ", s;
  if (rem > 0.0005) printf "%.6f ", rem;
}')"

write_main() { # write_main <rendition-dir>
  local dir="$1"
  local maxlen=0
  for l in "${LENGTHS[@]}"; do
    maxlen="$(awk -v a="$maxlen" -v b="$l" '{ print (b > a) ? b : a }' <<<"")"
  done
  local td
  td="$(ceil_int "$(awk -v m="$maxlen" '{ print m + 0.05 }' <<<"")")"
  {
    echo "#EXTM3U"
    echo "#EXT-X-PLAYLIST-TYPE:VOD"
    echo "#EXT-X-VERSION:3"
    echo "#EXT-X-TARGETDURATION:${td}"
    echo "#EXT-X-MEDIA-SEQUENCE:0"
    local i
    for i in "${!LENGTHS[@]}"; do
      echo "#EXTINF:${LENGTHS[$i]},"
      echo "hls/seg${i}.ts"
    done
    echo "#EXT-X-ENDLIST"
  } > "$dir/main.m3u8"
  # Consistency: the playlist must name exactly the segments on disk.
  local ondisk
  ondisk="$(ls "$dir/hls"/seg*.ts | wc -l)"
  if [ "$ondisk" != "${#LENGTHS[@]}" ]; then
    echo "ERROR: $dir playlist lists ${#LENGTHS[@]} segments but $ondisk exist on disk" >&2
    exit 1
  fi
}

# Faithful master (shared by B and C, written identically to
# both): AppendPlaylist's construction (DynamicHlsHelper.cs:345-
# 375) — BANDWIDTH and AVERAGE-BANDWIDTH both carry the declared
# total bitrate (OutputVideoBitrate + OutputAudioBitrate), then
# VIDEO-RANGE, then CODECS / RESOLUTION / FRAME-RATE derived from
# the ACTUAL OUTPUT (probed from B's seg0). The declared video
# term is N = $VB, the very number B's rate control was fed, so
# for B declaration and production agree by construction. The
# audio term is B seg0's probed audio bitrate (the shared recipe
# sets no -b:a; the native AAC encoder's stereo output), falling
# back to 128000 when the probe has no value. Measured peak /
# average rates of every rendition are printed in the summary
# for comparison — measured, never declared.
write_master_faithful() { # write_master_faithful <dir> [<dir>...]
  local ab w h fps total bcodecs
  ab="$(probe "$OUT/b/hls/seg0.ts" a:0 stream=bit_rate)"
  case "$ab" in ''|N/A) ab=128000 ;; esac
  total=$(( VB + ab ))
  # CODECS from B's actual output (equals $CODECS_STR by
  # construction — B forced A's profile/level — but the faithful
  # master declares what B produced, so probe B).
  bcodecs="$(avc1_string "$(probe "$OUT/b/hls/seg0.ts" v:0 stream=profile)" "$(probe "$OUT/b/hls/seg0.ts" v:0 stream=level)"),mp4a.40.2"
  w="$(probe "$OUT/b/hls/seg0.ts" v:0 stream=width)"
  h="$(probe "$OUT/b/hls/seg0.ts" v:0 stream=height)"
  fps="$(fps_decimal "$(probe "$OUT/b/hls/seg0.ts" v:0 stream=avg_frame_rate)")"
  local d
  for d in "$@"; do
    {
      echo "#EXTM3U"
      echo "#EXT-X-STREAM-INF:BANDWIDTH=${total},AVERAGE-BANDWIDTH=${total},VIDEO-RANGE=SDR,CODECS=\"${bcodecs}\",RESOLUTION=${w}x${h},FRAME-RATE=${fps}"
      echo "main.m3u8"
    } > "$d/master.m3u8"
  done
  echo "   faithful master: BANDWIDTH=AVERAGE-BANDWIDTH=${total} (video ${VB} + audio ${ab}), ${w}x${h} @ ${fps}"
}

# measured_rates <dir>: prints "peak avg" bitrates of the segments
# on disk — report data only, never written into a playlist.
measured_rates() {
  local total_bytes=0 total_dur=0 peak=0 f dur bytes rate
  for f in "$1"/hls/seg*.ts; do
    dur="$(fmtprobe "$f" duration)"
    bytes="$(stat -c %s "$f")"
    total_bytes=$(( total_bytes + bytes ))
    total_dur="$(awk -v a="$total_dur" -v b="$dur" '{ print a + b }' <<<"")"
    rate="$(awk -v b="$bytes" -v d="$dur" '{ print (b * 8) / d }' <<<"")"
    peak="$(awk -v a="$peak" -v b="$rate" '{ print (b > a) ? b : a }' <<<"")"
  done
  awk -v p="$peak" -v b="$total_bytes" -v d="$total_dur" \
    '{ printf "%d %d", p + 0.5, (b * 8) / d + 0.5 }' <<<""
}

# A's master: buildMasterPlaylist verbatim — VERSION:3 header, the
# constant CODECS string, BANDWIDTH = the source's overall bitrate.
{
  echo "#EXTM3U"
  echo "#EXT-X-VERSION:3"
  echo "#EXT-X-STREAM-INF:BANDWIDTH=${A_BANDWIDTH},CODECS=\"avc1.640028,mp4a.40.2\""
  echo "main.m3u8"
} > "$OUT/a/master.m3u8"

for r in a b c; do write_main "$OUT/$r"; done
write_master_faithful "$OUT/b" "$OUT/c"

# ---------------------------------------------------------------- index
{
  echo '<!doctype html><meta name="viewport" content="width=device-width, initial-scale=1">'
  echo '<title>GoFin HLS bake-off</title>'
  echo '<style>body{font-family:-apple-system,sans-serif;margin:2em}a{display:block;font-size:1.4em;margin:1em 0}</style>'
  echo '<h1>GoFin HLS bake-off</h1>'
  echo '<a href="a/master.m3u8">A — control (current GoFin shape)</a>'
  echo '<a href="b/master.m3u8">B — all-Jellyfin</a>'
  echo '<a href="c/master.m3u8">C — Jellyfin master only</a>'
} > "$OUT/index.html"

# -------------------------------------------------------------- summary
echo
echo "== summary =="
for r in a b c; do
  s0="$OUT/$r/hls/seg0.ts"
  echo "[$r] $(ls "$OUT/$r/hls"/seg*.ts | wc -l) segments"
  ffprobe -v error -select_streams v:0 -show_entries \
    stream=codec_name,profile,level,width,height -of default=noprint_wrappers=1 "$s0" | sed 's/^/    /'
  ffprobe -v error -select_streams a:0 -show_entries \
    stream=codec_name,channels,channel_layout -show_entries format=start_time \
    -of default=noprint_wrappers=1 "$s0" | sed 's/^/    /'
  echo "    master: $(grep EXT-X-STREAM-INF "$OUT/$r/master.m3u8")"
  read -r mpeak mavg <<<"$(measured_rates "$OUT/$r")"
  echo "    measured segments: peak ${mpeak} bit/s, average ${mavg} bit/s (report only — not declared)"
done
[ "$DRYRUN" = 1 ] && echo "NOTE: this was a CPU DRY RUN — A/C were NOT encoded by h264_vaapi."
echo "done: $OUT"
