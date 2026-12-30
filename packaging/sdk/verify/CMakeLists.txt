cmake_minimum_required(VERSION 3.16)
project(imecore_sdk_verify LANGUAGES CXX)

find_package(imecore REQUIRED)

add_executable(sdk_verify main.cpp)
target_compile_features(sdk_verify PRIVATE cxx_std_17)
if(MSVC)
    target_compile_options(sdk_verify PRIVATE /utf-8)
endif()
target_link_libraries(sdk_verify PRIVATE imecore::imecore)

if(WIN32)
    add_custom_command(TARGET sdk_verify POST_BUILD
        COMMAND ${CMAKE_COMMAND} -E copy_if_different
            "${IMECORE_RUNTIME_LIBRARY}"
            "$<TARGET_FILE_DIR:sdk_verify>"
    )
elseif(APPLE)
    get_filename_component(_imecore_libdir "${IMECORE_RUNTIME_LIBRARY}" DIRECTORY)
    set_target_properties(sdk_verify PROPERTIES
        BUILD_RPATH "${_imecore_libdir}"
    )
endif()
