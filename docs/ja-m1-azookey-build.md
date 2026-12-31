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

编译器读取 `Dictionary/louds/*.loudstxt3` 与 `Dictionary/cb/*.binary`，输出：

- `system.jadict`：JDCT v1，56.6 万条显式表记词条
- `conn.bin`：IMCN v1，1319×1319 连接矩阵（行=前词 rid，列=后词 lid）
- `manifest.json`：源版本、编码版本、成本契约、解码参数、来源、逐文件大小与 SHA-256
- `LICENSE.azookey.txt`：上游许可证副本

## 本次产物（二次独立构建字节一致）

| 文件 | 字节数 | SHA-256 |
|---|---:|---|
| `system.jadict` | 8,366,957 | `40ad195882fc2d8fd2bb07b4ba273c45aea57da34349561e8f35ccec9d7b954a` |
| `conn.bin` | 1,980,117 | `bd4fa7f7fa5da3d245a0a05ca0d16594a0e414317519d7706248a9f6eb79cd30` |
| `manifest.json` | 3,195 | `63e66e9c900752416d71f30ae2a2aa3b4e80db4dc3433c6281c6786fbec8fa68` |
| `LICENSE.azookey.txt` | 11,342 | `ab6edbdffd2a465a9641f953d7e7a0968a5df6bafcad6792f3f8457cdbe2f395` |

产物未提交到源码仓库；正式的数据包发布与 Notice 清单仍需按计划 M4 处理。

## 编译统计

| 项目 | 数值 |
|---|---:|
| `.loudstxt3` 分片 | 422 |
| 分组（含空组） | 864,256 |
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

量化为 `q = roundToEven(-500 × float32 score)`，词成本与连接分数都用同一尺度；结果保留 15 位词成本/30000 禁转编码域。解码器固定边缘惩罚与未知词参数是 M1 初始值，**尚未按计划 §11.4 校准**。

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
go test -race ./core/ja ./core/japanese ./core/jadict ./core/conn ./tools/lexicon
```

全部通过。另提供可选真实数据探针（设置 `SORA_JA_PACK_DIR` 才运行）：

```text
go test ./core/ja -run TestAzooKeyPackProbe -count=1
go test ./core/japanese -run TestRealPackSessionProbe -count=1
```

## 当前缺口

- 尚未解析 `.louds` / `.loudschars2` 做 trie 可达性与分片对应验证；当前编译按 `.loudstxt3` 的非空组枚举，并核对分片/计数。
- 尚未完成计划的 200 条核心词 + 100 条常用整句冻结质量测试，也尚未校准未知词、边界与 EOS 参数；19 条只是开发探针。
- NAIST-jdic 的整数对照编译已实现，见 [ja-naist-build.md](ja-naist-build.md)；Mozc OSS 后备以及 `suggest` 仍未实现。
- 日语 C ABI 与旧接口分派已接入，见 [ja-c-abi.md](ja-c-abi.md)；Fcitx5/IBus 日语入口与发布打包依赖尚未接入。
- 该包尚未做发布级 Notice、性能/内存报告和安装升级/回滚验证。
