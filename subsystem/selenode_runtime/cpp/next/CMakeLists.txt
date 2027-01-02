# 新运行时（Selenode Next）构建入口。
#
# 只依赖共享内核产物（subsystem/lunar_build/out/kernel/dist），不引用任何历史构建树；
# 构建目录由构建入口指定为 subsystem/lunar_build/out/next。
cmake_minimum_required(VERSION 3.24)

project(selenode_next LANGUAGES C CXX)

include(${CMAKE_CURRENT_SOURCE_DIR}/../cmake/build_acceleration.cmake)

set(CMAKE_CXX_STANDARD 17)
set(CMAKE_CXX_STANDARD_REQUIRED ON)
set(CMAKE_CXX_EXTENSIONS OFF)

if (MSVC)
    add_compile_options("$<$<COMPILE_LANGUAGE:C>:/utf-8>")
    add_compile_options("$<$<COMPILE_LANGUAGE:CXX>:/utf-8>")
    add_compile_options("$<$<COMPILE_LANGUAGE:CUDA>:-Xcompiler=/utf-8>")
    add_compile_options("$<$<COMPILE_LANGUAGE:C>:/bigobj>")
    add_compile_options("$<$<COMPILE_LANGUAGE:CXX>:/bigobj>")
    add_compile_definitions(_CRT_SECURE_NO_WARNINGS _USE_MATH_DEFINES NOMINMAX WIN32_LEAN_AND_MEAN)
endif()

# 共享内核：runtime-kernel.ps1 的产物（include + 各后端导入库）。
set(SELENODE_KERNEL_DIST "${CMAKE_CURRENT_SOURCE_DIR}/../../../lunar_build/out/kernel/dist"
    CACHE PATH "共享内核产物目录（include/lib/bin）")
if (NOT EXISTS "${SELENODE_KERNEL_DIST}/include/selenode_kernel.h")
    message(FATAL_ERROR "找不到共享内核产物: ${SELENODE_KERNEL_DIST}（先运行 runtime-kernel.ps1）")
endif()

# 统一内核导入目标与编译期布局（SN_MAX_NAME 必须与内核一致）。
include(${CMAKE_CURRENT_SOURCE_DIR}/../cmake/kernel_external.cmake)

# ---------------------------------------------------------------- jinja
# GGUF 聊天模板用的 Jinja 解释器（独立实现，不链接内核）。
add_library(selenode_jinja STATIC
    ../jinja/json.cpp
    ../jinja/unicode.cpp
    ../jinja/jinja/caps.cpp
    ../jinja/jinja/lexer.cpp
    ../jinja/jinja/parser.cpp
    ../jinja/jinja/runtime.cpp
    ../jinja/jinja/string.cpp
    ../jinja/jinja/value.cpp
)
target_include_directories(selenode_jinja SYSTEM PUBLIC
    ${CMAKE_CURRENT_SOURCE_DIR}/../jinja
    ${SELENODE_KERNEL_DIST}/include
)
target_include_directories(selenode_jinja PRIVATE
    ${CMAKE_CURRENT_SOURCE_DIR}/..
)

# ---------------------------------------------------------------- libwebp
# 动态 WebP（ANMF）解码：BSD-3-Clause，只启用静态库与 demux，不构建任何命令行工具。
set(BUILD_SHARED_LIBS OFF CACHE BOOL "" FORCE)
set(WEBP_BUILD_ANIM_UTILS OFF CACHE BOOL "" FORCE)
set(WEBP_BUILD_CWEBP OFF CACHE BOOL "" FORCE)
set(WEBP_BUILD_DWEBP OFF CACHE BOOL "" FORCE)
set(WEBP_BUILD_GIF2WEBP OFF CACHE BOOL "" FORCE)
set(WEBP_BUILD_IMG2WEBP OFF CACHE BOOL "" FORCE)
set(WEBP_BUILD_VWEBP OFF CACHE BOOL "" FORCE)
set(WEBP_BUILD_WEBPINFO OFF CACHE BOOL "" FORCE)
set(WEBP_BUILD_LIBWEBPMUX OFF CACHE BOOL "" FORCE)
set(WEBP_BUILD_WEBPMUX OFF CACHE BOOL "" FORCE)
set(WEBP_BUILD_EXTRAS OFF CACHE BOOL "" FORCE)
set(WEBP_USE_THREAD OFF CACHE BOOL "" FORCE)
add_subdirectory("${CMAKE_CURRENT_SOURCE_DIR}/../webp"
                 "${CMAKE_BINARY_DIR}/libwebp")

# ---------------------------------------------------------------- media
# 视觉输入的唯一入口：来源读取、解码、归一化、句柄叠印与编码。
add_library(selenode_media STATIC
    ../media/src/media.cpp
    ../media/src/source.cpp
    ../media/src/probe.cpp
    ../media/src/image.cpp
    ../media/src/ffmpeg.cpp
    ../media/src/webp_anim.cpp
    ../media/src/text_overlay.cpp
    ../media/src/stb_impl.cpp
    ../httplib/httplib.cpp
)
target_include_directories(selenode_media PUBLIC
    ${CMAKE_CURRENT_SOURCE_DIR}/../include
    ${CMAKE_CURRENT_SOURCE_DIR}/..
    ${CMAKE_CURRENT_SOURCE_DIR}/../image/support
)
target_include_directories(selenode_media PRIVATE
    ${CMAKE_CURRENT_SOURCE_DIR}/../webp/src
)
target_link_libraries(selenode_media PUBLIC webpdemux)
if (WIN32)
    target_link_libraries(selenode_media PUBLIC ws2_32 gdi32 user32 winhttp)
endif()

# ---------------------------------------------------------------- core
add_library(selenode_core STATIC
    ../foundation/src/tensor.cpp
    ../foundation/src/context.cpp
    ../foundation/src/graph.cpp
    ../foundation/src/backend.cpp
    ../foundation/src/gguf_file.cpp
    ../foundation/src/unicode.cpp
    ../foundation/src/unicode_data.cpp
    ../operator/src/ops.cpp
    ../model/src/bpe_tokenizer.cpp
    ../model/src/chat_template.cpp
    ../kvstore/src/kv_store.cpp
    ../kvstore/src/kv_disk.cpp
    ../kvstore/src/kv_spill_store.cpp
    ../model/src/model_factory.cpp
    ../model/src/sampling.cpp
    ../kvstore/src/kv_stats.cpp
    ../kvstore/src/kv_policy.cpp
    ../model/causal/qwen3/qwen3.cpp
    ../model/causal/qwen3/qwen3vl.cpp
    ../model/causal/qwen3/qwen3vl_vision.cpp
    ../model/causal/qwen3/qwen3asr_audio.cpp
    ../model/causal/qwen35/qwen35.cpp
    ../model/causal/qwen35/qwen35_audio_adapter.cpp
    ../model/causal/qwen35/qwen35_embed.cpp
    ../model/causal/qwen35/qwen35_concept_reverse.cpp
    ../model/causal/qwen35/qwen35_lora.cpp
    ../model/causal/qwen35/qwen35_engram.cpp
    ../model/causal/qwen35/qwen35_tts_bridge.cpp
    ../model/causal/qwen36/qwen36.cpp
    ../model/causal/qwen4exp/qwen4exp.cpp
    ../model/causal/gemma4/gemma4.cpp
    ../model/causal/gemma4/gemma4_vision.cpp
)

target_include_directories(selenode_core PUBLIC
    ${CMAKE_CURRENT_SOURCE_DIR}/../include
    ${SELENODE_KERNEL_DIST}/include
)
target_include_directories(selenode_core PRIVATE
    ${CMAKE_CURRENT_SOURCE_DIR}/..
    ${CMAKE_CURRENT_SOURCE_DIR}/../nlohmann
)

target_link_libraries(selenode_core PUBLIC
    selenode_jinja
    selenode_kernel
)

# ---------------------------------------------------------------- 能力分支
# 原先独立成 _2.._6 的能力库全部并入主库，不再有第二个运行时侧车。
# 这里按能力建静态库，最终只产出一个 selenode_runtime.dll。

find_package(OpenMP REQUIRED)
find_package(Threads REQUIRED)

# --- 图像引擎（Qwen Image 扩散 + VAE + 文本编码器 + ESRGAN） ---
add_subdirectory("${CMAKE_CURRENT_SOURCE_DIR}/../image"
                 "${CMAKE_BINARY_DIR}/image")

find_package(CUDAToolkit REQUIRED)

# ---------------------------------------------------------------- qwen4 引擎
# qwen4 的唯一推理实现：内核源码在 kernel/src，算子与宿主入口在 operator/src，
# 编成静态库直接链进 selenode_runtime.dll —— 同进程、同一个 CUDA 上下文，没有独立的引擎 DLL
# 与独立构建树。中间目录位于 ${CMAKE_BINARY_DIR}/snk 与 ${CMAKE_BINARY_DIR}/snk_geometry。
set(SNK_ENABLE_CUDA ON CACHE BOOL "" FORCE)
set(SNK_BUILD_TESTS OFF CACHE BOOL "" FORCE)
set(SNK_GEOMETRY q4_lite CACHE STRING "" FORCE)
set(SNK_OWN_CPU_QUANT OFF CACHE BOOL "" FORCE)
set(SNK_NATIVE_EXPERTS ON CACHE BOOL "" FORCE)
if (NOT DEFINED CMAKE_CUDA_ARCHITECTURES)
    # 与内核（cpp/kernel/CMakeLists.txt）保持同一份架构清单：75/80 出 PTX，86/89/120a 出实码。
    # 不能默认 native：那会把构建机自己的显卡烧进 selenode_runtime.dll（在 RTX 40 上配上就只含 sm_89，
    # 拿到 RTX 3080 Ti 上直接报 "no kernel image is available"）。
    set(CMAKE_CUDA_ARCHITECTURES "75-virtual;80-virtual;86-real;89-real;120a-real" CACHE STRING "CUDA 架构（qwen4 引擎）" FORCE)
endif ()
add_subdirectory("${CMAKE_CURRENT_SOURCE_DIR}/../kernel/src"
                 "${CMAKE_BINARY_DIR}/snk")

# --- 扩散（DiT + VAE + Qwen3-VL 文本编码器 + euler/CFG；同一上下文内含 4x 放大） ---
add_library(selenode_diffusion STATIC
    ../model/diffusion/api.cpp
    ../model/diffusion/image.cpp
    ../model/diffusion/codec.cpp
    ../model/diffusion/upscale.cpp
)
target_include_directories(selenode_diffusion PRIVATE
    ${CMAKE_CURRENT_SOURCE_DIR}/../include
    ${CMAKE_CURRENT_SOURCE_DIR}/../model/diffusion
    ${CMAKE_CURRENT_SOURCE_DIR}/../nlohmann
    ${CMAKE_CURRENT_SOURCE_DIR}/../image/support
    ${CMAKE_CURRENT_SOURCE_DIR}/../image/src
    ${CMAKE_CURRENT_SOURCE_DIR}/..
)
target_link_libraries(selenode_diffusion PRIVATE
    selenode_image
)

# --- Qwen3-TTS（AR LM + code predictor + 音频 tokenizer） ---
add_library(selenode_qwen_tts STATIC
    ../model/tts/qwen3/backend.cpp
    ../model/tts/qwen3/tts_transformer.cpp
    ../model/tts/qwen3/audio_tokenizer_encoder.cpp
    ../model/tts/qwen3/audio_tokenizer_decoder.cpp
    ../model/tts/qwen3/qwen3_tts.cpp
    ../model/tts/qwen3/qwen3tts_c_api.cpp
    ../model/tts/qwen3/speech_api.cpp
    ../model/tts/qwen3/coreml_code_predictor_stub.cpp
)
target_include_directories(selenode_qwen_tts PRIVATE
    ${CMAKE_CURRENT_SOURCE_DIR}/../include
    ${CMAKE_CURRENT_SOURCE_DIR}/../model/tts/qwen3
    ${CMAKE_CURRENT_SOURCE_DIR}/..
)
target_link_libraries(selenode_qwen_tts PRIVATE
    selenode_core
    selenode_kernel
    OpenMP::OpenMP_CXX
)

# --- OmniVoice（MaskGIT + DAC/RVQ + BPE） ---
set(OMNIVOICE_VERSION_FILE "${CMAKE_CURRENT_BINARY_DIR}/version.h")
if (NOT EXISTS "${OMNIVOICE_VERSION_FILE}")
    file(WRITE "${OMNIVOICE_VERSION_FILE}"
         "#pragma once\n#define OMNIVOICE_VERSION \"selenode_runtime\"\n")
endif()
add_library(selenode_omnivoice STATIC
    ../model/tts/omnivoice/omnivoice.cpp
    ../model/tts/omnivoice/pipeline-codec.cpp
    ../model/tts/omnivoice/pipeline-tts.cpp
    ../model/tts/omnivoice/speech_api.cpp
)
target_compile_definitions(selenode_omnivoice PRIVATE OMNIVOICE_STATIC)
target_include_directories(selenode_omnivoice PRIVATE
    ${CMAKE_CURRENT_SOURCE_DIR}/../include
    ${CMAKE_CURRENT_SOURCE_DIR}/../model/tts/omnivoice
    ${CMAKE_CURRENT_BINARY_DIR}
    ${CMAKE_CURRENT_SOURCE_DIR}/..
)
target_link_libraries(selenode_omnivoice PRIVATE
    selenode_core
    selenode_kernel
    Threads::Threads
)

# --- MiniMax Music 3（AR LM + RVQ depth + cond + DiT + flow VAE） ---
# 实现与资源都收在 model/music 目录内。
add_library(selenode_music STATIC
    ../model/music/pipeline.cpp
    ../model/music/model-store.cpp
    ../model/music/request.cpp
    ../model/music/yyjson/yyjson.c
    ../model/music/music_api.cpp
)
target_include_directories(selenode_music PRIVATE
    ${CMAKE_CURRENT_SOURCE_DIR}/../include
    ${CMAKE_CURRENT_SOURCE_DIR}/../model/music
    ${CMAKE_CURRENT_SOURCE_DIR}/../model/music/yyjson
    ${CMAKE_CURRENT_SOURCE_DIR}/../nlohmann
    ${CMAKE_CURRENT_SOURCE_DIR}/..
)
target_link_libraries(selenode_music PRIVATE
    selenode_kernel
    Threads::Threads
)

# --- Qwen3 ForcedAligner（mel + 对齐 DP） ---
add_library(selenode_align STATIC
    ../model/align/forced_aligner.cpp
    ../model/align/mel_spectrogram.cpp
    ../channel/audio/audio_io.cpp
    ../model/align/align_api.cpp
)
target_include_directories(selenode_align PRIVATE
    ${CMAKE_CURRENT_SOURCE_DIR}/../include
    ${CMAKE_CURRENT_SOURCE_DIR}/../model/align
    ${CMAKE_CURRENT_SOURCE_DIR}/../channel/audio
    ${CMAKE_CURRENT_SOURCE_DIR}/..
)
target_link_libraries(selenode_align PRIVATE selenode_kernel)

# --- Spleeter 2stems 人声分离（SN 内核 + F16 GGUF） ---
add_library(selenode_separate STATIC
    ../model/separate/spleeter.cpp
    ../model/separate/separate.cpp
    ../channel/audio/audio_io.cpp
    ../model/separate/separate_api.cpp
)
target_include_directories(selenode_separate PRIVATE
    ${CMAKE_CURRENT_SOURCE_DIR}/../include
    ${CMAKE_CURRENT_SOURCE_DIR}/../model/separate
    ${CMAKE_CURRENT_SOURCE_DIR}/../channel/audio
    ${CMAKE_CURRENT_SOURCE_DIR}/../nlohmann
    ${CMAKE_CURRENT_SOURCE_DIR}/..
)
target_link_libraries(selenode_separate PRIVATE selenode_kernel)

# ---------------------------------------------------------------- runtime dll
# 主库：文本 + 图像 + 三套语音 + 音乐 + 对齐 + 人声分离，全部分支共用一份内核。
add_library(selenode_runtime SHARED ../abi/runtime_api.cpp)
target_include_directories(selenode_runtime PRIVATE
    ${CMAKE_CURRENT_SOURCE_DIR}/../include
    ${CMAKE_CURRENT_SOURCE_DIR}/..
)
target_link_libraries(selenode_runtime PRIVATE
    selenode_core
    selenode_media
    selenode_diffusion
    selenode_qwen_tts
    selenode_omnivoice
    selenode_music
    selenode_align
    selenode_separate
    qwen4exp_engine
    qwen36_engine
)
set_target_properties(selenode_runtime PROPERTIES OUTPUT_NAME selenode_runtime)

# ---------------------------------------------------------------- tests
add_executable(op_conformance tests/op_conformance.cpp)
target_link_libraries(op_conformance PRIVATE selenode_core)

add_executable(qwen3_check tests/qwen3_check.cpp)
target_link_libraries(qwen3_check PRIVATE selenode_core)

add_executable(qwen35_check tests/qwen35_check.cpp)
target_link_libraries(qwen35_check PRIVATE selenode_core)

add_executable(qwen35_parity_probe tests/qwen35_parity_probe.cpp)
target_link_libraries(qwen35_parity_probe PRIVATE selenode_core)
target_include_directories(qwen35_parity_probe PRIVATE
    ${CMAKE_CURRENT_SOURCE_DIR}/..
    ${CMAKE_CURRENT_SOURCE_DIR}/../nlohmann
)

add_executable(qwen35_vision_smoke tests/qwen35_vision_smoke.cpp)
target_link_libraries(qwen35_vision_smoke PRIVATE selenode_core selenode_media)
target_include_directories(qwen35_vision_smoke PRIVATE ${CMAKE_CURRENT_SOURCE_DIR}/..)

add_executable(qwen35_vision_chat tests/qwen35_vision_chat.cpp)
target_include_directories(qwen35_vision_chat PRIVATE ${CMAKE_CURRENT_SOURCE_DIR}/..)

add_executable(qwen35_audio_adapter_check tests/qwen35_audio_adapter_check.cpp)
target_link_libraries(qwen35_audio_adapter_check PRIVATE selenode_core)
target_include_directories(qwen35_audio_adapter_check PRIVATE ${CMAKE_CURRENT_SOURCE_DIR}/..)

add_executable(qwen35_audio_embedding_check tests/qwen35_audio_embedding_check.cpp)
target_link_libraries(qwen35_audio_embedding_check PRIVATE selenode_core)
target_include_directories(qwen35_audio_embedding_check PRIVATE ${CMAKE_CURRENT_SOURCE_DIR}/..)

add_executable(qwen35_lora_check tests/qwen35_lora_check.cpp)
target_link_libraries(qwen35_lora_check PRIVATE selenode_core)
target_include_directories(qwen35_lora_check PRIVATE ${CMAKE_CURRENT_SOURCE_DIR}/..)

add_executable(qwen35_engram_check tests/qwen35_engram_check.cpp)
target_link_libraries(qwen35_engram_check PRIVATE selenode_core)
target_include_directories(qwen35_engram_check PRIVATE ${CMAKE_CURRENT_SOURCE_DIR}/..)

add_executable(qwen35_token_fingerprint tests/qwen35_token_fingerprint.cpp)
target_link_libraries(qwen35_token_fingerprint PRIVATE selenode_core)
target_include_directories(qwen35_token_fingerprint PRIVATE ${CMAKE_CURRENT_SOURCE_DIR}/..)

add_executable(qwen35_tts_bridge_check tests/qwen35_tts_bridge_check.cpp)
target_link_libraries(qwen35_tts_bridge_check PRIVATE selenode_core)
target_include_directories(qwen35_tts_bridge_check PRIVATE ${CMAKE_CURRENT_SOURCE_DIR}/..)

add_executable(gemma4_check tests/gemma4_check.cpp)
target_link_libraries(gemma4_check PRIVATE selenode_core)

add_executable(qwen3vl_check tests/qwen3vl_check.cpp)
target_link_libraries(qwen3vl_check PRIVATE selenode_core)

add_executable(qwen3vl_hidden_check tests/qwen3vl_hidden_check.cpp)
target_link_libraries(qwen3vl_hidden_check PRIVATE selenode_core)

add_executable(tts_hidden_bridge_check tests/tts_hidden_bridge_check.cpp)
target_include_directories(tts_hidden_bridge_check PRIVATE
    ${CMAKE_CURRENT_SOURCE_DIR}/..
    ${CMAKE_CURRENT_SOURCE_DIR}/../model/tts/qwen3
)
target_link_libraries(tts_hidden_bridge_check PRIVATE selenode_qwen_tts selenode_core)

add_executable(logits_check tests/logits_check.cpp)
target_link_libraries(logits_check PRIVATE selenode_core)

add_executable(kv_snapshot_check tests/kv_snapshot_check.cpp)
target_link_libraries(kv_snapshot_check PRIVATE selenode_core)

add_executable(kv_disk_check tests/kv_disk_check.cpp)
target_link_libraries(kv_disk_check PRIVATE selenode_core)

add_executable(weight_type_check tests/weight_type_check.cpp)
target_link_libraries(weight_type_check PRIVATE selenode_core)

add_executable(tokenizer_check tests/tokenizer_check.cpp)
target_link_libraries(tokenizer_check PRIVATE selenode_core)

add_executable(abi_smoke tests/abi_smoke.cpp)
target_include_directories(abi_smoke PRIVATE
    ${CMAKE_CURRENT_SOURCE_DIR}/..
)
add_dependencies(abi_smoke selenode_runtime)

add_executable(chat_tools_check tests/chat_tools_check.cpp)
target_include_directories(chat_tools_check PRIVATE
    ${CMAKE_CURRENT_SOURCE_DIR}/..
)
add_dependencies(chat_tools_check selenode_runtime)

add_executable(vision_check tests/vision_check.cpp)
target_include_directories(vision_check PRIVATE
    ${CMAKE_CURRENT_SOURCE_DIR}/..
)

add_executable(asr_check tests/asr_check.cpp)
target_include_directories(asr_check PRIVATE
    ${CMAKE_CURRENT_SOURCE_DIR}/..
)

add_executable(asr_embedding_dump tests/asr_embedding_dump.cpp)
target_link_libraries(asr_embedding_dump PRIVATE selenode_core)

add_executable(qwen3vl_embedding_dump tests/qwen3vl_embedding_dump.cpp)
target_link_libraries(qwen3vl_embedding_dump PRIVATE selenode_core)

add_executable(qwen3_logits_dump tests/qwen3_logits_dump.cpp)
target_link_libraries(qwen3_logits_dump PRIVATE selenode_core)

add_executable(audio_chat_check tests/audio_chat_check.cpp)
target_include_directories(audio_chat_check PRIVATE
    ${CMAKE_CURRENT_SOURCE_DIR}/..
)

add_executable(asr_model_check tests/asr_model_check.cpp)
target_link_libraries(asr_model_check PRIVATE selenode_core)

add_executable(vision_bench tests/vision_bench.cpp)
target_link_libraries(vision_bench PRIVATE selenode_core)

add_executable(media_check tests/media_check.cpp)
target_link_libraries(media_check PRIVATE selenode_media)

# Spleeter 数值回归：固定输入 vs 固化 golden（tests/data/spleeter_golden.bin）
add_executable(spleeter_check tests/spleeter_check.cpp)
target_include_directories(spleeter_check PRIVATE ${CMAKE_CURRENT_SOURCE_DIR}/../model/separate)
target_link_libraries(spleeter_check PRIVATE selenode_separate)

# ---------------------------------------------------------------- tools（离线权重转换，不参与运行时链接）
add_executable(convert_spleeter ../../tools/convert_spleeter/convert_spleeter.cpp)

if (MSVC)
    # Third-party Jinja: its own sources carry an unused internal overload (C4505) and int64→int
    # narrowing in value.cpp (C4244). Neither is ours to rewrite, so both are scoped to this target.
    target_compile_options(selenode_jinja PRIVATE /W3 /wd4505 /wd4244)
    target_compile_options(selenode_core PRIVATE /W3)
    target_compile_options(op_conformance PRIVATE /W3)
    target_compile_options(qwen3_check PRIVATE /W3)
    target_compile_options(qwen35_check PRIVATE /W3)
    target_compile_options(gemma4_check PRIVATE /W3)
    target_compile_options(qwen3vl_check PRIVATE /W3)
    target_compile_options(logits_check PRIVATE /W3)
    target_compile_options(kv_snapshot_check PRIVATE /W3)
    target_compile_options(kv_disk_check PRIVATE /W3)
    target_compile_options(weight_type_check PRIVATE /W3)
    target_compile_options(tokenizer_check PRIVATE /W3)
    target_compile_options(abi_smoke PRIVATE /W3)
    target_compile_options(vision_check PRIVATE /W3)
    target_compile_options(media_check PRIVATE /W3)
    set_source_files_properties(../httplib/httplib.cpp
        PROPERTIES COMPILE_OPTIONS "/w")
endif()
