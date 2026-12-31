# Sora 日语偏好字段与设置页

日期：2026-12-31。此记录覆盖 M4 的偏好字段与设置页；桌面输入源接线已完成，
见 [ja-linux-fcitx5.md](ja-linux-fcitx5.md) 与 [ja-linux-ibus.md](ja-linux-ibus.md)。

## JSON 字段

`core.Preferences` 新增五个字段，与中文偏好共用 `$XDG_CONFIG_HOME/imecore/preferences.json`：

| 字段 | 默认值 | 语义 |
|---|---:|---|
| `ja_page_size` | 9 | 日语会话每页候选数，范围 1–9 |
| `ja_english` | false | 日语入口初始英文直输；C ABI `ime_desktop_options_t.english` 投影此值 |
| `ja_full_width` | false | 日语入口初始全角状态 |
| `ja_ascii_punctuation` | false | 日语入口初始 ASCII 标点状态 |
| `ja_show_reading` | false | 日语页明细是否随快照返回 |

## 隔离与回退

`LoadPreferences` 先从中分离 `ja_*` 键，再分别解码：

- 中文/共享字段保持原有类型和范围校验；无效时仍按原约定整体回退默认值。
- 任一 `ja_*` 字段类型错误，或日语字段组合非法（如 `ja_english=true` 且共享的两个
  切换快捷键都关闭），**只回退整个日语字段组**，中文/共享字段的合法值继续生效。
  例：`{"fuzzy":false,"ja_page_size":"bad"}` 会保留 `fuzzy=false`，日语字段使用默认值。
- 保存时 `validateAll` 同时校验中文与日语字段；非法日语值不会写入文件。
- `Preferences.ApplyPreferences` 仍只使用中文/共享字段的校验；日语异常不会阻止中文会话应用设置。

## 日语会话应用

`japanese.Session.ApplyPreferences(pageSize, fullWidth, asciiPunct, showReading)`：

- 首次调用记录日语默认值并应用到会话；
- 后续只在该默认值确实变化时重置对应运行时状态；
- 重读未变配置不会覆盖手工的 Shift+Space、Ctrl+.、`SetPageSize` 等临时切换；
- 应用偏好不会重建或重排候选；冻结的 Converted 列表、全局选中索引和页内位置保持；
- 非法页码返回错误且不修改任何状态。

## C ABI 与 C++ wrapper

- `ime_session_load_preferences` 对日语句柄调用上述应用方法，并把
  `english=ja_english`、`show_pinyin=0` 投影到既有的五字段
  `ime_desktop_options_t`；vertical、shift_switch、ctrl_space_switch 仍为共享值。
- `ja_show_reading=true` 后，`ime_session_get_ja_page_v1(..., force_details=0, ...)`
  也会填充与页内候选一一对应的明细。
- `ja_page_size` 等其余字段由设置模块保存并由 C ABI 应用到会话，中文
  `ApplyPreferences` 与中文 `UserDict` 不会因日语字段改变。

## 设置页

`cmd/sora-preferences` 新增“日语”页（在“关于”前），提供：

- 初始输入语言（日语/英文）、字符宽度（半角/全角）、标点（日文标点/ASCII 标点）
- 显示假名读音开关
- 每页候选数滑条（1–9）
- 明确的日本語输入源独立性说明

恢复默认会同时重置这些字段；保存失败时会区分“日语英文启动需保留一种切换快捷键”。

## 验证

```text
go test ./core ./core/japanese
go test -tags capi_jatest ./capi
cd cmd/sora-preferences && go test ./...
```

已覆盖：

- `ja_*` 合法值读取、错误类型回退、非法组合回退和中文隔离
- 未变默认值保留手工切换、默认变化重置、冻结候选不重排、非法页码不改变状态
- 9 个设置页 headless 测试，包括日语页开关/滑条和保存后回读

## 桌面入口接线

- Fcitx5 与 IBus 日语包装器都读取/热重载这些字段并调用
  `ime_session_load_preferences`；`ja_english`、`ja_ascii_punctuation`、
  `ja_full_width`、`ja_page_size`、`ja_show_reading` 均有真实 D-Bus 热重载
  测试与恢复默认测试。
- 两个入口都按语言维护直接英文/偏好加载状态；中文偏好与中日各自的手工切换不被
  对方覆盖。

## 尚未完成

- 发布级安装/升级/回滚与通过已安装包完成的桌面验收；打包与 NOTICE 状态见
  [ja-linux-packaging.md](ja-linux-packaging.md)。
