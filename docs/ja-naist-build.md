# Sora 日语 M1：NAIST-jdic 整数对照编译验证记录

日期：2026-12-31。本记录覆盖计划 §11.3 方案 B 的整数对照构建与解码核对；不是默认发布词源，也不代表输入法质量已经达标。

## 输入与许可

- 上游：NAIST-jdic 0.6.3.b-20111013（原始 tar.gz 取自 Debian 源码归档）
- 归档 URL：`https://deb.debian.org/debian/pool/main/m/mecab-naist-jdic/mecab-naist-jdic_0.6.3.b-20111013.orig.tar.gz`
- 归档大小：14,974,238 B
- 归档 SHA-256：`cb37700dc9a77b953f2bf3b15b49cfecd67848530a2cf8abcb09b594ca5628cc`（与计划一致）
- `COPYING`：BSD-3-Clause，版权 `Copyright (c) 2009, Nara Institute of Science and Technology, Japan.`
- 包内随附 `LICENSE.naist.txt`，SHA-256：`44702a15d9c0da7e3d1a5c1ad78e2e9ca7abc798587ce41b9df3516937d2d0f9`

公开构建不读取私有文件。

## 编译命令

```text
go run ./cmd/ja-dict-compile -source naist \
  -input <extracted-mecab-naist-jdic-root> \
  -out <pack-directory>
```

编译器使用 `golang.org/x/text/encoding/japanese` 严格解码 EUC-JP，按 15 列 CSV 读取
`naist-jdic.csv`，并读取 `left-id.def`、`right-id.def`、`matrix.def`。该固定 CSV 的 XML
注释列含有未转义双引号，因此 `encoding/csv` 使用 `LazyQuotes=true` 兼容；字段数、
编码、字节范围和所用列仍严格校验。

## 本次产物（二次独立构建字节一致）

| 文件 | 字节数 | SHA-256 |
|---|---:|---|
| `system.jadict` | 6,767,797 | `5e94a3eb60815ad801afbc8ea6ab779454c8a8f7c7174d77063663da4336daa5` |
| `conn.bin` | 2,831,759 | `902f8df507e50dad3bce3b220e2512cbf0dd39c75e7f68d89dd82ecf64a1ff47` |
| `manifest.json` | 3,047 | `11ad5b0e3b395b91a35e7a19654290a582da1b0bca31e78049fa9ef2a9c68fa2` |
| `LICENSE.naist.txt` | 1,542 | `44702a15d9c0da7e3d1a5c1ad78e2e9ca7abc798587ce41b9df3516937d2d0f9` |

## 编译统计

| 项目 | 数值 |
|---|---:|
| CSV 原始行 | 485,863 |
| 输出词条 | 485,862 |
| 唯一规范化读音 | 204,944 |
| 唯一表记 | 395,486 |
| 跳过（读音/表记/成本/连接类） | 1 / 0 / 0 / 0 |
| 空白读音规范化后为空 | 1 |
| 词成本原始范围 | -4381 .. 12437（20 条负值） |
| 矩阵 | 1396 × 1396，共 1,948,816 个条目，无缺失 |
| 矩阵原始成本范围 | -8456 .. 2959（928,179 个负值） |
| POS 字符串数 | 1396，left-id.def 与 right-id.def 内容一致 |

存储层变换：`w_enc = w + 4381`、`c_enc = c + 8456`，加载时由 manifest 记录并逆变换；
`ConnScale=1`。读取方必须先判 INVALID=30000，再做偏移与缩放。矩阵第一列是前词
`rid`，第二列是当前词 `lid`。EOS 显式收到 left class 0。

## 解码对照

- 逆变换样本：`C[0,0]=-126`、`C[0,2]=-1052`、`C[2,0]=-396`，全部命中。
- 计划 §11.3 的 19 条 B 首选表记全部命中，包括：
  - `にほんご → 日本語`
  - `とうきょうと → トウ恭＆`
  - `がっこう / のみもの / きっぷ → 学校 / 飲みもの / キップ`
  - `わたし / ほん → 私 / ホン`
  - `こんにちわ / こんにちは / こんばんわ → コンニチワ / こんにちは / こんばんわ`
  - `きょうはいいてんきです → 今日は良い転記です`
  - 其余整句见 `core/ja/naist_probe_test.go`。

B 包保留原始整数模型，仅作格式、方向和整数路径对照；以上结果也显示该原始模型
存在明显的 IME 排序问题，不能作为生产默认排序。未知词、边界惩罚、EOS 策略和
成本均未做质量校准。

## 验证命令

```text
go test ./cmd/ja-dict-compile
SORA_NAIST_PACK_DIR=<pack-dir> go test ./core/ja -run TestNAISTPackProbe -count=1
```

可选探针读取真实包，核对 manifest 文件哈希、矩阵逆变换样本和 19 条首选表。

## 当前缺口

- 冻结质量集与 B 的同口径基线已完成：B 的 holdout 门未通过（核心词 top-1 49%、
  整句完全匹配 28%），见 [ja-quality-gate.md](ja-quality-gate.md)。参数校准未完成。
- Mozc OSS 后备、`suggest` 预测与正式发布验收未完成；Fcitx5 与 IBus 日语入口、
  可选数据包与打包脚本均已接入，见 [ja-linux-fcitx5.md](ja-linux-fcitx5.md)、
  [ja-linux-ibus.md](ja-linux-ibus.md) 与
  [ja-linux-packaging.md](ja-linux-packaging.md)。
