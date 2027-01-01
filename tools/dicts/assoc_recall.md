# 公开联想候选表

这套命令只生成待验收的 IMCA v2，不会安装或启用新表。先用已核验的公开词库约束切词和候选，再用独立语料复核新增的单字续词。图中的前词和后词都必须在输入的 `imecore_dict.bin` 内。二元边的扩容和裁剪不改变三元边。

## 输入约定

- `--data` 指向同一版本的 `imecore_dict.bin` 和 `imecore_assoc.bin`。输出另设新目录。
- `--sources` 下放 HanLP 和 jieba 的原始文件，路径和 SHA-256 见 [coverage_sources.json](coverage_sources.json)。`lexicon` 建立统一的词 ID、切词频率和 HanLP 二元计数。`seg` 用同一套 ID 写入第二套切词频率。
- `chat.txt`、`web.txt` 和 `confirm.txt` 分别提供对话、通用文本和独立验证文本。使用已核实来源且允许用于目标场景的语料，保存版本、抽样范围与摘要。先统一繁简、去掉广告、模板、明显有害内容和乱码，保留句子边界。UTF-8 每行一句，连续汉字间用一个 ASCII 空格标记原来的标点或非汉字间隔。不要把测试语料放入这些文件。
- 计数器在连续片段内做最大概率动态规划切词，未知词、分隔符和换行都会截断词对。每行去掉空格后的 SHA-256 前 16 字节用于去重。`--exclude` 可重复指定，额外排除已用语句。保留 `.ids` 用于后续检查。两个切词视图必须处理完全相同的通用文本。

## 在仓库根目录运行

以下为 PowerShell 示例。需要 Go、Python 3.10 以上版本和 NumPy。请把示例路径替换成对应输入，使用独立空目录。输入文件已存在时，工具会拒绝覆盖已生成的计数和报告。

```powershell
$src = "D:/data/lexical-sources"
$text = "D:/data/approved-text"
$run = "D:/data/assoc-experiment"
$count = "$run/counts"
$tool = "tools/dicts/assoc_counts.py"
python $tool --out $count lexicon --sources $src --dict dicts/imecore_dict.bin
python $tool --out $count seg --sources $src
python $tool --out $count count --name chat "$text/chat.txt"
python $tool --out $count count --name web --exclude "$count/chat.ids" "$text/web.txt"
python $tool --out $count count --name alt --alternative --exclude "$count/chat.ids" "$text/web.txt"
python $tool --out $count count --name confirm --alternative --exclude "$count/chat.ids" --exclude "$count/web.ids" "$text/confirm.txt"
python tools/dicts/assoc_recall.py --data dicts --counts $count --out "$run/expanded" --variants evidence --attested --cap 32
python tools/dicts/assoc_protect.py --data dicts --source "$run/expanded/evidence.bin" --out "$run/candidate.bin" --cap 24 --avoid-repeats
```

## 验收要点

1. `evidence` 将原有分数还原为相对先验，分别归一化各组计数，按前词的证据量平滑。两种通用文本切词结果共享同一份权重，不能互作独立佐证。新词对需要词典代价、词条安全、拼接安全和词频检查。未命中时保留原有引擎的其他召回路径。
2. `--attested` 使用 IMCA v2 头部偏移 28 的第 1 位（从 0 计）。只有白名单内的单字、精确前词二元命中且通过其他过滤时，运行时才允许缺少合词证据。构表时要求通用文本任一切词计数至少 5，且 HanLP、独立验证文本或对话文本至少有一项计数达到 2。标志由制表端声明，加载器不会重新读取原始语料。
3. `assoc_protect.py` 复核强复数搭配和已有合词，按上限收窄候选。启用 `--avoid-repeats` 会去掉三次连续重复的 1 至 4 字片段，设置第 2 位。Go 运行时对跨前词边界形成的新重复也做检查，保留用户显式续词。第 0 位仍表示 UTF-8 排序。旧表未设置新增标志时维持原过滤逻辑。
4. 比较清单、表摘要、前词数、二元边增删、三元边一致性和拼接安全。用独立文本回放引擎，分别统计全候选池和真实展示前 20 的命中率。空池和未登录目标都计入分母。规则、模型和辅助表分别做对照，不能仅根据边数判定收益。
5. 执行 `go test ./tools/dicts/_assoc_counts`、`python -m unittest discover -s tools/dicts -p "test_*.py"` 和 `go test -count=1 ./core -run '^TestAssoc'`。在隔离的数据目录中用新表重复真实加载和联想回放后，再判断是否采用。可选重排见[联想排序说明](../../docs/association-ranking.md)。
