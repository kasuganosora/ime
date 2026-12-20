cmake_minimum_required(VERSION 3.16)
project(fcitx5-imecore LANGUAGES CXX)

set(CMAKE_CXX_STANDARD 20)
set(CMAKE_CXX_STANDARD_REQUIRED ON)

find_package(Fcitx5Core REQUIRED)
include(GNUInstallDirs)

set(IMECORE_ROOT "${CMAKE_CURRENT_SOURCE_DIR}/../..")
set(IMECORE_INCLUDE_DIR "${IMECORE_ROOT}/include")
set(IMECORE_CPP_DIR "${IMECORE_ROOT}/wrappers/cpp")
set(IMECORE_LIB_DIR "${IMECORE_ROOT}/build" CACHE PATH "Directory containing libimecore.so")
set(IMECORE_INSTALL_LIBDIR "${CMAKE_INSTALL_FULL_LIBDIR}" CACHE PATH "Directory for the installed libimecore.so")
set(IMECORE_VERSION "1.0.0")

if(DEFINED FCITX_INSTALL_ADDONDIR)
    set(IMECORE_FCITX_ADDONDIR "${FCITX_INSTALL_ADDONDIR}")
else()
    set(IMECORE_FCITX_ADDONDIR "${CMAKE_INSTALL_FULL_LIBDIR}/fcitx5")
endif()
if(DEFINED FCITX_INSTALL_PKGDATADIR)
    set(IMECORE_FCITX_PKGDATADIR "${FCITX_INSTALL_PKGDATADIR}")
else()
    set(IMECORE_FCITX_PKGDATADIR "${CMAKE_INSTALL_FULL_DATADIR}/fcitx5")
endif()

find_library(IMECORE_LIBRARY NAMES imecore HINTS "${IMECORE_LIB_DIR}" REQUIRED)

add_library(imecore-fcitx5 MODULE fcitx5_engine.cpp)
target_include_directories(imecore-fcitx5 PRIVATE "${IMECORE_INCLUDE_DIR}" "${IMECORE_CPP_DIR}")
target_link_libraries(imecore-fcitx5 PRIVATE Fcitx5::Core "${IMECORE_LIBRARY}")
set_target_properties(imecore-fcitx5 PROPERTIES
    OUTPUT_NAME "imecore-fcitx5"
    BUILD_RPATH "${IMECORE_LIB_DIR}"
    INSTALL_RPATH "${IMECORE_INSTALL_LIBDIR}"
    INSTALL_RPATH_USE_LINK_PATH FALSE)

configure_file(imecore-addon.conf.in imecore-addon.conf @ONLY)
configure_file(imecore.conf.in imecore.conf @ONLY)

install(TARGETS imecore-fcitx5 LIBRARY DESTINATION "${IMECORE_FCITX_ADDONDIR}")
install(FILES "${CMAKE_CURRENT_BINARY_DIR}/imecore-addon.conf"
        DESTINATION "${IMECORE_FCITX_PKGDATADIR}/addon"
        RENAME imecore.conf)
install(FILES "${CMAKE_CURRENT_BINARY_DIR}/imecore.conf"
        DESTINATION "${IMECORE_FCITX_PKGDATADIR}/inputmethod"
        RENAME sora.conf)
