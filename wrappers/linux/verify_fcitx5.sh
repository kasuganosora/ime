#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
cd "$ROOT"

FCITX5_BUILD_DIR="${FCITX5_BUILD_DIR:-$ROOT/build/fcitx5}"
if [[ ! -f "$FCITX5_BUILD_DIR/libimecore-fcitx5.so" || \
      ! -f "$FCITX5_BUILD_DIR/imecore-addon.conf" || \
      ! -f "$FCITX5_BUILD_DIR/imecore.conf" || \
      ! -f "$FCITX5_BUILD_DIR/imecore-ja.conf" ]]; then
  if [[ "$FCITX5_BUILD_DIR" == "$ROOT/build/fcitx5" ]]; then
    make fcitx5
  else
    echo "missing Fcitx5 build artifacts in FCITX5_BUILD_DIR=$FCITX5_BUILD_DIR" >&2
    exit 1
  fi
fi

# Give the test its own D-Bus session, Fcitx5 profile/config, and user dictionary.
# Never touch an existing desktop session or the user's learned words.
runtime=$(mktemp -d)
trap 'rm -rf -- "$runtime"' EXIT
unset DISPLAY WAYLAND_DISPLAY
export XDG_RUNTIME_DIR="$runtime/run"
export XDG_CONFIG_HOME="$runtime/config"
export XDG_DATA_HOME="$runtime/data"
export XDG_CACHE_HOME="$runtime/cache"
mkdir -p "$XDG_RUNTIME_DIR" \
         "$XDG_CONFIG_HOME/fcitx5" \
         "$XDG_DATA_HOME/fcitx5/addon" \
         "$XDG_DATA_HOME/fcitx5/inputmethod" \
         "$XDG_DATA_HOME/icons/hicolor/scalable/apps" \
         "$XDG_CACHE_HOME"

export IMECORE_DATA_DIR="$ROOT/dicts"
export IMECORE_USER_DICT="$runtime/user.dict"
export SORA_JA_DATA_DIR="$ROOT/capi/tests/fixtures/ja-synthetic"

cat >"$runtime/mock-preferences" <<EOF
#!/usr/bin/env bash
printf 'ok\n' >"$XDG_RUNTIME_DIR/preferences.launched"
EOF
chmod +x "$runtime/mock-preferences"
export SORA_PREFERENCES_EXEC="$runtime/mock-preferences"

cp "$FCITX5_BUILD_DIR/imecore-addon.conf" "$XDG_DATA_HOME/fcitx5/addon/imecore.conf"
cp "$FCITX5_BUILD_DIR/imecore.conf" "$XDG_DATA_HOME/fcitx5/inputmethod/sora.conf"
cp "$FCITX5_BUILD_DIR/imecore-ja.conf" "$XDG_DATA_HOME/fcitx5/inputmethod/sora-ja.conf"
cp "$ROOT/wrappers/ibus/ibus-sora.svg" "$XDG_DATA_HOME/icons/hicolor/scalable/apps/fcitx-sora.svg"

cat >"$XDG_CONFIG_HOME/fcitx5/profile" <<'EOF'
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

[GroupOrder]
0=Default
EOF

# Clear Fcitx5 global TriggerKeys/AltTriggerKeys so Sora's internal Ctrl+Space
# and Shift tap handling can be tested directly, while Controller1.Toggle()
# exercises Fcitx5 native trigger-key input method switching.
cat >"$XDG_CONFIG_HOME/fcitx5/config" <<'EOF'
[Hotkey]
TriggerKeys=
AltTriggerKeys=
EOF

sys_libdir=$(pkg-config --variable=libdir Fcitx5Core 2>/dev/null || true)
if [[ -n "$sys_libdir" && -d "$sys_libdir/fcitx5" ]]; then
  sys_addondir="$sys_libdir/fcitx5"
elif [[ -d /usr/lib64/fcitx5 ]]; then
  sys_addondir=/usr/lib64/fcitx5
elif [[ -d /usr/lib/x86_64-linux-gnu/fcitx5 ]]; then
  sys_addondir=/usr/lib/x86_64-linux-gnu/fcitx5
else
  sys_addondir=/usr/lib/fcitx5
fi
export FCITX_ADDON_DIRS="$(cd "$FCITX5_BUILD_DIR" && pwd):$sys_addondir"

python=python3
if ! "$python" -c 'import gi; gi.require_version("Gio", "2.0")' 2>/dev/null; then
  python=/usr/bin/python3
fi

dbus-run-session -- bash -eu -s -- "$python" "$runtime" <<'SESSION'
python_bin="$1"
runtime_dir="$2"
fcitx5 --disable all --enable keyboard,dbus,dbusfrontend,kimpanel,imecore -u kimpanel -D --keep >"$runtime_dir/fcitx5.log" 2>&1 &
daemon=$!
cleanup() {
  if kill -0 "$daemon" 2>/dev/null; then
    kill "$daemon" 2>/dev/null || true
    wait "$daemon" 2>/dev/null || true
  fi
}
trap cleanup EXIT

if ! "$python_bin" wrappers/linux/verify_fcitx5.py --test-preferences; then
  echo "=== fcitx5.log ===" >&2
  cat "$runtime_dir/fcitx5.log" >&2 || true
  exit 1
fi

for _ in {1..60}; do
  if ! kill -0 "$daemon" 2>/dev/null; then
    break
  fi
  sleep 0.05
done
wait "$daemon"

if [[ ! -s "$IMECORE_USER_DICT" ]] || ! grep -q '^# imecore userdict v2$' "$IMECORE_USER_DICT"; then
  echo "user.dict was not flushed with v2 header on clean Fcitx5 exit" >&2
  exit 1
fi
if ! grep -q '^北京大学	' "$IMECORE_USER_DICT"; then
  echo "expected learned word 北京大学 missing from flushed user.dict" >&2
  cat "$IMECORE_USER_DICT" >&2
  exit 1
fi
if grep -q '人工智能' "$IMECORE_USER_DICT"; then
  echo "incognito (CapabilityFlag::Sensitive) word 人工智能 leaked into user.dict" >&2
  cat "$IMECORE_USER_DICT" >&2
  exit 1
fi
SESSION
