# selenode_runtime_5.dll：minimaxmusic.cpp（MiniMax Music 3 / GGML）原生适配层。
#
# 与 1/2/3/4 号库同一套 ht_* C ABI；上游 minimaxmusic.cpp 的五个 GGUF 组件
# （language_model / rvq_depth_decoder / condition_encoder / transformer / vocoder）
# 编进本 DLL，由 cpp/minimax_music/src/music_api.cpp 承担装载与整曲生成桥接。
#
# 上游自身是「可执行文件工程」（mm-synth / mm-server + 自带 ggml 子模块），这里
# 不复用它的 CMakeLists：只把 src 下的流水线实现作为本目标的编译单元，ggml 走
# build_ggml.ps1 产出的共享库，进程内因此只有一套后端注册表与缓冲池。

cmake_minimum_required(VERSION 3.24)

project(selenode_runtime_5 LANGUAGES C CXX)

set(CMAKE_CXX_STANDARD 17)
set(CMAKE_CXX_STANDARD_REQUIRED ON)
set(CMAKE_CXX_EXTENSIONS OFF)

if (MSVC)
    add_compile_options("$<$<COMPILE_LANGUAGE:C>:/utf-8>")
    add_compile_options("$<$<COMPILE_LANGUAGE:CXX>:/utf-8>")
    add_compile_options("$<$<COMPILE_LANGUAGE:C>:/bigobj>")
    add_compile_options("$<$<COMPILE_LANGUAGE:CXX>:/bigobj>")
    add_compile_definitions(_CRT_SECURE_NO_WARNINGS NOMINMAX WIN32_LEAN_AND_MEAN)
endif()

# --------------------------------------------------------------- 统一 ggml
# 与 core / image / qwen / omnivoice 共用同一份共享 ggml（仅 CUDA 后端）。
include(${CMAKE_CURRENT_SOURCE_DIR}/../cmake/ggml_external.cmake)

add_subdirectory("${CMAKE_CURRENT_SOURCE_DIR}/../third_party/llama.cpp/vendor/nlohmann"
                 "${CMAKE_BINARY_DIR}/nlohmann")

find_package(Threads REQUIRED)

set(MM3_DIR "${CMAKE_CURRENT_SOURCE_DIR}/../third_party/minimaxmusic.cpp")

# ------------------------------------------------------------------- target
set(HT_MUSIC_SOURCES
    # 上游流水线：AR（LM + RVQ depth）与合成（cond + DiT + flow VAE）两段。
    ${MM3_DIR}/src/pipeline.cpp
    ${MM3_DIR}/src/model-store.cpp
    ${MM3_DIR}/src/request.cpp
    # 请求 JSON 解析（上游自有，避免与 nlohmann 两套语义混用）。
    ${MM3_DIR}/vendor/yyjson/yyjson.c
    # 月枢适配层：ht_* 生命周期、装载与整曲生成。
    src/music_api.cpp
)

add_library(selenode_runtime_5 SHARED ${HT_MUSIC_SOURCES})

if (WIN32)
    target_sources(selenode_runtime_5 PRIVATE src/music.def)
endif()

target_include_directories(selenode_runtime_5 PRIVATE
    ${CMAKE_CURRENT_SOURCE_DIR}/src
    ${CMAKE_CURRENT_SOURCE_DIR}/../include
    ${MM3_DIR}/src
    ${MM3_DIR}
    ${MM3_DIR}/vendor/yyjson
    # vendor::nlohmann 的接口目录是 vendor/，json.hpp 本体在 nlohmann/ 下。
    ${CMAKE_CURRENT_SOURCE_DIR}/../third_party/llama.cpp/vendor/nlohmann
)

target_link_libraries(selenode_runtime_5 PRIVATE
    ggml
    Threads::Threads
    vendor::nlohmann
)

set_target_properties(selenode_runtime_5 PROPERTIES
    OUTPUT_NAME "selenode_runtime_5"
    PREFIX ""
    RUNTIME_OUTPUT_DIRECTORY "${CMAKE_BINARY_DIR}/bin"
    LIBRARY_OUTPUT_DIRECTORY "${CMAKE_BINARY_DIR}/bin"
    ARCHIVE_OUTPUT_DIRECTORY "${CMAKE_BINARY_DIR}/lib"
)

if (MSVC)
    # 上游源码按 /W4 编写，这里统一收敛到 /W3 并压掉其固定告警。
    target_compile_options(selenode_runtime_5 PRIVATE /W3 /wd4100 /wd4505)
endif()
