#!/usr/bin/env bash
set -euo pipefail

# Publishes the version in internal/update/update.go as a GitHub release:
# builds the desktop binary, packs it with frontend/ into
# mkvauto-<version>-linux-x86_64.tar.gz plus its .sha256 (what the in-app
# updater downloads), and the worker build: the headless binary built in
# the Docker image's Debian (mkvauto-worker-<version>-linux-x86_64.tar.gz
# plus .sha256, what encode workers install when the app asks), tags
# v<version> and creates the release with gh.
# Raise the version in internal/update/update.go and commit it first.

readonly VERSION_FILE="internal/update/update.go"
readonly BUILD_TAGS="desktop,production,webkit2_41"

# stage is the build folder, removed on exit (the trap outlives main).
stage=""

repo_version() {
  sed -n 's/^const Version = "\([0-9.]*\)"$/\1/p' "$VERSION_FILE"
}

check_ready() {
  local version="$1"
  if [[ -z "$version" ]]; then
    echo "Error: no version in $VERSION_FILE" >&2
    exit 1
  fi
  if [[ -n "$(git status --porcelain)" ]]; then
    echo "Error: commit or stash your changes first" >&2
    exit 1
  fi
  if git rev-parse -q --verify "refs/tags/v$version" >/dev/null; then
    echo "Error: v$version is already tagged; raise the version" >&2
    exit 1
  fi
}

# check_tuning reruns the encoder selector on the test clips and compares
# it with internal/profile/testdata/baseline.json (clips tune --check): a
# release must not make a film worse. It is skipped, with a message, when
# there is no baseline or no clips folder (CI), or MKVAUTO_SKIP_TUNE_CHECK=1.
check_tuning() {
  local binary="$1"
  if [[ "${MKVAUTO_SKIP_TUNE_CHECK:-}" == "1" ]]; then
    echo "Tuning check skipped (MKVAUTO_SKIP_TUNE_CHECK=1)"
    return
  fi
  if [[ ! -f internal/profile/testdata/baseline.json ]]; then
    echo "Tuning check skipped: no baseline yet"
    return
  fi
  if ! "$binary" clips tune --check; then
    echo "Error: the encoder tuning regressed against the baseline" >&2
    exit 1
  fi
}

build_archive() {
  local version="$1" stage="$2" archive="$3"
  # Always: an older copy may lack a newer pin or patch (quick when built).
  go generate ./internal/tools
  go build -trimpath -tags "$BUILD_TAGS" -o "$stage/mkvauto" .
  if [[ "$("$stage/mkvauto" --version)" != "mkvauto $version" ]]; then
    echo "Error: the build does not report mkvauto $version" >&2
    exit 1
  fi
  check_tuning "$stage/mkvauto"
  cp -r frontend "$stage/frontend"
  rm -rf "$stage/frontend/tests" # the page tests are not part of the page
  tar -C "$stage" -czf "$archive" mkvauto frontend
  (cd "$(dirname "$archive")" &&
    sha256sum "$(basename "$archive")" >"$(basename "$archive").sha256")
}

# build_worker_archive packs the headless binary of the Docker image's
# app stage, which runs in the worker image and on newer systems.
build_worker_archive() {
  local version="$1" stage="$2" archive="$3" image="mkvauto-release-worker"
  local container
  docker build --quiet --target app -t "$image" . >/dev/null
  container="$(docker create "$image")"
  docker cp "$container:/out/mkvauto" "$stage/mkvauto"
  docker rm "$container" >/dev/null
  if [[ "$("$stage/mkvauto" --version)" != "mkvauto $version" ]]; then
    echo "Error: the worker build does not report mkvauto $version" >&2
    exit 1
  fi
  tar -C "$stage" -czf "$archive" mkvauto
  (cd "$(dirname "$archive")" &&
    sha256sum "$(basename "$archive")" >"$(basename "$archive").sha256")
}

main() {
  local version archive
  cd "$(dirname "${BASH_SOURCE[0]}")/.."
  version="$(repo_version)"
  check_ready "$version"
  stage="$(mktemp -d)"
  trap 'rm -rf "$stage"' EXIT
  mkdir -p dist
  archive="dist/mkvauto-$version-linux-x86_64.tar.gz"
  build_archive "$version" "$stage" "$archive"
  worker="dist/mkvauto-worker-$version-linux-x86_64.tar.gz"
  mkdir "$stage/worker"
  build_worker_archive "$version" "$stage/worker" "$worker"
  git tag -a "v$version" -m "mkvauto $version"
  git push origin "v$version"
  gh release create "v$version" "$archive" "$archive.sha256" \
    "$worker" "$worker.sha256" \
    --title "mkvauto $version" --generate-notes
  echo "Released mkvauto $version"
}

main "$@"
