cmake_minimum_required(VERSION 3.24)

project(holistic_thinking_image LANGUAGES C CXX)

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
# 与 core / tts 共用同一份共享 ggml；sd.cpp 使用上游 ggml 兼容层。
include(${CMAKE_CURRENT_SOURCE_DIR}/../cmake/ggml_external.cmake)

# ------------------------------------------------------------ stable-diffusion.cpp
# 只构建静态 sd；examples 会额外编译 sd-cli 与 server，图像 DLL 不需要。
set(BUILD_SHARED_LIBS        OFF CACHE BOOL "" FORCE)
set(SD_BUILD_SHARED_LIBS     OFF CACHE BOOL "" FORCE)
set(SD_BUILD_EXAMPLES        OFF CACHE BOOL "" FORCE)
set(SD_WEBP                  OFF CACHE BOOL "" FORCE)
set(SD_WEBM                  OFF CACHE BOOL "" FORCE)
set(SD_CUDA                  ON  CACHE BOOL "" FORCE)
set(SD_USE_SYSTEM_GGML       ON  CACHE BOOL "" FORCE)
set(SD_USE_UPSTREAM_GGML     ON  CACHE BOOL "" FORCE)
set(SD_GGML_SOURCE_DIR "${CMAKE_CURRENT_SOURCE_DIR}/../third_party/llama.cpp/ggml"
    CACHE PATH "" FORCE)

add_subdirectory("${CMAKE_CURRENT_SOURCE_DIR}/../third_party/stable-diffusion.cpp"
                 "${CMAKE_BINARY_DIR}/stable-diffusion.cpp")

find_package(CUDAToolkit REQUIRED)

# ------------------------------------------------------------------- target
set(HT_IMAGE_SOURCES
    src/api.cpp
    src/image.cpp
    src/codec.cpp
)

add_library(holistic_thinking_2 SHARED ${HT_IMAGE_SOURCES})

target_include_directories(holistic_thinking_2 PRIVATE
    ${CMAKE_CURRENT_SOURCE_DIR}/../include
    ${CMAKE_CURRENT_SOURCE_DIR}/src
)

target_link_libraries(holistic_thinking_2 PRIVATE
    stable-diffusion
    ggml
    CUDA::cudart
    CUDA::cublas
    CUDA::cublasLt
    CUDA::cuda_driver
)

set_target_properties(holistic_thinking_2 PROPERTIES
    OUTPUT_NAME "holistic_thinking_2"
    PREFIX ""
    RUNTIME_OUTPUT_DIRECTORY "${CMAKE_BINARY_DIR}/bin"
    LIBRARY_OUTPUT_DIRECTORY "${CMAKE_BINARY_DIR}/bin"
    ARCHIVE_OUTPUT_DIRECTORY "${CMAKE_BINARY_DIR}/lib"
)

if (MSVC)
    target_compile_options(holistic_thinking_2 PRIVATE /W3)
endif()
