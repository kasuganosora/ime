#!/usr/bin/env bash
# Update an existing Sora install from the current checkout.
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
PREFIX="${PREFIX:-/usr}"
CC="${CC:-gcc}"
CXX="${CXX:-g++}"

usage() {
  cat <<'EOF'
Usage: ./scripts/update-linux.sh

Update Sora for Fcitx5 and IBus:
  - fast-forward this checkout to origin/master when it is clean
  - rebuild and reinstall over the current install
  - keep the user dictionary

Environment:
  PREFIX   install prefix (default: /usr)
EOF
}

while [[ $# -gt 0 ]]; do
  case "$1" in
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
  echo "this updater only supports Linux" >&2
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
      PATH="$PATH" \
      CC="$CC" \
      CXX="$CXX" \
      XDG_RUNTIME_DIR="${XDG_RUNTIME_DIR:-$runtime}" \
      DBUS_SESSION_BUS_ADDRESS="$bus_addr" \
      "$@"
  else
    "$@"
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

update_checkout() {
  if ! need_cmd git || [[ ! -d "$ROOT/.git" ]]; then
    echo "not a git checkout; rebuilding the current files"
    return
  fi

  if [[ -n "$(as_desktop_user git -C "$ROOT" status --porcelain)" ]]; then
    echo "working tree has local changes; commit or stash them before updating" >&2
    exit 1
  fi

  local branch
  branch="$(as_desktop_user git -C "$ROOT" rev-parse --abbrev-ref HEAD)"
  as_desktop_user git -C "$ROOT" fetch origin master
  if [[ "$branch" != "master" ]]; then
    echo "current branch is ${branch}; rebuilding this checkout without switching to master"
    return
  fi

  local before after
  before="$(as_desktop_user git -C "$ROOT" rev-parse --short HEAD)"
  as_desktop_user git -C "$ROOT" merge --ff-only origin/master
  after="$(as_desktop_user git -C "$ROOT" rev-parse --short HEAD)"
  if [[ "$before" == "$after" ]]; then
    echo "already up to date at ${after}"
  else
    echo "updated ${before} -> ${after}"
  fi
}

need_build_tools() {
  local missing=0
  local cmd
  for cmd in "$CC" "$CXX" make cmake pkg-config go; do
    if ! need_cmd "$cmd"; then
      echo "missing build tool: $cmd" >&2
      missing=1
    fi
  done
  return "$missing"
}

cd "$ROOT"

if [[ "${SORA_UPDATE_REEXEC:-}" != "1" ]]; then
  update_checkout
  export SORA_UPDATE_REEXEC=1
  exec "$ROOT/scripts/update-linux.sh" "$@"
fi

if ! need_build_tools; then
  echo "installing missing build dependencies"
  "$ROOT/scripts/install-linux.sh"
  exit 0
fi

export CC CXX

as_desktop_user make linux PREFIX="$PREFIX" CC="$CC" CXX="$CXX"
as_root make install PREFIX="$PREFIX" CC="$CC" CXX="$CXX"
restore_build_owner
if need_cmd ldconfig; then
  as_root ldconfig
fi
reload_imes

cat <<EOF

Updated Sora for Fcitx5 and IBus.

Switch back to Sora if the input method restarted.
Dictionaries: ${PREFIX}/share/imecore
User dictionary: \$XDG_DATA_HOME/imecore/user.dict or ~/.local/share/imecore/user.dict
EOF
