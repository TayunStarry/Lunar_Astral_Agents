# cmake/snk_geometry.cmake - choose the model shape the kernels are compiled for (include/strata/core/geometry.hpp).
#
#   -DSNK_GEOMETRY=<name>        include/strata/core/geometries/<name>.hpp   (default: flash_next)
#   -DSNK_GEOMETRY_FILE=<path>   any geometry header, for a shape that is not in the tree yet (day one of a new model)
#
# With neither set (or SNK_GEOMETRY=flash_next) nothing is added: no include directory, no definition, so the compile
# commands are the ones the build had before shapes were selectable.  Otherwise a one-line header
# <build>/snk_geometry/strata/core/geometry_selected.hpp names the chosen file and its directory goes first on the include
# path (geometry.hpp picks it up with __has_include).  Included by CMakeLists.txt, metal/CMakeLists.txt and sycl/CMakeLists.txt
# before any target is declared.
set(SNK_GEOMETRY "flash_next" CACHE STRING "model shape the kernels are compiled for: a header in include/strata/core/geometries")
set(SNK_GEOMETRY_FILE "" CACHE FILEPATH "a geometry header outside the tree (overrides SNK_GEOMETRY)")

get_filename_component(_snk_geo_root "${CMAKE_CURRENT_LIST_DIR}/.." ABSOLUTE)
set(_snk_geo_dir "${_snk_geo_root}/../../include/kernel/core/geometries")
file(GLOB _snk_geo_all RELATIVE "${_snk_geo_dir}" "${_snk_geo_dir}/*.hpp")
string(REGEX REPLACE "\.hpp" "" _snk_geo_names "${_snk_geo_all}")
list(SORT _snk_geo_names)

set(_snk_geo_header "")
if(SNK_GEOMETRY_FILE)
  if(NOT EXISTS "${SNK_GEOMETRY_FILE}")
    message(FATAL_ERROR "SNK_GEOMETRY_FILE=${SNK_GEOMETRY_FILE} does not exist")
  endif()
  get_filename_component(_snk_geo_header "${SNK_GEOMETRY_FILE}" ABSOLUTE)
  get_filename_component(_snk_geo_label "${SNK_GEOMETRY_FILE}" NAME_WE)
elseif(NOT SNK_GEOMETRY STREQUAL "flash_next")
  if(NOT EXISTS "${_snk_geo_dir}/${SNK_GEOMETRY}.hpp")
    string(REPLACE ";" ", " _snk_geo_list "${_snk_geo_names}")
    message(FATAL_ERROR "SNK_GEOMETRY=${SNK_GEOMETRY}: no include/strata/core/geometries/${SNK_GEOMETRY}.hpp (have: ${_snk_geo_list})")
  endif()
  set(_snk_geo_header "${_snk_geo_dir}/${SNK_GEOMETRY}.hpp")
  set(_snk_geo_label "${SNK_GEOMETRY}")
endif()

# The looped-core adapter (--loop-adapter, the owner's Qwen4-35B-A3B-Loop.safetensors, community #7673) is compiled into the q4_lite shape only:
# every other build (Flash-Next, Qwen3.6, Ling, Hy4, Inkling, SYCL ...) compiles the text it had before the adapter (SNK_WITH_LOOP undefined).
set(SNK_WITH_LOOP_BUILD OFF)
if(NOT SNK_GEOMETRY_FILE AND SNK_GEOMETRY STREQUAL "q4_lite")
  set(SNK_WITH_LOOP_BUILD ON)
  add_compile_definitions(SNK_WITH_LOOP=1)
  message(STATUS "strata: looped-core adapter compiled in (SNK_WITH_LOOP)")
endif()

# The Qwen4-35B-A3B decode / prefill speed-ups (include/strata/core/q4_opt.hpp, ported from alesha-pro/Strata qwen4-opt): the q4_lite shape only,
# every other build compiles the text it had before (SNK_Q4_OPT undefined).  SNK_Q4_OPT=0 in the environment switches them off at run time.
# The CUDA build only (-DSNK_ENABLE_CUDA=ON): a HIP q4_lite build (measured on no AMD card) and a Metal / SYCL / CPU-only q4_lite build compile the text they had (the fused router kernel
# native_router_topk_logits exists in kernels/cuda/native_router.cu only: a Metal q4_lite build with the macro on failed to link, found by the final pass on 507f1b34b2).
if(NOT SNK_GEOMETRY_FILE AND SNK_GEOMETRY STREQUAL "q4_lite" AND SNK_ENABLE_CUDA AND NOT SNK_ENABLE_HIP)
  add_compile_definitions(SNK_Q4_OPT=1)
endif()

if(_snk_geo_header)
  set(_snk_geo_out "${CMAKE_BINARY_DIR}/snk_geometry")
  file(MAKE_DIRECTORY "${_snk_geo_out}/kernel/core")
  file(WRITE "${_snk_geo_out}/kernel/core/geometry_selected.hpp.tmp"
       "// written by cmake/snk_geometry.cmake: the shape this build is compiled for\n#pragma once\n#include \"${_snk_geo_header}\"\n")
  configure_file("${_snk_geo_out}/kernel/core/geometry_selected.hpp.tmp" "${_snk_geo_out}/kernel/core/geometry_selected.hpp" COPYONLY)
  include_directories(BEFORE "${_snk_geo_out}")
  # --kv fp8 (include/strata/kernels/kv_fp8.hpp) is compiled into the non-default geometries only: the Flash-Next kernels stay the text they were
  add_compile_definitions(SNK_KV_FP8=1)
  set_property(DIRECTORY APPEND PROPERTY CMAKE_CONFIGURE_DEPENDS "${_snk_geo_header}")
  message(STATUS "strata: compiled geometry ${_snk_geo_label} (${_snk_geo_header})")
else()
  message(STATUS "strata: compiled geometry flash_next (default)")
endif()
