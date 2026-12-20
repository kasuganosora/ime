# imecore

跨平台拼音输入核心。仓库里已经带好编译完成的开源词典 `dicts/`，克隆后可以直接用，不必再下载上游词库或重新训练。

## 直接使用

```bash
make cli
./build/imecore-cli nihao zhongguo beijingdaxue
```

未指定 `-data-dir` 时，CLI 会加载 `dicts/`。这个目录包含：

| 文件 | 作用 |
|------|------|
| `dicts/imecore_dict.bin` | 完整词典，约 319 万条 |
| `dicts/imecore_bigram.bin` | 词间搭配 |
| `dicts/imecore_rerank.bin` | 候选重排模型 |
| `dicts/imecore_assoc.bin` | 上屏后联想 |
| `dicts/imecore_assoc_rank.bin` | 联想排序模型 |

校验和在 `dicts/SHA256SUMS`。

Go 侧加载：

```go
eng := imecore.NewEngine(imecore.DefaultConfig())
n, err := eng.LoadDataDir("dicts")
```

C ABI 使用 `ime_engine_load_data_dir`。Linux / Windows 包装层在数据目录里发现 `imecore_dict.bin` 时，也会加载这套预编译词典。

## 重新编译词典

只有要改词库或重训模型时，才需要按 `dicts/README.md` 从开源语料重新编译。日常使用直接用仓库里的成品即可。
