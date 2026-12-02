#!/usr/bin/env bash
set -euo pipefail

# Removes mkvauto as install.sh installed it: the pacman package and its
# local repository, or the copy in /usr/local or ~/.local. The config and
# queue go only when asked; the movie library is never touched.

readonly BLUE='\033[0;34m'
readonly GREEN='\033[0;32m'
readonly YELLOW='\033[1;33m'
readonly RESET='\033[0m'
readonly REPO_NAME="mkvauto-local"

info() { echo -e "${BLUE}[INFO]${RESET} $1"; }
success() { echo -e "${GREEN}[OK]${RESET} $1"; }
warn() { echo -e "${YELLOW}[WARN]${RESET} $1"; }

# confirm asks a yes/no question; the default is no.
confirm() {
  local answer
  read -r -p "$1 [y/N]: " answer
  [[ "$answer" =~ ^[Yy]$ ]]
}

remove_package() {
  local repo_dir="$HOME/.local/share/$REPO_NAME"
  sudo pacman -Rns mkvauto
  if grep -q "^\[$REPO_NAME\]" /etc/pacman.conf &&
    confirm "Remove the $REPO_NAME repository from pacman.conf?"; then
    sudo sed -i "/^\[$REPO_NAME\]$/,/^Server = file:/d" /etc/pacman.conf
    rm -rf "$repo_dir"
    success "Removed the local repository"
  fi
}

remove_copies() {
  local found=false
  if [[ -f /usr/local/bin/mkvauto ]]; then
    sudo rm -f /usr/local/bin/mkvauto
    sudo rm -rf /usr/share/mkvauto
    sudo rm -f /usr/local/share/applications/mkvauto.desktop \
      /usr/local/share/icons/hicolor/256x256/apps/mkvauto.png
    success "Removed /usr/local/bin/mkvauto"
    found=true
  fi
  if [[ -f "$HOME/.local/bin/mkvauto" ]]; then
    rm -f "$HOME/.local/bin/mkvauto"
    rm -rf "$HOME/.local/share/mkvauto"
    rm -f "$HOME/.local/share/applications/mkvauto.desktop" \
      "$HOME/.local/share/icons/hicolor/256x256/apps/mkvauto.png"
    success "Removed ~/.local/bin/mkvauto"
    found=true
  fi
  if [[ "$found" == false ]]; then
    warn "No installed mkvauto found"
  fi
}

remove_settings() {
  if confirm "Remove the settings (~/.config/mkvauto)?"; then
    rm -rf "$HOME/.config/mkvauto"
    success "Removed ~/.config/mkvauto"
  fi
  if confirm "Remove the queue, workers and logs (~/.mkvauto)?"; then
    rm -rf "$HOME/.mkvauto"
    success "Removed ~/.mkvauto"
  fi
}

main() {
  warn "This removes mkvauto. Your movie library is kept."
  if ! confirm "Continue?"; then
    info "Nothing removed"
    exit 0
  fi
  if pacman -Qi mkvauto >/dev/null 2>&1; then
    remove_package
  fi
  remove_copies
  remove_settings
  success "Done"
  info "MakeMKV, HandBrake and your optical group membership are kept."
}

main "$@"
