#!/usr/bin/env bash
# Installed-package Fcitx5 Japanese E2E test. The engine, addon declarations,
# Chinese dictionaries and Japanese data must all come from the installed
# system paths; no build-tree or SORA_JA_DATA_DIR override is used. With
# --ja-package-retry the Japanese data package must be absent initially and is
# installed by SORA_JA_RETRY_INSTALL_CMD while the Fcitx5 process stays alive.
# With --ja-session-upgrade an active Japanese session must survive
# SORA_JA_UPGRADE_CMD replacing the data package.
set -euo pipefail

ROOT="${SORA_SOURCE_ROOT:-$(cd "$(dirname "$0")/../.." && pwd)}"
cd "$ROOT"

mode="${1:-}"
test -f /usr/share/fcitx5/addon/imecore.conf
test -f /usr/share/fcitx5/inputmethod/sora.conf
test -f /usr/share/fcitx5/inputmethod/sora-ja.conf
test -f /usr/share/imecore/imecore_dict.bin
if [[ "$mode" == "--ja-package-retry" ]]; then
  test ! -e /usr/share/imecore/ja
  if [[ -z "${SORA_JA_RETRY_INSTALL_CMD:-}" ]]; then
    echo "verify-installed-fcitx5-ja: --ja-package-retry requires SORA_JA_RETRY_INSTALL_CMD" >&2
    exit 2
  fi
elif [[ "$mode" == "--ja-session-upgrade" ]]; then
  test -L /usr/share/imecore/ja/current
  test -f /usr/share/imecore/ja/current/manifest.json
  (cd /usr/share/imecore/ja/current && sha256sum -c SHA256SUMS >/dev/null)
  if [[ -z "${SORA_JA_UPGRADE_CMD:-}" ]]; then
    echo "verify-installed-fcitx5-ja: --ja-session-upgrade requires SORA_JA_UPGRADE_CMD" >&2
    exit 2
  fi
elif [[ -n "$mode" ]]; then
  echo "unknown verify-installed-fcitx5-ja mode: $mode" >&2
  exit 2
else
  test -L /usr/share/imecore/ja/current
  test -f /usr/share/imecore/ja/current/manifest.json
  (cd /usr/share/imecore/ja/current && sha256sum -c SHA256SUMS >/dev/null)
fi

runtime=$(mktemp -d)
trap 'rm -rf -- "$runtime"' EXIT
unset DISPLAY WAYLAND_DISPLAY IMECORE_DATA_DIR SORA_JA_DATA_DIR
export XDG_RUNTIME_DIR="$runtime/run"
export XDG_CONFIG_HOME="$runtime/config"
export XDG_DATA_HOME="$runtime/data"
export XDG_CACHE_HOME="$runtime/cache"
mkdir -p "$XDG_RUNTIME_DIR" \
         "$XDG_CONFIG_HOME/fcitx5" \
         "$XDG_DATA_HOME/fcitx5/addon" \
         "$XDG_DATA_HOME/fcitx5/inputmethod" \
         "$XDG_CACHE_HOME"

export IMECORE_USER_DICT="$runtime/user.dict"
cat >"$runtime/mock-preferences" <<EOF
#!/usr/bin/env bash
printf 'ok\n' >"$XDG_RUNTIME_DIR/preferences.launched"
EOF
chmod +x "$runtime/mock-preferences"
export SORA_PREFERENCES_EXEC="$runtime/mock-preferences"

cat >"$XDG_CONFIG_HOME/fcitx5/profile" <<'EOF'
[Groups/0]
Name=Default
Default Layout=us
DefaultIM=sora-ja

[Groups/0/Items/0]
Name=keyboard-us
Layout=

[Groups/0/Items/1]
Name=sora
Layout=

[Groups/0/Items/2]
Name=sora-ja
Layout=

[GroupOrder]
0=Default
EOF

cat >"$XDG_CONFIG_HOME/fcitx5/config" <<'EOF'
[Hotkey]
TriggerKeys=
AltTriggerKeys=
EOF

sys_addondir=""
if command -v pkg-config >/dev/null 2>&1; then
  sys_libdir="$(pkg-config --variable=libdir Fcitx5Core 2>/dev/null || true)"
  if [[ -n "$sys_libdir" && -f "$sys_libdir/fcitx5/libimecore-fcitx5.so" ]]; then
    sys_addondir="$sys_libdir/fcitx5"
  fi
fi
if [[ -z "$sys_addondir" ]]; then
  found="$(find /usr/lib /usr/lib64 -maxdepth 4 -path '*/fcitx5/libimecore-fcitx5.so' -print -quit 2>/dev/null || true)"
  if [[ -n "$found" ]]; then
    sys_addondir="$(dirname "$found")"
  fi
fi
test -n "$sys_addondir"
test -f "$sys_addondir/libimecore-fcitx5.so"
export FCITX_ADDON_DIRS="$sys_addondir"

python=python3
if ! "$python" -c 'import gi; gi.require_version("Gio", "2.0")' 2>/dev/null; then
  python=/usr/bin/python3
fi

dbus-run-session -- bash -eu -s -- "$python" "$runtime" "$mode" <<'SESSION'
python_bin="$1"
runtime_dir="$2"
mode="$3"
fcitx5 --disable all --enable keyboard,dbus,dbusfrontend,kimpanel,imecore -u kimpanel -D --keep >"$runtime_dir/fcitx5.log" 2>&1 &
daemon=$!
cleanup() {
  if kill -0 "$daemon" 2>/dev/null; then
    kill "$daemon" 2>/dev/null || true
    wait "$daemon" 2>/dev/null || true
  fi
}
trap cleanup EXIT

verify_args=()
if [[ -n "$mode" ]]; then
  verify_args+=("$mode")
fi
if ! "$python_bin" wrappers/linux/verify_fcitx5_ja.py "${verify_args[@]}"; then
  echo "=== fcitx5.log ===" >&2
  cat "$runtime_dir/fcitx5.log" >&2 || true
  exit 1
fi
SESSION

if [[ "$mode" == "--ja-package-retry" ]]; then
  test -L /usr/share/imecore/ja/current
  test -f /usr/share/imecore/ja/current/manifest.json
  (cd /usr/share/imecore/ja/current && sha256sum -c SHA256SUMS >/dev/null)
fi
