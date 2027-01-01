# Third-Party Data & Dictionary Notices

All pre-compiled Chinese (`dicts/imecore_*.bin`) and Japanese (`dicts/ja/*`) dictionary binaries distributed with Sora IME are built exclusively from permissive, commercial- and closed-source-compatible upstream sources (**MIT**, **Apache-2.0**, **BSD-2-Clause**, and **Unicode-3.0**) plus Sora's own original supplements and training pipelines (**MITNC-1.0**).

- **Zero GPL / LGPL / AGPL** dependencies
- **Zero CC-BY / CC-BY-SA / ShareAlike** dependencies (no DRM/TPM restriction on encrypted or packed closed-source distribution, such as game `.pak` / VFS archives)

Commercial and closed-source products embedding `libimecore` and `dicts/` only need to retain the copyright and license notices below in their third-party license / About / Credits documentation.

---

## Chinese Dictionary & Model Data (`dicts/imecore_*.bin`)

The reviewed additions in [`coverage.tsv`](coverage.tsv) use the HanLP, jieba, THUOCL, OpenCC, pinyin-data and phrase-pinyin-data subsets listed below and Sora's own reading preferences. [`coverage_sources.json`](../tools/dicts/coverage_sources.json) lists each external input and its SHA-256 digest. The source column identifies the supporting headword, phrase, token pair or project preference.

| Component | Upstream Repository / Source | Pinned Commit / Revision | License | Scope Used |
|---|---|---|---|---|
| Google AOSP PinyinIME | `https://android.googlesource.com/platform/packages/inputmethods/PinyinIME` | `refs/heads/main` (`rawdict_utf16_65105_freq.txt` blob `28805ba68eb8df265c1d227fb99e841ff3302aef`) | **Apache-2.0** | Core 65,105-entry Chinese IME lexicon & frequencies (`jni/data/rawdict_utf16_65105_freq.txt`) |
| HanLP (`1.x` branch) | `https://github.com/hankcs/HanLP` | `924b1f2aef4a460247ef6faf38b46f97e90b0f01` | **Apache-2.0** | `data/dictionary/CoreNatureDictionary.txt`, `CoreNatureDictionary.ngram.txt`, `pinyin/pinyin.txt`, `custom/*.txt` |
| jieba | `https://github.com/fxsjy/jieba` | `67fa2e36e72f69d9134b8a1037b83fbb070b9775` | **MIT** | `jieba/dict.txt`, `extra_dict/dict.txt.big` |
| THUOCL | `https://github.com/thunlp/THUOCL` | `a30ce79d895d01ab5132a5c74c29703ff7efb4cc` | **MIT** | `data/THUOCL_*.txt` (11 domain lexicons) |
| OpenCC | `https://github.com/BYVoid/OpenCC` | `b53112dee0e07230b1b8d1bc43d3ed6ce0aa7962` | **Apache-2.0** | `data/dictionary/STPhrases.txt`, `TSCharacters.txt` |
| pinyin-data (Unihan/MIT subset only) | `https://github.com/mozillazg/pinyin-data` | `5294a278fbb187bd8fe966b7e83151e0416f22b3` | **MIT** & **Unicode-3.0** | Strictly `kMandarin_8105.txt`, `kTGHZ2013.txt`, `kMandarin.txt`, `kMandarin_overwrite.txt`, `kHanyuPinlu.txt`, `kXHC1983.txt`, `kHanyuPinyin.txt`, `overwrite.txt` (explicitly excludes `cc_cedict.txt`, `zdic.txt`, and merged `pinyin.txt`) |
| phrase-pinyin-data (MIT subset only) | `https://github.com/mozillazg/phrase-pinyin-data` | `99b9fa87503f6598c94dd7c083c170b71675410b` | **MIT** | Strictly `overwrite.txt`, `di.txt`, `pinyin.txt` (explicitly excludes `cc_cedict.txt`, `large_pinyin.txt`, `zdic_cibs.txt`, `zdic_cybs.txt`) |
| ChineseWebText 2.0 | `https://huggingface.co/datasets/CASIA-LM/ChineseWebText2.0` | `9b647306646e5ddd85cc239870fc39bfb60e9531` | **Apache-2.0** | Sampled non-toxic Simplified Chinese sentences for unigram calibration, collocations & association mining |
| MAP-Neo Matrix (`cc_zh`) | `https://huggingface.co/datasets/m-a-p/Matrix` | `c13c43bc3232816543751a61a46e9a23503361bd` | **Apache-2.0** | Sampled Simplified Chinese web sentences for unigram calibration, collocations & association mining |
| OpenAssistant `oasst1` & `oasst2` | `https://huggingface.co/datasets/OpenAssistant/oasst1` & `OpenAssistant/oasst2` | `fdf72ae0827c1cda404aff25b6603abec9e3399b`, `179dd21fc55192153d94adb0e0ce8f69e222bf75` | **Apache-2.0** | Chinese conversational dialogue messages for conversational phrasing & association mining |
| yi-bai/ids | `https://github.com/yi-bai/ids` | `d785f0fd93ceef834df7ad3652beffcb77e9a125` | **MIT** | `ids_lv1.txt`, `ids_lv0.txt` (Hanzi IDS radical decompositions for `v`-mode) |
| Chinese-characters-code-table | `https://github.com/yefeijiang/Chinese-characters-code-table` | `8db2c1ce88b067fccf71e1aff4c0c8d35229f17f` | **BSD-2-Clause** | `全部汉字码表.TXT` (20,899 CJK GB13000.1 stroke-order sequences for `v`-mode) |
| cnchar | `https://github.com/theajack/cnchar` | `b8397db3e08e88ebbf8acf92b5cbab1a7e4c1550` | **MIT** | `src/cnchar/plugin/order/dict/stroke-order-jian.json` & `stroke-table.json` (simplified stroke-order cross-check) |
| Sora Supplement & Trained Models | `dicts/supplement.dict.yaml`, `tools/dicts/` | Repository HEAD | **MITNC-1.0** | Original hand-curated supplement, build/calibration pipelines, and freshly trained `imecore_rerank.bin` / `imecore_assoc_rank.bin` MLP weights |

---

## Japanese Dictionary Pack (`sora-ime-ja` / `dicts/ja/`)

| Component | Upstream Repository / Source | License | Scope Used |
|---|---|---|---|
| azooKey_dictionary_storage | `https://github.com/azooKey/azooKey_dictionary_storage` | **Apache-2.0** | Public Japanese kana-kanji lexicon & connection matrix (see `packaging/ja/NOTICE` and `packaging/ja/copyright`) |
| Sora Japanese Supplement | `dicts/ja_supplement.tsv` | **MITNC-1.0** | Original Sora Japanese supplement entries |

---

## Upstream Copyright & License Notices

### Apache License 2.0 Components
- **Google AOSP PinyinIME**: Copyright (c) 2009, The Android Open Source Project. Licensed under the Apache License, Version 2.0.
- **HanLP**: Copyright (c) HanLP Contributors (`https://github.com/hankcs/HanLP`). Licensed under the Apache License, Version 2.0.
- **OpenCC**: Copyright (c) Carbo Kuo (`BYVoid`) and Contributors (`https://github.com/BYVoid/OpenCC`). Licensed under the Apache License, Version 2.0.
- **CASIA-LM/ChineseWebText2.0**, **m-a-p/Matrix**, **OpenAssistant/oasst1 & oasst2**, and **azooKey_dictionary_storage**: Licensed under the Apache License, Version 2.0 (`https://www.apache.org/licenses/LICENSE-2.0`).

### MIT License Components
- **jieba**: Copyright (c) 2013 Sun Junyi.
- **THUOCL**: Copyright (c) 2018 THUNLP (Tsinghua University Natural Language Processing Lab).
- **pinyin-data**: Copyright (c) 2016 mozillazg.
- **phrase-pinyin-data**: Copyright (c) 2017 mozillazg.
- **yi-bai/ids**: Copyright (c) 2021 Yi Bai.
- **cnchar**: Copyright (c) 2017 - present theajack.

Permission is hereby granted, free of charge, to any person obtaining a copy of these software and associated documentation files, to deal in them without restriction, including without limitation the rights to use, copy, modify, merge, publish, distribute, sublicense, and/or sell copies, subject to including the above copyright notices and this permission notice in all copies or substantial portions. THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND.

### BSD 2-Clause License Component
- **Chinese-characters-code-table**: Copyright (c) 2021, FeiJiang Ye. All rights reserved.

Redistribution and use in source and binary forms, with or without modification, are permitted provided that redistributions of source code or binary form retain the above copyright notice, this list of conditions, and the disclaimer of warranty ("AS IS", without express or implied warranties).

### Unicode License v3 Component
- **Unicode Character Database (Unihan)**: Copyright (c) 1991-2026 Unicode, Inc. Distributed under the Unicode License v3 (`https://www.unicode.org/license.txt`).
