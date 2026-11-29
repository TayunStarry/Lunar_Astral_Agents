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
# 同时保留 CUDA 与 Vulkan 两个 GPU 后端：运行期由 core 的后端探测按
# CUDA → Vulkan → CPU 的顺序选择唯一后端，未选择的 GPU 后端不参与切层。
set(GGML_VULKAN          ON  CACHE BOOL "" FORCE)
# 直接作为子目录构建时绕过了 llama.cpp 顶层默认值，必须显式打开：
# CUDA graphs 与 llamafile 的 sgemm 都直接影响 decode 速度。
set(GGML_CUDA_GRAPHS     ON  CACHE BOOL "" FORCE)
set(GGML_LLAMAFILE       ON  CACHE BOOL "" FORCE)
set(GGML_CCACHE          OFF CACHE BOOL "" FORCE)

# 发布产物不能按编译机的指令集编死：GGML_NATIVE=ON 会把 /arch:AVX2（这里是 Zen3，
# 老 CPU 直接非法指令）甚至 AVX512 编死。固定 OFF，改为显式的 AVX2 基线：
# 这是 x86-64 桌面的事实下限（2013 年 Haswell / 全部 Zen 均支持），
# 同时保住 whisper / embedding 这类纯 CPU 模型的速度（SSE 基线会慢数倍）。
set(GGML_NATIVE          OFF CACHE BOOL "" FORCE)
set(GGML_SSE42           ON  CACHE BOOL "" FORCE)
set(GGML_AVX             ON  CACHE BOOL "" FORCE)
set(GGML_AVX2            ON  CACHE BOOL "" FORCE)
set(GGML_BMI2            ON  CACHE BOOL "" FORCE)
if (NOT MSVC)
    # MSVC 下 FMA / F16C 随 /arch:AVX2 一并打开
    set(GGML_FMA         ON  CACHE BOOL "" FORCE)
    set(GGML_F16C        ON  CACHE BOOL "" FORCE)
endif()
# AVX512 一律不编：Zen4/Zen5 与 Intel 部分型号支持，但会显著抬高门槛且收益有限。
set(GGML_AVX512          OFF CACHE BOOL "" FORCE)

# 显式给出覆盖用户显卡的架构列表（不给上游留 "native" 分支的机会）：
#   75-virtual  RTX 20 系 / Turing（PTX，首次运行 JIT）
#   80-virtual  A100 / Ampere 数据中心（PTX）
#   86-real     RTX 30 系（3080 Ti 属于这一档）
#   89-real     RTX 40 系
#   120-real    RTX 50 系（CMake 会按上游规则改写成 120a-real）
if (NOT DEFINED CMAKE_CUDA_ARCHITECTURES)
    set(CMAKE_CUDA_ARCHITECTURES "75-virtual;80-virtual;86-real;89-real;120-real"
        CACHE STRING "覆盖用户显卡的 CUDA 架构列表" FORCE)
endif()

add_subdirectory("${CMAKE_CURRENT_SOURCE_DIR}/../third_party/llama.cpp/ggml"
                 "${CMAKE_BINARY_DIR}/ggml")
