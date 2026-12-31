#!/usr/bin/env bash
# Container-side installed-package desktop E2E. Run in Ubuntu 24.04 with the
# built packages mounted at /pkg and this checkout mounted at /src.
set -eux
export DEBIAN_FRONTEND=noninteractive

apt-get update
apt-get install -y --no-install-recommends \
  dbus dbus-daemon \
  python3-gi gir1.2-ibus-1.0 \
  ibus \
  fcitx5 fcitx5-modules \
  /pkg/sora-ime_*.deb /pkg/sora-ime-ja_*.deb

test -x /usr/libexec/ibus-engine-imecore
test -f /usr/share/ibus/component/sora.xml
test -x /usr/bin/sora-preferences
test -f /usr/share/fcitx5/addon/imecore.conf
test -f /usr/share/fcitx5/inputmethod/sora-ja.conf
test -L /usr/share/imecore/ja/current
test -f /usr/share/imecore/ja/current/manifest.json
test -f /usr/share/imecore/ja/current/SHA256SUMS

cd /src
./packaging/tests/verify-installed-fcitx5-ja.sh
./packaging/tests/verify-installed-ibus.sh
echo "installed-deb-desktop-e2e: PASS"
