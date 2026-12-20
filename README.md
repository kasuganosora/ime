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

## Linux 输入法

Linux 上有两套前端：Fcitx5 和 IBus。GitHub Actions 的 `Linux IME` 工作流只编译这两套。

安装 Fcitx5 开发包后编译插件：

```bash
sudo apt-get install -y libfcitx5core-dev extra-cmake-modules
make fcitx5
```

产物是 `build/fcitx5/libimecore-fcitx5.so`，以及 Fcitx5 加载所需的 `imecore-addon.conf` 和 `imecore.conf`。安装后插件库在 `lib/fcitx5/`，配置在 `share/fcitx5/addon/` 和 `share/fcitx5/inputmethod/`。

两套前端都会读取光标前文做重排和联想，并在上屏后给出下一词。用户词默认写到 `$XDG_DATA_HOME/imecore/user.dict`，未设置时用 `~/.local/share/imecore/user.dict`。`IMECORE_USER_DICT` 可以改这个路径。

## Linux IBus

安装 IBus 开发包后编译引擎：

```bash
sudo apt-get install -y ibus libibus-1.0-dev
make ibus
```

本地验证会启动 IBus，并通过真实输入上下文输入 `nihao`、`zhongguo`、`beijingdaxue`：

```bash
make test-ibus
```

引擎进程读取 `IMECORE_DATA_DIR`，未设置时加载 `/usr/share/imecore`。组件文件是 `build/ibus/imecore.xml`，引擎名是 `imecore`。

## 重新编译词典

只有要改词库或重训模型时，才需要按 `dicts/README.md` 从开源语料重新编译。日常使用直接用仓库里的成品即可。
