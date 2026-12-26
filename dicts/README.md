# dicts — Open-Source Zero-Copy `mmap` Dictionary, Bigram, Association & Rerank Models

`dicts/` is the open-source data pack for `imecore`, built from [iDvel/rime-ice](https://github.com/iDvel/rime-ice) (雾凇拼音, **GPL-3.0**) plus a hand-curated modern/colloquial supplement (`dicts/supplement.dict.yaml`) and a Wide&Deep `101 -> 168 -> 168 -> 1` reranker MLP. Missing word forms are filled from other open dictionaries: the full rime-ice `tencent` list, [rime-frost](https://github.com/gaboolic/rime-frost) (**GPL-3.0**), and [rime-wanxiang](https://github.com/amzxyz/rime-wanxiang) (**CC-BY-4.0**). Existing rime-ice frequencies stay primary; fill sources only add absent word forms.

All large tables (`IMCD v2`, `IMCB v2`, `IMCA v2`) are pre-indexed, hardware-aligned, pointer-free binary images mapped directly via read-only `mmap` (`PROT_READ, MAP_SHARED`), enabling **sub-millisecond `Engine.LoadDataDir("dicts")` startup (`< 1 ms`)** and **`< 10 MB` private `RssAnon`** while remaining backward-compatible with legacy `v1` files.

The compiled binaries in this directory are committed to the repository (each strictly `< 95 MB` without Git LFS). Clone the repo and load `dicts/` directly. Rebuilding is only needed when the dictionary or models change. Checksums are in `SHA256SUMS`.

## Contents

| File | Format | Size / Scale | Description |
|------|--------|--------------|-------------|
| `supplement.dict.yaml` | Rime YAML | 440+ lines | Hand-curated modern terms (Linux/IBus/developer/systems/AI/cloud, prefecture cities & urban districts, everyday apps/brands, cross-phrase conversational collocations, and missing single-syllable/colloquial readings such as `俩 lia`, `拽 zhuai`, `嗯 hm`, `那 nei`, `谁 shei`, `命令行 ming ling xing`). |
| `imecore_dict.bin` | `IMCD` v2 | 85.97 MiB / 90.14 MB (`2,277,877` entries, `2,267,019` unique words, `628,575` hot indexed `rawCost <= 1600`) | Pre-indexed 64B-aligned zero-copy `mmap` dictionary compiled from `rime-ice` (`8105`, `41448`, `base`, `ext` lifted via `--ext-floor 280` for clean 2–6 char phrases, `others`, clean 3–6 char `tencent` collocations) + `supplement.dict.yaml` + clean 2–6 char common-char missing-word fills from `rime-frost` and `rime-wanxiang` + automatic `lve/nve -> lue/nue` and `得 dei -> de` aliases. Includes substring-deduplicated `WordBlob`, inline/variable-byte `SylIDs`, and pre-built CSR indexes for exact pinyin, best-word lookup, proper last-syllable prefixes, continuations, hot/cold initials, and phrase suffixes. |
| `imecore_bigram.bin` | `IMCB` v2 | 22.80 MiB / 23.90 MB (`180,000` vocab IDs, `3,200,000` edges) | Zero-copy `mmap` CSR binary bigram table (cost range `[-360, 380]`, fallback `400`) with an embedded self-contained `Word <-> BigramID` lookup section (zero Go maps), combining negative-PMI phrase transitions with open sentence transitions (`--assoc-bigrams`) and administrative place-stem propagation (`市/省/区` compounds such as `我在 -> 深圳市`). |
| `imecore_rerank.bin` | `IMCM` v1 | 183,212 B (`101 -> 168 -> 168 -> 1`) | Native Wide&Deep MLP reranker trained on zero-skew `Engine.ExtractAlignedSamples` features using frequency-monotonic pairwise `RankNet` (unbiased tail negative weighting, counterfactual common-vs-rare pairs, and monotonic wide skip-weight projection). |
| `imecore_assoc.bin` | `IMCA` v2 | 7.13 MiB / 7.47 MB (`78,301` words, `857,475` bigrams, `53,296` trigrams / `90,736` edges) | Pre-indexed 4/8B-aligned zero-copy `mmap` next-word association table mined from open Chinese sentence corpora (Leipzig news, Wikipedia, and simplified web sentences) with offensive/fragment/press-conference noise cleaned, conversational 1-char function prefixes (`在/是/了/的`) rebalanced, and `rime-ice` + `supplement.dict.yaml` backoff (`--base-assoc`). |
| `imecore_assoc_rank.bin` | `IMAR` v1 | 4,376 B (`16 -> 32 -> 16 -> 1`) | Compact association ranker trained via vectorized mini-batch Adam on open next-token labels. |
| `imecore_radical.bin` | `IMCR` v1 | 6.03 MiB / 6.32 MB (`40,596` Hanzi, `5,870` components, `77,277` decompositions, `69,983` stroke entries) | Pre-indexed 64B-aligned zero-copy `mmap` radical decomposition, `GB13000.1` + `rime-stroke` `h/s/p/n/z` stroke-order, and tone-marked reading table for `v`-mode lookup (`vhuohuo -> 炎 (yán)`, `vszszh -> 凹 (āo)`). |

## Binary Format Specifications (Little-Endian)

All loaders (`LoadNativeDict`, `LoadBigram`, `LoadAssocTable`, `LoadRadicalDict`) accept zero-copy `mmap` images (`IMCD v2`, `IMCB v2`, `IMCA v2`, `IMCR v1`) as well as legacy `v1` dictionary/bigram/association files.

### `IMCD` v2 (`imecore_dict.bin`, backward-compatible with `v1`)
- **Header (320 bytes)**:
  - Fixed header (`64 bytes`): `magic="IMCD"`, `version=uint32(2)`, `flags=uint32`, `headerSize=uint32(320)`, `fileSize=uint64`, `sylCount=uint32`, `entryCount=uint32`, `uniqueWordCount=uint32`, `maxSyl=uint32`, `maxBigramID=uint32`, `sectionCount=uint32(13)`, `checksum64=uint64` (FNV-1a over header + section directory), `reserved=uint64(0)`.
  - Section directory (`16 * 16 bytes`): `{ offset: uint64, length: uint32, count: uint32 }`, every non-empty section 64-byte aligned.
- **64B-Aligned Sections (`0..12`)**:
  `[0] SylTable`, `[1] WordBlob` (overlap-deduplicated UTF-8), `[2] SylIDs` (varbyte-packed multi-syllable tuples; 1-syllable IDs inline in entry), `[3] Entries` (`12 B` packed `3 * uint32` sorted by `(keyBucket16, sylTuple, rawCost, word)`), `[4] BigramVocab` (`(maxBigramID+1) * uint32`), `[5] ByKeyDir` (`65537 * uint32`), `[6] ByWordBest` (`65537 * uint32` dir + UTF-8 bucket-sorted `entryIdx`), and `[7..12]` compact `HashCSR` tables (`ByLastPrefix`, `BySylPrefix`, `ByInitials`, `ByInitialsPref`, `TailInitials`, `PhrasePrefix`).

### `IMCB` v2 (`imecore_bigram.bin`, backward-compatible with `v1`)
- **Header (24 bytes)**: `magic="IMCB"`, `version=uint32(2)`, `maxWordID=uint32`, `entryCount=uint32`, `fallbackCost=uint16`, `minCost=int16`, `wordBlobLen=uint32` (`0` in `v1`).
- **CSR Offsets (`offset 24`, 4B-aligned)**: `(maxWordID + 2) * uint32`.
- **Sorted Entries (`entryCount * 6 bytes`)**: `[curID: uint32][cost: int16]` sorted ascending by `curID` within each `prevID` bucket, followed by `0` or `2` zero padding bytes to 4-byte alignment.
- **Self-Contained Zero-Copy Vocab Section (`v2`)**:
  - `idWordOffsets`: `(maxWordID + 2) * uint32` (1-based CSR offsets into `wordBlob` for O(1) `WordByID`).
  - `wordHashDir`: `65537 * uint32` (16-bit prefix directory `fnv64a(word) >> 48`).
  - `wordHashEntries`: `hashCount * 8 bytes` (`[hashLo32: uint32][wordID: uint32]` sorted per bucket for O(1) `WordID`).
  - `wordBlob`: `wordBlobLen` raw UTF-8 bytes.

### `IMCA` v2 (`imecore_assoc.bin`, backward-compatible with `v1`)
- **Header (32 bytes)**: `magic="IMCA"`, `version=uint32(2)`, `wordCount=uint32`, `biCount=uint32`, `triKeyCount=uint32`, `triEdgeCount=uint32`, `wordBlobLen=uint32`, `flags=uint32(1)` (`bit 0 = UTF-8 byte-sorted word table`).
- **`triKeys` (`offset 32`, 8B-aligned)**: `triKeyCount * uint64` sorted `((uint64(id1) << 32) | uint64(id2))`.
- **4B-Aligned Directories & CSR Offsets**: `wordFirstByteDir[257]uint32` (1-based `wordID` range per leading UTF-8 byte), `wordOffsets[wordCount+2]uint32`, `biOffsets[wordCount+2]uint32`, `triOffsets[triKeyCount+1]uint32`.
- **Packed Successors & UTF-8 Words**: `biEntries` (`biCount * 6B`: `[nextID: uint32][score: uint16]`), `triEntries` (`triEdgeCount * 6B`), and strictly UTF-8 sorted `wordBlob` (`wordBlobLen` bytes).

### `IMCR` v1 (`imecore_radical.bin`)
- **Header (256 bytes)**:
  - Fixed header (`64 bytes`): `magic="IMCR"`, `version=uint32(1)`, `flags=uint32(0)`, `headerSize=uint32(256)`, `fileSize=uint64`, `sylCount=uint32`, `compCount=uint32`, `charCount=uint32`, `decompCount=uint32`, `strokeEntryCount=uint32`, `sectionCount=uint32(12)`, `checksum64=uint64` (FNV-1a over `hdr[0:48] + hdr[64:256]`), `reserved=uint64(0)`.
  - Section directory (`12 * 16 bytes`): `{ offset: uint64, length: uint32, count: uint32 }`, every non-empty section 64-byte aligned.
- **64B-Aligned Sections (`0..11`, zero Go pointers)**:
  `[0] SylTable` (sorted ASCII length-prefixed canonical syllables), `[1] CompTable` (`12 B` component records with up to 3 canonical syllable IDs, colloquial radical tag `0..32`, and stroke count), `[2] CharTable` (`16 B` target Hanzi records with `rawCost`, canonical `learnSylID`, `toneRef`, `strokeRef`, `in8105` & `strokeTarget` flags), `[3] ToneBlob` (deduplicated UTF-8 tone readings), `[4] StrokeBlob` (substring-deduplicated `h/s/p/n/z` bytes), `[5] StrokeIndex` (`8 B` lexicographically sorted stroke entries for O(log N) exact, prefix, and `?` wildcard lookup), `[6] DecompTable` (`8 B` component-tuple descriptors), `[7] CompIDStream` (`uint16[]`), `[8] ByOrdSylCSR` (`HashCSR`), `[9] ByBagSylCSR` (`HashCSR`), `[10] ByFirstSylCSR` (`[sylCount+1]uint32` + `uint32[]` postings for trailing-prefix and radical+stroke mixed lookup), and `[11] ByInitCSR` (`HashCSR` for 2–4 component-initial shorthand).

### `IMCM` v1 (`imecore_rerank.bin`) & `IMAR` v1 (`imecore_assoc_rank.bin`)
- **`IMCM` Header (24 bytes)**: `magic="IMCM"`, `version=uint32(1)`, `inDim=uint32(101)`, `h1=uint32(168)`, `h2=uint32(168)`, `flags=uint32(1)` (`bit 0 = imcmFlagRichFeatures`), followed by IEEE-754 `float32` weights `w0[h1*inDim]`, `b0[h1]`, `w1[h2*h1]`, `b1[h2]`, `w2[h2+inDim]` (`183,212 B` total).
- **`IMAR` Header (20 bytes)**: `magic="IMAR"`, `version=uint32(1)`, `inDim=uint32(16)`, `h1=uint32(32)`, `h2=uint32(16)`, followed by IEEE-754 `float32` weights (`4,376 B` total).

## Usage & Runtime Custom Overlay (`custom.dict.yaml`)

The binaries in `dicts/` are prebuilt; a normal checkout does not need the rebuild steps.

- **Runtime Custom Dictionary Overlay**:
  `Engine.LoadDataDir(dir)` maps `dicts/*.bin` with zero Go heap allocation and overlays optional Rime-compatible `word<TAB>pinyin<TAB>weight` YAML/TSV files into a lazy delta layer (without rebuilding `.bin` files) from:
  1. `<dir>/custom.dict.yaml` (if present)
  2. `${XDG_CONFIG_HOME:-~/.config}/imecore/custom.dict.yaml` (if present)
- **CLI**:
  ```bash
  ./build/imecore-cli
  ./build/imecore-cli vhuohuo vhuohuohuo vszszh
  ./build/imecore-cli -bench
  ```
- **Go API**:
  ```go
  eng := imecore.NewEngine(imecore.DefaultConfig())
  defer eng.Close() // flushes UserDict and munmaps read-only dictionary/model pages
  n, err := eng.LoadDataDir("dicts")
  assoc := eng.Associate("今天")                  // post-commit next-word candidates
  assoc = eng.AssociateWithContext("今天", "天气") // trigram + bigram association
  prev2, prev1 := eng.ContextWords("今天天气很好") // segments host preceding text
  ```
- **C ABI**:
  `ime_engine_load_data_dir(eng, "dicts", &count)` maps the dictionary, optional `custom.dict.yaml` overlays, bigram table, reranker, association table, and `v`-mode radical/stroke table; `ime_engine_free(eng)` flushes user history and unmaps all mapped files.

## Rebuilding & Retraining From Scratch

Skip this section unless you are regenerating the committed binaries.

```bash
# 1. Clone upstream open dictionaries
git clone --depth 1 https://github.com/iDvel/rime-ice.git /tmp/rime-ice
git clone --depth 1 https://github.com/gaboolic/rime-frost.git /tmp/rime-frost
git clone --depth 1 -b wanxiang https://github.com/amzxyz/rime-wanxiang.git /tmp/rime-wanxiang

# 2. Pass 1: Build raw IMCD v1 (--v1-only) so build_assoc.py can inspect unigram costs
python3 tools/dicts/build_dicts.py \
  --rime-ice /tmp/rime-ice/cn_dicts \
  --supplement dicts/supplement.dict.yaml \
  --frost /tmp/rime-frost \
  --wanxiang /tmp/rime-wanxiang \
  --ext-floor 280 \
  --v1-only \
  --out-dir dicts

# 3. Clean & re-blend imecore_assoc.bin (emits aligned IMCA v2; offline via --base-assoc or from /tmp/assoc-corpus)
# Optional fresh Leipzig download (CC-BY 4.0; convert traditional lines with OpenCC):
#   curl -LO https://downloads.wortschatz-leipzig.de/corpora/zho_news_2020_300K.tar.gz
#   curl -LO https://downloads.wortschatz-leipzig.de/corpora/zho_wikipedia_2018_300K.tar.gz
#   curl -LO https://downloads.wortschatz-leipzig.de/corpora/zho-cn_web_2015_300K.tar.gz
python3 tools/dicts/build_assoc.py \
  --rime-ice /tmp/rime-ice/cn_dicts \
  --supplement dicts/supplement.dict.yaml \
  --dict dicts/imecore_dict.bin \
  --corpus /tmp/assoc-corpus \
  --base-assoc dicts/imecore_assoc.bin \
  --out dicts/imecore_assoc.bin \
  --dump-train /tmp/dicts_assoc_train.bin

python3 tools/dicts/train_assoc.py \
  --data /tmp/dicts_assoc_train.bin \
  --out dicts/imecore_assoc_rank.bin

# 4. Pass 2: Blend sentence bigrams (--assoc-bigrams) into IMCB v2, compile IMCD v2 in-place via
#    cmd/dicts-compile (< 95 MB), and dump common training queries
python3 tools/dicts/build_dicts.py \
  --rime-ice /tmp/rime-ice/cn_dicts \
  --supplement dicts/supplement.dict.yaml \
  --frost /tmp/rime-frost \
  --wanxiang /tmp/rime-wanxiang \
  --ext-floor 280 \
  --assoc-bigrams dicts/imecore_assoc.bin \
  --out-dir dicts \
  --dump-queries /tmp/dicts_queries.tsv

# (Optional offline format-only v1 -> v2 compilers without re-cloning upstream corpora):
#   go run ./cmd/dicts-compile -in <imcd_v1.bin> -out dicts/imecore_dict.bin
#   python3 tools/dicts/build_dicts.py --upgrade-bigram-v2 <imcb_v1.bin> --dict dicts/imecore_dict.bin --out dicts/imecore_bigram.bin
#   python3 tools/dicts/build_assoc.py --upgrade-v2 <imca_v1.bin> --out dicts/imecore_assoc.bin

# 5. Extract exact aligned 101-dim features from Go Engine (zero train/serve skew)
go run ./cmd/dicts-dump \
  -data-dir dicts \
  -queries /tmp/dicts_queries.tsv \
  -out /tmp/dicts_train.bin \
  -limit 18000

# 6. Train frequency-monotonic Wide&Deep MLP and export imecore_rerank.bin
python3 tools/dicts/train_rerank.py \
  --data /tmp/dicts_train.bin \
  --out dicts/imecore_rerank.bin \
  --epochs 24

# 7. Compile IMCR v1 radical decomposition, stroke-order & tone table (imecore_radical.bin)
git clone --depth 1 https://github.com/mirtlecn/rime-radical-pinyin.git /tmp/rime-radical-pinyin
git clone --depth 1 https://github.com/kfcd/chaizi.git /tmp/chaizi
git clone --depth 1 https://github.com/yi-bai/ids.git /tmp/yi-bai-ids
git clone --depth 1 https://github.com/YQ-YSY/stroke-seq_MB.git /tmp/stroke-seq_MB
git clone --depth 1 https://github.com/rime/rime-stroke.git /tmp/rime-stroke
git clone --depth 1 https://github.com/mozillazg/pinyin-data.git /tmp/pinyin-data
python3 tools/dicts/build_radical.py \
  --dict dicts/imecore_dict.bin \
  --rime-ice /tmp/rime-ice/cn_dicts \
  --radical-pinyin /tmp/rime-radical-pinyin \
  --chaizi /tmp/chaizi \
  --yibai-ids /tmp/yi-bai-ids \
  --gb-strokes /tmp/stroke-seq_MB/单字码表/单字_笔顺码_20988个.txt \
  --rime-stroke /tmp/rime-stroke/stroke.dict.yaml \
  --pinyin-data /tmp/pinyin-data \
  --out dicts/imecore_radical.bin

# 8. Update & verify SHA256SUMS
(cd dicts && sha256sum imecore_assoc.bin imecore_assoc_rank.bin imecore_bigram.bin imecore_dict.bin imecore_radical.bin imecore_rerank.bin supplement.dict.yaml > SHA256SUMS && sha256sum -c SHA256SUMS)
```

## License & Attribution

- Upstream lexical corpus: [iDvel/rime-ice](https://github.com/iDvel/rime-ice) licensed under **GPL-3.0**.
- Missing-word fills: [rime-frost](https://github.com/gaboolic/rime-frost) (**GPL-3.0**) and [rime-wanxiang](https://github.com/amzxyz/rime-wanxiang) (**CC-BY-4.0**).
- Radical decompositions, stroke orders, and tone readings (`dicts/imecore_radical.bin`):
  - [mirtlecn/rime-radical-pinyin](https://github.com/mirtlecn/rime-radical-pinyin) (**GPL-3.0**)
  - [kfcd/chaizi](https://github.com/kfcd/chaizi) (漢語拆字字典, **CC-BY-3.0**)
  - [yi-bai/ids](https://github.com/yi-bai/ids) (**MIT**)
  - [YQ-YSY/stroke-seq_MB](https://github.com/YQ-YSY/stroke-seq_MB) (`GB13000.1` stroke orders, **GPL-3.0+**)
  - [rime/rime-stroke](https://github.com/rime/rime-stroke) (五筆畫, **LGPL-3.0**)
  - [mozillazg/pinyin-data](https://github.com/mozillazg/pinyin-data) (**MIT**)
- Supplement (`dicts/supplement.dict.yaml`), build/training scripts (`tools/dicts/`, `cmd/dicts-compile`), and native zero-copy binary loaders (`core/nativedict.go`, `core/bigram.go`, `core/mlp.go`, `core/assocdict.go`, `core/radicaldict.go`) belong to this repository.
- Association sentence counts: Leipzig Corpora Collection `zho_news_2020_300K`, `zho_wikipedia_2018_300K`, and `zho-cn_web_2015_300K` (**CC-BY 4.0**).
