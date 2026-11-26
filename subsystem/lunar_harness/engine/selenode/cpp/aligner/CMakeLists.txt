# selenode_runtime_6.dll：歌词强制对齐（Qwen3-ForcedAligner）+ 人声分离（Spleeter）。
#
# 两部分来源不同：
#   - 对齐：qwen3-asr.cpp 的 GGML 实现，仅用 CPU 跑，链接统一 ggml；
#   - 分离：Spleeter 2stems 的 ONNX 导出，走 ONNX Runtime（CPU）。
#
# 构建前需要 build/onnxruntime 开发包（include/、lib/onnxruntime.lib、bin/），
# 由 -DHT_ALIGN_ONNXRUNTIME_PATH=<dir> 指定。
cmake_minimum_required(VERSION 3.24)

project(selenode_runtime_6 LANGUAGES C CXX)

set(CMAKE_CXX_STANDARD 17)
set(CMAKE_CXX_STANDARD_REQUIRED ON)
set(CMAKE_CXX_EXTENSIONS OFF)

if (MSVC)
    add_compile_options("$<$<COMPILE_LANGUAGE:C>:/utf-8>")
    add_compile_options("$<$<COMPILE_LANGUAGE:CXX>:/utf-8>")
    add_compile_options("$<$<COMPILE_LANGUAGE:C>:/bigobj>")
    add_compile_options("$<$<COMPILE_LANGUAGE:CXX>:/bigobj>")
    add_compile_options("$<$<COMPILE_LANGUAGE:CXX>:/arch:AVX2>")
    add_compile_definitions(_CRT_SECURE_NO_WARNINGS _USE_MATH_DEFINES NOMINMAX WIN32_LEAN_AND_MEAN)
endif()

# --------------------------------------------------------------- 统一 ggml
# 对齐器只用 CPU 后端，但仍链接同一份共享 ggml，保持进程内只有一份 ggml。
include(${CMAKE_CURRENT_SOURCE_DIR}/../cmake/ggml_external.cmake)

add_subdirectory("${CMAKE_CURRENT_SOURCE_DIR}/../third_party/llama.cpp/vendor/nlohmann"
                 "${CMAKE_BINARY_DIR}/nlohmann")

set(HT_ALIGN_ONNXRUNTIME_PATH "" CACHE PATH "ONNX Runtime 开发包根目录（含 include/lib/bin）")
if (NOT HT_ALIGN_ONNXRUNTIME_PATH)
    message(FATAL_ERROR
        "缺少 ONNX Runtime 开发包：请传 -DHT_ALIGN_ONNXRUNTIME_PATH=<目录>"
        "（目录下应有 include/onnxruntime_cxx_api.h、lib/onnxruntime.lib）。")
endif()
get_filename_component(ONNXRUNTIME_PATH "${HT_ALIGN_ONNXRUNTIME_PATH}" ABSOLUTE)

# ------------------------------------------------------------------- target
set(HT_ALIGN_SOURCES
    src/forced_aligner.cpp
    src/mel_spectrogram.cpp
    src/separate.cpp
    src/align_api.cpp
)

add_library(selenode_runtime_6 SHARED ${HT_ALIGN_SOURCES})

if (WIN32)
    target_sources(selenode_runtime_6 PRIVATE src/selenode_runtime_6.def)
endif()

target_include_directories(selenode_runtime_6 PRIVATE
    ${CMAKE_CURRENT_SOURCE_DIR}/src
    ${CMAKE_CURRENT_SOURCE_DIR}/../include
    ${ONNXRUNTIME_PATH}/include
)

target_link_libraries(selenode_runtime_6 PRIVATE
    ggml
    vendor::nlohmann
    "${ONNXRUNTIME_PATH}/lib/onnxruntime.lib"
)

set_target_properties(selenode_runtime_6 PROPERTIES
    OUTPUT_NAME "selenode_runtime_6"
    PREFIX ""
    RUNTIME_OUTPUT_DIRECTORY "${CMAKE_BINARY_DIR}/bin"
    LIBRARY_OUTPUT_DIRECTORY "${CMAKE_BINARY_DIR}/bin"
    ARCHIVE_OUTPUT_DIRECTORY "${CMAKE_BINARY_DIR}/lib"
)

if (MSVC)
    target_compile_options(selenode_runtime_6 PRIVATE /W3)
    # 对齐器源码原是 GCC 编译，个别未使用参数/变量告警不影响结果。
    target_compile_options(selenode_runtime_6 PRIVATE /wd4244 /wd4267 /wd4996)
endif()

# ONNX Runtime 运行库放到 DLL 同目录：Go 侧以 LOAD_WITH_ALTERED_SEARCH_PATH 装载。
if (EXISTS "${ONNXRUNTIME_PATH}/bin")
    file(GLOB _ORT_RUNTIME_DLLS "${ONNXRUNTIME_PATH}/bin/onnxruntime*.dll")
    if (_ORT_RUNTIME_DLLS)
        add_custom_command(TARGET selenode_runtime_6 POST_BUILD
            COMMAND ${CMAKE_COMMAND} -E copy_if_different
                ${_ORT_RUNTIME_DLLS}
                "$<TARGET_FILE_DIR:selenode_runtime_6>"
            COMMENT "[Post-Build] 复制 ONNX Runtime 运行库")
    endif()
endif()
