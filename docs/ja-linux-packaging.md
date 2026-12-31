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

- `/usr/share/imecore/ja/{manifest.json,system.jadict,conn.bin,LICENSE.azookey.txt}`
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

可选包 `sora-ime-ja` 只拥有 `/usr/share/imecore/ja/` 与许可证/NOTICE 文档。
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

源码安装使用独立的显式目标：

```bash
./scripts/build-ja-pack.sh --out build/ja-pack
sudo make install-ja     # 安装到 $(DATADIR)/imecore/ja
sudo make uninstall-ja   # 只移除日语数据
```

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
  数据包、再卸载主包。架构无关的数据包只上传一次，发布校验和包含主包与数据包。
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
- Debian 主包与数据包构建成功（最终树以 `SORA_JA_VERIFY_REBUILD=1` 重建后再次
  验证）；在全新 Ubuntu 24.04 容器中验证仅装主包无日语数据、补装数据包后
  文件/许可证存在且依赖为精确版本、单独卸载数据包保留主包与中文数据、再卸载
  主包清理全部。Ubuntu 容器的基础 dpkg 配置会排除文档文件；NOTICE 通过包内容
  清单检查，copyright 文件正常安装。
- `SORA_WITH_JA=0` 只生成 `sora-ime` 主包；提供非固定公开快照的
  `SORA_JA_PACK_DIR` 时打包脚本拒绝继续。
- 源码安装布局：`make test-install` 通过；暂存安装/卸载验证主包卸载保留
  `imecore/ja`，`make install-ja`/`make uninstall-ja` 验证通过。
- 在 Fedora 41 容器中构建出主包与 `sora-ime-ja` noarch RPM；在全新 Fedora 41
  与 openSUSE Tumbleweed 容器中验证仅装主包无日语数据、补装数据包、单独卸载
  数据包保留主包、再卸载主包清理 `/usr/share/imecore` 与包数据库中的目录所有权。
  测试发现未声明 `%dir` 时卸载会留下空的 `imecore/ja` 目录，数据 spec 已补
  `%dir` 并重建验证。Fedora 容器默认启用 `nodocs`，因此 NOTICE 通过
  `rpm -ql sora-ime-ja`（包文件清单）验证；普通桌面安装会将其安装到
  `/usr/share/doc/sora-ime-ja/NOTICE`。

上述验证均在本会话的本地等价环境执行；GitHub Actions 工作流已完成 YAML 与
命令语法校验，但未在远端触发。

## 尚未完成

- 在真实桌面会话（Fcitx5 与 IBus）中通过**安装后的包**完成
  `nihongo → Space → Enter → 日本語`；当前桌面 E2E 使用构建树 + 合成夹具，包测试
  覆盖文件、依赖与卸载生命周期。
- 真实包升级/回滚、错误主包版本拒绝、安装数据后会话继续使用旧快照的原子切换
  验证。当前数据文件由包管理器原地替换，运行时会在下次加载时校验全部哈希；
  尚未实现版本目录的原子切换。
- 上游 azooKey 数据组成/实际引入子表的权利复核、Sora 根许可文本确认与发布签署。
- 真实公开大包在各桌面入口的内存、就绪延迟与长时间运行资源报告。
