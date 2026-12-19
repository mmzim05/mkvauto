#!/usr/bin/env bash
set -euo pipefail

# Runs the encoder tuning experiments of #108 and #105 on a machine with
# many cores (shire): for every clips file in CLIPS it runs ab-av1's CRF
# search and mkvauto's CRF curve (scores of every second CRF against the
# floors, with the saving of each against the clips), and leaves one text
# file per film and tool in OUT. Clips stand in for the raw: their video is
# the raw's video, so the saving is the video's.
#
# Usage: shire-run.sh CLIPS_DIR OUT_DIR   (mkvauto, HandBrakeCLI, ffmpeg with
# libvmaf and ab-av1 on the PATH)

run_film() {
  local clip="$1" out="$2" name
  name="$(basename "$clip" .mkv)"
  local start
  start=$(date +%s)
  ab-av1 crf-search -i "$clip" --preset 4 --min-vmaf 96 \
    --max-encoded-percent 100 --samples 4 --sample-duration 15s \
    --pix-format yuv420p10le -v >"$out/ab-av1 - $name.txt" 2>&1 || true
  echo "wall_seconds $(($(date +%s) - start))" >>"$out/ab-av1 - $name.txt"
  start=$(date +%s)
  mkvauto clips curve "$clip" >"$out/curve - $name.txt" 2>&1 || true
  echo "wall_seconds $(($(date +%s) - start))" >>"$out/curve - $name.txt"
}

main() {
  if [[ $# -ne 2 ]]; then
    echo "Usage: $0 CLIPS_DIR OUT_DIR" >&2
    exit 1
  fi
  local clips="$1" out="$2" clip
  mkdir -p "$out"
  export MKVAUTO_CLIPS_DIR="$clips" AB_AV1_TEMP_DIR="$out/tmp"
  mkdir -p "$AB_AV1_TEMP_DIR"
  for clip in "$clips"/*.mkv; do
    run_film "$clip" "$out"
  done
  rm -rf "$AB_AV1_TEMP_DIR"
  echo done >"$out/finished"
}

main "$@"
