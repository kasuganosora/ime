# dicts — Open-Source Dictionary, Bigram & Rerank Model

`dicts/` is the open-source data pack for `imecore`, built from [iDvel/rime-ice](https://github.com/iDvel/rime-ice) (雾凇拼音, **GPL-3.0**) plus a hand-curated modern/colloquial supplement (`dicts/supplement.dict.yaml`) and a Wide&Deep `101 -> 168 -> 168 -> 1` reranker MLP. Missing word forms are filled from other open dictionaries: the full rime-ice `tencent` list, [rime-frost](https://github.com/gaboolic/rime-frost) (**GPL-3.0**), and [rime-wanxiang](https://github.com/amzxyz/rime-wanxiang) (**CC-BY-4.0**). Existing rime-ice frequencies stay primary; fill sources only add absent word forms.

The compiled binaries in this directory are committed to the repository. Clone the repo and load `dicts/` directly. Rebuilding is only needed when the dictionary or models change. Checksums are in `SHA256SUMS`.

## Contents

| File | Format | Description |
|------|--------|-------------|
| `supplement.dict.yaml` | Rime YAML | Hand-curated modern terms (AI/LLM/cloud/software) and colloquial pronunciation readings (`那 nei`, `哪 nei`, `谁 shei`, `这 zhei`, etc.) missing from upstream `rime-ice`. |
| `imecore_dict.bin` | `IMCD` v1 | Native binary dictionary merged from `rime-ice` (`8105`, `41448`, `base`, `ext`, `others`, full `tencent` phrases with auto-aligned pinyin) + `supplement.dict.yaml` + missing-word fills from rime-frost and rime-wanxiang + automatic `lve/nve -> lue/nue` aliases. Same-pinyin homophones keep a minimum `rawCost` gap so near-tied rime-ice weights cannot fall back to Unicode order. The builder also repairs rime-ice defects: anomalous numerals such as `十四`, under-weighted brands/phrases such as `抖音` / `京东` / `在哪里`, exact readings that lose to stronger fuzzy neighbors, `dei`/`de` aliases for `得`, and curated isolated-query homophone defaults. |
| `imecore_bigram.bin` | `IMCB` v1 | Native CSR binary bigram table (top 180K vocabulary IDs, up to 3.2M negative-PMI frequency-weighted transition edges mined from `rime-ice` phrases, with per-word successor reservation so common collocations survive the global cap, cost range `[-360, 380]`). |
| `imecore_rerank.bin` | `IMCM` v1 | Native Wide&Deep `101 -> 168 -> 168 -> 1` MLP reranker trained from scratch on `dicts` candidate features using pairwise logistic ranking loss (`RankNet` with hard-negative weighting and AdamW). |
| `imecore_assoc.bin` | `IMCA` v1 | Next-word association table mined from open Chinese sentence corpora (Leipzig news, Wikipedia, and simplified web sentences), with rime-ice phrases only as backoff for rare prefixes. |
| `imecore_assoc_rank.bin` | `IMAR` v1 | Tiny `16 -> 32 -> 16 -> 1` association ranker trained on open next-token labels, not on the table's own top-1 order. |

## Binary Format Specifications (Little-Endian)

### `IMCD` v1 (`imecore_dict.bin`)
- **Header (16 bytes)**: `magic="IMCD"`, `version=uint32(1)`, `sylCount=uint32`, `entryCount=uint32`
- **Syllable Table (`sylCount` items)**: `[len: uint8][ascii bytes]`
- **Entries (`entryCount` items)**: `[wordLen: uint8][utf8 bytes][nSyl: uint8][sylID: uint16 * nSyl][rawCost: uint16][bigramID: uint32]`

### `IMCB` v1 (`imecore_bigram.bin`)
- **Header (24 bytes)**: `magic="IMCB"`, `version=uint32(1)`, `maxWordID=uint32`, `entryCount=uint32`, `fallbackCost=int16`, `minCost=int16`, `reserved=uint32(0)`
- **CSR Offsets**: `(maxWordID + 2) * uint32`
- **Sorted Entries (`entryCount` items, 6 bytes each)**: `[curID: uint32][cost: int16]` sorted ascending by `curID` within each `prevID` bucket.

### `IMCM` v1 (`imecore_rerank.bin`)
- **Header (24 bytes)**: `magic="IMCM"`, `version=uint32(1)`, `inDim=uint32(101)`, `h1=uint32(168)`, `h2=uint32(168)`, `flags=uint32(1)` (`bit 0 = imcmFlagRichFeatures`: enables exact zero-skew Viterbi/bigram/path-structure/UserDict features)
- **Weights (raw IEEE-754 float32)**: `w0[h1*inDim]`, `b0[h1]`, `w1[h2*h1]`, `b1[h2]`, `w2[h2+inDim]` (183,212 bytes total).

## Usage

The binaries below are already built. A normal checkout does not need the rebuild steps.

- **CLI**:
  ```bash
  ./build/imecore-cli
  ./build/imecore-cli -bench
  ```
- **Go API**:
  ```go
  eng := imecore.NewEngine(imecore.DefaultConfig())
  n, err := eng.LoadDataDir("dicts")
  assoc := eng.Associate("今天") // post-commit next-word candidates from dicts only; completions such as 和谐 are filtered
  assoc = eng.AssociateWithContext("今天", "天气") // last-word association, with previous word as a light hint
  prev2, prev1 := eng.ContextWords("今天天气很好") // core segments host preceding text supplied by the outer wrapper
  ```
- **C ABI**:
  `ime_engine_load_data_dir(eng, "dicts", &count)` loads the dictionary, bigram, reranker, association table, and association ranker from the prebuilt directory.

## Rebuilding & Retraining From Scratch

Skip this section unless you are regenerating the committed binaries.

```bash
# 1. Clone upstream open dictionaries
git clone --depth 1 https://github.com/iDvel/rime-ice.git /tmp/rime-ice
git clone --depth 1 https://github.com/gaboolic/rime-frost.git /tmp/rime-frost
git clone --depth 1 -b wanxiang https://github.com/amzxyz/rime-wanxiang.git /tmp/rime-wanxiang

# 2. Build imecore_dict.bin, imecore_bigram.bin, and stratified training queries
python3 tools/dicts/build_dicts.py \
  --rime-ice /tmp/rime-ice/cn_dicts \
  --supplement dicts/supplement.dict.yaml \
  --frost /tmp/rime-frost \
  --wanxiang /tmp/rime-wanxiang \
  --out-dir dicts \
  --max-tencent 2000000 \
  --dump-queries /tmp/dicts_queries.tsv

# 3. Extract exact aligned 101-dim features from Go Engine (zero train/serve skew)
go run ./cmd/dicts-dump \
  -data-dir dicts \
  -queries /tmp/dicts_queries.tsv \
  -out /tmp/dicts_train.bin \
  -limit 15000

# 4. Train Wide&Deep MLP and export imecore_rerank.bin
python3 tools/dicts/train_rerank.py \
  --data /tmp/dicts_train.bin \
  --out dicts/imecore_rerank.bin \
  --epochs 24

# 5. Mine the association table from open sentences, with phrase backoff
# Leipzig corpora are CC-BY 4.0. Convert traditional lines with OpenCC when rebuilding.
#   pip3 install opencc-python-reimplemented
#   curl -LO https://downloads.wortschatz-leipzig.de/corpora/zho_news_2020_300K.tar.gz
#   curl -LO https://downloads.wortschatz-leipzig.de/corpora/zho_wikipedia_2018_300K.tar.gz
#   curl -LO https://downloads.wortschatz-leipzig.de/corpora/zho-cn_web_2015_300K.tar.gz
python3 tools/dicts/build_assoc.py \
  --rime-ice /tmp/rime-ice/cn_dicts \
  --supplement dicts/supplement.dict.yaml \
  --dict dicts/imecore_dict.bin \
  --corpus /tmp/assoc-corpus \
  --out dicts/imecore_assoc.bin \
  --dump-train /tmp/dicts_assoc_train.bin
python3 tools/dicts/train_assoc.py \
  --data /tmp/dicts_assoc_train.bin \
  --out dicts/imecore_assoc_rank.bin
```

## License & Attribution

- Upstream lexical corpus: [iDvel/rime-ice](https://github.com/iDvel/rime-ice) licensed under **GPL-3.0**.
- Missing-word fills: [rime-frost](https://github.com/gaboolic/rime-frost) (**GPL-3.0**) and [rime-wanxiang](https://github.com/amzxyz/rime-wanxiang) (**CC-BY-4.0**).
- Supplement (`dicts/supplement.dict.yaml`), build/training scripts (`tools/dicts/`), and native binary loaders (`core/nativedict.go`, `core/bigram.go`, `core/mlp.go`) belong to this repository.
- Association sentence counts: Leipzig Corpora Collection `zho_news_2020_300K`, `zho_wikipedia_2018_300K`, and `zho-cn_web_2015_300K` (**CC-BY 4.0**).
