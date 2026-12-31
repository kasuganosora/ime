#!/usr/bin/env bash
# Container-side RPM upgrade/rollback test. Run in Fedora 41 with:
#   /pkg/old  -> old main+data .rpm set
#   /pkg/new  -> newer main+data .rpm set
set -eux

ARCH="$(uname -m)"

dnf install -y --setopt=install_weak_deps=False \
  /pkg/old/sora-ime-*."$ARCH".rpm /pkg/old/sora-ime-ja-*.noarch.rpm
test "$(rpm -q --qf '%{VERSION}-%{RELEASE}' sora-ime)" = "1.5.0-1"
test "$(rpm -q --qf '%{VERSION}-%{RELEASE}' sora-ime-ja)" = "1.5.0-1"
test "$(readlink /usr/share/imecore/ja/current)" = "versions/1.5.0-1"
test -d /usr/share/imecore/ja/versions/1.5.0-1
test ! -e /usr/share/imecore/ja/versions/1.5.1-1
(cd /usr/share/imecore/ja/current && sha256sum -c SHA256SUMS >/dev/null)

if dnf install -y --setopt=install_weak_deps=False /pkg/new/sora-ime-ja-*.noarch.rpm \
  >/tmp/wrong-version.log 2>&1; then
  echo "newer data package was accepted with older main package" >&2
  exit 1
fi
cat /tmp/wrong-version.log
test "$(rpm -q --qf '%{VERSION}-%{RELEASE}' sora-ime)" = "1.5.0-1"
test "$(rpm -q --qf '%{VERSION}-%{RELEASE}' sora-ime-ja)" = "1.5.0-1"
test "$(readlink /usr/share/imecore/ja/current)" = "versions/1.5.0-1"

dnf install -y --setopt=install_weak_deps=False \
  /pkg/new/sora-ime-*."$ARCH".rpm /pkg/new/sora-ime-ja-*.noarch.rpm
test "$(rpm -q --qf '%{VERSION}-%{RELEASE}' sora-ime)" = "1.5.1-1"
test "$(rpm -q --qf '%{VERSION}-%{RELEASE}' sora-ime-ja)" = "1.5.1-1"
test "$(readlink /usr/share/imecore/ja/current)" = "versions/1.5.1-1"
test -d /usr/share/imecore/ja/versions/1.5.1-1
test ! -e /usr/share/imecore/ja/versions/1.5.0-1
(cd /usr/share/imecore/ja/current && sha256sum -c SHA256SUMS >/dev/null)

dnf downgrade -y --setopt=install_weak_deps=False \
  /pkg/old/sora-ime-*."$ARCH".rpm /pkg/old/sora-ime-ja-*.noarch.rpm
test "$(rpm -q --qf '%{VERSION}-%{RELEASE}' sora-ime)" = "1.5.0-1"
test "$(rpm -q --qf '%{VERSION}-%{RELEASE}' sora-ime-ja)" = "1.5.0-1"
test "$(readlink /usr/share/imecore/ja/current)" = "versions/1.5.0-1"
test -d /usr/share/imecore/ja/versions/1.5.0-1
test ! -e /usr/share/imecore/ja/versions/1.5.1-1
(cd /usr/share/imecore/ja/current && sha256sum -c SHA256SUMS >/dev/null)
echo "rpm-upgrade-rollback-e2e: PASS"
