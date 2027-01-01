# dicts — Permissive Zero-Copy `mmap` Dictionary, Bigram, Association & Rerank Models

`dicts/` is the 100% permissive (zero GPL, zero LGPL, zero CC-BY/ShareAlike) Chinese data pack for `imecore`, built clean-room from commercial- and closed-source-compatible upstream sources (**Apache-2.0**, **MIT**, **BSD-2-Clause**, **Unicode-3.0**) plus Sora's original supplement (`dicts/supplement.dict.yaml`) and freshly trained Wide&Deep `101 -> 168 -> 168 -> 1` reranker and `16 -> 32 -> 16 -> 1` association ranker MLPs. Full upstream commit SHAs, allowlisted file scopes, and copyright notices are maintained in [`dicts/THIRD_PARTY_NOTICES.md`](THIRD_PARTY_NOTICES.md).

All large tables (`IMCD v2`, `IMCB v2`, `IMCA v2`, `IMCR v1`) are pre-indexed, hardware-aligned, pointer-free binary images mapped directly via read-only `mmap` (`PROT_READ, MAP_SHARED`), enabling **sub-millisecond `Engine.LoadDataDir("dicts")` startup (`< 0.5 ms`)** and **`< 10 MB` private `RssAnon`** while remaining backward-compatible with legacy `v1` files.

The compiled binaries in this directory are committed to the repository (total ~`65.9 MiB`, each strictly `< 95 MB` without Git LFS). Clone the repo and load `dicts/` directly. Rebuilding is only needed when the dictionary or models change. Checksums are in `SHA256SUMS`.

## Contents

| File | Format | Size / Scale | Description |
|------|--------|--------------|-------------|
| `supplement.dict.yaml` | Rime YAML | 440+ lines | Original Sora hand-curated modern terms (Linux/IBus/developer/systems/AI/cloud, prefecture cities & urban districts, everyday apps/brands, cross-phrase conversational collocations, and missing single-syllable/colloquial readings such as `俩 lia`, `拽 zhuai`, `嗯 hm`, `那 nei`, `谁 shei`, `命令行 ming ling xing`). |
| `THIRD_PARTY_NOTICES.md` | Markdown | Attribution & SBOM | Pinned upstream commit SHAs, exact allowlisted files, exclusions, and copyright/license notices for commercial/closed-source embedding. |
| `imecore_dict.bin` | `IMCD` v2 | 32.75 MiB / 34.34 MB (`775,447` entries, `765,459` unique words) | Pre-indexed 64B-aligned zero-copy `mmap` dictionary compiled clean-room from Google AOSP PinyinIME (**Apache-2.0**), `hankcs/HanLP 1.x` (**Apache-2.0**), `fxsjy/jieba` (**MIT**), `thunlp/THUOCL` (**MIT**), `BYVoid/OpenCC` (**Apache-2.0**), strictly clean Unihan/MIT subsets of `mozillazg/pinyin-data` & `phrase-pinyin-data` (**MIT + Unicode-3.0**, excluding `cc_cedict`/`zdic`), modern **Apache-2.0** Chinese sentence corpora (`CASIA-LM/ChineseWebText2.0`, `m-a-p/Matrix`, `OpenAssistant/oasst1+2`) for unigram calibration & high-PMI 3–6 char collocation mining, plus `supplement.dict.yaml` and bidirectional `lve/nve <-> lue/nue` & `得 dei -> de` aliases. |
| `imecore_bigram.bin` | `IMCB` v2 | 22.88 MiB / 23.99 MB (`179,849` active IDs in `180,000` slots, `3,196,655` edges) | Zero-copy `mmap` CSR binary bigram table (cost range `[-360, 380]`, fallback `400`) with an embedded self-contained `Word <-> BigramID` lookup section (zero Go maps), blending `HanLP CoreNatureDictionary.ngram.txt` (**Apache-2.0**, `2.29M` edges), modern **Apache-2.0** sentence transitions (`2.00M` edges), `IMCA` transitions (`--assoc-bigrams`), internal phrase transitions, and administrative place-stem propagation (`市/省/区`). |
| `imecore_rerank.bin` | `IMCM` v1 | 183,212 B (`101 -> 168 -> 168 -> 1`) | Native Wide&Deep MLP reranker trained from scratch on zero-skew `Engine.ExtractAlignedSamples` features using frequency-monotonic pairwise `RankNet`. |
| `imecore_assoc.bin` | `IMCA` v2 | 4.87 MiB / 5.11 MB (`41,873` words, `616,755` bigrams, `37,147` trigrams / `57,552` edges) | Pre-indexed 4/8B-aligned zero-copy `mmap` next-word association table mined clean-room from **Apache-2.0** modern Chinese corpora (`ChineseWebText2.0`, `Matrix`, `oasst1+2`) proportionally blended with **Apache-2.0** `HanLP CoreNatureDictionary.ngram.txt`, offensive/fragment noise cleaned, and conversational priors applied. |
| `imecore_assoc_rank.bin` | `IMAR` v1 | 4,376 B (`16 -> 32 -> 16 -> 1`) | Compact association ranker trained from scratch via vectorized mini-batch Adam on clean next-token labels. |
| `imecore_radical.bin` | `IMCR` v1 | 5.23 MiB / 5.49 MB (`44,395` Hanzi, `5,849` components, `62,161` decompositions, `20,944` stroke entries) | Pre-indexed 64B-aligned zero-copy `mmap` radical decomposition, `h/s/p/n/z` stroke-order, and tone-marked reading table for `v`-mode lookup (`vhuohuo -> 炎 (yán)`, `vszszh -> 凹 (āo)`), compiled strictly from `yi-bai/ids` (**MIT**), `yefeijiang/Chinese-characters-code-table` (**BSD-2-Clause**), `theajack/cnchar` (**MIT**), and clean Unihan/MIT `pinyin-data` files. |

## Reviewed additions and cleanup

[`coverage.tsv`](coverage.tsv) records 10,803 additional word and reading pairs, including 10,801 new words. Each row points to a line in an upstream file or to an existing project preference in `IME_PINYIN_PREFER`. [The source registry](../tools/dicts/coverage_sources.json) pins the revisions, paths and file hashes.

The verifier checks the source files and reconstructs each reading from the public data. It uses explicit phrase readings where available. For other headwords it combines known phrases with unambiguous character readings. HanLP token pairs must occur at least 18 times, have at least 7 bits of pointwise mutual information and pass part-of-speech and reading checks. In 强烈＋地震 and 真实＋地址 the noun determines the reading of 地.

[`cleanup.tsv`](../tools/dicts/cleanup.tsv) records 3,717 exact edits to the original base. A dash removes a key (621 readings on 620 words). A plain replacement corrects a reading (2,781 keys, including seven whose destination already existed). A leading plus adds a preferred reading while leaving an input alias available (315 keys). For training queries the full builder skips those original aliases. Corrections preserve the original cost and bigram ID unless the destination already exists, in which case its own values win.

The verifier checks evidence for every changed syllable. PP, DI and OW refer to one-based lines of `phrase-pinyin-data/{pinyin,di,overwrite}.txt`, HL to HanLP's `pinyin/pinyin.txt`, and TG to `pinyin-data/kTGHZ2013.txt`. TG confirms that the character supports the reading. Context and word boundaries were reviewed separately. A reference to an individual character cannot establish the reading of an entire phrase.

Run these commands in a POSIX shell at the repository root with Python 3.10+ and Go. Omit `--fetch` when the pinned inputs are already cached. Use fresh output directories and a checkout containing the baseline commit.

```sh
python3 tools/dicts/verify_coverage.py --sources dist/coverage-sources --fetch
base=41a561052a6215251d228223fbfe04672a083719
mkdir -p dist/before-clean
git show "$base:dicts/imecore_dict.bin" > dist/coverage-base.bin
for name in imecore_bigram.bin imecore_assoc.bin; do
  git show "$base:dicts/$name" > "dist/before-clean/$name"
done
python3 tools/dicts/extend_dict.py --base dist/coverage-base.bin \
  --additions dicts/coverage.tsv --out dist/before-clean/imecore_dict.bin
python3 tools/dicts/clean_dicts.py --base-dir dist/before-clean --out-dir dist/cleaned
for name in imecore_dict.bin imecore_bigram.bin imecore_assoc.bin; do
  cmp "dist/cleaned/$name" "dicts/$name" || exit 1
done
```

The incremental compiler applies the filter only to additions and checks every original word, reading, raw cost and bigram ID. Additions use raw cost `1667`. New words get bigram ID zero and new readings inherit the existing word's ID. A full rebuild adds the reviewed rows after calibration and preserves any matching entries already supplied by the upstream data. Pass `--coverage ""` to omit the additions.

The cleanup pass removes references to dropped words from the bigram and association tables. It also removes transitions that recreate reviewed spam and abuse across a token boundary. It retains scores and order for surviving edges and leaves retired bigram IDs unused. Explicitly typed syllables can still compose words dynamically. The original ranking models have not been retrained. Regenerate training features against the updated tables before fitting new weights.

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

Skip this section unless you are regenerating the committed binaries. All commands below use strictly permissive (**Apache-2.0 / MIT / BSD-2-Clause / Unicode-3.0**) upstream repositories; pinned commit SHAs are documented in [`THIRD_PARTY_NOTICES.md`](THIRD_PARTY_NOTICES.md).

```bash
# 1. Fetch permissive upstream repositories (zero GPL/LGPL/CC-BY)
mkdir -p /tmp/cleanroom-dicts
git clone --depth 1 -b 1.x https://github.com/hankcs/HanLP.git /tmp/cleanroom-dicts/HanLP
git clone --depth 1 https://github.com/fxsjy/jieba.git /tmp/cleanroom-dicts/jieba
git clone --depth 1 https://github.com/thunlp/THUOCL.git /tmp/cleanroom-dicts/THUOCL
git clone --depth 1 https://github.com/BYVoid/OpenCC.git /tmp/cleanroom-dicts/OpenCC
git clone --depth 1 https://github.com/mozillazg/pinyin-data.git /tmp/cleanroom-dicts/pinyin-data
git clone --depth 1 https://github.com/mozillazg/phrase-pinyin-data.git /tmp/cleanroom-dicts/phrase-pinyin-data
git clone --depth 1 https://github.com/yi-bai/ids.git /tmp/cleanroom-dicts/yi-bai-ids
git clone --depth 1 https://github.com/theajack/cnchar.git /tmp/cleanroom-dicts/cnchar
git clone --depth 1 https://github.com/yefeijiang/Chinese-characters-code-table.git /tmp/cleanroom-dicts/code-table
mkdir -p /tmp/cleanroom-dicts/aosp-pinyinime
curl -fsSL "https://android.googlesource.com/platform/packages/inputmethods/PinyinIME/+/refs/heads/main/jni/data/rawdict_utf16_65105_freq.txt?format=TEXT" \
  | base64 -d > /tmp/cleanroom-dicts/aosp-pinyinime/rawdict_utf16_65105_freq.txt
# Populate /tmp/cleanroom-dicts/apache-corpus/*.txt with Simplified Chinese sentences
# sampled from Apache-2.0 HuggingFace datasets:
#   - CASIA-LM/ChineseWebText2.0 (Apache-2.0)
#   - m-a-p/Matrix cc_zh (Apache-2.0)
#   - OpenAssistant/oasst1 & OpenAssistant/oasst2 zh messages (Apache-2.0)

# 2. Pass 1: Build raw IMCD v1 (--v1-only) so build_assoc.py can inspect unigram costs
python3 tools/dicts/build_dicts.py \
  --aosp /tmp/cleanroom-dicts/aosp-pinyinime/rawdict_utf16_65105_freq.txt \
  --hanlp /tmp/cleanroom-dicts/HanLP/data/dictionary \
  --jieba /tmp/cleanroom-dicts/jieba \
  --thuocl /tmp/cleanroom-dicts/THUOCL/data \
  --opencc /tmp/cleanroom-dicts/OpenCC/data/dictionary \
  --pinyin-data /tmp/cleanroom-dicts/pinyin-data \
  --phrase-pinyin-data /tmp/cleanroom-dicts/phrase-pinyin-data \
  --corpus /tmp/cleanroom-dicts/apache-corpus \
  --supplement dicts/supplement.dict.yaml \
  --ext-floor 280 \
  --coverage "" --v1-only \
  --out-dir /tmp/cleanroom-dicts/out-pass1

# 3. Mine imecore_assoc.bin (IMCA v2) & train imecore_assoc_rank.bin from scratch
python3 tools/dicts/build_assoc.py \
  --aosp /tmp/cleanroom-dicts/aosp-pinyinime/rawdict_utf16_65105_freq.txt \
  --hanlp /tmp/cleanroom-dicts/HanLP/data/dictionary \
  --jieba /tmp/cleanroom-dicts/jieba \
  --thuocl /tmp/cleanroom-dicts/THUOCL/data \
  --opencc /tmp/cleanroom-dicts/OpenCC/data/dictionary \
  --supplement dicts/supplement.dict.yaml \
  --dict /tmp/cleanroom-dicts/out-pass1/imecore_dict.bin \
  --corpus /tmp/cleanroom-dicts/apache-corpus \
  --out dicts/imecore_assoc.bin \
  --dump-train /tmp/cleanroom-dicts/assoc_train.bin

python3 tools/dicts/train_assoc.py \
  --data /tmp/cleanroom-dicts/assoc_train.bin \
  --out dicts/imecore_assoc_rank.bin

# 4. Pass 2: Blend sentence bigrams (--assoc-bigrams) into IMCB v2, compile IMCD v2 in-place via
#    cmd/dicts-compile (< 95 MB), and dump common training queries
python3 tools/dicts/build_dicts.py \
  --aosp /tmp/cleanroom-dicts/aosp-pinyinime/rawdict_utf16_65105_freq.txt \
  --hanlp /tmp/cleanroom-dicts/HanLP/data/dictionary \
  --jieba /tmp/cleanroom-dicts/jieba \
  --thuocl /tmp/cleanroom-dicts/THUOCL/data \
  --opencc /tmp/cleanroom-dicts/OpenCC/data/dictionary \
  --pinyin-data /tmp/cleanroom-dicts/pinyin-data \
  --phrase-pinyin-data /tmp/cleanroom-dicts/phrase-pinyin-data \
  --corpus /tmp/cleanroom-dicts/apache-corpus \
  --supplement dicts/supplement.dict.yaml \
  --ext-floor 280 \
  --assoc-bigrams dicts/imecore_assoc.bin \
  --out-dir dicts \
  --dump-queries /tmp/cleanroom-dicts/queries.tsv

# 5. Extract exact aligned 101-dim features from Go Engine (zero train/serve skew)
go run ./cmd/dicts-dump \
  -data-dir dicts \
  -queries /tmp/cleanroom-dicts/queries.tsv \
  -out /tmp/cleanroom-dicts/train.bin \
  -limit 18000

# 6. Train frequency-monotonic Wide&Deep MLP and export imecore_rerank.bin
python3 tools/dicts/train_rerank.py \
  --data /tmp/cleanroom-dicts/train.bin \
  --out dicts/imecore_rerank.bin \
  --epochs 24

# 7. Compile IMCR v1 radical decomposition, stroke-order & tone table (imecore_radical.bin)
python3 tools/dicts/build_radical.py \
  --dict dicts/imecore_dict.bin \
  --yibai-ids /tmp/cleanroom-dicts/yi-bai-ids \
  --code-table /tmp/cleanroom-dicts/code-table/全部汉字码表.TXT \
  --cnchar /tmp/cleanroom-dicts/cnchar \
  --pinyin-data /tmp/cleanroom-dicts/pinyin-data \
  --out dicts/imecore_radical.bin

# 8. Update & verify SHA256SUMS
(cd dicts && sha256sum imecore_assoc.bin imecore_assoc_rank.bin imecore_bigram.bin imecore_dict.bin imecore_radical.bin imecore_rerank.bin supplement.dict.yaml coverage.tsv > SHA256SUMS && sha256sum -c SHA256SUMS)
```

## License & Attribution

All compiled binaries in `dicts/` contain **zero GPL / LGPL / CC-BY / ShareAlike** data and are safe for embedding (including encrypted/packed distribution) in commercial closed-source applications and games. See [`dicts/THIRD_PARTY_NOTICES.md`](THIRD_PARTY_NOTICES.md) for pinned commit SHAs, file allowlists, and complete attribution text:

- **Lexical & N-gram base (`imecore_dict.bin`, `imecore_bigram.bin`)**:
  - [Google AOSP PinyinIME](https://android.googlesource.com/platform/packages/inputmethods/PinyinIME) (**Apache-2.0**)
  - [hankcs/HanLP (`1.x`)](https://github.com/hankcs/HanLP) (**Apache-2.0**)
  - [fxsjy/jieba](https://github.com/fxsjy/jieba) (**MIT**)
  - [thunlp/THUOCL](https://github.com/thunlp/THUOCL) (**MIT**)
  - [BYVoid/OpenCC](https://github.com/BYVoid/OpenCC) (**Apache-2.0**)
  - [mozillazg/pinyin-data](https://github.com/mozillazg/pinyin-data) (**MIT + Unicode-3.0**, strictly Unihan/MIT files only; excludes `cc_cedict.txt`, `zdic.txt`, and merged `pinyin.txt`)
  - [mozillazg/phrase-pinyin-data](https://github.com/mozillazg/phrase-pinyin-data) (**MIT**, strictly `overwrite.txt`, `di.txt`, `pinyin.txt`; excludes `cc_cedict.txt`, `large_pinyin.txt`, and `zdic_*`)
- **Modern sentence corpora (`imecore_dict.bin`, `imecore_bigram.bin`, `imecore_assoc.bin`)**:
  - [CASIA-LM/ChineseWebText2.0](https://huggingface.co/datasets/CASIA-LM/ChineseWebText2.0) (**Apache-2.0**)
  - [m-a-p/Matrix](https://huggingface.co/datasets/m-a-p/Matrix) (`cc_zh`, **Apache-2.0**)
  - [OpenAssistant/oasst1 & oasst2](https://huggingface.co/datasets/OpenAssistant/oasst2) (**Apache-2.0**)
- **Radical decompositions, stroke orders, and tone readings (`imecore_radical.bin`)**:
  - [yi-bai/ids](https://github.com/yi-bai/ids) (**MIT**)
  - [yefeijiang/Chinese-characters-code-table](https://github.com/yefeijiang/Chinese-characters-code-table) (**BSD-2-Clause**)
  - [theajack/cnchar](https://github.com/theajack/cnchar) (**MIT**)
  - [mozillazg/pinyin-data](https://github.com/mozillazg/pinyin-data) (**MIT + Unicode-3.0**, Unihan/MIT subset only)
- **Original Sora components (`MITNC-1.0`)**:
  - Supplement (`dicts/supplement.dict.yaml`), build/training scripts (`tools/dicts/`, `cmd/dicts-compile`), trained MLP weights (`imecore_rerank.bin`, `imecore_assoc_rank.bin`), and native zero-copy binary loaders (`core/nativedict.go`, `core/bigram.go`, `core/mlp.go`, `core/assocdict.go`, `core/radicaldict.go`).
