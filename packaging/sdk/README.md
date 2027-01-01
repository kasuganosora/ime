# Sora `libimecore` Prebuilt SDK

开箱即用的 Sora 中/日双语输入法核心动态库与预索引零拷贝词典包（无需安装 Go 工具链，解压即可集成到 C / C++ / Rust / C# / 游戏引擎项目中）。

## 目录结构

- `include/imecore.h`：稳定 C11 ABI 头文件
- `include/imecore_wrapper.hpp`：Header-only C++17 RAII 封装
- `dicts/`：完整预索引零拷贝纯宽松协议中文词库与语言模型（零 GPL / 零 LGPL / 零 CC-BY，约 76.5 万精选词条、320 万搭配边、联想表、重排模型与 `v` 模式拆字/笔画词典，Windows / Linux / macOS 均通过只读 `mmap` 零拷贝映射加载；附 `dicts/THIRD_PARTY_NOTICES.md` 声明，支持商业闭源及加密封包内嵌）
- `dicts/ja/`：完整预编译零拷贝日语数据包（`system.jadict`、`conn.bin`、`manifest.json`、`LICENSE.azookey.txt`、`NOTICE`；含 Apache-2.0 协议 azooKey 主词库与 Sora 现代词/符号补强词表，Windows / Linux / macOS 均通过只读 `mmap` 加载）
- `LICENSE` / `dicts/THIRD_PARTY_NOTICES.md`：Sora 主协议（MIT + NO CLAUDE / `MITNC-1.0`）与全部词典上游的第三方归属与许可声明
- `cmake/imecoreConfig.cmake`：可重定位 CMake 包配置（导出 `imecore::imecore` 目标、`${IMECORE_DICTS_DIR}` 与 `${IMECORE_JA_DICTS_DIR}`）
- `bin/`：
  - Windows：`libimecore.dll`（仅依赖系统 Win32 / UCRT DLL）、`imecore-cli.exe`
  - Linux / macOS：`imecore-cli`
- `lib/`：
  - Windows：`imecore.lib`（MSVC / Clang-CL 导入库）、`libimecore.dll.a`（MinGW 导入库）、`libimecore.def`
  - Linux：`libimecore.so.0.<version>`、`libimecore.so.0`、`libimecore.so`、`pkgconfig/imecore.pc`
  - macOS：`libimecore.0.dylib`、`libimecore.dylib`、`pkgconfig/imecore.pc`

## 快速验证（命令行）

解压后在包根目录直接运行：

```bash
# Linux / macOS
./bin/imecore-cli -data-dir ./dicts nihao beijingdaxue rengongzhineng

# Windows (PowerShell / CMD)
.\bin\imecore-cli.exe -data-dir .\dicts nihao beijingdaxue rengongzhineng
```

## CMake 集成示例（Windows MSVC / MinGW、Linux、macOS 通用）

```cmake
cmake_minimum_required(VERSION 3.16)
project(demo LANGUAGES CXX)

find_package(imecore REQUIRED)

add_executable(demo main.cpp)
target_compile_features(demo PRIVATE cxx_std_17)
target_link_libraries(demo PRIVATE imecore::imecore)

if(WIN32)
    add_custom_command(TARGET demo POST_BUILD
        COMMAND ${CMAKE_COMMAND} -E copy_if_different
            "${IMECORE_RUNTIME_LIBRARY}"
            "$<TARGET_FILE_DIR:demo>"
    )
endif()
```

配置命令：

```bash
cmake -B build -Dimecore_DIR=/path/to/libimecore-sdk/cmake
cmake --build build --config Release
```

## C++17 最小调用示例（中/日双语 + 独立 `user.dict` / `ja_user.dict` + 干净退出落盘）

> **嵌入式应用注意**：若宿主机桌面可能同时运行 Fcitx5 / IBus 版 Sora，请为应用指定独立的 `user.dict` 路径（勿与 `~/.local/share/imecore/user.dict` 共用单写锁；日语学习词典会自动落盘到同目录的 `ja_user.dict`），并在退出阶段显式释放 `Session` 与 `Engine`（或让 RAII 对象在进程退出前正常析构），以确保定时保存线程干净落盘并卸载 `mmap`。

```cpp
#include <iostream>
#include "imecore_wrapper.hpp"

int main() {
    imecore::Engine engine;
    engine.load_data_dir("./dicts");
    engine.open_user_dict("./user_data/user.dict", 30);
    engine.load_japanese("./dicts/ja");

    // 中文拼音会话
    imecore::Session zh = engine.new_session();
    zh.set_input("nihao");
    auto zhState = zh.state();
    if (!zhState.candidates.empty()) {
        std::cout << zhState.candidates[0].word << "\n"; // 你好
    }
    zh.close();

    // 日语罗马字会话
    imecore::Session ja = engine.new_japanese_session();
    ja.set_input("nihongo");
    auto jaPage = ja.ja_page();
    if (!jaPage.state.candidates.empty()) {
        std::cout << jaPage.state.candidates[0].word << "\n"; // 日本語
    }
    ja.close();

    engine.close(); // 停止定时器、压缩落盘 user.dict & ja_user.dict 并解映射全部词典
    return 0;
}
```
