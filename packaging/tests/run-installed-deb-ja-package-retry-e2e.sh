#!/usr/bin/env bash
# Container-side installed-package retry test. Run in Ubuntu 24.04 with:
#   /pkg  -> main and Japanese data .deb files
#   /src  -> this checkout
#
# Start with only the main package, keep each desktop engine process alive,
# install the data package with apt, and verify recovery in that same process.
set -eux
export DEBIAN_FRONTEND=noninteractive

apt-get update
apt-get install -y --no-install-recommends \
  dbus dbus-daemon \
  python3-gi gir1.2-ibus-1.0 \
  ibus \
  fcitx5 fcitx5-modules \
  /pkg/sora-ime_*.deb

test -x /usr/libexec/ibus-engine-imecore
test -f /usr/share/ibus/component/sora.xml
test -f /usr/share/fcitx5/addon/imecore.conf
test -f /usr/share/fcitx5/inputmethod/sora-ja.conf
test -f /usr/share/imecore/imecore_dict.bin
test ! -e /usr/share/imecore/ja
! dpkg-query -W sora-ime-ja >/dev/null 2>&1

cd /src
export SORA_JA_RETRY_INSTALL_CMD='apt-get install -y --no-install-recommends /pkg/sora-ime-ja_*.deb'

./packaging/tests/verify-installed-fcitx5-ja.sh --ja-package-retry
test "$(dpkg-query -W -f='${Status}' sora-ime-ja)" = "install ok installed"
test "$(dpkg-query -W -f='${Version}' sora-ime-ja)" = \
  "$(dpkg-query -W -f='${Version}' sora-ime)"
test -L /usr/share/imecore/ja/current
(cd /usr/share/imecore/ja/current && sha256sum -c SHA256SUMS >/dev/null)

apt-get remove -y sora-ime-ja
test ! -e /usr/share/imecore/ja
test -f /usr/share/imecore/imecore_dict.bin

./packaging/tests/verify-installed-ibus.sh --ja-package-retry
test "$(dpkg-query -W -f='${Status}' sora-ime-ja)" = "install ok installed"
test "$(dpkg-query -W -f='${Version}' sora-ime-ja)" = \
  "$(dpkg-query -W -f='${Version}' sora-ime)"
test -L /usr/share/imecore/ja/current
(cd /usr/share/imecore/ja/current && sha256sum -c SHA256SUMS >/dev/null)

echo "installed-deb-ja-package-retry-e2e: PASS"
