#!/usr/bin/env bash
# Build a self-contained prebuilt libimecore dynamic library + dictionaries SDK archive (.tar.gz)
# for Linux (amd64/arm64) or macOS (arm64/amd64).
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
DIST_DIR="${DIST_DIR:-$ROOT/dist}"

usage() {
  cat <<'EOF'
Usage: ./scripts/build-sdk.sh

Build dist/libimecore-<version>-<os>-<arch>.tar.gz with the shared library,
C11/C++17 headers, relocatable CMake & pkg-config files, CLI tool, and prebuilt dicts/*.bin.

Environment:
  VERSION    upstream version override (default: exact git v* tag or Makefile VERSION)
  DIST_DIR   output directory (default: ./dist)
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

GOOS="$(go env GOOS)"
GOARCH="$(go env GOARCH)"
SONAME_MAJOR="0"

case "$GOOS" in
  linux|darwin) ;;
  *)
    echo "build-sdk.sh targets linux/darwin (got GOOS=$GOOS); on Windows use pwsh ./scripts/build-sdk.ps1" >&2
    exit 1
    ;;
esac

PKG_NAME="libimecore-${RAW_VERSION}-${GOOS}-${GOARCH}"
WORK="$(mktemp -d)"
trap 'rm -rf -- "$WORK"' EXIT

STAGE="$WORK/$PKG_NAME"
mkdir -p "$STAGE/bin" "$STAGE/lib/pkgconfig" "$STAGE/include" "$STAGE/dicts" "$STAGE/cmake" "$DIST_DIR"

cd "$ROOT"

GO_VER_LDFLAGS="-s -w -X github.com/kasuganosora/ime/core.Version=${RAW_VERSION}"

if [[ "$GOOS" == "linux" ]]; then
  REAL_LIB="libimecore.so.${SONAME_MAJOR}.${RAW_VERSION}"
  CGO_ENABLED=1 CGO_LDFLAGS="${CGO_LDFLAGS:-} -Wl,-soname,libimecore.so.${SONAME_MAJOR}" \
    go build -trimpath -ldflags "$GO_VER_LDFLAGS" -buildmode=c-shared \
    -o "$STAGE/lib/$REAL_LIB" ./capi
  rm -f "$STAGE/lib/libimecore.so.${SONAME_MAJOR}.${RAW_VERSION%.*}"*.h "$STAGE/lib"/*.h
  if command -v strip >/dev/null 2>&1; then
    strip --strip-unneeded "$STAGE/lib/$REAL_LIB"
  fi
  chmod 0755 "$STAGE/lib/$REAL_LIB"
  ln -s "$REAL_LIB" "$STAGE/lib/libimecore.so.${SONAME_MAJOR}"
  ln -s "libimecore.so.${SONAME_MAJOR}" "$STAGE/lib/libimecore.so"
else
  REAL_LIB="libimecore.${SONAME_MAJOR}.dylib"
  CGO_ENABLED=1 CGO_LDFLAGS="${CGO_LDFLAGS:-} -Wl,-install_name,@rpath/${REAL_LIB}" \
    go build -trimpath -ldflags "$GO_VER_LDFLAGS" -buildmode=c-shared \
    -o "$STAGE/lib/$REAL_LIB" ./capi
  rm -f "$STAGE/lib"/*.h
  chmod 0755 "$STAGE/lib/$REAL_LIB"
  ln -s "$REAL_LIB" "$STAGE/lib/libimecore.dylib"
fi

CGO_ENABLED=0 go build -trimpath -ldflags "$GO_VER_LDFLAGS" \
  -o "$STAGE/bin/imecore-cli" ./cmd/imecore-cli
chmod 0755 "$STAGE/bin/imecore-cli"

cat > "$STAGE/lib/pkgconfig/imecore.pc" <<EOF
prefix=\${pcfiledir}/../..
exec_prefix=\${prefix}
libdir=\${exec_prefix}/lib
includedir=\${prefix}/include

Name: imecore
Description: Sora Pinyin IME core zero-copy dynamic library
Version: ${RAW_VERSION}
Libs: -L\${libdir} -limecore
Cflags: -I\${includedir}
EOF

install -m 0644 include/imecore.h "$STAGE/include/imecore.h"
install -m 0644 wrappers/cpp/imecore_wrapper.hpp "$STAGE/include/imecore_wrapper.hpp"
install -m 0644 packaging/sdk/imecoreConfig.cmake "$STAGE/cmake/imecoreConfig.cmake"
install -m 0644 packaging/sdk/README.md "$STAGE/README.md"

DICT_BINS=(
  imecore_dict.bin
  imecore_bigram.bin
  imecore_assoc.bin
  imecore_assoc_rank.bin
  imecore_radical.bin
  imecore_rerank.bin
)
for bin in "${DICT_BINS[@]}"; do
  test -f "dicts/$bin" || { echo "missing required dictionary file: dicts/$bin" >&2; exit 1; }
  install -m 0644 "dicts/$bin" "$STAGE/dicts/$bin"
done
if [[ -f dicts/SHA256SUMS ]]; then
  install -m 0644 dicts/SHA256SUMS "$STAGE/dicts/SHA256SUMS"
fi

OUT_ARCHIVE="$DIST_DIR/${PKG_NAME}.tar.gz"
rm -f "$OUT_ARCHIVE"
tar -C "$WORK" -czf "$OUT_ARCHIVE" "$PKG_NAME"
echo "Built $OUT_ARCHIVE"
