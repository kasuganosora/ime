#!/usr/bin/env bash
set -euo pipefail

cd "$(dirname "$0")/../.."
mode="${1:-}"
if [[ ! -x build/ibus/ibus-engine-imecore || ! -f build/ibus/imecore.xml ]]; then
  make ibus
fi

# Give the test its own bus, input method and user dictionary. Never change
# the active engine or the user's learned words in an existing desktop session.
runtime=$(mktemp -d)
trap 'rm -rf -- "$runtime"' EXIT
unset DISPLAY WAYLAND_DISPLAY
export XDG_RUNTIME_DIR="$runtime" XDG_CONFIG_HOME="$runtime/config"
export XDG_DATA_HOME="$runtime/data" XDG_CACHE_HOME="$runtime/cache"
export GSETTINGS_BACKEND=memory
export IMECORE_DATA_DIR="$PWD/dicts" IMECORE_USER_DICT="$runtime/user.dict"
export SORA_JA_DATA_DIR="$PWD/capi/tests/fixtures/ja-synthetic"
if [[ "$mode" == "--missing" ]]; then
  export SORA_JA_DATA_DIR="$runtime/missing-ja-pack"
  export SORA_IBUS_JA_MISSING=1
elif [[ -n "$mode" ]]; then
  echo "unknown verify_ibus mode: $mode" >&2
  exit 2
fi
export IBUS_COMPONENT_PATH="$runtime/components" IBUS_ADDRESS="unix:path=$runtime/bus"

cat >"$runtime/mock-preferences" <<EOF
#!/usr/bin/env bash
printf 'ok\n' >"$runtime/preferences.launched"
EOF
chmod +x "$runtime/mock-preferences"
export SORA_PREFERENCES_EXEC="$runtime/mock-preferences"

mkdir "$IBUS_COMPONENT_PATH"
cp build/ibus/imecore.xml "$IBUS_COMPONENT_PATH/"
python=python3
if ! "$python" -c 'import gi; gi.require_version("IBus", "1.0")' 2>/dev/null; then
  python=/usr/bin/python3
fi

dbus-run-session -- bash -eu -s -- "$python" <<'SESSION'
ibus-daemon --single --emoji-extension=disable --cache=none --address="$IBUS_ADDRESS" &
daemon=$!
cleanup() {
  kill "$daemon" 2>/dev/null || true
  wait 2>/dev/null || true
}
trap cleanup EXIT
for i in {1..80}; do
  if ibus list-engine 2>/dev/null | grep -q sora; then break; fi
  kill -0 "$daemon"
  sleep 0.1
done
# Verify ibus-daemon spawns ibus-engine-imecore on demand within SetGlobalEngine's D-Bus timeout.
verify_args=(--test-preferences)
if [[ "${SORA_IBUS_JA_MISSING:-0}" == 1 ]]; then
  verify_args+=(--ja-missing)
fi
"$1" wrappers/ibus/verify_ibus.py "${verify_args[@]}"
SESSION
