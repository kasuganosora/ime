#!/usr/bin/env bash
# Build and install the Sora Fcitx5 addon and IBus engine.
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
PREFIX="${PREFIX:-/usr}"
CC="${CC:-gcc}"
CXX="${CXX:-g++}"
UNINSTALL=0

usage() {
  cat <<'EOF'
Usage: ./scripts/install-linux.sh [--uninstall]

Build Sora and install both Linux input methods:
  - Fcitx5
  - IBus

Environment:
  PREFIX   install prefix (default: /usr)
EOF
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --uninstall)
      UNINSTALL=1
      shift
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    *)
      echo "unknown argument: $1" >&2
      usage >&2
      exit 1
      ;;
  esac
done

if [[ "$(uname -s)" != "Linux" ]]; then
  echo "this installer only supports Linux" >&2
  exit 1
fi

need_cmd() {
  command -v "$1" >/dev/null 2>&1
}

as_root() {
  if [[ "$(id -u)" -eq 0 ]]; then
    "$@"
  elif need_cmd sudo; then
    sudo "$@"
  else
    echo "need root privileges to install system files" >&2
    exit 1
  fi
}

install_deps() {
  if need_cmd apt-get; then
    as_root apt-get update
    as_root apt-get install -y --no-install-recommends \
      build-essential \
      cmake \
      pkg-config \
      golang-go \
      libx11-6 xwayland libvulkan1 mesa-vulkan-drivers libfreetype6 fonts-noto-cjk \
      libibus-1.0-dev \
      ibus \
      libfcitx5core-dev \
      extra-cmake-modules \
      fcitx5
    return
  fi
  if need_cmd dnf; then
    as_root dnf install -y \
      gcc \
      gcc-c++ \
      make \
      cmake \
      pkgconf-pkg-config \
      golang \
      libX11 xorg-x11-server-Xwayland vulkan-loader mesa-vulkan-drivers freetype google-noto-sans-cjk-fonts \
      ibus \
      ibus-devel \
      fcitx5 \
      fcitx5-devel \
      extra-cmake-modules
    return
  fi
  if need_cmd pacman; then
    as_root pacman -Sy --needed --noconfirm \
      base-devel \
      cmake \
      pkgconf \
      go \
      libx11 xorg-xwayland vulkan-icd-loader vulkan-swrast freetype2 noto-fonts-cjk \
      ibus \
      fcitx5
    return
  fi
  echo "unsupported package manager; install gcc, cmake, Go, IBus, and Fcitx5 development packages first" >&2
  exit 1
}

check_go() {
  if ! need_cmd go; then
    echo "Go is required to build libimecore.so" >&2
    exit 1
  fi
  local version
  version="$(go env GOVERSION 2>/dev/null || true)"
  echo "using ${version:-go}"
}

restore_build_owner() {
  if [[ -d "$ROOT/build" && "$(id -u)" -ne 0 ]]; then
    as_root chown -R "$(id -u):$(id -g)" "$ROOT/build"
  fi
}

enable_imes() {
  local profile="${XDG_CONFIG_HOME:-$HOME/.config}/fcitx5/profile"
  if need_cmd fcitx5; then
    mkdir -p "$(dirname "$profile")"
    if [[ -f "$profile" ]]; then
      sed -i 's/^Name=imecore$/Name=sora/' "$profile"
      sed -i 's/^DefaultIM=imecore$/DefaultIM=sora/' "$profile"
    fi
    if [[ ! -f "$profile" ]]; then
      cat >"$profile" <<'EOF'
[Groups/0]
Name=Default
Default Layout=us
DefaultIM=sora

[Groups/0/Items/0]
Name=keyboard-us
Layout=

[Groups/0/Items/1]
Name=sora
Layout=
EOF
    elif ! grep -q '^Name=sora$' "$profile"; then
      local next
      next="$(grep -c '^\[Groups/0/Items/' "$profile" || true)"
      cat >>"$profile" <<EOF

[Groups/0/Items/${next}]
Name=sora
Layout=
EOF
    fi
  fi

  if need_cmd gsettings; then
    local current
    current="$(gsettings get org.freedesktop.ibus.general preload-engines 2>/dev/null || true)"
    if [[ -n "$current" && "$current" != *"'sora'"* ]]; then
      if [[ "$current" == "@as []" || "$current" == "[]" ]]; then
        gsettings set org.freedesktop.ibus.general preload-engines "['sora']" >/dev/null 2>&1 || true
      else
        gsettings set org.freedesktop.ibus.general preload-engines "${current%]}, 'sora']" >/dev/null 2>&1 || true
      fi
    fi
  fi
}

reload_imes() {
  if need_cmd ibus; then
    ibus write-cache >/dev/null 2>&1 || true
    if ibus address >/dev/null 2>&1; then
      ibus restart >/dev/null 2>&1 || true
    fi
  fi
  if need_cmd fcitx5-remote; then
    fcitx5-remote -r >/dev/null 2>&1 || true
  fi
}

print_enable_help() {
  cat <<EOF

Installed Sora for Fcitx5 and IBus.

Enable Fcitx5:
  1. Restart Fcitx5, or log out and back in.
  2. Open fcitx5-configtool and add Sora.
  3. Switch to Sora, then type pinyin such as nihao.

Enable IBus:
  1. Restart IBus: ibus restart
  2. Open ibus-setup and add Sora.
  3. Switch to Sora, then type pinyin such as nihao.

Preferences: ${PREFIX}/bin/sora-preferences
Dictionaries: ${PREFIX}/share/imecore
User dictionary: \$XDG_DATA_HOME/imecore/user.dict or ~/.local/share/imecore/user.dict
EOF
}

cd "$ROOT"

if [[ "$UNINSTALL" -eq 1 ]]; then
  as_root make uninstall PREFIX="$PREFIX" CC="$CC" CXX="$CXX"
  restore_build_owner
  if need_cmd ldconfig; then
    as_root ldconfig
  fi
  reload_imes
  echo "uninstalled Sora Linux input methods"
  exit 0
fi

install_deps
check_go

export CC CXX

make linux PREFIX="$PREFIX" CC="$CC" CXX="$CXX"
as_root make install PREFIX="$PREFIX" CC="$CC" CXX="$CXX"
restore_build_owner
if need_cmd ldconfig; then
  as_root ldconfig
fi
enable_imes
reload_imes
print_enable_help
