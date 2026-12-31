cmake_minimum_required(VERSION 3.16)
project(fcitx5-imecore LANGUAGES CXX)

set(CMAKE_CXX_STANDARD 20)
set(CMAKE_CXX_STANDARD_REQUIRED ON)

find_package(Fcitx5Core REQUIRED)
find_package(Fcitx5Config REQUIRED)
find_package(Fcitx5Utils REQUIRED)
include(GNUInstallDirs)

set(IMECORE_ROOT "${CMAKE_CURRENT_SOURCE_DIR}/../..")
set(IMECORE_INCLUDE_DIR "${IMECORE_ROOT}/include")
set(IMECORE_CPP_DIR "${IMECORE_ROOT}/wrappers/cpp")
set(IMECORE_LIB_DIR "${IMECORE_ROOT}/build" CACHE PATH "Directory containing libimecore.so")
set(IMECORE_INSTALL_LIBDIR "${CMAKE_INSTALL_FULL_LIBDIR}" CACHE PATH "Directory for the installed libimecore.so")
set(IMECORE_VERSION "1.5.1" CACHE STRING "Sora version")

if(DEFINED FCITX_INSTALL_ADDONDIR)
    set(IMECORE_FCITX_ADDONDIR "${FCITX_INSTALL_ADDONDIR}")
else()
    set(IMECORE_FCITX_ADDONDIR "${IMECORE_INSTALL_LIBDIR}/fcitx5")
endif()
if(DEFINED FCITX_INSTALL_PKGDATADIR)
    set(IMECORE_FCITX_PKGDATADIR "${FCITX_INSTALL_PKGDATADIR}")
else()
    set(IMECORE_FCITX_PKGDATADIR "${CMAKE_INSTALL_FULL_DATADIR}/fcitx5")
endif()

find_library(IMECORE_LIBRARY NAMES imecore HINTS "${IMECORE_LIB_DIR}" REQUIRED)

set(BUILD_PREFERENCES_EXEC "${IMECORE_LIB_DIR}/sora-preferences")
set(INSTALL_PREFERENCES_EXEC "${CMAKE_INSTALL_FULL_BINDIR}/sora-preferences")

list(FIND CMAKE_PLATFORM_IMPLICIT_LINK_DIRECTORIES "${IMECORE_INSTALL_LIBDIR}" _imecore_is_sys_libdir)
if(_imecore_is_sys_libdir EQUAL -1
   AND NOT "${IMECORE_INSTALL_LIBDIR}" STREQUAL "/usr/lib"
   AND NOT "${IMECORE_INSTALL_LIBDIR}" STREQUAL "/usr/lib64"
   AND NOT "${IMECORE_INSTALL_LIBDIR}" MATCHES "^/usr/lib/[^/]+-linux-[^/]+$")
    set(_imecore_install_rpath "${IMECORE_INSTALL_LIBDIR}")
else()
    set(_imecore_install_rpath "")
endif()

add_library(imecore-fcitx5 MODULE fcitx5_engine.cpp)
target_include_directories(imecore-fcitx5 PRIVATE "${IMECORE_INCLUDE_DIR}" "${IMECORE_CPP_DIR}")
target_compile_definitions(imecore-fcitx5 PRIVATE
    SORA_PREFERENCES_EXEC="${INSTALL_PREFERENCES_EXEC}"
    SORA_BUILD_PREFERENCES_EXEC="${BUILD_PREFERENCES_EXEC}")
target_compile_options(imecore-fcitx5 PRIVATE -Wall -Wextra)
target_link_libraries(imecore-fcitx5 PRIVATE
    Fcitx5::Core
    Fcitx5::Config
    Fcitx5::Utils
    "${IMECORE_LIBRARY}")
set_target_properties(imecore-fcitx5 PROPERTIES
    OUTPUT_NAME "imecore-fcitx5"
    BUILD_RPATH "${IMECORE_LIB_DIR}"
    INSTALL_RPATH "${_imecore_install_rpath}"
    INSTALL_RPATH_USE_LINK_PATH FALSE)

configure_file(imecore-addon.conf.in imecore-addon.conf @ONLY)
configure_file(imecore.conf.in imecore.conf @ONLY)
configure_file(imecore-ja.conf.in imecore-ja.conf @ONLY)

install(TARGETS imecore-fcitx5 LIBRARY DESTINATION "${IMECORE_FCITX_ADDONDIR}")
install(FILES "${CMAKE_CURRENT_BINARY_DIR}/imecore-addon.conf"
        DESTINATION "${IMECORE_FCITX_PKGDATADIR}/addon"
        RENAME imecore.conf)
install(FILES "${CMAKE_CURRENT_BINARY_DIR}/imecore.conf"
        DESTINATION "${IMECORE_FCITX_PKGDATADIR}/inputmethod"
        RENAME sora.conf)
install(FILES "${CMAKE_CURRENT_BINARY_DIR}/imecore-ja.conf"
        DESTINATION "${IMECORE_FCITX_PKGDATADIR}/inputmethod"
        RENAME sora-ja.conf)
install(FILES "${IMECORE_ROOT}/wrappers/ibus/ibus-sora.svg"
        DESTINATION "${CMAKE_INSTALL_DATADIR}/icons/hicolor/scalable/apps"
        RENAME fcitx-sora.svg)
