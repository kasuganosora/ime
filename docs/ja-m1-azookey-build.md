# Sora 日语 M1：azooKey 公开词源编译验证记录

日期：2026-12-31。此记录覆盖 **azooKey 方案 A** 的可复现离线编译与解码对照，不代表已完成全部 M0–M4 或发布质量门。

## 输入与许可

- 上游：`azooKey/azooKey_dictionary_storage`
- 固定提交：`4d418525b090cf49c219819d05a7e3cc2a4346eb`
- 本次使用的 tar.gz：`https://codeload.github.com/azooKey/azooKey_dictionary_storage/tar.gz/4d418525b090cf49c219819d05a7e3cc2a4346eb`
- tar.gz SHA-256：`9a4f66c3f4b6a80d59471eb7890209faf49a6c856e7a72c1a6f9b862266aa026`（与计划探针一致）
- 仓库根 `LICENSE`：Apache License 2.0，`Copyright 2024 Miwa / ensan`
- 编译产物随附 `LICENSE.azookey.txt`，SHA-256：`ab6edbdffd2a465a9641f953d7e7a0968a5df6bafcad6792f3f8457cdbe2f395`

公开构建不读取任何 `ime-core-private` 文件。计划提到的上游组成与第三方声明仍需在正式发布前逐项复核。

## 编译命令

```text
go run ./cmd/ja-dict-compile -source azookey \
  -input <extracted-azooKey-repository-root> \
  -out <pack-directory>
```

编译器读取 `Dictionary/louds/*.loudstxt3`、同目录的 `.louds` / `.loudschars2` /
`charID.chid` 以及 `Dictionary/cb/*.binary`，输出：

- `system.jadict`：JDCT v1，56.6 万条显式表记词条
- `conn.bin`：IMCN v1，1319×1319 连接矩阵（行=前词 rid，列=后词 lid）
- `manifest.json`：源版本、编码版本、成本契约、解码参数、来源、逐文件大小与 SHA-256
- `LICENSE.azookey.txt`：上游许可证副本

## 本次产物（二次独立构建字节一致）

| 文件 | 字节数 | SHA-256 |
|---|---:|---|
| `system.jadict` | 8,366,957 | `40ad195882fc2d8fd2bb07b4ba273c45aea57da34349561e8f35ccec9d7b954a` |
| `conn.bin` | 1,980,117 | `bd4fa7f7fa5da3d245a0a05ca0d16594a0e414317519d7706248a9f6eb79cd30` |
| `manifest.json` | 3,526 | `d00276399b4de49613cfca8d32639ee438fe9b732734fce9d057f8d729d1837c` |
| `LICENSE.azookey.txt` | 11,342 | `ab6edbdffd2a465a9641f953d7e7a0968a5df6bafcad6792f3f8457cdbe2f395` |

产物未提交到源码仓库；数据包由 `scripts/build-ja-pack.sh` 从固定源重建，
NOTICE/许可证与 Debian/RPM 打包见 [ja-linux-packaging.md](ja-linux-packaging.md)；
正式发布仍需完成权利确认与真实包验收。

## 编译统计

| 项目 | 数值 |
|---|---:|
| `.loudstxt3` 分片 | 422 |
| `charID.chid` 字符表 | 227 |
| `.louds` trie 分片 | 160 |
| LOUDS trie 节点 | 601,556 |
| 分组（含空组） | 864,256 |
| 分片槽位总数（每片固定 2048） | 864,256 |
| 空槽 | 566,501 |
| 非空分组 | 297,755 |
| 原始词记录 | 566,214 |
| 空表记字段（按 ruby 回填） | 47,999 |
| 输出词条 | 566,214 |
| 唯一读音 | 297,755 |
| 唯一表记 | 471,843 |
| 无效读音/表记/分值/连接类跳过 | 0 / 0 / 0 / 0 |
| 矩阵行×列 | 1319 × 1319 |
| 矩阵原始 `(key, score)` 记录（含行默认） | 147,122 |
| 矩阵中量化后 INVALID 格 | 0 |
| 词成本量化范围 | 782 .. 24375 |
| 连接成本量化范围 | 0 .. 14971 |

量化为 `q = roundToEven(-500 × float32 score)`，词成本与连接分数都用同一尺度；结果保留 15 位词成本/30000 禁转编码域。A 已完成首轮 dev-only 解码参数校准：`unlisted_fixed=16000`，其余参数保持初值，manifest 写入 `calibrated=true`；完整扫描与 holdout 验证见 [ja-quality-gate.md](ja-quality-gate.md)。

`manifest.json` 新增 `trie_*` 构建统计（字符表大小、trie 分片、loudstxt3 分片、
节点数、槽位数、非空组、记录数、空槽数）。词典与矩阵二进制哈希与加入 trie 校验前
完全一致，只有 manifest 因新增统计而改变。

## LOUDS trie 校验

编译器在枚举词条后执行全量 trie/分片一致性校验，公开 A 构建无法绕过：

- 读取 `charID.chid` 的有序 UTF-8 字符表（当前 227 个字符，首项为 NUL）；
- 每个 `.louds` 必须与同名 `.loudschars2` 配对；位流按 64 位小端字存储、
  字内 MSB-first，节点数 `M = len(loudschars2)-1`，逻辑位数 `2M+1`，末尾以 1
  补齐；校验根哨兵 `[0,0]`、节点字符 ID 范围、`1`/`0` 计数、每个节点的子范围与
  子字符唯一性；
- 每个标识符的 `.loudstxt3` 分片必须从 0 连续，每片固定 2048 槽；校验偏移表
  单调且有界、组长度与记录数一致、文本 UTF-8；
- 每个非空组的 ruby 每个字符都必须在字符表内，且能在对应 LOUDS trie 中检索到；
  命中节点必须等于 `(shard << 11) | slot`；ruby 首字符的 UTF-16 转义标识符
  （如 `[3042]`、非 BMP 为 `[D83D_DE00]`）必须与文件名前缀一致；
- 将 trie 统计与 `.loudstxt3` 解析统计交叉核对：分片数、槽位数/分组数、非空组数
  和原始记录数必须完全相等，否则拒绝编译。

合成夹具测试覆盖正确 trie、错槽、坏 padding、缺失 `.loudschars2`、坏偏移、
不可达/未映射 ruby、分片标识符不匹配、重复/越界字符 ID，以及真实编译入口对损坏
trie 的拒绝。

## 解码对照

在未启用未知路径、额外惩罚和 EOS 的探针配置下，使用真实 `system.jadict` + `conn.bin`：

- 计划 §11.3 的 19 条读音首选表记全部命中；
- 量化后总价：`にほんご=5438`、`とうきょうと=5716`、`がっこう=4637`；
- 表记正确但需检查边界的一例：
  `きょうはいいてんきです → 今日はいい天気です`，路径为 `今日 / はいい / 天気です`。

真实包经 `core/japanese.LoadRuntime` 装载后，逐键会话验证：

- `nihongo`：预编辑 `にほんご`，首选「日本語」，候选保留 `にほんご` 与 `ニホンゴ`；
- `Space` → `Enter` 提交「日本語」；直接 `Enter` 提交「にほんご」；
- `hon` 预编辑 `ほn`，`Space` 后按 `Esc` 撤销转换，再接 `a` 为 `ほな`。

## 已运行检查

```text
go vet ./...
go test ./...
go test ./cmd/ja-dict-compile -count=1
go test ./tools/jaquality -count=1
go test -race ./core/ja ./core/japanese ./core/jadict ./core/conn ./tools/lexicon
SORA_JA_QUALITY_PACK_DIR=<pack-dir> go test ./tools/jaquality -run TestQualityGateProbe -count=1
```

全部通过。另提供可选真实数据探针（设置 `SORA_JA_PACK_DIR` 才运行）：

```text
go test ./core/ja -run TestAzooKeyPackProbe -count=1
go test ./core/japanese -run TestRealPackSessionProbe -count=1
```

## 当前缺口

- 计划的 200 条核心词 + 100 条常用整句冻结质量集已建立，A 的初始 holdout 门通过，
  并完成首轮 dev-only 校准（`unlisted_fixed=16000`，其余参数未改）；见
  [ja-quality-gate.md](ja-quality-gate.md)。校准只用 183 条 dev 样本，边界 F1 与
  符号/多解等附加组仍弱，尚不能视为生产质量认证。
- NAIST-jdic 的整数对照编译已实现，见 [ja-naist-build.md](ja-naist-build.md)；Mozc OSS 后备以及 `suggest` 仍未实现。
- 日语 C ABI 与旧接口分派已接入，见 [ja-c-abi.md](ja-c-abi.md)；Fcitx5 与 IBus
  日语入口均已实现并通过真实 D-Bus 测试，见 [ja-linux-fcitx5.md](ja-linux-fcitx5.md)、
  [ja-linux-ibus.md](ja-linux-ibus.md)。可选数据包、NOTICE/许可证声明与
  Debian/RPM 打包脚本已接入，见 [ja-linux-packaging.md](ja-linux-packaging.md)。
- 该包尚未完成上游组成权利的最终确认、真实安装包桌面验收、性能/内存报告和
  升级/回滚验证。
