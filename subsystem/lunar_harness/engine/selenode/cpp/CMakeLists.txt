cmake_minimum_required(VERSION 3.24)

project(selenode_runtime LANGUAGES C CXX)

set(CMAKE_CXX_STANDARD 17)
set(CMAKE_CXX_STANDARD_REQUIRED ON)
set(CMAKE_CXX_EXTENSIONS OFF)

if (MSVC)
    # 只作用于 C/C++，不能把 MSVC 选项直接传给 nvcc（会被当成输入文件）。
    add_compile_options("$<$<COMPILE_LANGUAGE:C>:/utf-8>")
    add_compile_options("$<$<COMPILE_LANGUAGE:CXX>:/utf-8>")
    add_compile_options("$<$<COMPILE_LANGUAGE:C>:/bigobj>")
    add_compile_options("$<$<COMPILE_LANGUAGE:CXX>:/bigobj>")
    add_compile_definitions(_CRT_SECURE_NO_WARNINGS NOMINMAX WIN32_LEAN_AND_MEAN)
endif()

# ---------------------------------------------------------------- 统一 ggml
# 共享 ggml 由 build_ggml.ps1 产出；导入目标一旦存在，llama.cpp 不再自带 ggml。
include(cmake/ggml_external.cmake)

# ---------------------------------------------------------------- llama.cpp
# 只构建静态 llama/mtmd；tests/examples/tools/curl 全部关闭。
set(BUILD_SHARED_LIBS          OFF CACHE BOOL "" FORCE)
set(LLAMA_BUILD_TESTS          OFF CACHE BOOL "" FORCE)
set(LLAMA_BUILD_TOOLS          OFF CACHE BOOL "" FORCE)
set(LLAMA_BUILD_EXAMPLES       OFF CACHE BOOL "" FORCE)
set(LLAMA_BUILD_SERVER         OFF CACHE BOOL "" FORCE)
set(LLAMA_BUILD_APP            OFF CACHE BOOL "" FORCE)
set(LLAMA_BUILD_COMMON         ON  CACHE BOOL "" FORCE)
set(LLAMA_BUILD_MTMD           ON  CACHE BOOL "" FORCE)
set(LLAMA_SUBPROCESS           OFF CACHE BOOL "" FORCE)
set(MTMD_VIDEO                 OFF CACHE BOOL "" FORCE)

add_subdirectory(third_party/llama.cpp EXCLUDE_FROM_ALL)

find_package(CUDAToolkit REQUIRED)

# ------------------------------------------------------------------- target
set(HT_SOURCES
    core/api.cpp
    core/backend.cpp
    core/model.cpp
    core/chat.cpp
    core/kv_prefix_cache.cpp
    core/embed.cpp
    core/completion.cpp
    core/crash.cpp
)

add_library(selenode_runtime_1 SHARED ${HT_SOURCES})

target_include_directories(selenode_runtime_1 PRIVATE
    ${CMAKE_CURRENT_SOURCE_DIR}/include
    ${CMAKE_CURRENT_SOURCE_DIR}/core
)

target_link_libraries(selenode_runtime_1 PRIVATE
    llama
    llama-common
    ggml
    mtmd
    vendor::nlohmann
)

target_link_libraries(selenode_runtime_1 PRIVATE
    CUDA::cudart
    CUDA::cublas
    CUDA::cublasLt
    CUDA::cuda_driver
)

set_target_properties(selenode_runtime_1 PROPERTIES
    OUTPUT_NAME "selenode_runtime_1"
    PREFIX ""
    RUNTIME_OUTPUT_DIRECTORY "${CMAKE_BINARY_DIR}/bin"
    LIBRARY_OUTPUT_DIRECTORY "${CMAKE_BINARY_DIR}/bin"
    ARCHIVE_OUTPUT_DIRECTORY "${CMAKE_BINARY_DIR}/lib"
)

if (MSVC)
    target_compile_options(selenode_runtime_1 PRIVATE /W3)
    # 崩溃现场落盘（core/crash.cpp）
    target_link_libraries(selenode_runtime_1 PRIVATE dbghelp)
    # llama.h 的旧版 batch API 仍可用，仅抑制弃用告警。
    target_compile_definitions(selenode_runtime_1 PRIVATE _SILENCE_CXX17_CODECVT_HEADER_DEPRECATION_WARNING)
endif()
