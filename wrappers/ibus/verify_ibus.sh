#!/usr/bin/env bash
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
BUILD="$ROOT/build"
IBUS_BUILD="$BUILD/ibus"
COMPONENT_DIR="$IBUS_BUILD/component"

make -C "$ROOT" shared
cmake -S "$ROOT/wrappers/ibus" -B "$IBUS_BUILD"
cmake --build "$IBUS_BUILD"

mkdir -p "$COMPONENT_DIR"
cp "$IBUS_BUILD/imecore.xml" "$COMPONENT_DIR/imecore.xml"

export IMECORE_DATA_DIR="$ROOT/dicts"
export IBUS_COMPONENT_PATH="$COMPONENT_DIR:/usr/share/ibus/component"
export GTK_IM_MODULE=ibus
export XMODIFIERS=@im=ibus

if ! ibus address >/dev/null 2>&1; then
  if [[ -z "${DBUS_SESSION_BUS_ADDRESS:-}" ]]; then
    eval "$(dbus-launch --sh-syntax)"
  fi
  ibus-daemon -drx --panel disable --config disable >/tmp/imecore-ibus-daemon.log 2>&1 || true
  for _ in $(seq 1 50); do
    if ibus address >/dev/null 2>&1; then
      break
    fi
    sleep 0.1
  done
fi

if ! ibus address >/dev/null 2>&1; then
  echo "ibus-daemon did not start" >&2
  cat /tmp/imecore-ibus-daemon.log >&2 || true
  exit 1
fi

python3 "$ROOT/wrappers/ibus/verify_ibus.py"
