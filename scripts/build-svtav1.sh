#!/usr/bin/env bash
set -euo pipefail

# Builds mainline SVT-AV1 SvtAv1EncApp in user space (no sudo) and installs it
# into $PREFIX/bin (default ~/.local). The final encode pipes ffmpeg into
# SvtAv1EncApp (internal/profile/finalencode.go). Needs git, cmake, a C/C++
# compiler and nasm. Heavy: run it under taskset/nice if the machine is busy.
#   PREFIX=~/.local VERSION=v4.3.0 JOBS=8 scripts/build-svtav1.sh

readonly REPO_URL="https://gitlab.com/AOMediaCodec/SVT-AV1.git"
readonly VERSION="${VERSION:-v4.3.0}"
readonly PREFIX="${PREFIX:-$HOME/.local}"
readonly JOBS="${JOBS:-$(nproc)}"

main() {
  local src_dir build_dir
  src_dir="${XDG_CACHE_HOME:-$HOME/.cache}/mkvauto/svtav1-src"
  build_dir="$src_dir/build"

  if [[ ! -d "$src_dir/.git" ]]; then
    git clone --quiet "$REPO_URL" "$src_dir"
  fi
  git -C "$src_dir" fetch --quiet --tags origin
  git -C "$src_dir" checkout --quiet "$VERSION"
  cmake -S "$src_dir" -B "$build_dir" -G Ninja -DCMAKE_BUILD_TYPE=Release \
    -DBUILD_SHARED_LIBS=OFF -DBUILD_DEC=OFF -DBUILD_TESTING=OFF \
    -DCMAKE_INSTALL_PREFIX="$PREFIX"
  cmake --build "$build_dir" --parallel "$JOBS" --target SvtAv1EncApp
  install -D -m 755 "$src_dir/Bin/Release/SvtAv1EncApp" "$PREFIX/bin/SvtAv1EncApp"
  "$PREFIX/bin/SvtAv1EncApp" --version | head -1
}

main "$@"
