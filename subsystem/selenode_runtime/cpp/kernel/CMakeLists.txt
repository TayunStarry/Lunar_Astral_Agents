# Selenode 推理内核。
#
# 这里是引擎唯一的张量/图/后端实现：core 提供上下文、图、调度器、量化与 GGUF
# 读取，cpu 与 cuda 是两套设备后端。构建只面向 Windows x64 + CUDA，不再保留
# 其它平台与图形后端的条件分支。
#
# 产物（全部落在同一个 bin 目录）：
#   selenode_kernel_base.dll   core
#   selenode_kernel.dll        后端注册表（消费方链接这一个即可拿到全部后端）
#   selenode_kernel_cpu.dll    CPU 后端
#   selenode_kernel_cuda.dll   CUDA 后端
cmake_minimum_required(VERSION 3.24)

project(selenode_kernel LANGUAGES C CXX)

include(${CMAKE_CURRENT_SOURCE_DIR}/../cmake/build_acceleration.cmake)

if (NOT WIN32)
    message(FATAL_ERROR "Selenode 内核只构建 Windows x64 + CUDA")
endif ()

set(CMAKE_C_STANDARD 11)
set(CMAKE_C_STANDARD_REQUIRED ON)
set(CMAKE_CXX_STANDARD 17)
set(CMAKE_CXX_STANDARD_REQUIRED ON)
set(CMAKE_CXX_EXTENSIONS OFF)

# 张量名长度参与 sn_tensor 结构体布局：内核与所有消费方必须取同一个值。
set(SN_MAX_NAME 160 CACHE STRING "张量名上限（参与结构体布局）")

add_compile_definitions(
    SN_SCHED_MAX_COPIES=4
    SN_MAX_NAME=${SN_MAX_NAME}
    _CRT_SECURE_NO_WARNINGS
    _XOPEN_SOURCE=600
    NOMINMAX
    WIN32_LEAN_AND_MEAN
)

add_compile_options("$<$<COMPILE_LANGUAGE:C>:/utf-8>")
add_compile_options("$<$<COMPILE_LANGUAGE:CXX>:/utf-8>")
add_compile_options("$<$<COMPILE_LANGUAGE:CUDA>:-Xcompiler=/utf-8>")
add_compile_options("$<$<COMPILE_LANGUAGE:C>:/bigobj>")
add_compile_options("$<$<COMPILE_LANGUAGE:CXX>:/bigobj>")

set(CMAKE_RUNTIME_OUTPUT_DIRECTORY "${CMAKE_BINARY_DIR}/bin")
set(CMAKE_ARCHIVE_OUTPUT_DIRECTORY "${CMAKE_BINARY_DIR}/lib")

find_package(Threads REQUIRED)
find_package(OpenMP REQUIRED)

# ---------------------------------------------------------------- core
add_library(selenode_kernel_base SHARED
    src/core/kernel.c
    src/core/kernel.cpp
    src/core/alloc.c
    src/core/backend.cpp
    src/core/backend_meta.cpp
    src/core/opt.cpp
    src/core/threading.cpp
    src/core/quants.c
    src/core/gguf.cpp
    include/selenode_kernel.h
    include/selenode_alloc.h
    include/selenode_backend.h
    include/selenode_kernel_cpp.h
    include/selenode_opt.h
    include/selenode_gguf.h
)
target_include_directories(selenode_kernel_base
    PUBLIC include
    PRIVATE src/core)
set(SN_VERSION_MAJOR 1)
set(SN_VERSION_MINOR 0)
set(SN_VERSION_PATCH 0)
set(SN_VERSION "${SN_VERSION_MAJOR}.${SN_VERSION_MINOR}.${SN_VERSION_PATCH}")
set(SN_BUILD_COMMIT "selenode")
configure_file(src/core/version.h.in "${CMAKE_CURRENT_BINARY_DIR}/version.h" @ONLY)
target_include_directories(selenode_kernel_base PRIVATE "${CMAKE_CURRENT_BINARY_DIR}")
target_compile_definitions(selenode_kernel_base PRIVATE SN_BUILD SN_SHARED SN_USE_OPENMP)
target_compile_definitions(selenode_kernel_base PUBLIC SN_SHARED)
target_link_libraries(selenode_kernel_base PRIVATE Threads::Threads OpenMP::OpenMP_C OpenMP::OpenMP_CXX)

# ---------------------------------------------------------------- 后端注册表
add_library(selenode_kernel SHARED src/core/backend_reg.cpp)
set_target_properties(selenode_kernel PROPERTIES OUTPUT_NAME selenode_kernel)
target_include_directories(selenode_kernel PUBLIC include PRIVATE src/core)
target_compile_definitions(selenode_kernel PRIVATE SN_BUILD SN_SHARED SN_USE_CPU SN_USE_CUDA)
target_compile_definitions(selenode_kernel PUBLIC SN_SHARED)
target_link_libraries(selenode_kernel PUBLIC selenode_kernel_base)

# ---------------------------------------------------------------- CPU 后端
# 发布基线固定为 AVX2：SSE4.2 / AVX / AVX2 / BMI2 / FMA / F16C 全开，
# 但不按编译机指令集编死（老 CPU 不能因此非法指令）。AVX512 走运行期
# 量化分支时再由内核选择通用实现，不把整份后端编成 AVX512。
add_library(selenode_kernel_cpu SHARED
    src/cpu/cpu.c
    src/cpu/cpu.cpp
    src/cpu/repack.cpp
    src/cpu/hbm.cpp
    src/cpu/quants.c
    src/cpu/traits.cpp
    src/cpu/binary-ops.cpp
    src/cpu/unary-ops.cpp
    src/cpu/vec.cpp
    src/cpu/ops.cpp
    src/cpu/amx/amx.cpp
    src/cpu/amx/mmq.cpp
    src/cpu/tiled/tiled.cpp
    src/cpu/tiled/tiled-kernel.cpp
    src/cpu/arch/x86/quants.c
    src/cpu/arch/x86/repack.cpp
    src/cpu/gemm/sgemm.cpp
)
target_include_directories(selenode_kernel_cpu PRIVATE include src/cpu src/core)
target_compile_definitions(selenode_kernel_cpu PRIVATE
    SN_BACKEND_BUILD SN_BACKEND_SHARED
    SN_USE_OPENMP SN_USE_CPU_SGEMM SN_USE_CPU_REPACK
    SN_AVX2 SN_FMA SN_F16C SN_AVX SN_SSE42 __BMI2__ SN_BMI2
)
target_compile_options(selenode_kernel_cpu PRIVATE /arch:AVX2)
target_link_libraries(selenode_kernel_cpu PRIVATE
    selenode_kernel_base OpenMP::OpenMP_C OpenMP::OpenMP_CXX)

# ---------------------------------------------------------------- CUDA 后端
find_package(CUDAToolkit REQUIRED)
enable_language(CUDA)

# 75/80 出 PTX（Turing/Ampere 通用），86/89/120a 出实码。
# 120a 是 Blackwell 的架构专属目标：FP4/FP8 tensor core 指令不可前向兼容。
set(CMAKE_CUDA_ARCHITECTURES "75-virtual;80-virtual;86-real;89-real;120a-real")

file(GLOB SN_CUDA_SOURCES "src/cuda/*.cu")
file(GLOB SN_CUDA_INSTANCES "src/cuda/template-instances/*.cu")
list(APPEND SN_CUDA_SOURCES ${SN_CUDA_INSTANCES})

add_library(selenode_kernel_cuda SHARED ${SN_CUDA_SOURCES})
target_include_directories(selenode_kernel_cuda PRIVATE include src/cuda src/core)
target_compile_definitions(selenode_kernel_cuda PRIVATE
    SN_BACKEND_BUILD SN_BACKEND_SHARED SN_CUDA_USE_GRAPHS)

# flash-attention 的量化组合：K/V 各自 8 种取值两两配对，template-instances 里
# 一一对应编译了实例，fattn.cu 用这些宏决定哪些组合参与分发。
set(SN_CUDA_FA_KV_TYPES F16 BF16 Q4_0 Q4_1 Q5_0 Q5_1 Q8_0 F8_E4M3)
set(SN_CUDA_FA_PAIRS "")
foreach (_k IN LISTS SN_CUDA_FA_KV_TYPES)
    foreach (_v IN LISTS SN_CUDA_FA_KV_TYPES)
        target_compile_definitions(selenode_kernel_cuda PRIVATE "SN_CUDA_FA_${_k}_${_v}")
        list(APPEND SN_CUDA_FA_PAIRS "${_k}_${_v}")
    endforeach()
endforeach()
string(REPLACE ";" "," SN_CUDA_FA_QUANTS_STR "${SN_CUDA_FA_PAIRS}")
target_compile_definitions(selenode_kernel_cuda PRIVATE "SN_CUDA_FA_QUANTS=\"${SN_CUDA_FA_QUANTS_STR}\"")
target_compile_options(selenode_kernel_cuda PRIVATE
    "$<$<COMPILE_LANGUAGE:CUDA>:-use_fast_math;-extended-lambda;-compress-mode=size;-Xcompiler=/Zc:preprocessor>")
target_link_libraries(selenode_kernel_cuda PRIVATE
    selenode_kernel_base
    CUDA::cudart CUDA::cublas CUDA::cublasLt CUDA::cuda_driver)

# ---------------------------------------------------------------- 依赖关系
# 消费者链接 selenode_kernel 时，cpu/cuda 两个后端随之成为运行期依赖。
add_dependencies(selenode_kernel selenode_kernel_cpu selenode_kernel_cuda)
target_link_libraries(selenode_kernel PUBLIC selenode_kernel_cpu selenode_kernel_cuda)

option(SELENODE_STRICT_WARNINGS "Disable legacy broad MSVC warning suppressions for a diagnostic build" OFF)
foreach (_t selenode_kernel selenode_kernel_base selenode_kernel_cpu selenode_kernel_cuda)
    set_target_properties(${_t} PROPERTIES
        POSITION_INDEPENDENT_CODE ON
        C_VISIBILITY_PRESET hidden
        CXX_VISIBILITY_PRESET hidden)
endforeach()
if(NOT SELENODE_STRICT_WARNINGS)
    foreach (_t selenode_kernel selenode_kernel_cuda)
        # MSVC 的 /wd 只能给 C/CXX；直接传给 nvcc 会被当成输入文件。
        target_compile_options(${_t} PRIVATE
            $<$<COMPILE_LANGUAGE:C>:/wd4005;/wd4244;/wd4267;/wd4305;/wd4566;/wd4996;/wd4702>
            $<$<COMPILE_LANGUAGE:CXX>:/wd4005;/wd4244;/wd4267;/wd4305;/wd4566;/wd4996;/wd4702>
            $<$<COMPILE_LANGUAGE:CUDA>:-Xcompiler=/wd4005,/wd4244,/wd4267,/wd4305,/wd4566,/wd4996,/wd4702>)
    endforeach()
endif()
