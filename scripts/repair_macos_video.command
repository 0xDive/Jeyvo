#!/usr/bin/env bash
# Jeyvo 4.56 — optional, non-destructive QuickTime rescue helper.
# Usage: ./repair_macos_video.command '/path/to/video.mp4' [--inspect|--copy|--recode]
# Default is COPY (lossless remux). --recode is intentionally opt-in.
set -euo pipefail
if [[ $# -lt 1 || $# -gt 2 ]]; then
  printf 'Usage: %s "/path/to/video.mp4" [--inspect|--copy|--recode]\n' "$0" >&2
  exit 2
fi
if ! command -v ffmpeg >/dev/null 2>&1 || ! command -v ffprobe >/dev/null 2>&1; then
  echo 'Install FFmpeg/FFprobe first (for macOS: brew install ffmpeg).' >&2
  exit 1
fi
source_file="$1"
mode="${2:---copy}"
if [[ ! -f "$source_file" || ( "$mode" != "--inspect" && "$mode" != "--copy" && "$mode" != "--recode" ) ]]; then
  echo 'The source must be an existing regular file, and mode must be --inspect, --copy or --recode.' >&2
  exit 2
fi
if [[ "$mode" == "--inspect" ]]; then
  echo 'MP4/QuickTime format inspection (does not decode every frame):'
  ffprobe -v error -show_entries     'stream=codec_type,codec_name,codec_tag_string,profile,pix_fmt,width,height,sample_rate:format=duration'     -of default=noprint_wrappers=1 "$source_file"
  echo 'This report cannot establish VideoToolbox/QuickTime playback compatibility.'
  exit 0
fi
folder="$(cd "$(dirname "$source_file")" && pwd -P)"
file="$(basename "$source_file")"
file="${file%.*}"
if [[ "$mode" == "--copy" ]]; then
  final="$folder/$file - quicktime-remux.mp4"
else
  final="$folder/$file - quicktime-h264.mp4"
fi
if [[ -e "$final" ]]; then
  echo "Refusing to overwrite: $final" >&2
  exit 1
fi
# A temp path with an .mp4 suffix tells FFmpeg to use the correct muxer.
pending="$final.partial.mp4"
if [[ -e "$pending" ]]; then
  echo "A partial output already exists; inspect it first: $pending" >&2
  exit 1
fi
if [[ "$mode" == "--copy" ]]; then
  echo 'Lossless remux: no audio/video re-encoding.'
  ffmpeg -hide_banner -nostdin -fflags +genpts -i "$source_file" \
    -map '0:v:0' -map '0:a:0?' -c copy -sn -dn -copytb 1 \
    -avoid_negative_ts make_zero -movflags +faststart -f mp4 "$pending"
else
  echo 'Compatibility re-encode selected: H.264 8-bit yuv420p + AAC. Large videos take time.'
  ffmpeg -hide_banner -nostdin -fflags +genpts -err_detect explode -xerror \
    -i "$source_file" -map '0:v:0' -map '0:a:0?' \
    -c:v libx264 -preset medium -crf 18 -profile:v high \
    -pix_fmt yuv420p -fps_mode:v:0 passthrough -tag:v avc1 \
    -c:a aac -b:a 192k -avoid_negative_ts make_zero \
    -movflags +faststart -f mp4 "$pending"
fi
# Decode every video frame before publishing. Strict decode can discover input
# corruption; it does not emulate VideoToolbox or guarantee QuickTime playback.
if ! ffmpeg -hide_banner -nostdin -v error -xerror -err_detect explode \
  -i "$pending" -map '0:v:0' -map '0:a:0?' -f null -; then
  echo "Decoded output failed quality checks; retaining original and suspect file: $pending" >&2
  exit 1
fi
# Prevent a readable but time-shifted 4-hour output from being published.
original_duration="$(ffprobe -v error -show_entries format=duration -of default=noprint_wrappers=1:nokey=1 "$source_file")"
result_duration="$(ffprobe -v error -show_entries format=duration -of default=noprint_wrappers=1:nokey=1 "$pending")"
if ! awk -v before="$original_duration" -v after="$result_duration" 'BEGIN {
  if (before <= 0 || after <= 0) exit 1;
  delta = before - after; if (delta < 0) delta = -delta;
  tol = before * 0.001; if (tol < 2.5) tol = 2.5; if (tol > 15) tol = 15;
  if (delta > tol) exit 1;
}'; then
  echo "Duration mismatch ($original_duration -> $result_duration seconds): leaving result uncommitted: $pending" >&2
  exit 1
fi
ffprobe -v error -show_entries 'stream=codec_name,pix_fmt,profile,codec_tag_string:format=duration' -of default=noprint_wrappers=1 "$pending"
# Atomic, no-clobber publish on the same volume. `mv -n` can silently
# succeed without publishing when another process creates the output first.
if ! ln "$pending" "$final"; then
  echo "Could not publish without overwriting an existing file. Original and temporary result preserved: $pending" >&2
  exit 1
fi
rm -- "$pending"
echo "Created: $final"
echo 'Original was not changed. Test the new file in QuickTime before removing any backups.'
