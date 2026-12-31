# Sora 日语 M1：冻结质量集与 A/B 基线报告

日期：2026-12-31。此记录覆盖计划 §11.4 的冻结样本、分组指标和初始发布门。它证明
数据集与评测器可复现，不等于日语输入质量已经达到生产发布标准。

## 冻结数据集

- 文件：[`tools/jaquality/testdata/quality-gate-v1.json`](../tools/jaquality/testdata/quality-gate-v1.json)
- Schema：`sora-ja-quality-v1`
- 冻结日期：`2026-12-31`
- SHA-256：`e70418186f505307aaf2df8842d4394c81c539c36be4496a94a1fa6cabe83107`
- 总条数：**364**；唯一读音：**364**

| 分组 | dev | holdout | 合计 | 说明 |
|---|---:|---:|---:|---|
| `core-word` | 100 | 100 | 200 | 无歧义核心词，发布门对象 |
| `common-sentence` | 50 | 50 | 100 | 常用整句，全部带假名边界标注 |
| `multi-answer` | 8 | 6 | 14 | 同一读音的多个标准表记 |
| `inflection` | 5 | 5 | 10 | 活用形 |
| `loanword` | 5 | 5 | 10 | 片假名外来语 |
| `name` | 5 | 5 | 10 | 人名、地名（读音可能有多个表记） |
| `mixed-unknown` | 5 | 5 | 10 | 已知词与未知专名/新词混合 |
| `symbol` | 5 | 5 | 10 | 符号读音转符号 |

冻结条件（加载时强制校验）：

- 全部 364 个读音全局唯一；同一读音不能跨 dev/holdout。
- 整句带 `template` ID，同一模板不能跨 dev/holdout。
- 计划 §11.3 的 19 条开发探针不计入本集。
- 参考表记由项目人工编写为通用日语标准书写，不使用私有词典数据；评测包输出不作为
  参考表记的来源。
- v1 定稿前做了一次参考集审查：本质歧义读音（`まち`、`しめる`、`くらい`、`おもい`）
  从核心词移入多解组，核心词补入同数量无歧义词；并为 `三時/3時`、`一円/1円`、
  `朝ご飯/朝ごはん`、`おいしい/美味しい`、`きれい/綺麗` 等标准书写变体增加接受表记。
  发布阈值未改。
- `boundaries` 是从读音起点累计的假名 rune 偏移，不含末尾；仅作边界 F1 参考，刻意
  不采用 A 词典的分词，避免把被测分词当作答案。

## 评测口径

评测器在 [`tools/jaquality`](../tools/jaquality) 中实现，CLI 为
[`cmd/sora-ja-quality`](../cmd/sora-ja-quality/main.go)。每个读音同时采集两套输出：

1. **decoder**：`ja.Converter.Convert` 的候选；用于发布门。
2. **visible**：`Runtime.VisibleCandidates` 注入整读音平假名/片假名保底后的可见列表；
   单独报告，不替代 decoder 门。该诊断接口不改变会话状态。

指标定义：

- 前 K 项任一表记命中 `accept` 集合记 1；top-1 与 top-5 分别统计。
- 常用整句的“完全匹配率”等于 decoder top-1 命中接受表记的比例。
- 边界 F1 在全部有标注样本上做 micro 统计，比较 top-1 分词产生的累计假名边界与
  `boundaries`。
- 发布门（holdout / decoder）沿用初始值，不因结果调整：
  - 核心词 top-1 ≥ 90%
  - 核心词 top-5 ≥ 95%
  - 常用整句完全匹配 ≥ 70%
- 回放顺序固定为数据集顺序；候选同分规则由 `ja.Converter` 固定；报告不含时间戳，
  便于字节级复现。

有效参数来自包 manifest；本次均为未校准初值：
`base_edge=0`、`rune=0`、`unlisted_fixed=15000`、`unlisted_per_rune=500`、
`conn_unlisted=5000`、`max_seg=24`、`max_fallback=32`、`max_candidates=32`。
A 的 `use_eos=false`，B 的 `use_eos=true`、`eos_lid=0`。两份 manifest 的
`calibrated` 都为 false。

## A（azooKey）基线

包：`sora-ja-open-azookey-4d418525b090`；manifest SHA-256：
`83beebdad7c019cd84c83558a265641f6f11956b0bb70cafb7f7e43bfaecb77f`。
可见列表的 top-1/top-5 与 decoder 在本次数据上相同，下表的 top-1/top-5 为 decoder；
整句边界为 micro F1。

| 分组 | split | 条数 | top-1 | top-5 | 边界 F1 |
|---|---|---:|---:|---:|---:|
| `core-word` | dev | 100 | 96.0% | 100.0% | – |
| `core-word` | holdout | 100 | **98.0%** | **100.0%** | – |
| `common-sentence` | dev | 50 | 94.0% | 100.0% | 0.619 |
| `common-sentence` | holdout | 50 | **92.0%** | **100.0%** | 0.642 |
| `multi-answer` | dev | 8 | 87.5% | 100.0% | – |
| `multi-answer` | holdout | 6 | 50.0% | 100.0% | – |
| `inflection` | dev | 5 | 80.0% | 100.0% | – |
| `inflection` | holdout | 5 | 100.0% | 100.0% | – |
| `loanword` | dev | 5 | 100.0% | 100.0% | – |
| `loanword` | holdout | 5 | 100.0% | 100.0% | – |
| `name` | dev | 5 | 80.0% | 100.0% | – |
| `name` | holdout | 5 | 100.0% | 100.0% | – |
| `mixed-unknown` | dev | 5 | 60.0% | 100.0% | – |
| `mixed-unknown` | holdout | 5 | 100.0% | 100.0% | – |
| `symbol` | dev | 5 | 20.0% | 80.0% | – |
| `symbol` | holdout | 5 | 0.0% | 100.0% | – |

**A 的初始发布门：PASS**

| 门 | 结果 | 门槛 |
|---|---|---|
| 核心词 top-1 | 98/100 = 98.0% | ≥ 90% |
| 核心词 top-5 | 100/100 = 100.0% | ≥ 95% |
| 常用整句完全匹配 | 46/50 = 92.0% | ≥ 70% |

仍未干净的 holdout 用例：

- 核心词 top-1：`わたる → 弥`（参考 `渡る`）、`とおる → 享`（参考 `通る`）；两者都在 top-5。
- 整句 top-1：
  - `くうこうにつきました → 空港につきました`（参考 `空港に着きました`）
  - `たいおんをはかります → 体温を図ります`（参考 `体温を測ります`）
  - `まどをしめてください → 窓を占めてください`（参考 `窓を閉めてください`）
  - `これをよんでください → これを呼んでください`（参考 `これを読んでください`）
  四例的正确表记都在 top-5。
- 边界：100 条整句的 micro 统计为 TP=155、FP=53、FN=128，F1=0.631；A 的词典分词
  与参考边界差异很大。这是尚未校准的分词差距，不因整句完全匹配率达标而消失。
- 附加组：符号组 top-1 仅 1/10（top-5 9/10），混合未知词与多解组仍明显弱于核心词；
  这些组不进入当前门，但不能据此宣布可直接发布。

## B（NAIST-jdic 整数对照）同口径结果

包：`sora-ja-open-naist-0.6.3b`；manifest SHA-256：
`11ad5b0e3b395b91a35e7a19654290a582da1b0bca31e78049fa9ef2a9c68fa2`。

| 分组 | 条数 | B top-1 | B top-5 | A top-1 | A top-5 |
|---|---:|---:|---:|---:|---:|
| `core-word` | 200 | 48.0% | 93.0% | 97.0% | 100.0% |
| `common-sentence`（完全匹配） | 100 | 28.0% | 62.0% | 93.0% | 100.0% |
| `multi-answer` | 14 | 14.3% | 100.0% | 71.4% | 100.0% |
| `inflection` | 10 | 60.0% | 100.0% | 90.0% | 100.0% |
| `loanword` | 10 | 100.0% | 100.0% | 100.0% | 100.0% |
| `name` | 10 | 20.0% | 100.0% | 90.0% | 100.0% |
| `mixed-unknown` | 10 | 30.0% | 50.0% | 80.0% | 100.0% |
| `symbol` | 10 | 30.0% | 30.0% | 10.0% | 90.0% |

**B 的初始发布门：FAIL**（核心词 top-1 49/100、top-5 94/100、整句完全匹配 14/50）。
B 的整句边界 F1 为 0.826，高于 A，但其表记排序明显不达标；这再次说明边界与首选
质量必须分开看。B 仍是未校准的格式/方向对照，不作生产兜底。

## 复现命令

```text
go test ./tools/jaquality
go run ./cmd/sora-ja-quality -data <pack-dir>
go run ./cmd/sora-ja-quality -data <pack-dir> -json
go run ./cmd/sora-ja-quality -data <pack-dir> -gate

SORA_JA_QUALITY_PACK_DIR=<pack-dir> go test ./tools/jaquality -run TestQualityGateProbe -count=1 -v
SORA_JA_QUALITY_PACK_DIR=<pack-dir> SORA_JA_QUALITY_ENFORCE=1 \
  go test ./tools/jaquality -run TestQualityGateProbe -count=1
```

`-json` 报告包含数据集哈希、包 manifest 哈希、有效参数、逐组统计和全部失败明细；
`-gate` 在 holdout 门未通过时以非零状态退出。`-params` 可传入局部覆盖 JSON 做校准
实验，例如：

```text
go run ./cmd/sora-ja-quality -data <pack-dir> -json \
  -params '{"unlisted_fixed":12000,"unlisted_per_rune":400,"conn_unlisted_cost":5000}'
```

覆盖只作用于当次评测；报告同时列出 manifest 参数与有效参数，不改写包。

## 尚未完成

- 未知词、边界、未知连接与 EOS 参数尚未做 dev-only 校准并写回包 manifest；当前
  `calibrated=false`。核心词门通过不代表这些参数已冻结。
- 符号组、混合未知词、多解组和边界 F1 未达可发布水平；长句、专名、兜底分组仍需逐项
  审查失败原因。
- 数据集由项目人工编写，规模为计划最低要求（200 核心词 + 100 整句）加 64 条附加组；
  还不是独立母语者双人复核的黄金集。
- 资源/性能基线与发布流水线中的强制质量门尚未接入；当前只在 CLI 的 `-gate` 和
  可选测试环境变量下阻断。
