#!/usr/bin/env bash
set -euo pipefail

# Installs mkvauto on Arch Linux: dependencies (pacman and AUR), the sg
# kernel module and optical group MakeMKV needs, then builds mkvauto and
# installs it. mkvauto writes its own config, presets and finds the drives
# on its first start, and asks for the MakeMKV key there.

readonly BLUE='\033[0;34m'
readonly GREEN='\033[0;32m'
readonly YELLOW='\033[1;33m'
readonly RED='\033[0;31m'
readonly RESET='\033[0m'
readonly BUILD_TAGS="desktop,production,webkit2_41"
readonly REPO_NAME="mkvauto-local"

info() { echo -e "${BLUE}[INFO]${RESET} $1"; }
success() { echo -e "${GREEN}[OK]${RESET} $1"; }
warn() { echo -e "${YELLOW}[WARN]${RESET} $1"; }
fail() {
  echo -e "${RED}[ERROR]${RESET} $1" >&2
  exit 1
}

# aur_helper prints yay or paru, whichever is installed.
aur_helper() {
  local helper
  for helper in yay paru; do
    if command -v "$helper" >/dev/null; then
      echo "$helper"
      return
    fi
  done
  fail "No AUR helper found. Install yay or paru first:
  git clone https://aur.archlinux.org/yay.git && cd yay && makepkg -si"
}

install_dependencies() {
  local helper="$1"
  local deps=(
    go             # builds mkvauto
    handbrake-cli  # encodes
    ffmpeg         # inspects movies to pick encoder settings
    tesseract      # reads picture subtitles into text (with PP-OCR)
    tesseract-data-eng
    git
    base-devel
    webkit2gtk-4.1 # the desktop window
    clang          # grav1synth's ffmpeg bindings
  )
  # Rust builds grav1synth, which mkvauto embeds; rustup users have cargo
  # already (the rust package would conflict with rustup).
  if ! command -v cargo >/dev/null; then
    deps+=(rust)
  fi
  info "Installing packages..."
  sudo pacman -S --needed --noconfirm "${deps[@]}"
  info "Installing MakeMKV from the AUR (this may take a while)..."
  "$helper" -S --needed --noconfirm makemkv
  success "Dependencies installed"
}

# setup_drive_access loads the sg module (now and at boot) and adds the
# user to the optical group. It prints "restart" when the group changed.
setup_drive_access() {
  if ! lsmod | grep -q '^sg '; then
    sudo modprobe sg
  fi
  if [[ ! -f /etc/modules-load.d/sg.conf ]]; then
    echo sg | sudo tee /etc/modules-load.d/sg.conf >/dev/null
  fi
  if ! id -nG "$USER" | grep -qw optical; then
    sudo usermod -aG optical "$USER"
    echo restart
  fi
}

build() {
  info "Building mkvauto..."
  go generate ./internal/tools
  go build -trimpath -tags "$BUILD_TAGS" -o mkvauto .
  success "Built $(./mkvauto --version)"
}

# launcher_files writes the app launcher entry and icon into share_dir
# (an XDG data dir), with Exec set to binary.
launcher_files() {
  local binary="$1" share_dir="$2"
  install -d "$share_dir/applications" "$share_dir/icons/hicolor/256x256/apps"
  sed "s|^Exec=.*|Exec=$binary|" build/mkvauto.desktop \
    >"$share_dir/applications/mkvauto.desktop"
  install -m644 build/appicon.png "$share_dir/icons/hicolor/256x256/apps/mkvauto.png"
}

# install_home installs into ~/.local; this copy updates itself from
# GitHub releases.
install_home() {
  local web_dir="$HOME/.local/share/mkvauto/web"
  install -Dm755 mkvauto "$HOME/.local/bin/mkvauto"
  mkdir -p "$(dirname "$web_dir")"
  rm -rf "$web_dir"
  cp -r frontend "$web_dir"
  rm -rf "$web_dir/tests"
  launcher_files "$HOME/.local/bin/mkvauto" "$HOME/.local/share"
  if [[ ":$PATH:" != *":$HOME/.local/bin:"* ]]; then
    warn "Add ~/.local/bin to your PATH to run mkvauto by name"
  fi
  success "Installed to ~/.local/bin/mkvauto (updates itself)"
}

install_system() {
  sudo install -Dm755 mkvauto /usr/local/bin/mkvauto
  sudo rm -rf /usr/share/mkvauto/web
  sudo install -d /usr/share/mkvauto
  sudo cp -r frontend /usr/share/mkvauto/web
  sudo rm -rf /usr/share/mkvauto/web/tests
  sudo bash -c "$(declare -f launcher_files); launcher_files /usr/local/bin/mkvauto /usr/local/share"
  success "Installed to /usr/local/bin/mkvauto (update by running this again)"
}

# write_pkgbuild writes a PKGBUILD that builds this checkout.
write_pkgbuild() {
  local version="$1"
  cat >PKGBUILD <<EOF
pkgname=mkvauto
pkgver=$version
pkgrel=1
pkgdesc="Automated MakeMKV ripping and HandBrake encoding"
arch=('x86_64')
url="https://github.com/mmzim05/mkvauto"
license=('GPL-3.0-or-later')
depends=('makemkv' 'handbrake-cli' 'ffmpeg' 'webkit2gtk-4.1'
  'tesseract' 'tesseract-data-eng')
makedepends=('go' 'cargo' 'clang' 'git')

build() {
  cd "\$startdir"
  export GOFLAGS="-buildmode=pie -trimpath -modcacherw"
  go generate ./internal/tools
  go build -tags $BUILD_TAGS -o mkvauto .
}

package() {
  cd "\$startdir"
  install -Dm755 mkvauto "\$pkgdir/usr/bin/mkvauto"
  install -d "\$pkgdir/usr/lib/modules-load.d"
  echo sg >"\$pkgdir/usr/lib/modules-load.d/mkvauto.conf"
  install -d "\$pkgdir/usr/share/mkvauto"
  cp -r frontend "\$pkgdir/usr/share/mkvauto/web"
  rm -rf "\$pkgdir/usr/share/mkvauto/web/tests"
  install -Dm644 build/mkvauto.desktop \\
    "\$pkgdir/usr/share/applications/mkvauto.desktop"
  install -Dm644 build/appicon.png \\
    "\$pkgdir/usr/share/icons/hicolor/256x256/apps/mkvauto.png"
  install -Dm644 example.config.txt \\
    "\$pkgdir/usr/share/doc/mkvauto/example.config.txt"
}
EOF
}

# install_package builds a pacman package into a local repository and
# installs it from there.
install_package() {
  local version repo_dir package
  version="$(./mkvauto --version)"
  version="${version#mkvauto }"
  repo_dir="$HOME/.local/share/$REPO_NAME"
  write_pkgbuild "$version"
  makepkg -sf
  mkdir -p "$repo_dir"
  for package in mkvauto-*.pkg.tar.zst; do
    cp -- "$package" "$repo_dir/"
    repo-add -n -R "$repo_dir/$REPO_NAME.db.tar.gz" "$repo_dir/$package"
  done
  if ! grep -q "^\[$REPO_NAME\]" /etc/pacman.conf; then
    printf '\n[%s]\nSigLevel = Optional TrustAll\nServer = file://%s\n' \
      "$REPO_NAME" "$repo_dir" | sudo tee -a /etc/pacman.conf >/dev/null
  fi
  sudo pacman -Sy --noconfirm mkvauto
  success "Installed with pacman (update by running this again)"
}

choose_install() {
  local choice
  echo
  echo "Install mkvauto:"
  echo "  1) In ~/.local, updates itself (recommended)"
  echo "  2) In /usr/local, for every user"
  echo "  3) As a pacman package from a local repository"
  read -r -p "Choose [1-3, default 1]: " choice
  case "${choice:-1}" in
    1) install_home ;;
    2) install_system ;;
    3) install_package ;;
    *) fail "No such choice: $choice" ;;
  esac
}

main() {
  local helper needs_restart answer
  if [[ "$EUID" -eq 0 ]]; then
    fail "Run this as your own user, not root"
  fi
  cd "$(dirname "$(readlink -f "${BASH_SOURCE[0]}")")"
  helper="$(aur_helper)"
  install_dependencies "$helper"
  needs_restart="$(setup_drive_access)"
  build
  choose_install
  echo
  success "Done. Run: mkvauto"
  info "On its first start it writes its config, finds the drives"
  info "and asks for the MakeMKV key."
  if [[ "$needs_restart" == restart ]]; then
    warn "You joined the optical group: log out or restart to read discs."
    read -r -p "Restart now? [y/N]: " answer
    if [[ "$answer" =~ ^[Yy]$ ]]; then
      sudo reboot
    fi
  fi
}

main "$@"
