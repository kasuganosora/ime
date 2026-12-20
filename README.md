# Sora

Sora 是一套可以直接安装使用的中文拼音输入法。Linux 上支持 Fcitx5 和 IBus。仓库已经带好编译完成的开源词典，安装后就能打字，不必再下载词库或重新训练。

在输入法列表中切换到 **Sora**，输入 `nihao`，按空格上屏「你好」。也可以按 `1`–`9` 直接选中当前页的候选词。

![在 IBus 中输入 nihao，第一页显示 9 个候选词，首选为「你好」](docs/images/input.png)

本文的候选栏截图来自 IBus。不同桌面的外观可能略有差异，候选顺序也会随个人选词习惯变化。

## 安装

在仓库根目录执行：

```bash
git clone https://github.com/kasuganosora/ime.git
cd ime
./scripts/install-linux.sh
```

脚本会安装编译依赖和 Fcitx5、IBus，编译输入法，再装到系统目录。默认前缀是 `/usr`，需要时会调用 `sudo`。

也可以手动安装。Ubuntu / Debian 先装依赖：

```bash
sudo apt-get install -y --no-install-recommends \
  build-essential cmake pkg-config golang-go \
  libibus-1.0-dev ibus \
  libx11-6 xwayland libvulkan1 mesa-vulkan-drivers libfreetype6 fonts-noto-cjk \
  libfcitx5core-dev extra-cmake-modules fcitx5
```

核心库使用 Go 1.21 或更高版本。首选项窗口使用独立的 Go 模块，需要 Go 1.25 或更高版本。Go 1.21 起，默认的 `GOTOOLCHAIN=auto` 可在首次构建时下载所需工具链。窗口使用 X11 或 XWayland 和 Vulkan，也可使用 Mesa 软件渲染。

然后编译并安装：

```bash
make linux
sudo make install
sudo ldconfig
```

## 启用

安装脚本会尽量把 Sora 加进当前用户的输入法列表。如果切换列表里还没有它：

1. Fcitx5：重启 Fcitx5，打开 `fcitx5-configtool`，添加 **Sora**。
2. IBus：执行 `ibus restart`，打开 `ibus-setup`，添加 **Sora**。

切换到 Sora 后，还可以试试简拼和混拼。例如 `bjdx` 可以输入「北京大学」，`srf`、`sruf`、`shrfa` 都可以输入「输入法」，`zhly` 或 `zly` 可以输入「张靓颖」，`wcnm` 可以输入「我操你妈」或「我草泥马」。

## 首选项

在 Ubuntu 上打开 `ibus-setup`，在「输入法」中选中 Sora 后点击「首选项」。也可以从应用列表打开 **Sora 首选项**，或运行 `sora-preferences`。在源码目录可以用 `make preferences && ./build/sora-preferences` 单独运行窗口。

<p align="center">
  <a href="docs/images/preferences-general.png"><img src="docs/images/preferences-general.png" width="400" alt="常规设置，可调节输入语言、简繁体和每页候选数"></a>
  <a href="docs/images/preferences-fuzzy.png"><img src="docs/images/preferences-fuzzy.png" width="400" alt="模糊音设置，展示 z / zh、in / ing 等常用读音匹配"></a>
</p>

- 「常规」可选初始中英文、全半角、标点、简繁体、候选排列方向和拼音标注。默认每页 9 个候选，可调为 1 到 9 个。实际方向取决于桌面候选面板是否支持。
- 「拼音模式」和「模糊音」可分别调整简拼、键盘纠错和近音匹配。「词典」控制智能排序与下一词联想，也可以选择在同类候选中优先显示匹配拼音较长的词。
- 「用户数据」可暂停学习、分段组词或前后词搭配记录。「常规」中的动态排序控制是否使用学习记录，关闭后仍保留手动置顶。
- 「快捷键」可单独开关 Shift 和 Ctrl+空格。系统或应用占用的快捷键可能不会传给输入法。

点击「保存」后，回到输入框即可应用。IBus 和 Fcitx5 共用 `${XDG_CONFIG_HOME:-~/.config}/imecore/preferences.json`。点击「恢复默认」后需要保存，已有用户词库会保留。繁体模式只转换显示和上屏文字，简繁体共享学习记录。

## 纠错行为

如果把 `nihao` 打成了 `nihaoo`，可以直接从候选栏选「你好」。按下图中的 `2` 即可上屏，不会留下多余的 `o`。

![输入 nihaoo 后，第二项「你好」已高亮，第一项仍是「你好哦」](docs/images/correction.png)

类似地，输入 `shenzhendi`、`shenem` 或 `dianao` 时，也可以在候选中找到「深圳市」「什么」或「电脑」。

- 模糊音和固定拼写规则由 `EnableFuzzy` / `ime_config_t.enable_fuzzy` 控制；键盘错键（邻键替换、相邻字母颠倒、多按、漏按）由独立的 Go 配置 `EnableTypoCorrection` 控制。C 接口保持 `ime_config_t` 的 v1 布局，通过 `ime_engine_set_correction(eng, enable_typo_correction, prefer_correction)` 设置这两项纠错策略。两者默认都开启，关闭模糊音不会再连带关闭键盘纠错。
- 默认（`PreferCorrection=false`）保留有效的原样首选，高置信键盘纠错会按整句路径分清进前面的候选，而不再一律排到正常候选之后。原样完全不可切分时，纠错候选可以直接成为首选。
- 设置 Go 配置 `PreferCorrection=true`（命令行 `imecore-cli -prefer-correction`，或 C 的 `ime_engine_set_correction` 第三参数为 1）后，有足够路径分优势的多字整句纠错可以超过有效的原样首选；单字偶然成词、简拼和混拼首选不会被自动压过。
- `MaxCandidates` / `max_candidates` 是严格上限，返回的 `Score` 随排名递减。命令行可用 `-no-typo` 单独关闭键盘纠错、用 `-no-fuzzy` 关闭模糊音。

相邻字母颠倒也能在句尾或分音符附近纠正。例如 `ni'hoa` 可以选「你好」，`woxiangchifna` 首选「我想吃饭」。键盘纠错保留手动输入的分音符。预编辑区保留实际按键，便于继续修改。

## 按键

| 按键 | 作用 |
|------|------|
| `a`-`z` | 输入拼音 |
| `'` | 分隔音节 |
| 空格 | 上屏高亮候选，默认是当前页第一项。没有候选时上屏原文 |
| `1`–`9` | 选择当前页对应的候选。默认每页最多 9 项，候选不足时只显示实际数量 |
| ↑ / ↓ | 移动高亮，跨页时自动翻页 |
| Ctrl+↑ | 按高亮候选的完整拼音置顶，候选旁显示 ★ |
| Ctrl+↓ | 取消置顶，保留实际选词记录 |
| Ctrl+Delete | 删除高亮词在当前读音下的学习记录、搭配和置顶状态 |
| `-` / `=`、Page Up / Page Down | 上一页 / 下一页 |
| Tab / Shift+Tab | 下一页 / 上一页 |
| ← / →、Home / End | 在待转换拼音中移动光标、跳到开头或末尾 |
| Backspace / Delete | 删除光标前 / 后的按键。光标在开头时，退格可撤销上一次部分选词 |
| Enter / 小键盘回车 | 上屏已选前缀和剩余拼音原文 |
| Esc | 取消输入或关闭联想 |
| 单按 Shift 或 Ctrl+空格 | 切换中英文。切到英文前会先上屏未完成的原文 |
| Ctrl+句点 | 切换中英文标点 |
| Shift+空格 | 切换半角与全角。拼音字母仍用于组词，数字选词优先 |

### 编辑和标点

输入 `niho`，按一次 ←，补上 `a`，再按逗号，可直接上屏「你好，」。中文标点包括「，。！？；：」「（）【】《》」和成对的单双引号。反斜杠输入顿号，`^` 输入省略号，`_` 输入破折号。半角模式在数字后保留小数点。

半角模式下，大写开头的英文单词可直接输入，空格后恢复拼音。输入 `https:`、`http:`、`www.` 或字母后接 `@` 时，前面的字母按原文上屏，后面的地址在空格前直接交给应用。临时英文和地址不作为中文词条学习。

### 选词和联想

部分选词后可继续编辑剩余拼音。完整选词后本次输入结束，不弹出联想。再次聚焦有中文前文的输入框时，Sora 会根据光标前的词语给出联想。下图中，光标在「北京」之后，按 `3` 选「大学」就能补全「北京大学」。

![重新聚焦后，候选栏显示「联想 1/3」，第三项「大学」已高亮](docs/images/association.png)

常用词在已有联想中获得加权，曾在相同前词后选过的词也可以进入候选。空前文、空白或标点结尾会清除旧联想。只显示联想时，退格、删除、回车和左右移动仍交给应用。

密码框和没有输入焦点的窗口直接接收按键。离开密码框后恢复原来的中英文模式。

## 开发验证

`make test` 运行 Go 静态检查、竞态测试、C 和 C++ 接口测试及命令行示例。`make linux` 构建两个 Linux 前端。`make test-ibus` 额外需要 IBus、D-Bus、Python 3 和 IBus 的 GObject 内省绑定（Debian 上为 `ibus dbus-daemon python3-gi gir1.2-ibus-1.0`）。测试会在独立会话中启动引擎，等待词典加载完成，再验证实际输入和焦点切换。测试使用临时用户词库。

## 用户词库

### 选词和排序

完整上屏时，输入法按词和读音记录选词次数。分段选词会学成整词。原文上屏、取消和单纯置顶不会增加次数。累计次数单独保存，参与排序的词频权重每 30 天减半。最近选过的词在 10 分钟内有额外加权，随时间和后续选词逐渐减弱。

如果应用提供光标前文，输入法会用分词后的上一词学习搭配，影响同音词排序和下一词联想。每条读音最多保留 8 个前词，每个前词限 8 个汉字。词库会在本机以明文保存词条、拼音、使用时间、次数和前词等信息，不写入应用名或整段输入框内容。

### 管理候选

用 ↑ / ↓ 高亮覆盖当前拼音的候选，再按 Ctrl+↑ 置顶。例如输入 `shijian`，将「实践」置顶后，它会移到第一位，旁边显示 ★。

![输入 shijian 后，「实践 ★」排在「时间」和「事件」之前](docs/images/pin.png)

按 Ctrl+↓ 取消置顶，按 Ctrl+Delete 删除高亮词的学习记录。操作会刷新候选，保留待转换的拼音。每组全拼可置顶一个词，改置顶其他词会替换原来的置顶。删除学习记录后，系统词典中的同名词仍可能出现。

IBus 和 Fcitx5 默认保留 50,000 条词和读音组合。可在启动输入法前设置环境变量 `IMECORE_USER_CAPACITY` 为正整数。达到上限后会优先淘汰较久未选、词频较低的记录，同等词频下按最近最少使用（LRU）淘汰。置顶词占用容量且受保护。全部名额都被置顶词占用时，需取消部分置顶或提高上限才能学习新词。

### 本地保存

默认路径是 `$XDG_DATA_HOME/imecore/user.dict`，未设置时是 `~/.local/share/imecore/user.dict`。用 `IMECORE_USER_DICT` 可以改路径。旧版三列 TSV 词库会在首次保存变动时升级。需要回退旧版时，请提前备份。

每 30 秒检查一次变动。新建和迁移时写完整快照，后续只追加有变化的记录。每累计 64 批增量后会在下次写入时合并，正常退出也会合并并保存剩余变动。进程异常终止时，最近一次保存之后的选词可能丢失。Linux 上同一词库同时只允许一个自动保存进程，后启动的前端会提示并仅在内存中学习。

也可以在命令行使用独立词库。运行 `build/imecore-cli -interactive -userdict ./my.dict -user-capacity 5000`，输入拼音后用 `:pin 2` 置顶本页第二项，用 `:unpin 1` 取消第一项的置顶，或用 `:delete 1` 删除第一项的学习记录。输入 `:q` 退出。

## 更新

已经安装过的话，在仓库目录执行：

```bash
./scripts/update-linux.sh
```

脚本会在工作区干净时把当前 `master` 快进到最新提交，重新编译并覆盖安装。用户词库会保留。如果当前不在 `master`，脚本只重新编译当前目录，不切换分支。

## 卸载

```bash
./scripts/install-linux.sh --uninstall
```

卸载会去掉输入法程序和系统词典，用户词库会保留。
