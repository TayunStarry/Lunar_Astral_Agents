# Local build acceleration switches. This module never changes compiler flags,
# target architectures or source semantics; it only selects compiler launchers.

option(SELENODE_USE_CCACHE "Use ccache for C, CXX and CUDA compilation" ON)
option(SELENODE_ENABLE_PCH "Enable measured precompiled headers on selected targets" OFF)

if(SELENODE_USE_CCACHE)
    find_program(SELENODE_CCACHE_EXECUTABLE ccache)
    if(NOT SELENODE_CCACHE_EXECUTABLE)
        set(CMAKE_C_COMPILER_LAUNCHER "" CACHE STRING "" FORCE)
        set(CMAKE_CXX_COMPILER_LAUNCHER "" CACHE STRING "" FORCE)
        set(CMAKE_CUDA_COMPILER_LAUNCHER "" CACHE STRING "" FORCE)
        message(WARNING "SELENODE_USE_CCACHE=ON but ccache was not found; compiling without a cache launcher")
    else()
        # Set normal variables before any CUDA language is enabled and before
        # ggml's own GGML_CCACHE integration runs. ggml checks these variables
        # and therefore will not prepend a second ccache executable.
        set(CMAKE_C_COMPILER_LAUNCHER "${SELENODE_CCACHE_EXECUTABLE}" CACHE STRING "" FORCE)
        set(CMAKE_CXX_COMPILER_LAUNCHER "${SELENODE_CCACHE_EXECUTABLE}" CACHE STRING "" FORCE)
        set(CMAKE_CUDA_COMPILER_LAUNCHER "${SELENODE_CCACHE_EXECUTABLE}" CACHE STRING "" FORCE)
        message(STATUS "Selenode build acceleration: ccache=${SELENODE_CCACHE_EXECUTABLE}")
    endif()
else()
    # Clear normal cache variables left by a previous ON configure; otherwise
    # switching SELENODE_USE_CCACHE=OFF would not remove the generated launcher.
    set(CMAKE_C_COMPILER_LAUNCHER "" CACHE STRING "" FORCE)
    set(CMAKE_CXX_COMPILER_LAUNCHER "" CACHE STRING "" FORCE)
    set(CMAKE_CUDA_COMPILER_LAUNCHER "" CACHE STRING "" FORCE)
    message(STATUS "Selenode build acceleration: ccache disabled")
endif()

if(SELENODE_ENABLE_PCH)
    message(STATUS "Selenode build acceleration: selective PCH enabled")
endif()
