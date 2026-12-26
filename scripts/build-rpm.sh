#!/usr/bin/env bash
# Build a cross-distro .rpm package for Sora (Fedora / RHEL / openSUSE).
# Uses native rpmbuild when available, or transparently builds inside fedora:41 via Docker.
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
DIST_DIR="${DIST_DIR:-$ROOT/dist}"
RPM_RELEASE="${RPM_RELEASE:-1}"
FEDORA_IMAGE="${SORA_RPM_IMAGE:-registry.fedoraproject.org/fedora:41}"

usage() {
  cat <<'EOF'
Usage: ./scripts/build-rpm.sh

Build dist/sora-ime-<version>-<release>.<arch>.rpm for Fedora, RHEL, and openSUSE.

Environment:
  VERSION              upstream version override (default: exact git v* tag or Makefile VERSION)
  RPM_RELEASE          RPM release number (default: 1)
  DIST_DIR             output directory (default: ./dist)
  SORA_RPM_USE_DOCKER  force building inside Docker fedora:41 container (default: auto)
  SORA_RPM_IMAGE       container image for Docker fallback (default: registry.fedoraproject.org/fedora:41)
EOF
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    -h|--help)
      usage
      exit 0
      ;;
    *)
      echo "unknown argument: $1" >&2
      usage >&2
      exit 1
      ;;
  esac
done

resolve_version() {
  if [[ -n "${VERSION:-}" ]]; then
    echo "${VERSION#v}"
    return
  fi
  if command -v git >/dev/null 2>&1 && [[ -d "$ROOT/.git" ]]; then
    local tag
    tag="$(git -C "$ROOT" describe --tags --exact-match 2>/dev/null || true)"
    if [[ "$tag" =~ ^v?[0-9]+\.[0-9]+\.[0-9]+.*$ ]]; then
      echo "${tag#v}"
      return
    fi
  fi
  awk -F'\\?=|:=' '/^VERSION[[:space:]]*(\?=|:=)/ { gsub(/[[:space:]]/, "", $2); print $2; exit }' "$ROOT/Makefile"
}

RAW_VERSION="$(resolve_version)"
if [[ -z "$RAW_VERSION" ]]; then
  echo "failed to determine package version" >&2
  exit 1
fi
# RPM forbids hyphens in Version; pre-releases use tilde (e.g. 1.2.0~rc1).
RPM_VERSION="${RAW_VERSION//-/\~}"

WORK="$(mktemp -d)"
trap 'rm -rf -- "$WORK"' EXIT
mkdir -p "$WORK/SOURCES" "$WORK/SPECS" "$DIST_DIR"

TARBALL="$WORK/SOURCES/sora-ime-${RAW_VERSION}.tar.gz"
tar -C "$ROOT" \
  --exclude='./.git' \
  --exclude='./build' \
  --exclude='./dist' \
  --transform="s,^\.,sora-ime-${RAW_VERSION}," \
  -czf "$TARBALL" .

cp "$ROOT/packaging/rpm/sora-ime.spec" "$WORK/SPECS/sora-ime.spec"

if [[ "${SORA_RPM_USE_DOCKER:-0}" != "1" ]] \
  && command -v rpmbuild >/dev/null 2>&1 \
  && command -v rpm >/dev/null 2>&1 \
  && rpm -q rpm >/dev/null 2>&1; then
  export GOTOOLCHAIN="${GOTOOLCHAIN:-auto}"
  export GOPROXY="${GOPROXY:-https://proxy.golang.org,direct}"
  export GOSUMDB="${GOSUMDB:-sum.golang.org}"
  rpmbuild -bb \
    --define "_topdir $WORK" \
    --define "raw_version $RAW_VERSION" \
    --define "rpm_version $RPM_VERSION" \
    --define "rpm_release $RPM_RELEASE" \
    "$WORK/SPECS/sora-ime.spec"
  cp -f "$WORK"/RPMS/*/*.rpm "$DIST_DIR/"
elif command -v docker >/dev/null 2>&1; then
  HOST_UID="$(id -u)"
  HOST_GID="$(id -g)"
  docker run --rm \
    -e RAW_VERSION="$RAW_VERSION" \
    -e RPM_VERSION="$RPM_VERSION" \
    -e RPM_RELEASE="$RPM_RELEASE" \
    -e HOST_UID="$HOST_UID" \
    -e HOST_GID="$HOST_GID" \
    -v "$WORK:/src-in:ro" \
    -v "$DIST_DIR:/dist" \
    "$FEDORA_IMAGE" bash -ce '
      dnf install -y --setopt=install_weak_deps=False \
        rpm-build redhat-rpm-config gcc gcc-c++ make cmake pkgconf-pkg-config \
        git-core golang ibus-devel fcitx5-devel extra-cmake-modules desktop-file-utils
      mkdir -p /tmp/rpmbuild/SOURCES /tmp/rpmbuild/SPECS
      cp /src-in/SOURCES/*.tar.gz /tmp/rpmbuild/SOURCES/
      cp /src-in/SPECS/sora-ime.spec /tmp/rpmbuild/SPECS/
      export GOTOOLCHAIN=auto
      export GOPROXY=https://proxy.golang.org,direct
      export GOSUMDB=sum.golang.org
      rpmbuild -bb \
        --define "_topdir /tmp/rpmbuild" \
        --define "raw_version ${RAW_VERSION}" \
        --define "rpm_version ${RPM_VERSION}" \
        --define "rpm_release ${RPM_RELEASE}" \
        /tmp/rpmbuild/SPECS/sora-ime.spec
      for f in /tmp/rpmbuild/RPMS/*/*.rpm; do
        base="$(basename "$f")"
        cp -f "$f" "/dist/$base"
        chown "${HOST_UID}:${HOST_GID}" "/dist/$base"
      done
    '
else
  echo "neither rpmbuild nor docker is available to build .rpm packages" >&2
  exit 1
fi

ls -lh "$DIST_DIR"/sora-ime-"${RPM_VERSION}-${RPM_RELEASE}".*.rpm
