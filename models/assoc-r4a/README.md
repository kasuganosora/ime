# R4a 中文联想实验权重

本目录提供可直接加载的中文词库和联想排序权重。R4a 只调整联想候选的前两位。默认安装包和 SDK 仍使用仓库根目录的 `dicts/`。

## 试用与回滚

在仓库根目录运行以下命令。第一条使用实验版，第二条使用默认词库。

```sh
go run ./cmd/imecore-cli -data-dir ./models/assoc-r4a -associate 串 亚 北京 今天
go run ./cmd/imecore-cli -data-dir ./dicts -associate 串 亚 北京 今天
```

实验版应显示 `association enabled=true rank=true aux=true`。切回默认目录时应显示 `association enabled=false`。用 C 接口调用 `ime_engine_load_data_dir`，用 Go 接口调用 `assocprofile.LoadDataDir`。详见[联想排序接口](../../docs/association-ranking.md)。

## 配套文件

请将整个目录作为一套使用。用 `sha256sum -c SHA256SUMS` 在本目录下检查八个文件。联想主表、排序器、辅助表和配置互相匹配，单独替换可能导致加载器关闭重排。先验证新目录并加载新引擎，再切换查询，避免写入正在映射的文件。

- `imecore_assoc.bin` 是与排序器配套的联想候选表。
- `imecore_assoc_rank.bin` 和 `imecore_assoc_aux.bin` 分别是排序权重和辅助表，`imecore_assoc_profile.json` 绑定输入与混分参数。
- 主词典、二元表、部首表和拼音重排权重与本次提交的默认数据逐字节一致，来源见[默认数据说明](../../dicts/THIRD_PARTY_NOTICES.md)。
