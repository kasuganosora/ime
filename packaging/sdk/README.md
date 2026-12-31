# Sora `libimecore` Prebuilt SDK

开箱即用的 Sora 拼音输入法核心动态库与预索引零拷贝词典包（无需安装 Go 工具链，解压即可集成到 C / C++ / Rust / C# / 游戏引擎项目中）。

## 目录结构

- `include/imecore.h`：稳定 C11 ABI 头文件
- `include/imecore_wrapper.hpp`：Header-only C++17 RAII 封装
- `dicts/`：完整预索引零拷贝中文词库与语言模型（227 万词条、320 万搭配边、联想表、重排模型与 `v` 模式拆字/笔画词典，Windows / Linux / macOS 均通过只读 `mmap` `< 1 ms` 零拷贝映射加载）。默认 SDK 不包含日语数据包 `sora-ime-ja`
- `cmake/imecoreConfig.cmake`：可重定位 CMake 包配置（导出 `imecore::imecore` 目标与 `${IMECORE_DICTS_DIR}`）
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

## C++17 最小调用示例（含独立 `user.dict` 与干净退出落盘）

> **嵌入式应用注意**：若宿主机桌面可能同时运行 Fcitx5 / IBus 版 Sora，请为应用指定独立的 `user.dict` 路径（勿与 `~/.local/share/imecore/user.dict` 共用单写锁），并在退出阶段显式释放 `Session` 与 `Engine`（或让 RAII 对象在进程退出前正常析构），以确保 30 秒周期保存定时器干净落盘并卸载 `mmap`。

```cpp
#include <iostream>
#include "imecore_wrapper.hpp"

int main() {
    imecore::Engine engine;
    engine.load_data_dir("./dicts");
    engine.open_user_dict("./user_data/user.dict", 30);

    imecore::Session session = engine.new_session();
    session.set_input("nihao");
    auto state = session.state();
    if (!state.candidates.empty()) {
        std::cout << state.candidates[0].word << "\n"; // 你好
    }

    session.close(); // ime_session_free()
    engine.close();  // ime_engine_free() -> 停止定时器、压缩落盘 user.dict 并解映射 dicts/*.bin
    return 0;
}
```
