#!/usr/bin/env bash
# Installed-package IBus E2E test. The engine, component XML, Chinese
# dictionaries and Japanese data come from installed system paths.
set -euo pipefail

ROOT="${SORA_SOURCE_ROOT:-$(cd "$(dirname "$0")/../.." && pwd)}"
cd "$ROOT"

test -x /usr/libexec/ibus-engine-imecore
test -f /usr/share/ibus/component/sora.xml
test -f /usr/share/imecore/imecore_dict.bin
test -L /usr/share/imecore/ja/current
test -f /usr/share/imecore/ja/current/manifest.json
(cd /usr/share/imecore/ja/current && sha256sum -c SHA256SUMS >/dev/null)

runtime=$(mktemp -d)
trap 'rm -rf -- "$runtime"' EXIT
unset DISPLAY WAYLAND_DISPLAY IMECORE_DATA_DIR SORA_JA_DATA_DIR IBUS_COMPONENT_PATH
export XDG_RUNTIME_DIR="$runtime" XDG_CONFIG_HOME="$runtime/config"
export XDG_DATA_HOME="$runtime/data" XDG_CACHE_HOME="$runtime/cache"
export GSETTINGS_BACKEND=memory
export IMECORE_USER_DICT="$runtime/user.dict"
export IBUS_ADDRESS="unix:path=$runtime/bus"

cat >"$runtime/mock-preferences" <<EOF
#!/usr/bin/env bash
printf 'ok\n' >"$runtime/preferences.launched"
EOF
chmod +x "$runtime/mock-preferences"
export SORA_PREFERENCES_EXEC="$runtime/mock-preferences"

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
for _ in {1..80}; do
  if ibus list-engine 2>/dev/null | grep -q sora; then
    break
  fi
  kill -0 "$daemon"
  sleep 0.1
done
"$1" wrappers/ibus/verify_ibus.py --test-preferences
SESSION
