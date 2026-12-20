cmake_minimum_required(VERSION 3.16)
project(ibus-imecore LANGUAGES C)

find_package(PkgConfig REQUIRED)
pkg_check_modules(IBUS REQUIRED ibus-1.0)
include(GNUInstallDirs)

set(IMECORE_ROOT "${CMAKE_CURRENT_SOURCE_DIR}/../..")
set(IMECORE_INCLUDE_DIR "${IMECORE_ROOT}/include")
set(IMECORE_LIB_DIR "${IMECORE_ROOT}/build" CACHE PATH "Directory containing libimecore.so")
set(IMECORE_INSTALL_LIBDIR "${CMAKE_INSTALL_FULL_LIBDIR}" CACHE PATH "Directory for the installed libimecore.so")
set(IMECORE_VERSION "1.0.0")

find_library(IMECORE_LIBRARY NAMES imecore HINTS "${IMECORE_LIB_DIR}" REQUIRED)

add_executable(ibus-engine-imecore main.c engine.c)
target_include_directories(ibus-engine-imecore PRIVATE
    "${IMECORE_INCLUDE_DIR}"
    ${IBUS_INCLUDE_DIRS})
target_compile_options(ibus-engine-imecore PRIVATE ${IBUS_CFLAGS_OTHER} -Wall -Wextra)
target_link_libraries(ibus-engine-imecore PRIVATE "${IMECORE_LIBRARY}" ${IBUS_LIBRARIES})
set_target_properties(ibus-engine-imecore PROPERTIES
    BUILD_RPATH "${IMECORE_LIB_DIR}"
    INSTALL_RPATH "${IMECORE_INSTALL_LIBDIR}"
    INSTALL_RPATH_USE_LINK_PATH FALSE)

set(PREFERENCES_EXEC "${CMAKE_CURRENT_BINARY_DIR}/../sora-preferences")
set(ENGINE_EXEC "${CMAKE_CURRENT_BINARY_DIR}/ibus-engine-imecore")
configure_file(imecore.xml.in imecore.xml @ONLY)

set(PREFERENCES_EXEC "${CMAKE_INSTALL_FULL_BINDIR}/sora-preferences")
set(ENGINE_EXEC "${CMAKE_INSTALL_FULL_LIBEXECDIR}/ibus-engine-imecore")
configure_file(imecore.xml.in imecore-install.xml @ONLY)

install(TARGETS ibus-engine-imecore RUNTIME DESTINATION "${CMAKE_INSTALL_LIBEXECDIR}")
install(FILES "${CMAKE_CURRENT_BINARY_DIR}/imecore-install.xml"
        DESTINATION "${CMAKE_INSTALL_DATADIR}/ibus/component"
        RENAME sora.xml)
