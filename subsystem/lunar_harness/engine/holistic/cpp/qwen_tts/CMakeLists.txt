cmake_minimum_required(VERSION 3.24)

project(holistic_thinking_3 LANGUAGES C CXX)

set(CMAKE_CXX_STANDARD 17)
set(CMAKE_CXX_STANDARD_REQUIRED ON)
set(CMAKE_CXX_EXTENSIONS OFF)

if (MSVC)
    add_compile_options("$<$<COMPILE_LANGUAGE:C>:/utf-8>")
    add_compile_options("$<$<COMPILE_LANGUAGE:CXX>:/utf-8>")
    add_compile_options("$<$<COMPILE_LANGUAGE:C>:/bigobj>")
    add_compile_options("$<$<COMPILE_LANGUAGE:CXX>:/bigobj>")
    add_compile_options("$<$<COMPILE_LANGUAGE:CXX>:/arch:AVX2>")
endif()
add_compile_definitions(_CRT_SECURE_NO_WARNINGS _USE_MATH_DEFINES NOMINMAX WIN32_LEAN_AND_MEAN)

option(QWEN3_TTS_TIMING "Enable detailed timing instrumentation" OFF)
if (QWEN3_TTS_TIMING)
    add_compile_definitions(QWEN3_TTS_TIMING)
endif()

# --------------------------------------------------------------- 统一 ggml
# 与 core / image / omnivoice 共用同一份共享 ggml（含 CUDA 与 Vulkan 后端）。
include(${CMAKE_CURRENT_SOURCE_DIR}/../cmake/ggml_external.cmake)

add_subdirectory("${CMAKE_CURRENT_SOURCE_DIR}/../third_party/llama.cpp/vendor/nlohmann"
                 "${CMAKE_BINARY_DIR}/nlohmann")

find_package(OpenMP REQUIRED)

# ------------------------------------------------------------------- target
set(HT_TTS_SOURCES
    src/text_tokenizer.cpp
    src/gguf_loader.cpp
    src/tts_transformer.cpp
    src/audio_tokenizer_encoder.cpp
    src/audio_tokenizer_decoder.cpp
    src/qwen3_tts.cpp
    src/qwen3tts_c_api.cpp
    src/speech_api.cpp
    src/coreml_code_predictor_stub.cpp
)

add_library(holistic_thinking_3 SHARED ${HT_TTS_SOURCES})

if (WIN32)
    target_sources(holistic_thinking_3 PRIVATE src/qwen3tts.def)
endif()

target_include_directories(holistic_thinking_3 PRIVATE
    ${CMAKE_CURRENT_SOURCE_DIR}/src
    ${CMAKE_CURRENT_SOURCE_DIR}/../include
)

target_link_libraries(holistic_thinking_3 PRIVATE
    ggml
    OpenMP::OpenMP_CXX
    vendor::nlohmann
)

set_target_properties(holistic_thinking_3 PROPERTIES
    OUTPUT_NAME "holistic_thinking_3"
    PREFIX ""
    RUNTIME_OUTPUT_DIRECTORY "${CMAKE_BINARY_DIR}/bin"
    LIBRARY_OUTPUT_DIRECTORY "${CMAKE_BINARY_DIR}/bin"
    ARCHIVE_OUTPUT_DIRECTORY "${CMAKE_BINARY_DIR}/lib"
)

if (MSVC)
    target_compile_options(holistic_thinking_3 PRIVATE /W3)
endif()
