# selenode_runtime_9.dll：GPT-SoVITS-cpp（ONNX Runtime）原生适配层。
#
# 与 1/2/3/4 号库同一套 ht_* C ABI；上游 gsv_lib 作为静态库被编进本 DLL，
# 由 cpp/gpt_sovits/src/speech_api.cpp 承担模型装载与语音合成桥接。
#
# 与其它语音库不同，本目标不依赖 ggml，而是链接 ONNX Runtime：
# 构建前需准备 Windows 版 ONNX Runtime 开发包（include/onnxruntime_cxx_api.h、
# lib/onnxruntime.lib、bin/onnxruntime*.dll），并传 -DONNXRUNTIME_PATH=<dir>。

cmake_minimum_required(VERSION 3.24)

project(selenode_runtime_9 LANGUAGES C CXX)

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

option(HT_GSV_CUDA "为 GPT-SoVITS 启用 CUDA（需 CUDA Toolkit 与 GPU 版 ONNX Runtime）" OFF)
set(HT_GSV_ONNXRUNTIME_PATH "" CACHE PATH "ONNX Runtime 开发包根目录（含 include/lib/bin）")

if (NOT HT_GSV_ONNXRUNTIME_PATH)
    message(FATAL_ERROR
        "缺少 ONNX Runtime 开发包：请传 -DHT_GSV_ONNXRUNTIME_PATH=<目录>"
        "（目录下应有 include/onnxruntime_cxx_api.h、lib/onnxruntime.lib）。")
endif()
get_filename_component(ONNXRUNTIME_PATH "${HT_GSV_ONNXRUNTIME_PATH}" ABSOLUTE)

# ---------------------------------------------------------------- 上游 gsv_lib
# 上游自带示例与测试，这里只构建静态推理库；res/ 由构建脚本复制到运行目录。
set(NO_TEST            ON  CACHE BOOL "" FORCE)
set(USE_ONNX           ON  CACHE BOOL "" FORCE)
set(USE_TENSORRT       OFF CACHE BOOL "" FORCE)
set(USE_SYSTEM_ONNXRUNTIME OFF CACHE BOOL "" FORCE)
set(ENABLE_CUDA        ${HT_GSV_CUDA} CACHE BOOL "" FORCE)
set(ONNXRUNTIME_PATH   ${ONNXRUNTIME_PATH} CACHE PATH "" FORCE)

add_subdirectory(
    "${CMAKE_CURRENT_SOURCE_DIR}/../third_party/gpt-sovits-cpp"
    "${CMAKE_BINARY_DIR}/gpt_sovits_cpp"
)

# ------------------------------------------------------------------- target
set(HT_GSV_SOURCES
    src/speech_api.cpp
)

add_library(selenode_runtime_9 SHARED ${HT_GSV_SOURCES})

target_include_directories(selenode_runtime_9 PRIVATE
    ${CMAKE_CURRENT_SOURCE_DIR}/src
    ${CMAKE_CURRENT_SOURCE_DIR}/../include
    ${CMAKE_CURRENT_SOURCE_DIR}/../third_party/gpt-sovits-cpp/include
)

# nlohmann/json 使用统一 llama.cpp 里的 vendored 头文件，避免再引一份 JSON 依赖。
add_subdirectory(
    "${CMAKE_CURRENT_SOURCE_DIR}/../third_party/llama.cpp/vendor/nlohmann"
    "${CMAKE_BINARY_DIR}/nlohmann"
)

target_link_libraries(selenode_runtime_9 PRIVATE
    gsv_lib
    vendor::nlohmann
)

if (WIN32)
    # tokenizers_c（Rust std）用到 WaitOnAddress/WakeByAddress*，在 synchronization.lib。
    target_link_libraries(selenode_runtime_9 PRIVATE synchronization)
endif()

set_target_properties(selenode_runtime_9 PROPERTIES
    OUTPUT_NAME "selenode_runtime_9"
    PREFIX ""
    # 依赖子树（cppmodule 的 base.cmake）统一静态 CRT，本目标必须一致，
    # 否则链接时报 LNK2038 MT/MD 不匹配。
    MSVC_RUNTIME_LIBRARY "MultiThreaded$<$<CONFIG:Debug>:Debug>"
    RUNTIME_OUTPUT_DIRECTORY "${CMAKE_BINARY_DIR}/bin"
    LIBRARY_OUTPUT_DIRECTORY "${CMAKE_BINARY_DIR}/bin"
    ARCHIVE_OUTPUT_DIRECTORY "${CMAKE_BINARY_DIR}/lib"
)

if (MSVC)
    target_compile_options(selenode_runtime_9 PRIVATE /W3)
endif()

# 把 ONNX Runtime 运行库放到 DLL 同目录：Go 侧以
# LOAD_WITH_ALTERED_SEARCH_PATH 装载，同目录依赖才会被解析。
if (EXISTS "${ONNXRUNTIME_PATH}/bin")
    file(GLOB _ORT_RUNTIME_DLLS "${ONNXRUNTIME_PATH}/bin/onnxruntime*.dll")
    if (_ORT_RUNTIME_DLLS)
        add_custom_command(TARGET selenode_runtime_9 POST_BUILD
            COMMAND ${CMAKE_COMMAND} -E copy_if_different
                ${_ORT_RUNTIME_DLLS}
                "$<TARGET_FILE_DIR:selenode_runtime_9>"
            COMMENT "[Post-Build] 复制 ONNX Runtime 运行库")
    endif()
endif()
