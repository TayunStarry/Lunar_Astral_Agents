# Selenode 图像引擎。
#
# Qwen Image 扩散（DiT + VAE + Qwen3-VL 文本编码器）与 ESRGAN 放大在这里，
# 张量/图/后端全部走 runtime-kernel.ps1 产出的共享内核，本目录只保留图像侧
# 的模型组件、条件编码、采样循环与 DGL 程序运行时。

set(SN_IMAGE_SUPPORT "${CMAKE_CURRENT_SOURCE_DIR}/support")

# ---------------------------------------------------------------- 支撑件
add_library(selenode_image_zip OBJECT
    "${SN_IMAGE_SUPPORT}/zip.c"
    "${SN_IMAGE_SUPPORT}/zip.h"
    "${SN_IMAGE_SUPPORT}/miniz.h")
target_include_directories(selenode_image_zip PUBLIC "${SN_IMAGE_SUPPORT}")

# 条件模板里的内联语法用 oniguruma 解析。
include(CheckIncludeFiles)
include(CheckSymbolExists)
include(CheckTypeSize)
foreach (_h IN ITEMS alloca.h stdint.h sys/times.h sys/time.h sys/types.h unistd.h inttypes.h)
    string(TOUPPER "${_h}" _name)
    string(REGEX REPLACE "[./]" "_" _name "${_name}")
    check_include_files("${_h}" SN_ONIG_HAVE_${_name})
    set(HAVE_${_name} "${SN_ONIG_HAVE_${_name}}")
endforeach()
check_type_size(int SN_ONIG_SIZEOF_INT)
check_type_size(long SN_ONIG_SIZEOF_LONG)
check_type_size("long long" SN_ONIG_SIZEOF_LONG_LONG)
check_type_size("void*" SN_ONIG_SIZEOF_VOIDP)
foreach (_n IN ITEMS SIZEOF_INT SIZEOF_LONG SIZEOF_LONG_LONG SIZEOF_VOIDP)
    set(${_n} "${SN_ONIG_${_n}}")
endforeach()
if (HAVE_ALLOCA_H)
    check_symbol_exists(alloca "alloca.h" SN_ONIG_HAVE_ALLOCA)
else()
    check_symbol_exists(alloca "stdlib.h;malloc.h" SN_ONIG_HAVE_ALLOCA)
endif()
set(HAVE_ALLOCA "${SN_ONIG_HAVE_ALLOCA}")
set(PACKAGE onig)
set(PACKAGE_VERSION 6.9.10)
set(VERSION "${PACKAGE_VERSION}")
set(USE_CRNL_AS_LINE_TERMINATOR 0)
configure_file("${SN_IMAGE_SUPPORT}/oniguruma/config.h.cmake.in"
               "${CMAKE_CURRENT_BINARY_DIR}/oniguruma/config.h")

add_library(selenode_image_onig OBJECT
    "${SN_IMAGE_SUPPORT}/oniguruma/ascii.c"
    "${SN_IMAGE_SUPPORT}/oniguruma/regcomp.c"
    "${SN_IMAGE_SUPPORT}/oniguruma/regenc.c"
    "${SN_IMAGE_SUPPORT}/oniguruma/regerror.c"
    "${SN_IMAGE_SUPPORT}/oniguruma/regexec.c"
    "${SN_IMAGE_SUPPORT}/oniguruma/regparse.c"
    "${SN_IMAGE_SUPPORT}/oniguruma/st.c"
    "${SN_IMAGE_SUPPORT}/oniguruma/unicode.c"
    "${SN_IMAGE_SUPPORT}/oniguruma/unicode_fold1_key.c"
    "${SN_IMAGE_SUPPORT}/oniguruma/unicode_fold2_key.c"
    "${SN_IMAGE_SUPPORT}/oniguruma/unicode_fold3_key.c"
    "${SN_IMAGE_SUPPORT}/oniguruma/unicode_unfold_key.c"
    "${SN_IMAGE_SUPPORT}/oniguruma/utf8.c")
target_include_directories(selenode_image_onig
    PUBLIC "${SN_IMAGE_SUPPORT}/oniguruma"
    PRIVATE "${CMAKE_CURRENT_BINARY_DIR}/oniguruma")
target_compile_definitions(selenode_image_onig PUBLIC ONIG_STATIC)

add_library(selenode_image_utf8proc OBJECT "${SN_IMAGE_SUPPORT}/utf8proc/utf8proc.c")
target_include_directories(selenode_image_utf8proc PUBLIC "${SN_IMAGE_SUPPORT}/utf8proc")
target_compile_definitions(selenode_image_utf8proc PUBLIC UTF8PROC_STATIC)

# ---------------------------------------------------------------- 模板
# DGL 程序文本在配置期嵌入为一个头文件，运行期不再读磁盘。
file(GLOB SN_IMAGE_TEMPLATES CONFIGURE_DEPENDS "src/api/templates/*.dgl")
set(SN_IMAGE_TEMPLATE_CONTENT
    "#ifndef SELENODE_IMAGE_API_TEMPLATES_H\n#define SELENODE_IMAGE_API_TEMPLATES_H\n#include <map>\n#include <string>\n#include <string_view>\nnamespace sd::api::templates {\ninline const std::map<std::string, std::string_view> sources = {\n")
foreach (_tpl IN LISTS SN_IMAGE_TEMPLATES)
    get_filename_component(_name "${_tpl}" NAME_WE)
    file(READ "${_tpl}" _text)
    string(APPEND SN_IMAGE_TEMPLATE_CONTENT
           "{\"${_name}\", R\"SNI_DGL(${_text})SNI_DGL\"},\n")
endforeach()
string(APPEND SN_IMAGE_TEMPLATE_CONTENT "};\n}\n#endif\n")
file(GENERATE OUTPUT "${CMAKE_CURRENT_BINARY_DIR}/generated/api_templates.h"
     CONTENT "${SN_IMAGE_TEMPLATE_CONTENT}")

# ---------------------------------------------------------------- 主体
file(GLOB SN_IMAGE_SOURCES CONFIGURE_DEPENDS
    "src/*.h" "src/*.cpp" "src/*.hpp"
    "src/api/*.h" "src/api/*.cpp"
    "src/conditioning/*.h" "src/conditioning/*.cpp" "src/conditioning/*.hpp"
    "src/core/*.h" "src/core/*.cpp" "src/core/*.hpp"
    "src/core/probe/*.h" "src/core/probe/*.cpp"
    "src/dgl/*.h" "src/dgl/*.cpp"
    "src/dgl/syntax/*.h" "src/dgl/syntax/*.cpp"
    "src/dgl/bindings/*.h" "src/dgl/bindings/*.cpp"
    "src/dgl/models/*.h" "src/dgl/models/*.cpp"
    "src/dgl/ops/*.h" "src/dgl/ops/*.cpp"
    "src/extensions/*.h" "src/extensions/*.cpp" "src/extensions/*.hpp"
    "src/model/*/*.h" "src/model/*/*.cpp" "src/model/*/*.hpp"
    "src/model_io/*.h" "src/model_io/*.cpp"
    "src/runtime/*.h" "src/runtime/*.cpp" "src/runtime/*.hpp"
    "src/tokenizers/*.h" "src/tokenizers/*.cpp"
    "src/tokenizers/vocab/*.h" "src/tokenizers/vocab/*.cpp"
)

add_library(selenode_image STATIC ${SN_IMAGE_SOURCES})
if(SELENODE_ENABLE_PCH)
    target_precompile_headers(selenode_image PRIVATE
        "$<$<COMPILE_LANGUAGE:CXX>:${CMAKE_CURRENT_SOURCE_DIR}/../cmake/selenode_cxx_pch.h>")
endif()
target_sources(selenode_image PRIVATE
    $<TARGET_OBJECTS:selenode_image_zip>
    $<TARGET_OBJECTS:selenode_image_onig>
    $<TARGET_OBJECTS:selenode_image_utf8proc>)

target_include_directories(selenode_image
    PUBLIC "${CMAKE_CURRENT_SOURCE_DIR}/../include"
    PRIVATE src src/core "${CMAKE_CURRENT_BINARY_DIR}/generated" "${SN_IMAGE_SUPPORT}"
            "${SN_IMAGE_SUPPORT}/oniguruma" "${SN_IMAGE_SUPPORT}/utf8proc")

target_compile_definitions(selenode_image PUBLIC
    ONIG_STATIC
    UTF8PROC_STATIC
    _SILENCE_CXX17_CODECVT_HEADER_DEPRECATION_WARNING
    SELENODE_IMAGE_BUILD_VERSION="selenode"
    SELENODE_IMAGE_BUILD_COMMIT="selenode")
# The image core is built without C++ exceptions. Remove CMake's default /EHsc
# for this directory so cl.exe does not report a command-line override D9025.
if(MSVC)
    string(REPLACE "/EHsc" "" CMAKE_CXX_FLAGS "${CMAKE_CXX_FLAGS}")
    string(REPLACE "/EHsc" "" CMAKE_CXX_FLAGS_RELEASE "${CMAKE_CXX_FLAGS_RELEASE}")
endif()
target_compile_options(selenode_image PRIVATE
    $<$<COMPILE_LANGUAGE:CXX>:/bigobj>
    $<$<COMPILE_LANGUAGE:CXX>:/EHsc->)

# CUDA 设备枚举。
set_source_files_properties(src/core/kernel_backend.cpp PROPERTIES
    COMPILE_DEFINITIONS "SNI_USE_CUDA")

find_package(Threads REQUIRED)
find_package(CUDAToolkit REQUIRED)
target_link_libraries(selenode_image PUBLIC
    selenode_kernel Threads::Threads CUDA::cuda_driver)
