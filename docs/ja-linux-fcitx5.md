# Sora 日语 M4：Fcitx5 日语输入源

日期：2026-12-31。本轮在 Linux Fcitx5 上接入 `sora-ja`（Sora 日本語）输入源；
IBus 日语入口也已接入，见 [ja-linux-ibus.md](ja-linux-ibus.md)。本记录说明
Fcitx5 侧已完成的行为、真实 D-Bus 验证与剩余缺口。

## 注册与数据目录

- [`wrappers/linux/imecore-ja.conf.in`](../wrappers/linux/imecore-ja.conf.in)
  生成 `sora-ja.conf`：`Name=Sora 日本語`、`Label=日`、`LangCode=ja`、
  `Addon=imecore`、`Configurable=True`；与中文 `sora.conf` 共享同一个 addon、
  库和设置进程。
- CMake 安装 `sora-ja.conf` 到 `$(DATADIR)/fcitx5/inputmethod/`；`make uninstall`
  和 RPM 文件清单同步包含它。
- 日语数据目录在每次启动或重试加载时动态解析：
  1. 启动环境 `SORA_JA_DATA_DIR`（显式指定；失败不拼用其他目录）；
  2. 依次检查 `/usr/share/imecore/ja`、`/usr/local/share/imecore/ja`、
     `$XDG_DATA_HOME/imecore/ja`（或 `$HOME/.local/share/imecore/ja`）：优先使用
     其中 `current/manifest.json` 存在的 `<dir>/current`，否则使用该目录本身的
     `manifest.json`（兼容旧的平铺安装）；
  3. 都没有时保留 `/usr/share/imecore/ja/current`，加载失败并在有效焦点给出提示。
     数据包安装到版本目录并原子切换 `ja/current` 后，下次激活/重试会使用新包；
     已加载的会话继续持有旧快照。
- 测试使用现有的
  [`capi/tests/fixtures/ja-synthetic`](../capi/tests/fixtures/ja-synthetic/)
  小夹具，不依赖真实公开大包或私有数据。

## 实现

### 语言与会话

- `ImeCoreState` 始终持有中文会话，日语会话首次需要时用
  `ime_engine_new_language(..., IME_LANGUAGE_JA)` 创建；`copyTo` 只复制对应
  已存在会话的模式，不复制输入、不创建日语会话、不触发生效加载。
- `isActiveOn` 仍只判断 addon 引擎指针；每个入口和 UI 回调另用当前
  `InputMethodEntry` 的 unique name / language code 判断语言。中文路径和
  日语路径共享同一个引擎实例，但会话、直接英文状态、显示选项和偏好加载状态
  各自独立。
- 日语不收集前文、不调用中文 `set_input` 重放；中文自定义词典热重载只刷新中文
  会话。`ime_session_get_ja_page_v1` 是日语 UI 的唯一页面快照来源。

### 异步加载与提示

- `ime_engine_load_japanese` 只在日语输入源被激活、聚焦或收到键时才在
  `std::thread` 中调用；主线程不等待磁盘或全量校验。状态为
  `Unloaded → Loading → Ready / Failed → Closed`，并发请求合并；`Failed` 在下次
  日语激活时重试，成功或失败都通过非阻塞 pipe 通知 Fcitx5 事件循环。
- 加载中显示 `Sora 日本語: 辞書を読み込み中…`，失败显示
  `Sora 日本語: 辞書を読み込めません（日本語データを確認してください）`，失败
  输入框直通且不产生 preedit。密码、数字、电话、邮箱、禁用字段等旁路字段不显示
  提示，也不把键交给日语会话。
- 若加载/失败期间已有连续 ASCII 字母数字直通，记录 per-context latch；加载完成后
  继续直通当前 ASCII 词，直到分隔符或焦点变化，只有新的组合才接管。焦点离开、
  reset 或切换入口会清除该状态。
- 析构时先置 Closed、注销事件回调并回收工作线程，再关闭引擎；晚到结果不会发布。
  工作线程创建失败时也进入 Failed 并走同一提示路径。

### 按键与焦点

- 日语使用独立 `direct`/`options`/`optionsLoaded` 状态，初始直接英文来自
  `ime_session_load_preferences` 投影的 `ja_english`；Shift 单按和 Ctrl+Space
  可切换日英，Shift+Space/Ctrl+. 由日语核心处理并同步状态。
- 小键盘 Enter/Space/Tab、方向键、翻页、Home/End/Delete 及数字归一化为日语核心
  认识的 keysym。
- 显式切源（Fcitx5 的 Trigger/AltTrigger/Deactivate/Activate/Enumerate/
  GroupChange/Other，含 D-Bus `SetCurrentIM`）在焦点仍有效且非旁路字段时向旧日语
  会话发送一次 Return 提交当前选择；`CapabilityChanged` 等进入密码字段的切换只取消。
  焦点丢失、reset 只重置会话，不提交。
- 中文原有的中文直通、caps-lock、回车提交与快捷键分支保持原行为；控件状态只更新
  当前入口的状态标签。

### UI 与偏好

- 日语 preedit 使用客户端 preedit（支持和下划线、字节光标），候选使用
  `JapanesePage.state`（页内候选）与 `highlighted`；`ja_show_reading` 打开时
  `JapanesePage.details` 与页候选一一对应，显示形式为 `表記 (読み)`，不使用中文
  `candidate_pinned`/`candidate_reading` 额外查询。
- 候选列表记录原语言与日语 snapshot `generation`；点击、翻页和光标移动前核对
  当前语言/会话/代次，过期的 Kimpanel 或客户端回调直接丢弃。
- 状态标签：日语模式为 `日`/`英`，标点 `、。`/`,.`，宽度 `全`/`半`，隐藏简繁
  动作（中文恢复显示）；设置动作共享。状态动作回调按当前语言选择会话，日语加载
  未就绪时模式动作不创建会话。
- 日语会话创建时调用 `ime_session_load_preferences`；偏好 inotify 热重载对已有
  中日会话分别调用同一接口。Fcitx5 已验证 `ja_english`、`ja_ascii_punctuation`、
  `ja_full_width`、`ja_page_size`、`ja_show_reading` 的实时生效与恢复默认；
  中文偏好和中文输入行为不受影响。

## 验证

在一次性 Ubuntu 24.04 容器中安装 Fcitx5 5.1.7、IBus 1.5.29、glib/ibus/fcitx5
开发包、Go 1.25.0；通过 D-Bus 会话、真实 `fcitx5` 进程和 Kimpanel mock 运行，
不需要 X11/Wayland 显示：

```text
make fcitx5
make test-fcitx5   # 中文 + 日语正常 + 日语缺数据/补入夹具重试
make test-ibus     # IBus 中文回归 + 日语正常/缺数据脚本
```

本轮真实环境通过：

- 中文 Fcitx5 完整原有轨迹（候选、分页、选择、TTL、偏好热重载、
  custom dict、用户词典、焦点/旁路、Toggle、客户端 UI 等）；
- 日语入口元数据（`sora-ja`、`Sora 日本語`、`日`、`ja`、可配置）、状态标签；
- `SORA_JA_DATA_DIR` 夹具加载后的 `nihongo → 日本語`、原始 Enter、Escape、
  候选 Kimpanel 点击、小键盘 Space/Enter、`hon → 本`；
- 同一 IC 内中文与日语会话互不干扰、显式切源提交一次、焦点离开取消、重新聚焦、
  密码字段旁路；
- 日语偏好热重载（英文、ASCII 标点、全角、每页 2 项、显示读音）及恢复；
- 缺失日语数据时的失败 aux 提示、键直通、无 preedit；补入夹具后同一 Fcitx5
  进程重新激活并完成 `hon → 本`，失败期间中文仍能完成 `nihao → 你好`；
- 已安装包场景（Ubuntu 24.04 amd64）通过：仅主包启动后由 Apt 补装数据包、
  引擎进程 owner 不变并在同一进程恢复；活跃 preedit/候选快照在数据包升级并删除
  旧版本目录后保持，详见 [ja-linux-packaging.md](ja-linux-packaging.md)；
- 现有 IBus 中文完整回归；IBus 日语入口的实现与验证见
  [ja-linux-ibus.md](ja-linux-ibus.md)。

## 尚未完成

- 已安装包真实桌面轨迹、缺数据补装重试、升级/回滚和活跃会话快照已在
  Debian/Ubuntu amd64 验证；RPM 包与 arm64 的已安装包桌面 E2E 尚未自动化
  （RPM 已覆盖文件、依赖、生命周期与升级回滚），见
  [ja-linux-packaging.md](ja-linux-packaging.md)；
- 慢盘/冷缓存下连续 ASCII latch 的真实文件延迟测试（Fcitx5 与 IBus 均待补）、
  fcitx5-configtool ExternalOption 验证、候选过期回调的 UI 级压力测试仍待补；
- 真实公开 azooKey 大包在 Fcitx5 中的内存/就绪延迟与跨进程资源验收尚未进行。
