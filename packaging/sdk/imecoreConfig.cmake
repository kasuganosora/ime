# imecoreConfig.cmake — Relocatable CMake package configuration for prebuilt libimecore SDK.
#
# Usage:
#   cmake -B build -Dimecore_DIR=/path/to/libimecore-sdk/cmake
#
#   find_package(imecore REQUIRED)
#   target_link_libraries(my_app PRIVATE imecore::imecore)
#   # Optional: copy libimecore.dll next to your executable on Windows:
#   #   ${IMECORE_RUNTIME_LIBRARY}
#   # Pre-indexed zero-copy dictionary directory:
#   #   ${IMECORE_DICTS_DIR}

get_filename_component(_imecore_prefix "${CMAKE_CURRENT_LIST_DIR}/.." ABSOLUTE)

set(IMECORE_INCLUDE_DIRS "${_imecore_prefix}/include")
set(IMECORE_DICTS_DIR "${_imecore_prefix}/dicts")
set(IMECORE_JA_DICTS_DIR "${_imecore_prefix}/dicts/ja")

if(WIN32)
    set(IMECORE_RUNTIME_LIBRARY "${_imecore_prefix}/bin/libimecore.dll")
    if(MINGW AND EXISTS "${_imecore_prefix}/lib/libimecore.dll.a")
        set(_imecore_implib "${_imecore_prefix}/lib/libimecore.dll.a")
    else()
        set(_imecore_implib "${_imecore_prefix}/lib/imecore.lib")
    endif()
elseif(APPLE)
    set(IMECORE_RUNTIME_LIBRARY "${_imecore_prefix}/lib/libimecore.0.dylib")
else()
    set(IMECORE_RUNTIME_LIBRARY "${_imecore_prefix}/lib/libimecore.so.0")
endif()

if(NOT EXISTS "${IMECORE_INCLUDE_DIRS}/imecore.h")
    message(FATAL_ERROR "imecore SDK corrupted: missing ${IMECORE_INCLUDE_DIRS}/imecore.h")
endif()
if(NOT EXISTS "${IMECORE_RUNTIME_LIBRARY}")
    message(FATAL_ERROR "imecore SDK corrupted: missing ${IMECORE_RUNTIME_LIBRARY}")
endif()

if(NOT TARGET imecore::imecore)
    add_library(imecore::imecore SHARED IMPORTED)
    set_target_properties(imecore::imecore PROPERTIES
        INTERFACE_INCLUDE_DIRECTORIES "${IMECORE_INCLUDE_DIRS}"
        IMPORTED_LOCATION "${IMECORE_RUNTIME_LIBRARY}"
    )
    if(WIN32)
        if(NOT EXISTS "${_imecore_implib}")
            message(FATAL_ERROR "imecore SDK corrupted: missing import library ${_imecore_implib}")
        endif()
        set_target_properties(imecore::imecore PROPERTIES
            IMPORTED_IMPLIB "${_imecore_implib}"
        )
    elseif(NOT APPLE)
        set_target_properties(imecore::imecore PROPERTIES
            IMPORTED_SONAME "libimecore.so.0"
        )
    endif()
endif()

set(imecore_FOUND TRUE)
set(IMECORE_FOUND TRUE)
