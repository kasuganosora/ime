# Sora

Sora 是一套开箱即用的跨平台中文拼音与日语输入法，Linux 桌面原生支持 **Fcitx5** 与 **IBus**，同时提供可嵌入游戏引擎、PCVR 与桌面应用的 `libimecore` C/C++ 动态库 SDK：

- **中文拼音（Sora）**：仓库内置预索引完成的纯宽松协议中文词典与语言模型（零 GPL / 零 LGPL / 零 CC-BY，77 万余精选词条、320 万搭配边、下一词联想表与 4.4 万汉字 `v` 模式拆字/笔画词典，总包体积约 `65.9 MiB`），通过只读零拷贝 `mmap` 直接映射文件页，核心词库加载不到 `1 ms`，进程私有常驻内存（`RssAnon`）低于 `10 MB`，安装后即可直接打字，并支持直接内嵌到商业闭源软件与游戏中。
- **日语输入（Sora 日本語）**：独立日语转换引擎（可选数据包 `sora-ime-ja`，基于公开 Apache-2.0 azooKey 快照与开源补充词表编译的 56.2 万词条、29.8 万读音键与 `1319×1319` 连接矩阵），同样采用只读 `mmap` 零拷贝加载（约 `1.3 ms`，常驻匿名内存增量约 `1.1 MB`），支持前向 Viterbi + 反向 A* 整句解码（逐键响应 `p50 ≈ 0.2 ms`，64 假名长段落约 `3.1 ms`）、文节边界伸缩、无空格长句联想、实时前缀预测与跨分句同音词搭配消歧。

在输入法列表中切换到 **Sora**，输入 `nihao`，按空格上屏「你好」；也可以按 `1`–`9`（或小键盘数字键）直接选中当前页的候选词。切换到 **Sora 日本語**（安装 `sora-ime-ja` 数据包后），输入 `nihongo`，按空格转换、回车上屏「日本語」；未安装日语数据包时该输入源仍安全可见，聚焦输入框会提示数据缺失并让按键直通，中文输入不受任何影响。Fcitx5 与 IBus 引擎均在 `30 ms` 内完成异步冷启动（无词库加载盲窗），并在系统顶栏、状态区（StatusArea / Kimpanel）或语言栏提供实时状态菜单与矢量图标。

[![在 IBus 中输入 nihao，第一页显示 9 个候选词，首选为「你好」](https://cdn.jsdelivr.net/gh/kasuganosora/ime@a34c8a9a02fe97b86ef7c94c725a01c64ac33cde/docs/images/input.png)](docs/images/input.png)

本文的候选栏截图来自 IBus。不同桌面的外观可能略有差异，候选顺序也会随个人选词习惯变化。

## 安装

### 安装二进制包（推荐）

可以从 [GitHub Releases](https://github.com/kasuganosora/ime/releases/latest) 直接安装预编译好的 `.deb` 或 `.rpm` 安装包。单个 `sora-ime` 安装包内同时包含 **Fcitx5 插件、IBus 引擎、预索引零拷贝词库与首选项图形窗口**，并仅按需依赖 `ibus | fcitx5`（不会在已使用 Fcitx5 的桌面上强制拉取 `ibus` 守护进程，反之亦然）。可选包 `sora-ime-ja` 单独提供日语词典数据与许可证；安装后即可使用 **Sora 日本語** 输入源。

#### 1. 命令行一键下载安装（自动识别 `x86_64` / `ARM64` 并获取最新 Release）

**Ubuntu 24.04+ / Debian 13+（`.deb`）：**

```bash
ARCH="$(dpkg --print-architecture)"
VER="$(basename "$(curl -fsSL -o /dev/null -w '%{url_effective}' https://github.com/kasuganosora/ime/releases/latest)" | sed 's/^v//')"
curl -fLO "https://github.com/kasuganosora/ime/releases/download/v${VER}/sora-ime_${VER}-1_${ARCH}.deb"
sudo apt install "./sora-ime_${VER}-1_${ARCH}.deb"
```

**Fedora 41+ / RHEL（`.rpm`）：**

```bash
VER="$(basename "$(curl -fsSL -o /dev/null -w '%{url_effective}' https://github.com/kasuganosora/ime/releases/latest)" | sed 's/^v//')"
sudo dnf install "https://github.com/kasuganosora/ime/releases/download/v${VER}/sora-ime-${VER}-1.$(uname -m).rpm"
```

**openSUSE Tumbleweed / Leap（`.rpm`）：**

```bash
VER="$(basename "$(curl -fsSL -o /dev/null -w '%{url_effective}' https://github.com/kasuganosora/ime/releases/latest)" | sed 's/^v//')"
sudo zypper --no-gpg-checks install "https://github.com/kasuganosora/ime/releases/download/v${VER}/sora-ime-${VER}-1.$(uname -m).rpm"
```

**可选日语数据包（需先安装上面对应版本的主包）：**

**Ubuntu 24.04+ / Debian 13+：**

```bash
VER="$(basename "$(curl -fsSL -o /dev/null -w '%{url_effective}' https://github.com/kasuganosora/ime/releases/latest)" | sed 's/^v//')"
curl -fLO "https://github.com/kasuganosora/ime/releases/download/v${VER}/sora-ime-ja_${VER}-1_all.deb"
sudo apt install "./sora-ime-ja_${VER}-1_all.deb"
```

**Fedora 41+ / RHEL：**

```bash
VER="$(basename "$(curl -fsSL -o /dev/null -w '%{url_effective}' https://github.com/kasuganosora/ime/releases/latest)" | sed 's/^v//')"
sudo dnf install "https://github.com/kasuganosora/ime/releases/download/v${VER}/sora-ime-ja-${VER}-1.noarch.rpm"
```

**openSUSE Tumbleweed / Leap：**

```bash
VER="$(basename "$(curl -fsSL -o /dev/null -w '%{url_effective}' https://github.com/kasuganosora/ime/releases/latest)" | sed 's/^v//')"
sudo zypper --no-gpg-checks install "https://github.com/kasuganosora/ime/releases/download/v${VER}/sora-ime-ja-${VER}-1.noarch.rpm"
```

#### 2. 手动下载安装与校验

前往 [GitHub Releases](https://github.com/kasuganosora/ime/releases/latest)（或 [GitHub Actions → Linux Packages](https://github.com/kasuganosora/ime/actions/workflows/packages.yml) 最新构建的 `sora-ime-packages` 产物）下载对应架构的安装包：

| 发行版 | 架构 | 安装包文件名 | 本地安装命令 |
|---|---|---|---|
| Ubuntu / Debian | `x86_64` (`amd64`) | `sora-ime_<version>-1_amd64.deb` | `sudo apt install ./sora-ime_*_amd64.deb` |
| Ubuntu / Debian | `ARM64` (`arm64`) | `sora-ime_<version>-1_arm64.deb` | `sudo apt install ./sora-ime_*_arm64.deb` |
| Fedora / RHEL / openSUSE | `x86_64` | `sora-ime-<version>-1.x86_64.rpm` | `sudo dnf install ./sora-ime-*.x86_64.rpm` 或 `sudo zypper install ./sora-ime-*.x86_64.rpm` |
| Fedora / RHEL / openSUSE | `ARM64` (`aarch64`) | `sora-ime-<version>-1.aarch64.rpm` | `sudo dnf install ./sora-ime-*.aarch64.rpm` 或 `sudo zypper install ./sora-ime-*.aarch64.rpm` |

如果同时下载了 `SHA256SUMS`，可在安装前校验完整性。`sora-ime-ja` 数据包不区分架构，文件名为 `sora-ime-ja_<version>-1_all.deb` 与 `sora-ime-ja-<version>-1.noarch.rpm`，同样参与校验：

```bash
sha256sum --ignore-missing -c SHA256SUMS
```

### 下载嵌入式动态库 SDK（含中/日全套预索引词典，开箱即用）

若只需在游戏引擎、PCVR 客户端或桌面应用中直接调用 `libimecore`（无需安装桌面输入法框架或本地 Go 环境），可直接从 [GitHub Releases](https://github.com/kasuganosora/ime/releases/latest)（或 [GitHub Actions → Prebuilt libimecore SDK](https://github.com/kasuganosora/ime/actions/workflows/libimecore-sdk.yml) 最新构建的 `libimecore-*` 产物）下载预编译包并解压使用：

| 平台 | 架构 | 预编译压缩包 | 内含核心产物 |
|---|---|---|---|
| Windows | `x86_64` (`amd64`) | `libimecore-<version>-windows-amd64.zip` | `bin/libimecore.dll`、`lib/imecore.lib`（MSVC）、`lib/libimecore.dll.a`（MinGW）、`lib/libimecore.def`、`bin/imecore-cli.exe`、`include/`、`cmake/`、`dicts/*.bin`（中文）、`dicts/ja/*`（日语） |
| Linux | `x86_64` (`amd64`) | `libimecore-<version>-linux-amd64.tar.gz` | `lib/libimecore.so.0.<version>`（含 `.so.0` / `.so` 软链）、`lib/pkgconfig/imecore.pc`、`bin/imecore-cli`、`include/`、`cmake/`、`dicts/*.bin`（中文）、`dicts/ja/*`（日语） |
| Linux | `ARM64` (`arm64`) | `libimecore-<version>-linux-arm64.tar.gz` | 同上（`aarch64` 动态库与 CLI，含中/日双语词库） |

解压后即可通过内置的 `cmake/imecoreConfig.cmake`（`cmake -Dimecore_DIR=<解压目录>/cmake` + `find_package(imecore REQUIRED)` → `target_link_libraries(app PRIVATE imecore::imecore)`，自动导出 `${IMECORE_DICTS_DIR}` 与 `${IMECORE_JA_DICTS_DIR}`）或 `pkg-config` 直接链接。完整的 C11 ABI / C++17 RAII 双语调用示例见 [packaging/sdk/README.md](packaging/sdk/README.md) 与 [docs/ja-c-abi.md](docs/ja-c-abi.md)。也可在本地生成同款预编译包：

```bash
make sdk                         # Linux / macOS（输出至 dist/libimecore-*.tar.gz）
pwsh ./scripts/build-sdk.ps1     # Windows（输出至 dist/libimecore-*-windows-amd64.zip）
```

### 从源码编译安装

在仓库根目录执行：

```bash
git clone https://github.com/kasuganosora/ime.git
cd ime
./scripts/install-linux.sh
```

脚本会安装编译依赖和 Fcitx5、IBus，编译输入法，再装到系统目录，并把 Sora 与 Sora 日本語 注册进当前桌面输入法列表。默认前缀是 `/usr`，需要时会调用 `sudo`。日语词典数据不随源码脚本下载，可用下方的可选步骤准备。

也可以手动安装。Ubuntu / Debian 先装依赖：

```bash
sudo apt-get install -y --no-install-recommends \
  build-essential cmake pkg-config golang-go \
  libibus-1.0-dev ibus \
  libx11-6 xwayland libvulkan1 mesa-vulkan-drivers libfreetype6 fonts-noto-cjk \
  libfcitx5core-dev libfcitx5config-dev libfcitx5utils-dev extra-cmake-modules fcitx5
```

核心库使用 Go 1.21 或更高版本。首选项窗口使用独立的 Go 模块，需要 Go 1.25 或更高版本。Go 1.21 起，默认的 `GOTOOLCHAIN=auto` 可在首次构建时下载所需工具链。窗口使用 X11 或 XWayland 和 Vulkan，也可使用 Mesa 软件渲染。

然后编译并安装：

```bash
make linux
sudo make install
sudo ldconfig
```

可选日语数据（源码安装，使用固定公开 azooKey 快照并附带许可证）：

```bash
./scripts/build-ja-pack.sh --out build/ja-pack
sudo make install-ja
# 单独移除日语数据（主包与中文数据保持不动）：
sudo make uninstall-ja
```

如需在本地打包 `.deb` 或 `.rpm`（结果输出到 `dist/`）：

```bash
make deb   # 生成 dist/sora-ime_*_<arch>.deb 与 dist/sora-ime-ja_*_all.deb
make rpm   # 原生 rpmbuild 或通过 Fedora 41 容器生成主包与 dist/sora-ime-ja-*.noarch.rpm
```

公开日语数据的固定源/哈希、许可证/NOTICE、两个包的依赖关系与安装/卸载验证见
[docs/ja-linux-packaging.md](docs/ja-linux-packaging.md)。

## 启用

源码安装脚本会自动把 **Sora** 与 **Sora 日本語** 加进当前桌面用户的输入法列表（含 GNOME 输入源、IBus 预加载引擎与 Fcitx5 配置）。通过 `.deb` / `.rpm` 安装或切换列表里还没有它们时：

1. GNOME（Ubuntu / Fedora）：打开「设置 → 键盘 → 输入源」，添加 **中文 → Sora** 或 **日语 → Sora 日本語**（Wayland 会话下若未刷新，重新登录即可）。
2. 其他 IBus 桌面：执行 `ibus restart`，打开 `ibus-setup`，添加 **Sora** 或 **Sora 日本語**。
3. Fcitx5（KDE Plasma / Wayland / X11）：重启 Fcitx5（或执行 `fcitx5-remote -r`），打开 `fcitx5-configtool`，添加 **Sora** 或 **Sora 日本語**。

切换到 Sora 后，除了全拼，也可以直接使用简拼、混拼和常见的 `v/ü`、`u→ü` 习惯拼写。例如 `bjdx` 可以输入「北京大学」，`srf`、`sruf`、`shrfa` 都可以输入「输入法」，`xvexi` 可以输入「学习」，`luse`、`nuhai` 可以输入「绿色」「女孩」，`zhly` 或 `zly` 可以输入「张靓颖」，`bjdt` 可以输入「北京地铁」或「北京电台」。

**Sora 日本語** 需要可选日语数据包 `sora-ime-ja`。未安装时入口仍然可见；切换到该输入源并聚焦文本框会显示“辞書を読み込めません…”提示、按键直通，中文输入不受影响。安装数据包或 `make install-ja` 后重新激活日语输入源即可加载，无需重装输入引擎。

## 首选项

可以从 Fcitx5 状态栏菜单或 IBus 语言栏菜单点击 **Sora 首选项…**，也可以在 `fcitx5-configtool` / GNOME 输入源设置 / `ibus-setup` 中点击 Sora 的配置按钮、从桌面应用列表搜索打开 **Sora 首选项**，或直接运行 `sora-preferences`。在源码目录可以用 `make preferences && ./build/sora-preferences` 单独运行窗口。

| 常规 | 拼音模式 |
| :---: | :---: |
| [![常规设置，可调节输入语言、简繁体和每页候选数](https://cdn.jsdelivr.net/gh/kasuganosora/ime@a34c8a9a02fe97b86ef7c94c725a01c64ac33cde/docs/images/preferences-basic.png)](docs/images/preferences-basic.png) | [![拼音模式设置，可开关简拼、拼写与键盘纠错及 v 模式拆字与笔画输入](https://cdn.jsdelivr.net/gh/kasuganosora/ime@a34c8a9a02fe97b86ef7c94c725a01c64ac33cde/docs/images/preferences-pinyin.png)](docs/images/preferences-pinyin.png) |
| **用户词典** | **模糊音** |
| [![用户词典管理，支持可视化增删改查、自动推导拼音、内置拼音输入与即时热加载](https://cdn.jsdelivr.net/gh/kasuganosora/ime@a34c8a9a02fe97b86ef7c94c725a01c64ac33cde/docs/images/preferences-user-dictionary.png)](docs/images/preferences-user-dictionary.png) | [![模糊音设置，展示 z / zh、in / ing 等常用读音匹配](https://cdn.jsdelivr.net/gh/kasuganosora/ime@a34c8a9a02fe97b86ef7c94c725a01c64ac33cde/docs/images/preferences-fuzzy.png)](docs/images/preferences-fuzzy.png) |

- 「常规」可选初始中英文、全半角、标点、简繁体、候选排列方向和拼音标注。默认每页 9 个候选，可调为 1 到 9 个。实际方向取决于桌面候选面板是否支持。
- 「拼音模式」和「模糊音」可分别调整简拼、**`v` 模式拆字与笔画输入**、拼写与键盘纠错以及近音匹配。「词典」控制智能排序与下一词联想，也可以选择在同类候选中优先显示匹配拼音较长的词。
- **「用户词典」**提供自定义词条的可视化增删改查、优先级切换（置顶 / 优先 / 普通 / 补充）、拼音留空自动推导与连写自动分词，并内置独立拼音输入条与剪贴板粘贴（`Ctrl+V` /「粘贴」按钮），保存后在运行中的 Fcitx5 与 IBus 引擎内毫秒级无感热重载。
- 「用户数据」可查看当前个人自学习词库与置顶词统计，或暂停学习、分段组词与前后词搭配记录。「常规」中的动态排序控制是否使用学习记录，关闭后仍保留手动置顶。
- 「快捷键」可单独开关 Shift 和 Ctrl+空格。系统或应用占用的快捷键可能不会传给输入法。
- 「日语」页可单独设置日语入口的初始语言、全半角、标点、读音显示与每页候选数，保存后同样实时生效。

点击「保存」后立即生效，无需离开或重新聚焦当前输入框。IBus 和 Fcitx5 共用 `${XDG_CONFIG_HOME:-~/.config}/imecore/preferences.json` 与 `custom.dict.yaml`。点击「恢复默认」不会删除自定义词典与已有学习词库。繁体模式只转换普通拼音的显示和上屏文字，简繁体共享学习记录。

## `v` 模式拆字与笔画输入

遇到不认识或一时想不起读音的生僻字、叠字或独体字时，直接以 `v` 开头即可通过**部件拼音**、**通俗偏旁名称**或 **`h/s/p/n/z` 五种基本笔画**查字（覆盖 4 万余个通用及扩展汉字）：

[![输入 vhuohuohuo，辅助栏显示「拆字: 焱 (yàn)」，首选为「焱 (yàn)」](https://cdn.jsdelivr.net/gh/kasuganosora/ime@a34c8a9a02fe97b86ef7c94c725a01c64ac33cde/docs/images/vmode.png)](docs/images/vmode.png)

[![输入 vszszh，辅助栏显示「笔画: 丨𠃍丨𠃍一 · āo」，首选为「凹 (āo)」](https://cdn.jsdelivr.net/gh/kasuganosora/ime@a34c8a9a02fe97b86ef7c94c725a01c64ac33cde/docs/images/vmode-stroke.png)](docs/images/vmode-stroke.png)

- **部件拼音拆字**：按部件读音拼合（支持有序输入、无序部件组合与末部件拼音前缀），例如 `vhuohuo`→「炎 (`yán`)」、`vhuohuohuo`→「焱 (`yàn`)」、`vmamama`→「骉 (`biāo`)」、`vwenwubei`（或 `vbeiwuwen`）→「赟 (`yūn`)」、`vshoufen`→「掰 (`bāi`)」。
- **通俗偏旁名称**：支持日常偏旁叫法，如 `vsanshuiqing`（三点水 + 青）→「清 (`qīng`)」、`vtishoufen`（提手 + 分）→「扮 (`bàn`)」、`vdanrenmen`→「们」、`vcaotouhua`→「花」、`vshuxinqing`→「情」、`vbaogaizi`→「字」、`vjiaosigong`→「红」、`vfanquanmiao`→「猫」、`vzouwen` / `vzhichuowen`→「这」、`verdaoren`→「队」、`vzhesidian`→「煮」。
- **部件首字母简拼**：支持 2–4 个部件声母简写，尤其便于输入品字形叠字，如 `vhhh`→「焱 (`yàn`)」、`vmmm`→「森 / 毳 / 骉」、`vjjj`→「鑫 (`xīn`)」。
- **`h/s/p/n/z` 笔顺与 `?` 通配查字**：以 `h`（横 `一` / 提）、`s`（竖 `丨` / 竖钩）、`p`（撇 `丿`）、`n`（捺 / 点 `丶`）、`z`（折 `𠃍`）按国家标准笔顺输入，如 `vszszh`→「凹 (`āo`)」、`vshszh`→「凸 (`tū`)」、`vzsh`→「孑 (`jié`)」；拿不准某一笔时可用 `?` 通配任意单笔，如 `vs?szh` 同时匹配「凸 (`tū`)」与「凹 (`āo`)」。
- **部首 + 笔画混合查字**：先输入已知部首拼音，再接剩余部分的起笔 `h/s/p/n/z`，如 `vshuisz`（氵 + `丨𠃍…`）→「泪 (`lèi`)」「油 (`yóu`)」。

候选栏与辅助提示栏会自动标注带声调读音或笔顺（如 `拆字: 焱 (yàn)`、`笔画: 丨𠃍丨𠃍一 · āo`；仅输入 `v` 时显示用法提示），**选词上屏时仅输出纯净汉字「焱」**，并自动将该字记录到其真实读音 `yan` 的个人词频中（不会污染 `v...` 键串）。若 `v` 后按键不构成拆字或笔顺（如首键误触 `vhi`→「吃」、`vhifan`→「吃饭」），会自动回退到键盘纠错；词中 `ü` 拼写（如 `xvexi`、`lve`、`nvedai`）不受任何影响。可在首选项「拼音模式 → `v` 模式拆字与笔画输入」或命令行 `-no-vmode` 开关该功能。

## 纠错行为

如果把 `nihao` 打成了 `nihaoo`，可以直接从候选栏选「你好」。按下图中的 `2` 即可上屏，不会留下多余的 `o`。当高亮候选来自拼写或键位纠错时，候选面板辅助栏会提示 `纠错: <修正读音>`，便于核对意图。

[![输入 nihaoo 后，辅助栏提示「纠错: ni hao」，第二项「你好」已高亮](https://cdn.jsdelivr.net/gh/kasuganosora/ime@a34c8a9a02fe97b86ef7c94c725a01c64ac33cde/docs/images/correction.png)](docs/images/correction.png)

类似地，输入 `shenzhendhi`、`shenzhendi`、`shenem`、`dianao`，或同一句中连续两处误触（如 `nihsoxiexiw`→「你好谢谢」），都可以在候选中直接找到正确整句。

- 常见音素拼写纠错（`gn/mg→ng`、`uen→un`、`iou→iu`、`uei→ui`）与键盘错键（邻键替换、卷舌声母滑键、相邻字母颠倒、多按、漏按、双错键跨度修复）统一由 `EnableTypoCorrection` 控制；模糊音由独立的 `EnableFuzzy` / `ime_config_t.enable_fuzzy` 控制。关闭模糊音不会影响固定音素和键盘错键纠错；`jv/qv/xv/yv`（`ü`）正字法拼写始终可用。
- C 接口保持 `ime_config_t` 的 v1 布局，通过 `ime_engine_set_correction(eng, enable_typo_correction, prefer_correction)` 设置纠错开关与首选策略。
- 默认（`PreferCorrection=false`）保留有效的原样首选，高置信键盘纠错按整句路径分排在前面的候选。原样完全不可切分时，纠错候选直接成为首选。
- 设置 `PreferCorrection=true`（首选项开启「允许纠错结果作为首选」、命令行 `imecore-cli -prefer-correction`，或 `ime_engine_set_correction` 第三参数为 1）后，有足够路径分或前文搭配优势的多字整句纠错可以超过原样首选；单字、简拼和混拼首选不会被误压过。
- `MaxCandidates` / `max_candidates` 是严格上限，返回的 `Score` 随排名递减。命令行可用 `-no-typo` 单独关闭拼写与键盘纠错、用 `-no-fuzzy` 关闭模糊音。

相邻字母颠倒也能在句尾或分音符附近纠正。例如 `ni'hoa` 可以选「你好」，`woxiangchifna` 首选「我想吃饭」。键盘纠错保留手动输入的分音符，预编辑区保留实际按键并带下划线标识，便于继续修改。

## 按键

| 按键 | 作用 |
|------|------|
| `a`-`z` | 输入拼音（首字母为 `v` 时进入拆字与 `h/s/p/n/z` 笔画查字模式） |
| `?`（`v` 模式下） | 在 `v` 笔画或部首+笔画查字中通配任意单一笔画（如 `vs?szh`） |
| `'` | 分隔音节或拆字部件拼音 |
| 空格 | 上屏高亮候选，默认是当前页第一项。没有候选时上屏原文 |
| `1`–`9`（含小键盘） | 选择当前页对应的候选。默认每页最多 9 项，候选不足时只显示实际数量 |
| ↑ / ↓（或候选栏滚轮） | 移动高亮，跨页时自动翻页 |
| Ctrl+↑ | 按高亮候选的完整拼音置顶，候选旁显示 ★ |
| Ctrl+↓ | 取消置顶，保留实际选词记录 |
| Ctrl+Delete | 删除高亮词在当前读音下的学习记录、搭配和置顶状态 |
| `-` / `=`、Page Up / Page Down | 上一页 / 下一页 |
| Tab / Shift+Tab | 下一页 / 上一页 |
| ← / →、Home / End | 在待转换拼音中移动光标、跳到开头或末尾 |
| Backspace / Delete | 删除光标前 / 后的按键。光标在开头时，退格可撤销上一次部分选词 |
| Enter / 小键盘回车 | 上屏已选前缀和剩余拼音原文 |
| Esc | 取消输入或关闭联想 |
| 单按 Shift 或 Ctrl+空格 | 切换中英文（Shift+点击选区不会误触发）。切到英文前会先上屏未完成的原文 |
| Ctrl+Shift+F | 实时切换简体与繁体中文输出 |
| Ctrl+句点 | 切换中英文标点 |
| Shift+空格 | 切换半角与全角。拼音字母仍用于组词，数字选词优先 |

### 编辑和标点

输入 `niho`，按一次 ←，补上 `a`，再按逗号，可直接上屏「你好，」。中文标点包括「，。！？；：」「（）【】《》」和成对的单双引号。反斜杠输入顿号，`^` 输入省略号，`_` 输入破折号。半角模式在数字（含小键盘数字）后自动保留小数点、时间/端口冒号和幂号（如 `3.14`、`12:30`、`127.0.0.1:8080`、`2^10`）。大写锁定（Caps Lock）开启时直接输入大写英文与半角标点。

半角模式下，大写开头的英文单词或域名（如 `OpenAI`、`GitHub.com`、`Node.js`、`README.md`、`C++`）可直接输入，空格后恢复拼音。输入 `https:`、`http:`、`www.`、`mailto:`、`ssh:`、`ftp:` 或字母后接 `@` 时，前面的字母按原文上屏，后面的地址在空格前直接交给应用，中途按退格修改也不会跳回中文。临时英文和地址不作为中文词条学习。

### 选词和联想

部分选词后可继续编辑剩余拼音。完整选词后本次输入结束，不弹出联想。再次聚焦有中文前文的输入框时，Sora 会根据光标前（或替换选区前）的词语给出联想；不支持周围文本读取的终端或应用也会在同次聚焦内保留刚上屏的前文语境。下图中，光标在「北京」之后，按 `3` 选「大学」就能补全「北京大学」。

[![重新聚焦后，候选栏显示「联想 1/3」，第三项「大学」已高亮](https://cdn.jsdelivr.net/gh/kasuganosora/ime@a34c8a9a02fe97b86ef7c94c725a01c64ac33cde/docs/images/association.png)](docs/images/association.png)

常用词在已有联想中获得加权，曾在相同前词后选过的词也可以进入候选。空前文、空白或标点结尾会清除旧联想。只显示联想时，退格、删除、回车和左右移动仍交给应用。

密码框、数字/电话/邮箱专用输入框以及没有输入焦点的窗口直接接收按键，离开后自动恢复原来的中文模式。浏览器隐私/无痕窗口（`IBUS_INPUT_HINT_PRIVATE` 与 Fcitx5 `CapabilityFlag::Sensitive`）可以正常中文输入，但不会将输入词记录到个人词库。

## 日语输入（Sora 日本語）

安装可选数据包 `sora-ime-ja`（或源码执行 `./scripts/build-ja-pack.sh --out build/ja-pack && sudo make install-ja`）后，在 Fcitx5 或 IBus 输入法列表中切换到 **Sora 日本語** 即可使用完整的罗马字假名汉字转换功能。状态栏会显示独立的 `日`、`、。`（或 `,.`）、`半`（或 `全`）指示器，所有开关与中文 **Sora** 互不干扰。

### 1. 罗马字整句转换与文节（Bunsetsu）调整

输入罗马字（如 `kyouhaiitenkidesune`，长音直接按 `-`，如 `pa-thi-`→`パーティー`）时，预编辑区实时转换为平假名并同步给出实时候选；按**空格**进入整句转换态（前向精确 Viterbi + 反向 A* K-Best 解码），再按**回车**即可整句上屏：

[![在 Sora 日本語 中输入 kyouhaiitenkidesune 并按空格，整句转换为「今日はいい天気ですね」](https://cdn.jsdelivr.net/gh/kasuganosora/ime@c3289a6b2c92777f701f94b7a65acf742456dcd1/docs/images/ja-input.png)](docs/images/ja-input.png)

如果整句中某一段需要单独改词，可在转换态下按 **`Shift + ←` / `Shift + →`** 自由收缩或扩展当前文节的假名边界，再用空格或 `1`–`9` 为当前文节选词；按**回车**会仅提交当前文节，并自动把剩余假名送入下一轮转换。转换态下按 `Backspace` 或 `Esc` 可退回平假名编辑态而不丢失已输入的读音。

### 2. 上下文实时前缀补全与无空格长句联想

输入 2 个及以上假名时，引擎会基于训练好的 CRF 句首连接代价（`BOS + wordCost`）在全前缀范围内检索高频长词补全（自动过滤非句首粘着词干与孤立促音，如输入 `tou` 即可在首屏看到「東京」「東京都」，输入 `ariga` 即可看到「ありがとうございます」）。

当前方已有刚上屏的日语文本或输入框周围文本（Surrounding Text，支持无空格真实日语长句）时，**仅输入 1–2 个假名**即可触发上下文感知补全，且始终保留第一项字面转换不抢位。例如上屏「ありがとう」后输入 `go`（「ご」），第二、三项即刻给出「ございます」「ございました」，按 `2` 即可一键补全：

[![上屏「ありがとう」后输入 go（「ご」），候选栏第二项即时给出「ございます」](https://cdn.jsdelivr.net/gh/kasuganosora/ime@c3289a6b2c92777f701f94b7a65acf742456dcd1/docs/images/ja-predict.png)](docs/images/ja-predict.png)

同样支持基于周围文本（含无空格长句如 `本日はお忙しい中お待たせ`→`しました`）与个人历史选词的下一词接续学习，覆盖常用商务敬语、日常寒暄、地理交通与技术词汇。

### 3. 同音异义词搭配消歧与日期 / 符号动态候选

针对日语大量同音同词性动词与名词（如 `はかる`：`測る / 図る / 計る / 量る`、`しめる`：`閉める / 締める / 占める`、`とる`：`撮る / 取る`、`きる`：`着る / 切る`、`ひく`：`弾く / 引く`、`こうえん`：`公園 / 公演`），引擎内置句内与跨分句宾动/修饰搭配消歧。例如输入 `taionwohakarimasu` 按空格，首选自动定位为「体温を測ります」；即便前文「写真を」「寒いので服を」「ギターを」已经先行上屏，继续输入 `torimasu`、`kimasu`、`hikimasu` 也会自动优先给出「撮ります」「着ます」「弾きます」：

[![输入 taionwohakarimasu 并按空格，自动根据「体温」消歧首选「体温を測ります」](https://cdn.jsdelivr.net/gh/kasuganosora/ime@c3289a6b2c92777f701f94b7a65acf742456dcd1/docs/images/ja-collocation.png)](docs/images/ja-collocation.png)

此外还内置动态日期与常用符号候选（不挤占首选字面词）：
- **日期 / 令和元号 / 时间**：输入 `きょう`（今日）、`あした`（明日）、`きのう`（昨日）、`ことし`（今年）、`いま`（今），候选栏自动附带当天西历（`2026年12月31日`、`2026/12/31`）、令和元号（`令和8年12月31日`）或当前时刻。
- **括号 / 箭头 / 符号读音**：输入 `かっこ`（`（）`、`「」`、`【】`）、`かぎかっこ`（`「」`、`『』`）、`やじるし`（`→`、`←`、`↑`、`↓`）、`まる`（`○`）、`ほし`（`☆`、`★`）、`さんてん`（`…`）等即可直接选出对应符号。

### 4. 日语模式按键速查

| 按键 | 作用 |
|------|------|
| `a`–`z`、`-` | 输入罗马字与长音符 `ー`（大写字母开头的英文词如 `GitHub`、`Node_js` 及 `https:` / `mailto:` / `ssh:` 等协议地址自动直通） |
| 空格 | 组字态下冻结整句并进入假名汉字转换态；转换态下循环高亮下一项候选 |
| `Shift + ←` / `Shift + →` | 在转换态下收缩 / 扩展当前文节（Bunsetsu）假名长度 |
| `Enter` / 小键盘回车 | 组字态下直接上屏平假名原文；转换态下上屏当前高亮候选（分段文节模式下自动继续转换剩余假名） |
| `1`–`9`（含小键盘） | 直接上屏当前页对应序号的候选词 |
| `F6` / `F7` / `F8` | 将当前读音一键定型上屏为 **平假名** / **全角片假名** / **半角片假名**（如 `gakkou` + `F8` → `ｶﾞｯｺｳ`） |
| `F9` / `F10` | 将当前原始按键一键上屏为 **全角英数**（`ｎｉｈｏｎｇｏ`） / **半角英数**（`nihongo`） |
| `↑` / `↓`、`Tab`、`PageUp` / `PageDown` | 移动候选高亮或翻页 |
| `Backspace` / `Esc` | 转换态下退回平假名组字态；组字态下回删字符或清空当前输入 |
| 单按 `Shift` 或 `Ctrl+空格` | 在 **Sora 日本語** 内切换日语 / 英文直通模式 |
| `Ctrl+.` / `Shift+空格` | 切换日文标点（`、。・「」`）与 ASCII 标点、切换半角与全角模式 |

### 5. 独立日语首选项、个人词库与自定义词典

在 `sora-preferences` 的 **「日语」** 标签页中，可以单独配置 **Sora 日本語** 的初始输入语言、字符宽度、标点符号、是否在候选栏旁显示词典假名读音，以及每页候选数（1–9），保存后实时生效且与中文配置完全隔离：

[![Sora 首选项中的独立「日语」设置页，可调节初始状态、显示假名读音与每页候选数](https://cdn.jsdelivr.net/gh/kasuganosora/ime@c3289a6b2c92777f701f94b7a65acf742456dcd1/docs/images/preferences-japanese.png)](docs/images/preferences-japanese.png)

- **个人自学习词库（`ja_user.dict`）**：每次选词上屏都会自动学习词频、最近使用权重与跨词二元搭配，持久化保存在 `${XDG_DATA_HOME:-~/.local/share}/imecore/ja_user.dict`（浏览器无痕/隐私窗口自动隔离，既不写入也不暴露历史学习记录）。
- **自定义日语词典（`custom_ja.dict.yaml`）**：支持在 `${XDG_CONFIG_HOME:-~/.config}/imecore/custom_ja.dict.yaml` 中用 TSV/YAML 维护专有名词、人名或术语（每行格式为 `读音<TAB>词表记<TAB>词性<TAB>可选代价`，代价越小优先级越高）：

```yaml
# ~/.config/imecore/custom_ja.dict.yaml
---
name: custom_ja
...
そら	春日野穹	名詞	1
いめこあ	libimecore	名詞	1
```

更多架构设计、桌面集成与质量门禁说明见 [docs/ja-linux-ibus.md](docs/ja-linux-ibus.md)、[docs/ja-linux-fcitx5.md](docs/ja-linux-fcitx5.md)、[docs/ja-preferences.md](docs/ja-preferences.md) 与 [docs/ja-quality-gate.md](docs/ja-quality-gate.md)。

## 开发验证

Go 引擎默认采用规则联想排序。可选的模型开关、影子打分和辅助表格式见[联想排序接口](docs/association-ranking.md)。试用 [R4a 联想权重](models/assoc-r4a/README.md)时，将数据目录指定为 `models/assoc-r4a` 即可。

- `make test`：运行 Go 静态检查、全包竞态测试（`-race`）、首选项窗口组件测试、C11 ABI / C++17 封装测试及命令行示例。
- `make linux`：构建 Fcitx5 插件、IBus 引擎与首选项窗口。
- `make test-ibus`：在独立 D-Bus 会话中由 `ibus-daemon` 按需拉起引擎（Debian / Ubuntu 上需要 `ibus dbus-daemon python3-gi gir1.2-ibus-1.0`），验证中文与 `sora-ja` 日语冷启动响应、语言栏属性切换、首选项与自定义词典实时热重载、`v` 模式拆字与笔画输入、周围文本与选区定位、拼写纠错、日语缺失数据回退与同进程恢复。
- `make test-fcitx5`：在独立 D-Bus 会话中拉起 `fcitx5` 与模拟 Kimpanel 面板（Debian / Ubuntu 上需要 `fcitx5 fcitx5-modules dbus-daemon python3-gi`），验证中文与 `sora-ja` 日语会话、多页候选栏翻页与标签、状态区（StatusArea）开关、`inotify` 首选项与自定义词典实时热重载、`v` 模式、无痕模式、日语缺失数据回退与退出落盘。
- `./scripts/build-ja-pack.sh --out build/ja-pack --verify-rebuild --quality-gate`：确定性双次重编校验公开日语词典包并执行 364 例冻结转换质量门禁（`cmd/sora-ja-quality`）。
- `make deb` / `make rpm` / `make sdk`：构建 Debian / Ubuntu `.deb`、Fedora / RHEL / openSUSE `.rpm`（含 `sora-ime-ja` 数据包）及跨平台预编译 `libimecore` SDK（输出至 `dist/`）。所有测试均使用临时目录与独立用户词库，不会修改当前桌面会话。

## 用户词库与自定义词典

### 首选项可视化编辑与实时热重载

在 `sora-preferences` 的 **「用户词典」** 标签页中可以直接添加、编辑、搜索或删除自定义词条（专有名词、人名、术语、常用短语等）：

- **自动推导与分词**：拼音栏留空时自动按系统词典最长匹配推导多音字词组读音（如「重庆火锅」→`chong qing huo guo`、「T恤」→`ti xu`）；输入不带空格的连写拼音、带声调拼音或 `ü/v` 写法（如「西安」+ `xian`→`xi an`、「春日野穹」+ `chunriyeqiong`→`chun ri ye qiong`）也会自动切分规范化。
- **内置输入与粘贴**：首选项窗口内置独立的 Sora 拼音/`v` 模式输入条（可点击 `[内置输入: 拼 中]` 或按 `Shift` / `Ctrl+Space` 切换中英直输），并支持系统剪贴板 `Ctrl+V` 与「粘贴」按钮直接填入中文词条。
- **Rime 兼容格式与 `< 1 ms` 无重启热重载**：词条原子保存到 `${XDG_CONFIG_HOME:-~/.config}/imecore/custom.dict.yaml`（同时兼容手工编辑的 `词<TAB>空格分隔拼音<TAB>可选权重` YAML/TSV 词表，以及词库数据目录下的 `custom.dict.yaml`）。运行中的 Fcitx5 与 IBus 引擎通过文件监控在不到 1 毫秒内无锁刷新自定义叠加层，无需重启输入法或重新聚焦窗口即可立即打出新词（包括全拼与简拼）。

### 选词和排序

完整上屏时，输入法按词和读音记录选词次数。分段选词会学成整词。原文上屏、取消、无痕模式和单纯置顶不会增加次数。累计次数单独保存，参与排序的词频权重每 30 天减半。最近选过的词在 10 分钟内有额外加权，随时间和后续选词逐渐减弱。

如果应用提供光标前文，输入法会用分词后的上一词学习搭配，影响同音词排序和下一词联想。每条读音最多保留 8 个前词，每个前词限 8 个汉字。词库会在本机以明文保存词条、拼音、使用时间、次数和前词等信息，不写入应用名或整段输入框内容。

### 管理候选

用 ↑ / ↓ 高亮覆盖当前拼音的候选，再按 Ctrl+↑ 置顶。例如输入 `shijian`，将「实践」置顶后，它会移到第一位，旁边显示 ★。

[![输入 shijian 后，「实践 ★」排在「时间」和「事件」之前](https://cdn.jsdelivr.net/gh/kasuganosora/ime@a34c8a9a02fe97b86ef7c94c725a01c64ac33cde/docs/images/pin.png)](docs/images/pin.png)

按 Ctrl+↓ 取消置顶，按 Ctrl+Delete 删除高亮词的学习记录。操作会刷新候选，保留待转换的拼音。每组全拼可置顶一个词，改置顶其他词会替换原来的置顶。删除学习记录后，系统词典中的同名词仍可能出现。

IBus 和 Fcitx5 默认保留 50,000 条词和读音组合。可在启动输入法前设置环境变量 `IMECORE_USER_CAPACITY` 为正整数。达到上限后会优先淘汰较久未选、词频较低的记录，同等词频下按最近最少使用（LRU）淘汰。置顶词占用容量且受保护。全部名额都被置顶词占用时，需取消部分置顶或提高上限才能学习新词。

### 本地保存

默认路径是 `$XDG_DATA_HOME/imecore/user.dict`，未设置时是 `~/.local/share/imecore/user.dict`。用 `IMECORE_USER_DICT` 可以改路径。旧版三列 TSV 词库会在首次保存变动时升级。需要回退旧版时，请提前备份。

每 30 秒检查一次变动。新建和迁移时写完整快照，后续只追加有变化的记录。每累计 64 批增量后会在下次写入时合并，正常退出也会合并并保存剩余变动。进程异常终止时，最近一次保存之后的选词可能丢失。Linux 上同一词库同时只允许一个自动保存进程，后启动的前端会提示并仅在内存中学习。

也可以在命令行使用独立词库。运行 `build/imecore-cli -interactive -userdict ./my.dict -user-capacity 5000`，输入拼音后用 `:pin 2` 置顶本页第二项，用 `:unpin 1` 取消第一项的置顶，或用 `:delete 1` 删除第一项的学习记录。输入 `:q` 退出。

## 更新

通过 `.deb` 或 `.rpm` 安装时，下载新版安装包直接覆盖升级即可（个人词库与首选项设置会完整保留；若同时安装了 `sora-ime-ja` 日语数据包，请将主包与同版本数据包一并传入升级，系统会通过 `/usr/share/imecore/ja/current` 原子切换版本目录且不中断活跃会话）：

```bash
# Ubuntu / Debian（仅主包 / 含日语数据包）
sudo apt install ./sora-ime_*.deb
sudo apt install ./sora-ime_*.deb ./sora-ime-ja_*_all.deb

# Fedora / RHEL
sudo dnf upgrade ./sora-ime-*.rpm

# openSUSE
sudo zypper install ./sora-ime-*.rpm
```

从源码安装过的话，在仓库目录执行：

```bash
./scripts/update-linux.sh
```

脚本会在工作区干净时把当前 `master` 快进到最新提交，重新编译并覆盖安装。用户词库会保留。如果当前不在 `master`，脚本只重新编译当前目录，不切换分支。

## 卸载

通过包管理器安装时（也可单独卸载 `sora-ime-ja` 以仅移除日语词库数据）：

```bash
sudo apt remove sora-ime      # Ubuntu / Debian（若装有 sora-ime-ja 会一并移除）
sudo dnf remove sora-ime      # Fedora / RHEL
sudo zypper remove sora-ime   # openSUSE
```

从源码安装时：

```bash
./scripts/install-linux.sh --uninstall
```

卸载会移除输入法程序、图标、桌面入口和系统词典，个人用户词库（`user.dict`、`ja_user.dict`）、自定义词典与首选项文件会保留。

## 许可证

本项目源代码与文档采用 **[MIT + NO CLAUDE License (MITNC-1.0)](LICENSE)**（`SPDX-License-Identifier: LicenseRef-MITNC-1.0`，源自 [the-shop/mitnc](https://github.com/the-shop/mitnc)）：除条款中明确排除的 Anthropic, PBC 及其关联方、爬虫与训练/评测管线外，任何个人与组织均可按 MIT 风格免费使用、复制、修改、分发、再许可或商用。

以下来源说明适用于默认的 `dicts/` 目录和常规安装包，不涵盖 `models/` 中的实验性联想权重。

默认预编译词典数据采用**零 GPL / 零 LGPL / 零 CC-BY** 的纯宽松商业闭源友好上游构建（详见 [dicts/THIRD_PARTY_NOTICES.md](dicts/THIRD_PARTY_NOTICES.md)），可直接内嵌（含加密封包）到商业闭源软件与游戏中：
- 中文词典与模型数据（[dicts/README.md](dicts/README.md)）：仅编译自 `Apache-2.0`（Google AOSP PinyinIME、HanLP 1.x、OpenCC、ChineseWebText 2.0、MAP-Neo Matrix、OpenAssistant oasst1/oasst2）、`MIT`（jieba、THUOCL、`yi-bai/ids`、`cnchar`、`pinyin-data`/`phrase-pinyin-data` 纯 MIT/Unihan 子集）、`BSD-2-Clause`（`Chinese-characters-code-table`）与 `Unicode-3.0`（Unihan）。
- 可选日语词典数据包（[packaging/ja/copyright](packaging/ja/copyright)）：编译自 `azooKey/azooKey_dictionary_storage`（`Apache-2.0`）。


