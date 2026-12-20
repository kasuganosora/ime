cmake_minimum_required(VERSION 3.16)
project(imecore-tsf LANGUAGES CXX)

set(CMAKE_CXX_STANDARD 17)
set(CMAKE_CXX_STANDARD_REQUIRED ON)

set(IMECORE_ROOT "${CMAKE_CURRENT_SOURCE_DIR}/../..")
set(IMECORE_INCLUDE_DIR "${IMECORE_ROOT}/include")
set(IMECORE_CPP_DIR "${IMECORE_ROOT}/wrappers/cpp")
set(IMECORE_LIB_DIR "${IMECORE_ROOT}/build" CACHE PATH "Directory containing libimecore import library")

add_library(imecore_tsf SHARED tsf_text_service.cpp)
target_include_directories(imecore_tsf PRIVATE "${IMECORE_INCLUDE_DIR}" "${IMECORE_CPP_DIR}")
target_link_directories(imecore_tsf PRIVATE "${IMECORE_LIB_DIR}")
target_link_libraries(imecore_tsf PRIVATE imecore ole32 uuid)
