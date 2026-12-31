#!/usr/bin/env bash
# Container-side upgrade/rollback test. Run in Ubuntu 24.04 with:
#   /pkg/old  -> old main+data .deb set
#   /pkg/new  -> newer main+data .deb set
#   /src      -> this checkout
set -eux
export DEBIAN_FRONTEND=noninteractive

apt-get update
apt-get install -y --no-install-recommends \
  dbus dbus-daemon python3-gi gir1.2-ibus-1.0 ibus fcitx5 fcitx5-modules

apt-get install -y --no-install-recommends \
  /pkg/old/sora-ime_*.deb /pkg/old/sora-ime-ja_*.deb
test "$(dpkg-query -W -f='${Version}' sora-ime)" = "1.5.0-1"
test "$(dpkg-query -W -f='${Version}' sora-ime-ja)" = "1.5.0-1"
test "$(readlink /usr/share/imecore/ja/current)" = "versions/1.5.0-1"
test -d /usr/share/imecore/ja/versions/1.5.0-1
test ! -e /usr/share/imecore/ja/versions/1.5.1-1
(cd /usr/share/imecore/ja/current && sha256sum -c SHA256SUMS >/dev/null)
cd /src
./packaging/tests/verify-installed-fcitx5-ja.sh
./packaging/tests/verify-installed-ibus.sh

# A newer data package must not install against the older main package.
if apt-get install -y --no-install-recommends /pkg/new/sora-ime-ja_*.deb \
  >/tmp/wrong-version.log 2>&1; then
  echo "newer data package was accepted with older main package" >&2
  exit 1
fi
cat /tmp/wrong-version.log
test "$(dpkg-query -W -f='${Version}' sora-ime)" = "1.5.0-1"
test "$(dpkg-query -W -f='${Version}' sora-ime-ja)" = "1.5.0-1"
test "$(readlink /usr/share/imecore/ja/current)" = "versions/1.5.0-1"
test -f /usr/share/imecore/ja/current/manifest.json

apt-get install -y --no-install-recommends \
  /pkg/new/sora-ime_*.deb /pkg/new/sora-ime-ja_*.deb
test "$(dpkg-query -W -f='${Version}' sora-ime)" = "1.5.1-1"
test "$(dpkg-query -W -f='${Version}' sora-ime-ja)" = "1.5.1-1"
test "$(readlink /usr/share/imecore/ja/current)" = "versions/1.5.1-1"
test -d /usr/share/imecore/ja/versions/1.5.1-1
test ! -e /usr/share/imecore/ja/versions/1.5.0-1
test -f /usr/share/imecore/ja/current/manifest.json
(cd /usr/share/imecore/ja/current && sha256sum -c SHA256SUMS >/dev/null)
dpkg -L sora-ime | grep -q '/libimecore.so.0.1.5.1$'
cd /src
./packaging/tests/verify-installed-fcitx5-ja.sh
./packaging/tests/verify-installed-ibus.sh

apt-get install -y --allow-downgrades --no-install-recommends \
  /pkg/old/sora-ime_*.deb /pkg/old/sora-ime-ja_*.deb
test "$(dpkg-query -W -f='${Version}' sora-ime)" = "1.5.0-1"
test "$(dpkg-query -W -f='${Version}' sora-ime-ja)" = "1.5.0-1"
test "$(readlink /usr/share/imecore/ja/current)" = "versions/1.5.0-1"
test -d /usr/share/imecore/ja/versions/1.5.0-1
test ! -e /usr/share/imecore/ja/versions/1.5.1-1
test -f /usr/share/imecore/ja/current/manifest.json
(cd /usr/share/imecore/ja/current && sha256sum -c SHA256SUMS >/dev/null)
dpkg -L sora-ime | grep -q '/libimecore.so.0.1.5.0$'
cd /src
./packaging/tests/verify-installed-fcitx5-ja.sh
./packaging/tests/verify-installed-ibus.sh
echo "deb-upgrade-rollback-e2e: PASS"
