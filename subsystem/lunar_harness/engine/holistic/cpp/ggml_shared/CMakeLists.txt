cmake_minimum_required(VERSION 3.24)

# 统一 ggml 1.0 共享库的独立构建工程。
#
# 上游 ggml 以“源码根目录即本工程”为条件走 standalone 分支，而 vendored 副本不含
# ggml.pc.in；这里用包装工程把 ggml 作为子目录构建，只产出 ggml*.dll/.lib。
project(ggml_shared LANGUAGES C CXX)

set(CMAKE_CXX_STANDARD 17)
set(CMAKE_CXX_STANDARD_REQUIRED ON)

set(BUILD_SHARED_LIBS    ON  CACHE BOOL "" FORCE)
set(GGML_BACKEND_DL      OFF CACHE BOOL "" FORCE)
set(GGML_BUILD_TESTS     OFF CACHE BOOL "" FORCE)
set(GGML_BUILD_EXAMPLES  OFF CACHE BOOL "" FORCE)
set(GGML_CUDA            ON  CACHE BOOL "" FORCE)
set(GGML_CUDA_NCCL       OFF CACHE BOOL "" FORCE)
set(GGML_VULKAN          ON  CACHE BOOL "" FORCE)
set(GGML_CCACHE          OFF CACHE BOOL "" FORCE)

add_subdirectory("${CMAKE_CURRENT_SOURCE_DIR}/../third_party/llama.cpp/ggml"
                 "${CMAKE_BINARY_DIR}/ggml")
