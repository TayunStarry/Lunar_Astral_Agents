# 内核产物导入：把 runtime-kernel.ps1 产出的 selenode_kernel*.dll 引入本构建树。
#
# 进程内只允许存在一份内核。文本、视觉、语音、音乐、图像一律链接这里导入的
# 目标，后端注册表与缓冲池因此只有一份实例。
if (NOT DEFINED SELENODE_KERNEL_DIST)
    message(FATAL_ERROR "SELENODE_KERNEL_DIST 未设置：先运行 lunar_build/runtime-kernel.ps1，再把 lunar_build/out/kernel/dist 传进来")
endif()

set(SELENODE_KERNEL_INCLUDE "${SELENODE_KERNEL_DIST}/include")
set(SELENODE_KERNEL_LIB     "${SELENODE_KERNEL_DIST}/lib")
set(SELENODE_KERNEL_BIN     "${SELENODE_KERNEL_DIST}/bin")

foreach (_name selenode_kernel_base selenode_kernel selenode_kernel_cpu selenode_kernel_cuda)
    if (NOT TARGET ${_name})
        add_library(${_name} SHARED IMPORTED)
        set_target_properties(${_name} PROPERTIES
            IMPORTED_IMPLIB "${SELENODE_KERNEL_LIB}/${_name}.lib"
            IMPORTED_LOCATION "${SELENODE_KERNEL_BIN}/${_name}.dll"
            INTERFACE_INCLUDE_DIRECTORIES "${SELENODE_KERNEL_INCLUDE}"
        )
    endif()
endforeach()

set_property(TARGET selenode_kernel PROPERTY
    INTERFACE_LINK_LIBRARIES
    "selenode_kernel_base;selenode_kernel_cpu;selenode_kernel_cuda")

set(SELENODE_KERNEL_LIBS selenode_kernel)

# sn_tensor 的 name 字段长度参与结构体布局，必须与内核编译期一致。
add_compile_definitions(SN_MAX_NAME=160)
