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

Linux 上有两套前端：Fcitx5 和 IBus。GitHub Actions 的 `Linux IME` 工作流会编译这两套，并检查安装布局。

### 一键安装

在仓库根目录执行：

```bash
./scripts/install-linux.sh
```

脚本会安装编译依赖和 Fcitx5、IBus 运行环境，编译核心库与两套前端，再把文件装到系统目录。默认前缀是 `/usr`，需要时会调用 `sudo`。

脚本会尽量把 `imecore` 加进当前用户的 Fcitx5 配置和 IBus 预加载引擎。如果切换列表里还没有它：

1. Fcitx5：重启 Fcitx5，打开 `fcitx5-configtool`，添加 `imecore`。
2. IBus：执行 `ibus restart`，打开 `ibus-setup`，添加「Chinese → imecore Pinyin」。

卸载：

```bash
./scripts/install-linux.sh --uninstall
```

用户词库会保留在 `$XDG_DATA_HOME/imecore/user.dict`，未设置时是 `~/.local/share/imecore/user.dict`。

### 手动安装

Ubuntu / Debian 先装依赖：

```bash
sudo apt-get install -y --no-install-recommends \
  build-essential cmake pkg-config golang-go \
  libibus-1.0-dev ibus \
  libfcitx5core-dev extra-cmake-modules fcitx5
```

然后编译并安装：

```bash
make linux
sudo make install
sudo ldconfig
```

`PREFIX` 可以改安装前缀，默认 `/usr`。只编译某一套前端时用 `make fcitx5` 或 `make ibus`。

安装后的主要路径：

| 路径 | 作用 |
|------|------|
| `/usr/lib/*/libimecore.so` 或 `/usr/lib/libimecore.so` | 核心库 |
| `/usr/share/imecore/` | 预编译词典 |
| `/usr/lib/*/fcitx5/libimecore-fcitx5.so` | Fcitx5 插件 |
| `/usr/share/fcitx5/addon/imecore.conf` | Fcitx5 插件描述 |
| `/usr/share/fcitx5/inputmethod/imecore.conf` | Fcitx5 输入法描述 |
| `/usr/libexec/ibus-engine-imecore` | IBus 引擎 |
| `/usr/share/ibus/component/imecore.xml` | IBus 组件描述 |

两套前端都会读取光标前文做重排和联想，并在上屏后给出下一词。词典目录按这个顺序查找：`IMECORE_DATA_DIR`、`/usr/share/imecore`、`/usr/local/share/imecore`、用户数据目录。用户词默认写到 `$XDG_DATA_HOME/imecore/user.dict`，未设置时用 `~/.local/share/imecore/user.dict`。`IMECORE_USER_DICT` 可以改这个路径。

本地验证 IBus 会启动守护进程，并通过真实输入上下文输入 `nihao`、`zhongguo`、`beijingdaxue`：

```bash
make test-ibus
```

## 重新编译词典

只有要改词库或重训模型时，才需要按 `dicts/README.md` 从开源语料重新编译。日常使用直接用仓库里的成品即可。
