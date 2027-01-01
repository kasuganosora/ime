# Go 引擎的可选联想排序

`Engine.LoadDataDir` 会尝试加载 `imecore_assoc_rank.bin`。默认模式 `AssocRankOff` 保留规则排序。Go 调用方可以先用 `AssocRankShadow` 验证打分，确认模型和输入版本后再显式启用 `AssocRankEnabled`。这些开关只影响单前词联想，已有双前词上下文或用户续词信号时沿用原路径。

```go
func observe(e *imecore.Engine, prev string) (imecore.AssocRankStatus, error) {
    if err := e.SetAssocRankMode(imecore.AssocRankShadow); err != nil {
        return imecore.AssocRankStatus{}, err
    }
    defer e.SetAssocRankMode(imecore.AssocRankOff)
    _ = e.Associate(prev)
    return e.AssocRankStatus(), nil
}
```

开关作用于整个实例。示例用于默认关闭排序的独立评估实例。`AssocRankStatus()` 返回模型和辅助表的加载状态、诊断及累计打分行数。重新加载目录会重置行数，保留调用方设置的模式和混分选项。模型缺失或无效时回退到规则排序。辅助表缺失时仍可使用 IMAR，表损坏或版本不符时可从 `AuxDiagnostic` 取得原因。

## 混分顺序

先按规则分降序和稳定词序排列，再对候选打分。`SetAssocRankBlend(scale, limit)` 以规则首项的模型分为锚点，把每一项相对锚点的模型分差乘以 `scale`，限制在 `[-limit, limit]` 后加到原分。两个参数均要求有限且非负，默认值分别为 1 和 100。任一为 0 就不进行混分。混分后继续执行原有的多样化和展示截断。

显式调用 `SetAssocRankTopPairOnly(true)` 可以只比较规则前两项。原分差达到上限时跳过打分。只有第二项的加分严格超过原分差才交换，平局保留首项。其余候选顺序保持不变。该开关优先于下面的窗口设置。

`SetAssocRankWindow(n)` 可限制规则排序后、展示去重前参与混分的前几项。`0` 表示全池，其他值必须至少为 2。窗口内的候选降分时不会越过窗口边界，平局沿用词序。若规则首项享有显式会话优先级，则整组保持原序。选择前两名窗口时，先关闭 `TopPairOnly`。要恢复全池混分，同时将窗口设为 0 并关闭 `TopPairOnly`。影子模式及 `ExtractAssocSamples` 始终使用全池。

联想主表格式及其构建方法见[公开联想候选表](../tools/dicts/assoc_recall.md)。主表影响候选召回，IMAR 和 IMAX 只能对召回结果进行重排。

## 可选辅助表

`imecore_assoc_aux.bin` 只为已召回的词对提供一个特征值。发行数据包无需提供该文件。使用辅助表时需单独评估加载时间与内存开销。

| 字节区间，左闭右开 | 小端格式与含义 |
|---|---|
| 0–4 | ASCII `IMAX` |
| 4–8 | uint32，布局版本 1 |
| 8–12 | uint32，`AssocFeatureVersion`，当前为 1 |
| 12–44 | 对完整 IMAR 文件计算的 SHA-256 原始 32 字节 |
| 44–76 | 对后续载荷计算的 SHA-256 原始 32 字节 |
| 76–末尾 | 仅含二元边的 IMCA v2，词表按 UTF-8 严格递增，每行目标 ID 严格递增，分值为 1 至 65,535 |

按前词和归一后的候选词查表，命中时以分值除以 65,535 写入零基列 5。表或边缺失时该列为 0。列 4 仍为三元分，列 6 表示短语来源，列 12 表示主联想表二元命中。文件摘要用于识别错配，调用方仍需自行核实来源。更换 IMAR 时应配套更换或移除旧辅助表。

如果模型依赖完整的辅助信号，在加载或热切换后先检查 `Loaded` 和 `AuxLoaded`。任何一项缺失时可以选择关闭排序。只为固定窗口提供辅助边的精简表需要与主表、词库、候选生成逻辑及窗口大小一起校验。更大的窗口、全池导出和影子打分可能读取到不同的缺省值。IMAX 文件头不会校验这些条件。

运行 `go test -count=1 ./core -run '^TestAssoc'` 可检查特征、缺表和损坏回退、热加载、影子模式、有限窗口、单字证据和重复保护。

## 以目录为单位启用前二排序

CLI、C API 的 `ime_engine_load_data_dir` 和 Linux 偏好设置程序使用 `core/assocprofile.LoadDataDir`。原有目录没有 `imecore_assoc_profile.json` 时沿用规则排序。Go 应用需要显式调用这个加载器才能使用目录配置。直接调用 `Engine.LoadDataDir` 仍保留应用设置的混分模式。

```go
import (
    imecore "github.com/kasuganosora/ime/core"
    "github.com/kasuganosora/ime/core/assocprofile"
)

// e 是调用方独占的新引擎。完成检查后再发布给查询线程。
func load(e *imecore.Engine, dir string) (bool, error) {
    if _, err := assocprofile.LoadDataDir(e, dir); err != nil {
        return false, err
    }
    return e.AssocRankStatus().Mode == imecore.AssocRankEnabled, nil
}
```

配置只适用于经过验证的两项窗口模型。版本 1 的 JSON 含 `version`、`scale`、`limit`、`files` 四个字段。文件须小于等于 4096 字节，`version` 为 1，`0 < scale ≤ 10000`，`0 < limit ≤ 2000`。混分参数取自模型随附说明。`files` 中需要以下五个文件名，每个值为对应完整文件的 64 位十六进制 SHA-256。

- `imecore_dict.bin`
- `imecore_bigram.bin`
- `imecore_assoc.bin`
- `imecore_assoc_rank.bin`
- `imecore_assoc_aux.bin`

加载器验证以上配套文件，并确认 IMAR 与 IMAX 均解析成功后才会开启排序。缺失配置、摘要错误、模型损坏、辅助表版本不符等情况会关闭排序。词库自身的加载错误仍会返回给调用方。用 `assocprofile.Validate(dir)` 检查配置和文件，再用 `e.AssocRankStatus()` 查看实际生效状态。使用受信任的只读目录，更新时切换整包，避免在引擎映射期间修改二进制文件。校验和只能发现内容变化。

单个前词查不到辅助边时，模型可以学习缺省特征的含义。整张辅助表丢失时应走上述加载器的关闭路径。移走目录配置文件并重新加载即可恢复该主表上的规则排序。切回原数据目录可同时还原候选表和模型。

```powershell
go run ./cmd/imecore-cli -data-dir .\dicts -associate 北京 今天
go test -count=1 ./core/assocprofile
```

命令会显示排序是否启用、模型及辅助表是否加载，以及给定前词的展示顺序。默认词库和常规 SDK 构建无需提供目录配置。
