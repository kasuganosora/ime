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
      libfcitx5config-dev \
      libfcitx5utils-dev \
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
  if [[ ! -d "$ROOT/build" ]]; then
    return
  fi
  if [[ "$(id -u)" -ne 0 ]]; then
    as_root chown -R "$(id -u):$(id -g)" "$ROOT/build"
  elif [[ -n "${SUDO_USER:-}" && "$SUDO_USER" != "root" ]]; then
    chown -R "${SUDO_UID:-$SUDO_USER}:${SUDO_GID:-$SUDO_USER}" "$ROOT/build" 2>/dev/null || true
  fi
}

as_desktop_user() {
  if [[ "$(id -u)" -eq 0 && -n "${SUDO_USER:-}" && "$SUDO_USER" != "root" ]] && need_cmd sudo; then
    local uid home runtime bus_addr
    uid="$(id -u "$SUDO_USER" 2>/dev/null || true)"
    home="$(getent passwd "$SUDO_USER" 2>/dev/null | cut -d: -f6 || true)"
    runtime="/run/user/${uid}"
    bus_addr="${DBUS_SESSION_BUS_ADDRESS:-}"
    if [[ -z "$bus_addr" && -n "$uid" && -S "${runtime}/bus" ]]; then
      bus_addr="unix:path=${runtime}/bus"
    fi
    sudo -u "$SUDO_USER" env \
      HOME="${home:-/home/$SUDO_USER}" \
      XDG_RUNTIME_DIR="${XDG_RUNTIME_DIR:-$runtime}" \
      DBUS_SESSION_BUS_ADDRESS="$bus_addr" \
      "$@"
  else
    "$@"
  fi
}

user_home() {
  if [[ "$(id -u)" -eq 0 && -n "${SUDO_USER:-}" && "$SUDO_USER" != "root" ]]; then
    local home
    home="$(getent passwd "$SUDO_USER" 2>/dev/null | cut -d: -f6 || true)"
    echo "${home:-/home/$SUDO_USER}"
  else
    echo "$HOME"
  fi
}

enable_imes() {
  local target_home profile
  target_home="$(user_home)"
  profile="${XDG_CONFIG_HOME:-$target_home/.config}/fcitx5/profile"
  if need_cmd fcitx5; then
    as_desktop_user mkdir -p "$(dirname "$profile")"
    if [[ -f "$profile" ]]; then
      as_desktop_user sed -i 's/^Name=imecore$/Name=sora/' "$profile"
      as_desktop_user sed -i 's/^DefaultIM=imecore$/DefaultIM=sora/' "$profile"
    fi
    if [[ ! -f "$profile" ]]; then
      as_desktop_user tee "$profile" >/dev/null <<'EOF'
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

[Groups/0/Items/2]
Name=sora-ja
Layout=
EOF
    else
      local engine next
      for engine in sora sora-ja; do
        if grep -q "^Name=${engine}$" "$profile"; then
          continue
        fi
        next="$(grep -c '^\[Groups/0/Items/' "$profile" || true)"
        as_desktop_user tee -a "$profile" >/dev/null <<EOF

[Groups/0/Items/${next}]
Name=${engine}
Layout=
EOF
      done
    fi
  fi

  if need_cmd gsettings; then
    local changed engine current
    current="$(as_desktop_user gsettings get org.freedesktop.ibus.general preload-engines 2>/dev/null || true)"
    if [[ -n "$current" ]]; then
      changed=0
      for engine in sora sora-ja; do
        if [[ "$current" != *"'${engine}'"* ]]; then
          if [[ "$current" == "@as []" || "$current" == "[]" ]]; then
            current="['${engine}']"
          else
            current="${current%]}, '${engine}']"
          fi
          changed=1
        fi
      done
      if [[ "$changed" -eq 1 ]]; then
        as_desktop_user gsettings set org.freedesktop.ibus.general preload-engines "$current" >/dev/null 2>&1 || true
      fi
    fi

    local sources
    sources="$(as_desktop_user gsettings get org.gnome.desktop.input-sources sources 2>/dev/null || true)"
    if [[ -n "$sources" ]]; then
      changed=0
      for engine in sora sora-ja; do
        if [[ "$sources" != *"('ibus', '${engine}')"* ]]; then
          if [[ "$sources" == "@a(ss) []" || "$sources" == "[]" ]]; then
            sources="[('xkb', 'us'), ('ibus', '${engine}')]"
          else
            sources="${sources%]}, ('ibus', '${engine}')]"
          fi
          changed=1
        fi
      done
      if [[ "$changed" -eq 1 ]]; then
        as_desktop_user gsettings set org.gnome.desktop.input-sources sources "$sources" >/dev/null 2>&1 || true
      fi
    fi
  fi
}

disable_imes() {
  local target_home profile
  target_home="$(user_home)"
  profile="${XDG_CONFIG_HOME:-$target_home/.config}/fcitx5/profile"
  if [[ -f "$profile" ]] && need_cmd python3; then
    as_desktop_user python3 - "$profile" <<'PY' || true
from pathlib import Path
import re, sys

path = Path(sys.argv[1])
text = path.read_text(encoding="utf-8", errors="surrogateescape")
if "sora" in text or "imecore" in text:
    blocks = re.split(r"(?m)(?=^\[)", text)
    kept = []
    item_idx = {}
    for blk in blocks:
        m = re.match(r"^\[(Groups/\d+)/Items/\d+\]\r?\n", blk)
        if m:
            if re.search(r"(?m)^Name=(sora-ja|sora|imecore)[ \t]*\r?$", blk):
                continue
            grp = m.group(1)
            idx = item_idx.get(grp, 0)
            item_idx[grp] = idx + 1
            blk = re.sub(r"^\[Groups/\d+/Items/\d+\]", f"[{grp}/Items/{idx}]", blk, count=1)
        else:
            blk = re.sub(r"(?m)^DefaultIM=(sora-ja|sora|imecore)[ \t]*\r?$", "DefaultIM=", blk)
        kept.append(blk)
    path.write_text("".join(kept).lstrip("\r\n"), encoding="utf-8", errors="surrogateescape")
PY
  fi

  if need_cmd gsettings && need_cmd python3; then
    local current cleaned
    current="$(as_desktop_user gsettings get org.freedesktop.ibus.general preload-engines 2>/dev/null || true)"
    if [[ -n "$current" && ( "$current" == *"'sora'"* || "$current" == *"'sora-ja'"* ) ]]; then
      cleaned="$(python3 - "$current" <<'PY'
import ast, sys
raw = sys.argv[1].strip()
if raw.startswith("@as "):
    raw = raw[4:]
items = [x for x in ast.literal_eval(raw) if x not in ("sora", "sora-ja")]
print("@as []" if not items else repr(items))
PY
)" || cleaned=""
      if [[ -n "$cleaned" ]]; then
        as_desktop_user gsettings set org.freedesktop.ibus.general preload-engines "$cleaned" >/dev/null 2>&1 || true
      fi
    fi

    local sources cleaned_sources
    sources="$(as_desktop_user gsettings get org.gnome.desktop.input-sources sources 2>/dev/null || true)"
    if [[ -n "$sources" && ( "$sources" == *"'sora'"* || "$sources" == *"'sora-ja'"* ) ]]; then
      cleaned_sources="$(python3 - "$sources" <<'PY'
import ast, sys
raw = sys.argv[1].strip()
if raw.startswith("@a(ss) "):
    raw = raw[7:]
items = [x for x in ast.literal_eval(raw) if x not in (("ibus", "sora"), ("ibus", "sora-ja"))]
print("@a(ss) []" if not items else repr(items))
PY
)" || cleaned_sources=""
      if [[ -n "$cleaned_sources" ]]; then
        as_desktop_user gsettings set org.gnome.desktop.input-sources sources "$cleaned_sources" >/dev/null 2>&1 || true
      fi
    fi
  fi
}

reload_imes() {
  if need_cmd ibus; then
    as_desktop_user ibus write-cache >/dev/null 2>&1 || true
    if as_desktop_user ibus address >/dev/null 2>&1; then
      as_desktop_user ibus restart >/dev/null 2>&1 || true
    fi
  fi
  if need_cmd fcitx5-remote; then
    as_desktop_user fcitx5-remote -r >/dev/null 2>&1 || true
  fi
}

print_enable_help() {
  cat <<EOF

Installed Sora for Fcitx5 and IBus.

Enable Fcitx5:
  1. Restart Fcitx5, or log out and back in.
  2. Open fcitx5-configtool and add Sora (Chinese) or Sora 日本語 (Japanese).
  3. Switch to Sora, then type pinyin such as nihao; Sora 日本語 accepts romaji such as nihongo.

Enable IBus (GNOME / Ubuntu / Fedora / XFCE):
  1. On GNOME: open Settings -> Keyboard -> Input Sources -> Add -> Chinese -> Sora,
     or Japanese -> Sora 日本語
     (if not already added automatically; on Wayland, log out and back in if needed).
  2. On non-GNOME desktops: run 'ibus restart', open 'ibus-setup', and add Sora.
  3. Switch to Sora, then type pinyin such as nihao; Sora 日本語 accepts romaji.

Preferences: ${PREFIX}/bin/sora-preferences
Dictionaries: ${PREFIX}/share/imecore
Japanese data: ${PREFIX}/share/imecore/ja/current (package-managed active link) or
  ${PREFIX}/share/imecore/ja (source make install-ja layout). Without a Japanese data
  pack, Sora 日本語 stays registered, shows a loading error at a text field, and
  passes typed keys through unchanged.
User dictionary: \$XDG_DATA_HOME/imecore/user.dict or ~/.local/share/imecore/user.dict
EOF
}

cd "$ROOT"

if [[ "$UNINSTALL" -eq 1 ]]; then
  disable_imes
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
