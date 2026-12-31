# Sora 日语 M4：IBus 日语输入源

日期：2026-12-31。本轮在既有 `org.imecore.IBus` 组件中加入 `sora-ja`
（Sora 日本語）engine，与 Fcitx5 共用同一套 C ABI 日语会话；IBus 中文入口及其
回归保持不变。Fcitx5 的记录见 [ja-linux-fcitx5.md](ja-linux-fcitx5.md)。

## 注册与数据目录

- [`wrappers/ibus/main.c`](../wrappers/ibus/main.c) 的 `create_engine` 只接受
  `sora` 与 `sora-ja`，继续保留 `has-focus-id`；两个 engine 共享同一个服务名、
  同一份 XML 与工厂。
- [`wrappers/ibus/imecore.xml.in`](../wrappers/ibus/imecore.xml.in) 在原
  `org.imecore.IBus` 组件内新增 `sora-ja`：`language=ja`、`symbol=日`、
  `longname=Sora 日本語`、`icon_prop_key=InputMode`，`setup` 指向共用的
  `sora-preferences`。IBus XML 由既有 CMake/Makefile 安装，不增加独立文件。
- 日语数据目录在每次启动或重试加载时动态解析：
  1. `SORA_JA_DATA_DIR`（显式指定；失败不会拼用其他目录）；
  2. 依次检查 `/usr/share/imecore/ja`、`/usr/local/share/imecore/ja`、
     `$XDG_DATA_HOME/imecore/ja`（或 `$HOME/.local/share/imecore/ja`）：优先使用
     其中 `current/manifest.json` 存在的 `<dir>/current`，否则使用该目录本身的
     `manifest.json`（兼容旧的平铺安装）；
  3. 都没有时保留 `/usr/share/imecore/ja/current`，加载失败并在有效焦点给出提示。
     数据包安装到版本目录并原子切换 `ja/current` 后，下次激活/重试会使用新包；
     已加载的会话继续持有旧快照。
- 测试使用合成夹具
  [`capi/tests/fixtures/ja-synthetic`](../capi/tests/fixtures/ja-synthetic/)；
  [`verify_ibus.sh`](../wrappers/ibus/verify_ibus.sh) 的 `--missing` 模式把
  `SORA_JA_DATA_DIR` 指向测试运行时的缺失目录。

## 实现

### 实例语言与统一会话

- `_init` 只初始化与语言无关的字段。`constructed` 调用父类实现后，用
  `ibus_engine_get_name()` 读取 engine-name 并固定实例语言，再构造属性列表并
  登记实例。日语属性没有 `TradMode`，状态文字和设置项使用日语；每个 IBus
  engine 实例固定一种语言。
- `ensure_session` 是唯一的会话创建入口，按实例语言和就绪状态幂等创建。`_init`
  不再建会话；`constructed`、中文词典发布完成后的
  `take_and_publish_loaded_engine`、`enable` 与焦点路径都走它，覆盖“先有实例后
  有引擎”和相反顺序。
- `dict_ready()` 仍只表示共享的 `g_engine` 有效；新增 `ja_ready()` 和
  `language_ready()` 区分日语 `READY` 与中文词典就绪。`new_language(...,
  IME_LANGUAGE_JA)` 只在日语就绪后调用，绝不以中文会话替代日语会话。
- `g_direct`、`options`、`g_options_loaded` 增加独立日语组；实例的焦点、客户端、
  用途/隐私 hints、前文缓存、等待 Shift 与候选 UI 代次仍按实例维护。中文与日语
  engine 实例的会话、模式及加载状态互不覆盖。

### 异步加载、提示与直通

- 仅当日语 engine 被构造、激活或聚焦，且共享中文 `g_engine` 已加载时，才开始
  `ime_engine_load_japanese`。实际加载在 `GThread` 中执行，完成结果通过
  `g_idle_add` 回到主循环；主线程不等待磁盘或全量校验。
- 加载状态为 `Unloaded → Loading → Ready / Failed → Closed`，由互斥量保护；
  并发请求合并。`Failed` 在下次日语激活或构造时重试，成功/失败都发布到所有
  存活日语实例。线程创建失败也进入 `Failed`。
- 加载中显示 `Sora 日本語: 辞書を読み込み中…`，失败显示
  `Sora 日本語: 辞書を読み込めません（日本語データを確認してください）`；模式
  属性显示加载中/読み込み失敗，并在未就绪时隐藏 preedit 与 lookup。这些提示在
  日语会话为空、未 composing 的前置分支之前给出；旁路字段和无有效文本焦点不
  显示提示。未就绪时按键一律交还宿主，不消费、不积压、不回放。
- 未就绪期间已直通的字母/数字会记录实例级 `ja_passthrough` latch；加载完成后
  继续直通该 ASCII 词直到分隔符、失焦、reset、显式切英或切源。只有新开始的组合
  才接管。焦点变化和进入直英模式会清除 latch。
- teardown 先置 `Closed`、移除待发布的 idle 回调并 join 工作线程，再释放数据
  目录；晚到结果不会发布。测试用缺失数据触发真实失败，并验证了重激活重试。

### 按键、焦点与旁路

- 日语使用独立 options/direct；单按 Shift 与 Ctrl+Space 切换日英（Ctrl+Space
  提交当前日语选择一次），不会修改中文入口的直接英文状态。使用日语
  `ime_session_load_preferences` 投影的 `ja_english` 初始化直接英文。
- 小键盘 Enter/Space/Tab、方向、翻页、Home/End/Delete 与数字键归一化为日本
  核心认识的 keysym。
- 日语路径跳过中文的 Ctrl/CapsLock 特例、前文采集和 `syncContext`；不调用
  `ibus_engine_get_surrounding_text`，`set_surrounding_text` 对日语只保留焦点
  验证和聚焦确认。中文自定义词典热重载只对中文实例重放 `set_input`。
- `FocusOut`、`disable`、reset 只取消当前组合并清 UI/latch，不提交；IBus 通过
  `SetEngine` 切源同样经 `disable/focus_out` 走取消路径。保留异步焦点检查的
  弱引用、`focus_serial` 与 `focus` 代次校验。密码、PIN 等既有旁路字段在加载
  与就绪路径上都不接管按键、不显示提示、不产生 preedit。

### 候选 UI、代次与偏好

- `ime_session_get_ja_page_v1` 是日语 UI 的唯一页面来源：每帧取一次快照，渲染
  带下划线的 preedit、UTF-8 光标（由字节偏移经 `g_utf8_strlen` 转换）、aux 提示
  与页码、整页 lookup 候选及页内高亮。`ja_show_reading` 时使用同一快照的
  `details[i].reading`，显示为 `表記 (読み)`。日语不调用
  `candidate_pinned`/`candidate_reading`；旧状态接口仅中文继续使用。
- 实例记录 `ui_visible`、`ui_generation`、`ui_candidate_count`。日语翻页、光标
  和候选点击回调先核对聚焦、直英状态、会话 composing 与当前页代次；失焦或已
  关闭的表直接忽略，索引越界或不可见时忽略。失焦、切源、加载失败、进入直英或
  旁路时清理 lookup table 与 preedit。
- 日语偏好通过 `ime_session_load_preferences` 加载到日语会话；inotify 热重载
  按语言分别记录已应用状态，不覆盖中文偏好或临时切换。已验证
  `ja_english`、`ja_ascii_punctuation`、`ja_full_width`、`ja_page_size=2`、
  `ja_show_reading` 的生效及恢复。
- 日语模式下隐藏简繁属性；`PunctMode`/`WidthMode`/`InputMode` 使用日语标签，
  `Setup` 与中文入口共用。

## 验证

在一次性 Ubuntu 24.04 容器（IBus 1.5.29、Go 1.25.0，真实 `ibus-daemon`、输入
上下文与 PanelService mock）中运行，不需要 X11/Wayland 显示：

```text
make ibus
make test-ibus   # 中文完整回归 + 日语正常轨迹 + 日语缺数据轨迹
```

`make test-ibus` 执行 [`verify_ibus.sh`](../wrappers/ibus/verify_ibus.sh) 两次：
默认模式与 `--missing`。本轮真实环境通过：

- 原有中文 IBus 完整轨迹（中文候选、分页/选择、焦点、TTL、偏好热重载、自定义
  词典、用户词典回归）保持通过；
- `sora-ja` engine 元数据（`ja`、`日`、`InputMode`、图标），状态属性无
  `TradMode`；
- `nihongo → 日本語`（Space + Return）、候选表 `candidate_clicked`、原始 Enter
  `hon → ほん`、Escape、小键盘 Space/Enter `hon → 本`；
- 候选打开时失焦：无提交、lookup/preedit 清空，随后的过期面板翻页/点击不产生
  输出；重新聚焦后可继续输入；
- 中日互切：`sora-ja` 与 `sora` 在同一 input context 上各自转换；带活跃日语
  候选直接切换 engine 时取消而非提交，过期点击不泄漏到中文 engine；
- 日语 `ja_english`、`ja_ascii_punctuation`、`ja_full_width`、`ja_page_size=2`、
  `ja_show_reading` 的热重载及恢复默认；`PASSWORD` 字段旁路；
- `--missing`：失败状态与 aux 提示、无 `TradMode`、测试键直通且无
  preedit/lookup、中文在日语失败时仍可完成 `zhongguo → 中国`；在运行时补入
  夹具并重新激活 `sora-ja` 后，同一进程内重试成功并完成 `hon → 本`。
- 已安装包场景（Ubuntu 24.04 amd64）通过：仅主包启动后由 Apt 补装数据包，
  `org.imecore.IBus` 的 engine owner 在补装前后不变，同一 engine 进程重新激活
  并完成 `hon → 本`；升级期间活跃 preedit、候选列表及提交结果保持。详见
  [ja-linux-packaging.md](ja-linux-packaging.md)。

同步运行 Fcitx5 的 `make test-fcitx5`（中文 + 日语正常 + 日语缺数据/补入夹具重试）
保持通过。

## 尚未完成

- 尚无带真实延迟的大包/慢盘测试来覆盖“加载中”提示与 ASCII latch 的时序；当前
  自动测试覆盖失败提示、失败重试和未就绪按键直通。加载线程关闭/晚到回调的
  压力测试也待补。
- 已安装包真实桌面轨迹、缺数据补装重试、升级/回滚与活跃会话快照已在
  Debian/Ubuntu amd64 验证；RPM 包与 arm64 的已安装包桌面 E2E 尚未自动化
  （RPM 已覆盖文件、依赖、生命周期与升级回滚），真实公开大包在 IBus 下的内存/
  就绪延迟仍未测，见 [ja-linux-packaging.md](ja-linux-packaging.md)。
