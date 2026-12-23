#!/usr/bin/env bash
set -euo pipefail

# Builds the pinned grav1synth release that mkvauto embeds
# (internal/tools/bin/grav1synth). Needs git, cargo, clang and the ffmpeg
# development files (PKG_CONFIG_PATH when they are not installed system-wide).
# Run by "go generate ./internal/tools".
#
# grav1synth-grain-flag.patch: upstream damages AV1 streams whose sequence
# header ends its last flag on a byte border, which is every NTSC DVD size
# (issue #134). Drop it when the pinned commit has the fix.

readonly REPO_URL="https://github.com/rust-av/grav1synth.git"
readonly COMMIT="b3022cffeb24498e6a58f14d4b3114e9976b22a9"

main() {
  local script_dir out_dir src_dir
  script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
  out_dir="$script_dir/../internal/tools/bin"
  src_dir="${XDG_CACHE_HOME:-$HOME/.cache}/mkvauto/grav1synth-src"

  if [[ ! -d "$src_dir/.git" ]]; then
    git clone --quiet "$REPO_URL" "$src_dir"
  fi
  git -C "$src_dir" fetch --quiet origin
  git -C "$src_dir" checkout --quiet --force "$COMMIT"
  git -C "$src_dir" apply "$script_dir/grav1synth-grain-flag.patch"
  cargo build --release --locked --manifest-path "$src_dir/Cargo.toml"
  mkdir -p "$out_dir"
  install -m 755 "$src_dir/target/release/grav1synth" "$out_dir/grav1synth"
  echo "grav1synth $COMMIT -> $out_dir/grav1synth"
}

main "$@"
