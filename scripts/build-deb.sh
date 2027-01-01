#!/usr/bin/env bash
# Build Debian/Ubuntu .deb packages for Sora (Fcitx5 + IBus + preferences) and
# the optional Japanese dictionary data package.
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
DIST_DIR="${DIST_DIR:-$ROOT/dist}"
DEB_RELEASE="${DEB_RELEASE:-1}"

usage() {
  cat <<'EOF'
Usage: ./scripts/build-deb.sh

Build dist/sora-ime_<version>-<release>_<arch>.deb and, by default,
dist/sora-ime-ja_<version>-<release>_all.deb on Debian or Ubuntu.

Environment:
  VERSION       upstream version override (default: exact git v* tag or Makefile VERSION)
  DEB_RELEASE   Debian package revision (default: 1)
  DIST_DIR      output directory (default: ./dist)
  SKIP_BUILD    if 1, package existing ./build artifacts without rebuilding
  SORA_WITH_JA  if 0, build only the main sora-ime package (default: 1)
  SORA_JA_PACK_DIR  use an existing compiled Japanese pack instead of building one
  SORA_JA_SOURCE_ARCHIVE  local pinned azooKey tar.gz passed to build-ja-pack.sh
  SORA_JA_VERIFY_REBUILD  if 1, compile the Japanese pack twice and compare bytes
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

for cmd in dpkg-deb dpkg-architecture dpkg-shlibdeps strip; do
  if ! command -v "$cmd" >/dev/null 2>&1; then
    echo "missing required Debian packaging tool: $cmd (install dpkg-dev and binutils)" >&2
    exit 1
  fi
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
# Convert pre-release hyphens (e.g. 1.2.0-rc1) into Debian tilde versions (1.2.0~rc1).
UPSTREAM_DEB_VERSION="${RAW_VERSION//-/\~}"
DEB_VERSION="${UPSTREAM_DEB_VERSION}-${DEB_RELEASE}"
DEB_ARCH="$(dpkg-architecture -qDEB_HOST_ARCH)"
MULTIARCH="$(dpkg-architecture -qDEB_HOST_MULTIARCH)"
LIBDIR="/usr/lib/${MULTIARCH}"

WORK="$(mktemp -d)"
trap 'rm -rf -- "$WORK"' EXIT

cd "$ROOT"

JA_PACK_DIR=""
if [[ "${SORA_WITH_JA:-1}" != "0" ]]; then
  JA_PACK_DIR="${SORA_JA_PACK_DIR:-}"
  if [[ -z "$JA_PACK_DIR" ]]; then
    JA_PACK_DIR="$WORK/ja-pack"
    ja_pack_args=(--out "$JA_PACK_DIR")
    if [[ "${SORA_JA_VERIFY_REBUILD:-0}" == "1" ]]; then
      ja_pack_args+=(--verify-rebuild)
    fi
    "$ROOT/scripts/build-ja-pack.sh" "${ja_pack_args[@]}"
  fi
  for file in manifest.json system.jadict conn.bin LICENSE.azookey.txt; do
    if [[ ! -s "$JA_PACK_DIR/$file" ]]; then
      echo "Japanese pack is missing required file: $JA_PACK_DIR/$file" >&2
      exit 1
    fi
  done
  grep -q '"pack_id": "sora-ja-open-azookey-4d418525b090"' "$JA_PACK_DIR/manifest.json" || {
    echo "Japanese pack is not the pinned public azooKey snapshot" >&2
    exit 1
  }
  grep -q '"archive_sha256": "9a4f66c3f4b6a80d59471eb7890209faf49a6c856e7a72c1a6f9b862266aa026"' \
    "$JA_PACK_DIR/manifest.json" || {
    echo "Japanese pack source archive hash does not match the pinned azooKey snapshot" >&2
    exit 1
  }
fi

if [[ "${SKIP_BUILD:-0}" != "1" ]]; then
  PKG_BUILD_DIR="$WORK/build"
  make linux \
    BUILD_DIR="$PKG_BUILD_DIR" \
    PREFIX=/usr \
    LIBDIR="$LIBDIR" \
    VERSION="$RAW_VERSION" \
    GO_BUILDFLAGS="-trimpath" \
    GO_EXTRA_LDFLAGS="-s -w"
else
  PKG_BUILD_DIR="${BUILD_DIR:-$ROOT/build}"
fi

STAGE="$WORK/debian/sora-ime"
mkdir -p "$STAGE/DEBIAN" "$DIST_DIR"

make install \
  BUILD_DIR="$PKG_BUILD_DIR" \
  DESTDIR="$STAGE" \
  PREFIX=/usr \
  LIBDIR="$LIBDIR" \
  VERSION="$RAW_VERSION"

install -Dm0644 "$ROOT/LICENSE" "$STAGE/usr/share/doc/sora-ime/copyright"
install -Dm0644 "$ROOT/dicts/THIRD_PARTY_NOTICES.md" "$STAGE/usr/share/doc/sora-ime/THIRD_PARTY_NOTICES.md"

if command -v desktop-file-validate >/dev/null 2>&1; then
  desktop-file-validate "$STAGE/usr/share/applications/ibus-setup-sora.desktop"
fi

# Strip C/C++/CGo ELF binaries (Go binaries are already built with -s -w -trimpath).
strip --strip-unneeded \
  "$STAGE$LIBDIR/libimecore.so.0.${RAW_VERSION}" \
  "$STAGE$LIBDIR/fcitx5/libimecore-fcitx5.so" \
  "$STAGE/usr/libexec/ibus-engine-imecore"

chmod 0644 \
  "$STAGE$LIBDIR/libimecore.so.0.${RAW_VERSION}" \
  "$STAGE$LIBDIR/fcitx5/libimecore-fcitx5.so"
chmod 0755 \
  "$STAGE/usr/bin/sora-preferences" \
  "$STAGE/usr/libexec/ibus-engine-imecore"

# Run dpkg-shlibdeps with a minimal source control stub and 2-column internal shlibs
# so libimecore.so.0 is recognized as provided by this package without a self-Depends.
cat > "$WORK/debian/control" <<'EOF'
Source: sora-ime
Section: utils
Priority: optional
Maintainer: Sora Contributors <https://github.com/kasuganosora/ime>

Package: sora-ime
Architecture: any
Description: Sora Chinese Pinyin input method
EOF

echo "libimecore 0" > "$STAGE/DEBIAN/shlibs"

SHLIBS_LINE="$(
  cd "$WORK"
  dpkg-shlibdeps -O \
    -l"$STAGE$LIBDIR" \
    "$STAGE$LIBDIR/libimecore.so.0.${RAW_VERSION}" \
    "$STAGE$LIBDIR/fcitx5/libimecore-fcitx5.so" \
    "$STAGE/usr/libexec/ibus-engine-imecore" \
    "$STAGE/usr/bin/sora-preferences"
)"
SHLIB_DEPENDS="${SHLIBS_LINE#shlibs:Depends=}"
if [[ -z "$SHLIB_DEPENDS" || "$SHLIB_DEPENDS" == "$SHLIBS_LINE" ]]; then
  echo "dpkg-shlibdeps failed to compute shared library dependencies: $SHLIBS_LINE" >&2
  exit 1
fi

echo "libimecore 0 sora-ime (>= ${DEB_VERSION})" > "$STAGE/DEBIAN/shlibs"

INSTALLED_SIZE="$(du -sk --exclude="$STAGE/DEBIAN" "$STAGE" | awk '{print $1}')"

sed \
  -e "s|@DEB_VERSION@|${DEB_VERSION}|g" \
  -e "s|@DEB_ARCH@|${DEB_ARCH}|g" \
  -e "s|@INSTALLED_SIZE@|${INSTALLED_SIZE}|g" \
  -e "s|@SHLIB_DEPENDS@|${SHLIB_DEPENDS}|g" \
  "$ROOT/packaging/deb/control.in" > "$STAGE/DEBIAN/control"

install -m 0755 "$ROOT/packaging/deb/postinst" "$STAGE/DEBIAN/postinst"
install -m 0755 "$ROOT/packaging/deb/postrm" "$STAGE/DEBIAN/postrm"
install -m 0644 "$ROOT/packaging/deb/triggers" "$STAGE/DEBIAN/triggers"

(
  cd "$STAGE"
  find usr -type f -print0 | LC_ALL=C sort -z | xargs -0 md5sum > DEBIAN/md5sums
)
chmod 0644 "$STAGE/DEBIAN/control" "$STAGE/DEBIAN/shlibs" "$STAGE/DEBIAN/md5sums"

OUT_DEB="$DIST_DIR/sora-ime_${DEB_VERSION}_${DEB_ARCH}.deb"
rm -f "$OUT_DEB"
dpkg-deb --root-owner-group -Zxz -z3 --build "$STAGE" "$OUT_DEB"

echo "Built $OUT_DEB"

if [[ -n "$JA_PACK_DIR" ]]; then
  JA_STAGE="$WORK/debian/sora-ime-ja"
  JA_VERSION_DIR="$JA_STAGE/usr/share/imecore/ja/versions/${DEB_VERSION}"
  mkdir -p "$JA_STAGE/DEBIAN" \
           "$JA_VERSION_DIR" \
           "$JA_STAGE/usr/share/doc/sora-ime-ja"
  install -m 0644 \
    "$JA_PACK_DIR/manifest.json" \
    "$JA_PACK_DIR/system.jadict" \
    "$JA_PACK_DIR/conn.bin" \
    "$JA_PACK_DIR/LICENSE.azookey.txt" \
    "$JA_VERSION_DIR/"
  (
    cd "$JA_VERSION_DIR"
    sha256sum manifest.json system.jadict conn.bin LICENSE.azookey.txt > SHA256SUMS
  )
  chmod 0644 "$JA_VERSION_DIR/SHA256SUMS"
  install -m 0644 "$ROOT/packaging/ja/NOTICE" "$JA_STAGE/usr/share/doc/sora-ime-ja/NOTICE"
  install -m 0644 "$ROOT/packaging/ja/copyright" "$JA_STAGE/usr/share/doc/sora-ime-ja/copyright"
  sed "s|@JA_VERSION@|${DEB_VERSION}|g" "$ROOT/packaging/deb/postinst-ja.in" > "$JA_STAGE/DEBIAN/postinst"
  sed "s|@JA_VERSION@|${DEB_VERSION}|g" "$ROOT/packaging/deb/postrm-ja.in" > "$JA_STAGE/DEBIAN/postrm"
  chmod 0755 "$JA_STAGE/DEBIAN/postinst" "$JA_STAGE/DEBIAN/postrm"

  JA_INSTALLED_SIZE="$(du -sk --exclude="$JA_STAGE/DEBIAN" "$JA_STAGE" | awk '{print $1}')"
  sed \
    -e "s|@DEB_VERSION@|${DEB_VERSION}|g" \
    -e "s|@INSTALLED_SIZE@|${JA_INSTALLED_SIZE}|g" \
    "$ROOT/packaging/deb/control-ja.in" > "$JA_STAGE/DEBIAN/control"
  (
    cd "$JA_STAGE"
    find usr -type f -print0 | LC_ALL=C sort -z | xargs -0 md5sum > DEBIAN/md5sums
  )
  chmod 0644 "$JA_STAGE/DEBIAN/control" "$JA_STAGE/DEBIAN/md5sums"

  OUT_JA_DEB="$DIST_DIR/sora-ime-ja_${DEB_VERSION}_all.deb"
  rm -f "$OUT_JA_DEB"
  dpkg-deb --root-owner-group -Zxz -z3 --build "$JA_STAGE" "$OUT_JA_DEB"
  echo "Built $OUT_JA_DEB"
fi
