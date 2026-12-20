# Sora

Sora 是一套可以直接安装使用的中文拼音输入法。Linux 上支持 Fcitx5 和 IBus。仓库已经带好编译完成的开源词典，安装后就能打字，不必再下载词库或重新训练。

在输入法列表里，Fcitx5 和 IBus 显示的名字都是 **Sora**。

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
  libfcitx5core-dev extra-cmake-modules fcitx5
```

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

切换到 Sora 后，直接输入拼音即可，例如 `nihao`，再按空格上屏「你好」。也可以用简拼或简拼加全拼混输：`bjdx` 上屏「北京大学」，`wcnm` 上屏「我操你妈」或「我草泥马」，`srf`、`sruf`、`shrfa` 都可以上屏「输入法」，`zhly` 或 `zly` 可以上屏「张靓颖」。如果按键出错，例如把 `shenzhenshi` 打成 `shenzhendi`，或把 `shenme` 打成 `shenem`、把 `diannao` 打成 `dianao`，按原样读音的候选仍排在前面，纠正后的「深圳市」「什么」「电脑」会出现在后续候选里。

## 按键

| 按键 | 作用 |
|------|------|
| `a`-`z` | 输入拼音 |
| `'` | 分隔音节 |
| 空格 | 选择当前页第一个候选 |
| `1`-`9` | 选择当前页对应候选 |
| `-` / `=` | 上一页 / 下一页 |
| `Page Up` / `Page Down` | 上一页 / 下一页 |
| `Backspace` | 删除上一个拼音字母 |
| `Enter` | 上屏当前拼音原文 |
| `Esc` | 取消当前输入 |
| `Ctrl`+空格 | 在直接输入和拼音输入之间切换 |

密码框会直接输入，按键原样交给应用。离开密码框后，恢复切换前的拼音或直接输入状态。当前没有输入框焦点时，例如游戏里按 `WASD`，按键直接交给应用，不会进入拼音输入。

选中词语的一部分后，可以继续输入剩下的拼音。词语用空格上屏后，本次输入结束，不会继续弹出联想，因此不用再按退格取消。焦点回到已有文字的输入框时，仍可按光标前文给出联想。

## 用户词库

选过的词会记到用户词库。默认路径是 `$XDG_DATA_HOME/imecore/user.dict`，未设置时是 `~/.local/share/imecore/user.dict`。可以用 `IMECORE_USER_DICT` 改这个路径。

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
