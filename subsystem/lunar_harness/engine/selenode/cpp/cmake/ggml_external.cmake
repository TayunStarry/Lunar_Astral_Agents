# 统一 ggml 1.0：导入 build_ggml.ps1 产出的共享 ggml。
#
# 进程内只允许存在一份 ggml。core / image / qwen_tts / omnivoice_tts 全部链接
# 这里导入的目标，后端注册表与缓冲池因此只有一份实例。
if (NOT DEFINED HT_GGML_PREFIX)
    message(FATAL_ERROR "HT_GGML_PREFIX 未设置：先运行 build_ggml.ps1，再把 build/ggml/dist 传进来")
endif()

set(HT_GGML_INCLUDE "${HT_GGML_PREFIX}/include")
set(HT_GGML_LIB     "${HT_GGML_PREFIX}/lib")
set(HT_GGML_BIN     "${HT_GGML_PREFIX}/bin")

foreach (_ggml_target ggml ggml-base ggml-cpu ggml-cuda ggml-vulkan)
    # Vulkan 后端是可选的：dist 未产出时跳过，保持对旧构建目录的兼容。
    if (_ggml_target STREQUAL "ggml-vulkan" AND NOT EXISTS "${HT_GGML_LIB}/ggml-vulkan.lib")
        continue()
    endif()
    if (NOT TARGET ${_ggml_target})
        add_library(${_ggml_target} SHARED IMPORTED)
        set_target_properties(${_ggml_target} PROPERTIES
            IMPORTED_IMPLIB "${HT_GGML_LIB}/${_ggml_target}.lib"
            IMPORTED_LOCATION "${HT_GGML_BIN}/${_ggml_target}.dll"
            INTERFACE_INCLUDE_DIRECTORIES "${HT_GGML_INCLUDE}"
        )
    endif()
endforeach()

set(HT_GGML_BACKENDS "ggml-base;ggml-cpu;ggml-cuda")
if (TARGET ggml-vulkan)
    list(APPEND HT_GGML_BACKENDS "ggml-vulkan")
endif()
set_property(TARGET ggml PROPERTY
    INTERFACE_LINK_LIBRARIES "${HT_GGML_BACKENDS}")

# ggml_tensor 的 name 字段长度参与结构体布局，必须与共享 ggml 编译期一致。
add_compile_definitions(GGML_MAX_NAME=160)
