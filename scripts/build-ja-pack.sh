#!/usr/bin/env bash
# Build the Sora Japanese data pack from the pinned public azooKey snapshot
# plus Sora's open Japanese supplement dictionary (dicts/ja_supplement.tsv).
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
DIST_DIR="${DIST_DIR:-$ROOT/dist}"
COMMIT="4d418525b090cf49c219819d05a7e3cc2a4346eb"
ARCHIVE_SHA256="9a4f66c3f4b6a80d59471eb7890209faf49a6c856e7a72c1a6f9b862266aa026"
SOURCE_URL="${SORA_JA_SOURCE_URL:-https://codeload.github.com/azooKey/azooKey_dictionary_storage/tar.gz/$COMMIT}"
OUT="$DIST_DIR/sora-ja-pack"
VERIFY_REBUILD=0
QUALITY_GATE=0
QUALITY_REPORT=""
USE_DEFAULT_SUPPLEMENT=1
SUPPLEMENTS=()

usage() {
  cat <<'EOF'
Usage: ./scripts/build-ja-pack.sh [--out DIR] [--verify-rebuild] [--quality-gate]
                                  [--quality-report FILE] [--supplement FILE]
                                  [--no-supplement]

Build the Sora Japanese data pack from the pinned public azooKey snapshot.
By default, dicts/ja_supplement.tsv is merged if present.
The output directory receives manifest.json, system.jadict, conn.bin and
LICENSE.azookey.txt.

Environment:
  SORA_JA_SOURCE_ARCHIVE  local source tar.gz (default: download pinned URL)
  SORA_JA_SOURCE_URL      mirror of the pinned tar.gz (SHA-256 is still enforced)
  DIST_DIR                default output parent (default: ./dist)

Options:
  --out DIR          output pack directory (default: ./dist/sora-ja-pack)
  --verify-rebuild   compile twice and require byte-identical pack directories
  --quality-gate     run the frozen holdout quality gate before publishing output
  --quality-report   write the JSON quality report to FILE (requires --quality-gate)
  --supplement PATH  merge an extra TSV or lexicon IR supplement (repeatable)
  --no-supplement    disable automatic inclusion of dicts/ja_supplement.tsv
EOF
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --out)
      [[ $# -ge 2 ]] || { usage >&2; exit 1; }
      OUT="$2"
      shift 2
      ;;
    --verify-rebuild)
      VERIFY_REBUILD=1
      shift
      ;;
    --quality-gate)
      QUALITY_GATE=1
      shift
      ;;
    --quality-report)
      [[ $# -ge 2 ]] || { usage >&2; exit 1; }
      QUALITY_REPORT="$2"
      shift 2
      ;;
    --supplement)
      [[ $# -ge 2 ]] || { usage >&2; exit 1; }
      SUPPLEMENTS+=("$2")
      shift 2
      ;;
    --no-supplement)
      USE_DEFAULT_SUPPLEMENT=0
      shift
      ;;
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

if [[ -n "$QUALITY_REPORT" && "$QUALITY_GATE" -ne 1 ]]; then
  echo "--quality-report requires --quality-gate" >&2
  exit 1
fi

sha256_file() {
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$1" | awk '{print $1}'
  elif command -v shasum >/dev/null 2>&1; then
    shasum -a 256 "$1" | awk '{print $1}'
  else
    echo "sha256sum or shasum is required" >&2
    exit 1
  fi
}

if ! command -v go >/dev/null 2>&1; then
  echo "Go is required to build the Sora Japanese data pack" >&2
  exit 1
fi

WORK="$(mktemp -d)"
trap 'rm -rf -- "$WORK"' EXIT

if [[ -n "${SORA_JA_SOURCE_ARCHIVE:-}" ]]; then
  archive="$SORA_JA_SOURCE_ARCHIVE"
  if [[ "$archive" != /* ]]; then
    archive="$PWD/$archive"
  fi
  [[ -f "$archive" ]] || { echo "source archive not found: $archive" >&2; exit 1; }
else
  archive="$WORK/azooKey_dictionary_storage-$COMMIT.tar.gz"
  if command -v curl >/dev/null 2>&1; then
    curl --fail --location --retry 3 --output "$archive" "$SOURCE_URL"
  elif command -v wget >/dev/null 2>&1; then
    wget --quiet --output-document="$archive" "$SOURCE_URL"
  else
    echo "curl or wget is required to download the pinned source archive" >&2
    exit 1
  fi
fi

actual_sha256="$(sha256_file "$archive")"
if [[ "$actual_sha256" != "$ARCHIVE_SHA256" ]]; then
  echo "source archive SHA-256 mismatch: got $actual_sha256, want $ARCHIVE_SHA256" >&2
  exit 1
fi

tar -xzf "$archive" -C "$WORK"
source_dir="$WORK/azooKey_dictionary_storage-$COMMIT"
if [[ ! -f "$source_dir/LICENSE" ]]; then
  echo "pinned source archive has no root LICENSE" >&2
  exit 1
fi

COMPILE_ARGS=(-source azookey -input "$source_dir")
if [[ "$USE_DEFAULT_SUPPLEMENT" -eq 1 && -f "$ROOT/dicts/ja_supplement.tsv" ]]; then
  COMPILE_ARGS+=(-supplement "$ROOT/dicts/ja_supplement.tsv")
fi
for supp in "${SUPPLEMENTS[@]}"; do
  if [[ "$supp" != /* ]]; then
    supp="$PWD/$supp"
  fi
  COMPILE_ARGS+=(-supplement "$supp")
done

go -C "$ROOT" build -trimpath -o "$WORK/ja-dict-compile" ./cmd/ja-dict-compile
"$WORK/ja-dict-compile" "${COMPILE_ARGS[@]}" -out "$WORK/pack"

for file in manifest.json system.jadict conn.bin LICENSE.azookey.txt; do
  if [[ ! -s "$WORK/pack/$file" ]]; then
    echo "compiled pack is missing $file" >&2
    exit 1
  fi
done
cmp "$source_dir/LICENSE" "$WORK/pack/LICENSE.azookey.txt" || {
  echo "compiled pack license does not match the pinned source LICENSE" >&2
  exit 1
}
grep -q '"license": "Apache-2.0"' "$WORK/pack/manifest.json" || {
  echo "compiled pack manifest does not declare the Apache-2.0 source license" >&2
  exit 1
}

if [[ "$VERIFY_REBUILD" -eq 1 ]]; then
  "$WORK/ja-dict-compile" "${COMPILE_ARGS[@]}" -out "$WORK/pack-rebuild"
  if ! diff -rq "$WORK/pack" "$WORK/pack-rebuild" >/dev/null; then
    echo "second compilation produced different bytes; refusing to publish" >&2
    diff -rq "$WORK/pack" "$WORK/pack-rebuild" >&2 || true
    exit 1
  fi
fi

if [[ "$QUALITY_GATE" -eq 1 ]]; then
  go -C "$ROOT" build -trimpath -o "$WORK/sora-ja-quality" ./cmd/sora-ja-quality
  if ! "$WORK/sora-ja-quality" -data "$WORK/pack" -gate -json >"$WORK/quality-report.json"; then
    echo "frozen holdout quality gate failed" >&2
    exit 1
  fi
  if [[ -n "$QUALITY_REPORT" ]]; then
    mkdir -p "$(dirname "$QUALITY_REPORT")"
    cp "$WORK/quality-report.json" "$QUALITY_REPORT"
  fi
fi

mkdir -p "$OUT"
install -m 0644 \
  "$WORK/pack/manifest.json" \
  "$WORK/pack/system.jadict" \
  "$WORK/pack/conn.bin" \
  "$WORK/pack/LICENSE.azookey.txt" \
  "$OUT/"

echo "Built Japanese pack in $OUT"
sha256_file "$OUT/manifest.json" | sed 's/^/manifest.json sha256 /'
sha256_file "$OUT/system.jadict" | sed 's/^/system.jadict sha256 /'
sha256_file "$OUT/conn.bin" | sed 's/^/conn.bin sha256 /'
sha256_file "$OUT/LICENSE.azookey.txt" | sed 's/^/LICENSE.azookey.txt sha256 /'
