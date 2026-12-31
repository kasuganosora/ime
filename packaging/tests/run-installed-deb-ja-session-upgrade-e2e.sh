#!/usr/bin/env bash
# Container-side session snapshot test. Run in Ubuntu 24.04 with:
#   /pkg/old  -> older main+data .deb set
#   /pkg/new  -> newer main+data .deb set
#   /src      -> this checkout
#
# Keep a Japanese engine process and an active conversion snapshot alive while
# its package upgrade removes the old versioned data directory.
set -eux
export DEBIAN_FRONTEND=noninteractive

apt-get update
apt-get install -y --no-install-recommends \
  dbus dbus-daemon \
  python3-gi gir1.2-ibus-1.0 \
  ibus \
  fcitx5 fcitx5-modules

apt-get install -y --no-install-recommends \
  /pkg/old/sora-ime_*.deb /pkg/old/sora-ime-ja_*.deb
test "$(dpkg-query -W -f='${Version}' sora-ime)" = "1.5.0-1"
test "$(dpkg-query -W -f='${Version}' sora-ime-ja)" = "1.5.0-1"
test "$(readlink /usr/share/imecore/ja/current)" = "versions/1.5.0-1"

cd /src
export SORA_JA_UPGRADE_CMD='apt-get install -y --no-install-recommends /pkg/new/sora-ime_*.deb /pkg/new/sora-ime-ja_*.deb'

./packaging/tests/verify-installed-fcitx5-ja.sh --ja-session-upgrade
test "$(dpkg-query -W -f='${Version}' sora-ime)" = "1.5.1-1"
test "$(dpkg-query -W -f='${Version}' sora-ime-ja)" = "1.5.1-1"
test "$(readlink /usr/share/imecore/ja/current)" = "versions/1.5.1-1"
test ! -e /usr/share/imecore/ja/versions/1.5.0-1
(cd /usr/share/imecore/ja/current && sha256sum -c SHA256SUMS >/dev/null)

# Return both packages to the old version so the IBus test also starts from a
# live 1.5.0 session that will be upgraded while its engine process is running.
apt-get install -y --allow-downgrades --no-install-recommends \
  /pkg/old/sora-ime_*.deb /pkg/old/sora-ime-ja_*.deb
test "$(dpkg-query -W -f='${Version}' sora-ime)" = "1.5.0-1"
test "$(dpkg-query -W -f='${Version}' sora-ime-ja)" = "1.5.0-1"
test "$(readlink /usr/share/imecore/ja/current)" = "versions/1.5.0-1"

./packaging/tests/verify-installed-ibus.sh --ja-session-upgrade
test "$(dpkg-query -W -f='${Version}' sora-ime)" = "1.5.1-1"
test "$(dpkg-query -W -f='${Version}' sora-ime-ja)" = "1.5.1-1"
test "$(readlink /usr/share/imecore/ja/current)" = "versions/1.5.1-1"
test ! -e /usr/share/imecore/ja/versions/1.5.0-1
(cd /usr/share/imecore/ja/current && sha256sum -c SHA256SUMS >/dev/null)

echo "installed-deb-ja-session-upgrade-e2e: PASS"
