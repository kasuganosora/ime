# Sora 日语 M4：公开数据包与 Linux 打包

日期：2026-12-31。本记录覆盖可选日语数据包 `sora-ime-ja`、主包双入口文件、
数据构建/许可证声明与 Linux 打包脚本。桌面行为见
[ja-linux-fcitx5.md](ja-linux-fcitx5.md) 和 [ja-linux-ibus.md](ja-linux-ibus.md)。
正式发布前仍需维护者确认上游组成声明与 Sora 自身许可边界；本记录不作法律结论。

## 数据来源与声明

- 固定公开源：`azooKey/azooKey_dictionary_storage`，提交
  `4d418525b090cf49c219819d05a7e3cc2a4346eb`。
- 归档 URL：
  `https://codeload.github.com/azooKey/azooKey_dictionary_storage/tar.gz/4d418525b090cf49c219819d05a7e3cc2a4346eb`；
  SHA-256 `9a4f66c3f4b6a80d59471eb7890209faf49a6c856e7a72c1a6f9b862266aa026`。
- 上游根目录 `LICENSE` 为 Apache License 2.0，`Copyright 2024 Miwa / ensan`。
- [`scripts/build-ja-pack.sh`](../scripts/build-ja-pack.sh) 校验归档 SHA-256 后调用
  [`cmd/ja-dict-compile`](../cmd/ja-dict-compile)，输出：

| 文件 | 字节数 | SHA-256 |
|---|---:|---|
| `system.jadict` | 8,366,957 | `40ad195882fc2d8fd2bb07b4ba273c45aea57da34349561e8f35ccec9d7b954a` |
| `conn.bin` | 1,980,117 | `bd4fa7f7fa5da3d245a0a05ca0d16594a0e414317519d7706248a9f6eb79cd30` |
| `manifest.json` | 3,526 | `d00276399b4de49613cfca8d32639ee438fe9b732734fce9d057f8d729d1837c` |
| `LICENSE.azookey.txt` | 11,342 | `ab6edbdffd2a465a9641f953d7e7a0968a5df6bafcad6792f3f8457cdbe2f395` |

编译器会全量校验 LOUDS trie、词条、连接矩阵与 manifest，并在包内保留上游许可证
副本。当前只读取上述固定公开快照，不读取 `ime-core-private` 或任何私有词典；
相同源码的两次独立编译必须字节一致。

[`packaging/ja/NOTICE`](../packaging/ja/NOTICE) 记录来源、提交、归档哈希和修改说明；
Debian 包另带 [`packaging/ja/copyright`](../packaging/ja/copyright)。实际安装位置为：

- 数据包安装到版本目录
  `/usr/share/imecore/ja/versions/<package-version>/`，内含
  `manifest.json`、`system.jadict`、`conn.bin`、`LICENSE.azookey.txt` 与
  构建时生成的 `SHA256SUMS`；
- 活动符号链接 `/usr/share/imecore/ja/current` 由包的安装脚本在完整性校验后
  原子切换到 `versions/<package-version>`；
- `/usr/share/doc/sora-ime-ja/{NOTICE,copyright}`（Debian；RPM 为 `NOTICE` 与
  `%license` 标记的上游许可证）

## 构建公开数据包

```bash
./scripts/build-ja-pack.sh --out build/ja-pack

# 发布级校验：两次构建字节一致，并运行冻结集 holdout 质量门
./scripts/build-ja-pack.sh \
  --out build/ja-pack \
  --verify-rebuild \
  --quality-gate \
  --quality-report dist/ja-quality-report.json
```

选项与环境：

- `SORA_JA_SOURCE_ARCHIVE=<tar.gz>`：使用本地固定源归档；默认从上面的固定 URL
  下载。`SORA_JA_SOURCE_URL` 可指定镜像，但仍强制校验固定 SHA-256。
- `--verify-rebuild`：第二次编译到独立目录并用 `diff -rq` 要求完全相同。
- `--quality-gate`：对编译出的真实包运行 `sora-ja-quality -gate`，未过门则失败。
- `--quality-report FILE`：与 `--quality-gate` 一起使用时保存 JSON 评测报告。
- 默认输出 `dist/sora-ja-pack`；`DIST_DIR` 可改默认父目录。

输出目录只包含上表四个文件。`build-ja-pack.sh` 不把 `imecore` 版本号写入包；
包版本由 Debian/RPM 打包脚本决定。

## 主包与可选日语数据包

主包 `sora-ime` 拥有 Fcitx5/IBus 二进制、中文词库、首选项程序以及
`sora-ja`（Sora 日本語）入口声明（`sora-ja.conf`、`sora.xml` 内的 `sora-ja`
engine）。主包**不包含** `/usr/share/imecore/ja`。没有数据包时日语入口仍然
可见；包装器在有效焦点显示缺包提示并让按键直通，中文输入保持可用。

可选包 `sora-ime-ja` 只拥有 `/usr/share/imecore/ja/versions/<version>/` 与
许可证/NOTICE 文档；`ja/current` 是由安装脚本维护的活动链接。
两个格式都精确依赖同一版本的主包：

| 格式 | 主包 | 数据包 | 依赖 |
|---|---|---|---|
| Debian | `dist/sora-ime_<debversion>_<arch>.deb` | `dist/sora-ime-ja_<debversion>_all.deb` | `sora-ime (= <debversion>)` |
| RPM | `dist/sora-ime-<rpmversion>-<release>.<arch>.rpm` | `dist/sora-ime-ja-<rpmversion>-<release>.noarch.rpm` | `sora-ime = <rpmversion>-<release>` |

打包入口：

```bash
make deb    # 主包 + 数据包；可设 SKIP_BUILD=1 复用 ./build
make rpm    # 主包 + 数据包；SORA_RPM_USE_DOCKER=1 在 Fedora 41 容器中构建

SORA_WITH_JA=0 make deb          # 只构建主包
SORA_JA_PACK_DIR=/path/to/pack make deb
SORA_JA_VERIFY_REBUILD=1 make deb
```

两个打包脚本在未设置 `SORA_JA_PACK_DIR` 时调用 `build-ja-pack.sh`；使用外部包目录
时会检查四个必需文件、`pack_id=sora-ja-open-azookey-4d418525b090` 与固定归档
SHA-256，拒绝不匹配的包。`SORA_JA_SOURCE_ARCHIVE` 可传给脚本做离线构建。
`SORA_WITH_JA=0` 时不会要求提供包，也不会生成 `sora-ime-ja`。

## 版本化目录与原子切换

- `build-deb.sh` 与 `build-rpm.sh` 在打包时把公开 pack 安装到
  `ja/versions/<package-version>/`，并对 `manifest.json`、`system.jadict`、
  `conn.bin`、`LICENSE.azookey.txt` 生成 `SHA256SUMS`。包版本来自 Debian 的
  `DEB_VERSION` 或 RPM 的 `%{rpm_version}-%{rpm_release}`，因此数据内容变化必须
  伴随包版本变化，不会对同一活动目录做原地覆盖。
- Debian 数据包的 `postinst`（RPM 为 `%post`）在 `configure` 时对
  `SHA256SUMS` 执行 `sha256sum -c` 全量校验。校验失败时保持旧 `current` 不变并
  使安装失败；校验通过后创建临时符号链接并以 `mv -Tf` 原子替换
  `ja/current`。
- Debian `postrm` 仅在 `remove`/`purge` 且 `current` 指向本包版本时删除链接；
  RPM `%postun` 仅在 `$1 = 0` 时做相同清理。升级/降级时旧包的清理脚本不碰
  `current`，由新包的 postinst 完成一次性原子切换；旧版本目录随后由包管理器
  删除。已有引擎进程在加载时已持有内存中的 Runtime 快照，不会因旧目录被删除
  而失效；新进程从切换后的 `current` 加载。
- 包装器默认路径解析按候选目录依次检查 `<dir>/current/manifest.json`，再检查
  旧平铺的 `<dir>/manifest.json`；找不到数据时保留
  `/usr/share/imecore/ja/current`。因此主包先安装、数据包后补装时，下一次激活
  或失败重试即可通过新出现的 `current` 加载，而无需重启引擎进程；旧的平铺目录
  （例如源码 `make install-ja`）仍可被识别。

源码安装使用独立的显式目标：

```bash
./scripts/build-ja-pack.sh --out build/ja-pack
sudo make install-ja     # 安装到 $(DATADIR)/imecore/ja
sudo make uninstall-ja   # 只移除日语数据
```

源码 `install-ja` 仍写入平铺的 `$(DATADIR)/imecore/ja/`；包装器只在没有
`current/` 时使用它。需要版本化布局与原子切换时使用包管理器安装数据包。

主包的 `make uninstall` 只移除主包拥有的文件并尝试 `rmdir` 空目录；存在
`$(DATADIR)/imecore/ja` 时不会递归删除它。Debian/RPM 卸载主包时由包管理器按
依赖关系移除数据包，而不是由主包维护脚本删除数据文件。
`scripts/install-linux.sh --uninstall` 同样保留已安装的日语数据；需要清理时单独
运行 `sudo make uninstall-ja`。

## 安装脚本的输入源注册

[`scripts/install-linux.sh`](../scripts/install-linux.sh) 现在同时注册 `sora` 与
`sora-ja`：

- 新建 Fcitx5 profile 时同时加入两个 `Groups/0/Items`；已有 profile 中缺哪个补哪个。
  旧的 `Name=imecore` / `DefaultIM=imecore` 先迁移为 `sora`，默认输入源仍为中文。
- IBus `preload-engines` 以及 GNOME `input-sources` 同时加入
  `sora`、`sora-ja`，已有其他输入源保持不变；全部已存在时不重复添加。
- `--uninstall` 从 Fcitx5 profile、IBus preload 与 GNOME sources 中移除两者，
  清理相应的 `DefaultIM`，不误删其他输入源。

[`scripts/test-install-linux.sh`](../scripts/test-install-linux.sh) 使用临时
`HOME`/`XDG_CONFIG_HOME` 和假的 `fcitx5`/`gsettings` 验证全新安装、幂等重跑、
旧 `imecore` 迁移、卸载和仅剩 `sora-ja` 的状态；`make test-install` 可本地运行。

## 发布流水线

- [`.github/workflows/linux-ime.yml`](../.github/workflows/linux-ime.yml) 检查
  `sora-ja.conf`、IBus XML 中 `sora-ja`/`Sora 日本語`，运行 `make test-install`，
  并在暂存目录验证 `make install`、`make install-ja`、`make uninstall` 保留日语
  数据、`make uninstall-ja` 只删除日语数据。
- [`.github/workflows/packages.yml`](../.github/workflows/packages.yml) 的
  `build-deb`/`build-rpm` 以 `SORA_JA_VERIFY_REBUILD=1` 构建两种包；新增
  `ja-quality` 作业检查 NOTICE/copyright、两次重建与冻结集质量门并归档 JSON
  报告和 NOTICE。安装冒烟测试覆盖：仅主包无 `imecore/ja`、补装数据包、单独卸载
  数据包、再卸载主包，并校验 `ja/current`、版本目录与 `SHA256SUMS`。架构无关的
  数据包只上传一次，发布校验和包含主包与数据包。
- 同一工作流新增 `desktop-e2e-deb` 作业：在全新 Ubuntu 24.04 容器中安装运行时
  依赖与已构建的 amd64 主包/数据包，执行
  [`packaging/tests/run-installed-deb-e2e.sh`](../packaging/tests/run-installed-deb-e2e.sh)。
  其中
  [`verify-installed-fcitx5-ja.sh`](../packaging/tests/verify-installed-fcitx5-ja.sh)
  使用系统安装的 addon/输入法声明与默认数据目录运行 Fcitx5 日语完整轨迹；
  [`verify-installed-ibus.sh`](../packaging/tests/verify-installed-ibus.sh)
  使用系统安装的 engine/component 与默认数据目录运行 IBus 中文+日语完整回归。
  两个脚本都显式清除构建树相关环境变量、不设置 `SORA_JA_DATA_DIR`，避免把构建树
  或夹具误当成安装包内容。
- 同一作业另起一个干净 Ubuntu 24.04 容器，只安装主包与桌面运行时，运行
  [`packaging/tests/run-installed-deb-ja-package-retry-e2e.sh`](../packaging/tests/run-installed-deb-ja-package-retry-e2e.sh)：
  测试进程在 Fcitx5/IBus 引擎存活时通过 `SORA_JA_RETRY_INSTALL_CMD` 执行 Apt
  补装数据包，要求引擎 D-Bus owner 不变并在同一进程中恢复转换；随后卸载数据包、
  清理 `imecore/ja`，再验证另一个桌面入口。该步骤使用工作流本次构建的当前版本
  包。需要旧、新两套包的生命周期、升级回滚和活跃会话快照测试不在单版本
  `packages.yml` 作业内，脚本见下方验证章节。
- [`.github/workflows/libimecore-sdk.yml`](../.github/workflows/libimecore-sdk.yml)
  显式断言默认 SDK 不包含 `ja`/`system.jadict`/`conn.bin` 等日语数据。
- 仓库 [`.gitattributes`](../.gitattributes) 对 shell、Python、desktop、配置模板
  （`*.in`）与 Debian/RPM 打包文件强制 LF，避免在 Windows/WSL 工作树上构建时
  把 CRLF 带入 `triggers`、`.desktop` 或编译脚本。

## 验证

本轮已执行：

- 使用固定 tarball 重建公开数据包，两次编译字节一致；四个产物哈希与上表一致。
- `build-ja-pack.sh --verify-rebuild --quality-gate --quality-report ...` 已完成：
  两次独立编译字节一致，冻结集 holdout 门 `gate.passed=true`，并生成
  `sora-ja-quality-report-v1` JSON 报告（133,304 字节）。
- Fcitx5/IBus 构建树夹具回归（`make test-fcitx5` 中文/日语正常/缺数据，
  `make test-ibus` 中文/日语正常/缺数据）在改为优先解析 `ja/current` 后全部通过；
  Fcitx5 的 `--missing` 还会在失败后补入夹具，验证同一 Fcitx5 进程的重新激活与
  转换恢复。
- Debian 版本化包在全新 `ubuntu:24.04` 容器中验证：
  - 仅装主包无 `imecore/ja`；补装数据包后 `ja/current -> versions/1.5.0-1`，
    版本目录、许可证与 `SHA256SUMS` 校验通过，postinst 完成原子切换；
  - 单独卸载数据包清理 `imecore/ja` 并保留主包与中文数据；再卸载主包清理
    `/usr/share/imecore`；`NOTICE` 在容器 `dpkg` 文档策略下通过包内容清单验证，
    copyright 正常安装；
  - 已安装包 Fcitx5 日语轨迹与 IBus 中文+日语完整轨迹通过（IBus 冷激活 15–19 ms）。
- 已安装包缺数据补装重试在全新 Ubuntu 24.04 容器中通过（仅主包启动）：
  Fcitx5 与 IBus 分别验证缺数据提示、按键直通和中文隔离；测试进程内部通过 Apt
  安装 `sora-ime-ja`，补装前后 `org.fcitx.Fcitx5` / `org.imecore.IBus` 的 owner
  不变，重新激活后在同一引擎进程中转换为「本」并提交。卸载数据包后
  `imecore/ja` 清理、主包仍可用，再补装并在 IBus 中重复恢复。测试脚本为
  [`packaging/tests/run-installed-deb-ja-package-retry-e2e.sh`](../packaging/tests/run-installed-deb-ja-package-retry-e2e.sh)，
  补装命令由 `SORA_JA_RETRY_INSTALL_CMD` 注入。
- 活跃会话升级快照在全新 Ubuntu 24.04 容器中通过：保持 Fcitx5/IBus 的日语
  preedit 与多候选窗口打开，测试进程内部通过 Apt 将主包和数据包从 1.5.0 升到
  1.5.1。升级后旧 `versions/1.5.0-1` 已被包管理器删除、`ja/current` 指向
  `versions/1.5.1-1`、引擎 owner 不变，原 preedit 和候选列表逐项保持，回车仍提交
  原有选择的「本」。Fcitx5 验证后降级回 1.5.0，再对 IBus 重复同一路径；测试脚本
  为
  [`packaging/tests/run-installed-deb-ja-session-upgrade-e2e.sh`](../packaging/tests/run-installed-deb-ja-session-upgrade-e2e.sh)，
  升级命令由 `SORA_JA_UPGRADE_CMD` 注入。
- Debian `1.5.0 → 1.5.1 → 1.5.0` 升级/回滚：拒绝把 1.5.1 数据包装到 1.5.0 主包
  （`Depends: sora-ime (= 1.5.1-1)` 不满足）；双包升级成功，使用
  `--allow-downgrades` 回滚成功；`ja/current` 依次指向 `versions/1.5.1-1` /
  `versions/1.5.0-1`，旧版本目录被包管理器删除；三个稳定状态均运行已安装包
  Fcitx5 日语与 IBus 中文+日语 E2E 并通过。测试脚本为
  [`packaging/tests/run-deb-upgrade-e2e.sh`](../packaging/tests/run-deb-upgrade-e2e.sh)，
  其中 1.5.1 包仅用于生命周期验证、未提交到源码仓库。
- `SORA_WITH_JA=0` 只生成 `sora-ime` 主包；提供非固定公开快照的
  `SORA_JA_PACK_DIR` 时打包脚本拒绝继续。
- 源码安装布局：`make test-install` 通过；暂存安装/卸载验证主包卸载保留
  `imecore/ja`，`make install-ja`/`make uninstall-ja` 验证通过（源码路径保持平铺，
  包装器继续兼容）。
- 版本化 RPM 1.5.0 主包与 `sora-ime-ja` noarch 包在 Fedora 41 容器中构建成功；
  全新 Fedora 41 与 openSUSE Tumbleweed 容器安装生命周期验证 `ja/current` 指向
  `versions/1.5.0-1`、`sha256sum -c SHA256SUMS` 通过、单独卸载数据包清空
  `imecore/ja`、再卸载主包清理 `/usr/share/imecore` 与库文件；两者均通过。Fedora
  容器 `nodocs` 下 NOTICE 通过 `rpm -ql sora-ime-ja` 验证，普通桌面安装会将其
  安装到 `/usr/share/doc/sora-ime-ja/NOTICE`。
- RPM `1.5.0 → 1.5.1 → 1.5.0` 升级/回滚在全新 Fedora 41 容器中通过：拒绝
  1.5.1 数据包配 1.5.0 主包，`dnf` 升级与降级均成功，`ja/current` 与版本目录
  同步切换，旧版本目录被清理，`SHA256SUMS` 校验通过。测试脚本为
  [`packaging/tests/run-rpm-upgrade-e2e.sh`](../packaging/tests/run-rpm-upgrade-e2e.sh)；
  1.5.1 包仅用于验证、未提交。

上述验证均在本会话的本地等价环境执行；GitHub Actions 工作流已完成 YAML 与
命令语法校验，但未在远端触发。

## 尚未完成

- 已安装包桌面 E2E（含完整轨迹、缺数据补装重试与活跃会话升级快照）目前只自动化
  了 Debian/Ubuntu amd64（全新 Ubuntu 24.04 容器）；RPM 包的桌面 E2E 与 arm64
  的桌面 E2E 尚未自动化，RPM 目前验证文件、依赖、安装/卸载生命周期与升级回滚。
- 上游 azooKey 数据组成/实际引入子表的权利复核、Sora 根许可文本确认与发布签署。
- 真实公开大包在各桌面入口的内存、就绪延迟与长时间运行资源报告。
