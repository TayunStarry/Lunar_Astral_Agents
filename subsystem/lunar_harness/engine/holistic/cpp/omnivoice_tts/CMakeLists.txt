cmake_minimum_required(VERSION 3.24)

project(holistic_thinking_4 LANGUAGES C CXX)

set(CMAKE_CXX_STANDARD 17)
set(CMAKE_CXX_STANDARD_REQUIRED ON)
set(CMAKE_CXX_EXTENSIONS OFF)

if (MSVC)
    add_compile_options("$<$<COMPILE_LANGUAGE:C>:/utf-8>")
    add_compile_options("$<$<COMPILE_LANGUAGE:CXX>:/utf-8>")
    add_compile_options("$<$<COMPILE_LANGUAGE:C>:/bigobj>")
    add_compile_options("$<$<COMPILE_LANGUAGE:CXX>:/bigobj>")
endif()
add_compile_definitions(_CRT_SECURE_NO_WARNINGS _USE_MATH_DEFINES NOMINMAX WIN32_LEAN_AND_MEAN)

# --------------------------------------------------------------- 统一 ggml
# 与 core / image / qwen 共用同一份共享 ggml（含 CUDA 与 Vulkan 后端）。
include(${CMAKE_CURRENT_SOURCE_DIR}/../cmake/ggml_external.cmake)

add_subdirectory("${CMAKE_CURRENT_SOURCE_DIR}/../third_party/llama.cpp/vendor/nlohmann"
                 "${CMAKE_BINARY_DIR}/nlohmann")

find_package(Threads REQUIRED)

# version.h: 统一引擎分支标识，避免依赖 git 元数据。
set(VERSION_FILE "${CMAKE_CURRENT_BINARY_DIR}/version.h")
if (NOT EXISTS "${VERSION_FILE}")
    file(WRITE "${VERSION_FILE}" "#pragma once\n#define OMNIVOICE_VERSION \"holistic_thinking_4\"\n")
endif()

# ------------------------------------------------------------------- target
set(HT_OMNI_SOURCES
    src/omnivoice.cpp
    src/pipeline-codec.cpp
    src/pipeline-tts.cpp
    src/speech_api.cpp
)

add_library(holistic_thinking_4 SHARED ${HT_OMNI_SOURCES})

# 静态编译进本 DLL：OV_API 置空，避免 MSVC 把定义当成 dllimport。
target_compile_definitions(holistic_thinking_4 PRIVATE OMNIVOICE_STATIC)

if (WIN32)
    target_sources(holistic_thinking_4 PRIVATE src/omnivoice.def)
endif()

target_include_directories(holistic_thinking_4 PRIVATE
    ${CMAKE_CURRENT_SOURCE_DIR}/src
    ${CMAKE_CURRENT_SOURCE_DIR}/../include
    ${CMAKE_CURRENT_BINARY_DIR}
)

target_link_libraries(holistic_thinking_4 PRIVATE
    ggml
    Threads::Threads
    vendor::nlohmann
)

set_target_properties(holistic_thinking_4 PROPERTIES
    OUTPUT_NAME "holistic_thinking_4"
    PREFIX ""
    RUNTIME_OUTPUT_DIRECTORY "${CMAKE_BINARY_DIR}/bin"
    LIBRARY_OUTPUT_DIRECTORY "${CMAKE_BINARY_DIR}/bin"
    ARCHIVE_OUTPUT_DIRECTORY "${CMAKE_BINARY_DIR}/lib"
)

if (MSVC)
    target_compile_options(holistic_thinking_4 PRIVATE /W3)
endif()
