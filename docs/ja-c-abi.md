# Sora 日语 C ABI 与 C++ wrapper 验证记录

日期：2026-12-31。此记录覆盖 M3 的 C ABI 接入与兼容验证；Fcitx5 与 IBus 日语
入口、可选数据包与 Debian/RPM 打包脚本均已接入，正式发布验收仍未完成（见
[ja-linux-fcitx5.md](ja-linux-fcitx5.md)、[ja-linux-ibus.md](ja-linux-ibus.md)、
[ja-linux-packaging.md](ja-linux-packaging.md)）。

## 新增 C 符号与布局

ABI 主版本保持 `1`，库版本提升到 `1.5.0`。既有结构体、函数签名、符号和
`ime_session_new(eng)` 的中文默认行为未改；新增符号需要 `libimecore >= 1.5.0`。

- `ime_language_t`：`IME_LANGUAGE_ZH_HANS=0`、`IME_LANGUAGE_JA=1`
- `ime_ja_detail_v1_t`：读音、int64 成本、`has_cost`、`segment_count`、`unlisted`、`spelling_corrected`
- `ime_ja_page_v1_t`：内嵌 `ime_session_state_t`、光标签名字节、页内高亮、代次、提示、明细数组
- `ime_engine_load_japanese(eng, data_dir)`
- `ime_session_new_language(eng, language)`
- `ime_session_get_ja_page_v1(sess, force_details, out)`
- `ime_free_ja_page_v1(page)`

`ime_engine_load_japanese` 是阻塞型显式装载，负责 manifest、文件哈希、JDCT/IMCN
全量校验和成本参数装载；装载失败时保留上一次验证成功的运行时，日语不能就绪时
`ime_session_new_language` 返回无效句柄。桌面 wrapper 必须在后台任务中调用装载，
并自行处理“加载中”提示与直通。

## 会话分派

`capi` 现在同时维护中文与日语句柄表；旧 `ime_session_new` 仍只创建中文会话，
日语会话必须经 `ime_session_new_language(..., IME_LANGUAGE_JA)` 创建。引擎释放后
拒绝新会话，但已存在的日语会话持有自己的 Runtime 强引用，仍可查询和继续输入。

以下既有导出 API 已按句柄类型分派日语行为：

- `process_key`、`push_key`、`set_input`、`backspace`、`reset`、`commit_raw`
- `select`、`select_on_page`、`page_next`、`page_prev`、`set_page_size`（1–9）
- `get_state`、`get_state_with_cursor`、`get_modes`、`set_modes`、`set_private`
- `get_aux_hint`、`candidate_reading`（日语返回 `IME_OK` 且输出 NULL）、`candidate_pinned/corrected`（返回 0）
- `load_preferences`、`set_context`（日语不保留前文，不触发中文学习）

日语旧状态候选投影：`word=Surface`、`pinyin` 为独立分配的非 NULL 空串、
`consumed_chars=len(raw)`、`is_full=1`、`is_aligned=CanConvert`；`score` 只是
负的全局展示序号；纯词典候选 `src=IME_SRC_SYS`，含未登录段或合成补入项
`src=IME_SRC_RAW`。`ime_session_get_ja_page_v1` 另提供逐候选明细，且所有字段
来自同一次会话快照。

日语 `ime_session_load_preferences` 读取独立的 `ja_*` 偏好字段并应用到会话：
`english=ja_english`、`show_pinyin=0`，vertical/shift/ctrl 三字段沿用共享值；
`ja_page_size`、`ja_full_width`、`ja_ascii_punctuation`、`ja_show_reading`
通过日语会话自己的偏好应用方法生效。只有存储的默认值发生变化时才重置手工切换；
未变的配置不会覆盖 Shift+Space/Ctrl+. 等临时状态，也不会重排冻结候选。
`ja_*` 字段解析或校验异常时仅回退日语默认值，中文偏好仍正常加载。详见
[ja-preferences.md](ja-preferences.md)。

## C++ wrapper

`wrappers/cpp/imecore_wrapper.hpp` 新增：

- `JapaneseDetail`、`JapanesePage`
- `Session::ja_page(force_details)`
- `Engine::load_japanese(dir)`
- `Engine::new_session(ime_language_t)` 重载与 `new_japanese_session()`

新增入口在运行时检查 `ime_version() >= 1.5.0`；旧的查询方法继续可用。
库版本、Makefile、Linux/IBus CMake 与 RPM 元数据同步提升到 `1.5.0`，ABI 版本
仍为 `1`。RPM/CMake 的包间最低版本依赖校验仍需在 M4 打包时补齐。

## 验证

新增合成夹具：`capi/tests/fixtures/ja-synthetic`（3 个合成词条，2×2 矩阵），
由 `go run ./tools/ja-fixture -out ...` 生成。

已运行：

```text
go test ./...
go vet ./...
go test -tags capi_jatest -count=1 ./capi
```

Linux（WSL Ubuntu，Go 1.24.2，工具链装在用户目录）中从 ext4 工作树副本运行：

```text
make test-go
make test-c
make test-cpp
```

三者全部通过，输出 `ABI v1, imecore 1.5.0`。其中 C smoke 与 C++ wrapper 测试
均包含合成日语包；`go test -tags capi_jatest` 的 Go C ABI 自测覆盖语言装载前
拒绝、页快照与明细、旧接口提交、中文会话误调、会话/引擎释放后的快照存活和
低层输入 API。

另外，用 `master` 上的旧 `include/imecore.h`、旧 C smoke 与旧 C++ wrapper
测试源文件重新编译后直接链接新 `libimecore.so`，两项测试均通过，确认旧客户端
路径未被破坏。

说明：WSL 的 `/mnt/d` 9p 挂载目录上，既有的中文 V 模式延迟阈值测试会超时
（约 40ms 对 5ms）；同一工作树复制到 `/tmp` 的 ext4 后全量 `go test ./...`
通过，中文 `core` 代码未在本轮修改。

## 仍未完成

- Fcitx5 与 IBus 的 `sora-ja` 入口、后台加载提示、候选代次保护和偏好热重载均
  已实现并通过真实 D-Bus 测试，见 [ja-linux-fcitx5.md](ja-linux-fcitx5.md)、
  [ja-linux-ibus.md](ja-linux-ibus.md)。可选数据包、NOTICE/许可证声明与
  Debian/RPM 打包脚本已接入，见 [ja-linux-packaging.md](ja-linux-packaging.md)；
  正式发布前的权利确认与真实包升级/回滚验收仍未完成。
- A 的首轮 dev-only 参数校准已写回 manifest（`unlisted_fixed=16000`，其余参数保持
  初值）；B 仍未校准且未过门。质量集与 A/B 基线见
  [ja-quality-gate.md](ja-quality-gate.md)。
- C ABI 的异步后台装载接口与正式 C ABI 二进制基线归档（本次通过旧客户端源码
  重编译对比，尚未归档旧二进制文件本身）。
