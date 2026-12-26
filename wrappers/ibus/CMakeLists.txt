cmake_minimum_required(VERSION 3.16)
project(ibus-imecore LANGUAGES C)

find_package(PkgConfig REQUIRED)
pkg_check_modules(IBUS REQUIRED ibus-1.0)
include(GNUInstallDirs)

set(IMECORE_ROOT "${CMAKE_CURRENT_SOURCE_DIR}/../..")
set(IMECORE_INCLUDE_DIR "${IMECORE_ROOT}/include")
set(IMECORE_LIB_DIR "${IMECORE_ROOT}/build" CACHE PATH "Directory containing libimecore.so")
set(IMECORE_INSTALL_LIBDIR "${CMAKE_INSTALL_FULL_LIBDIR}" CACHE PATH "Directory for the installed libimecore.so")
set(IMECORE_VERSION "1.3.0" CACHE STRING "Sora version")

find_library(IMECORE_LIBRARY NAMES imecore HINTS "${IMECORE_LIB_DIR}" REQUIRED)

set(BUILD_PREFERENCES_EXEC "${CMAKE_CURRENT_BINARY_DIR}/../sora-preferences")
set(INSTALL_PREFERENCES_EXEC "${CMAKE_INSTALL_FULL_BINDIR}/sora-preferences")
set(BUILD_ICON_PATH "${CMAKE_CURRENT_SOURCE_DIR}/ibus-sora.svg")
set(INSTALL_ICON_PATH "${CMAKE_INSTALL_FULL_DATADIR}/icons/hicolor/scalable/apps/ibus-sora.svg")

set(_imecore_sys_libdirs
    ${CMAKE_PLATFORM_IMPLICIT_LINK_DIRECTORIES}
    ${CMAKE_C_IMPLICIT_LINK_DIRECTORIES})
list(FIND _imecore_sys_libdirs "${IMECORE_INSTALL_LIBDIR}" _imecore_is_sys_libdir)
if(_imecore_is_sys_libdir EQUAL -1 AND NOT IMECORE_INSTALL_LIBDIR MATCHES "^(/usr)?/lib(32|64)?(/[^/]+-linux-[^/]+)?$")
    set(_imecore_install_rpath "${IMECORE_INSTALL_LIBDIR}")
else()
    set(_imecore_install_rpath "")
endif()

add_executable(ibus-engine-imecore main.c engine.c)
target_include_directories(ibus-engine-imecore PRIVATE
    "${IMECORE_INCLUDE_DIR}"
    ${IBUS_INCLUDE_DIRS})
target_compile_definitions(ibus-engine-imecore PRIVATE
    SORA_PREFERENCES_EXEC="${INSTALL_PREFERENCES_EXEC}"
    SORA_BUILD_PREFERENCES_EXEC="${BUILD_PREFERENCES_EXEC}"
    SORA_ICON_PATH="${INSTALL_ICON_PATH}"
    SORA_BUILD_ICON_PATH="${BUILD_ICON_PATH}")
target_compile_options(ibus-engine-imecore PRIVATE ${IBUS_CFLAGS_OTHER} -Wall -Wextra)
target_link_libraries(ibus-engine-imecore PRIVATE "${IMECORE_LIBRARY}" ${IBUS_LIBRARIES})
set_target_properties(ibus-engine-imecore PROPERTIES
    BUILD_RPATH "${IMECORE_LIB_DIR}"
    INSTALL_RPATH "${_imecore_install_rpath}"
    INSTALL_RPATH_USE_LINK_PATH FALSE)

set(PREFERENCES_EXEC "${BUILD_PREFERENCES_EXEC}")
set(ENGINE_EXEC "${CMAKE_CURRENT_BINARY_DIR}/ibus-engine-imecore")
set(ICON_PATH "${BUILD_ICON_PATH}")
configure_file(imecore.xml.in imecore.xml @ONLY)

set(PREFERENCES_EXEC "${INSTALL_PREFERENCES_EXEC}")
set(ENGINE_EXEC "${CMAKE_INSTALL_FULL_LIBEXECDIR}/ibus-engine-imecore")
set(ICON_PATH "${INSTALL_ICON_PATH}")
configure_file(imecore.xml.in imecore-install.xml @ONLY)

install(TARGETS ibus-engine-imecore RUNTIME DESTINATION "${CMAKE_INSTALL_LIBEXECDIR}")
install(FILES "${CMAKE_CURRENT_BINARY_DIR}/imecore-install.xml"
        DESTINATION "${CMAKE_INSTALL_DATADIR}/ibus/component"
        RENAME sora.xml)
install(FILES "${CMAKE_CURRENT_SOURCE_DIR}/ibus-sora.svg"
        DESTINATION "${CMAKE_INSTALL_DATADIR}/icons/hicolor/scalable/apps")
