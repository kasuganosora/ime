cmake_minimum_required(VERSION 3.16)
project(fcitx5-imecore LANGUAGES CXX)

set(CMAKE_CXX_STANDARD 17)
set(CMAKE_CXX_STANDARD_REQUIRED ON)

find_package(Fcitx5Core REQUIRED)

set(IMECORE_ROOT "${CMAKE_CURRENT_SOURCE_DIR}/../..")
set(IMECORE_INCLUDE_DIR "${IMECORE_ROOT}/include")
set(IMECORE_CPP_DIR "${IMECORE_ROOT}/wrappers/cpp")
set(IMECORE_LIB_DIR "${IMECORE_ROOT}/build" CACHE PATH "Directory containing libimecore.so")

find_library(IMECORE_LIBRARY NAMES imecore HINTS "${IMECORE_LIB_DIR}" REQUIRED)

add_library(imecore-fcitx5 MODULE fcitx5_engine.cpp)
target_include_directories(imecore-fcitx5 PRIVATE "${IMECORE_INCLUDE_DIR}" "${IMECORE_CPP_DIR}")
target_link_libraries(imecore-fcitx5 PRIVATE Fcitx5::Core "${IMECORE_LIBRARY}")
set_target_properties(imecore-fcitx5 PROPERTIES PREFIX "" OUTPUT_NAME "imecore")
