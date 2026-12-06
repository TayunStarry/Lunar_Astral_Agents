#include "selenode_cuda.h"
#include "impl.h"
#include "backend_impl.h"

#include "allreduce.cuh"
#include "common.cuh"
#include "graph.cuh"
#include "acc.cuh"
#include "add-id.cuh"
#include "arange.cuh"
#include "argmax.cuh"
#include "argsort.cuh"
#include "batch-copy.cuh"
#include "binbcast.cuh"
#include "clamp.cuh"
#include "col2im-1d.cuh"
#include "concat.cuh"
#include "conv-transpose-1d.cuh"
#include "conv2d.cuh"
#include "conv2d-dw.cuh"
#include "conv2d-transpose.cuh"
#include "conv3d.cuh"
#include "convert.cuh"
#include "count-equal.cuh"
#include "cpy.cuh"
#include "cross-entropy-loss.cuh"
#include "cumsum.cuh"
#include "diag.cuh"
#include "fattn.cuh"
#include "fp8.cuh"
#include "fwht.cuh"
#include "getrows.cuh"
#include "im2col.cuh"
#include "mmf.cuh"
#include "mmq.cuh"
#include "mmq-few.cuh"
#include "mmvf.cuh"
#include "mmvq.cuh"
#include "moe-weighted-reduction.cuh"
#include "norm.cuh"
#include "opt-step-adamw.cuh"
#include "opt-step-sgd.cuh"
#include "out-prod.cuh"
#include "pad.cuh"
#include "pool2d.cuh"
#include "pool1d.cuh"
#include "quantize.cuh"
#include "rope.cuh"
#include "roll.cuh"
#include "scale.cuh"
#include "sleep.cuh"
#include "snake.cuh"
#include "softcap.cuh"
#include "softmax.cuh"
#include "ssm-conv.cuh"
#include "ssm-scan.cuh"
#include "sum.cuh"
#include "sumrows.cuh"
#include "top-k.cuh"
#include "mean.cuh"
#include "tsembd.cuh"
#include "topk-moe.cuh"
#include "unary.cuh"
#include "upscale.cuh"
#include "wkv.cuh"
#include "gla.cuh"
#include "gated_delta_net.cuh"
#include "dsv4-hc.cuh"
#include "set.cuh"
#include "set-rows.cuh"
#include "pad_reflect_1d.cuh"
#include "solve_tri.cuh"
#include "tri.cuh"
#include "cumsum.cuh"
#include "fill.cuh"
#include "lightning-indexer.cuh"
#include "top-k-mask.cuh"
#include "selenode_kernel.h"

#include <algorithm>
#include <array>
#include <atomic>
#include <charconv>
#include <cinttypes>
#include <condition_variable>
#include <cstddef>
#include <cstdint>
#include <cfloat>
#include <initializer_list>
#include <limits>
#include <map>
#include <memory>
#include <mutex>
#include <cstdarg>
#include <cstdio>
#include <cstdlib>
#include <string>
#include <vector>

#if !defined(SN_USE_HIP) && !defined(SN_USE_MUSA)
#include "dynlib.h"
#include <nvml.h>
#endif // !defined(SN_USE_HIP) && !defined(SN_USE_MUSA)

static_assert(sizeof(half) == sizeof(sn_fp16_t), "wrong fp16 size");

#define SN_LOG_WARN_ONCE(str) \
    { static std::once_flag warn_flag; std::call_once(warn_flag, []() { SN_LOG_WARN(str); }); }

[[noreturn]]
void sn_cuda_error(const char * stmt, const char * func, const char * file, int line, const char * msg) {
    int id = -1; // in case cudaGetDevice fails
    (void)cudaGetDevice(&id);

    SN_LOG_ERROR(SN_CUDA_NAME " error: %s\n", msg);
    SN_LOG_ERROR("  current device: %d, in function %s at %s:%d\n", id, func, file, line);
    SN_LOG_ERROR("  %s\n", stmt);
    // abort with SN_ABORT to get a stack trace
    SN_ABORT(SN_CUDA_NAME " error");
}

// map a (possibly virtual) device id to the physical CUDA device that backs it
static int sn_cuda_get_physical_device(int device) {
    const sn_cuda_device_info & info = sn_cuda_info();
    SN_ASSERT(device >= 0 && device < info.device_count);
    return info.devices[device].physical_device;
}

// this is faster on Windows
// probably because the Windows CUDA libraries forget to make this check before invoking the drivers
void sn_cuda_set_device(int device) {
    // translate the (possibly virtual) device id to the physical CUDA device that backs it
    const int physical_device = sn_cuda_get_physical_device(device);

    int current_device;
    CUDA_CHECK(cudaGetDevice(&current_device));

    if (physical_device == current_device) {
        return;
    }

    CUDA_CHECK(cudaSetDevice(physical_device));
}

int sn_cuda_get_device() {
    int id;
    CUDA_CHECK(cudaGetDevice(&id));
    return id;
}

static bool sn_cuda_env_flag(const char * name) {
    const char * env = getenv(name);
    return env != nullptr && std::atoi(env) != 0;
}

static int sn_cuda_env_int(const char * name, int default_value) {
    const char * env = getenv(name);
    return env != nullptr ? std::atoi(env) : default_value;
}

static bool sn_cuda_env_set(const char * name) {
    return getenv(name) != nullptr;
}

static bool sn_cuda_unified_memory_enabled() {
    static const bool enabled = sn_cuda_env_flag("SN_CUDA_ENABLE_UNIFIED_MEMORY");
    return enabled;
}

static bool sn_cuda_pinned_memory_disabled() {
    static const bool disabled = sn_cuda_env_flag("SN_CUDA_NO_PINNED");
    return disabled;
}

static bool sn_cuda_register_host_enabled() {
    static const bool enabled = sn_cuda_env_flag("SN_CUDA_REGISTER_HOST");
    return enabled;
}

static bool sn_cuda_fusion_disabled() {
    static const bool disabled = sn_cuda_env_flag("SN_CUDA_DISABLE_FUSION");
    return disabled;
}

static bool sn_cuda_p2p_enabled() {
    static const bool enabled = sn_cuda_env_set("SN_CUDA_P2P");
    return enabled;
}

bool sn_cuda_pool_debug_enabled() {
    static const bool enabled = sn_cuda_env_flag("SN_CUDA_POOL_DEBUG");
    return enabled;
}

static int sn_cuda_op_offload_min_batch() {
    static const int min_batch = sn_cuda_env_int("SN_OP_OFFLOAD_MIN_BATCH", 32);
    return min_batch;
}

static cudaError_t sn_cuda_device_malloc(void ** ptr, size_t size, int device) {
    sn_cuda_set_device(device);
    cudaError_t err;
    if (sn_cuda_unified_memory_enabled()) {
        err = cudaMallocManaged(ptr, size);
#if defined(SN_USE_HIP)
        if (err == hipSuccess) {
            // hipMemAdviseSetCoarseGrain is an optional performance hint;
            // ignore errors (e.g. hipErrorInvalidValue on some APU/iGPU configs).
            (void)cudaMemAdvise(*ptr, size, hipMemAdviseSetCoarseGrain, device);
            (void)hipGetLastError(); // clear any error
        }

        // fall back to cudaMalloc if not supported (e.g. on Windows)
        if (err == hipErrorNotSupported) {
            static bool warned_unsupported = false;
            if (!warned_unsupported) {
                SN_LOG_WARN("hipMallocManaged unsupported, falling back to hipMalloc.\n");
                warned_unsupported = true;
            }

            err = cudaMalloc(ptr, size);
        }
#endif // defined(SN_USE_HIP)
    } else {
        err = cudaMalloc(ptr, size);
    }
    return err;
}

#if defined(SN_USE_HIP)
static int sn_cuda_parse_id(const char * devName) {
    // A list of possible Target IDs can be found under the rocclr/clr repo in device.cpp
    // these values are not stable so this is susceptible to breakage
    // https://github.com/ROCm/clr/blob/amd-staging/rocclr/device/device.cpp
    // Extract the base architecture model ("gfx908:sramecc+:xnack-" -> "908")
    std::string archName = devName;
    archName.erase(0, 3);
    archName = archName.substr(0, archName.find(':'));

    const auto hex = [](const std::string & s) { return (int) strtoul(s.c_str(), nullptr, 16); };

    int cc = 0;

    // tease out the version information
    if (archName.size() > 8) {
        // versions labeled generic use '-' as delimiter
        if (archName.compare(archName.size() - 8, 8, "-generic") == 0) {
            archName.resize(archName.size() - 8);
            const size_t sep = archName.find('-');
            cc = 0x100 * hex(archName.substr(0, sep));
            if (sep != std::string::npos) {
                cc += 0x10 * hex(archName.substr(sep + 1));
            }
        }
    } else if (archName.size() >= 3) {
        // ordinary IDs are the version in hex
        cc = hex(archName);
    }

    return SN_CUDA_CC_OFFSET_AMD + cc;
}
#endif // defined(SN_USE_HIP)

static sn_cuda_device_info sn_cuda_init() {
    sn_cuda_device_info info = {};

    cudaError_t err = cudaGetDeviceCount(&info.physical_device_count);
    if (err != cudaSuccess) {
        SN_LOG_ERROR("%s: failed to initialize " SN_CUDA_NAME ": %s\n", __func__, cudaGetErrorString(err));
        return info;
    }

    SN_ASSERT(info.physical_device_count <= SN_CUDA_MAX_DEVICES);

    // by default expose exactly the physical devices; SN_CUDA_DEVICES can request a different
    // number of (virtual) devices to emulate multi-GPU systems on a machine with fewer GPUs
    info.device_count = info.physical_device_count;

    const char * devices_env = getenv("SN_CUDA_DEVICES");
    if (devices_env != nullptr && info.physical_device_count > 0) {
        const int requested = atoi(devices_env);
        if (requested > 0) {
            info.device_count = requested;
        } else {
            SN_LOG_WARN("%s: ignoring invalid SN_CUDA_DEVICES=\"%s\"\n", __func__, devices_env);
        }
    }

    if (info.device_count > SN_CUDA_MAX_DEVICES) {
        SN_LOG_WARN("%s: requested %d devices, clamping to SN_CUDA_MAX_DEVICES=%d\n",
                      __func__, info.device_count, SN_CUDA_MAX_DEVICES);
        info.device_count = SN_CUDA_MAX_DEVICES;
    }

    // map each (virtual) device to a backing physical device (round-robin), assign each its index
    // among the (virtual) devices sharing that physical GPU, and store the per-physical share count
    int physical_share_count[SN_CUDA_MAX_DEVICES] = {};
    SN_ASSERT(info.device_count == 0 || info.physical_device_count > 0);
    for (int id = 0; id < info.device_count; ++id) {
        info.devices[id].physical_device = id % info.physical_device_count;
        info.devices[id].virtual_index  = physical_share_count[info.devices[id].physical_device]++;
    }

    int64_t total_vram = 0;
    for (int id = 0; id < info.physical_device_count; ++id) {
        cudaDeviceProp prop;
        CUDA_CHECK(cudaGetDeviceProperties(&prop, id));
        total_vram += prop.totalGlobalMem;
    }
    SN_LOG_INFO("%s: found %d " SN_CUDA_NAME " devices (Total VRAM: %zu MiB):\n",
                  __func__, info.physical_device_count, (size_t)(total_vram / (1024 * 1024)));
    if (info.device_count != info.physical_device_count) {
        SN_LOG_INFO("%s: emulating %d virtual device(s) on %d physical device(s) (SN_CUDA_DEVICES)\n",
                      __func__, info.device_count, info.physical_device_count);
    }
    total_vram = 0;

#if !defined(SN_USE_HIP) && !defined(SN_USE_MUSA)
#if defined(_WIN32)
    // NVML is installed by the driver; its NVSMI directory is not added to PATH on Windows.
    dl_handle_ptr library(LoadLibraryExW(L"nvml.dll", nullptr, LOAD_LIBRARY_SEARCH_SYSTEM32));
    if (!library) {
        const DWORD size = GetEnvironmentVariableW(L"ProgramW6432", nullptr, 0);
        if (size > 0) {
            std::wstring path(size, L'\0');
            const DWORD length = GetEnvironmentVariableW(L"ProgramW6432", &path[0], size);
            if (length > 0 && length < size) {
                path.resize(length);
                path += L"\\NVIDIA Corporation\\NVSMI\\nvml.dll";
                if (fs::path(path).is_absolute()) {
                    library.reset(LoadLibraryExW(path.c_str(), nullptr, LOAD_LIBRARY_SEARCH_DLL_LOAD_DIR | LOAD_LIBRARY_SEARCH_DEFAULT_DIRS));
                }
            }
        }
    }
#else
    dl_handle_ptr library(dlopen("libnvidia-ml.so.1", RTLD_NOW | RTLD_LOCAL));
#endif // defined(_WIN32)
    const auto get_symbol = [&](const char * name) {
#if defined(_WIN32)
        return library ? GetProcAddress(library.get(), name) : nullptr;
#else
        return library ? dlsym(library.get(), name) : nullptr;
#endif // defined(_WIN32)
    };
    const auto init = reinterpret_cast<decltype(&nvmlInit_v2)>(get_symbol("nvmlInit_v2"));
    const auto shutdown = reinterpret_cast<decltype(&nvmlShutdown)>(get_symbol("nvmlShutdown"));
    const auto get_device = reinterpret_cast<decltype(&nvmlDeviceGetHandleByPciBusId_v2)>(get_symbol("nvmlDeviceGetHandleByPciBusId_v2"));
    const auto get_brand = reinterpret_cast<decltype(&nvmlDeviceGetBrand)>(get_symbol("nvmlDeviceGetBrand"));
    const bool nvml_initialized = init && shutdown && get_device && get_brand && init() == NVML_SUCCESS;

    const auto should_use_fp32_acc = [&](const cudaDeviceProp & prop, const int cc) {
        if (cc == SN_CUDA_CC_GB10) {
            return true;
        }
        if (!fast_bf16_hardware_available(cc) || !nvml_initialized) {
            return false;
        }

        // CUDA and NVML device indices can differ, e.g. with CUDA_VISIBLE_DEVICES.
        char pci_bus_id[32];
        snprintf(pci_bus_id, sizeof(pci_bus_id), "%04x:%02x:%02x.0",
                 (unsigned int) prop.pciDomainID, (unsigned int) prop.pciBusID, (unsigned int) prop.pciDeviceID);
        nvmlDevice_t device = nullptr;
        nvmlBrandType_t brand = NVML_BRAND_UNKNOWN;
        bool prefer_fp32_acc = false;
        if (get_device(pci_bus_id, &device) == NVML_SUCCESS && get_brand(device, &brand) == NVML_SUCCESS) {
            prefer_fp32_acc = brand == NVML_BRAND_QUADRO ||
                              brand == NVML_BRAND_QUADRO_RTX ||
                              brand == NVML_BRAND_NVIDIA_RTX;
        }
        return prefer_fp32_acc;
    };
#endif // !defined(SN_USE_HIP) && !defined(SN_USE_MUSA)

    std::vector<std::pair<int, std::string>> turing_devices_without_mma;
    for (int id = 0; id < info.device_count; ++id) {
        const int physical_id = info.devices[id].physical_device;

        int device_vmm = 0;

#if defined(SN_USE_VMM)
        CUdevice device;
        CU_CHECK(cuDeviceGet(&device, physical_id));
        CU_CHECK(cuDeviceGetAttribute(&device_vmm, CU_DEVICE_ATTRIBUTE_VIRTUAL_MEMORY_MANAGEMENT_SUPPORTED, device));

        if (device_vmm) {
            CUmemAllocationProp alloc_prop = {};
            alloc_prop.type = CU_MEM_ALLOCATION_TYPE_PINNED;
            alloc_prop.location.type = CU_MEM_LOCATION_TYPE_DEVICE;
            alloc_prop.location.id = physical_id;
            CU_CHECK(cuMemGetAllocationGranularity(&info.devices[id].vmm_granularity, &alloc_prop, CU_MEM_ALLOC_GRANULARITY_RECOMMENDED));
        }
#endif // defined(SN_USE_VMM)
        info.devices[id].vmm = !!device_vmm;

        cudaDeviceProp prop;
        CUDA_CHECK(cudaGetDeviceProperties(&prop, physical_id));

        // a virtual device owns only a share of its physical GPU's memory; report that share so the
        // logged per-device VRAM sums to the physical total above.
        SN_ASSERT(physical_share_count[physical_id] > 0);
        info.devices[id].physical_share_count = physical_share_count[physical_id];
        const size_t device_vram = prop.totalGlobalMem / info.devices[id].physical_share_count;
        const size_t device_vram_mib = device_vram / (1024 * 1024);

        info.default_tensor_split[id] = total_vram;
        total_vram += device_vram;
        info.devices[id].integrated = false; // Temporarily disabled due to issues with corrupted output (e.g. #15034)
        info.devices[id].nsm        = prop.multiProcessorCount;
        info.devices[id].smpb       = prop.sharedMemPerBlock;
        info.devices[id].warp_size  = prop.warpSize;

        int supports_coop_launch = 0;
        CUDA_CHECK(cudaDeviceGetAttribute(&supports_coop_launch, cudaDevAttrCooperativeLaunch, physical_id));
        info.devices[id].supports_cooperative_launch = !!supports_coop_launch;

#if defined(SN_USE_HIP)
        info.devices[id].smpbo = prop.sharedMemPerBlock;

        info.devices[id].cc = sn_cuda_parse_id(prop.gcnArchName);
        if ((info.devices[id].cc & 0xff00) == 0x0) {
            SN_LOG_WARN("invalid architecture ID received for device %d %s: %s  cc %d.%d\n",
                            id, prop.name, prop.gcnArchName, prop.major, prop.minor);

            // Fallback to prop.major and prop.minor
            if (prop.major > 0) {
                info.devices[id].cc = SN_CUDA_CC_OFFSET_AMD + prop.major * 0x100;
                info.devices[id].cc += prop.minor * 0x10;
            }
        }
        SN_LOG_INFO("  Device %d: %s, %s (0x%x), VMM: %s, Wave Size: %d, VRAM: %zu MiB\n",
                      id, prop.name, prop.gcnArchName, info.devices[id].cc & 0xffff,
                      device_vmm ? "yes" : "no", prop.warpSize,
                      device_vram_mib);
#elif defined(SN_USE_MUSA)
        info.devices[id].smpbo = prop.sharedMemPerBlockOptin;
        info.devices[id].cc = SN_CUDA_CC_OFFSET_MTHREADS + prop.major * 0x100;
        info.devices[id].cc += prop.minor * 0x10;
        SN_LOG_INFO("  Device %d: %s, compute capability %d.%d, VMM: %s, VRAM: %zu MiB\n",
                      id, prop.name, prop.major, prop.minor, device_vmm ? "yes" : "no",
                      device_vram_mib);
#else
        info.devices[id].smpbo = prop.sharedMemPerBlockOptin;
        info.devices[id].cc = 100*prop.major + 10*prop.minor;
        if (info.devices[id].virtual_index == 0) {
            info.devices[id].prefer_fp32_acc = should_use_fp32_acc(prop, info.devices[id].cc);
        } else {
            info.devices[id].prefer_fp32_acc = info.devices[physical_id].prefer_fp32_acc;
        }
        SN_LOG_INFO("  Device %d: %s, compute capability %d.%d, VMM: %s, VRAM: %zu MiB\n",
                      id, prop.name, prop.major, prop.minor, device_vmm ? "yes" : "no",
                      device_vram_mib);
        std::string device_name(prop.name);
        if (device_name == "NVIDIA GeForce MX450") {
            turing_devices_without_mma.push_back({ id, device_name });
        } else if (device_name == "NVIDIA GeForce MX550") {
            turing_devices_without_mma.push_back({ id, device_name });
        } else if (device_name.substr(0, 21) == "NVIDIA GeForce GTX 16") {
            turing_devices_without_mma.push_back({ id, device_name });
        }

        // Temporary performance fix:
        // Setting device scheduling strategy for iGPUs with cc121 to "spinning" to avoid delays in cuda synchronize calls.
        // TODO: Check for future drivers the default scheduling strategy and
        // remove this call again when cudaDeviceScheduleSpin is default.
        if (prop.major == 12 && prop.minor == 1) {
            CUDA_CHECK(cudaSetDevice(physical_id));
            CUDA_CHECK(cudaSetDeviceFlags(cudaDeviceScheduleSpin));
        }

#endif  // defined(SN_USE_HIP)
    }

#if !defined(SN_USE_HIP) && !defined(SN_USE_MUSA)
    // Only the architectures listed in CMAKE_CUDA_ARCHITECTURES are embedded in this build.
    // If a device's compute capability is not among them, the first kernel launch returns
    // cudaErrorNoKernelImageForDevice, CUDA_CHECK calls sn_cuda_error() -> SN_ABORT(),
    // and the native layer kills the whole process: the Go side never sees an error and the
    // in-memory log buffer is lost (the user-visible symptom is a silent crash while "thinking").
    // Disable CUDA at device-enumeration time instead, so backend probing falls back to CPU.
    // NOTE: keep this comment ASCII only -- this file is UTF-8 and the MSVC host pass reads it
    // as the ANSI codepage, where some CJK trail bytes are 0x5C and silently continue the line.
#ifdef __CUDA_ARCH_LIST__
    {
        int unsupported_id = -1;
        int unsupported_cc = 0;
        for (int id = 0; id < info.device_count; ++id) {
            if (!sn_cuda_has_arch(info.devices[id].cc)) {
                unsupported_id = id;
                unsupported_cc = info.devices[id].cc;
                break;
            }
        }
        if (unsupported_id >= 0) {
            // Do not stringify __CUDA_ARCH_LIST__ (MSVC's traditional preprocessor rejects
            // #__VA_ARGS__). Rebuild the list from the constexpr checks instead.
            static const int known_cc[] = {
                SN_CUDA_CC_TURING, SN_CUDA_CC_AMPERE, SN_CUDA_CC_AMPERE_GA10X,
                SN_CUDA_CC_ADA_LOVELACE, SN_CUDA_CC_HOPPER, SN_CUDA_CC_BLACKWELL,
            };
            char archs[96] = {0};
            int  len = 0;
            for (size_t i = 0; i < sizeof(known_cc) / sizeof(known_cc[0]) && len < (int) sizeof(archs); ++i) {
                if (!sn_cuda_has_arch(known_cc[i])) {
                    continue;
                }
                len += snprintf(archs + len, sizeof(archs) - (size_t) len,
                                len == 0 ? "%d.%d" : ",%d.%d",
                                known_cc[i] / 100, (known_cc[i] % 100) / 10);
            }
            SN_LOG_ERROR("%s: device %d compute capability %d.%d is not among the compiled "
                           "architectures (%s); disabling the CUDA backend instead of aborting "
                           "at the first kernel launch\n",
                           __func__, unsupported_id,
                           unsupported_cc / 100, (unsupported_cc % 100) / 10,
                           archs);
            info.device_count          = 0;
            info.physical_device_count = 0;
        }
    }
#endif // __CUDA_ARCH_LIST__

    if (nvml_initialized) {
        (void) shutdown();
    }
    library.reset();
#endif // !defined(SN_USE_HIP) && !defined(SN_USE_MUSA)

    if (sn_cuda_highest_compiled_arch(SN_CUDA_CC_TURING) >= SN_CUDA_CC_TURING && !turing_devices_without_mma.empty()) {
        SN_LOG_INFO("The following devices will have suboptimal performance due to a lack of tensor cores:\n");
        for (size_t device_pos = 0; device_pos < turing_devices_without_mma.size(); device_pos++) {
            SN_LOG_INFO(
                "  Device %d: %s\n", turing_devices_without_mma[device_pos].first, turing_devices_without_mma[device_pos].second.c_str());
        }
        SN_LOG_INFO(
            "Consider compiling with CMAKE_CUDA_ARCHITECTURES=61-virtual;80-virtual to force the use of the Pascal code for Turing.\n");
    }

    for (int id = 0; id < info.device_count; ++id) {
        info.default_tensor_split[id] /= total_vram;
    }

    // configure logging to stdout
    // CUBLAS_CHECK(cublasLoggerConfigure(1, 1, 0, nullptr));

    if (sn_cuda_p2p_enabled()) {
        for (int id = 0; id < info.physical_device_count; ++id) {
            CUDA_CHECK(cudaSetDevice(id));
            for (int id_other = 0; id_other < info.physical_device_count; ++id_other) {
                if (id == id_other) {
                    continue;
                }
                int can_access_peer;
                CUDA_CHECK(cudaDeviceCanAccessPeer(&can_access_peer, id, id_other));
                if (can_access_peer) {
                    CUDA_CHECK(cudaDeviceEnablePeerAccess(id_other, 0));
                }
            }
        }
    }

    return info;
}

const sn_cuda_device_info & sn_cuda_info() {
    static sn_cuda_device_info info = sn_cuda_init();
    return info;
}

// #define DEBUG_CUDA_MALLOC

// buffer pool for cuda (legacy)
struct sn_cuda_pool_leg : public sn_cuda_pool {
    static const int MAX_BUFFERS = 256;

    sn_backend_cuda_context & ctx;
    int device;
    struct sn_cuda_buffer {
        void * ptr = nullptr;
        size_t size = 0;
    };

    sn_cuda_buffer buffer_pool[MAX_BUFFERS] = {};
    size_t pool_size = 0;

    sn_cuda_pool_leg(sn_backend_cuda_context & ctx, int device) :
        ctx(ctx),
        device(device) {
    }

    ~sn_cuda_pool_leg() {
        clear_pool();
        SN_ASSERT(pool_size == 0);
    }

    void clear_pool() {
        sn_cuda_set_device(device);
        for (int i = 0; i < MAX_BUFFERS; ++i) {
            sn_cuda_buffer & b = buffer_pool[i];
            if (b.ptr != nullptr) {
                CUDA_CHECK(cudaFree(b.ptr));
                pool_size -= b.size;
                b.ptr  = nullptr;
                b.size = 0;
            }
        }
    }

    // captured CUDA graphs can still use freed buffers, so they must be captured again
    void invalidate_cuda_graphs() {
#ifdef USE_CUDA_GRAPH
        int n_captured = 0;
        for (const auto & [key, graph] : ctx.cuda_graphs) {
            n_captured += graph->instances.size();
        }
        if (n_captured > 0) {
            SN_LOG_DEBUG(SN_CUDA_NAME " pool[%d]: memory freed, %d captured CUDA graphs must be captured again\n", device, n_captured);
        }
        ctx.cuda_graphs.clear();
#endif // USE_CUDA_GRAPH
    }

    void * alloc(size_t size, size_t * actual_size) override {
#ifdef DEBUG_CUDA_MALLOC
        int nnz = 0;
        size_t max_size = 0;
#endif
        size_t best_diff = 1ull << 36;
        int ibest = -1;
        for (int i = 0; i < MAX_BUFFERS; ++i) {
            sn_cuda_buffer& b = buffer_pool[i];
            if (b.ptr != nullptr) {
#ifdef DEBUG_CUDA_MALLOC
                ++nnz;
                if (b.size > max_size) max_size = b.size;
#endif
                if (b.size >= size) {
                    size_t diff = b.size - size;
                    if (diff < best_diff) {
                        best_diff = diff;
                        ibest = i;
                        if (!best_diff) {
                            void * ptr = b.ptr;
                            *actual_size = b.size;
                            b.ptr = nullptr;
                            b.size = 0;
                            return ptr;
                        }
                    }
                }
            }
        }
        if (ibest >= 0) {
            sn_cuda_buffer& b = buffer_pool[ibest];
            void * ptr = b.ptr;
            *actual_size = b.size;
            b.ptr = nullptr;
            b.size = 0;
            return ptr;
        }
        void * ptr;
        size_t look_ahead_size = (size_t) (1.05 * size);
        look_ahead_size = 256 * ((look_ahead_size + 255)/256);
        sn_cuda_set_device(device);
        cudaError_t err = sn_cuda_device_malloc(&ptr, look_ahead_size, device);
        if (err == cudaErrorMemoryAllocation) {
            (void)cudaGetLastError();
            const size_t cached_bytes = pool_size;
            SN_LOG_DEBUG(SN_CUDA_NAME " pool[%d]: alloc of %.2f MiB failed, flushing %.2f MiB of cached buffers and retrying\n",
                           device, look_ahead_size/1024.0/1024.0, cached_bytes/1024.0/1024.0);
            CUDA_CHECK(cudaDeviceSynchronize());
            clear_pool();
            invalidate_cuda_graphs();
            err = sn_cuda_device_malloc(&ptr, look_ahead_size, device);
            if (err == cudaSuccess) {
                SN_LOG_DEBUG(SN_CUDA_NAME " pool[%d]: retry succeeded\n", device);
            }
        }
        CUDA_CHECK(err);
        *actual_size = look_ahead_size;
        pool_size += look_ahead_size;
#ifdef DEBUG_CUDA_MALLOC
        SN_LOG_INFO("%s[%d]: %d buffers, max_size = %u MB, pool_size = %u MB, requested %u MB\n", __func__, device, nnz,
                           (uint32_t)(max_size / 1024 / 1024), (uint32_t)(pool_size / 1024 / 1024), (uint32_t)(size / 1024 / 1024));
#endif
        return ptr;
    }

    void free(void * ptr, size_t size) override {
        for (int i = 0; i < MAX_BUFFERS; ++i) {
            sn_cuda_buffer& b = buffer_pool[i];
            if (b.ptr == nullptr) {
                b.ptr = ptr;
                b.size = size;
                return;
            }
        }
        SN_LOG_DEBUG(SN_CUDA_NAME " buffer pool full, increase MAX_CUDA_BUFFERS\n");
        sn_cuda_set_device(device);
        CUDA_CHECK(cudaFree(ptr));
        pool_size -= size;
        invalidate_cuda_graphs();
    }
};

// pool with virtual memory
#if defined(SN_USE_VMM)
struct sn_cuda_pool_vmm : public sn_cuda_pool {
    static const size_t CUDA_POOL_VMM_MAX_SIZE = 1ull << 35; // 32 GB

    int device;
    int physical_device;
    CUdeviceptr pool_addr = 0;
    size_t pool_used = 0;
    size_t pool_size = 0;
    size_t max_size = CUDA_POOL_VMM_MAX_SIZE;
    size_t granularity;
#if defined(SN_USE_HIP)
    std::vector<std::pair<CUdeviceptr, size_t>> mappings;
#endif

    explicit sn_cuda_pool_vmm(int device) :
        device(device),
        physical_device(sn_cuda_get_physical_device(device)),
        granularity(sn_cuda_info().devices[device].vmm_granularity) {
    }

    ~sn_cuda_pool_vmm() {
        if (pool_addr != 0) {
#if defined(SN_USE_HIP)
            // Workaround for https://github.com/ROCm/ROCR-Runtime/issues/285
            for (std::pair<CUdeviceptr, size_t> & mapping : mappings) {
                CU_CHECK(cuMemUnmap(mapping.first, mapping.second));
            }
#else
            CU_CHECK(cuMemUnmap(pool_addr, pool_size));
#endif
            CU_CHECK(cuMemAddressFree(pool_addr, max_size));
        }
    }

    void * alloc(size_t size, size_t * actual_size) override {
        // round up the allocation size to the alignment to ensure that all allocations are aligned for all data types
        const size_t alignment = 128;
        size = alignment * ((size + alignment - 1) / alignment);

        size_t avail = pool_size - pool_used;

        if (size > avail) {
            // round up to the next multiple of the granularity
            size_t reserve_size = size - avail;
            reserve_size = granularity * ((reserve_size + granularity - 1) / granularity);

            // reserve virtual address space (if not already reserved)
            if (pool_addr == 0) {
                CUresult err = cuMemAddressReserve(&pool_addr, max_size, 0, 0, 0);
                while (err == CUDA_ERROR_OUT_OF_MEMORY && (max_size >> 1) >= reserve_size && (max_size >> 1) >= granularity) {
                    max_size >>= 1;
                    err = cuMemAddressReserve(&pool_addr, max_size, 0, 0, 0);
                }
                CU_CHECK(err);
                if (max_size < CUDA_POOL_VMM_MAX_SIZE) {
                    SN_LOG_WARN(SN_CUDA_NAME " pool[%d]: reserved %.2f GiB of virtual memory instead of %.2f GiB\n",
                                  device, max_size / (1024.0 * 1024.0 * 1024.0), CUDA_POOL_VMM_MAX_SIZE / (1024.0 * 1024.0 * 1024.0));
                }
            }

            SN_ASSERT(pool_size + reserve_size <= max_size);

            // allocate more physical memory
            CUmemAllocationProp prop = {};
            prop.type = CU_MEM_ALLOCATION_TYPE_PINNED;
            prop.location.type = CU_MEM_LOCATION_TYPE_DEVICE;
            prop.location.id = physical_device;
            CUmemGenericAllocationHandle handle;
            CU_CHECK(cuMemCreate(&handle, reserve_size, &prop, 0));

            // map at the end of the pool
            CUdeviceptr start_ptr = (CUdeviceptr)((char *)(pool_addr) + pool_size);
            CU_CHECK(cuMemMap(start_ptr, reserve_size, 0, handle, 0));
#if defined(SN_USE_HIP)
            mappings.push_back({start_ptr, reserve_size});
#endif

            // the memory allocation handle is no longer needed after mapping
            CU_CHECK(cuMemRelease(handle));

            // VMM Bug fix for P2P access if SN_CUDA_P2P is set, or if NCCL build
            bool use_peer_access = sn_cuda_p2p_enabled();
#if defined(SN_USE_NCCL)
            use_peer_access = true;
#endif // defined(SN_USE_NCCL)

            if (use_peer_access) {
                // NCCL implicitly enables peer access (cudaDeviceEnablePeerAccess), and
                // SN_CUDA_P2P enables it explicitly. Unlike cudaMalloc buffers, VMM
                // allocations do not become peer-accessible from that alone, so access
                // must be granted explicitly here. With virtual devices, grant access
                // on the backing *physical* devices (deduplicated, since several
                // virtual devices can map to the same physical GPU).
                std::vector<CUmemAccessDesc> access_descs;
                bool physical_seen[SN_CUDA_MAX_DEVICES] = {};
                const int device_count = sn_cuda_info().device_count;
                for (int id = 0; id < device_count; ++id) {
                    const int id_physical = sn_cuda_get_physical_device(id);
                    if (id_physical != physical_device) {
                        int can_access_peer = 0;
                        CUDA_CHECK(cudaDeviceCanAccessPeer(&can_access_peer, id_physical, physical_device));
                        if (!can_access_peer) {
                            continue;
                        }
                    }
                    if (physical_seen[id_physical]) {
                        continue;
                    }
                    physical_seen[id_physical] = true;
                    CUmemAccessDesc access = {};
                    access.location.type = CU_MEM_LOCATION_TYPE_DEVICE;
                    access.location.id = id_physical;
                    access.flags = CU_MEM_ACCESS_FLAGS_PROT_READWRITE;
                    access_descs.push_back(access);
                }
                CU_CHECK(cuMemSetAccess(start_ptr, reserve_size, access_descs.data(), access_descs.size()));
            } else {
                // set access for non P2P
                CUmemAccessDesc access = {};
                access.location.type = CU_MEM_LOCATION_TYPE_DEVICE;
                access.location.id = physical_device;
                access.flags = CU_MEM_ACCESS_FLAGS_PROT_READWRITE;
                CU_CHECK(cuMemSetAccess(start_ptr, reserve_size, &access, 1));
            }

            // add to the pool
            pool_size += reserve_size;

            //printf("cuda pool[%d]: size increased to %llu MB (reserved %llu MB)\n",
            //       device, (unsigned long long) (pool_size/1024/1024),
            //       (unsigned long long) (reserve_size/1024/1024));
        }

        SN_ASSERT(pool_addr != 0);

        void * ptr = (void *) ((CUdeviceptr)((char *)(pool_addr) + pool_used));
        *actual_size = size;
        pool_used += size;

#ifdef DEBUG_CUDA_MALLOC
        printf("cuda pool[%d]: allocated %llu bytes at %llx\n", device, (unsigned long long) size, ptr);
#endif

        return ptr;
    }

    void free(void * ptr, size_t size) override {
#ifdef DEBUG_CUDA_MALLOC
        printf("cuda pool[%d]: freed %llu bytes at %llx\n", device, (unsigned long long) size, ptr);
#endif

        pool_used -= size;

        // all deallocations must be in reverse order of the allocations
        SN_ASSERT(ptr == (void *) ((char *)(pool_addr) + pool_used));
    }
};
#endif // defined(SN_USE_VMM)

// Debug pool for NVIDIA compute-sanitizer, e.g.
// `SN_CUDA_POOL_DEBUG=1 compute-sanitizer --tool memcheck ./build/bin/test-backend-ops -b CUDA0`
// Allocations are exact-size and freed on release,
// allowing memcheck to catch out-of-bounds and use-after-free.
struct sn_cuda_pool_debug : public sn_cuda_pool {
    int device;
    size_t pool_size = 0;       // leak check (error if not zero at destruction)

    explicit sn_cuda_pool_debug(int device) :
        device(device) {
    }

    ~sn_cuda_pool_debug() {
        SN_ASSERT(pool_size == 0);
    }

    void * alloc(size_t size, size_t * actual_size) override {
        void * ptr;
        CUDA_CHECK(sn_cuda_device_malloc(&ptr, size, device));
        *actual_size = size;
        pool_size += size;
        return ptr;
    }

    void free(void * ptr, size_t size) override {
        sn_cuda_set_device(device);
        CUDA_CHECK(cudaFree(ptr));
        pool_size -= size;
    }
};

std::unique_ptr<sn_cuda_pool> sn_backend_cuda_context::new_pool_for_device(sn_backend_cuda_context & ctx,
                                                                               int                         device,
                                                                               [[maybe_unused]] int        stream_no) {
    if (sn_cuda_pool_debug_enabled()) {
        return std::unique_ptr<sn_cuda_pool>(new sn_cuda_pool_debug(device));
    }
#if defined(SN_USE_VMM)
    if (sn_cuda_info().devices[device].vmm) {
        return std::unique_ptr<sn_cuda_pool>(new sn_cuda_pool_vmm(device));
    }
#endif // defined(SN_USE_VMM)
    return std::unique_ptr<sn_cuda_pool>(new sn_cuda_pool_leg(ctx, device));
}

sn_backend_cuda_context::sn_backend_cuda_context(int device) :
    device(device),
    name(SN_CUDA_NAME + std::to_string(device)),
    concurrent_stream_context(std::make_unique<sn_cuda_stream_context>()) {
}

#ifdef USE_CUDA_GRAPH
sn_cuda_graph * sn_backend_cuda_context::cuda_graph(const void * first_node_ptr, int64_t time_now) {
    // Give all cached graphs 10s to be reused after an idle period, without updating each graph.
    if (!cuda_graphs.empty() && time_now - last_graph_use_time >= 10'000'000) {
        next_graph_eviction_time = time_now + 10'000'000;
    }
    last_graph_use_time = time_now;

    // Sweep every 5s during active use, evicting graphs unused for at least 10s.
    if (time_now >= next_graph_eviction_time) {
        next_graph_eviction_time = time_now + 5'000'000;
        for (auto it = cuda_graphs.begin(); it != cuda_graphs.end(); ) {
            if (it->first != first_node_ptr && time_now - it->second->last_used_time >= 10'000'000) {
                it = cuda_graphs.erase(it);
            } else {
                ++it;
            }
        }
    }

    auto it = cuda_graphs.find(first_node_ptr);
    if (it == cuda_graphs.end()) {
        it = cuda_graphs.emplace(first_node_ptr, std::make_unique<sn_cuda_graph>()).first;
    }
    it->second->last_used_time = time_now;
    return it->second.get();
}

bool sn_backend_cuda_context::any_cuda_graph_enabled() const {
    for (const auto & [key, graph] : cuda_graphs) {
        if (graph && graph->is_enabled()) {
            return true;
        }
    }
    return false;
}

bool sn_backend_cuda_context::any_cuda_graph_has_instance() const {
    for (const auto & [key, graph] : cuda_graphs) {
        if (graph && !graph->instances.empty()) {
            return true;
        }
    }
    return false;
}
#endif // USE_CUDA_GRAPH

#if defined(SN_CUDA_USE_PDL)
bool sn_cuda_kernel_can_use_pdl(const void * kernel) {
    static const bool env_pdl_enabled = []() {
        const char * env = getenv("SN_CUDA_PDL");
        return env == nullptr || std::atoi(env) != 0;
    }();
    if (!env_pdl_enabled) {
        return false;
    }

    const int device = sn_cuda_get_device();

    struct cache_key {
        int          device;
        const void * kernel;

        bool operator==(const cache_key & other) const { return device == other.device && kernel == other.kernel; }
    };

    struct cache_key_hash {
        // MurmurHash3 mixing function for better hash distribution (vs. just std::hash which in some implementations simply returns the identity)
        static size_t hash_mix(size_t x) {
            std::uint64_t       y = x;
            const std::uint64_t m = 0xe9846af9b1a615d;

            y ^= y >> 32;
            y *= m;
            y ^= y >> 32;
            y *= m;
            y ^= y >> 28;

            return static_cast<size_t>(y);
        }

        size_t operator()(const cache_key & key) const {
            // Use a nonzero seed to avoid mapping all-zero keys to zero
            size_t h = 42;
            h        = hash_mix(h + key.device);
            h        = hash_mix(h + reinterpret_cast<size_t>(key.kernel));
            return h;
        }
    };

    static std::mutex                                          cache_mutex;
    static std::unordered_map<cache_key, bool, cache_key_hash> cache;

    const cache_key             key = { device, kernel };
    std::lock_guard<std::mutex> lock(cache_mutex);
    const auto                  it = cache.find(key);
    if (it != cache.end()) {
        return it->second;
    }

    cudaFuncAttributes attr = {};
    CUDA_CHECK(cudaFuncGetAttributes(&attr, kernel));

    // PDL device-side primitives are emitted only for PTX versions >= 90.
    // We have to guard on a loaded kernel's PTX version so a kernel forward-JIT'ed
    // from pre-Hopper PTX to a Hopper-or-newer GPU does not opt into PDL.
    const bool can_use_pdl = attr.ptxVersion >= 90;
    cache.emplace(key, can_use_pdl);
    return can_use_pdl;
}
#endif // defined(SN_CUDA_USE_PDL)

// destroying a cuBLAS handle while a graph is being captured in a different thread can result in a CUDA error
// this lock is used to ensure that no cuBLAS handle is destroyed while a graph is being captured

static std::mutex sn_cuda_lock;
static std::condition_variable sn_cuda_lock_cv;
static std::atomic<int> sn_cuda_lock_counter;

sn_backend_cuda_context::~sn_backend_cuda_context() {
    std::unique_lock<std::mutex> lock(sn_cuda_lock);
    sn_cuda_lock_cv.wait(lock, []{ return sn_cuda_lock_counter.load(std::memory_order_relaxed) == 0; });

    if (copy_event != nullptr) {
        CUDA_CHECK(cudaEventDestroy(copy_event));
    }
    for (int i = 0; i < SN_CUDA_MAX_DEVICES; ++i) {
        for (int j = 0; j < SN_CUDA_MAX_STREAMS; ++j) {
            if (streams[i][j] != nullptr) {
                CUDA_CHECK(cudaStreamDestroy(streams[i][j]));
            }
            if (cublas_handles[i][j] != nullptr) {
                CUBLAS_CHECK(cublasDestroy(cublas_handles[i][j]));
            }
            if (cublas_workspaces[i][j] != nullptr) {
                CUDA_CHECK(cudaFree(cublas_workspaces[i][j]));
            }
        }
#if !defined(SN_USE_HIP) && !defined(SN_USE_MUSA) && CUDART_VERSION >= 11080
        if (cublaslt_handles[i] != nullptr) {
            CUBLAS_CHECK(cublasLtDestroy(cublaslt_handles[i]));
        }
#endif
    }
}


// cuda buffer

struct sn_backend_cuda_buffer_context {
    int device;
    void * dev_ptr = nullptr;
    std::string name;

    sn_backend_cuda_buffer_context(int device, void * dev_ptr) :
        device(device), dev_ptr(dev_ptr),
        name(SN_CUDA_NAME + std::to_string(device)) {
    }

    ~sn_backend_cuda_buffer_context() {
        CUDA_CHECK(cudaFree(dev_ptr));
    }
};

static void sn_backend_cuda_buffer_free_buffer(sn_backend_buffer_t buffer) {
    sn_backend_cuda_buffer_context * ctx = (sn_backend_cuda_buffer_context *)buffer->context;
    delete ctx;
}

static bool sn_backend_buffer_is_cuda(sn_backend_buffer_t buffer) {
    return buffer->iface.free_buffer == sn_backend_cuda_buffer_free_buffer;
}

static void * sn_backend_cuda_buffer_get_base(sn_backend_buffer_t buffer) {
    sn_backend_cuda_buffer_context * ctx = (sn_backend_cuda_buffer_context *)buffer->context;
    return ctx->dev_ptr;
}

static enum sn_status sn_backend_cuda_buffer_init_tensor(sn_backend_buffer_t buffer, sn_tensor * tensor) {
    sn_backend_cuda_buffer_context * ctx = (sn_backend_cuda_buffer_context *)buffer->context;

    if (tensor->view_src != NULL) {
        assert(tensor->view_src->buffer->buft == buffer->buft);
        return SN_STATUS_SUCCESS;
    }

    if (sn_is_quantized(tensor->type) && tensor->view_src == nullptr && sn_backend_buffer_get_usage(buffer) != SN_BACKEND_BUFFER_USAGE_COMPUTE) {
        // initialize padding to 0 to avoid possible NaN values
        const size_t original_size = sn_nbytes(tensor);
        const size_t padded_size = sn_backend_buft_get_alloc_size(buffer->buft, tensor);

        if (padded_size > original_size) {
            sn_cuda_set_device(ctx->device);
            CUDA_CHECK(cudaMemsetAsync((char *)tensor->data + original_size, 0, padded_size - original_size, cudaStreamPerThread));
            CUDA_CHECK(cudaStreamSynchronize(cudaStreamPerThread));
        }
    }
    return SN_STATUS_SUCCESS;
}

static void sn_backend_cuda_buffer_memset_tensor(sn_backend_buffer_t buffer, sn_tensor * tensor, uint8_t value, size_t offset, size_t size) {
    sn_backend_cuda_buffer_context * ctx = (sn_backend_cuda_buffer_context *) buffer->context;

    sn_cuda_set_device(ctx->device);
    CUDA_CHECK(cudaMemsetAsync((char *) tensor->data + offset, value, size, cudaStreamPerThread));
    CUDA_CHECK(cudaStreamSynchronize(cudaStreamPerThread));
}

static void sn_backend_cuda_buffer_set_tensor(sn_backend_buffer_t buffer, sn_tensor * tensor, const void * data, size_t offset, size_t size) {
    sn_backend_cuda_buffer_context * ctx = (sn_backend_cuda_buffer_context *) buffer->context;

    sn_cuda_set_device(ctx->device);
    CUDA_CHECK(cudaMemcpyAsync((char *) tensor->data + offset, data, size, cudaMemcpyHostToDevice, cudaStreamPerThread));
    CUDA_CHECK(cudaStreamSynchronize(cudaStreamPerThread));
}

static void sn_backend_cuda_buffer_get_tensor(sn_backend_buffer_t buffer, const sn_tensor * tensor, void * data, size_t offset, size_t size) {
    sn_backend_cuda_buffer_context * ctx = (sn_backend_cuda_buffer_context *) buffer->context;

    sn_cuda_set_device(ctx->device);
    CUDA_CHECK(cudaMemcpyAsync(data, (const char *) tensor->data + offset, size, cudaMemcpyDeviceToHost, cudaStreamPerThread));
    CUDA_CHECK(cudaStreamSynchronize(cudaStreamPerThread));
}

static void sn_backend_cuda_buffer_set_tensor_2d(sn_backend_buffer_t buffer, struct sn_tensor * tensor, const void * data,
        size_t offset, size_t size, size_t n_copies, size_t stride_tensor, size_t stride_data) {
    sn_backend_cuda_buffer_context * ctx = (sn_backend_cuda_buffer_context *) buffer->context;

    sn_cuda_set_device(ctx->device);
    CUDA_CHECK(cudaMemcpy2DAsync(
        (char *) tensor->data + offset, stride_tensor, data, stride_data, size, n_copies, cudaMemcpyHostToDevice, cudaStreamPerThread));
    CUDA_CHECK(cudaStreamSynchronize(cudaStreamPerThread));
}

static void sn_backend_cuda_buffer_get_tensor_2d(sn_backend_buffer_t buffer, const struct sn_tensor * tensor, void * data,
        size_t offset, size_t size, size_t n_copies, size_t stride_tensor, size_t stride_data) {
    sn_backend_cuda_buffer_context * ctx = (sn_backend_cuda_buffer_context *)buffer->context;

    sn_cuda_set_device(ctx->device);
    CUDA_CHECK(cudaMemcpy2DAsync(
        data, stride_data, (const char *) tensor->data + offset, stride_tensor, size, n_copies, cudaMemcpyDeviceToHost, cudaStreamPerThread));
    CUDA_CHECK(cudaStreamSynchronize(cudaStreamPerThread));
}

static void sn_backend_cuda_buffer_set_tensor_n(sn_backend_buffer_t buffer, struct sn_tensor * const * tensors, const void * const * data, const size_t * offsets, const size_t * sizes, size_t n_tensors) {
    sn_backend_cuda_buffer_context * ctx = (sn_backend_cuda_buffer_context *)buffer->context;

    sn_cuda_set_device(ctx->device);

    if (!sn_cuda_pinned_memory_disabled() &&
            sn_cuda_set_tensor_n(ctx->device, tensors, data, offsets, sizes, n_tensors)) {
        return;
    }

    for (size_t i = 0; i < n_tensors; i++) {
        if (sizes[i] == 0) {
            continue;
        }
        CUDA_CHECK(cudaMemcpyAsync(
            (char *) tensors[i]->data + offsets[i],
            data[i],
            sizes[i],
            cudaMemcpyHostToDevice,
            cudaStreamPerThread));
    }

    CUDA_CHECK(cudaStreamSynchronize(cudaStreamPerThread));
}

static void sn_backend_cuda_buffer_get_tensor_n(sn_backend_buffer_t buffer, const struct sn_tensor * const * tensors, void * const * data, const size_t * offsets, const size_t * sizes, size_t n_tensors) {
    sn_backend_cuda_buffer_context * ctx = (sn_backend_cuda_buffer_context *)buffer->context;

    sn_cuda_set_device(ctx->device);

    if (!sn_cuda_pinned_memory_disabled() &&
            sn_cuda_get_tensor_n(ctx->device, tensors, data, offsets, sizes, n_tensors)) {
        return;
    }

    for (size_t i = 0; i < n_tensors; i++) {
        if (sizes[i] == 0) {
            continue;
        }
        CUDA_CHECK(cudaMemcpyAsync(
            data[i],
            (const char *) tensors[i]->data + offsets[i],
            sizes[i],
            cudaMemcpyDeviceToHost,
            cudaStreamPerThread));
    }

    CUDA_CHECK(cudaStreamSynchronize(cudaStreamPerThread));
}

static bool sn_backend_cuda_buffer_cpy_tensor(sn_backend_buffer_t buffer, const sn_tensor * src, sn_tensor * dst) {
    sn_backend_buffer_t src_buf = src->view_src ? src->view_src->buffer : src->buffer;
    sn_backend_buffer_t dst_buf = dst->view_src ? dst->view_src->buffer : dst->buffer;
    if (sn_backend_buffer_is_cuda(src_buf)) {
        sn_backend_cuda_buffer_context * src_ctx = (sn_backend_cuda_buffer_context *)src_buf->context;
        sn_backend_cuda_buffer_context * dst_ctx = (sn_backend_cuda_buffer_context *)dst_buf->context;
        // compare the backing physical devices: distinct virtual devices may share one physical GPU,
        // in which case a same-device copy (not a peer copy) is required
        const int src_physical = sn_cuda_get_physical_device(src_ctx->device);
        const int dst_physical = sn_cuda_get_physical_device(dst_ctx->device);
        if (src_physical == dst_physical) {
            CUDA_CHECK(cudaMemcpyAsync(dst->data, src->data, sn_nbytes(src), cudaMemcpyDeviceToDevice, cudaStreamPerThread));
        } else {
#ifdef SN_CUDA_NO_PEER_COPY
            return false;
#else
            CUDA_CHECK(cudaMemcpyPeerAsync(dst->data, dst_physical, src->data, src_physical, sn_nbytes(src), cudaStreamPerThread));
#endif
        }
        CUDA_CHECK(cudaStreamSynchronize(cudaStreamPerThread));
        return true;
    }
    return false;

    SN_UNUSED(buffer);
}

static bool sn_backend_cuda_buffer_cpy_tensor_n(sn_backend_buffer_t buffer, const struct sn_tensor * const * srcs, struct sn_tensor * const * dsts, size_t n_tensors) {
    sn_backend_cuda_buffer_context * dst_ctx = (sn_backend_cuda_buffer_context *)buffer->context;

    for (size_t i = 0; i < n_tensors; i++) {
        sn_backend_buffer_t src_buf = srcs[i]->view_src ? srcs[i]->view_src->buffer : srcs[i]->buffer;
        if (!sn_backend_buffer_is_cuda(src_buf)) {
            return false;
        }
    }

#ifdef SN_CUDA_NO_PEER_COPY
    for (size_t i = 0; i < n_tensors; i++) {
        sn_backend_buffer_t src_buf = srcs[i]->view_src ? srcs[i]->view_src->buffer : srcs[i]->buffer;
        sn_backend_buffer_t dst_buf = dsts[i]->view_src ? dsts[i]->view_src->buffer : dsts[i]->buffer;
        sn_backend_cuda_buffer_context * src_ctx = (sn_backend_cuda_buffer_context *)src_buf->context;
        sn_backend_cuda_buffer_context * dst_ctx_i = (sn_backend_cuda_buffer_context *)dst_buf->context;
        const int src_physical = sn_cuda_get_physical_device(src_ctx->device);
        const int dst_physical = sn_cuda_get_physical_device(dst_ctx_i->device);
        if (src_physical != dst_physical) {
            return false;
        }
    }
#endif

    sn_cuda_set_device(dst_ctx->device);

    for (size_t i = 0; i < n_tensors; i++) {
        sn_backend_buffer_t src_buf = srcs[i]->view_src ? srcs[i]->view_src->buffer : srcs[i]->buffer;
        sn_backend_buffer_t dst_buf = dsts[i]->view_src ? dsts[i]->view_src->buffer : dsts[i]->buffer;
        sn_backend_cuda_buffer_context * src_ctx = (sn_backend_cuda_buffer_context *)src_buf->context;
        sn_backend_cuda_buffer_context * dst_ctx_i = (sn_backend_cuda_buffer_context *)dst_buf->context;
        const int src_physical = sn_cuda_get_physical_device(src_ctx->device);
        const int dst_physical = sn_cuda_get_physical_device(dst_ctx_i->device);
        if (src_physical == dst_physical) {
            CUDA_CHECK(cudaMemcpyAsync(dsts[i]->data, srcs[i]->data, sn_nbytes(srcs[i]), cudaMemcpyDeviceToDevice, cudaStreamPerThread));
        } else {
#ifdef SN_CUDA_NO_PEER_COPY
            SN_ABORT("peer copy not supported");
#else
            CUDA_CHECK(cudaMemcpyPeerAsync(dsts[i]->data, dst_physical, srcs[i]->data, src_physical, sn_nbytes(srcs[i]), cudaStreamPerThread));
#endif
        }
    }

    CUDA_CHECK(cudaStreamSynchronize(cudaStreamPerThread));
    return true;
}

static void sn_backend_cuda_buffer_clear(sn_backend_buffer_t buffer, uint8_t value) {
    sn_backend_cuda_buffer_context * ctx = (sn_backend_cuda_buffer_context *)buffer->context;

    sn_cuda_set_device(ctx->device);
    CUDA_CHECK(cudaMemsetAsync(ctx->dev_ptr, value, buffer->size, cudaStreamPerThread));
    CUDA_CHECK(cudaStreamSynchronize(cudaStreamPerThread));
}

static const sn_backend_buffer_i sn_backend_cuda_buffer_interface = {
    /* .free_buffer     = */ sn_backend_cuda_buffer_free_buffer,
    /* .get_base        = */ sn_backend_cuda_buffer_get_base,
    /* .init_tensor     = */ sn_backend_cuda_buffer_init_tensor,
    /* .memset_tensor   = */ sn_backend_cuda_buffer_memset_tensor,
    /* .set_tensor      = */ sn_backend_cuda_buffer_set_tensor,
    /* .get_tensor      = */ sn_backend_cuda_buffer_get_tensor,
    /* .set_tensor_2d   = */ sn_backend_cuda_buffer_set_tensor_2d,
    /* .get_tensor_2d   = */ sn_backend_cuda_buffer_get_tensor_2d,
    /* .cpy_tensor      = */ sn_backend_cuda_buffer_cpy_tensor,
    /* .clear           = */ sn_backend_cuda_buffer_clear,
    /* .reset           = */ NULL,
    /* .set_tensor_n    = */ sn_backend_cuda_buffer_set_tensor_n,
    /* .get_tensor_n    = */ sn_backend_cuda_buffer_get_tensor_n,
    /* .cpy_tensor_n    = */ sn_backend_cuda_buffer_cpy_tensor_n,
};

// cuda buffer type
struct sn_backend_cuda_buffer_type_context {
    int device;
    std::string name;
};

static const char * sn_backend_cuda_buffer_type_get_name(sn_backend_buffer_type_t buft) {
    sn_backend_cuda_buffer_type_context * ctx = (sn_backend_cuda_buffer_type_context *)buft->context;

    return ctx->name.c_str();
}

static bool sn_backend_buft_is_cuda(sn_backend_buffer_type_t buft) {
    return buft->iface.get_name == sn_backend_cuda_buffer_type_get_name;
}

static sn_backend_buffer_t sn_backend_cuda_buffer_type_alloc_buffer(sn_backend_buffer_type_t buft, size_t size) {
    sn_backend_cuda_buffer_type_context * buft_ctx = (sn_backend_cuda_buffer_type_context *)buft->context;

    sn_cuda_set_device(buft_ctx->device);

    void * dev_ptr;
    cudaError_t err = sn_cuda_device_malloc(&dev_ptr, size, buft_ctx->device);
    if (err != cudaSuccess) {
        // clear the error
        (void)cudaGetLastError();
        SN_LOG_ERROR("%s: allocating %.2f MiB on device %d: cudaMalloc failed: %s\n", __func__, size / 1024.0 / 1024.0, buft_ctx->device, cudaGetErrorString(err));
        return nullptr;
    }

    sn_backend_cuda_buffer_context * ctx = new sn_backend_cuda_buffer_context(buft_ctx->device, dev_ptr);

    return sn_backend_buffer_init(buft, sn_backend_cuda_buffer_interface, ctx, size);
}

static size_t sn_backend_cuda_buffer_type_get_alignment(sn_backend_buffer_type_t buft) {
    return 128;

    SN_UNUSED(buft);
}

static size_t sn_backend_cuda_buffer_type_get_alloc_size(sn_backend_buffer_type_t buft, const sn_tensor * tensor) {
    sn_backend_cuda_buffer_type_context * buft_ctx = (sn_backend_cuda_buffer_type_context *) buft->context;

    size_t size = tensor->op == SN_OP_FLASH_ATTN_EXT
        ? sn_cuda_flash_attn_ext_get_alloc_size(buft_ctx->device, tensor)
        : sn_nbytes(tensor);
    int64_t ne0 = tensor->ne[0];

    // [TAG_ALLOC_SIZE_EXPAND]
    if (sn_is_quantized(tensor->type)) {
        if (ne0 % MATRIX_ROW_PADDING != 0) {
            SN_ASSERT(tensor->nb[0] == sn_element_size(tensor));
            size += sn_row_size(tensor->type, MATRIX_ROW_PADDING - ne0 % MATRIX_ROW_PADDING);
        }
    }

    return size;
}

static const sn_backend_buffer_type_i sn_backend_cuda_buffer_type_interface = {
    /* .get_name            = */ sn_backend_cuda_buffer_type_get_name,
    /* .alloc_buffer        = */ sn_backend_cuda_buffer_type_alloc_buffer,
    /* .alloc_buffer_n      = */ NULL,
    /* .get_alignment       = */ sn_backend_cuda_buffer_type_get_alignment,
    /* .get_max_size        = */ NULL, // defaults to SIZE_MAX
    /* .get_alloc_size      = */ sn_backend_cuda_buffer_type_get_alloc_size,
    /* .get_alloc_size_n    = */ NULL,
    /* .is_host             = */ NULL,
};

sn_backend_buffer_type_t sn_backend_cuda_buffer_type(int device) {
    static std::mutex mutex;
    std::lock_guard<std::mutex> lock(mutex);

    if (device >= sn_backend_cuda_get_device_count()) {
        return nullptr;
    }

    static sn_backend_buffer_type sn_backend_cuda_buffer_types[SN_CUDA_MAX_DEVICES];

    static bool sn_backend_cuda_buffer_type_initialized = false;

    if (!sn_backend_cuda_buffer_type_initialized) {
        for (int i = 0; i < sn_backend_cuda_get_device_count(); i++) {
            sn_backend_cuda_buffer_types[i] = {
                /* .iface    = */ sn_backend_cuda_buffer_type_interface,
                /* .device   = */ sn_backend_reg_dev_get(sn_backend_cuda_reg(), i),
                /* .context  = */ new sn_backend_cuda_buffer_type_context{i, SN_CUDA_NAME + std::to_string(i)},
            };
        }
        sn_backend_cuda_buffer_type_initialized = true;
    }

    return &sn_backend_cuda_buffer_types[device];
}

// Communication context for multi-GPU AllReduce during tensor parallelism.
//
// Created once per meta backend instance.  Resources for the selected mode
// (NCCL communicators or the internal AllReduce pipeline) are initialised
// eagerly during comm_init so any init failure surfaces at startup rather
// than mid-run.
struct sn_backend_cuda_comm_context {
    using try_allreduce_fn = bool(*)(sn_backend_cuda_comm_context *, struct sn_tensor **);

    std::vector<sn_backend_t> backends;
    std::vector<int>            dev_ids;

    // Set by the init chain (comm_init_{nccl, internal, none}) to one of
    // try_allreduce_{nccl, internal, butterfly}.  nccl needs `comms`,
    // internal needs `ar_pipeline`, butterfly needs nothing.  Per-call
    // failures return false; the meta backend's generic implementation then
    // handles that call.
    try_allreduce_fn            try_allreduce = nullptr;

    sn_cuda_ar_pipeline *     ar_pipeline = nullptr;

    // Number of ranks in the communicator when each rank is a separate process. Zero unless
    // comm_init_rank created this context.
    int                         world_size = 0;

    // Number of ranks taking part in the reduction. For a communicator from comm_init_rank this is
    // world_size. Otherwise it is the number of backends this process holds. The NCCL reduction
    // uses it to choose the tensor size below which it reduces in F32 rather than converting to
    // BF16 first.
    size_t n_ranks() const {
        return world_size > 0 ? (size_t) world_size : backends.size();
    }

#ifdef SN_USE_NCCL
    std::vector<ncclComm_t>     comms;
#endif // SN_USE_NCCL

    ~sn_backend_cuda_comm_context() {
#ifdef SN_USE_NCCL
        for (ncclComm_t comm : comms) {
            NCCL_CHECK(ncclCommDestroy(comm));
        }
#endif // SN_USE_NCCL
        sn_cuda_ar_pipeline_free(ar_pipeline);
    }
};

#ifdef SN_USE_NCCL
// AllReduce via NCCL. Reduces as FP32 for small tensors and BF16 for large
// tensors (bandwidth-bound), then converts back to FP32.
static bool sn_backend_cuda_comm_allreduce_nccl(
        sn_backend_cuda_comm_context * comm_ctx, struct sn_tensor ** tensors) {
    const int64_t ne = sn_nelements(tensors[0]);
    // FIXME the input of llm_graph_context::build_in_out_ids can produce a tensor with 0 elements if n_outputs == 0
    // This then causes a crash in this function
    if (ne == 0) {
        return true;
    }

    const size_t n_backends = comm_ctx->backends.size();
    const size_t n_ranks    = comm_ctx->n_ranks();

    for (size_t i = 0; i < n_backends; ++i) {
        SN_ASSERT(tensors[i] != nullptr);
        SN_ASSERT(sn_nelements(tensors[i]) == ne);
        SN_ASSERT(sn_is_contiguously_allocated(tensors[i]));
    }

    // For small tensors, simply reduce them as FP32.
    // The following heuristic for how "small" a tensor should be is based on RTX 4090s connected via 16x PCIe 4.0.
    if ((n_ranks <= 2 && ne < 32768) || (n_ranks == 3 && ne < 131072) || (n_ranks >= 4 && ne < 262144)) {
        for (size_t i = 0; i < n_backends; ++i) {
            if ((tensors[i]->flags & SN_TENSOR_FLAG_COMPUTE) == 0) {
                sn_backend_cuda_context * cuda_ctx = (sn_backend_cuda_context *) comm_ctx->backends[i]->context;
                sn_cuda_set_device(cuda_ctx->device);
                CUDA_CHECK(cudaMemsetAsync(tensors[i]->data, 0, sn_nbytes(tensors[i]), cuda_ctx->stream()));
            }
        }
        NCCL_CHECK(ncclGroupStart());
        for (size_t i = 0; i < n_backends; ++i) {
            sn_backend_cuda_context * cuda_ctx = (sn_backend_cuda_context *) comm_ctx->backends[i]->context;
            NCCL_CHECK(ncclAllReduce(tensors[i]->data, tensors[i]->data, ne, ncclFloat, ncclSum, comm_ctx->comms[i], cuda_ctx->stream()));
        }
        NCCL_CHECK(ncclGroupEnd());
        return true;
    }

    // For large tensors it's faster to compress them to BF16 for the reduction:
    to_bf16_cuda_t to_bf16 = sn_get_to_bf16_cuda(SN_TYPE_F32);
    to_fp32_cuda_t to_fp32 = sn_get_to_fp32_cuda(SN_TYPE_BF16);

    sn_cuda_pool_alloc<nv_bfloat16> tmp[SN_CUDA_MAX_DEVICES];
    for (size_t i = 0; i < n_backends; ++i) {
        sn_backend_cuda_context * cuda_ctx = (sn_backend_cuda_context *) comm_ctx->backends[i]->context;
        tmp[i].pool = &cuda_ctx->pool();
        tmp[i].alloc(ne);

        sn_cuda_set_device(cuda_ctx->device);
        if (tensors[i]->flags & SN_TENSOR_FLAG_COMPUTE) {
            to_bf16(tensors[i]->data, tmp[i].get(), ne, cuda_ctx->stream());
        } else {
            CUDA_CHECK(cudaMemsetAsync(tmp[i].get(), 0, ne * sizeof(nv_bfloat16), cuda_ctx->stream()));
        }
        CUDA_CHECK(cudaGetLastError());
    }

    NCCL_CHECK(ncclGroupStart());
    for (size_t i = 0; i < n_backends; ++i) {
        sn_backend_cuda_context * cuda_ctx = (sn_backend_cuda_context *) comm_ctx->backends[i]->context;
        NCCL_CHECK(ncclAllReduce(tmp[i].get(), tmp[i].get(), ne, ncclBfloat16, ncclSum, comm_ctx->comms[i], cuda_ctx->stream()));
    }
    NCCL_CHECK(ncclGroupEnd());

    for (size_t i = 0; i < n_backends; ++i) {
        sn_backend_cuda_context * cuda_ctx = (sn_backend_cuda_context *) comm_ctx->backends[i]->context;

        sn_cuda_set_device(cuda_ctx->device);
        to_fp32(tmp[i].get(), (float *) tensors[i]->data, ne, cuda_ctx->stream());
        CUDA_CHECK(cudaGetLastError());
    }

    return true;
}
#endif // SN_USE_NCCL

// Run the internal AR pipeline.  Returns false on unsupported / failed input
// -- the caller decides whether to abort (env-forced) or fall back silently.
static bool sn_backend_cuda_comm_allreduce_internal(
        sn_backend_cuda_comm_context * comm_ctx, struct sn_tensor ** tensors) {
    SN_ASSERT(comm_ctx->ar_pipeline != nullptr);

    const size_t n_backends = comm_ctx->backends.size();
    SN_ASSERT(n_backends == 2);
    SN_ASSERT(tensors[0] != nullptr);

    const int64_t   ne   = sn_nelements(tensors[0]);
    const sn_type type = tensors[0]->type;

    if (type != SN_TYPE_F32 && type != SN_TYPE_F16 && type != SN_TYPE_BF16) {
        SN_LOG_DEBUG("%s: internal unsupported: type=%d\n", __func__, (int) type);
        return false;
    }

    if (ne == 0) {
        return true;
    }

    for (size_t i = 0; i < n_backends; ++i) {
        if (tensors[i] == nullptr) {
            SN_LOG_ERROR("%s: internal failed: tensor[%zu] is null\n", __func__, i);
            return false;
        }
        if (sn_nelements(tensors[i]) != ne || tensors[i]->type != type) {
            SN_LOG_ERROR("%s: internal failed: tensor[%zu] ne=%" PRId64 " type=%d expected ne=%" PRId64 " type=%d\n",
                           __func__, i, sn_nelements(tensors[i]), (int) tensors[i]->type, ne, (int) type);
            return false;
        }
        if (!sn_is_contiguously_allocated(tensors[i])) {
            SN_LOG_DEBUG("%s: internal unsupported: tensor[%zu] is not contiguously allocated: ne=%" PRId64 " nbytes=%zu packed=%zu type=%d\n",
                           __func__, i, ne, sn_nbytes(tensors[i]),
                           (size_t) ne * sn_type_size(type) / sn_blck_size(type), (int) type);
            return false;
        }
        if (((uintptr_t) tensors[i]->data & 0xF) != 0) {
            SN_LOG_DEBUG("%s: internal unsupported: tensor[%zu] data pointer is not 16-byte aligned: %p type=%d ne=%" PRId64 "\n",
                           __func__, i, tensors[i]->data, (int) type, ne);
            return false;
        }
        SN_ASSERT((sn_nbytes(tensors[i]) & 0xF) == 0);
    }

    return sn_cuda_ar_allreduce(comm_ctx->ar_pipeline, comm_ctx->backends.data(), tensors);
}

// ---------------------------------------------------------------------------
// Per-call dispatch -- three variants, one per backend.  Each is set as
// comm_ctx->try_allreduce by the matching init step.  Per-call failure
// returns false; the meta backend's generic implementation handles that call.
// ---------------------------------------------------------------------------

#ifdef SN_USE_NCCL
static bool sn_backend_cuda_comm_try_allreduce_nccl(
        sn_backend_cuda_comm_context * comm_ctx, struct sn_tensor ** tensors) {
    return sn_backend_cuda_comm_allreduce_nccl(comm_ctx, tensors);
}
#endif // SN_USE_NCCL

static bool sn_backend_cuda_comm_try_allreduce_internal(
        sn_backend_cuda_comm_context * comm_ctx, struct sn_tensor ** tensors) {
    return sn_backend_cuda_comm_allreduce_internal(comm_ctx, tensors);
}

static bool sn_backend_cuda_comm_try_allreduce_butterfly(
        sn_backend_cuda_comm_context *, struct sn_tensor **) {
    return false;
}

static void sn_backend_cuda_comm_free(void * comm_ctx_v) {
    if (comm_ctx_v == nullptr) {
        return;
    }
    delete static_cast<sn_backend_cuda_comm_context *>(comm_ctx_v);
}

// ---------------------------------------------------------------------------
// Init -- chained nccl -> internal -> none.  Each step tries to bring up its
// resource; on failure it warns and recurses into the next step.
// ---------------------------------------------------------------------------
static void sn_backend_cuda_comm_init_none(sn_backend_cuda_comm_context * ret) {
    ret->try_allreduce = sn_backend_cuda_comm_try_allreduce_butterfly;
}

static void sn_backend_cuda_comm_init_internal(sn_backend_cuda_comm_context * ret) {
    ret->ar_pipeline = sn_cuda_ar_pipeline_init(ret->dev_ids.data(), ret->dev_ids.size());
    if (ret->ar_pipeline) {
        ret->try_allreduce = sn_backend_cuda_comm_try_allreduce_internal;
        return;
    }

    // Clear sticky CUDA error from the failed init.
    (void) cudaGetLastError();
    SN_LOG_WARN("internal AllReduce init failed (n_devices != 2?); "
                  "falling back to meta-backend butterfly\n");
    sn_backend_cuda_comm_init_none(ret);
}

static void sn_backend_cuda_comm_init_nccl(sn_backend_cuda_comm_context * ret) {
#ifdef SN_USE_NCCL
    // Disabling NCCL path when CUDA virtual devices are in use since NCCL requires one distinct physical GPU per rank.
    const sn_cuda_device_info & info = sn_cuda_info();
    if (info.device_count > info.physical_device_count) {
        SN_LOG_WARN("NCCL disabled: virtual devices in use; "
                      "falling back to internal AllReduce\n");
        sn_backend_cuda_comm_init_internal(ret);
        return;
    }

    const size_t n = ret->dev_ids.size();
    ret->comms.resize(n);
    ncclResult_t rc = ncclCommInitAll(ret->comms.data(), (int) n, ret->dev_ids.data());
    if (rc == ncclSuccess) {
        ret->try_allreduce = sn_backend_cuda_comm_try_allreduce_nccl;
        return;
    }

    ret->comms.clear();
    SN_LOG_WARN("NCCL init failed (%s); falling back to internal AllReduce\n",
                  ncclGetErrorString(rc));
#else // SN_USE_NCCL
#ifndef SN_USE_HIP
    SN_LOG_WARN("NCCL not compiled in; falling back to internal AllReduce.  "
                  "Recompile with -DSN_USE_NCCL=ON for best multi-GPU performance.\n");
#endif // !SN_USE_HIP
#endif // SN_USE_NCCL

    sn_backend_cuda_comm_init_internal(ret);
}

// Top-level init.  Picks one of the three init paths based on
// SN_CUDA_ALLREDUCE (or the platform default) and lets the chain handle
// any fallback.  Unrecognised env values warn and fall through to the
// platform default.
static void * sn_backend_cuda_comm_init(sn_backend_t * backends, size_t n_backends) {
    for (size_t i = 0; i < n_backends; i++) {
        if (!sn_backend_is_cuda(backends[i])) {
            return nullptr;
        }
    }

    auto * ret = new sn_backend_cuda_comm_context;
    ret->backends.assign(backends, backends + n_backends);
    ret->dev_ids.reserve(n_backends);
    for (size_t i = 0; i < n_backends; i++) {
        ret->dev_ids.push_back(static_cast<sn_backend_cuda_context *>(backends[i]->context)->device);
    }

    const char * env = getenv("SN_CUDA_ALLREDUCE");
    if (!env) {
        // Platform default: Linux uses NCCL, otherwise (generally Windows) internal
#if defined(__linux__)
        sn_backend_cuda_comm_init_nccl(ret);
#else
        sn_backend_cuda_comm_init_internal(ret);
#endif // defined(__linux__)
    } else {
        std::string env_str(env);
        if (env_str == "nccl") {
            sn_backend_cuda_comm_init_nccl(ret);
        } else if (env_str == "internal") {
            sn_backend_cuda_comm_init_internal(ret);
        } else if (env_str == "none") {
            sn_backend_cuda_comm_init_none(ret);
        } else {
            SN_LOG_WARN("unknown SN_CUDA_ALLREDUCE value: %s\n", env);
            sn_backend_cuda_comm_init_none(ret);
        }
    }

    return ret;
}

#ifdef SN_USE_NCCL
// Builds the communicator with ncclCommInitRank, for the case where each rank is its own
// process. Blocks until all world_size ranks have joined.
static void * sn_backend_cuda_comm_init_rank(sn_backend_t backend, int rank, int world_size,
                                               sn_backend_comm_bootstrap_callback bootstrap_callback, void * bootstrap_callback_data) {
    if (world_size < 1 || rank < 0 || rank >= world_size) {
        SN_LOG_ERROR("%s: invalid rank %d for world size %d\n", __func__, rank, world_size);
        return nullptr;
    }

    // Every rank sends whether its local checks passed, and rank 0 also sends the NCCL unique id.
    // So all ranks either join together or fail together, and no rank waits in ncclCommInitRank alone.
    struct bootstrap_msg {
        uint8_t      ok;
        ncclUniqueId id;
    };
    bootstrap_msg local;
    memset(&local, 0, sizeof(local));
    local.ok = 1;

    if (!sn_backend_is_cuda(backend)) {
        SN_LOG_ERROR("%s: backend is not a CUDA backend\n", __func__);
        local.ok = 0;
    } else {
        // NCCL requires one distinct physical GPU per rank, see sn_backend_cuda_comm_init_nccl.
        const sn_cuda_device_info & info = sn_cuda_info();
        if (info.device_count > info.physical_device_count) {
            SN_LOG_ERROR("%s: CUDA virtual devices are in use, which NCCL does not support\n", __func__);
            local.ok = 0;
        }
    }
    if (local.ok && rank == 0) {
        const ncclResult_t rc = ncclGetUniqueId(&local.id);
        if (rc != ncclSuccess) {
            SN_LOG_ERROR("%s: ncclGetUniqueId failed (%s)\n", __func__, ncclGetErrorString(rc));
            local.ok = 0;
        }
    }

    std::vector<bootstrap_msg> all(world_size);
    if (!bootstrap_callback(bootstrap_callback_data, &local, all.data(), sizeof(local))) {
        SN_LOG_ERROR("%s: bootstrap exchange failed on rank %d\n", __func__, rank);
        return nullptr;
    }
    for (int i = 0; i < world_size; i++) {
        if (!all[i].ok) {
            SN_LOG_ERROR("%s: rank %d failed its setup checks\n", __func__, i);
            return nullptr;
        }
    }

    sn_backend_cuda_context * cuda_ctx = (sn_backend_cuda_context *) backend->context;

    auto * ret = new sn_backend_cuda_comm_context;
    ret->backends.push_back(backend);
    ret->dev_ids.push_back(cuda_ctx->device);
    ret->world_size = world_size;
    ret->comms.resize(1);
    ret->try_allreduce = sn_backend_cuda_comm_try_allreduce_nccl;

    // On DGX Spark, NCCL picks 64 channels by default, which is slower and uses more memory than 8.
    // NCCL_MAX_CTAS still overrides this.
    ncclConfig_t config = NCCL_CONFIG_INITIALIZER;
    const int cc = sn_cuda_info().devices[cuda_ctx->device].cc;
    if (SN_CUDA_CC_IS_NVIDIA(cc) && cc == SN_CUDA_CC_GB10) {
        config.maxCTAs = 8;
    }

    sn_cuda_set_device(cuda_ctx->device);
    const ncclResult_t rc = ncclCommInitRankConfig(&ret->comms[0], world_size, all[0].id, rank, &config);
    if (rc != ncclSuccess) {
        SN_LOG_ERROR("%s: ncclCommInitRankConfig failed for rank %d/%d (%s)\n",
                       __func__, rank, world_size, ncclGetErrorString(rc));
        ret->comms.clear();
        delete ret;
        return nullptr;
    }

    SN_LOG_INFO("%s: joined NCCL communicator as rank %d/%d on device %d\n",
                  __func__, rank, world_size, cuda_ctx->device);
    return ret;
}
#endif // SN_USE_NCCL

// Top-level dispatch -- calls the function pointer chosen by comm_init.
// Returns false to let the meta-backend's butterfly run.
static bool sn_backend_cuda_comm_allreduce_tensor(void * comm_ctx_v, struct sn_tensor ** tensors) {
    if (comm_ctx_v == nullptr) {
        return false;
    }
    auto * comm_ctx = static_cast<sn_backend_cuda_comm_context *>(comm_ctx_v);
    return comm_ctx->try_allreduce(comm_ctx, tensors);
}

// host buffer type

static const char * sn_backend_cuda_host_buffer_type_name(sn_backend_buffer_type_t buft) {
    return SN_CUDA_NAME "_Host";

    SN_UNUSED(buft);
}

static bool sn_backend_buft_is_cuda_host(sn_backend_buffer_type_t buft) {
    return buft->iface.get_name == sn_backend_cuda_host_buffer_type_name;
}

static void sn_backend_cuda_host_buffer_free_buffer(sn_backend_buffer_t buffer) {
    CUDA_CHECK(cudaFreeHost(buffer->context));
}

static void * sn_cuda_host_malloc(size_t size) {
    if (sn_cuda_pinned_memory_disabled()) {
        return nullptr;
    }

    void * ptr = nullptr;
    cudaError_t err = cudaMallocHost((void **) &ptr, size);
    if (err != cudaSuccess) {
        // clear the error
        (void)cudaGetLastError();
        SN_LOG_DEBUG("%s: failed to allocate %.2f MiB of pinned memory: %s\n", __func__,
                           size / 1024.0 / 1024.0, cudaGetErrorString(err));
        return nullptr;
    }

    return ptr;
}

static sn_backend_buffer_t sn_backend_cuda_host_buffer_type_alloc_buffer(sn_backend_buffer_type_t buft, size_t size) {
    void * ptr = sn_cuda_host_malloc(size);

    if (ptr == nullptr) {
        // fallback to cpu buffer
        return sn_backend_buft_alloc_buffer(sn_backend_cpu_buffer_type(), size);
    }

    sn_backend_buffer_t buffer = sn_backend_cpu_buffer_from_ptr(ptr, size);
    buffer->buft = buft;
    buffer->iface.free_buffer = sn_backend_cuda_host_buffer_free_buffer;

    return buffer;
}

static size_t sn_backend_cuda_host_buffer_type_get_max_size(sn_backend_buffer_type_t buft) {
    SN_UNUSED(buft);
    // very large pinned allocations can fail (e.g. on Windows) and fall back to pageable memory, smaller ones succeed
    return 4ull*1024*1024*1024;
}

sn_backend_buffer_type_t sn_backend_cuda_host_buffer_type() {
    static struct sn_backend_buffer_type sn_backend_cuda_buffer_type_host = {
        /* .iface    = */ {
            /* .get_name            = */ sn_backend_cuda_host_buffer_type_name,
            /* .alloc_buffer        = */ sn_backend_cuda_host_buffer_type_alloc_buffer,
            /* .alloc_buffer_n      = */ NULL,
            /* .get_alignment       = */ sn_backend_cpu_buffer_type()->iface.get_alignment,
            /* .get_max_size        = */ sn_backend_cuda_host_buffer_type_get_max_size,
            /* .get_alloc_size      = */ sn_backend_cpu_buffer_type()->iface.get_alloc_size,
            /* .get_alloc_size_n    = */ NULL,
            /* .is_host             = */ sn_backend_cpu_buffer_type()->iface.is_host,
        },
        /* .device   = */ sn_backend_reg_dev_get(sn_backend_cuda_reg(), 0),
        /* .context  = */ nullptr,
    };

    return &sn_backend_cuda_buffer_type_host;
}

//static bool sn_backend_buffer_is_cuda_host(sn_backend_buffer_t buffer) {
//    return buffer->buft->iface.get_name == sn_backend_cuda_host_buffer_type_name;
//}

/// kernels

typedef void (*sn_cuda_op_mul_mat_t)(
    sn_backend_cuda_context & ctx,
    const sn_tensor * src0, const sn_tensor * src1, sn_tensor * dst, const char * src0_dd_i, const float * src1_ddf_i,
    const char * src1_ddq_i, float * dst_dd_i, const int64_t row_low, const int64_t row_high, const int64_t src1_ncols,
    const int64_t src1_padded_row_size, cudaStream_t stream);

static __global__ void k_compute_batched_ptrs(
        const void * src0_as_f16, const void * src1_as_f16, char * dst,
        const void ** ptrs_src, void ** ptrs_dst,
        int64_t ne12, int64_t ne13,
        int64_t ne23,
        size_t  nb02, size_t  nb03,
        size_t  nb12, size_t  nb13,
        size_t  nbd2, size_t  nbd3,
        int64_t r2,   int64_t r3) {
    const int64_t i13 = blockIdx.x * blockDim.x + threadIdx.x;
    const int64_t i12 = blockIdx.y * blockDim.y + threadIdx.y;

    if (i13 >= ne13 || i12 >= ne12) {
        return;
    }

    const int64_t i03 = i13 / r3;
    const int64_t i02 = i12 / r2;

    ptrs_src[0*ne23 + i12 + i13*ne12] = (const char *) src0_as_f16 + i02*nb02 + i03*nb03;
    ptrs_src[1*ne23 + i12 + i13*ne12] = (const char *) src1_as_f16 + i12*nb12 + i13*nb13;
    ptrs_dst[0*ne23 + i12 + i13*ne12] = (      char *)         dst + i12*nbd2 + i13*nbd3;
}

// Type traits for mapping sn types to CUDA/cuBLAS types
template<sn_type T>
struct batched_mul_mat_traits;

template<>
struct batched_mul_mat_traits<SN_TYPE_F32> {
    using cuda_type = float;
    static inline const cublasComputeType_t compute_type = CUBLAS_COMPUTE_32F;
    static inline const cudaDataType_t data_type = CUDA_R_32F;
    static inline const sn_type sn_type_val = SN_TYPE_F32;
    static inline const float alpha = 1.0f;
    static inline const float beta = 0.0f;
    static inline const void* get_alpha() { static const float val = alpha; return &val; }
    static inline const void* get_beta() { static const float val = beta; return &val; }
    static inline auto convert(sn_type src_type) { return sn_get_to_fp32_cuda(src_type); }
    static inline auto convert_nc(sn_type src_type) { return sn_get_to_fp32_nc_cuda(src_type); }
};

template<>
struct batched_mul_mat_traits<SN_TYPE_BF16> {
    using cuda_type = nv_bfloat16;
    static inline const cublasComputeType_t compute_type = CUBLAS_COMPUTE_32F;
    static inline const cudaDataType_t data_type = CUDA_R_16BF;
    static inline const sn_type sn_type_val = SN_TYPE_BF16;
    static inline const float alpha = 1.0f;
    static inline const float beta = 0.0f;
    static inline const void* get_alpha() { static const float val = alpha; return &val; }
    static inline const void* get_beta() { static const float val = beta; return &val; }
    static inline auto convert(sn_type src_type) { return sn_get_to_bf16_cuda(src_type); }
    static inline auto convert_nc(sn_type src_type) { return sn_get_to_bf16_nc_cuda(src_type); }
};

template<>
struct batched_mul_mat_traits<SN_TYPE_F16> {
    using cuda_type = half;
    static inline const cublasComputeType_t compute_type = CUBLAS_COMPUTE_16F;
    static inline const cudaDataType_t data_type = CUDA_R_16F;
    static inline const sn_type sn_type_val = SN_TYPE_F16;
    static inline const half alpha = 1.0;
    static inline const half beta = 0.0;
    static inline const void* get_alpha() { static const half val = alpha; return &val; }
    static inline const void* get_beta() { static const half val = beta; return &val; }
    static inline auto convert(sn_type src_type) { return sn_get_to_fp16_cuda(src_type); }
    static inline auto convert_nc(sn_type src_type) { return sn_get_to_fp16_nc_cuda(src_type); }
};

template<sn_type compute_type>
static void sn_cuda_mul_mat_cublas_impl(sn_backend_cuda_context & ctx, const sn_tensor * src0, const sn_tensor * src1, sn_tensor * dst) {
    using traits = batched_mul_mat_traits<compute_type>;
    using cuda_t = typename traits::cuda_type;

    // F32 chunks can have padding between rows to preserve the original destination stride.
    SN_ASSERT(sn_is_contiguous(dst) ||
        (compute_type == SN_TYPE_F32 && sn_is_contiguous_1(dst)));

    SN_TENSOR_BINARY_OP_LOCALS

    const int64_t ldc = nb1 / sizeof(float);
    const int64_t ne_dst = sn_nelements(dst);
    cudaStream_t main_stream = ctx.stream();
    cublasHandle_t cublas_h = ctx.cublas_handle();

    const size_t src0_ts = sn_type_size(src0->type);
    SN_ASSERT(nb00 == src0_ts);
    int64_t s01 = nb01 / src0_ts;
    int64_t s02 = nb02 / src0_ts;
    int64_t s03 = nb03 / src0_ts;

    const size_t src1_ts = sn_type_size(src1->type);
    SN_ASSERT(nb10 == src1_ts);
    int64_t s11 = nb11 / src1_ts;
    int64_t s12 = nb12 / src1_ts;
    int64_t s13 = nb13 / src1_ts;

    float * dst_ddf = (float *) dst->data;

    const cuda_t * src0_ptr = nullptr;
    const cuda_t * src1_ptr = nullptr;

    sn_cuda_pool_alloc<cuda_t> src0_alloc(ctx.pool());
    sn_cuda_pool_alloc<cuda_t> src1_alloc(ctx.pool());

    bool is_src0_cont_2 = sn_is_contiguous_2(src0);
    bool is_src1_cont_2 = sn_is_contiguous_2(src1);

    if (src0->type == compute_type) {
        src0_ptr = (const cuda_t *) src0->data;
    } else {
        src0_alloc.alloc(sn_nelements(src0));

        if (sn_is_contiguously_allocated(src0)) {
            const auto convert_func = traits::convert(src0->type);
            SN_ASSERT(convert_func != nullptr);
            convert_func(src0->data, src0_alloc.get(), sn_nelements(src0), main_stream);
            const size_t src0_bs = sn_blck_size(src0->type);
            s01 *= src0_bs;
            s02 *= src0_bs;
            s03 *= src0_bs;
        } else {
            const auto convert_func = traits::convert_nc(src0->type);
            SN_ASSERT(convert_func != nullptr);
            convert_func(src0->data, src0_alloc.get(), ne00, ne01, ne02, ne03, s01, s02, s03, main_stream);
            s01 = ne00;
            s02 = ne01*s01;
            s03 = ne02*s02;
            is_src0_cont_2 = true;
        }
        src0_ptr = src0_alloc.get();
    }

    if (src1->type == compute_type) {
        src1_ptr = (const cuda_t *) src1->data;
    } else {
        src1_alloc.alloc(sn_nelements(src1));

        if (sn_is_contiguously_allocated(src1)) {
            const auto convert_func = traits::convert(src1->type);
            SN_ASSERT(convert_func != nullptr);
            convert_func(src1->data, src1_alloc.get(), sn_nelements(src1), main_stream);
            const size_t src1_bs = sn_blck_size(src1->type);
            s11 *= src1_bs;
            s12 *= src1_bs;
            s13 *= src1_bs;
        } else {
            const auto convert_func = traits::convert_nc(src1->type);
            SN_ASSERT(convert_func != nullptr);
            convert_func(src1->data, src1_alloc.get(), ne10, ne11, ne12, ne13, s11, s12, s13, main_stream);
            s11 = ne10;
            s12 = ne11*s11;
            s13 = ne12*s12;
            is_src1_cont_2 = true;
        }
        src1_ptr = src1_alloc.get();
    }

    sn_cuda_pool_alloc<cuda_t> dst_temp(ctx.pool());
    char * dst_ptr;
    size_t nbd2 = dst->nb[2];
    size_t nbd3 = dst->nb[3];

    cublasComputeType_t cu_compute_type = traits::compute_type;
    cudaDataType_t cu_data_type = traits::data_type;
    cudaDataType_t cu_data_type_a = traits::data_type;
    cudaDataType_t cu_data_type_b = traits::data_type;
    const void * alpha = traits::get_alpha();
    const void * beta = traits::get_beta();

    const int cc = sn_cuda_info().devices[ctx.device].cc;
    bool prefer_f32_output = false;
    if (compute_type == SN_TYPE_F16) {
        prefer_f32_output = cc == SN_CUDA_CC_VOLTA || SN_CUDA_CC_IS_RDNA4(cc) || SN_CUDA_CC_IS_CDNA(cc);
    } else if (compute_type == SN_TYPE_BF16) {
        prefer_f32_output = !SN_CUDA_CC_IS_RDNA3(cc) && !SN_CUDA_CC_IS_RDNA4_M(cc) && !SN_CUDA_CC_IS_CDNA(cc);
    }

    if (prefer_f32_output) {
        dst_ptr = (char *) dst_ddf;
        cu_compute_type = batched_mul_mat_traits<SN_TYPE_F32>::compute_type;
        cu_data_type = batched_mul_mat_traits<SN_TYPE_F32>::data_type;
        alpha = batched_mul_mat_traits<SN_TYPE_F32>::get_alpha();
        beta = batched_mul_mat_traits<SN_TYPE_F32>::get_beta();
    } else {
        if constexpr (compute_type == SN_TYPE_F32) {
            dst_ptr = (char *) dst_ddf;  // Direct F32 output
        } else {
            dst_ptr = (char *) dst_temp.alloc(ne_dst);
            nbd2 /= sizeof(float) / sizeof(cuda_t);
            nbd3 /= sizeof(float) / sizeof(cuda_t);
        }
    }

    SN_ASSERT(ne12 % ne02 == 0);
    SN_ASSERT(ne13 % ne03 == 0);

    // broadcast factors
    const int64_t r2 = ne12/ne02;
    const int64_t r3 = ne13/ne03;

    // Theoretically cublasGemmStridedBatchedEx would always work, even for a single matrix.
    // However, for some old NVIDIA and AMD GPUs the strided/Ex GEMM is much slower,
    //     probably because the internal kernel selection logic is suboptimal.
    if (compute_type == SN_TYPE_F32 && ne12 == 1 && ne13 == 1) {
        CUBLAS_CHECK(
            cublasSgemm(cublas_h, CUBLAS_OP_T, CUBLAS_OP_N,
                    ne01, ne11, ne10,
                    (const float *) alpha, (const float *) src0_ptr, s01,
                                           (const float *) src1_ptr, s11,
                    (const float *) beta,  (float       *)  dst_ptr, ldc));
    } else if (ne12 == 1 && ne13 == 1) {
        CUBLAS_CHECK(
            cublasGemmEx(cublas_h, CUBLAS_OP_T, CUBLAS_OP_N,
                    ne01, ne11, ne10,
                    alpha, src0_ptr, cu_data_type_a, s01,
                           src1_ptr, cu_data_type_b, s11,
                    beta,   dst_ptr, cu_data_type,   ldc,
                    cu_compute_type,
                    CUBLAS_GEMM_DEFAULT_TENSOR_OP));
    } else if (r2 == 1 && r3 == 1 && is_src0_cont_2 && is_src1_cont_2) {
        // with a [0, 2, 1, 3] perm. and ne02==1 the matrix strides need to be determined from dim 3:
        const int64_t sma = ne02 == 1 ? s03 : s02;
        const int64_t smb = ne12 == 1 ? s13 : s12;

        // there is no broadcast and src0, src1 are contiguous across dims 2, 3
        // use cublasGemmStridedBatchedEx
        CUBLAS_CHECK(
        cublasGemmStridedBatchedEx(cublas_h, CUBLAS_OP_T, CUBLAS_OP_N,
                ne01, ne11, ne10,
                alpha, src0_ptr, cu_data_type_a, s01, sma,     // strideA
                       src1_ptr, cu_data_type_b, s11, smb,     // strideB
                beta,   dst_ptr, cu_data_type,   ldc, ne1*ldc, // strideC
                ne12*ne13,
                cu_compute_type,
                CUBLAS_GEMM_DEFAULT_TENSOR_OP));
    } else {
        // use cublasGemmBatchedEx
        const int64_t ne23 = ne12*ne13;

        sn_cuda_pool_alloc<const void *> ptrs_src(ctx.pool(), 2*ne23);
        sn_cuda_pool_alloc<      void *> ptrs_dst(ctx.pool(), 1*ne23);

        const size_t src_type_size = sizeof(cuda_t);

        const int threads_x = 16;
        const int threads_y = 16;
        const dim3 block_dims(threads_x, threads_y);

        const dim3 grid_dims(
            (ne13 + threads_x - 1) / threads_x,
            (ne12 + threads_y - 1) / threads_y
        );
        k_compute_batched_ptrs<<<grid_dims, block_dims, 0, main_stream>>>(
                src0_ptr, src1_ptr, dst_ptr,
                ptrs_src.get(), ptrs_dst.get(),
                ne12, ne13,
                ne23,
                s02*src_type_size, s03*src_type_size,
                s12*src_type_size, s13*src_type_size,
                nbd2, nbd3,
                r2, r3);

        CUDA_CHECK(cudaGetLastError());

        CUBLAS_CHECK(
        cublasGemmBatchedEx(cublas_h, CUBLAS_OP_T, CUBLAS_OP_N,
                ne01, ne11, ne10,
                alpha, (const void **) (ptrs_src.get() + 0*ne23), cu_data_type_a, s01,
                       (const void **) (ptrs_src.get() + 1*ne23), cu_data_type_b, s11,
                beta,  (      void **) (ptrs_dst.get() + 0*ne23), cu_data_type,   ldc,
                ne23,
                cu_compute_type,
                CUBLAS_GEMM_DEFAULT_TENSOR_OP));
    }

    // Convert output back to F32 if needed
    if (cu_data_type != CUDA_R_32F) {
        const to_fp32_cuda_t to_fp32_cuda = sn_get_to_fp32_cuda(traits::sn_type_val);
        to_fp32_cuda(dst_temp.get(), dst_ddf, ne_dst, main_stream);
    }
}

static void sn_cuda_mul_mat_cublas(sn_backend_cuda_context & ctx, const sn_tensor * src0, const sn_tensor * src1, sn_tensor * dst) {
    const int cc = sn_cuda_info().devices[ctx.device].cc;
    const sn_prec prec = sn_prec_get_acc(dst);
    sn_type compute_type = src0->type;
    if (sn_is_quantized(compute_type) || compute_type == SN_TYPE_F8_E4M3) {
        compute_type = fast_fp16_hardware_available(cc) ? SN_TYPE_F16 : SN_TYPE_F32;
        if (sn_cuda_info().devices[ctx.device].prefer_fp32_acc) {
            compute_type = SN_TYPE_BF16;
        }
    } else if (compute_type == SN_TYPE_F16 && !fast_fp16_hardware_available(cc)) {
        compute_type = SN_TYPE_F32;
    } else if (compute_type == SN_TYPE_BF16 && !fast_bf16_hardware_available(cc)) {
        if (SN_CUDA_CC_IS_AMD(cc) && src1->ne[1] > 32) {
            compute_type = SN_TYPE_F32;
        }
        if (SN_CUDA_CC_IS_NVIDIA(cc) && src1->ne[1] > (cc >= SN_CUDA_CC_VOLTA ? 8 : 128)) {
            compute_type = SN_TYPE_F32;
        }
    }
    // F16 is the only compute type that can not satisfy a request for BF16
    if (prec == SN_PREC_BF16 && compute_type == SN_TYPE_F16) {
        compute_type = fast_bf16_hardware_available(cc) ? SN_TYPE_BF16 : SN_TYPE_F32;
    } else if (prec == SN_PREC_F32) {
        compute_type = SN_TYPE_F32;
    }

    const char * env_c = getenv("SN_CUDA_CUBLAS_COMPUTE_TYPE");
    if (env_c != nullptr) {
        std::string env_cpp = env_c;
        for (char & c : env_cpp) {
            c = std::tolower(c);
        }
        if (env_cpp == "f32" || env_cpp == "fp32") {
            compute_type = SN_TYPE_F32;
        } else if (env_cpp == "f16" || env_cpp == "fp16") {
            compute_type = SN_TYPE_F16;
        } else if (env_cpp == "bf16") {
            compute_type = SN_TYPE_BF16;
        } else if (env_cpp != "auto") {
            SN_LOG_WARN("%s: unknown value for SN_CUDA_CUBLAS_COMPUTE_TYPE: %s", __func__, env_cpp.c_str());
        }
    }

    constexpr size_t max_src0_convert_size = 512ull * 1024 * 1024;
    const size_t src0_f32_size = sn_nelements(src0) * sizeof(float);

    if (compute_type == SN_TYPE_F32 &&
            (src0->type == SN_TYPE_F16 || src0->type == SN_TYPE_BF16) &&
            src0_f32_size > max_src0_convert_size) {
        const size_t f32_row_size = src0_f32_size / src0->ne[1];
        const int64_t rows_per_chunk = std::max<int64_t>(1, (int64_t) (max_src0_convert_size / f32_row_size));

        if (rows_per_chunk < src0->ne[1]) {
            sn_tensor src0_chunk = *src0;
            sn_tensor dst_chunk = *dst;

            for (int64_t i01 = 0; i01 < src0->ne[1]; i01 += rows_per_chunk) {
                src0_chunk.ne[1] = std::min(rows_per_chunk, src0->ne[1] - i01);
                src0_chunk.data = (char *) src0->data + i01*src0->nb[1];

                dst_chunk.ne[0] = src0_chunk.ne[1];
                dst_chunk.data = (char *) dst->data + i01*dst->nb[0];

                sn_cuda_mul_mat_cublas_impl<SN_TYPE_F32>(ctx, &src0_chunk, src1, &dst_chunk);
            }
            return;
        }
    }

    switch (compute_type) {
        case SN_TYPE_F32:
            sn_cuda_mul_mat_cublas_impl<SN_TYPE_F32>(ctx, src0, src1, dst);
            break;
        case SN_TYPE_BF16:
            sn_cuda_mul_mat_cublas_impl<SN_TYPE_BF16>(ctx, src0, src1, dst);
            break;
        case SN_TYPE_F16:
            sn_cuda_mul_mat_cublas_impl<SN_TYPE_F16>(ctx, src0, src1, dst);
            break;
        default:
            SN_ABORT("fatal error");
    }
}

static bool sn_cuda_should_fuse_mul_mat(const sn_tensor * ffn_up,
                                          const sn_tensor * ffn_gate,
                                          const sn_tensor * glu,
                                          const sn_tensor * ffn_up_bias = nullptr,
                                          const sn_tensor * ffn_gate_bias = nullptr,
                                          const sn_tensor * ffn_up_scale = nullptr,
                                          const sn_tensor * ffn_gate_scale = nullptr) {
    const bool has_bias = ffn_up_bias != nullptr || ffn_gate_bias != nullptr;
    const bool has_scale = ffn_up_scale != nullptr || ffn_gate_scale != nullptr;

    if (has_bias && (!ffn_up_bias || !ffn_gate_bias)) {
        return false;
    }
    if (has_scale && (!ffn_up_scale || !ffn_gate_scale)) {
        return false;
    }

    const bool is_mul_mat     = ffn_up->op == SN_OP_MUL_MAT     && ffn_gate->op == SN_OP_MUL_MAT     && glu->op == SN_OP_GLU;
    const bool is_mul_mat_id  = ffn_up->op == SN_OP_MUL_MAT_ID  && ffn_gate->op == SN_OP_MUL_MAT_ID  && glu->op == SN_OP_GLU;

    SN_ASSERT(ffn_up && ffn_gate && glu);

    if (!is_mul_mat && !is_mul_mat_id) {
        return false;
    }

    const sn_op expected_bias_op = is_mul_mat ? SN_OP_ADD : SN_OP_ADD_ID;
    const sn_tensor * ffn_up_bias_src   = has_scale ? ffn_up_scale   : ffn_up;
    const sn_tensor * ffn_gate_bias_src = has_scale ? ffn_gate_scale : ffn_gate;
    const sn_tensor * ffn_up_out        = has_bias ? ffn_up_bias     : ffn_up_bias_src;
    const sn_tensor * ffn_gate_out      = has_bias ? ffn_gate_bias   : ffn_gate_bias_src;

    if (glu->src[0] != ffn_gate_out || glu->src[1] != ffn_up_out) {
        return false;
    }

    if (has_scale) {
        if (ffn_up_scale->op != SN_OP_MUL || ffn_gate_scale->op != SN_OP_MUL) {
            return false;
        }
        const bool up_has_mm   = ffn_up_scale->src[0] == ffn_up || ffn_up_scale->src[1] == ffn_up;
        const bool gate_has_mm = ffn_gate_scale->src[0] == ffn_gate || ffn_gate_scale->src[1] == ffn_gate;
        if (!up_has_mm || !gate_has_mm) {
            return false;
        }
    }

    if (has_bias) {
        if (ffn_up_bias->op != expected_bias_op || ffn_gate_bias->op != expected_bias_op) {
            return false;
        }

        if (expected_bias_op == SN_OP_ADD) {
            const bool up_has_mul   = ffn_up_bias->src[0] == ffn_up_bias_src || ffn_up_bias->src[1] == ffn_up_bias_src;
            const bool gate_has_mul = ffn_gate_bias->src[0] == ffn_gate_bias_src || ffn_gate_bias->src[1] == ffn_gate_bias_src;
            if (!up_has_mul || !gate_has_mul) {
                return false;
            }
        } else { // SN_OP_ADD_ID
            if (ffn_up_bias->src[0] != ffn_up_bias_src || ffn_gate_bias->src[0] != ffn_gate_bias_src) {
                return false;
            }
            if (ffn_up_bias->src[2] != ffn_up->src[2] || ffn_gate_bias->src[2] != ffn_gate->src[2]) {
                return false;
            }
        }
    }

    if (ffn_up->src[0]->type != ffn_gate->src[0]->type || !sn_are_same_shape(ffn_up->src[0], ffn_gate->src[0]) ||
        !sn_are_same_stride(ffn_up->src[0], ffn_gate->src[0])) {
        return false;
    }

    if (ffn_up->src[1] != ffn_gate->src[1]) {
        return false;
    }

    if (is_mul_mat_id && ffn_up->src[2] != ffn_gate->src[2]) {
        return false;
    }

    static constexpr std::array<sn_glu_op, 4> valid_glu_ops = { SN_GLU_OP_SWIGLU, SN_GLU_OP_GEGLU, SN_GLU_OP_SWIGLU_OAI, SN_GLU_OP_SWIGLU_CLAMP };

    if (std::find(valid_glu_ops.begin(), valid_glu_ops.end(), sn_get_glu_op(glu)) == valid_glu_ops.end()) {
        return false;
    }

    if (const bool swapped = sn_get_op_params_i32(glu, 1); swapped) {
        return false;
    }

    return true;
}

static bool sn_cuda_should_fuse_mul_mat_vec_f(const sn_tensor * tensor, const sn_tensor * gate = nullptr) {
    sn_tensor *       src0 = tensor->src[0];
    sn_tensor *       src1 = tensor->src[1];
    const sn_tensor * dst  = tensor;

    const bool is_mul_mat_id = tensor->op == SN_OP_MUL_MAT_ID;

    bool use_mul_mat_vec_f =
        (src0->type == SN_TYPE_F32 || src0->type == SN_TYPE_F16 || src0->type == SN_TYPE_BF16 ||
         src0->type == SN_TYPE_F8_E4M3) &&
        src1->type == SN_TYPE_F32 && dst->type == SN_TYPE_F32;

    const int cc        = sn_cuda_info().devices[sn_cuda_get_device()].cc;
    const int warp_size = sn_cuda_info().devices[sn_cuda_get_device()].warp_size;
    use_mul_mat_vec_f = use_mul_mat_vec_f && sn_cuda_should_use_mmvf(src0, cc, warp_size, is_mul_mat_id ? src1->ne[2] : src1->ne[1]);

    if (gate && !sn_cuda_should_use_mmvf(gate->src[0], cc, warp_size, is_mul_mat_id ? src1->ne[2] : src1->ne[1])) {
        return false;
    }

    //we only support fusion for ncols_dst = 1
    if (tensor->op == SN_OP_MUL_MAT && dst->ne[1] != 1) {
        return false;
    }

    if (tensor->op == SN_OP_MUL_MAT_ID && dst->ne[2] != 1) {
        return false;
    }


    return use_mul_mat_vec_f;
}

static bool sn_cuda_should_fuse_mul_mat_vec_q(const sn_tensor * tensor) {
    sn_tensor *       src0 = tensor->src[0];
    sn_tensor *       src1 = tensor->src[1];
    const sn_tensor * dst  = tensor;

    const bool bad_padding_clear = sn_backend_buffer_get_usage(src0->buffer) == SN_BACKEND_BUFFER_USAGE_COMPUTE &&
                                   sn_nbytes(src0) != sn_backend_buffer_get_alloc_size(src0->buffer, src0) &&
                                   src0->view_src;

    const int cc = sn_cuda_info().devices[sn_cuda_get_device()].cc;
    bool use_mul_mat_vec_q = sn_cuda_should_use_mmvq(src0->type, cc, src1->ne[1]) && !bad_padding_clear &&
                             src1->type == SN_TYPE_F32 && dst->type == SN_TYPE_F32;

    // fusion is not universally faster on Pascal
    if (cc < SN_CUDA_CC_VOLTA) {
        return false;
    }
    //we only support fusion for ncols_dst = 1
    if (tensor->op == SN_OP_MUL_MAT && dst->ne[1] != 1) {
        return false;
    }

    if (tensor->op == SN_OP_MUL_MAT_ID && dst->ne[2] > get_mmvq_mmid_max_batch(src0->type, cc)) {
        return false;
    }

    // do not fuse the matmuls that few-row MMQ takes in sn_cuda_mul_mat_id
    if (tensor->op == SN_OP_MUL_MAT_ID && sn_cuda_should_use_mmq_few(src0, src1, tensor->src[2], cc)) {
        return false;
    }

    return use_mul_mat_vec_q;
}

static bool sn_cuda_match_shared_expert(const sn_cgraph * graph, int routed_idx, int shared_idx) {
    if (routed_idx + 2 >= graph->n_nodes || shared_idx + 2 >= graph->n_nodes || shared_idx < routed_idx + 3) {
        return false;
    }
    const int nodes[] = { routed_idx, routed_idx + 1, routed_idx + 2, shared_idx, shared_idx + 1, shared_idx + 2 };
    const sn_op ops[] = { SN_OP_MUL_MAT_ID, SN_OP_MUL_MAT_ID, SN_OP_GLU,
                           SN_OP_MUL_MAT, SN_OP_MUL_MAT, SN_OP_GLU };
    const int outputs[] = { routed_idx + 2, shared_idx + 2 };
    if (!sn_can_fuse_subgraph_ext(graph, nodes, 6, ops, outputs, 2)) {
        return false;
    }

    const sn_tensor * routed = graph->nodes[routed_idx + 2];
    const sn_tensor * shared = graph->nodes[shared_idx + 2];
    const sn_tensor * gate = routed->src[0];
    const sn_tensor * up = routed->src[1];
    const sn_tensor * shared_gate = shared->src[0];
    const sn_tensor * shared_up = shared->src[1];
    const auto is_pair = [&](const sn_tensor * a, const sn_tensor * b, int idx) {
        return (a == graph->nodes[idx] && b == graph->nodes[idx + 1]) ||
               (b == graph->nodes[idx] && a == graph->nodes[idx + 1]);
    };
    // only batch-size independent checks here: graph_optimize must produce the same graph topology for every ubatch
    // size, otherwise sn-alloc has to re-reserve (and the scheduler to synchronize) at runtime.
    // the MMVQ batch size check is done in sn_cuda_try_fuse
    if (!is_pair(gate, up, routed_idx) || !is_pair(shared_gate, shared_up, shared_idx) ||
            !sn_cuda_should_fuse_mul_mat(up, gate, routed) ||
            !sn_cuda_should_fuse_mul_mat(shared_up, shared_gate, shared) ||
            !up->src[0]->buffer ||
            !sn_is_quantized(up->src[0]->type)) {
        return false;
    }
    const sn_tensor * input = up->src[1];
    const sn_tensor * weight = up->src[0];
    const sn_tensor * shared_weight = shared_up->src[0];
    if (input->op != SN_OP_RESHAPE || input->src[0] != shared_up->src[1] ||
            input->ne[1] != 1 || input->ne[3] != 1 || !sn_is_contiguous(input) ||
            !sn_is_contiguous(shared_up->src[1]) || !sn_is_matrix(shared_up->src[1]) ||
            weight->type != shared_weight->type || weight->ne[0] != shared_weight->ne[0] ||
            weight->ne[1] != shared_weight->ne[1] || weight->nb[1] != shared_weight->nb[1] || weight->ne[3] != 1 ||
            !sn_is_matrix(shared_weight) || !sn_is_contiguous(shared_weight) ||
            !sn_is_contiguous(shared_gate->src[0]) || !sn_is_contiguous(routed) || !sn_is_contiguous(shared)) {
        return false;
    }
    if (shared_weight->op != SN_OP_NONE || shared_gate->src[0]->op != SN_OP_NONE ||
            sn_get_glu_op(routed) != sn_get_glu_op(shared) ||
            sn_get_op_params_f32(routed, 3) != sn_get_op_params_f32(shared, 3)) {
        return false;
    }
    return true;
}

// The weight scale that scale_node (MUL) applies to the output of mm_node (MUL_MAT), or nullptr.
// Shared by sn_cuda_try_fuse and graph_optimize so that both accept the same patterns.
static const sn_tensor * sn_cuda_get_mul_mat_scale(const sn_tensor * scale_node, const sn_tensor * mm_node) {
    const bool scale_lhs_mm = scale_node->src[0] == mm_node;
    const bool scale_rhs_mm = scale_node->src[1] == mm_node;
    if (!scale_lhs_mm && !scale_rhs_mm) {
        return nullptr;
    }

    const sn_tensor * scale = scale_lhs_mm ? scale_node->src[1] : scale_node->src[0];
    if ((mm_node->src[0]->type != SN_TYPE_NVFP4 && mm_node->src[0]->type != SN_TYPE_F8_E4M3) || scale_node->type != SN_TYPE_F32 ||
            scale->type != SN_TYPE_F32 || !sn_is_contiguous(scale) || sn_nelements(scale) != 1 ||
            !sn_are_same_shape(scale_node, mm_node)) {
        return nullptr;
    }

    return scale;
}

// The same for MUL_MAT_ID with one scale per expert: RESHAPE, REPEAT and GET_ROWS (by the ids) of the scales, then the MUL.
static const sn_tensor * sn_cuda_get_mul_mat_id_scale(const sn_tensor * reshape, const sn_tensor * repeat, const sn_tensor * getrows,
        const sn_tensor * scale_node, const sn_tensor * mm_node) {
    if (repeat->src[0] != reshape || getrows->src[0] != repeat || getrows->src[1] != mm_node->src[2]) {
        return nullptr;
    }
    if (!((scale_node->src[0] == mm_node && scale_node->src[1] == getrows) ||
            (scale_node->src[0] == getrows && scale_node->src[1] == mm_node))) {
        return nullptr;
    }

    const sn_tensor * scale = reshape->src[0];
    if ((mm_node->src[0]->type != SN_TYPE_NVFP4 && mm_node->src[0]->type != SN_TYPE_F8_E4M3) || scale_node->type != SN_TYPE_F32 ||
            scale->type != SN_TYPE_F32 || !sn_is_contiguous(scale) || sn_nelements(scale) != mm_node->src[0]->ne[2] ||
            !sn_are_same_shape(scale_node, mm_node)) {
        return nullptr;
    }

    return scale;
}

// Buffer- and batch-size independent, so graph_optimize produces the same graph topology for every ubatch size (see #29986).
// up_scale/gate_scale: the MUL nodes that apply the NVFP4 weight scales (per tensor or per expert) between the MUL_MATs and the GLU.
static bool sn_cuda_mul_mat_q_fusion_matches(const sn_tensor * up, const sn_tensor * gate, const sn_tensor * glu, const int device,
        const sn_tensor * up_scale = nullptr, const sn_tensor * gate_scale = nullptr) {
    const sn_tensor * x_up = up->src[0];
    const sn_tensor * y    = up->src[1];

    if ((up->op != SN_OP_MUL_MAT && up->op != SN_OP_MUL_MAT_ID) || !sn_cuda_mmq_fusion_supported(x_up->type) || y->type != SN_TYPE_F32) {
        return false;
    }

    // The fused kernel is only compiled for weights whose rows fill whole tiles (no fallback).
    if (sn_cuda_mmq_needs_fallback(x_up->ne[1])) {
        return false;
    }

    if (!sn_cuda_should_fuse_mul_mat(up, gate, glu, nullptr, nullptr, up_scale, gate_scale)) {
        return false;
    }

    // The fused kernel runs both MUL_MATs at one src1 precision, see sn_cuda_mul_mat_q.
    if (sn_prec_get_src(up, 1) != sn_prec_get_src(gate, 1)) {
        return false;
    }

    // The fused write-back applies SWIGLU_OAI with the default alpha and limit of sn_cuda_op_swiglu_oai_single.
    if (sn_get_glu_op(glu) == SN_GLU_OP_SWIGLU_OAI && (sn_get_op_params_f32(glu, 2) != 1.702f || sn_get_op_params_f32(glu, 3) != 7.0f)) {
        return false;
    }

    // NVIDIA only: the fused write-back relies on the MMA accumulator layout.
    return turing_mma_available(sn_cuda_info().devices[device].cc);
}

static bool sn_cuda_should_fuse_mul_mat_q(const sn_tensor * up, const sn_tensor * gate, const sn_tensor * glu,
        const sn_tensor * up_scale = nullptr, const sn_tensor * gate_scale = nullptr) {
    // A hinted matmul can be fused, but its unfused path may be faster (e.g. FWHT for SN_HINT_SRC0_IS_HADAMARD).
    if (sn_get_op_params_i32(up, 1) != SN_HINT_NONE || sn_get_op_params_i32(gate, 1) != SN_HINT_NONE) {
        return false;
    }

    // The padding of a compute-buffer weight that is a view cannot be cleared, see sn_cuda_mul_mat.
    const auto bad_padding_clear = [](const sn_tensor * x) {
        return sn_backend_buffer_get_usage(x->buffer) == SN_BACKEND_BUFFER_USAGE_COMPUTE &&
            sn_nbytes(x) != sn_backend_buffer_get_alloc_size(x->buffer, x) && x->view_src;
    };
    const int device = sn_cuda_get_device();
    if (!sn_cuda_mul_mat_q_fusion_matches(up, gate, glu, device, up_scale, gate_scale) || bad_padding_clear(up->src[0]) || bad_padding_clear(gate->src[0])) {
        return false;
    }

    // The batch size checks are done here, not in sn_cuda_mul_mat_q_fusion_matches.
    const sn_tensor * x_up = up->src[0];
    const sn_tensor * y    = up->src[1];
    const int           cc   = sn_cuda_info().devices[device].cc;

    // For MUL_MAT_ID: the MMVQ/MMQ choice of sn_cuda_mul_mat_id, with the nominal tiles of all experts (the per-expert token counts are only known on the GPU).
    const bool    is_id     = up->op == SN_OP_MUL_MAT_ID;
    const int64_t ncols     = is_id ? y->ne[2]    : y->ne[1];
    const int64_t nchannels = is_id ? x_up->ne[2] : y->ne[2]*y->ne[3];
    const bool    use_mmvq  = is_id ? ncols <= get_mmvq_mmid_max_batch(x_up->type, cc) : sn_cuda_should_use_mmvq(x_up->type, cc, ncols);
    // do not fuse the matmuls that few-row MMQ takes in sn_cuda_mul_mat; for MUL_MAT_ID the fused MMQ keeps the expert gate and up
    if (!is_id && sn_cuda_should_use_mmq_few(x_up, y, nullptr, cc)) {
        return false;
    }
    if (use_mmvq || !sn_cuda_should_use_mmq(x_up->type, cc, ncols, /*n_experts =*/ is_id ? x_up->ne[2] : 0)) {
        return false;
    }

    // The fused kernel needs one block per tile (no stream-k split), so only fuse if the tiling is efficient.
    return sn_cuda_mmq_fusion_is_efficient(x_up->type, sn_prec_get_src(up, 1), x_up->ne[1], ncols, nchannels, device);
}

static void sn_cuda_mul_mat(sn_backend_cuda_context & ctx, const sn_tensor * src0, const sn_tensor * src1, sn_tensor * dst) {
    SN_TENSOR_BINARY_OP_LOCALS

    if (sn_cuda_op_mul_mat_use_fwht(dst) && sn_cuda_op_fwht(ctx, src1, dst)) {
        return;
    }

    // If src0 is a temporary compute buffer it may have some padding that needs to be cleared for mul_mat_vec_q or mul_mat_q.
    // But if src0 is also a view of another tensor then this cannot be done safely because it may overwrite valid tensor data.
    // Therefore, in such cases use cuBLAS.
    const bool bad_padding_clear = sn_backend_buffer_get_usage(src0->buffer) == SN_BACKEND_BUFFER_USAGE_COMPUTE
        && sn_nbytes(src0) != sn_backend_buffer_get_alloc_size(src0->buffer, src0) && src0->view_src;
    if (bad_padding_clear || src1->type != SN_TYPE_F32 || dst->type != SN_TYPE_F32) {
        sn_cuda_mul_mat_cublas(ctx, src0, src1, dst);
        return;
    }

    const int cc        = sn_cuda_info().devices[ctx.device].cc;
    const int warp_size = sn_cuda_info().devices[ctx.device].warp_size;

    if (sn_cuda_should_use_mmvf(src0, cc, warp_size, ne11)) {
        // The custom vector kernel can be used over batched cuBLAS GEMM.
        // But this is only faster for GPUs without tensor cores or with a thin src0 matrix (particularly KQV in attention)
        sn_cuda_mul_mat_vec_f(ctx, src0, src1, nullptr, dst);
        return;
    }
    // A transposed vector can still use MMVF (i.e. ne01 == 1)
    if (ne01 == 1 && ne11 > MMVF_MAX_BATCH_SIZE && ne2 == 1 && ne3 == 1
            && src0->type == SN_TYPE_F32
            && sn_is_contiguous(src0) && sn_is_contiguous(src1) && sn_is_contiguous(dst)
            && sn_cuda_should_use_mmvf(src1, cc, warp_size, /*ne11 =*/ 1)) {
        sn_tensor dst_vec = *dst;
        dst_vec.ne[0] = ne11;
        dst_vec.ne[1] = 1;
        dst_vec.nb[1] = dst_vec.nb[0]*ne11;
        dst_vec.nb[2] = dst_vec.nb[1];
        dst_vec.nb[3] = dst_vec.nb[1];
        sn_cuda_mul_mat_vec_f(ctx, src1, src0, nullptr, &dst_vec);
        return;
    }
    if (sn_cuda_should_use_mmf(src0->type, cc, warp_size, src0->ne, src0->nb, ne11, /*mul_mat_id =*/ false)) {
        sn_cuda_mul_mat_f(ctx, src0, src1, nullptr, dst);
        return;
    }
    // from a per-type number of src1 columns up to 24, few-row MMQ is faster than MMVQ and MMQ
    const bool use_mmq_few = sn_cuda_should_use_mmq_few(src0, src1, nullptr, cc);
    if (!use_mmq_few && sn_cuda_should_use_mmvq(src0->type, cc, ne11)) {
        sn_cuda_mul_mat_vec_q(ctx, src0, src1, nullptr, dst);
        return;
    }
    if (use_mmq_few) {
        sn_cuda_mul_mat_q_few(ctx, src0, src1, nullptr, dst);
        return;
    }
    if (sn_cuda_should_use_mmq(src0->type, cc, ne11, /*n_experts =*/ 0)) {
        sn_cuda_mul_mat_q(ctx, src0, src1, nullptr, dst);
        return;
    }
    if (src0->type == SN_TYPE_F8_E4M3 && sn_cuda_mul_mat_fp8(ctx, src0, src1, dst)) {
        return;
    }
    sn_cuda_mul_mat_cublas(ctx, src0, src1, dst);
}

// returns true when sn_cuda_mul_mat_id takes the fallback path that requires stream synchronization
// [TAG_MUL_MAT_ID_CUDA_GRAPHS]
static bool sn_cuda_mul_mat_id_needs_sync(const sn_tensor * dst, const int cc) {
    const sn_tensor * src0 = dst->src[0];
    const sn_tensor * src1 = dst->src[1];
    const int warp_size = sn_cuda_info().devices[sn_cuda_get_device()].warp_size;

    if (src1->type != SN_TYPE_F32 || dst->type != SN_TYPE_F32) {
        return true;
    }

    if (dst->ne[2] <= MMVQ_MAX_BATCH_SIZE) {
        if (sn_is_quantized(src0->type)) {
            if (dst->ne[2] <= get_mmvq_mmid_max_batch(src0->type, cc)) {
                return false;
            }
        } else if (src0->type == SN_TYPE_F8_E4M3 &&
                sn_cuda_should_use_mmvf(src0, cc, warp_size, dst->ne[2])) {
            return false;
        } else if (src0->type != SN_TYPE_F8_E4M3 && SN_CUDA_CC_IS_AMD(cc) && src0->ne[0] % 2 == 0) {
            return false;
        }
    }

    if (sn_cuda_should_use_mmq_few(src0, src1, dst->src[2], cc)) {
        return false;
    }

    if (sn_cuda_should_use_mmq(src0->type, cc, src1->ne[2], /*n_experts=*/src0->ne[2])) {
        return false;
    }

    if (sn_cuda_should_use_mmf(src0->type, cc, warp_size, src0->ne, src0->nb, src1->ne[2], /*mul_mat_id=*/true)) {
        return false;
    }

    return true;
}

static void sn_cuda_mul_mat_id(sn_backend_cuda_context & ctx, sn_tensor * dst) {
    const sn_tensor * src0 = dst->src[0];
    const sn_tensor * src1 = dst->src[1];
    const sn_tensor * ids  = dst->src[2];

    SN_ASSERT(src1->type == SN_TYPE_F32);
    SN_ASSERT(dst->type  == SN_TYPE_F32);

    SN_TENSOR_BINARY_OP_LOCALS

    const int cc        = sn_cuda_info().devices[sn_cuda_get_device()].cc;
    const int warp_size = sn_cuda_info().devices[sn_cuda_get_device()].warp_size;

    // [TAG_MUL_MAT_ID_CUDA_GRAPHS]
    if (src1->type == SN_TYPE_F32 && dst->type == SN_TYPE_F32) {
        // up to 24 tokens few-row MMQ is faster than MMQ, on DGX Spark also faster than MMVQ
        const bool use_mmq_few = sn_cuda_should_use_mmq_few(src0, src1, ids, cc);

        static_assert(MMVQ_MAX_BATCH_SIZE == MMVF_MAX_BATCH_SIZE);
        if (!use_mmq_few && ne2 <= MMVQ_MAX_BATCH_SIZE) {
            if (sn_is_quantized(src0->type)) {
                const int mmvq_mmid_max = get_mmvq_mmid_max_batch(src0->type, cc);
                if (ne2 <= mmvq_mmid_max) {
                    sn_cuda_mul_mat_vec_q(ctx, src0, src1, ids, dst);
                    return;
                }
            } else if (src0->type == SN_TYPE_F8_E4M3 &&
                    sn_cuda_should_use_mmvf(src0, cc, warp_size, ne2)) {
                sn_cuda_mul_mat_vec_f(ctx, src0, src1, ids, dst);
                return;
            } else {
                // MMVF reads src0 in pairs of values, so it needs an even number of columns
                if (src0->type != SN_TYPE_F8_E4M3 && SN_CUDA_CC_IS_AMD(cc) && ne00 % 2 == 0) {
                    sn_cuda_mul_mat_vec_f(ctx, src0, src1, ids, dst);
                    return;
                }
            }
        }

        if (use_mmq_few) {
            sn_cuda_mul_mat_q_few(ctx, src0, src1, ids, dst);
            return;
        }

        if (sn_cuda_should_use_mmq(src0->type, cc, ne12, /*n_experts=*/ne02)) {
            sn_cuda_mul_mat_q(ctx, src0, src1, ids, dst);
            return;
        }

        if (sn_cuda_should_use_mmf(src0->type, cc, warp_size, src0->ne, src0->nb, src1->ne[2], /*mul_mat_id=*/true)) {
            sn_cuda_mul_mat_f(ctx, src0, src1, ids, dst);
            return;
        }
    }

    // note: this path should not be reached when recording CUDA graphs, because it requires stream synchronization
    SN_ASSERT(sn_cuda_mul_mat_id_needs_sync(dst, cc));
    cudaStream_t stream = ctx.stream();

    SN_ASSERT(nb12 % nb11 == 0);
    SN_ASSERT(nb2  % nb1  == 0);

    const sn_type type_src1_sorted = (src0->type == SN_TYPE_F16 && !fast_fp16_hardware_available(cc))
        || sn_is_quantized(src0->type) || src0->type == SN_TYPE_F8_E4M3 ? SN_TYPE_F32 : src0->type;
    const sn_type type_dst_sorted  = SN_TYPE_F32;
    const size_t ts_src1_sorted = sn_type_size(type_src1_sorted);
    const size_t ts_dst_sorted  = sn_type_size(type_dst_sorted);

    const int64_t n_expert_used = ids->ne[0];
    const int64_t ne_get_rows = ne12 * n_expert_used;

    std::vector<int32_t> ids_to_sorted_host;
    ids_to_sorted_host.reserve(2*ne_get_rows);
    std::vector<int32_t> ids_from_sorted_host(ne_get_rows);

    sn_cuda_pool_alloc<int32_t> ids_buf_dev(ctx.pool(), 2*ne_get_rows);

    std::vector<int32_t> tokens_per_expert(ne02);

    sn_cuda_pool_alloc<char> src1_sorted(ctx.pool(), ne12*n_expert_used*ne10*ts_src1_sorted);
    sn_cuda_pool_alloc<char>  dst_sorted(ctx.pool(), ne2 *n_expert_used* ne0*ts_dst_sorted);

    std::vector<char> ids_host(sn_nbytes(ids));
    CUDA_CHECK(cudaMemcpyAsync(ids_host.data(), ids->data, sn_nbytes(ids), cudaMemcpyDeviceToHost, stream));
    CUDA_CHECK(cudaStreamSynchronize(stream));

    for (int64_t i02 = 0; i02 < ne02; ++i02) { // expert matrices
        for (int64_t i12 = 0; i12 < ne12; ++i12) { // tokens
            for (int64_t iex = 0; iex < n_expert_used; ++iex) {
                const int32_t expert_to_use = *(const int32_t *)(ids_host.data() + i12*ids->nb[1] + iex*ids->nb[0]);
                assert(expert_to_use >= 0 && expert_to_use < ne02);
                if (expert_to_use == i02) {
                    ids_from_sorted_host[i12*n_expert_used + iex] = ids_to_sorted_host.size();
                    ids_to_sorted_host.push_back(i12*ne11 + iex % ne11);
                    tokens_per_expert[i02]++;
                    // TODO: removing the break here was done to make duplicate IDs work but this caused a ~10% performance regression, better solution needed.
                    // break;
                }
            }
        }
    }
    SN_ASSERT(ids_to_sorted_host.size() == size_t(ne_get_rows));

    ids_to_sorted_host.insert(ids_to_sorted_host.end(), ids_from_sorted_host.begin(), ids_from_sorted_host.end());

    CUDA_CHECK(cudaMemcpyAsync(ids_buf_dev.ptr, ids_to_sorted_host.data(), 2*ne_get_rows*sizeof(int32_t), cudaMemcpyHostToDevice, stream));
    CUDA_CHECK(cudaStreamSynchronize(stream));

    const int32_t * ids_to_sorted   = ids_buf_dev.ptr + 0*ne_get_rows;
    const int32_t * ids_from_sorted = ids_buf_dev.ptr + 1*ne_get_rows;

    get_rows_cuda(src1->data, src1->type, ids_to_sorted, src1_sorted.ptr, type_src1_sorted,
        ne10, nb11, nb12, nb13,
        ne_get_rows, 1, 1, sizeof(int32_t), ne_get_rows*sizeof(int32_t), ne_get_rows*sizeof(int32_t),
        ne10*ts_src1_sorted, ne_get_rows*ne10*ts_src1_sorted, ne_get_rows*ne10*ts_src1_sorted, stream);
    CUDA_CHECK(cudaGetLastError());

    char * src1_data_cur = (char *) src1_sorted.ptr;
    char *  dst_data_cur = (char *)  dst_sorted.ptr;
    for (int64_t i02 = 0; i02 < ne02; ++i02) {
        if (tokens_per_expert[i02] == 0) {
            continue;
        }

        sn_tensor src0_slice = *src0;
        src0_slice.ne[2]    = 1;
        src0_slice.nb[3]    = src0_slice.nb[2];
        src0_slice.op       = SN_OP_VIEW;
        src0_slice.view_src = dst->src[0]; // non-const pointer to src0
        src0_slice.data     = (char *) src0->data + i02*nb02;

        sn_tensor src1_slice;
        memset(&src1_slice, 0, sizeof(src1_slice));
        src1_slice.buffer = src1->buffer;
        src1_slice.type   = type_src1_sorted;
        src1_slice.ne[0]  = ne10;
        src1_slice.ne[1]  = tokens_per_expert[i02];
        src1_slice.ne[2]  = 1;
        src1_slice.ne[3]  = 1;
        src1_slice.nb[0]  = ts_src1_sorted;
        src1_slice.nb[1]  = src1_slice.ne[0] * src1_slice.nb[0];
        src1_slice.nb[2]  = src1_slice.ne[1] * src1_slice.nb[1];
        src1_slice.nb[3]  = src1_slice.ne[2] * src1_slice.nb[2];
        src1_slice.data   = src1_data_cur;

        sn_tensor dst_slice;
        memset(&dst_slice, 0, sizeof(dst_slice));
        memcpy(dst_slice.op_params, dst->op_params, sizeof(dst_slice.op_params));
        dst_slice.op     = SN_OP_MUL_MAT; // sn_prec_get_acc/sn_prec_get_src check the op
        dst_slice.buffer = dst->buffer;
        dst_slice.type   = type_dst_sorted;
        dst_slice.ne[0]  = ne0;
        dst_slice.ne[1]  = tokens_per_expert[i02];
        dst_slice.ne[2]  = 1;
        dst_slice.ne[3]  = 1;
        dst_slice.nb[0]  = ts_dst_sorted;
        dst_slice.nb[1]  = dst_slice.ne[0] * dst_slice.nb[0];
        dst_slice.nb[2]  = dst_slice.ne[1] * dst_slice.nb[1];
        dst_slice.nb[3]  = dst_slice.ne[2] * dst_slice.nb[2];
        dst_slice.data   = dst_data_cur;

        sn_cuda_mul_mat(ctx, &src0_slice, &src1_slice, &dst_slice);
        CUDA_CHECK(cudaGetLastError());

        src1_data_cur += src1_slice.nb[2];
        dst_data_cur  +=  dst_slice.nb[2];
    }

    get_rows_cuda(dst_sorted.ptr, type_dst_sorted, ids_from_sorted, dst->data, dst->type,
        ne0, ne0*ts_dst_sorted, ne_get_rows*ne0*ts_dst_sorted, ne_get_rows*ne0*ts_dst_sorted,
        ne_get_rows, 1, 1, sizeof(int32_t), ne_get_rows*sizeof(int32_t), ne_get_rows*sizeof(int32_t),
        nb1, nb2, nb3, stream);
}

static bool sn_cuda_compute_forward(sn_backend_cuda_context & ctx, struct sn_tensor * dst) {
    switch (dst->op) {
        case SN_OP_ARGMAX:
            sn_cuda_argmax(ctx, dst);
            break;
        case SN_OP_COUNT_EQUAL:
            sn_cuda_count_equal(ctx, dst);
            break;
        case SN_OP_REPEAT:
            sn_cuda_op_repeat(ctx, dst);
            break;
        case SN_OP_REPEAT_BACK:
            sn_cuda_op_repeat_back(ctx, dst);
            break;
        case SN_OP_GET_ROWS:
            sn_cuda_op_get_rows(ctx, dst);
            break;
        case SN_OP_GET_ROWS_BACK:
            sn_cuda_op_get_rows_back(ctx, dst);
            break;
        case SN_OP_SET_ROWS:
            sn_cuda_op_set_rows(ctx, dst);
            break;
        case SN_OP_SET:
            sn_cuda_op_set(ctx, dst);
            break;
        case SN_OP_DUP:
            sn_cuda_dup(ctx, dst);
            break;
        case SN_OP_CPY:
            sn_cuda_cpy(ctx, dst->src[0], dst->src[1]);
            break;
        case SN_OP_CONT:
            sn_cuda_dup(ctx, dst);
            break;
        case SN_OP_ADD:
            sn_cuda_op_add(ctx, dst);
            break;
        case SN_OP_ADD_ID:
            sn_cuda_op_add_id(ctx, dst);
            break;
        case SN_OP_SUB:
            sn_cuda_op_sub(ctx, dst);
            break;
        case SN_OP_ACC:
            sn_cuda_op_acc(ctx, dst);
            break;
        case SN_OP_MUL:
            sn_cuda_op_mul(ctx, dst);
            break;
        case SN_OP_DIV:
            sn_cuda_op_div(ctx, dst);
            break;
        case SN_OP_UNARY:
            switch (sn_get_unary_op(dst)) {
                case SN_UNARY_OP_ABS:
                    sn_cuda_op_abs(ctx, dst);
                    break;
                case SN_UNARY_OP_SGN:
                    sn_cuda_op_sgn(ctx, dst);
                    break;
                case SN_UNARY_OP_NEG:
                    sn_cuda_op_neg(ctx, dst);
                    break;
                case SN_UNARY_OP_STEP:
                    sn_cuda_op_step(ctx, dst);
                    break;
                case SN_UNARY_OP_GELU:
                    sn_cuda_op_gelu(ctx, dst);
                    break;
                case SN_UNARY_OP_SILU:
                    sn_cuda_op_silu(ctx, dst);
                    break;
                case SN_UNARY_OP_GELU_ERF:
                    sn_cuda_op_gelu_erf(ctx, dst);
                    break;
                case SN_UNARY_OP_GELU_QUICK:
                    sn_cuda_op_gelu_quick(ctx, dst);
                    break;
                case SN_UNARY_OP_TANH:
                    sn_cuda_op_tanh(ctx, dst);
                    break;
                case SN_UNARY_OP_RELU:
                    sn_cuda_op_relu(ctx, dst);
                    break;
                case SN_UNARY_OP_SIGMOID:
                    sn_cuda_op_sigmoid(ctx, dst);
                    break;
                case SN_UNARY_OP_HARDSIGMOID:
                    sn_cuda_op_hardsigmoid(ctx, dst);
                    break;
                case SN_UNARY_OP_HARDSWISH:
                    sn_cuda_op_hardswish(ctx, dst);
                    break;
                case SN_UNARY_OP_EXP:
                    sn_cuda_op_exp(ctx, dst);
                    break;
                case SN_UNARY_OP_ELU:
                    sn_cuda_op_elu(ctx, dst);
                    break;
                case SN_UNARY_OP_XIELU:
                    sn_cuda_op_xielu(ctx, dst);
                    break;
                case SN_UNARY_OP_FLOOR:
                    sn_cuda_op_floor(ctx, dst);
                    break;
                case SN_UNARY_OP_CEIL:
                    sn_cuda_op_ceil(ctx, dst);
                    break;
                case SN_UNARY_OP_ROUND:
                    sn_cuda_op_round(ctx, dst);
                    break;
                case SN_UNARY_OP_TRUNC:
                    sn_cuda_op_trunc(ctx, dst);
                    break;
                case SN_UNARY_OP_EXPM1:
                    sn_cuda_op_expm1(ctx, dst);
                    break;
                case SN_UNARY_OP_SOFTPLUS:
                    sn_cuda_op_softplus(ctx, dst);
                    break;
                default:
                    return false;
            }
            break;
        case SN_OP_GLU:
            switch (sn_get_glu_op(dst)) {
                case SN_GLU_OP_REGLU:
                    sn_cuda_op_reglu(ctx, dst);
                    break;
                case SN_GLU_OP_GEGLU:
                    sn_cuda_op_geglu(ctx, dst);
                    break;
                case SN_GLU_OP_SWIGLU:
                    sn_cuda_op_swiglu(ctx, dst);
                    break;
                case SN_GLU_OP_SWIGLU_OAI:
                    sn_cuda_op_swiglu_oai(ctx, dst);
                    break;
                case SN_GLU_OP_GEGLU_ERF:
                    sn_cuda_op_geglu_erf(ctx, dst);
                    break;
                case SN_GLU_OP_GEGLU_QUICK:
                    sn_cuda_op_geglu_quick(ctx, dst);
                    break;
                case SN_GLU_OP_SWIGLU_CLAMP:
                    sn_cuda_op_swiglu_clamp(ctx, dst);
                    break;
                default:
                    return false;
            }
            break;
        case SN_OP_NORM:
            sn_cuda_op_norm(ctx, dst);
            break;
        case SN_OP_GROUP_NORM:
            sn_cuda_op_group_norm(ctx, dst);
            break;
        case SN_OP_L2_NORM:
            sn_cuda_op_l2_norm(ctx, dst);
            break;
        case SN_OP_CONCAT:
            sn_cuda_op_concat(ctx, dst);
            break;
        case SN_OP_UPSCALE:
            sn_cuda_op_upscale(ctx, dst);
            break;
        case SN_OP_PAD:
            sn_cuda_op_pad(ctx, dst);
            break;
        case SN_OP_PAD_REFLECT_1D:
            sn_cuda_op_pad_reflect_1d(ctx, dst);
            break;
        case SN_OP_ARANGE:
            sn_cuda_op_arange(ctx, dst);
            break;
        case SN_OP_TIMESTEP_EMBEDDING:
            sn_cuda_op_timestep_embedding(ctx, dst);
            break;
        case SN_OP_LEAKY_RELU:
            sn_cuda_op_leaky_relu(ctx, dst);
            break;
        case SN_OP_SILU_BACK:
            sn_cuda_op_silu_back(ctx, dst);
            break;
        case SN_OP_RMS_NORM:
            sn_cuda_op_rms_norm(ctx, dst);
            break;
        case SN_OP_RMS_NORM_BACK:
            sn_cuda_op_rms_norm_back(ctx, dst);
            break;
        case SN_OP_MUL_MAT:
            sn_cuda_mul_mat(ctx, dst->src[0], dst->src[1], dst);
            break;
        case SN_OP_MUL_MAT_ID:
            sn_cuda_mul_mat_id(ctx, dst);
            break;
        case SN_OP_OUT_PROD:
            sn_cuda_out_prod(ctx, dst);
            break;
        case SN_OP_SCALE:
            sn_cuda_op_scale(ctx, dst);
            break;
        case SN_OP_SQR:
            sn_cuda_op_sqr(ctx, dst);
            break;
        case SN_OP_SQRT:
            sn_cuda_op_sqrt(ctx, dst);
            break;
        case SN_OP_SIN:
            sn_cuda_op_sin(ctx, dst);
            break;
        case SN_OP_COS:
            sn_cuda_op_cos(ctx, dst);
            break;
        case SN_OP_CLAMP:
            sn_cuda_op_clamp(ctx, dst);
            break;
        case SN_OP_LOG:
            sn_cuda_op_log(ctx, dst);
            break;
        case SN_OP_NONE:
        case SN_OP_RESHAPE:
        case SN_OP_VIEW:
        case SN_OP_PERMUTE:
        case SN_OP_TRANSPOSE:
                break;
        case SN_OP_DIAG:
            sn_cuda_op_diag(ctx, dst);
            break;
        case SN_OP_SOFT_MAX:
            sn_cuda_op_soft_max(ctx, dst);
            break;
        case SN_OP_SOFT_MAX_BACK:
            sn_cuda_op_soft_max_back(ctx, dst);
            break;
        case SN_OP_ROPE:
            sn_cuda_op_rope(ctx, dst);
            break;
        case SN_OP_ROPE_BACK:
            sn_cuda_op_rope_back(ctx, dst);
            break;
        case SN_OP_ROLL:
            sn_cuda_op_roll(ctx, dst);
            break;
        case SN_OP_IM2COL:
            sn_cuda_op_im2col(ctx, dst);
            break;
        case SN_OP_IM2COL_3D:
            sn_cuda_op_im2col_3d(ctx, dst);
            break;
        case SN_OP_CONV_2D:
            sn_cuda_op_conv2d(ctx, dst);
            break;
        case SN_OP_CONV_3D:
            sn_cuda_op_conv3d(ctx, dst);
            break;
        case SN_OP_CONV_2D_DW:
            sn_cuda_op_conv2d_dw(ctx, dst);
            break;
        case SN_OP_CONV_TRANSPOSE_2D:
            sn_cuda_conv_2d_transpose_p0(ctx, dst);
            break;
        case SN_OP_CONV_TRANSPOSE_1D:
            sn_cuda_op_conv_transpose_1d(ctx,dst);
            break;
        case SN_OP_COL2IM_1D:
            sn_cuda_op_col2im_1d(ctx, dst);
            break;
        case SN_OP_POOL_2D:
            sn_cuda_op_pool2d(ctx, dst);
            break;
        case SN_OP_POOL_1D:
            sn_cuda_op_pool1d(ctx, dst);
            break;
        case SN_OP_SUM:
            sn_cuda_op_sum(ctx, dst);
            break;
        case SN_OP_CUMSUM:
            sn_cuda_op_cumsum(ctx, dst);
            break;
        case SN_OP_SUM_ROWS:
            sn_cuda_op_sum_rows(ctx, dst);
            break;
        case SN_OP_MEAN:
            sn_cuda_op_mean(ctx, dst);
            break;
        case SN_OP_SSM_CONV:
            sn_cuda_op_ssm_conv(ctx, dst);
            break;
        case SN_OP_SSM_SCAN:
            sn_cuda_op_ssm_scan(ctx, dst);
            break;
        case SN_OP_TOP_K:
            sn_cuda_op_top_k(ctx, dst);
            break;
        case SN_OP_ARGSORT:
            sn_cuda_op_argsort(ctx, dst);
            break;
        case SN_OP_FLASH_ATTN_EXT:
            sn_cuda_flash_attn_ext(ctx, dst);
            break;
        case SN_OP_CROSS_ENTROPY_LOSS:
            sn_cuda_cross_entropy_loss(ctx, dst);
            break;
        case SN_OP_TRI:
            sn_cuda_op_tri(ctx, dst);
            break;
        case SN_OP_RWKV_WKV6:
            sn_cuda_op_rwkv_wkv6(ctx, dst);
            break;
        case SN_OP_GATED_LINEAR_ATTN:
            sn_cuda_op_gated_linear_attn(ctx, dst);
            break;
        case SN_OP_GATED_DELTA_NET:
            sn_cuda_op_gated_delta_net(ctx, dst);
            break;
        case SN_OP_DSV4_HC_COMB:
            sn_cuda_op_dsv4_hc_comb(ctx, dst);
            break;
        case SN_OP_DSV4_HC_PRE:
            sn_cuda_op_dsv4_hc_pre(ctx, dst);
            break;
        case SN_OP_DSV4_HC_POST:
            sn_cuda_op_dsv4_hc_post(ctx, dst);
            break;
        case SN_OP_RWKV_WKV7:
            sn_cuda_op_rwkv_wkv7(ctx, dst);
            break;
        case SN_OP_CROSS_ENTROPY_LOSS_BACK:
            sn_cuda_cross_entropy_loss_back(ctx, dst);
            break;
        case SN_OP_OPT_STEP_ADAMW:
            sn_cuda_opt_step_adamw(ctx, dst);
            break;
        case SN_OP_OPT_STEP_SGD:
            sn_cuda_opt_step_sgd(ctx, dst);
            break;
        case SN_OP_SOLVE_TRI:
            sn_cuda_op_solve_tri(ctx, dst);
            break;
        case SN_OP_FILL:
            sn_cuda_op_fill(ctx, dst);
            break;
        case SN_OP_SLEEP:
            sn_cuda_op_sleep(ctx, dst);
            break;
        case SN_OP_LIGHTNING_INDEXER:
            sn_cuda_lightning_indexer(ctx, dst);
            break;
        case SN_OP_TOP_K_MASK:
            sn_cuda_op_top_k_mask(ctx, dst);
            break;
        default:
            return false;
    }

    cudaError_t err = cudaGetLastError();
    if (err != cudaSuccess) {
        SN_LOG_ERROR("%s: %s failed\n", __func__, sn_op_desc(dst));
        CUDA_CHECK(err);
    }

    return true;
}

////////////////////////////////////////////////////////////////////////////////

// backend

static const char * sn_backend_cuda_get_name(sn_backend_t backend) {
    sn_backend_cuda_context * cuda_ctx = (sn_backend_cuda_context *)backend->context;

    return cuda_ctx->name.c_str();
}

static void sn_backend_cuda_free(sn_backend_t backend) {
    sn_backend_cuda_context * cuda_ctx = (sn_backend_cuda_context *)backend->context;

    delete cuda_ctx;
    delete backend;
}

static void sn_backend_cuda_set_tensor_async(sn_backend_t backend, sn_tensor * tensor, const void * data, size_t offset, size_t size) {
    sn_backend_cuda_context * cuda_ctx = (sn_backend_cuda_context *) backend->context;
    sn_backend_buffer_t buf = tensor->view_src ? tensor->view_src->buffer : tensor->buffer;

    SN_ASSERT(buf->buft == sn_backend_cuda_buffer_type(cuda_ctx->device) && "unsupported buffer type");

    CUDA_CHECK(cudaMemcpyAsync((char *) tensor->data + offset, data, size, cudaMemcpyHostToDevice, cuda_ctx->stream()));
}

static void sn_backend_cuda_get_tensor_async(sn_backend_t backend, const sn_tensor * tensor, void * data, size_t offset, size_t size) {
    sn_backend_cuda_context * cuda_ctx = (sn_backend_cuda_context *) backend->context;
    sn_backend_buffer_t buf = tensor->view_src ? tensor->view_src->buffer : tensor->buffer;

    SN_ASSERT(buf->buft == sn_backend_cuda_buffer_type(cuda_ctx->device) && "unsupported buffer type");

    CUDA_CHECK(cudaMemcpyAsync(data, (const char *) tensor->data + offset, size, cudaMemcpyDeviceToHost, cuda_ctx->stream()));
}

static void sn_backend_cuda_set_tensor_2d_async(sn_backend_t backend, struct sn_tensor * tensor, const void * data,
        size_t offset, size_t size, size_t n_copies, size_t stride_tensor, size_t stride_data) {
    sn_backend_cuda_context * cuda_ctx = (sn_backend_cuda_context *) backend->context;
    sn_backend_buffer_t buf = tensor->view_src ? tensor->view_src->buffer : tensor->buffer;

    SN_ASSERT(buf->buft == sn_backend_cuda_buffer_type(cuda_ctx->device) && "unsupported buffer type");

    CUDA_CHECK(cudaMemcpy2DAsync(
        (char *) tensor->data + offset, stride_tensor, data, stride_data, size, n_copies, cudaMemcpyHostToDevice, cuda_ctx->stream()));
}

static void sn_backend_cuda_get_tensor_2d_async(sn_backend_t backend, const struct sn_tensor * tensor, void * data,
        size_t offset, size_t size, size_t n_copies, size_t stride_tensor, size_t stride_data) {
    sn_backend_cuda_context * cuda_ctx = (sn_backend_cuda_context *) backend->context;
    sn_backend_buffer_t buf = tensor->view_src ? tensor->view_src->buffer : tensor->buffer;

    SN_ASSERT(buf->buft == sn_backend_cuda_buffer_type(cuda_ctx->device) && "unsupported buffer type");

    CUDA_CHECK(cudaMemcpy2DAsync(
        data, stride_data, (const char *) tensor->data + offset, stride_tensor, size, n_copies, cudaMemcpyDeviceToHost, cuda_ctx->stream()));
}

static bool sn_backend_cuda_cpy_tensor_async(sn_backend_t backend_src, sn_backend_t backend_dst, const sn_tensor * src, sn_tensor * dst) {
    sn_backend_buffer_t buf_src = src->view_src ? src->view_src->buffer : src->buffer;
    sn_backend_buffer_t buf_dst = dst->view_src ? dst->view_src->buffer : dst->buffer;

    if (!sn_backend_is_cuda(backend_src) || !sn_backend_is_cuda(backend_dst)) {
        return false;
    }

    if (!sn_backend_buffer_is_cuda(buf_src) || !sn_backend_buffer_is_cuda(buf_dst)) {
        return false;
    }

    // device -> device copy
    sn_backend_cuda_context * cuda_ctx_src = (sn_backend_cuda_context *) backend_src->context;
    sn_backend_cuda_context * cuda_ctx_dst = (sn_backend_cuda_context *) backend_dst->context;

    sn_backend_cuda_buffer_context * buf_ctx_src = (sn_backend_cuda_buffer_context *) buf_src->context;
    sn_backend_cuda_buffer_context * buf_ctx_dst = (sn_backend_cuda_buffer_context *) buf_dst->context;

    if (cuda_ctx_src->device != buf_ctx_src->device || cuda_ctx_dst->device != buf_ctx_dst->device) {
#ifndef NDEBUG
        SN_LOG_DEBUG("%s: backend and buffer devices do not match\n", __func__);
#endif // NDEBUG
        return false;
    }

    if (backend_src != backend_dst) {
        // copy on src stream
        // compare the backing physical devices: distinct virtual devices may share one physical GPU,
        // in which case a same-device copy (not a peer copy) is required
        const int src_physical = sn_cuda_get_physical_device(cuda_ctx_src->device);
        const int dst_physical = sn_cuda_get_physical_device(cuda_ctx_dst->device);
        if (src_physical == dst_physical) {
            CUDA_CHECK(cudaMemcpyAsync(dst->data, src->data, sn_nbytes(dst), cudaMemcpyDeviceToDevice, cuda_ctx_src->stream()));
        } else {
#ifdef SN_CUDA_NO_PEER_COPY
            return false;
#else
            CUDA_CHECK(cudaMemcpyPeerAsync(dst->data, dst_physical, src->data, src_physical, sn_nbytes(dst), cuda_ctx_src->stream()));
#endif // SN_CUDA_NO_PEER_COPY
        }

        // record event on src stream after the copy
        if (!cuda_ctx_src->copy_event) {
            sn_cuda_set_device(cuda_ctx_src->device);
            CUDA_CHECK(cudaEventCreateWithFlags(&cuda_ctx_src->copy_event, cudaEventDisableTiming));
        }

        CUDA_CHECK(cudaEventRecord(cuda_ctx_src->copy_event, cuda_ctx_src->stream()));

        // wait on dst stream for the copy to complete
        CUDA_CHECK(cudaStreamWaitEvent(cuda_ctx_dst->stream(), cuda_ctx_src->copy_event, 0));
    } else {
        // src and dst are on the same backend
        CUDA_CHECK(cudaMemcpyAsync(dst->data, src->data, sn_nbytes(dst), cudaMemcpyDeviceToDevice, cuda_ctx_src->stream()));
    }
    return true;
}

static void sn_backend_cuda_synchronize(sn_backend_t backend) {
    sn_backend_cuda_context * cuda_ctx = (sn_backend_cuda_context *)backend->context;

    CUDA_CHECK(cudaStreamSynchronize(cuda_ctx->stream()));

    SN_UNUSED(backend);
}

static bool sn_cuda_is_view_or_noop(const sn_tensor * t) {
    return sn_is_empty(t) || t->op == SN_OP_RESHAPE || t->op == SN_OP_TRANSPOSE ||
           t->op == SN_OP_VIEW || t->op == SN_OP_PERMUTE || t->op == SN_OP_NONE;
}

#ifdef USE_CUDA_GRAPH
static bool sn_cuda_graph_debug_enabled() {
    static const bool enabled = sn_cuda_env_flag("SN_CUDA_GRAPH_DEBUG");
    return enabled;
}

static bool sn_cuda_graph_check_compability(sn_cgraph * cgraph) {

    bool use_cuda_graph = true;
    // Loop over nodes in SN graph to obtain info needed for CUDA graph

    for (int i = 0; i < cgraph->n_nodes; i++) {
        sn_tensor * node = cgraph->nodes[i];

        if (sn_cuda_is_view_or_noop(node)) {
            continue;
        }

        // [TAG_MUL_MAT_ID_CUDA_GRAPHS]
        if (node->op == SN_OP_MUL_MAT_ID) {
            const int cc = sn_cuda_info().devices[sn_cuda_get_device()].cc;
            if (sn_cuda_mul_mat_id_needs_sync(node, cc)) {
                // the mul_mat_id fallback path synchronizes the stream, so we cannot use CUDA graphs
                use_cuda_graph = false;
                if (sn_cuda_graph_debug_enabled()) {
                    SN_LOG_DEBUG("%s: disabling CUDA graphs due to unsupported node type\n", __func__);
                }
            }
        }

        if (!use_cuda_graph) {
            break;
        }
    }

    return use_cuda_graph;
}

static const void * sn_cuda_graph_get_key(sn_cgraph * cgraph) {
    return cgraph->nodes[0];
}

static bool sn_cuda_graph_update_required(sn_backend_cuda_context * cuda_ctx, sn_cgraph * cgraph) {
    bool res = false;

    const void * graph_key = sn_cuda_graph_get_key(cgraph);
    sn_cuda_graph * graph = cuda_ctx->cuda_graph(graph_key);

    if (cgraph->uid != 0 &&
        cgraph->uid == graph->uid) {
        if (sn_cuda_graph_debug_enabled()) {
            SN_LOG_DEBUG("CUDA Graph id %zu reused\n", cgraph->uid);
        }
        SN_ASSERT((int)graph->node_props.size() == cgraph->n_nodes);
        return false;
    }

    graph->uid = cgraph->uid;

    // Check if the graph size has changed
    if ((int)graph->node_props.size() != cgraph->n_nodes) {
        res = true;
        graph->node_props.resize(cgraph->n_nodes);
    }

    for (int i = 0; i < cgraph->n_nodes; i++) {
        sn_cuda_graph::node_properties prop = {};
        memcpy(&prop.node, cgraph->nodes[i], sizeof(sn_tensor));

        for (int j = 0; j < SN_MAX_SRC; ++j) {
            if (cgraph->nodes[i]->src[j]) {
                prop.node_src_data_ptrs[j] = cgraph->nodes[i]->src[j]->data;
                memcpy(prop.node_src_ne[j], cgraph->nodes[i]->src[j]->ne, sizeof(prop.node_src_ne[j]));
                memcpy(prop.node_src_nb[j], cgraph->nodes[i]->src[j]->nb, sizeof(prop.node_src_nb[j]));
            }
        }

        if (res || memcmp(&graph->node_props[i], &prop, sizeof(prop)) != 0) {
            graph->node_props[i] = prop;
            res = true;
        }
    }

    return res;
}

#ifdef USE_CUDA_GRAPH_CLUSTER_CHECK
static std::vector<sn_cuda_graph_cluster> sn_cuda_graph_get_clusters(cudaGraph_t cuda_graph, int device) {
    std::vector<sn_cuda_graph_cluster> clusters;
    static const bool runtime_affected = [] {
        int version = 0;
        CUDA_CHECK(cudaRuntimeGetVersion(&version));
        // TODO: upper bound once fixed in the CUDA runtime
        return version >= 11080;
    }();
    if (!runtime_affected || sn_cuda_info().devices[device].cc < SN_CUDA_CC_HOPPER) {
        return clusters;
    }
    size_t n_nodes = 0;
    CUDA_CHECK(cudaGraphGetNodes(cuda_graph, nullptr, &n_nodes));
    std::vector<cudaGraphNode_t> nodes(n_nodes);
    CUDA_CHECK(cudaGraphGetNodes(cuda_graph, nodes.data(), &n_nodes));
    for (size_t i = 0; i < n_nodes; ++i) {
        cudaGraphNodeType type;
        CUDA_CHECK(cudaGraphNodeGetType(nodes[i], &type));
        if (type != cudaGraphNodeTypeKernel) {
            continue;
        }
        cudaLaunchAttributeValue val = {};
        CUDA_CHECK(cudaGraphKernelNodeGetAttribute(nodes[i], cudaLaunchAttributeClusterDimension, &val));
        if (val.clusterDim.x * val.clusterDim.y * val.clusterDim.z > 1) {
            clusters.push_back({ i, val.clusterDim.x, val.clusterDim.y, val.clusterDim.z });
        }
    }
    return clusters;
}
#endif // USE_CUDA_GRAPH_CLUSTER_CHECK

static void sn_cuda_graph_update_executable(sn_cuda_graph_instance & instance, cudaGraph_t cuda_graph, int device) {
#ifdef USE_CUDA_GRAPH_CLUSTER_CHECK
    std::vector<sn_cuda_graph_cluster> clusters = sn_cuda_graph_get_clusters(cuda_graph, device);
    if (instance.clusters != clusters) {
        if (sn_cuda_graph_debug_enabled()) {
            SN_LOG_DEBUG("%s: cluster dims changed, re-instantiating CUDA graph\n", __func__);
        }
        CUDA_CHECK(cudaGraphExecDestroy(instance));
        CUDA_CHECK(cudaGraphInstantiate(&instance.handle, cuda_graph, nullptr, nullptr, 0));
        instance.clusters = std::move(clusters);
        return;
    }
#else
    SN_UNUSED(device);
#endif // USE_CUDA_GRAPH_CLUSTER_CHECK

#if CUDART_VERSION >= 12000
    cudaGraphExecUpdateResultInfo result_info;
    cudaError_t stat = cudaGraphExecUpdate(instance, cuda_graph, &result_info);
#else
    cudaGraphNode_t errorNode;
    cudaGraphExecUpdateResult result_info;
    cudaError_t stat = cudaGraphExecUpdate(instance, cuda_graph, &errorNode, &result_info);
#endif // CUDART_VERSION >= 12000

    if (stat == cudaErrorGraphExecUpdateFailure) {
        if (sn_cuda_graph_debug_enabled()) {
            SN_LOG_DEBUG("%s: CUDA graph update failed\n", __func__);
        }

        // The pre-existing graph exec cannot be updated due to violated constraints
        // so instead clear error and re-instantiate
        (void)cudaGetLastError();
        CUDA_CHECK(cudaGraphExecDestroy(instance));
        instance.handle = nullptr;
        CUDA_CHECK(cudaGraphInstantiate(&instance.handle, cuda_graph, nullptr, nullptr, 0));
    } else {
        SN_ASSERT(stat == cudaSuccess);
    }
}

// number of sn nodes per CUDA graph chunk, 0 captures the whole sn graph as one CUDA graph
static int sn_cuda_graph_chunk_size() {
    static const int chunk_size = [] {
        const char * env = getenv("SN_CUDA_GRAPH_CHUNK_SIZE");
        return env != nullptr ? atoi(env) : 512;
    }();
    return chunk_size;
}

// end the capture of chunk `idx`, update or create its executable and launch it
static void sn_cuda_graph_launch_chunk(sn_backend_cuda_context * cuda_ctx, sn_cuda_graph * graph, size_t idx) {
    cudaGraph_t cuda_graph = nullptr;
    CUDA_CHECK(cudaStreamEndCapture(cuda_ctx->stream(), &cuda_graph));

    if (idx < graph->instances.size()) {
        sn_cuda_graph_update_executable(graph->instances[idx], cuda_graph, cuda_ctx->device);
    } else {
        SN_ASSERT(idx == graph->instances.size());
        graph->instances.emplace_back();
        CUDA_CHECK(cudaGraphInstantiate(&graph->instances[idx].handle, cuda_graph, nullptr, nullptr, 0));
#ifdef USE_CUDA_GRAPH_CLUSTER_CHECK
        graph->instances[idx].clusters = sn_cuda_graph_get_clusters(cuda_graph, cuda_ctx->device);
#endif // USE_CUDA_GRAPH_CLUSTER_CHECK
    }
    CUDA_CHECK(cudaGraphDestroy(cuda_graph));

    CUDA_CHECK(cudaGraphLaunch(graph->instances[idx], cuda_ctx->stream()));
}
#endif // USE_CUDA_GRAPH

static bool sn_cuda_should_fuse_rope_set_rows(const sn_tensor * rope,
                                                const sn_tensor * view,
                                                const sn_tensor * set_rows) {

    if (rope->op != SN_OP_ROPE || view->op != SN_OP_VIEW || set_rows->op != SN_OP_SET_ROWS) {
        return false;
    }
    // ne3 not tested
    if (rope->src[0]->ne[3] != 1) {
        return false;
    }

    if (set_rows->type != SN_TYPE_F32 && set_rows->type != SN_TYPE_F16 && set_rows->type != SN_TYPE_BF16) {
        return false;
    }

    // BF16 rope fuses into an F16 or BF16 cache, other ropes not into a BF16 cache
    if (rope->type == SN_TYPE_BF16 ? set_rows->type == SN_TYPE_F32 : set_rows->type == SN_TYPE_BF16) {
        return false;
    }

    if (set_rows->src[1]->type != SN_TYPE_I64) {
        return false;
    }

    // The view should flatten two dims of rope into one dim
    if (!sn_is_contiguous(view) || view->ne[0] != rope->ne[0] * rope->ne[1]) {
        return false;
    }

    // Only norm/neox/multi shaders have the fusion code
    const int mode = ((const int32_t *) rope->op_params)[2];
    if (mode != SN_ROPE_TYPE_NORMAL && mode != SN_ROPE_TYPE_NEOX &&
        mode != SN_ROPE_TYPE_MROPE && mode != SN_ROPE_TYPE_IMROPE) {
        return false;
    }

    return true;
}

static bool sn_cuda_should_fuse_rms_norm_mul_rope(const sn_tensor * rms_norm,
                                                    const sn_tensor * mul,
                                                    const sn_tensor * rope) {
    if (rms_norm->op != SN_OP_RMS_NORM || mul->op != SN_OP_MUL || rope->op != SN_OP_ROPE) {
        return false;
    }

    if (rms_norm->src[0]->type != SN_TYPE_F32 || rms_norm->type != SN_TYPE_F32 ||
        mul->src[0]->type != SN_TYPE_F32 || mul->src[1]->type != SN_TYPE_F32 ||
        mul->type != SN_TYPE_F32 || rope->type != SN_TYPE_F32) {
        return false;
    }

    if (rope->src[0] != mul) {
        return false;
    }

    //if rms norm is the B operand, then we don't handle broadcast
    if (rms_norm == mul->src[1] && !sn_are_same_shape(mul->src[0], rms_norm)) {
        return false;
    }

    if (!sn_are_same_shape(rms_norm, mul)) {
        return false;
    }

    //rms_norm kernel assumes contiguous rows
    if (!sn_is_contiguous_rows(rms_norm->src[0]) ||
        !sn_is_contiguous_rows(mul->src[0]) || !sn_is_contiguous_rows(mul->src[1])) {
        return false;
    }

    // the fused kernel handles the norm/neox rope modes only
    const int mode = ((const int32_t *) rope->op_params)[2];
    if (mode != SN_ROPE_TYPE_NORMAL && mode != SN_ROPE_TYPE_NEOX) {
        return false;
    }

    const int n_dims = ((const int32_t *) rope->op_params)[1];
    if (n_dims % 2 != 0 || rope->src[0]->ne[0] % 2 != 0) {
        return false;
    }

    // sn_rope_set_offset is not yet supported in the fused kernel
    const int n_offs = ((const int32_t *) rope->op_params)[15];
    if (n_offs != 0) {
        return false;
    }

    return true;
}

// match gated_delta_net + the strided cpy that scatters its state snapshots into the cache
// (slot i -> rollback group i, slot 0 newest), so the kernel can write them and skip the cpy.
static int sn_cuda_try_gdn_cache_fusion(
        const sn_cgraph * cgraph, int node_idx, sn_cuda_gated_delta_net_fused_cache & fused_state_cpy) {
    const sn_tensor * gdn = cgraph->nodes[node_idx];
    // the kernel skips the snapshot tail, so the gdn output must not be a graph output
    if (gdn->op != SN_OP_GATED_DELTA_NET || gdn->type != SN_TYPE_F32 ||
        (gdn->flags & SN_TENSOR_FLAG_OUTPUT)) {
        return 0;
    }

    const sn_tensor * src_v     = gdn->src[2];
    const int64_t       S_v       = src_v->ne[0];
    const int64_t       H         = src_v->ne[1];
    const int64_t       n_tokens  = src_v->ne[2];
    const int64_t       n_seqs    = src_v->ne[3];
    const int64_t       D         = S_v * S_v * H;
    const int64_t       K         = sn_get_op_params_i32(gdn, 0); // snapshot slot count
    const int64_t       n_written = std::min<int64_t>(n_tokens, K); // newest n_written slots are written

    // snapshot tail starts right after the attention scores
    const size_t tail_off = sn_row_size(SN_TYPE_F32, S_v * H * n_tokens * n_seqs);

    // snapshot cpy is the first real node after the gdn (skip views/no-ops)
    const sn_tensor * cpy  = nullptr;
    int                 skip = 0;
    for (int j = node_idx + 1; j < cgraph->n_nodes && cpy == nullptr; ++j) {
        const sn_tensor * n = cgraph->nodes[j];
        if (sn_cuda_is_view_or_noop(n)) {
            continue;
        }
        if (n->op != SN_OP_CPY || (n->flags & SN_TENSOR_FLAG_OUTPUT)) {
            return 0;
        }
        cpy  = n;
        skip = j - node_idx;
    }
    if (cpy == nullptr) {
        return 0;
    }

    const sn_tensor * src = cpy->src[0]; // view of the gdn snapshot tail
    const sn_tensor * dst = cpy->src[1]; // cache view the kernel writes to

    // src must be this gdn's snapshot tail (contiguous, at the tail offset)
    if (src->op != SN_OP_VIEW || src->view_src != gdn || src->view_offs != tail_off ||
        !sn_is_contiguous(src)) {
        return 0;
    }

    // dst is the [D, n_seqs, n_written] cache view; require nb[1] == D (the per-seq stride the kernel
    // assumes). sn_cpy pins src to the same element count.
    const std::array<int64_t, SN_MAX_DIMS> expected_ne = { D, n_seqs, n_written, 1 };
    if (dst->op != SN_OP_VIEW || dst->type != SN_TYPE_F32 || dst->data == nullptr ||
        !std::equal(expected_ne.begin(), expected_ne.end(), dst->ne) ||
        dst->nb[0] != sn_type_size(SN_TYPE_F32) || dst->nb[1] != (size_t) sn_row_size(SN_TYPE_F32, D)) {
        return 0;
    }

    fused_state_cpy.data        = (float *) dst->data; // rollback group 0 (newest)
    fused_state_cpy.slot_stride = K > 1 ? (int64_t) (dst->nb[2] / sizeof(float)) : 0;
    return skip;
}

// match ssm_scan + the strided cpy that scatters its state snapshots into the cache, so the kernel writes them and skips the cpy
static int sn_cuda_try_ssm_scan_cache_fusion(
        const sn_cgraph * cgraph, int node_idx, sn_cuda_ssm_scan_fused_cache & fused_state_cpy) {
    const sn_tensor * ssm = cgraph->nodes[node_idx];
    // the kernel skips the snapshot tail, so the scan output must not be a graph output
    if (ssm->op != SN_OP_SSM_SCAN || ssm->type != SN_TYPE_F32 || (ssm->flags & SN_TENSOR_FLAG_OUTPUT)) {
        return 0;
    }

    const int64_t K = sn_get_op_params_i32(ssm, 0); // snapshot slot count

    const sn_tensor * s = ssm->src[0];
    const sn_tensor * x = ssm->src[1];
    const sn_tensor * A = ssm->src[3];

    const int64_t d_state = s->ne[0];
    const int64_t D       = d_state * s->ne[1] * x->ne[1]; // d_state * head_dim * n_head
    const int64_t n_tok   = x->ne[2];
    const int64_t n_seqs  = x->ne[3];

    // only the mamba-2 kernels (group scan and SSD) write to the cache; mamba-1 still uses the cpy
    if (A->nb[1] != sizeof(float) || (d_state != 96 && d_state != 128 && d_state != 256)) {
        return 0;
    }

    // the scan reads its input rows from the cache (picked by ids), so with more than one seq a seq can read a row that another seq writes in the same launch
    if (n_seqs != 1) {
        return 0;
    }

    const int64_t n_written = std::min<int64_t>(n_tok, K);
    const size_t  tail_off  = sn_row_size(SN_TYPE_F32, sn_nelements(x));

    // snapshot cpy is the first real node after the scan (skip views/no-ops)
    const sn_tensor * cpy  = nullptr;
    int                 skip = 0;
    for (int j = node_idx + 1; j < cgraph->n_nodes && cpy == nullptr; ++j) {
        const sn_tensor * n = cgraph->nodes[j];
        if (sn_cuda_is_view_or_noop(n)) {
            continue;
        }
        if (n->op != SN_OP_CPY || (n->flags & SN_TENSOR_FLAG_OUTPUT)) {
            return 0;
        }
        cpy  = n;
        skip = j - node_idx;
    }
    if (cpy == nullptr) {
        return 0;
    }

    const sn_tensor * src = cpy->src[0]; // view of the scan snapshot tail
    const sn_tensor * dst = cpy->src[1]; // cache view the kernel writes to

    // src must be this scan's snapshot tail (contiguous, at the tail offset)
    if (src->op != SN_OP_VIEW || src->view_src != ssm || src->view_offs != tail_off ||
        !sn_is_contiguous(src)) {
        return 0;
    }

    // dst is the [D, n_seqs, n_written] cache view; require nb[1] == D, the per-seq stride the kernel takes from src0->nb[3]
    const std::array<int64_t, SN_MAX_DIMS> expected_ne = { D, n_seqs, n_written, 1 };
    if (dst->op != SN_OP_VIEW || dst->type != SN_TYPE_F32 || dst->data == nullptr ||
        !std::equal(expected_ne.begin(), expected_ne.end(), dst->ne) ||
        dst->nb[0] != sn_type_size(SN_TYPE_F32) || dst->nb[1] != (size_t) sn_row_size(SN_TYPE_F32, D)) {
        return 0;
    }

    fused_state_cpy.data        = (float *) dst->data; // rollback slot 0 (newest)
    fused_state_cpy.slot_stride = K > 1 ? (int64_t) (dst->nb[2] / sizeof(float)) : 0;
    return skip;
}

// expert group selection from build_moe_ffn (n_expert_groups > 1)
// src0/src1 index into this table, -1 is the (biased) probs, -2 is not checked
static const struct {
    sn_op op;
    int     src0;
    int     src1;
} topk_moe_group_pattern[] = {
    { SN_OP_RESHAPE,  -1, -2 }, //  0: [n_exp_per_group, n_expert_groups, n_tokens]
    { SN_OP_RESHAPE,   0, -2 }, //  1: [1, n_exp_per_group, n_expert_groups, n_tokens]
    { SN_OP_ARGSORT,   0, -2 }, //  2
    { SN_OP_VIEW,      2, -2 }, //  3: top-2 per group
    { SN_OP_GET_ROWS,  1,  3 }, //  4
    { SN_OP_RESHAPE,   4, -2 }, //  5
    { SN_OP_SUM_ROWS,  5, -2 }, //  6: group scores
    { SN_OP_RESHAPE,   6, -2 }, //  7
    { SN_OP_ARGSORT,   7, -2 }, //  8
    { SN_OP_VIEW,      8, -2 }, //  9: top n_group_used groups
    { SN_OP_GET_ROWS,  0,  9 }, // 10
    { SN_OP_FILL,      0, -2 }, // 11
    { SN_OP_SET_ROWS, 10,  9 }, // 12: unused groups -> -inf
    { SN_OP_RESHAPE,  12, -2 }, // 13: [n_expert, n_tokens]
};

static bool sn_cuda_topk_moe_group_fusion(const struct sn_cgraph * cgraph, int node_idx, const sn_tensor * selection, sn_cuda_topk_moe_args & args) {
    const int n_ops = (int) std::size(topk_moe_group_pattern);
    if (node_idx + n_ops > cgraph->n_nodes) {
        return false;
    }

    sn_tensor ** nodes = cgraph->nodes + node_idx;
    auto src_ok = [&](const sn_tensor * src, int idx) {
        return idx == -2 || src == (idx == -1 ? selection : nodes[idx]);
    };

    for (int i = 0; i < n_ops; i++) {
        const auto & p = topk_moe_group_pattern[i];
        if (nodes[i]->op != p.op || !src_ok(nodes[i]->src[0], p.src0) || !src_ok(nodes[i]->src[1], p.src1)) {
            return false;
        }
    }

    const int n_groups     = nodes[0]->ne[1];
    const int n_group_used = nodes[9]->ne[0];

    if (nodes[3]->ne[0] != 2 || nodes[12]->src[2] != nodes[11] || sn_get_op_params_f32(nodes[11], 0) != -INFINITY ||
            n_groups > WARP_SIZE) {
        return false;
    }

    args.n_groups     = n_groups;
    args.n_group_used = n_group_used;
    return true;
}

static bool sn_cuda_topk_moe_fusion(const struct sn_cgraph * cgraph, int node_idx, sn_cuda_topk_moe_args & args) {
    args.sigmoid         = false;
    args.sqrt_softplus   = false;
    args.softmax         = false;
    args.delayed_softmax = false;
    args.prob_bias       = false;
    args.norm            = false;
    args.n_groups        = 0;
    args.n_group_used    = 0;

    const int      n_nodes = cgraph->n_nodes;
    sn_tensor ** nodes   = cgraph->nodes;

    if (nodes[node_idx]->op == SN_OP_SOFT_MAX) {
        args.softmax = true;
    }

    if (nodes[node_idx]->op == SN_OP_UNARY) {
        const sn_unary_op unary_op = sn_get_unary_op(nodes[node_idx]);
        if (unary_op == SN_UNARY_OP_SIGMOID) {
            args.sigmoid = true;
        } else if (unary_op == SN_UNARY_OP_SOFTPLUS && node_idx + 1 < n_nodes &&
                   nodes[node_idx + 1]->op == SN_OP_SQRT && nodes[node_idx + 1]->src[0] == nodes[node_idx]) {
            // sqrt(softplus(x)) scoring (DeepSeek-V4)
            args.sqrt_softplus = true;
            node_idx++;
        } else {
            return false;
        }
    }

    if (nodes[node_idx]->op == SN_OP_ARGSORT) {
        args.delayed_softmax = true;
    }

    node_idx++;

    if (args.sigmoid || args.sqrt_softplus || args.softmax) {
        // SOFTMAX -> RESHAPE
        if (node_idx >= n_nodes || nodes[node_idx]->op != SN_OP_RESHAPE ||
                nodes[node_idx]->src[0] != nodes[node_idx - 1]) {
            return false;
        }
        sn_tensor * probs_reshaped = nodes[node_idx];
        node_idx++;

        if (node_idx >= n_nodes) {
            return false;
        }

        // src of bias add is the unreshaped probs (-2 instead of -1)
        const sn_tensor * selection = nodes[node_idx - 2];
        if (nodes[node_idx]->op == SN_OP_ADD && nodes[node_idx]->src[0] == selection) {
            args.prob_bias = true;
            selection = nodes[node_idx];
            node_idx++;
        }

        if (sn_cuda_topk_moe_group_fusion(cgraph, node_idx, selection, args)) {
            node_idx += (int) std::size(topk_moe_group_pattern);
            selection = nodes[node_idx - 1];
        }

        // RESHAPE/ADD/group mask -> ARGSORT
        if (node_idx >= n_nodes || nodes[node_idx]->op != SN_OP_ARGSORT || nodes[node_idx]->src[0] != selection) {
            return false;
        }

        node_idx++;

        // ARGSORT-> VIEW
        if (node_idx >= n_nodes || nodes[node_idx]->op != SN_OP_VIEW ||
                nodes[node_idx]->src[0] != nodes[node_idx - 1]) {
            return false;
        }

        // kept groups must hold all used experts
        if (args.n_groups > 0 && nodes[node_idx]->ne[0] > args.n_group_used * (probs_reshaped->ne[1] / args.n_groups)) {
            return false;
        }
        node_idx++;

        if (node_idx >= n_nodes || nodes[node_idx]->op != SN_OP_GET_ROWS) {
            return false;
        }

        // GET_ROWS
        if (nodes[node_idx]->src[0] != probs_reshaped || nodes[node_idx]->src[1] != nodes[node_idx - 1]) {
            return false;
        }
        node_idx++;
    } else if (args.delayed_softmax) {
        if (node_idx - 2 < 0) {
            return false;
        }
        sn_tensor * probs_reshaped = nodes[node_idx - 2];

        // VIEW->ARGSORT
        if (node_idx >= n_nodes || nodes[node_idx]->op != SN_OP_VIEW ||
            nodes[node_idx]->src[0] != nodes[node_idx - 1]) {
            return false;
        }
        node_idx++;

        // GET_ROWS
        if (node_idx >= n_nodes || nodes[node_idx]->src[1] != nodes[node_idx - 1] ||
                nodes[node_idx]->src[0] != probs_reshaped) {
            return false;
        }
        node_idx++;

        static const std::vector<sn_op> remaining_ops = { SN_OP_RESHAPE, SN_OP_SOFT_MAX, SN_OP_RESHAPE };

        for (const sn_op op : remaining_ops) {
            if (node_idx >= n_nodes || nodes[node_idx]->op != op || nodes[node_idx]->src[0] != nodes[node_idx - 1]) {
                return false;
            }
            node_idx++;
        }
    }

    // At this point we can check for norm + scale. Everything is now at least valid till the norm
    if (node_idx >= n_nodes) {
        return true;
    }

    if (nodes[node_idx]->op == SN_OP_RESHAPE) {
        //check RESHAPE->SUM_ROWS->CLAMP->DIV->RESHAPE
        static const std::vector<sn_op> norm_ops = { SN_OP_RESHAPE, SN_OP_SUM_ROWS, SN_OP_CLAMP };

        args.norm = true;
        for (const sn_op op : norm_ops) {
            if (nodes[node_idx]->op == op && nodes[node_idx]->src[0] == nodes[node_idx - 1]) {
                node_idx++;
            } else {
                args.norm = false;
                return true;
            }
        }

        // DIV <- CLAMP, RESHAPE
        if (nodes[node_idx]->op != SN_OP_DIV || nodes[node_idx]->src[1] != nodes[node_idx - 1] ||
            nodes[node_idx]->src[0] != nodes[node_idx - 3]) {
            args.norm = false;
            return true;
        }
        node_idx++;

        if (nodes[node_idx]->op != SN_OP_RESHAPE || nodes[node_idx]->src[0] != nodes[node_idx - 1]) {
            args.norm = false;
            return true;
        }

        node_idx++;
    }

    if (nodes[node_idx]->op == SN_OP_SCALE && nodes[node_idx]->src[0] == nodes[node_idx - 1]) {
        args.scale = true;
    }

    return true;
}

// returns whether the write (out) nodes overwrite the read nodes in operation
static bool sn_cuda_check_fusion_memory_ranges(const sn_cgraph * cgraph,
                                                 const int           node_idx,
                                                 const int           node_count,
                                                 const int *         out_nodes,
                                                 const int           out_count,
                                                 const bool          is_topk_moe = false) {
    auto nodes_overlap = [&](const sn_tensor * a, const sn_tensor * b) {
        const int64_t a_start = (int64_t) a->data;
        const int64_t a_end   = a_start + sn_backend_buft_get_alloc_size(a->buffer->buft, a);

        const int64_t b_start = (int64_t) b->data;
        const int64_t b_end   = b_start + sn_backend_buft_get_alloc_size(b->buffer->buft, b);

        if ((b_start <= a_start && a_start < b_end) || (a_start <= b_start && b_start < a_end)) {
            return true;
        }

        return false;
    };

    bool is_ok = true;
    // one block reads all logits before it writes, so logits may alias the out nodes
    const sn_tensor * logits_may_alias = nullptr;
    if (is_topk_moe && sn_nrows(cgraph->nodes[node_idx]) <= TOPK_MOE_ROWS_PER_BLOCK) {
        logits_may_alias = cgraph->nodes[node_idx]->src[0];
    }

    for (int i = 0; i < out_count; ++i) {
        const sn_tensor * dst = cgraph->nodes[out_nodes[i]];

        for (int j = node_idx; j < node_idx + node_count; ++j) {
            // Loop over all srcs of all nodes in the fusion. If the src overlaps
            // the destination and the src is not an intermediate node that's being
            // elided, then disable fusion.

            for (int src_idx = 0; src_idx < SN_MAX_SRC; ++src_idx) {
                const sn_tensor * src = cgraph->nodes[j]->src[src_idx];

                if (!src || src->op == SN_OP_NONE || src == logits_may_alias) {
                    continue;
                }

                if (nodes_overlap(dst, src)) {
                    bool found = false;

                    for (int k = node_idx; k < j; ++k) {
                        if (cgraph->nodes[k] == src) {
                            found = true;
                            break;
                        }
                    }

                    if (!found) {
                        is_ok = false;
                        break;
                    }
                }
            }
        }
    }

    return is_ok;
}

// The long form spans 2*k + 1 nodes. sn_can_fuse_subgraph() accepts at most
// 31 nodes, so k <= 15; larger values use the per-operation path.
static constexpr int MOE_WEIGHTED_REDUCTION_MAX_EXPERTS = 15;

struct sn_cuda_moe_weighted_reduction_match {
    const sn_tensor * experts      = nullptr;
    const sn_tensor * expert_scale = nullptr;
    const sn_tensor * weights      = nullptr;
    sn_tensor *       dst          = nullptr;
    int                 node_count   = 0;
};

static bool sn_cuda_match_moe_weighted_reduction(
        const sn_cgraph * cgraph,
        int node_idx,
        sn_cuda_moe_weighted_reduction_match & match) {
    const sn_tensor * first = cgraph->nodes[node_idx];
    if (first->op != SN_OP_MUL || first->type != SN_TYPE_F32 || !sn_is_contiguous(first)) {
        return false;
    }

    auto split_mul = [](const sn_tensor * mul, const sn_tensor *& full, const sn_tensor *& broadcast) {
        auto is_weights = [mul](const sn_tensor * tensor) {
            return tensor && tensor->type == SN_TYPE_F32 && sn_is_contiguous(tensor) && tensor->ne[0] == 1 &&
                tensor->ne[1] == mul->ne[1] && tensor->ne[2] == mul->ne[2] && tensor->ne[3] == mul->ne[3];
        };
        auto is_experts = [mul](const sn_tensor * tensor) {
            return tensor && tensor->type == SN_TYPE_F32 && sn_is_contiguous(tensor) &&
                sn_are_same_shape(tensor, mul);
        };

        if (is_experts(mul->src[0]) && is_weights(mul->src[1])) {
            full      = mul->src[0];
            broadcast = mul->src[1];
            return true;
        }
        if (is_experts(mul->src[1]) && is_weights(mul->src[0])) {
            full      = mul->src[1];
            broadcast = mul->src[0];
            return true;
        }
        return false;
    };

    const sn_tensor * weighted     = first;
    const sn_tensor * experts      = nullptr;
    const sn_tensor * expert_scale = nullptr;
    const sn_tensor * weights      = nullptr;
    int                 mul_count    = 1;

    // Match both structural forms:
    //   (experts * expert_scale) * router_weight
    //   experts * router_weight
    // The matcher does not depend on the model or quantization type.
    if (node_idx + 1 < cgraph->n_nodes) {
        const sn_tensor * second = cgraph->nodes[node_idx + 1];
        const sn_tensor * scaled = nullptr;
        const sn_tensor * route  = nullptr;
        const sn_tensor * raw    = nullptr;
        const sn_tensor * scale  = nullptr;
        if (second->op == SN_OP_MUL && second->type == SN_TYPE_F32 && sn_is_contiguous(second) &&
                split_mul(second, scaled, route) && scaled == first && split_mul(first, raw, scale)) {
            weighted     = second;
            experts      = raw;
            expert_scale = scale;
            weights      = route;
            mul_count    = 2;
        }
    }

    if (experts == nullptr && !split_mul(first, experts, weights)) {
        return false;
    }

    const int     n_expert_used = (int) weighted->ne[1];
    const int64_t n_tokens      = weighted->ne[2] * weighted->ne[3];
    if (n_expert_used < 2 || n_expert_used > MOE_WEIGHTED_REDUCTION_MAX_EXPERTS) {
        return false;
    }

    const int node_count = 2 * n_expert_used + mul_count - 1;
    if (node_idx + node_count > cgraph->n_nodes) {
        return false;
    }

    std::vector<sn_op> ops(node_count, SN_OP_VIEW);
    ops[0] = SN_OP_MUL;
    if (mul_count == 2) {
        ops[1] = SN_OP_MUL;
    }
    std::vector<const sn_tensor *> views;
    views.reserve(n_expert_used);
    const sn_tensor * previous = nullptr;
    int n_adds = 0;
    for (int offset = mul_count; offset < node_count; ++offset) {
        const sn_tensor * candidate = cgraph->nodes[node_idx + offset];
        ops[offset] = candidate->op;

        if (candidate->op == SN_OP_VIEW) {
            const int expert = (int) views.size();
            if (expert >= n_expert_used || candidate->src[0] != weighted || candidate->view_src != weighted ||
                    candidate->type != SN_TYPE_F32 || candidate->ne[0] != weighted->ne[0] ||
                    candidate->ne[1] != n_tokens || candidate->ne[2] != 1 || candidate->ne[3] != 1 ||
                    candidate->nb[0] != weighted->nb[0] || candidate->nb[1] != weighted->nb[2] ||
                    candidate->view_offs != (size_t) expert * weighted->nb[1]) {
                return false;
            }
            views.push_back(candidate);
            continue;
        }

        if (candidate->op != SN_OP_ADD || views.size() < 2 || n_adds + 1 >= (int) views.size()) {
            return false;
        }
        const sn_tensor * lhs = n_adds == 0 ? views[0] : previous;
        const sn_tensor * rhs = views[n_adds + 1];
        if (candidate->src[0] != lhs || candidate->src[1] != rhs || candidate->type != SN_TYPE_F32) {
            return false;
        }
        previous = candidate;
        ++n_adds;
    }

    if ((int) views.size() != n_expert_used || n_adds != n_expert_used - 1 || previous == nullptr) {
        return false;
    }
    if (!sn_is_contiguous(previous) || previous->ne[0] != weighted->ne[0] ||
            previous->ne[1] != n_tokens || previous->ne[2] != 1 || previous->ne[3] != 1) {
        return false;
    }

    const int output_idx = node_idx + node_count - 1;
    if (!sn_can_fuse_subgraph(cgraph, node_idx, node_count, ops.data(), &output_idx, 1)) {
        return false;
    }

    match.experts      = experts;
    match.expert_scale = expert_scale;
    match.weights      = weights;
    match.dst          = cgraph->nodes[output_idx];
    match.node_count   = node_count;
    return true;
}


static bool sn_cuda_can_fuse(const struct sn_cgraph *                cgraph,
                               int                                       node_idx,
                               std::initializer_list<enum sn_op>       ops,
                               std::initializer_list<enum sn_unary_op> unary_ops) {
#ifndef NDEBUG
    const size_t num_unary = std::count(ops.begin(), ops.end(), SN_OP_UNARY);
    SN_ASSERT(unary_ops.size() == num_unary);
#endif

    const auto is_equal = [](const std::initializer_list<enum sn_op> & list1,
                             const std::initializer_list<enum sn_op> & list2) {
        return std::equal(list1.begin(), list1.end(), list2.begin(), list2.end());
    };

    std::initializer_list<enum sn_op> mul_mat_bias_glu_ops    = { SN_OP_MUL_MAT,    SN_OP_ADD,    SN_OP_MUL_MAT,    SN_OP_ADD,    SN_OP_GLU };
    std::initializer_list<enum sn_op> mul_mat_id_bias_glu_ops = { SN_OP_MUL_MAT_ID, SN_OP_ADD_ID, SN_OP_MUL_MAT_ID, SN_OP_ADD_ID, SN_OP_GLU };

    std::initializer_list<enum sn_op> mul_mat_id_glu_ops = { SN_OP_MUL_MAT_ID, SN_OP_MUL_MAT_ID, SN_OP_GLU };
    std::initializer_list<enum sn_op> mul_mat_glu_ops    = { SN_OP_MUL_MAT,    SN_OP_MUL_MAT,    SN_OP_GLU };

    if ((is_equal(mul_mat_bias_glu_ops, ops) || is_equal(mul_mat_id_bias_glu_ops, ops)) &&
        sn_can_fuse_subgraph(cgraph, node_idx, ops, { node_idx + 4 })) {
        const sn_tensor * ffn_gate      = cgraph->nodes[node_idx];
        const sn_tensor * ffn_gate_bias = cgraph->nodes[node_idx + 1];
        const sn_tensor * ffn_up        = cgraph->nodes[node_idx + 2];
        const sn_tensor * ffn_up_bias   = cgraph->nodes[node_idx + 3];
        const sn_tensor * glu           = cgraph->nodes[node_idx + 4];

        if (sn_cuda_should_fuse_mul_mat(ffn_up, ffn_gate, glu, ffn_up_bias, ffn_gate_bias)) {
            int out_nodes[] = { node_idx + 4 };
            return sn_cuda_check_fusion_memory_ranges(cgraph, node_idx, (int)ops.size(), out_nodes, 1);
        }
    }

    if ((is_equal(mul_mat_id_glu_ops, ops) || is_equal(mul_mat_glu_ops, ops)) &&
        sn_can_fuse_subgraph(cgraph, node_idx, ops, { node_idx + 2 })) {
        const sn_tensor * ffn_gate = cgraph->nodes[node_idx];
        const sn_tensor * ffn_up   = cgraph->nodes[node_idx + 1];
        const sn_tensor * glu      = cgraph->nodes[node_idx + 2];

        if (sn_cuda_should_fuse_mul_mat(ffn_up, ffn_gate, glu)) {
            int out_nodes[] = { node_idx + 2 };
            return sn_cuda_check_fusion_memory_ranges(cgraph, node_idx, (int)ops.size(), out_nodes, 1);
        }
    }

    std::initializer_list<enum sn_op> rms_norm_mul_rope_ops          = { SN_OP_RMS_NORM, SN_OP_MUL, SN_OP_ROPE };
    std::initializer_list<enum sn_op> rms_norm_mul_rope_set_rows_ops = { SN_OP_RMS_NORM, SN_OP_MUL, SN_OP_ROPE, SN_OP_VIEW, SN_OP_SET_ROWS };

    if (is_equal(rms_norm_mul_rope_set_rows_ops, ops) && sn_can_fuse_subgraph(cgraph, node_idx, ops, { node_idx + 4 })) {
        const sn_tensor * rms_norm = cgraph->nodes[node_idx];
        const sn_tensor * mul      = cgraph->nodes[node_idx + 1];
        const sn_tensor * rope     = cgraph->nodes[node_idx + 2];
        const sn_tensor * view     = cgraph->nodes[node_idx + 3];
        const sn_tensor * set_rows = cgraph->nodes[node_idx + 4];

        if (sn_check_edges(cgraph, node_idx, {{1, 0, 0}, {2, 0, 1}, {3, 0, 2}, {4, 0, 3}}) &&
            sn_cuda_should_fuse_rms_norm_mul_rope(rms_norm, mul, rope) &&
            sn_cuda_should_fuse_rope_set_rows(rope, view, set_rows)) {
            int out_nodes[] = { node_idx + 4 };
            return sn_cuda_check_fusion_memory_ranges(cgraph, node_idx, (int)ops.size(), out_nodes, 1);
        }
    }

    if (is_equal(rms_norm_mul_rope_ops, ops) && sn_can_fuse(cgraph, node_idx, ops)) {
        const sn_tensor * rms_norm = cgraph->nodes[node_idx];
        const sn_tensor * mul      = cgraph->nodes[node_idx + 1];
        const sn_tensor * rope     = cgraph->nodes[node_idx + 2];

        if (sn_cuda_should_fuse_rms_norm_mul_rope(rms_norm, mul, rope)) {
            int out_nodes[] = { node_idx + 2 };
            return sn_cuda_check_fusion_memory_ranges(cgraph, node_idx, (int)ops.size(), out_nodes, 1);
        }
        return false;
    }

    std::initializer_list<enum sn_op> rope_set_rows_ops = { SN_OP_ROPE, SN_OP_VIEW, SN_OP_SET_ROWS };

    if (is_equal(rope_set_rows_ops, ops) && sn_can_fuse_subgraph(cgraph, node_idx, ops, { node_idx + 2 })) {
        const sn_tensor * rope     = cgraph->nodes[node_idx];
        const sn_tensor * view     = cgraph->nodes[node_idx + 1];
        const sn_tensor * set_rows = cgraph->nodes[node_idx + 2];

        if (sn_cuda_should_fuse_rope_set_rows(rope, view, set_rows)) {
            int out_nodes[] = { node_idx + 2 };
            return sn_cuda_check_fusion_memory_ranges(cgraph, node_idx, (int)ops.size(), out_nodes, 1);
        }
    }

    // scale_out*sigmoid(scale_in*post) as the hc_post weights (qwen4exp hc_combine)
    std::initializer_list<enum sn_op> hc_post_gate_ops = { SN_OP_SCALE, SN_OP_UNARY, SN_OP_SCALE, SN_OP_DSV4_HC_POST };

    if (is_equal(hc_post_gate_ops, ops) && sn_can_fuse_subgraph(cgraph, node_idx, ops, { node_idx + 3 })) {
        const sn_tensor * scale_in  = cgraph->nodes[node_idx];
        const sn_tensor * sigmoid   = cgraph->nodes[node_idx + 1];
        const sn_tensor * scale_out = cgraph->nodes[node_idx + 2];

        // the chain must feed hc_post->src[2]; a bias on either scale is not handled
        if (sn_check_edges(cgraph, node_idx, {{1, 0, 0}, {2, 0, 1}, {3, 2, 2}}) &&
            sn_get_unary_op(sigmoid) == SN_UNARY_OP_SIGMOID &&
            sn_get_op_params_f32(scale_in, 1) == 0.0f && sn_get_op_params_f32(scale_out, 1) == 0.0f &&
            scale_in->src[0]->type == SN_TYPE_F32 && scale_out->type == SN_TYPE_F32 &&
            sn_are_same_shape(scale_in->src[0], scale_out)) {
            int out_nodes[] = { node_idx + 3 };
            return sn_cuda_check_fusion_memory_ranges(cgraph, node_idx, (int)ops.size(), out_nodes, 1);
        }
        return false;
    }

    if (!sn_can_fuse(cgraph, node_idx, ops)) {
        return false;
    }

    if ((ops.size() == 2 || ops.size() == 3) && ops.begin()[0] == SN_OP_NORM && ops.begin()[1] == SN_OP_MUL) {
        const sn_tensor * norm   = cgraph->nodes[node_idx];
        const sn_tensor * mul    = cgraph->nodes[node_idx + 1];
        const sn_tensor * weight = mul->src[0] == norm ? mul->src[1] : mul->src[0];
        if (norm->src[0]->type != SN_TYPE_F32 || norm->type != SN_TYPE_F32 || mul->type != SN_TYPE_F32 ||
            weight->type != SN_TYPE_F32 || !sn_is_vector(weight) || weight->ne[0] != norm->ne[0] ||
            !sn_is_contiguous(weight)) {
            return false;
        }
        if (ops.size() == 3) {
            const sn_tensor * add  = cgraph->nodes[node_idx + 2];
            const sn_tensor * bias = add->src[0] == mul ? add->src[1] : add->src[0];
            if (ops.begin()[2] != SN_OP_ADD || add->type != SN_TYPE_F32 || bias->type != SN_TYPE_F32 ||
                !sn_is_vector(bias) || bias->ne[0] != norm->ne[0] || !sn_is_contiguous(bias)) {
                return false;
            }
        }
        return true;
    }

    if ((ops.size() == 2 || ops.size() == 3) && ops.begin()[0] == SN_OP_RMS_NORM && ops.begin()[1] == SN_OP_MUL) {
        const sn_tensor *rms_norm = cgraph->nodes[node_idx];
        const sn_tensor *mul      = cgraph->nodes[node_idx+1];
        const sn_tensor *add      = nullptr;

        if (ops.size() == 3 && ops.begin()[2] == SN_OP_ADD) {
            add = cgraph->nodes[node_idx+2];
        }

        // the mul operand is a norm weight, which model files store as F32;
        // the add operand is an F32 bias or a residual with the type of x
        const sn_type type = rms_norm->type;
        if ((type != SN_TYPE_F32 && type != SN_TYPE_BF16) || rms_norm->src[0]->type != type) {
            return false;
        }

        const sn_tensor * mul_src = mul->src[0] == rms_norm ? mul->src[1] : mul->src[0];
        if (mul_src->type != SN_TYPE_F32 || mul->type != type) {
            return false;
        }

        if (add) {
            const sn_tensor * add_src = add->src[0] == mul ? add->src[1] : add->src[0];
            if ((add_src->type != SN_TYPE_F32 && add_src->type != type) || add->type != type) {
                return false;
            }
        }

        //if rms norm is the B operand, then we don't handle broadcast
        if (rms_norm == mul->src[1] && !sn_are_same_shape(mul->src[0], rms_norm)) {
            return false;
        }

        //rms_norm kernel assumes contiguous rows
        if (!sn_is_contiguous_rows(mul->src[0]) || !sn_is_contiguous_rows(mul->src[1])) {
            return false;
        }

        if (add && (!sn_is_contiguous(add->src[0]) || !sn_is_contiguous_rows(add->src[1]))) {
            return false;
        }

        return true;
    }

    if (ops.size() == 2 && ops.begin()[0] == SN_OP_RMS_NORM && ops.begin()[1] == SN_OP_SCALE) {
        const sn_tensor * rms_norm = cgraph->nodes[node_idx];
        const sn_tensor * scale    = cgraph->nodes[node_idx+1];

        if (rms_norm->src[0]->type != SN_TYPE_F32 || rms_norm->type != SN_TYPE_F32) {
            return false;
        }

        float bias;
        memcpy(&bias, (const float *) scale->op_params + 1, sizeof(float));

        return bias == 0.0f && scale->type == SN_TYPE_F32;
    }

    if (ops.size() == 2 && ops.begin()[0] == SN_OP_SSM_CONV && ops.begin()[1] == SN_OP_UNARY
     && unary_ops.size() == 1 && unary_ops.begin()[0] == SN_UNARY_OP_SILU) {
        const sn_tensor * ssm_conv = cgraph->nodes[node_idx];
        const sn_tensor * silu     = cgraph->nodes[node_idx+1];
        if (sn_get_unary_op(silu) != unary_ops.begin()[0]) {
            return false;
        }

        if (ssm_conv->type != SN_TYPE_F32 || silu->type != SN_TYPE_F32) {
            return false;
        }

        return true;
    }

    if (ops.size() == 3 && ops.begin()[0] == SN_OP_SSM_CONV && ops.begin()[1] == SN_OP_ADD
     && ops.begin()[2] == SN_OP_UNARY && unary_ops.size() == 1 && unary_ops.begin()[0] == SN_UNARY_OP_SILU) {
        const sn_tensor * ssm_conv = cgraph->nodes[node_idx];
        const sn_tensor * add      = cgraph->nodes[node_idx+1];
        const sn_tensor * silu     = cgraph->nodes[node_idx+2];
        if (sn_get_unary_op(silu) != unary_ops.begin()[0]) {
            return false;
        }

        if (ssm_conv->type != SN_TYPE_F32 || add->type != SN_TYPE_F32 || silu->type != SN_TYPE_F32) {
            return false;
        }

        // ADD must consume ssm_conv's output and broadcast a 1-D channel-wise bias.
        const sn_tensor * bias = (add->src[0] == ssm_conv) ? add->src[1] : add->src[0];
        if (bias->type != SN_TYPE_F32 || !sn_is_contiguous(bias)) {
            return false;
        }
        if (sn_nelements(bias) != ssm_conv->ne[0] || bias->ne[0] != ssm_conv->ne[0]) {
            return false;
        }

        return true;
    }

    if (ops.size() == 2 && ops.begin()[0] == SN_OP_UNARY && ops.begin()[1] == SN_OP_MUL
     && unary_ops.size() == 1 && (unary_ops.begin()[0] == SN_UNARY_OP_SILU || unary_ops.begin()[0] == SN_UNARY_OP_SIGMOID || unary_ops.begin()[0] == SN_UNARY_OP_SOFTPLUS)) {
        const sn_tensor * unary = cgraph->nodes[node_idx];
        const sn_tensor * mul   = cgraph->nodes[node_idx+1];

        if (sn_get_unary_op(unary) != unary_ops.begin()[0]) {
            return false;
        }

        if (unary->type != SN_TYPE_F32 && unary->type != SN_TYPE_F16 && unary->type != SN_TYPE_BF16) {
            return false;
        }

        if (unary->type != mul->type) {
            return false;
        }

        const sn_tensor * other = (mul->src[0] == unary) ? mul->src[1] : mul->src[0];
        if (other->type != unary->type) {
            return false;
        }
        if (!sn_is_contiguous_1(other) || !sn_is_contiguous_1(unary->src[0]) || !sn_are_same_shape(other, unary)) {
            return false;
        }

        return true;
    }

    if (ops.size() == 2 && ops.begin()[0] == SN_OP_UNARY && ops.begin()[1] == SN_OP_SQR
     && unary_ops.size() == 1 && unary_ops.begin()[0] == SN_UNARY_OP_RELU) {
        const sn_tensor * unary = cgraph->nodes[node_idx];
        const sn_tensor * sqr   = cgraph->nodes[node_idx+1];

        if (sn_get_unary_op(unary) != SN_UNARY_OP_RELU) {
            return false;
        }

        if (unary->type != SN_TYPE_F32 && unary->type != SN_TYPE_F16) {
            return false;
        }

        if (unary->type != sqr->type) {
            return false;
        }

        if (!sn_is_contiguous(unary->src[0])) {
            return false;
        }

        return true;
    }

    if (ops.size() == 3 && ops.begin()[0] == SN_OP_SCALE && ops.begin()[1] == SN_OP_UNARY && ops.begin()[2] == SN_OP_SCALE
     && unary_ops.size() == 1 && unary_ops.begin()[0] == SN_UNARY_OP_TANH) {
        const sn_tensor *scale  = cgraph->nodes[node_idx];
        const sn_tensor *tanh   = cgraph->nodes[node_idx+1];
        const sn_tensor *scale2 = cgraph->nodes[node_idx+2];

        // the fused softcap kernel is F32 only
        if (scale->src[0]->type != SN_TYPE_F32 || scale->type != SN_TYPE_F32) {
            return false;
        }

        // TODO: make the fused softcap kernel stride aware, it reads src and writes dst as dense
        if (!sn_is_contiguous(scale->src[0]) || !sn_is_contiguous(scale2)) {
            return false;
        }

        if (sn_get_unary_op(tanh) != SN_UNARY_OP_TANH) {
            return false;
        }

        // Check for bias
        if (sn_get_op_params_f32(scale, 1) != 0.0f || sn_get_op_params_f32(scale2, 1) != 0.0f) {
            return false;
        }

        return true;
    }

    return false;
}

// try and fuse nodes and return the number of nodes to skip
static int sn_cuda_try_fuse(sn_backend_cuda_context * cuda_ctx, sn_cgraph * cgraph, int i) {

    if (sn_cuda_fusion_disabled()) {
        return 0;
    }

    sn_tensor * node = cgraph->nodes[i];

    if (node->op == SN_OP_MUL_MAT_ID && cuda_ctx->stream_context().concurrent_events.empty() &&
            sn_cuda_match_shared_expert(cgraph, i, i + 3) &&
            sn_cuda_should_fuse_mul_mat_vec_q(cgraph->nodes[i + 2]->src[1])) {
        const int outputs[] = { i + 2, i + 5 };
        if (sn_cuda_check_fusion_memory_ranges(cgraph, i, 6, outputs, 2)) {
            sn_tensor * routed = cgraph->nodes[i + 2];
            sn_tensor * shared = cgraph->nodes[i + 5];
            const sn_tensor * up = routed->src[1];
            sn_cuda_mm_fusion_args_host fusion{};
            fusion.gate = routed->src[0]->src[0];
            fusion.glu_op = sn_get_glu_op(routed);
            fusion.glu_limit = sn_get_op_params_f32(routed, 3);
            fusion.shared_up = shared->src[1]->src[0];
            fusion.shared_gate = shared->src[0]->src[0];
            fusion.shared_dst = shared;
            sn_cuda_mul_mat_vec_q(*cuda_ctx, up->src[0], up->src[1], up->src[2], routed, &fusion);
            return 5;
        }
    }

    if (node->op == SN_OP_MUL) {
        sn_cuda_moe_weighted_reduction_match match;
        if (sn_cuda_match_moe_weighted_reduction(cgraph, i, match)) {
            const int output_idx = i + match.node_count - 1;
            if (sn_cuda_check_fusion_memory_ranges(cgraph, i, match.node_count, &output_idx, 1)) {
                sn_cuda_op_moe_weighted_reduction(
                    *cuda_ctx, match.experts, match.expert_scale, match.weights, match.dst);
                return match.node_count - 1;
            }
        }
    }

    // gated_delta_net -> cpy: scatter recurrent-state snapshots into the cache
    if (node->op == SN_OP_GATED_DELTA_NET) {
        sn_cuda_gated_delta_net_fused_cache fused_state_cpy;
        const int nodes_to_skip = sn_cuda_try_gdn_cache_fusion(cgraph, i, fused_state_cpy);
        if (nodes_to_skip > 0) {
#ifdef SN_CUDA_DEBUG
            SN_LOG_INFO("%s: fused gated_delta_net snapshot copies for %s (skipped %d nodes)\n",
                          __func__, node->name, nodes_to_skip);
#endif
            sn_cuda_op_gated_delta_net_fused_cache(*cuda_ctx, node, fused_state_cpy);
            return nodes_to_skip;
        }
    }

    // ssm_scan -> cpy: scatter recurrent-state snapshots into the cache
    if (node->op == SN_OP_SSM_SCAN) {
        sn_cuda_ssm_scan_fused_cache fused_state_cpy;
        const int nodes_to_skip = sn_cuda_try_ssm_scan_cache_fusion(cgraph, i, fused_state_cpy);
        if (nodes_to_skip > 0) {
#ifdef SN_CUDA_DEBUG
            SN_LOG_INFO("%s: fused ssm_scan snapshot copies for %s (skipped %d nodes)\n",
                          __func__, node->name, nodes_to_skip);
#endif
            sn_cuda_op_ssm_scan_fused_cache(*cuda_ctx, node, fused_state_cpy);
            return nodes_to_skip;
        }
    }

    //topk-moe
    if (cgraph->nodes[i]->op == SN_OP_UNARY || cgraph->nodes[i]->op == SN_OP_SOFT_MAX ||
            cgraph->nodes[i]->op == SN_OP_ARGSORT) {
        sn_cuda_topk_moe_args args;
        const bool              can_fuse = sn_cuda_topk_moe_fusion(cgraph, i, args);
        std::vector<sn_op>    ops;
        ops.reserve(13);  // max ops; avoids gcc -Wstringop-overflow false positive

        if (can_fuse) {
            const sn_tensor * logits  = node->src[0];
            sn_tensor *       weights = nullptr;
            sn_tensor *       ids     = nullptr;
            const sn_tensor * bias    = nullptr;
            const sn_tensor * clamp   = nullptr;
            const sn_tensor * scale   = nullptr;

            if (!args.delayed_softmax) {
                int out_nodes[2];  // nodes which can't be elided

                if (args.sigmoid) {
                    ops.insert(ops.end(), { SN_OP_UNARY });
                } else if (args.sqrt_softplus) {
                    ops.insert(ops.end(), { SN_OP_UNARY, SN_OP_SQRT });
                } else {
                    ops.insert(ops.end(), { SN_OP_SOFT_MAX });
                }
                ops.push_back(SN_OP_RESHAPE);
                if (args.prob_bias) {
                    ops.push_back(SN_OP_ADD);
                    bias = cgraph->nodes[i + ops.size() - 1]->src[1];
                }
                if (args.n_groups > 0) {
                    for (const auto & p : topk_moe_group_pattern) {
                        ops.push_back(p.op);
                    }
                }
                ops.insert(ops.end(), { SN_OP_ARGSORT, SN_OP_VIEW, SN_OP_GET_ROWS });
                out_nodes[0] = i + ops.size() - 2;
                ids = cgraph->nodes[out_nodes[0]];

                if (args.norm) {
                    ops.insert(ops.end(),
                               { SN_OP_RESHAPE, SN_OP_SUM_ROWS, SN_OP_CLAMP, SN_OP_DIV, SN_OP_RESHAPE });
                    clamp = cgraph->nodes[i + ops.size() - 3];
                }
                if (args.scale) {
                    ops.insert(ops.end(), { SN_OP_SCALE });
                    scale = cgraph->nodes[i + ops.size() - 1];
                }

                weights      = cgraph->nodes[i + ops.size() - 1];
                out_nodes[1] = i + ops.size() - 1;

                if (sn_can_fuse_subgraph(cgraph, i, ops.size(), ops.data(), out_nodes, 2) &&
                        sn_cuda_should_use_topk_moe(node, logits, weights, ids) &&
                        sn_cuda_check_fusion_memory_ranges(cgraph, i, ops.size(), out_nodes, 2, /*is_topk_moe=*/true)) {
                    sn_cuda_op_topk_moe(*cuda_ctx, logits, weights, ids, clamp, scale, bias, args);
                    return ops.size() - 1;
                }
            } else if (!args.norm && !args.prob_bias) {
                //special case gpt-oss, no norm, no bias.
                ops.insert(ops.end(), { SN_OP_ARGSORT, SN_OP_VIEW, SN_OP_GET_ROWS, SN_OP_RESHAPE,
                                        SN_OP_SOFT_MAX, SN_OP_RESHAPE });
                weights                     = cgraph->nodes[i + 5];
                ids                         = cgraph->nodes[i + 1];
                const sn_tensor * softmax = cgraph->nodes[i + 4];

                int out_nodes[2] = { i + 1, i + 5 };
                if (sn_can_fuse_subgraph(cgraph, i, ops.size(), ops.data(), out_nodes, 2) &&
                        sn_cuda_should_use_topk_moe(softmax, logits, weights, ids) &&
                        sn_cuda_check_fusion_memory_ranges(cgraph, i, ops.size(), out_nodes, 2, /*is_topk_moe=*/true)) {
                    sn_cuda_op_topk_moe(*cuda_ctx, logits, weights, ids, clamp, scale, bias, args);
                    return ops.size() - 1;
                }
            }
        }
    }

    //RoPE + view + set-rows
    if (sn_cuda_can_fuse(cgraph, i, { SN_OP_ROPE, SN_OP_VIEW, SN_OP_SET_ROWS }, {})) {
        sn_tensor * rope     = cgraph->nodes[i];
        sn_tensor * set_rows = cgraph->nodes[i + 2];

        sn_cuda_op_rope_fused(*cuda_ctx, rope, set_rows);
        return 2;
    }

    // Snake activation: y = x + sin(a*x)^2 * inv_b
    // Naive 5-op decomposition emitted by frontends: mul -> sin -> sqr -> mul -> add
    if (sn_can_fuse_subgraph(cgraph, i,
            { SN_OP_MUL, SN_OP_SIN, SN_OP_SQR, SN_OP_MUL, SN_OP_ADD },
            { i + 4 })) {
        const sn_tensor * mul0 = cgraph->nodes[i];
        const sn_tensor * sqr  = cgraph->nodes[i + 2];
        const sn_tensor * mul1 = cgraph->nodes[i + 3];
        sn_tensor *       add  = cgraph->nodes[i + 4];

        // x carries the full activation shape, a is the broadcast operand
        const sn_tensor * x = sn_are_same_shape(mul0, mul0->src[0]) ? mul0->src[0] : mul0->src[1];
        const sn_tensor * a = (x == mul0->src[0]) ? mul0->src[1] : mul0->src[0];

        // mul1 reads sqr and inv_b in either operand order
        const sn_tensor * inv_b = (mul1->src[0] == sqr) ? mul1->src[1] : mul1->src[0];

        // closure check: the trailing add must read the same x as the leading mul
        const sn_tensor * x_in_add = (add->src[0] == mul1) ? add->src[1] : add->src[0];

        // Kernel iterates over total = T * C, so x and add must be 2D and
        // a / inv_b must collapse to [1, C, 1, 1]. Higher dims are not handled.
        const bool dim_ok   = (x->ne[2]   == 1 && x->ne[3]   == 1) &&
                              (add->ne[2] == 1 && add->ne[3] == 1) &&
                              (a->ne[2]   == 1 && a->ne[3]   == 1);
        const bool shape_ok = sn_are_same_shape(a, inv_b) && a->ne[0] == 1 && a->ne[1] == x->ne[1];

        // x is in the supported whitelist and every chain intermediate shares
        // x's type. launch_snake reads a and inv_b as const float *, so they
        // stay F32.
        const sn_tensor * sin1 = cgraph->nodes[i + 1];
        const bool types_ok = (x->type == SN_TYPE_F32 || x->type == SN_TYPE_F16 || x->type == SN_TYPE_BF16) &&
                              (a->type    == SN_TYPE_F32) && (inv_b->type == SN_TYPE_F32) &&
                              (mul0->type == x->type) && (sin1->type  == x->type) &&
                              (sqr->type  == x->type) && (mul1->type  == x->type) &&
                              (add->type  == x->type);

        // kernel reads x[idx] and a[c] / inv_b[c] linearly, so every operand is contiguous
        const bool contig_ok = sn_is_contiguous(x) && sn_is_contiguous(add) &&
                               sn_is_contiguous(a) && sn_is_contiguous(inv_b);

        if (types_ok && shape_ok && dim_ok && contig_ok && x_in_add == x) {
            sn_cuda_op_snake_fused(*cuda_ctx, x, a, inv_b, add);
            return 4;
        }
    }

    // multi-(add or mul)
    if (node->op == SN_OP_ADD || node->op == SN_OP_MUL) {
        int     n_fuse = 0;
        sn_op ops[8];
        std::fill(ops, ops + 8, node->op);

        for (; n_fuse <= 6; ++n_fuse) {
            if (!sn_can_fuse(cgraph, i + n_fuse, ops + n_fuse, 2)) {
                break;
            }
            if (cgraph->nodes[i + n_fuse] != cgraph->nodes[i + n_fuse + 1]->src[0]) {
                break;
            }
            if (!sn_are_same_layout(cgraph->nodes[i + n_fuse]->src[1], cgraph->nodes[i + n_fuse + 1]->src[1])) {
                break;
            }
        }

        n_fuse++;

        if (n_fuse > 1) {
            sn_tensor fused_node;
            memcpy(&fused_node, node, sizeof(sn_tensor));
            for (int j = 0; j < n_fuse - 1; ++j) {
                fused_node.src[j + 2] = cgraph->nodes[i + j + 1]->src[1];
            }
            fused_node.data = cgraph->nodes[i + n_fuse - 1]->data;
            if (node->op == SN_OP_ADD) {
                sn_cuda_op_fused_add(*cuda_ctx, &fused_node, n_fuse);
            } else {
                sn_cuda_op_fused_mul(*cuda_ctx, &fused_node, n_fuse);
            }
            return n_fuse - 1;
        }
    }

    bool fused_mul_mat_vec = false;
    int  fused_node_count  = 0;

    auto get_bias_tensor = [](const sn_tensor * bias_node, const sn_tensor * mul_node, sn_op op_bias) -> const sn_tensor * {
        if (op_bias == SN_OP_ADD) {
            if (bias_node->src[0] == mul_node) {
                return bias_node->src[1];
            }
            if (bias_node->src[1] == mul_node) {
                return bias_node->src[0];
            }
            return nullptr;
        }
        SN_ASSERT(op_bias == SN_OP_ADD_ID);
        SN_ASSERT(bias_node->src[0] == mul_node);
        return bias_node->src[1];
    };

    // gate + glu + up, with optional scale/bias on both lanes.
    for (sn_op op : { SN_OP_MUL_MAT, SN_OP_MUL_MAT_ID }) {
        const sn_op bias_op = op == SN_OP_MUL_MAT ? SN_OP_ADD : SN_OP_ADD_ID;

        if (op == SN_OP_MUL_MAT) {
            for (const bool with_bias : { false, true }) {
                const int gate_idx       = i;
                const int gate_scale_idx = i + 1;
                const int gate_bias_idx  = with_bias ? i + 2 : -1;
                const int up_idx         = with_bias ? i + 3 : i + 2;
                const int up_scale_idx   = up_idx + 1;
                const int up_bias_idx    = with_bias ? up_idx + 2 : -1;
                const int glu_idx        = with_bias ? up_idx + 3 : up_idx + 2;

                const int out_nodes[] = { glu_idx };
                sn_op ops[7];
                if (with_bias) {
                    ops[0] = op;
                    ops[1] = SN_OP_MUL;
                    ops[2] = bias_op;
                    ops[3] = op;
                    ops[4] = SN_OP_MUL;
                    ops[5] = bias_op;
                    ops[6] = SN_OP_GLU;
                } else {
                    ops[0] = op;
                    ops[1] = SN_OP_MUL;
                    ops[2] = op;
                    ops[3] = SN_OP_MUL;
                    ops[4] = SN_OP_GLU;
                }
                const int n_ops = with_bias ? 7 : 5;

                if (!sn_can_fuse_subgraph(cgraph, i, n_ops, ops, out_nodes, 1) ||
                        !sn_cuda_check_fusion_memory_ranges(cgraph, i, n_ops, out_nodes, 1)) {
                    continue;
                }

                sn_tensor * gate_n       = cgraph->nodes[gate_idx];
                sn_tensor * gate_scale_n = cgraph->nodes[gate_scale_idx];
                sn_tensor * gate_out_n   = with_bias ? cgraph->nodes[gate_bias_idx] : gate_scale_n;
                sn_tensor * up_n         = cgraph->nodes[up_idx];
                sn_tensor * up_scale_n   = cgraph->nodes[up_scale_idx];
                sn_tensor * up_out_n     = with_bias ? cgraph->nodes[up_bias_idx] : up_scale_n;
                const sn_tensor * glu = cgraph->nodes[glu_idx];

                if (!sn_cuda_should_fuse_mul_mat(up_n, gate_n, glu,
                        with_bias ? up_out_n : nullptr, with_bias ? gate_out_n : nullptr, up_scale_n, gate_scale_n)) {
                    continue;
                }

                const sn_tensor * gate_scale = sn_cuda_get_mul_mat_scale(gate_scale_n, gate_n);
                const sn_tensor * up_scale   = sn_cuda_get_mul_mat_scale(up_scale_n, up_n);
                if (!gate_scale || !up_scale) {
                    continue;
                }

                const sn_tensor * up_bias   = with_bias ? get_bias_tensor(up_out_n, up_scale_n, bias_op) : nullptr;
                const sn_tensor * gate_bias = with_bias ? get_bias_tensor(gate_out_n, gate_scale_n, bias_op) : nullptr;
                if (with_bias && (!sn_are_same_shape(gate_out_n->src[0], gate_out_n->src[1]) ||
                        !sn_are_same_shape(up_out_n->src[0], up_out_n->src[1]))) {
                    continue;
                }

                const sn_tensor * src0 = up_n->src[0];
                const sn_tensor * src1 = up_n->src[1];
                const sn_tensor * ids  = up_n->src[2];

                sn_cuda_mm_fusion_args_host fusion_data{};
                fusion_data.gate       = gate_n->src[0];
                fusion_data.x_bias     = up_bias;
                fusion_data.gate_bias  = gate_bias;
                fusion_data.x_scale    = up_scale;
                fusion_data.gate_scale = gate_scale;
                fusion_data.glu_op     = sn_get_glu_op(glu);
                fusion_data.glu_limit  = sn_get_op_params_f32(glu, 3);

                if (sn_cuda_should_fuse_mul_mat_vec_f(up_n, gate_n)) {
                    sn_cuda_mul_mat_vec_f(*cuda_ctx, src0, src1, ids, cgraph->nodes[glu_idx], &fusion_data);
                    fused_mul_mat_vec = true;
                    fused_node_count  = n_ops;
                    break;
                }

                if (sn_cuda_should_fuse_mul_mat_vec_q(up_n)) {
                    sn_cuda_mul_mat_vec_q(*cuda_ctx, src0, src1, ids, cgraph->nodes[glu_idx], &fusion_data);
                    fused_mul_mat_vec = true;
                    fused_node_count  = n_ops;
                    break;
                }

                if (!with_bias && sn_cuda_should_fuse_mul_mat_q(up_n, gate_n, glu, up_scale_n, gate_scale_n)) {
                    fusion_data.prec_src1 = sn_prec_get_src(up_n, 1);
                    sn_cuda_mul_mat_q(*cuda_ctx, src0, src1, ids, cgraph->nodes[glu_idx], &fusion_data);
                    fused_mul_mat_vec = true;
                    fused_node_count  = n_ops;
                    break;
                }
            }

            if (fused_mul_mat_vec) {
                break;
            }
        } else {
            for (const bool with_bias : { false, true }) {
                const int gate_idx       = i;
                const int gate_scale_idx = i + 4;
                const int gate_bias_idx  = with_bias ? i + 5 : -1;
                const int up_idx         = with_bias ? i + 6 : i + 5;
                const int up_scale_idx   = up_idx + 4;
                const int up_bias_idx    = with_bias ? up_idx + 5 : -1;
                const int glu_idx        = with_bias ? up_idx + 6 : up_idx + 5;

                const int out_nodes[] = { glu_idx };
                sn_op ops[13];
                if (with_bias) {
                    ops[0]  = op;
                    ops[1]  = SN_OP_RESHAPE;
                    ops[2]  = SN_OP_REPEAT;
                    ops[3]  = SN_OP_GET_ROWS;
                    ops[4]  = SN_OP_MUL;
                    ops[5]  = bias_op;
                    ops[6]  = op;
                    ops[7]  = SN_OP_RESHAPE;
                    ops[8]  = SN_OP_REPEAT;
                    ops[9]  = SN_OP_GET_ROWS;
                    ops[10] = SN_OP_MUL;
                    ops[11] = bias_op;
                    ops[12] = SN_OP_GLU;
                } else {
                    ops[0]  = op;
                    ops[1]  = SN_OP_RESHAPE;
                    ops[2]  = SN_OP_REPEAT;
                    ops[3]  = SN_OP_GET_ROWS;
                    ops[4]  = SN_OP_MUL;
                    ops[5]  = op;
                    ops[6]  = SN_OP_RESHAPE;
                    ops[7]  = SN_OP_REPEAT;
                    ops[8]  = SN_OP_GET_ROWS;
                    ops[9]  = SN_OP_MUL;
                    ops[10] = SN_OP_GLU;
                }
                const int n_ops = with_bias ? 13 : 11;

                if (!sn_can_fuse_subgraph(cgraph, i, n_ops, ops, out_nodes, 1) ||
                        !sn_cuda_check_fusion_memory_ranges(cgraph, i, n_ops, out_nodes, 1)) {
                    continue;
                }

                sn_tensor * gate_n       = cgraph->nodes[gate_idx];
                sn_tensor * gate_scale_n = cgraph->nodes[gate_scale_idx];
                sn_tensor * gate_out_n   = with_bias ? cgraph->nodes[gate_bias_idx] : gate_scale_n;
                sn_tensor * up_n         = cgraph->nodes[up_idx];
                sn_tensor * up_scale_n   = cgraph->nodes[up_scale_idx];
                sn_tensor * up_out_n     = with_bias ? cgraph->nodes[up_bias_idx] : up_scale_n;
                const sn_tensor * glu = cgraph->nodes[glu_idx];

                if (!sn_cuda_should_fuse_mul_mat(up_n, gate_n, glu,
                        with_bias ? up_out_n : nullptr, with_bias ? gate_out_n : nullptr, up_scale_n, gate_scale_n)) {
                    continue;
                }

                const sn_tensor * gate_scale = sn_cuda_get_mul_mat_id_scale(cgraph->nodes[gate_idx + 1], cgraph->nodes[gate_idx + 2],
                        cgraph->nodes[gate_idx + 3], gate_scale_n, gate_n);
                const sn_tensor * up_scale = sn_cuda_get_mul_mat_id_scale(cgraph->nodes[up_idx + 1], cgraph->nodes[up_idx + 2],
                        cgraph->nodes[up_idx + 3], up_scale_n, up_n);
                if (!gate_scale || !up_scale) {
                    continue;
                }

                const sn_tensor * up_bias   = with_bias ? get_bias_tensor(up_out_n, up_scale_n, bias_op) : nullptr;
                const sn_tensor * gate_bias = with_bias ? get_bias_tensor(gate_out_n, gate_scale_n, bias_op) : nullptr;

                const sn_tensor * src0 = up_n->src[0];
                const sn_tensor * src1 = up_n->src[1];
                const sn_tensor * ids  = up_n->src[2];

                sn_cuda_mm_fusion_args_host fusion_data{};
                fusion_data.gate       = gate_n->src[0];
                fusion_data.x_bias     = up_bias;
                fusion_data.gate_bias  = gate_bias;
                fusion_data.x_scale    = up_scale;
                fusion_data.gate_scale = gate_scale;
                fusion_data.glu_op     = sn_get_glu_op(glu);
                fusion_data.glu_limit  = sn_get_op_params_f32(glu, 3);

                if (sn_cuda_should_fuse_mul_mat_vec_f(up_n, gate_n)) {
                    sn_cuda_mul_mat_vec_f(*cuda_ctx, src0, src1, ids, cgraph->nodes[glu_idx], &fusion_data);
                    fused_mul_mat_vec = true;
                    fused_node_count  = n_ops;
                    break;
                }

                if (sn_cuda_should_fuse_mul_mat_vec_q(up_n)) {
                    sn_cuda_mul_mat_vec_q(*cuda_ctx, src0, src1, ids, cgraph->nodes[glu_idx], &fusion_data);
                    fused_mul_mat_vec = true;
                    fused_node_count  = n_ops;
                    break;
                }

                if (!with_bias && sn_cuda_should_fuse_mul_mat_q(up_n, gate_n, glu, up_scale_n, gate_scale_n)) {
                    fusion_data.prec_src1 = sn_prec_get_src(up_n, 1);
                    sn_cuda_mul_mat_q(*cuda_ctx, src0, src1, ids, cgraph->nodes[glu_idx], &fusion_data);
                    fused_mul_mat_vec = true;
                    fused_node_count  = n_ops;
                    break;
                }
            }

            if (fused_mul_mat_vec) {
                break;
            }
        }

        if (sn_cuda_can_fuse(cgraph, i, { op, bias_op, op, bias_op, SN_OP_GLU }, {})) {
            sn_tensor * glu         = cgraph->nodes[i + 4];
            sn_tensor * gate_bias_n = glu->src[0];
            sn_tensor * up_bias_n   = glu->src[1];

            //we don't assume the order for {gate, up}. Instead infer it from the bias tensor
            sn_tensor * gate_n = nullptr;
            sn_tensor * up_n   = nullptr;

            if (gate_bias_n->src[0] == cgraph->nodes[i] || gate_bias_n->src[1] == cgraph->nodes[i]) {
                gate_n = cgraph->nodes[i];
                up_n   = cgraph->nodes[i + 2];
            } else if (gate_bias_n->src[0] == cgraph->nodes[i + 2] || gate_bias_n->src[1] == cgraph->nodes[i + 2]) {
                gate_n = cgraph->nodes[i + 2];
                up_n   = cgraph->nodes[i];
            } else {
                continue;
            }

            const sn_tensor * up_bias_tensor   = get_bias_tensor(up_bias_n, up_n, bias_op);
            const sn_tensor * gate_bias_tensor = get_bias_tensor(gate_bias_n, gate_n, bias_op);

            if (!up_bias_tensor || !gate_bias_tensor) {
                continue;
            }

            // we don't support repeating adds
            if (bias_op == SN_OP_ADD && (!sn_are_same_shape(gate_bias_n->src[0], gate_bias_n->src[1]) ||
                                           !sn_are_same_shape(up_bias_n->src[0], up_bias_n->src[1]))) {
                continue;
            }

            const sn_tensor * src0 = up_n->src[0];
            const sn_tensor * src1 = up_n->src[1];
            const sn_tensor * ids  = up_n->src[2];

            if (sn_cuda_should_fuse_mul_mat_vec_f(up_n, gate_n)) {
                sn_cuda_mm_fusion_args_host fusion_data{};
                fusion_data.gate      = gate_n->src[0];
                fusion_data.x_bias    = up_bias_tensor;
                fusion_data.gate_bias = gate_bias_tensor;
                fusion_data.glu_op    = sn_get_glu_op(glu);
                fusion_data.glu_limit = sn_get_op_params_f32(glu, 3);

                sn_cuda_mul_mat_vec_f(*cuda_ctx, src0, src1, ids, glu, &fusion_data);
                fused_mul_mat_vec = true;
                fused_node_count  = 5;
                break;
            }

            if (sn_cuda_should_fuse_mul_mat_vec_q(up_n)) {
                sn_cuda_mm_fusion_args_host fusion_data{};
                fusion_data.gate      = gate_n->src[0];
                fusion_data.x_bias    = up_bias_tensor;
                fusion_data.gate_bias = gate_bias_tensor;
                fusion_data.glu_op    = sn_get_glu_op(glu);
                fusion_data.glu_limit = sn_get_op_params_f32(glu, 3);

                sn_cuda_mul_mat_vec_q(*cuda_ctx, src0, src1, ids, glu, &fusion_data);
                fused_mul_mat_vec = true;
                fused_node_count  = 5;
                break;
            }
        } else if (sn_cuda_can_fuse(cgraph, i, { op, op, SN_OP_GLU }, {})) {
            sn_tensor * glu  = cgraph->nodes[i + 2];
            sn_tensor * gate = glu->src[0];
            sn_tensor * up   = glu->src[1];

            bool ok = (gate == cgraph->nodes[i] && up == cgraph->nodes[i + 1]) ||
                      (gate == cgraph->nodes[i + 1] && up == cgraph->nodes[i]);

            if (!ok) {
                continue;
            }

            const sn_tensor * src0 = up->src[0];
            const sn_tensor * src1 = up->src[1];
            const sn_tensor * ids  = up->src[2];

            if (sn_cuda_should_fuse_mul_mat_vec_f(up, gate)) {
                sn_cuda_mm_fusion_args_host fusion_data{};
                fusion_data.gate      = gate->src[0];
                fusion_data.glu_op    = sn_get_glu_op(glu);
                fusion_data.glu_limit = sn_get_op_params_f32(glu, 3);

                sn_cuda_mul_mat_vec_f(*cuda_ctx, src0, src1, ids, glu, &fusion_data);
                fused_mul_mat_vec = true;
                fused_node_count  = 3;
                break;
            }

            if (sn_cuda_should_fuse_mul_mat_vec_q(up)) {
                sn_cuda_mm_fusion_args_host fusion_data{};
                fusion_data.gate      = gate->src[0];
                fusion_data.glu_op    = sn_get_glu_op(glu);
                fusion_data.glu_limit = sn_get_op_params_f32(glu, 3);

                sn_cuda_mul_mat_vec_q(*cuda_ctx, src0, src1, ids, glu, &fusion_data);
                fused_mul_mat_vec = true;
                fused_node_count  = 3;
                break;
            }

            if (sn_cuda_should_fuse_mul_mat_q(up, gate, glu)) {
                sn_cuda_mm_fusion_args_host fusion_data{};
                fusion_data.gate      = gate->src[0];
                fusion_data.glu_op    = sn_get_glu_op(glu);
                fusion_data.glu_limit = sn_get_op_params_f32(glu, 3);
                fusion_data.prec_src1 = sn_prec_get_src(up, 1);

                sn_cuda_mul_mat_q(*cuda_ctx, src0, src1, ids, glu, &fusion_data);
                fused_mul_mat_vec = true;
                fused_node_count  = 3;
                break;
            }
        }
    }

    if (fused_mul_mat_vec) {
        return fused_node_count - 1;
    }

    fused_mul_mat_vec = false;
    fused_node_count  = 0;

    // mul_mat + scale + optional bias
    for (sn_op op : { SN_OP_MUL_MAT, SN_OP_MUL_MAT_ID }) {
        const sn_op bias_op = op == SN_OP_MUL_MAT ? SN_OP_ADD : SN_OP_ADD_ID;

        for (const bool with_bias : { false, true }) {
            const int n_ops = op == SN_OP_MUL_MAT ? (with_bias ? 3 : 2) : (with_bias ? 6 : 5);
            const int out_nodes[] = { i + n_ops - 1 };
            sn_op ops[6];
            if (op == SN_OP_MUL_MAT) {
                if (with_bias) {
                    ops[0] = op;
                    ops[1] = SN_OP_MUL;
                    ops[2] = bias_op;
                } else {
                    ops[0] = op;
                    ops[1] = SN_OP_MUL;
                }
            } else {
                if (with_bias) {
                    ops[0] = op;
                    ops[1] = SN_OP_RESHAPE;
                    ops[2] = SN_OP_REPEAT;
                    ops[3] = SN_OP_GET_ROWS;
                    ops[4] = SN_OP_MUL;
                    ops[5] = bias_op;
                } else {
                    ops[0] = op;
                    ops[1] = SN_OP_RESHAPE;
                    ops[2] = SN_OP_REPEAT;
                    ops[3] = SN_OP_GET_ROWS;
                    ops[4] = SN_OP_MUL;
                }
            }

            if (!sn_can_fuse_subgraph(cgraph, i, n_ops, ops, out_nodes, 1) ||
                    !sn_cuda_check_fusion_memory_ranges(cgraph, i, n_ops, out_nodes, 1)) {
                continue;
            }

            sn_tensor * mm_node    = cgraph->nodes[i];
            sn_tensor * scale_node = op == SN_OP_MUL_MAT ? cgraph->nodes[i + 1] : cgraph->nodes[i + 4];
            sn_tensor * out_node   = with_bias ? cgraph->nodes[i + n_ops - 1] : scale_node;

            const sn_tensor * scale = nullptr;
            if (op == SN_OP_MUL_MAT) {
                scale = sn_cuda_get_mul_mat_scale(scale_node, mm_node);
            } else {
                scale = sn_cuda_get_mul_mat_id_scale(cgraph->nodes[i + 1], cgraph->nodes[i + 2], cgraph->nodes[i + 3], scale_node, mm_node);
            }
            if (!scale) {
                continue;
            }

            const sn_tensor * bias = with_bias ? get_bias_tensor(out_node, scale_node, bias_op) : nullptr;
            if (with_bias && !bias) {
                continue;
            }
            if (with_bias && bias_op == SN_OP_ADD && !sn_are_same_shape(out_node->src[0], out_node->src[1])) {
                continue;
            }
            if (with_bias && bias_op == SN_OP_ADD_ID && out_node->src[2] != mm_node->src[2]) {
                continue;
            }

            const sn_tensor * src0 = mm_node->src[0];
            const sn_tensor * src1 = mm_node->src[1];
            const sn_tensor * ids  = mm_node->src[2];

            sn_cuda_mm_fusion_args_host fusion_data{};
            fusion_data.x_bias  = bias;
            fusion_data.x_scale = scale;

            if (sn_cuda_should_fuse_mul_mat_vec_f(mm_node)) {
                sn_cuda_mul_mat_vec_f(*cuda_ctx, src0, src1, ids, out_node, &fusion_data);
                fused_mul_mat_vec = true;
                fused_node_count  = n_ops;
                break;
            }

            if (op == SN_OP_MUL_MAT && !with_bias && src0->type == SN_TYPE_F8_E4M3 &&
                    sn_get_op_params_i32(mm_node, 3) != SN_PREC_F32 &&
                    sn_cuda_mul_mat_fp8(*cuda_ctx, src0, src1, scale_node, scale)) {
                return 1;
            }

            if (!with_bias && src0->type == SN_TYPE_NVFP4 && src1->type == SN_TYPE_F32 && mm_node->type == SN_TYPE_F32) {
                const int cc = sn_cuda_info().devices[cuda_ctx->device].cc;
                const bool is_id = op == SN_OP_MUL_MAT_ID;
                const int64_t ncols = is_id ? src1->ne[2] : src1->ne[1];
                const bool use_mmvq = is_id ? ncols <= get_mmvq_mmid_max_batch(src0->type, cc) :
                                            sn_cuda_should_use_mmvq(src0->type, cc, ncols);
                const bool bad_padding_clear = sn_backend_buffer_get_usage(src0->buffer) == SN_BACKEND_BUFFER_USAGE_COMPUTE &&
                                               sn_nbytes(src0) != sn_backend_buffer_get_alloc_size(src0->buffer, src0) &&
                                               src0->view_src;
                if (!use_mmvq && !bad_padding_clear &&
                        sn_cuda_should_use_mmq(src0->type, cc, ncols, /*n_experts =*/ is_id ? src0->ne[2] : 0)) {
                    fusion_data.prec_src1 = sn_prec_get_src(mm_node, 1);
                    sn_cuda_mul_mat_q(*cuda_ctx, src0, src1, ids, out_node, &fusion_data);
                    return n_ops - 1;
                }
            }

            if (sn_cuda_should_fuse_mul_mat_vec_q(mm_node)) {
                sn_cuda_mul_mat_vec_q(*cuda_ctx, src0, src1, ids, out_node, &fusion_data);
                fused_mul_mat_vec = true;
                fused_node_count  = n_ops;
                break;
            }
        }
        if (fused_mul_mat_vec) {
            break;
        }
    }

    if (fused_mul_mat_vec) {
        return fused_node_count - 1;
    }

    // mul_mat + add
    for (sn_op op : { SN_OP_MUL_MAT, SN_OP_MUL_MAT_ID }) {
        const sn_op bias_op = op == SN_OP_MUL_MAT ? SN_OP_ADD : SN_OP_ADD_ID;

        if (!sn_can_fuse(cgraph, i, { op, bias_op })) {
            continue;
        }

        sn_tensor * mm_node   = cgraph->nodes[i];
        sn_tensor * bias_node = cgraph->nodes[i + 1];

        sn_tensor * bias_tensor = nullptr;
        if (bias_op == SN_OP_ADD) {
            if (bias_node->src[0] == mm_node) {
                bias_tensor = bias_node->src[1];
            } else if (bias_node->src[1] == mm_node) {
                bias_tensor = bias_node->src[0];
            } else {
                continue;
            }
        } else {
            if (bias_node->src[0] != mm_node) {
                continue;
            }
            bias_tensor = bias_node->src[1];
        }

        const sn_tensor * src0 = mm_node->src[0];
        const sn_tensor * src1 = mm_node->src[1];
        const sn_tensor * ids  = mm_node->src[2];

        if (bias_op == SN_OP_ADD_ID && bias_node->src[2] != ids) {
            continue;
        }

        if (bias_op == SN_OP_ADD && !sn_are_same_shape(bias_node->src[0], bias_node->src[1])) {
            continue;
        }

        sn_cuda_mm_fusion_args_host fusion_data{};
        fusion_data.x_bias = bias_tensor;

        if (sn_cuda_should_fuse_mul_mat_vec_f(mm_node)) {
            sn_cuda_mul_mat_vec_f(*cuda_ctx, src0, src1, ids, bias_node, &fusion_data);
            fused_mul_mat_vec = true;
            fused_node_count  = 2;
            break;
        }

        if (sn_cuda_should_fuse_mul_mat_vec_q(mm_node)) {
            sn_cuda_mul_mat_vec_q(*cuda_ctx, src0, src1, ids, bias_node, &fusion_data);
            fused_mul_mat_vec = true;
            fused_node_count  = 2;
            break;
        }
    }

    if (fused_mul_mat_vec) {
        return fused_node_count - 1;
    }

    if (sn_cuda_can_fuse(cgraph, i, { SN_OP_RMS_NORM, SN_OP_MUL, SN_OP_ROPE, SN_OP_VIEW, SN_OP_SET_ROWS }, {})) {
        sn_cuda_op_rms_norm_mul_rope_fused(*cuda_ctx, node, cgraph->nodes[i + 1], cgraph->nodes[i + 2], cgraph->nodes[i + 4]);
        return 4;
    }

    if (sn_cuda_can_fuse(cgraph, i, { SN_OP_RMS_NORM, SN_OP_MUL, SN_OP_ROPE }, {})) {
        sn_cuda_op_rms_norm_mul_rope_fused(*cuda_ctx, node, cgraph->nodes[i + 1], cgraph->nodes[i + 2], nullptr);
        return 2;
    }

    if (sn_cuda_can_fuse(cgraph, i, { SN_OP_NORM, SN_OP_MUL, SN_OP_ADD }, {})) {
        sn_cuda_op_norm(*cuda_ctx, node, cgraph->nodes[i + 1], cgraph->nodes[i + 2]);
        return 2;
    }

    if (sn_cuda_can_fuse(cgraph, i, { SN_OP_NORM, SN_OP_MUL }, {})) {
        sn_cuda_op_norm(*cuda_ctx, node, cgraph->nodes[i + 1]);
        return 1;
    }

    if (sn_cuda_can_fuse(cgraph, i, { SN_OP_RMS_NORM, SN_OP_MUL, SN_OP_ADD }, {})) {
        sn_cuda_op_rms_norm_fused_add(*cuda_ctx, node, cgraph->nodes[i + 1], cgraph->nodes[i + 2]);
        return 2;
    }

    if (sn_cuda_can_fuse(cgraph, i, { SN_OP_RMS_NORM, SN_OP_MUL }, {})) {
        sn_cuda_op_rms_norm_fused(*cuda_ctx, node, cgraph->nodes[i + 1]);
        return 1;
    }

    if (sn_cuda_can_fuse(cgraph, i, { SN_OP_RMS_NORM, SN_OP_SCALE }, {})) {
        sn_cuda_op_rms_norm_scale_fused(*cuda_ctx, node, cgraph->nodes[i + 1]);
        return 1;
    }

    if (sn_cuda_can_fuse(cgraph, i, { SN_OP_SSM_CONV, SN_OP_ADD, SN_OP_UNARY }, { SN_UNARY_OP_SILU })) {
        sn_cuda_op_ssm_conv(*cuda_ctx, node, cgraph->nodes[i + 1], cgraph->nodes[i + 2]);
        return 2;
    }

    if (sn_cuda_can_fuse(cgraph, i, { SN_OP_SSM_CONV, SN_OP_UNARY }, { SN_UNARY_OP_SILU })) {
        sn_cuda_op_ssm_conv(*cuda_ctx, node, /*bias_add_node=*/ nullptr, cgraph->nodes[i + 1]);
        return 1;
    }

    if (sn_cuda_can_fuse(cgraph, i, { SN_OP_UNARY, SN_OP_MUL }, { SN_UNARY_OP_SILU }) ||
        sn_cuda_can_fuse(cgraph, i, { SN_OP_UNARY, SN_OP_MUL }, { SN_UNARY_OP_SIGMOID }) ||
        sn_cuda_can_fuse(cgraph, i, { SN_OP_UNARY, SN_OP_MUL }, { SN_UNARY_OP_SOFTPLUS })) {
        sn_cuda_op_unary_mul(*cuda_ctx, node, cgraph->nodes[i + 1]);
        return 1;
    }

    if (sn_cuda_can_fuse(cgraph, i, { SN_OP_UNARY, SN_OP_SQR }, { SN_UNARY_OP_RELU })) {
        sn_cuda_op_relu_sqr(*cuda_ctx, node, cgraph->nodes[i + 1]);
        return 1;
    }

    if (sn_cuda_can_fuse(cgraph, i, { SN_OP_SCALE, SN_OP_UNARY, SN_OP_SCALE, SN_OP_DSV4_HC_POST }, { SN_UNARY_OP_SIGMOID })) {
        sn_cuda_op_dsv4_hc_post(*cuda_ctx, cgraph->nodes[i + 3], node, cgraph->nodes[i + 2]);
        return 3;
    }

    if (sn_cuda_can_fuse(cgraph, i, { SN_OP_SCALE, SN_OP_UNARY, SN_OP_SCALE }, { SN_UNARY_OP_TANH })) {
        sn_cuda_op_softcap(*cuda_ctx, cgraph->nodes[i + 2], node);
        return 2;
    }

    return 0;
}

static void sn_cuda_graph_evaluate_and_capture(sn_backend_cuda_context * cuda_ctx, sn_cgraph * cgraph, const bool use_cuda_graph, const bool cuda_graph_update_required, const void * graph_key) {
    bool graph_evaluated_or_captured = false;

    // flag used to determine whether it is an integrated_gpu
    const bool integrated            = sn_cuda_info().devices[cuda_ctx->device].integrated;

    sn_cuda_stream_context & stream_ctx = cuda_ctx->stream_context();
    bool                         is_concurrent_event_active = false;
    sn_cuda_concurrent_event * concurrent_event           = nullptr;
    bool                         should_launch_concurrent_events = false;

#ifdef USE_CUDA_GRAPH
    sn_cuda_graph * graph      = use_cuda_graph ? cuda_ctx->cuda_graph(graph_key) : nullptr;
    const int         chunk_size = sn_cuda_graph_chunk_size();
    int               chunk_end  = chunk_size;
    size_t            n_chunks   = 0;
#endif // USE_CUDA_GRAPH

    const auto try_launch_concurrent_event = [&](const sn_tensor * node) {
        if (stream_ctx.concurrent_events.find(node) != stream_ctx.concurrent_events.end()) {
            concurrent_event = &stream_ctx.concurrent_events[node];

            is_concurrent_event_active = true;

            SN_LOG_DEBUG("Launching %d streams at %s\n", concurrent_event->n_streams, node->name);

            cudaStream_t main_stream = cuda_ctx->stream();  // this should be stream 0
            SN_ASSERT(cuda_ctx->curr_stream_no == 0);
            CUDA_CHECK(cudaEventRecord(concurrent_event->fork_event, main_stream));

            for (int i = 1; i <= concurrent_event->n_streams; ++i) {
                cudaStream_t stream = cuda_ctx->stream(cuda_ctx->device, i);
                CUDA_CHECK(cudaStreamWaitEvent(stream, concurrent_event->fork_event));
            }
        }
    };

    while (!graph_evaluated_or_captured) {
        // Only perform the graph execution if CUDA graphs are not enabled, or we are capturing the graph.
        // With the use of CUDA graphs, the execution will be performed by the graph launch.
        if (!use_cuda_graph || cuda_graph_update_required) {
            [[maybe_unused]] int prev_i = 0;

            if (stream_ctx.concurrent_events.size() > 0) {
                should_launch_concurrent_events = true;
                for (const auto & [tensor, event] : stream_ctx.concurrent_events) {
                    should_launch_concurrent_events = should_launch_concurrent_events && event.is_valid();
                }
            }

            if (should_launch_concurrent_events) {
                // Restore original node order within each concurrent region to enable fusion within streams

                std::unordered_map<const sn_tensor *, int> node_to_idx;
                node_to_idx.reserve(cgraph->n_nodes);
                for (int i = 0; i < cgraph->n_nodes; ++i) {
                    node_to_idx[cgraph->nodes[i]] = i;
                }

                for (auto & [fork_node, event] : stream_ctx.concurrent_events) {
                    // Find positions of all nodes from this event in the current graph
                    std::vector<int> positions;
                    positions.reserve(event.original_order.size());

                    bool all_found = true;
                    for (const sn_tensor * orig_node : event.original_order) {
                        auto it = node_to_idx.find(orig_node);
                        if (it != node_to_idx.end()) {
                            positions.push_back(it->second);
                        } else {
                            all_found = false;
                            break;
                        }
                    }

                    if (!all_found || positions.size() != event.original_order.size()) {
                        continue;
                    }

                    // Sort positions to get contiguous range
                    std::vector<int> sorted_positions = positions;
                    std::sort(sorted_positions.begin(), sorted_positions.end());

                    bool is_contiguous = true;
                    for (size_t i = 1; i < sorted_positions.size(); ++i) {
                        if (sorted_positions[i] != sorted_positions[i-1] + 1) {
                            is_contiguous = false;
                            break;
                        }
                    }

                    if (!is_contiguous) {
                        continue;
                    }

                    // Restore original order at the sorted positions
                    int start_pos = sorted_positions[0];
                    for (size_t i = 0; i < event.original_order.size(); ++i) {
                        cgraph->nodes[start_pos + i] = const_cast<sn_tensor *>(event.original_order[i]);
                    }
                }
            } else {
                stream_ctx.concurrent_events.clear();
            }

            for (int i = 0; i < cgraph->n_nodes; i++) {
                sn_tensor * node = cgraph->nodes[i];
#ifdef USE_CUDA_GRAPH
                // fused nodes are skipped together, so a cut never splits a fusion
                // a concurrent region must join before its capture can end
                if (use_cuda_graph && chunk_size > 0 && i >= chunk_end && !is_concurrent_event_active) {
                    sn_cuda_graph_launch_chunk(cuda_ctx, graph, n_chunks++);
                    CUDA_CHECK(cudaStreamBeginCapture(cuda_ctx->stream(), cudaStreamCaptureModeRelaxed));
                    chunk_end = i + chunk_size;
                }
#endif // USE_CUDA_GRAPH
                if (is_concurrent_event_active) {
                    SN_ASSERT(concurrent_event);

                    if (node == concurrent_event->join_node) {
                        cuda_ctx->curr_stream_no = 0;
                        for (int i = 1; i <= concurrent_event->n_streams; ++i) {
                            // Wait on join events of forked streams in the main stream
                            CUDA_CHECK(cudaEventRecord(concurrent_event->join_events[i - 1],
                                                       cuda_ctx->stream(cuda_ctx->device, i)));
                            CUDA_CHECK(cudaStreamWaitEvent(cuda_ctx->stream(), concurrent_event->join_events[i - 1]));
                        }

                        is_concurrent_event_active = false;
                        concurrent_event           = nullptr;
                    } else {
                        SN_ASSERT (concurrent_event->stream_mapping.find(node) != concurrent_event->stream_mapping.end());
                        cuda_ctx->curr_stream_no = concurrent_event->stream_mapping[node];
                        SN_LOG_DEBUG("Setting stream no to %d for node %s\n", cuda_ctx->curr_stream_no, node->name);
                    }
                } else if (i - prev_i > 1) {
                    //the previous node was fused
                    const sn_tensor * prev_node = cgraph->nodes[i - 1];
                    try_launch_concurrent_event(prev_node);

                    if (is_concurrent_event_active) {
                        cuda_ctx->curr_stream_no = concurrent_event->stream_mapping[node];
                        SN_LOG_DEBUG("Setting stream no to %d for node %s\n", cuda_ctx->curr_stream_no, node->name);
                    }
                }

                prev_i = i;

                if (sn_cuda_is_view_or_noop(node)) {
                    continue;
                }

                if ((node->flags & SN_TENSOR_FLAG_COMPUTE) == 0) {
                    continue;
                }

                int nodes_to_skip = sn_cuda_try_fuse(cuda_ctx, cgraph, i);

                if (nodes_to_skip != 0) {
#ifdef SN_CUDA_DEBUG
                    const int last_fused = i + nodes_to_skip;
                    SN_LOG_INFO("nodes_fused: %d, first: %s (%s), last: %s (%s)\n",
                            nodes_to_skip + 1, sn_op_name(node->op), node->name,
                            sn_op_name(cgraph->nodes[last_fused]->op), cgraph->nodes[last_fused]->name);
#endif
                    i += nodes_to_skip;
                    continue;
                }
#ifndef NDEBUG
                // On integrated GPUs (APUs, e.g. RDNA3.5) the scheduler may place a
                // node's output on the host-visible buffer, which the compute path
                // handles. Allow that here, mirroring the src-tensor check below.
                assert(node->buffer->buft == sn_backend_cuda_buffer_type(cuda_ctx->device) ||
                       (integrated && sn_backend_buft_is_cuda_host(node->buffer->buft)));
                for (int j = 0; j < SN_MAX_SRC; j++) {
                    if (node->src[j] != nullptr) {
                        assert(node->src[j]->buffer);
                        assert(node->src[j]->buffer->buft == sn_backend_cuda_buffer_type(cuda_ctx->device) ||
                               (integrated && sn_backend_buft_is_cuda_host(node->src[j]->buffer->buft)));
                    }
                }
#else
                SN_UNUSED(integrated);
#endif  // NDEBUG

                bool ok = sn_cuda_compute_forward(*cuda_ctx, node);
                if (!ok) {
                    SN_LOG_ERROR("%s: op not supported %s (%s)\n", __func__, node->name, sn_op_name(node->op));
                }
                SN_ASSERT(ok);

                if (!is_concurrent_event_active) {
                    try_launch_concurrent_event(node);
               }
            }
        }

#ifdef USE_CUDA_GRAPH
        if (use_cuda_graph && cuda_graph_update_required) { // End CUDA graph capture
            sn_cuda_graph_launch_chunk(cuda_ctx, graph, n_chunks++);

            // drop the chunks left over from a longer graph
            for (size_t i = n_chunks; i < graph->instances.size(); ++i) {
                CUDA_CHECK(cudaGraphExecDestroy(graph->instances[i]));
            }
            graph->instances.resize(n_chunks);
            graph_evaluated_or_captured = true; // CUDA graph has been captured

            std::lock_guard<std::mutex> lock(sn_cuda_lock);
            if (sn_cuda_lock_counter.fetch_sub(1, std::memory_order_relaxed) == 1) {
                sn_cuda_lock_cv.notify_all();
            }
        } else {
            graph_evaluated_or_captured = true; // sn graph has been directly evaluated
        }
    }

    if (use_cuda_graph && !cuda_graph_update_required) {
        // the chunks were launched during capture, otherwise launch them here
        for (cudaGraphExec_t instance : graph->instances) {
            CUDA_CHECK(cudaGraphLaunch(instance, cuda_ctx->stream()));
        }
#else
        SN_UNUSED(graph_key);
        graph_evaluated_or_captured = true;
#endif  // USE_CUDA_GRAPH
    }
}

#ifdef USE_CUDA_GRAPH
static bool sn_cuda_graph_set_enabled(sn_backend_cuda_context * cuda_ctx, const void * graph_key) {
    sn_cuda_graph * graph = cuda_ctx->cuda_graph(graph_key);

    if (graph->instances.empty()) {
        if (sn_cuda_info().devices[cuda_ctx->device].cc < SN_CUDA_CC_VOLTA) {
            if (!graph->disable_due_to_gpu_arch && sn_cuda_graph_debug_enabled()) {
                SN_LOG_DEBUG("%s: disabling CUDA graphs due to GPU architecture\n", __func__);
            }
            graph->disable_due_to_gpu_arch = true;
        }
    }

    return graph->is_enabled();
}
#endif // USE_CUDA_GRAPH

static enum sn_status sn_backend_cuda_graph_compute(sn_backend_t backend, sn_cgraph * cgraph) {
    sn_backend_cuda_context * cuda_ctx = (sn_backend_cuda_context *) backend->context;

    sn_cuda_set_device(cuda_ctx->device);

    bool use_cuda_graph             = false;
    bool cuda_graph_update_required = false;
    const void * graph_key = nullptr;

#ifdef USE_CUDA_GRAPH
    graph_key = sn_cuda_graph_get_key(cgraph);

    sn_cuda_graph_set_enabled(cuda_ctx, graph_key);

    sn_cuda_graph * graph = cuda_ctx->cuda_graph(graph_key);
    if (graph->is_enabled()) {
        // graph->uid is set only for a compatible graph (see sn_cuda_graph_update_required), so a reused graph needs no new check
        const bool graph_reused     = cgraph->uid != 0 && cgraph->uid == graph->uid;
        const bool graph_compatible = graph_reused || sn_cuda_graph_check_compability(cgraph);
        if (graph_compatible) {
            const bool properties_changed = sn_cuda_graph_update_required(cuda_ctx, cgraph);

            if (!graph->warmup_complete) {
                // Warmup: need at least 2 calls with no property change on the 2nd call
                if (!properties_changed) {
                    graph->warmup_complete = true;
                    if (sn_cuda_graph_debug_enabled()) {
                        SN_LOG_DEBUG("%s: CUDA graph warmup complete\n", __func__);
                    }
                    use_cuda_graph = true;
                    cuda_graph_update_required = true;
                }
                // else: properties changed or first call - execute directly (use_cuda_graph stays false)
            } else {
                // Post-warmup: normal CUDA graph operation
                if (properties_changed) {
                    // Properties changed - reset warmup, execute directly until stable again
                    graph->warmup_complete = false;
                    if (sn_cuda_graph_debug_enabled()) {
                        SN_LOG_DEBUG("%s: CUDA graph warmup reset\n", __func__);
                    }
                } else {
                    use_cuda_graph = true;
                    cuda_graph_update_required = graph->instances.empty();
                }
            }
        }
    }
#endif // USE_CUDA_GRAPH

    if (use_cuda_graph && cuda_graph_update_required) {
        // Start CUDA graph capture
        {
            std::lock_guard<std::mutex> lock(sn_cuda_lock);
            sn_cuda_lock_counter.fetch_add(1, std::memory_order_relaxed);
        }

        CUDA_CHECK(cudaStreamBeginCapture(cuda_ctx->stream(), cudaStreamCaptureModeRelaxed));
    }

    sn_cuda_graph_evaluate_and_capture(cuda_ctx, cgraph, use_cuda_graph, cuda_graph_update_required, graph_key);

    return SN_STATUS_SUCCESS;
}

static void sn_backend_cuda_event_record(sn_backend_t backend, sn_backend_event_t event) {
    sn_backend_cuda_context * cuda_ctx = (sn_backend_cuda_context *)backend->context;

    CUDA_CHECK(cudaEventRecord((cudaEvent_t)event->context, cuda_ctx->stream()));
}

static void sn_backend_cuda_event_wait(sn_backend_t backend, sn_backend_event_t event) {
    sn_backend_cuda_context * cuda_ctx = (sn_backend_cuda_context *)backend->context;

    if (sn_backend_is_cuda(backend)) {
        CUDA_CHECK(cudaStreamWaitEvent(cuda_ctx->stream(), (cudaEvent_t)event->context, 0));
    } else {
#if 0
        // untested
        auto wait_fn = [](void * user_data) {
            sn_backend_event_t event = (sn_backend_event_t)user_data;
            sn_backend_event_synchronize(event);
        };

        CUDA_CHECK(cudaLaunchHostFunc(cuda_ctx->stream(), wait_fn, event));
#endif
        SN_ABORT("fatal error");
    }
}

static void sn_backend_cuda_graph_optimize(sn_backend_t backend, sn_cgraph * cgraph, sn_backend_graph_optimize_params * params) {
    sn_backend_cuda_context * cuda_ctx = (sn_backend_cuda_context *) backend->context;

    const bool disable_fusion = sn_cuda_fusion_disabled();

    auto add_alloc_deps = [&](size_t start, size_t last_node) {

        for (size_t i = start; i < last_node; ++i) {
            params->add_alloc_dep(params->user_data, cgraph->nodes[i], cgraph->nodes[last_node]);

            for (int j = 0; j < SN_MAX_SRC; ++j) {
                if (cgraph->nodes[i]->src[j]) {
                    params->add_alloc_dep(params->user_data, cgraph->nodes[i]->src[j], cgraph->nodes[last_node]);
                }
            }
        }
    };

    if (!disable_fusion) {
        // add alloc deps for performance positive fusions. This may increase the overall compute buffer size.
        // TODO: consolidate fusion paths in graph_optimize and graph_compute
        sn_cuda_set_device(cuda_ctx->device);
        for (int i = 0; i + 5 < cgraph->n_nodes; ++i) {
            if (cgraph->nodes[i]->op != SN_OP_MUL_MAT_ID) {
                continue;
            }
            for (int j = i + 3; j + 2 < cgraph->n_nodes; ++j) {
                if (cgraph->nodes[j]->op == SN_OP_MUL_MAT_ID && cgraph->nodes[j + 1]->op == SN_OP_MUL_MAT_ID) {
                    break;
                }
                if (cgraph->nodes[j]->op != SN_OP_MUL_MAT || !sn_cuda_match_shared_expert(cgraph, i, j)) {
                    continue;
                }
                // Group both outputs before allocation so the shared result cannot alias intervening nodes.
                std::rotate(cgraph->nodes + i + 3, cgraph->nodes + j, cgraph->nodes + j + 3);
                sn_tensor * up = cgraph->nodes[i + 2]->src[1];
                params->add_alloc_dep(params->user_data, up->src[1], cgraph->nodes[i + 5]);
                params->add_alloc_dep(params->user_data, up->src[2], cgraph->nodes[i + 5]);
                i += 5;
                break;
            }
        }
        for (int i = 0; i < cgraph->n_nodes; ++i) {
            // Keep the inputs of the fused gate/up/GLU MMQ kernel alive until the GLU so that they cannot alias its output (under op offload the weights are buffer copies).
            if (i + 2 < cgraph->n_nodes && cgraph->nodes[i + 2]->op == SN_OP_GLU) {
                sn_tensor * glu  = cgraph->nodes[i + 2];
                sn_tensor * gate = glu->src[0];
                sn_tensor * up   = glu->src[1];
                const bool ok = (gate == cgraph->nodes[i] && up == cgraph->nodes[i + 1]) || (gate == cgraph->nodes[i + 1] && up == cgraph->nodes[i]);
                if (ok && sn_cuda_mul_mat_q_fusion_matches(up, gate, glu, cuda_ctx->device)) {
                    add_alloc_deps(i, i + 2);
                    i += 2;
                    continue;
                }
            }
            // Same with the NVFP4 scales: MUL_MAT(gate), MUL(gate scale), MUL_MAT(up), MUL(up scale), GLU.
            if (i + 4 < cgraph->n_nodes && cgraph->nodes[i + 4]->op == SN_OP_GLU) {
                sn_tensor * glu        = cgraph->nodes[i + 4];
                sn_tensor * gate_scale = cgraph->nodes[i + 1];
                sn_tensor * up_scale   = cgraph->nodes[i + 3];
                if (glu->src[0] == gate_scale && glu->src[1] == up_scale &&
                        sn_cuda_mul_mat_q_fusion_matches(cgraph->nodes[i + 2], cgraph->nodes[i], glu, cuda_ctx->device, up_scale, gate_scale) &&
                        sn_cuda_get_mul_mat_scale(gate_scale, cgraph->nodes[i]) && sn_cuda_get_mul_mat_scale(up_scale, cgraph->nodes[i + 2])) {
                    add_alloc_deps(i, i + 4);
                    i += 4;
                    continue;
                }
            }
            // Same with per-expert NVFP4 scales: MUL_MAT_ID, RESHAPE, REPEAT, GET_ROWS, MUL for gate and for up, GLU.
            if (i + 10 < cgraph->n_nodes && cgraph->nodes[i + 10]->op == SN_OP_GLU) {
                sn_tensor * glu        = cgraph->nodes[i + 10];
                sn_tensor * gate_scale = cgraph->nodes[i + 4];
                sn_tensor * up_scale   = cgraph->nodes[i + 9];
                if (glu->src[0] == gate_scale && glu->src[1] == up_scale &&
                        sn_cuda_mul_mat_q_fusion_matches(cgraph->nodes[i + 5], cgraph->nodes[i], glu, cuda_ctx->device, up_scale, gate_scale) &&
                        sn_cuda_get_mul_mat_id_scale(cgraph->nodes[i + 1], cgraph->nodes[i + 2], cgraph->nodes[i + 3], gate_scale, cgraph->nodes[i]) &&
                        sn_cuda_get_mul_mat_id_scale(cgraph->nodes[i + 6], cgraph->nodes[i + 7], cgraph->nodes[i + 8], up_scale, cgraph->nodes[i + 5])) {
                    add_alloc_deps(i, i + 10);
                    i += 10;
                    continue;
                }
            }

            sn_cuda_moe_weighted_reduction_match match;
            if (sn_cuda_match_moe_weighted_reduction(cgraph, i, match)) {
                params->add_alloc_dep(params->user_data, const_cast<sn_tensor *>(match.experts), match.dst);
                params->add_alloc_dep(params->user_data, const_cast<sn_tensor *>(match.weights), match.dst);
                if (match.expert_scale != nullptr) {
                    params->add_alloc_dep(
                        params->user_data, const_cast<sn_tensor *>(match.expert_scale), match.dst);
                }
                i += match.node_count - 1;
            }

            if (cgraph->nodes[i]->op == SN_OP_UNARY || cgraph->nodes[i]->op == SN_OP_SOFT_MAX ||
                    cgraph->nodes[i]->op == SN_OP_ARGSORT) {
                sn_cuda_topk_moe_args args;
                const bool              can_fuse = sn_cuda_topk_moe_fusion(cgraph, i, args);
                std::vector<sn_op>    ops;
                ops.reserve(13);  // max ops; avoids gcc -Wstringop-overflow false positive

                const sn_tensor * node = cgraph->nodes[i];

                if (can_fuse) {
                    const sn_tensor * logits  = node->src[0];
                    sn_tensor *       weights = nullptr;
                    sn_tensor *       ids     = nullptr;

                    if (!args.delayed_softmax) {
                        int out_nodes[2];  // nodes which can't be elided

                        if (args.sigmoid) {
                            ops.insert(ops.end(), { SN_OP_UNARY });
                        } else if (args.sqrt_softplus) {
                            ops.insert(ops.end(), { SN_OP_UNARY, SN_OP_SQRT });
                        } else {
                            ops.insert(ops.end(), { SN_OP_SOFT_MAX });
                        }
                        const int i_probs = i + (int) ops.size() - 1;  // last node of the gating activation

                        if (args.prob_bias) {
                            ops.insert(ops.end(), { SN_OP_RESHAPE, SN_OP_ADD, SN_OP_ARGSORT, SN_OP_VIEW,
                                                    SN_OP_GET_ROWS });
                            out_nodes[0] = i_probs + 4;
                        } else {
                            ops.insert(ops.end(), { SN_OP_RESHAPE, SN_OP_ARGSORT, SN_OP_VIEW, SN_OP_GET_ROWS });
                            out_nodes[0] = i_probs + 3;
                        }
                        ids = cgraph->nodes[out_nodes[0]];

                        if (args.norm) {
                            ops.insert(ops.end(),
                                       { SN_OP_RESHAPE, SN_OP_SUM_ROWS, SN_OP_CLAMP, SN_OP_DIV, SN_OP_RESHAPE });
                        }
                        if (args.scale) {
                            ops.insert(ops.end(), { SN_OP_SCALE });
                        }

                        weights      = cgraph->nodes[i + ops.size() - 1];
                        out_nodes[1] = i + ops.size() - 1;

                        if (sn_can_fuse_subgraph(cgraph, i, ops.size(), ops.data(), out_nodes, 2) &&
                                sn_cuda_should_use_topk_moe(node, logits, weights, ids)) {

                            add_alloc_deps(i, i + ops.size());
                            i += ops.size() - 1;
                        }
                    }
                }
            }
        }
    }

#ifdef USE_CUDA_GRAPH
    const void * graph_key = sn_cuda_graph_get_key(cgraph);
    const bool use_cuda_graph = sn_cuda_graph_set_enabled(cuda_ctx, graph_key);
#else
    const bool use_cuda_graph = false;
    SN_UNUSED(cuda_ctx);
    SN_UNUSED(cgraph);
#endif

    static bool enable_graph_optimization = [] {
        const char * env     = getenv("SN_CUDA_GRAPH_OPT");
        return env != nullptr && atoi(env) == 1;
    }();

    if (!enable_graph_optimization) {
        return;
    }

    sn_cuda_stream_context & stream_context = cuda_ctx->stream_context();
    stream_context.reset();

    if (!use_cuda_graph) {
        return;
    }

    sn_cuda_set_device(cuda_ctx->device);

    // number of out-degrees for a particular node
    std::unordered_map<const sn_tensor *, int> fan_out;
    // reverse mapping of node to index in the cgraph
    std::unordered_map<const sn_tensor *, int> node_indices;

    const auto & is_noop = [](const sn_tensor * node) -> bool {
        return sn_is_empty(node) || node->op == SN_OP_NONE || node->op == SN_OP_RESHAPE ||
               node->op == SN_OP_TRANSPOSE || node->op == SN_OP_VIEW || node->op == SN_OP_PERMUTE;
    };

    const auto & depends_on = [](const sn_tensor * dst, const sn_tensor * src) -> bool {
        for (uint32_t s = 0; s < SN_MAX_SRC; ++s) {
            if (dst->src[s] == src) {
                return true;
            }
        }
        // implicit dependency if they view the same tensor
        const sn_tensor * dst2 = dst->view_src ? dst->view_src : dst;
        const sn_tensor * src2 = src->view_src ? src->view_src : src;
        if (dst2 == src2) {
            return true;
        }
        return false;
    };

    for (int node_idx = 0; node_idx < cgraph->n_nodes; node_idx++) {
        const sn_tensor * node = cgraph->nodes[node_idx];
        node_indices[node]       = node_idx;

        if (is_noop(node)) {
            continue;
        }
        for (int src_idx = 0; src_idx < SN_MAX_SRC; ++src_idx) {
            const sn_tensor * src = cgraph->nodes[node_idx]->src[src_idx];
            //TODO: check why nrows > 1 fails
            if (node && !is_noop(node) && sn_nrows(node) <= 1) {
                fan_out[src] += 1;
            }
        }
    }

    // Target Q, K, V for concurrency
    // this is a more general way to find nodes which can be candidates for concurrency (although it has not been tested for anything else):
    // 1. find fan-out (fork) nodes where the same input is used at least N times (in QKV, it would be "attn-norm")
    // 2. find the join node, where 2 or more of the outputs are required (in QKV, this would "KQ" or "flash-attn")
    // 3. account for all branches from the fork to the join
    // 4. To extend lifetimes of the tensors, we interleave the branches (see below for more details)
    // 5. save the original cgraph and restore it in graph_compute, to enable fusion within streams

    const int min_fan_out = 3;
    const int max_fan_out = 3;

    // store {fork_idx, join_idx}
    std::vector<std::pair<int, int>> concurrent_node_ranges;

    for (const auto & [root_node, count] : fan_out) {
        if (count >= min_fan_out && count <= max_fan_out) {
            const int root_node_idx = node_indices[root_node];

            // only optimize for attn_norm
            // TODO: make this more generic
            if (!strstr(root_node->name, "attn_norm")) {
                continue;
            }

            bool is_part_of_event = false;
            for (const auto & [start, end] : concurrent_node_ranges) {
                if (root_node_idx >= start && root_node_idx <= end) {
                    is_part_of_event = true;
                }
            }

            if (is_part_of_event) {
                continue;
            }

            std::vector<std::vector<const sn_tensor *>> nodes_per_branch;
            for (int i = root_node_idx + 1; i < cgraph->n_nodes; ++i) {
                const sn_tensor * node = cgraph->nodes[i];
                if (!is_noop(node) && depends_on(node, root_node)) {
                    nodes_per_branch.push_back({ node });
                }
            }

            SN_ASSERT(nodes_per_branch.size() == (size_t) count);

            //find the join point
            const sn_tensor * join_node = nullptr;

            const auto & belongs_to_branch = [&](const sn_tensor *                      node,
                                                 const std::vector<const sn_tensor *> & branch) -> bool {
                for (const sn_tensor * n : branch) {
                    if (depends_on(node, n)) {
                        return true;
                    }
                }
                return false;
            };

            for (int i = root_node_idx + 1; i < cgraph->n_nodes; ++i) {
                const sn_tensor * curr_node = cgraph->nodes[i];

                int num_joins = 0;
                for (size_t branch_idx = 0; branch_idx < nodes_per_branch.size(); branch_idx++) {
                    if (belongs_to_branch(curr_node, nodes_per_branch[branch_idx])) {
                        num_joins++;
                    }
                }

                if (num_joins >= 2) {
                    join_node = curr_node;
                    break;
                }

                bool found_branch = false;
                for (size_t branch_idx = 0; branch_idx < nodes_per_branch.size(); branch_idx++) {
                    std::vector<const sn_tensor *> & branch_vec = nodes_per_branch[branch_idx];
                    if (belongs_to_branch(curr_node, branch_vec)) {
                        //continue accumulating
                        if (std::find(branch_vec.begin(), branch_vec.end(), curr_node) == branch_vec.end()) {
                            branch_vec.push_back(curr_node);
                        }
                        found_branch = true;
                    }
                }

                if (!found_branch && is_noop(curr_node)) {
                    // we can put it in any branch because it will be ignored
                    nodes_per_branch[0].push_back({ curr_node });
                }
            }

            if (join_node) {
                //Create sn_cuda_concurrent_event
                sn_cuda_concurrent_event concurrent_event(nodes_per_branch.size());
                concurrent_event.join_node = join_node;

                for (size_t branch_idx = 0; branch_idx < nodes_per_branch.size(); branch_idx++) {
                    for (const sn_tensor * n : nodes_per_branch[branch_idx]) {
                        concurrent_event.stream_mapping[n] = branch_idx + 1;
                    }
                }

                int fork_node_idx = node_indices[root_node];
                int join_node_idx = node_indices[join_node];

                int       current_branch_idx = 0;
                int       current_node_idx   = fork_node_idx + 1;
                const int n_branches         = nodes_per_branch.size();

                int total_branch_nodes = 0;
                for (std::vector<const sn_tensor *> branch_nodes : nodes_per_branch) {
                    total_branch_nodes += branch_nodes.size();
                }

                // there are other nodes in the middle which are unaccounted for
                // usually (cpy) nodes, then ignore this fork
                if (join_node_idx - fork_node_idx - 1 != total_branch_nodes) {
                    SN_LOG_DEBUG(
                        "Skipping %s because the number of nodes in the middle is not equal to the total number of "
                        "branch nodes %d != %d\n",
                        root_node->name, join_node_idx - fork_node_idx - 1, total_branch_nodes);
                    continue;
                }

                // Save the original order of nodes in this region before interleaving
                // This is used later to restore grouping for fusion within streams
                concurrent_event.original_order.reserve(total_branch_nodes);
                for (int i = fork_node_idx + 1; i < join_node_idx; ++i) {
                    concurrent_event.original_order.push_back(cgraph->nodes[i]);
                }

                std::unordered_map<const sn_tensor *, sn_cuda_concurrent_event> & concurrent_events = cuda_ctx->stream_context().concurrent_events;
                SN_ASSERT(concurrent_events.find(root_node) == concurrent_events.end());
                concurrent_events.emplace(root_node, std::move(concurrent_event));
                SN_LOG_DEBUG("Adding stream at node %s %p\n", root_node->name, root_node);
                concurrent_node_ranges.emplace_back(fork_node_idx, join_node_idx);

                // interleave tensors to extend lifetimes so that sn graph doesn't recycle them
                // example transformation:
                // [attn-norm, QMul, QNorm, QRope, KMul, KNorm, KRope, VMul, attn] ->
                // [attn-norm, QMul, KMul, VMul, QNorm, VNorm, QRope, KRope, attn]
                while (current_node_idx < join_node_idx) {
                    std::vector<const sn_tensor *> & branch_nodes = nodes_per_branch[current_branch_idx];

                    bool has_node = false;
                    for (std::vector<const sn_tensor *> branch_node : nodes_per_branch) {
                        has_node |= branch_node.size() > 0;
                    }

                    SN_ASSERT(has_node);

                    if (branch_nodes.empty()) {
                        current_branch_idx = (current_branch_idx + 1) % n_branches;
                        continue;
                    }

                    cgraph->nodes[current_node_idx] = const_cast<sn_tensor *>(branch_nodes.front());
                    current_node_idx++;
                    branch_nodes.erase(branch_nodes.begin());

                    // append all empty nodes
                    while (!branch_nodes.empty() && is_noop(branch_nodes.front())) {
                        cgraph->nodes[current_node_idx] = const_cast<sn_tensor *>(branch_nodes.front());
                        current_node_idx++;
                        branch_nodes.erase(branch_nodes.begin());
                    }

                    current_branch_idx = (current_branch_idx + 1) % n_branches;
                }
            }
        }
    }
}

static const sn_backend_i sn_backend_cuda_interface = {
    /* .get_name                = */ sn_backend_cuda_get_name,
    /* .free                    = */ sn_backend_cuda_free,
    /* .set_tensor_async        = */ sn_backend_cuda_set_tensor_async,
    /* .get_tensor_async        = */ sn_backend_cuda_get_tensor_async,
    /* .set_tensor_2d_async     = */ sn_backend_cuda_set_tensor_2d_async,
    /* .get_tensor_2d_async     = */ sn_backend_cuda_get_tensor_2d_async,
    /* .cpy_tensor_async        = */ sn_backend_cuda_cpy_tensor_async,
    /* .synchronize             = */ sn_backend_cuda_synchronize,
    /* .graph_plan_create       = */ NULL,
    /* .graph_plan_free         = */ NULL,
    /* .graph_plan_update       = */ NULL,
    /* .graph_plan_compute      = */ NULL,
    /* .graph_compute           = */ sn_backend_cuda_graph_compute,
    /* .event_record            = */ sn_backend_cuda_event_record,
    /* .event_wait              = */ sn_backend_cuda_event_wait,
    /* .graph_optimize          = */ sn_backend_cuda_graph_optimize,
};

static sn_guid_t sn_backend_cuda_guid() {
    static sn_guid guid = { 0x2c, 0xdd, 0xe8, 0x1c, 0x65, 0xb3, 0x65, 0x73, 0x6a, 0x12, 0x88, 0x61, 0x1c, 0xc9, 0xdc, 0x25 };
    return &guid;
}

bool sn_backend_is_cuda(sn_backend_t backend) {
    return backend != NULL && sn_guid_matches(backend->guid, sn_backend_cuda_guid());
}

int sn_backend_cuda_get_device_count() {
    return sn_cuda_info().device_count;
}

static std::string sn_cuda_device_description(int device) {
    cudaDeviceProp prop;
    CUDA_CHECK(cudaGetDeviceProperties(&prop, sn_cuda_get_physical_device(device)));

    const sn_cuda_device_info & info = sn_cuda_info();
    std::string description = prop.name;
    if (info.device_count > info.physical_device_count) {
        description += " (dev p" + std::to_string(info.devices[device].physical_device) +
                       "/v" + std::to_string(info.devices[device].virtual_index) + ")";
    }
    return description;
}

void sn_backend_cuda_get_device_description(int device, char * description, size_t description_size) {
    snprintf(description, description_size, "%s", sn_cuda_device_description(device).c_str());
}

static int sn_cuda_physical_device_share_count(int device) {
    const sn_cuda_device_info & info = sn_cuda_info();
    SN_ASSERT(device >= 0 && device < info.device_count);
    return info.devices[device].physical_share_count;
}

void sn_backend_cuda_get_device_memory(int device, size_t * free, size_t * total) {
    sn_cuda_set_device(device);

    CUDA_CHECK(cudaMemGetInfo(free, total));

    // virtual devices sharing one physical GPU share its memory pool; split it between them
    const int share_count = sn_cuda_physical_device_share_count(device);
    *free  /= share_count;
    *total /= share_count;
}

bool sn_backend_cuda_register_host_buffer(void * buffer, size_t size) {
    if (!sn_cuda_register_host_enabled()) {
        return false;
    }

#if CUDART_VERSION >= 11010 || defined(SN_USE_MUSA) || defined(SN_USE_HIP)
    cudaError_t err = cudaHostRegister(buffer, size, cudaHostRegisterPortable | cudaHostRegisterReadOnly);
    if (err != cudaSuccess) {
        // clear the error
        (void)cudaGetLastError();

        SN_LOG_DEBUG("%s: failed to register %.2f MiB of pinned memory: %s\n", __func__,
                           size / 1024.0 / 1024.0, cudaGetErrorString(err));
        return false;
    }
    return true;
#else
    SN_UNUSED(buffer);
    SN_UNUSED(size);
    return false;
#endif // CUDART_VERSION >= 11010 || defined(SN_USE_MUSA)
}

void sn_backend_cuda_unregister_host_buffer(void * buffer) {
    if (!sn_cuda_register_host_enabled()) {
        return;
    }

    cudaError_t err = cudaHostUnregister(buffer);
    if (err != cudaSuccess) {
        // clear the error
        (void)cudaGetLastError();
    }
}


// backend device

struct sn_backend_cuda_device_context {
    int device;
    std::string name;
    std::string description;
    std::string pci_bus_id;
    int op_offload_min_batch_size;
};

static const char * sn_backend_cuda_device_get_name(sn_backend_dev_t dev) {
    sn_backend_cuda_device_context * ctx = (sn_backend_cuda_device_context *)dev->context;
    return ctx->name.c_str();
}

static const char * sn_backend_cuda_device_get_description(sn_backend_dev_t dev) {
    sn_backend_cuda_device_context * ctx = (sn_backend_cuda_device_context *)dev->context;
    return ctx->description.c_str();
}

#if defined(__linux__)
// Helper function to get available memory from /proc/meminfo for UMA systems
static bool sn_backend_cuda_get_available_uma_memory(long * available_memory_kb, long * free_swap_kb) {
    FILE * meminfo_file = nullptr;
    // 2KB buffer for reading /proc/meminfo since it does not report size info, should be enough
    const size_t BUFFER_SIZE = 2048;
    auto file_buffer = std::make_unique<char[]>(BUFFER_SIZE);
    size_t bytes_read = 0;
    long huge_tlb_total_pages = -1;
    long huge_tlb_free_pages = -1;
    long huge_tlb_page_size = -1;

    if (available_memory_kb == nullptr || free_swap_kb == nullptr) {
        return false;
    }

    meminfo_file = fopen("/proc/meminfo", "r");
    if (meminfo_file == nullptr) {
        SN_LOG_ERROR("%s: failed to open /proc/meminfo\n", __func__);
        return false;
    }

    // Read file into buffer
    bytes_read = fread(file_buffer.get(), 1, BUFFER_SIZE - 1, meminfo_file);
    fclose(meminfo_file);

    if (bytes_read == 0) {
        SN_LOG_ERROR("%s: failed to read from /proc/meminfo\n", __func__);
        return false;
    }
    file_buffer[bytes_read] = '\0';

    *available_memory_kb = -1;
    *free_swap_kb = -1;

    // Parse the file buffer line by line
    char * line = file_buffer.get();
    char * line_next;
    while (line < file_buffer.get() + bytes_read) {
        // Find the end of the current line
        line_next = strchr(line, '\n');
        if (line_next != nullptr) {
            *line_next = '\0';
            line_next++;
        } else {
            line_next = file_buffer.get() + bytes_read;
        }

        long value;
        if (sscanf(line, "MemAvailable: %ld kB", &value) == 1) {
            *available_memory_kb = value;
        } else if (sscanf(line, "SwapFree: %ld kB", &value) == 1) {
            *free_swap_kb = value;
        } else if (sscanf(line, "HugePages_Total: %ld", &value) == 1) {
            huge_tlb_total_pages = value;
        } else if (sscanf(line, "HugePages_Free: %ld", &value) == 1) {
            huge_tlb_free_pages = value;
        } else if (sscanf(line, "Hugepagesize: %ld kB", &value) == 1) {
            huge_tlb_page_size = value;
        }

        line = line_next;
    }

    if (huge_tlb_total_pages != 0 && huge_tlb_total_pages != -1) {
        *available_memory_kb = huge_tlb_free_pages * huge_tlb_page_size;

        // Hugetlbfs pages are not swappable.
        *free_swap_kb = 0;
    }

    SN_LOG_DEBUG("%s: final available_memory_kb: %ld\n", __func__, *available_memory_kb);
    return true;
}
#endif // defined(__linux__)

static void sn_backend_cuda_device_get_memory(sn_backend_dev_t dev, size_t * free, size_t * total) {
    sn_backend_cuda_device_context * ctx = (sn_backend_cuda_device_context *)dev->context;
    sn_cuda_set_device(ctx->device);
    cudaError_t err = cudaMemGetInfo(free, total);
    if (err != cudaSuccess) {
        (void)cudaGetLastError();
        SN_LOG_WARN("%s: cudaMemGetInfo failed (%s), returning 0/0\n", __func__, cudaGetErrorString(err));
        *free = 0;
        *total = 0;
        return;
    }

// Linux UMA devices (e.g. GB10) share one address space, no per-seg split accounting
#if defined(__linux__) && !defined(SN_USE_HIP)
    // Check if this is a UMA (Unified Memory Architecture) system
    cudaDeviceProp prop;
    CUDA_CHECK(cudaGetDeviceProperties(&prop, sn_cuda_get_physical_device(ctx->device)));

    // Check if UMA is explicitly enabled via environment variable
    bool is_uma = prop.integrated > 0 || sn_cuda_unified_memory_enabled();

    if (is_uma) {
        // For UMA systems (like DGX Spark), use system memory info
        long available_memory_kb = 0;
        long free_swap_kb = 0;

        if (sn_backend_cuda_get_available_uma_memory(&available_memory_kb, &free_swap_kb) && available_memory_kb > 0) {
            *free = (size_t)available_memory_kb * 1024;
        } else {
            SN_LOG_ERROR("%s: /proc/meminfo reading failed, using cudaMemGetInfo\n", __func__);
        }
    }
#endif // defined(__linux__) && !defined(SN_USE_HIP)

    // virtual devices sharing one physical GPU share its memory pool; split it between them
    const int share_count = sn_cuda_physical_device_share_count(ctx->device);
    *free  /= share_count;
    *total /= share_count;
}

static enum sn_backend_dev_type sn_backend_cuda_device_get_type(sn_backend_dev_t dev) {
    sn_backend_cuda_device_context * ctx = (sn_backend_cuda_device_context *) dev->context;

    cudaDeviceProp prop;
    CUDA_CHECK(cudaGetDeviceProperties(&prop, sn_cuda_get_physical_device(ctx->device)));

    return prop.integrated
        ? SN_BACKEND_DEVICE_TYPE_IGPU
        : SN_BACKEND_DEVICE_TYPE_GPU;
}

static void sn_backend_cuda_device_get_props(sn_backend_dev_t dev, sn_backend_dev_props * props) {
    sn_backend_cuda_device_context * ctx = (sn_backend_cuda_device_context *)dev->context;

    props->name        = sn_backend_cuda_device_get_name(dev);
    props->description = sn_backend_cuda_device_get_description(dev);
    props->type        = sn_backend_cuda_device_get_type(dev);
    props->device_id   = ctx->pci_bus_id.empty() ? nullptr : ctx->pci_bus_id.c_str();
    sn_backend_cuda_device_get_memory(dev, &props->memory_free, &props->memory_total);

    const bool host_buffer = !sn_cuda_pinned_memory_disabled();
#ifdef SN_CUDA_NO_PEER_COPY
    bool events = false;
#else
    bool events = true;
#endif

    props->caps = {
        /* .async                 = */ true,
        /* .host_buffer           = */ host_buffer,
        /* .buffer_from_host_ptr  = */ false,
        /* .events                = */ events,
        /* .mmap_support          = */ props->type != SN_BACKEND_DEVICE_TYPE_IGPU,
    };
}

static sn_backend_t sn_backend_cuda_device_init_backend(sn_backend_dev_t dev, const char * params) {
    SN_UNUSED(params);
    sn_backend_cuda_device_context * ctx = (sn_backend_cuda_device_context *)dev->context;
    return sn_backend_cuda_init(ctx->device);
}

static sn_backend_buffer_type_t sn_backend_cuda_device_get_buffer_type(sn_backend_dev_t dev) {
    sn_backend_cuda_device_context * ctx = (sn_backend_cuda_device_context *)dev->context;
    return sn_backend_cuda_buffer_type(ctx->device);
}

static sn_backend_buffer_type_t sn_backend_cuda_device_get_host_buffer_type(sn_backend_dev_t dev) {
    SN_UNUSED(dev);
    return sn_backend_cuda_host_buffer_type();
}

// TODO: move these functions here
static bool sn_backend_cuda_device_supports_op(sn_backend_dev_t dev, const sn_tensor * op) {
    sn_backend_cuda_device_context * dev_ctx = (sn_backend_cuda_device_context *) dev->context;

    // check if all the sources are allocated on this device
    for (int i = 0; i < SN_MAX_SRC; i++) {
        if (op->src[i] && op->src[i]->buffer && sn_backend_buft_is_cuda(op->src[i]->buffer->buft)) {
            sn_backend_cuda_buffer_type_context * buft_ctx = (sn_backend_cuda_buffer_type_context *)op->src[i]->buffer->buft->context;
            if (buft_ctx->device != dev_ctx->device) {
                return false;
            }
        }
    }

    switch (op->op) {
        case SN_OP_UNARY:
            switch (sn_get_unary_op(op)) {
                case SN_UNARY_OP_ABS:
                case SN_UNARY_OP_SGN:
                case SN_UNARY_OP_NEG:
                case SN_UNARY_OP_STEP:
                case SN_UNARY_OP_GELU:
                case SN_UNARY_OP_SILU:
                case SN_UNARY_OP_RELU:
                case SN_UNARY_OP_SIGMOID:
                case SN_UNARY_OP_HARDSIGMOID:
                case SN_UNARY_OP_HARDSWISH:
                case SN_UNARY_OP_GELU_ERF:
                case SN_UNARY_OP_GELU_QUICK:
                case SN_UNARY_OP_TANH:
                case SN_UNARY_OP_EXP:
                case SN_UNARY_OP_EXPM1:
                case SN_UNARY_OP_SOFTPLUS:
                case SN_UNARY_OP_ELU:
                case SN_UNARY_OP_XIELU:
                case SN_UNARY_OP_FLOOR:
                case SN_UNARY_OP_CEIL:
                case SN_UNARY_OP_ROUND:
                case SN_UNARY_OP_TRUNC:
                    if (op->src[0]->type == SN_TYPE_BF16 && sn_get_unary_op(op) == SN_UNARY_OP_XIELU) {
                        return false;
                    }
                    return op->src[0]->type == SN_TYPE_F16 || op->src[0]->type == SN_TYPE_F32 || op->src[0]->type == SN_TYPE_BF16;
                default:
                    return false;
            }
        case SN_OP_GLU:
            switch (sn_get_glu_op(op)) {
                case SN_GLU_OP_REGLU:
                case SN_GLU_OP_GEGLU:
                case SN_GLU_OP_SWIGLU:
                case SN_GLU_OP_SWIGLU_OAI:
                case SN_GLU_OP_GEGLU_ERF:
                case SN_GLU_OP_GEGLU_QUICK:
                case SN_GLU_OP_SWIGLU_CLAMP:
                    if (op->src[0]->type == SN_TYPE_BF16 &&
                            (sn_get_glu_op(op) == SN_GLU_OP_SWIGLU_OAI || sn_get_glu_op(op) == SN_GLU_OP_SWIGLU_CLAMP)) {
                        return false;
                    }
                    if (op->src[0]->type == SN_TYPE_F16 && sn_get_glu_op(op) == SN_GLU_OP_SWIGLU_OAI) {
                        return false;
                    }
                    return sn_is_contiguous_1(op->src[0]);
                default:
                    return false;
            }
        case SN_OP_MUL_MAT:
        case SN_OP_MUL_MAT_ID:
            {
                struct sn_tensor * a = op->src[0];
                struct sn_tensor * b = op->src[1];
                if (a->nb[0] != sn_element_size(a) || b->nb[0] != sn_element_size(b)) {
                    return false; // TODO this could in principle be implemented though currently there is no use case.
                }
                if (b->type == SN_TYPE_F16 && a->type != SN_TYPE_F16 && !sn_cuda_op_mul_mat_use_fwht(op)) {
                    return false;
                }
                const int cc_dev = sn_cuda_info().devices[dev_ctx->device].cc;
                const bool f32_src1_ok = SN_CUDA_CC_IS_NVIDIA(cc_dev) && cc_dev < SN_CUDA_CC_AMPERE;
                const enum sn_prec prec_src1 = sn_prec_get_src(op, 1);
                const bool fp8_id_mmvf = op->op == SN_OP_MUL_MAT_ID &&
                    a->type == SN_TYPE_F8_E4M3 && b->type == SN_TYPE_F32 && op->type == SN_TYPE_F32 &&
                    sn_cuda_should_use_mmvf(a, cc_dev, sn_cuda_info().devices[dev_ctx->device].warp_size, b->ne[2]);
                if (prec_src1 == SN_PREC_F32 && !fp8_id_mmvf && (op->op == SN_OP_MUL_MAT_ID || !f32_src1_ok || a->type != SN_TYPE_F32)) {
                    return false;
                }
                if (prec_src1 == SN_PREC_BF16 && (op->op == SN_OP_MUL_MAT_ID || a->type != SN_TYPE_F32)) {
                    return false;
                }
#ifdef SN_USE_MUSA
                const int cc = sn_cuda_info().devices[dev_ctx->device].cc;
                if (b->ne[2]*b->ne[3] > 1 && !sn_is_transposed(a) && !sn_is_transposed(b)) {
                    if (SN_CUDA_CC_IS_QY1(cc) && op->op == SN_OP_MUL_MAT &&
                            a->type == SN_TYPE_F16 && b->type == SN_TYPE_F16) {
                        return false;
                    }
                    if (SN_CUDA_CC_IS_QY2(cc) && op->op == SN_OP_MUL_MAT_ID &&
                            a->type == SN_TYPE_Q2_K && b->type == SN_TYPE_F32) {
                        return false;
                    }
                }
#endif // SN_USE_MUSA
                switch (a->type) {
                    case SN_TYPE_F32:
                    case SN_TYPE_F16:
                    case SN_TYPE_Q1_0:
                    case SN_TYPE_Q2_0:
                    case SN_TYPE_PTQ1_0:
                    case SN_TYPE_Q4_0:
                    case SN_TYPE_Q4_1:
                    case SN_TYPE_Q5_0:
                    case SN_TYPE_Q5_1:
                    case SN_TYPE_Q8_0:
                    case SN_TYPE_MXFP4:
                    case SN_TYPE_NVFP4:
                    case SN_TYPE_F8_E4M3:
                    case SN_TYPE_Q2_K:
                    case SN_TYPE_Q3_K:
                    case SN_TYPE_Q4_K:
                    case SN_TYPE_Q5_K:
                    case SN_TYPE_Q6_K:
                    case SN_TYPE_Q8_K:
                    case SN_TYPE_IQ1_M:
                    case SN_TYPE_IQ1_S:
                    case SN_TYPE_IQ2_S:
                    case SN_TYPE_IQ2_XS:
                    case SN_TYPE_IQ2_XXS:
                    case SN_TYPE_IQ3_S:
                    case SN_TYPE_IQ3_XXS:
                    case SN_TYPE_IQ4_NL:
                    case SN_TYPE_IQ4_XS:
                    case SN_TYPE_BF16:
                        return true;
                    default:
                        return false;
                }
            }
        case SN_OP_OUT_PROD:
            return op->type == SN_TYPE_F32 && op->src[0]->type == SN_TYPE_F32 && op->src[1]->type == SN_TYPE_F32;
        case SN_OP_GET_ROWS:
            {
                switch (op->src[0]->type) {
                    case SN_TYPE_F16:
                    case SN_TYPE_F32:
                    case SN_TYPE_BF16:
                    case SN_TYPE_I32:
                    case SN_TYPE_Q1_0:
                    case SN_TYPE_Q2_0:
                    case SN_TYPE_PTQ1_0:
                    case SN_TYPE_Q4_0:
                    case SN_TYPE_Q4_1:
                    case SN_TYPE_Q5_0:
                    case SN_TYPE_Q5_1:
                    case SN_TYPE_Q8_0:
                    case SN_TYPE_F8_E4M3:
                    case SN_TYPE_Q2_K:
                    case SN_TYPE_Q3_K:
                    case SN_TYPE_Q4_K:
                    case SN_TYPE_Q5_K:
                    case SN_TYPE_Q6_K:
                    case SN_TYPE_IQ2_XXS:
                    case SN_TYPE_IQ2_XS:
                    case SN_TYPE_IQ2_S:
                    case SN_TYPE_IQ3_XXS:
                    case SN_TYPE_IQ3_S:
                    case SN_TYPE_IQ1_S:
                    case SN_TYPE_IQ1_M:
                    case SN_TYPE_IQ4_XS:
                        return true;
                    case SN_TYPE_IQ4_NL:
                    case SN_TYPE_MXFP4:
                        // 32-value sub-blocks, the row size does not guarantee
                        // the QK_K super-blocks the get_rows kernel iterates on
                        return op->src[0]->ne[0] % QK_K == 0;
                    default:
                        return false;
                }
            }
        case SN_OP_GET_ROWS_BACK:
            return op->type == SN_TYPE_F32 && op->src[0]->type == SN_TYPE_F32 && op->ne[2] == 1 && op->ne[3] == 1;
        case SN_OP_SET_ROWS:
            {
                return (
                           (
                               (op->type == SN_TYPE_F32 || op->type == SN_TYPE_F16 || op->type == SN_TYPE_BF16 || op->type == SN_TYPE_F8_E4M3 ||
                               op->type == SN_TYPE_Q4_0 || op->type == SN_TYPE_Q4_1 || op->type == SN_TYPE_Q5_0 ||
                               op->type == SN_TYPE_Q5_1 || op->type == SN_TYPE_Q8_0 || op->type == SN_TYPE_IQ4_NL) &&
                               (op->src[0]->type == SN_TYPE_F32 || op->src[0]->type == SN_TYPE_BF16)
                           ) || (
                               op->type == SN_TYPE_F16 && op->src[0]->type == SN_TYPE_F16
                           )
                       ) &&
                       (op->src[1]->type == SN_TYPE_I64 || op->src[1]->type == SN_TYPE_I32);
            }
        case SN_OP_SET:
            {
                const sn_type t = op->type;
                return (t == SN_TYPE_F32 || t == SN_TYPE_I32) &&
                    t == op->src[0]->type &&
                    t == op->src[1]->type;
            }
        case SN_OP_CPY:
            {
                sn_type src0_type = op->src[0]->type;
                sn_type src1_type = op->src[1]->type;
                if (src0_type == SN_TYPE_F8_E4M3 && src1_type == SN_TYPE_F8_E4M3) {
                    return true;
                }
                if ((src0_type == SN_TYPE_F32 || src0_type == SN_TYPE_F16 || src0_type == SN_TYPE_BF16) &&
                    src1_type == SN_TYPE_F8_E4M3) {
                    return true;
                }
                if (src0_type == SN_TYPE_F8_E4M3 && src1_type == SN_TYPE_F32) {
                    return true;
                }
                if ((src0_type == SN_TYPE_F32 || src0_type == SN_TYPE_BF16 || src0_type == SN_TYPE_F16) &&
                    (src1_type == SN_TYPE_F32 || src1_type == SN_TYPE_BF16 || src1_type == SN_TYPE_F16)
                ) {
                    return true;
                }
                if (src0_type == SN_TYPE_F32 && src1_type == SN_TYPE_Q8_0) {
                    return true;
                }
                if (src0_type == SN_TYPE_Q8_0 && src1_type == SN_TYPE_F32) {
                    return true;
                }
                if (src0_type == SN_TYPE_F32 && src1_type == SN_TYPE_Q4_0) {
                    return true;
                }
                if (src0_type == SN_TYPE_Q4_0 && src1_type == SN_TYPE_F32) {
                    return true;
                }
                if (src0_type == SN_TYPE_F32 && src1_type == SN_TYPE_Q4_1) {
                    return true;
                }
                if (src0_type == SN_TYPE_Q4_1 && src1_type == SN_TYPE_F32) {
                    return true;
                }
                if (src0_type == SN_TYPE_F32 && src1_type == SN_TYPE_Q5_0) {
                    return true;
                }
                if (src0_type == SN_TYPE_Q5_0 && src1_type == SN_TYPE_F32) {
                    return true;
                }
                if (src0_type == SN_TYPE_F32 && src1_type == SN_TYPE_Q5_1) {
                    return true;
                }
                if (src0_type == SN_TYPE_Q5_1 && src1_type == SN_TYPE_F32) {
                    return true;
                }
                if (src0_type == SN_TYPE_F32 && src1_type == SN_TYPE_IQ4_NL) {
                    return true;
                }
                if (src0_type == SN_TYPE_F32 && src1_type == SN_TYPE_I32) {
                    return true;
                }
                if (src0_type == SN_TYPE_I32 && src1_type == SN_TYPE_F32) {
                    return true;
                }
                if (src0_type == SN_TYPE_I32 && src1_type == SN_TYPE_I32) {
                    return true;
                }
                if (src0_type == src1_type && sn_is_contiguous(op->src[0]) && sn_is_contiguous(op->src[1])) {
                    return true;
                }
                return false;
            }
        case SN_OP_DUP:
                return true;
        case SN_OP_ARGMAX:
        case SN_OP_COUNT_EQUAL:
            return true;
        case SN_OP_REPEAT:
            {
                // the CUDA REPEAT path only implements F32/F16; other types assert at runtime
                sn_type src0_type = op->src[0]->type;
                return src0_type == SN_TYPE_F32 || src0_type == SN_TYPE_F16;
            }
        case SN_OP_REPEAT_BACK:
                return op->type == SN_TYPE_F32 && (op->src[0]->ne[2]*op->src[0]->ne[3]) <= (1 << 15);
        case SN_OP_CONCAT:
            {
                sn_type src0_type = op->src[0]->type;
                sn_type src1_type = op->src[1]->type;
                const int32_t dim = op->op_params[0];
                return src0_type == src1_type &&
                       src0_type == op->type &&
                       (
                           (
                               sn_is_quantized(src0_type) &&
                               (
                                   (
                                       dim == 3 &&
                                       sn_is_contiguous(op->src[0]) &&
                                       sn_is_contiguous(op->src[1])
                                   ) || (
                                       dim != 3 &&
                                       sn_is_contiguous_to_3(op->src[0]) &&
                                       sn_is_contiguous_to_3(op->src[1])
                                   )
                               ) &&
                               op->src[0]->ne[0] % sn_blck_size(src0_type) == 0 &&
                               op->src[1]->ne[0] % sn_blck_size(src0_type) == 0
                           ) || (
                               !sn_is_quantized(src0_type) &&
                               sn_blck_size(src0_type) == 1 &&
                               (
                                   sn_type_size(src0_type) == 1 ||
                                   sn_type_size(src0_type) == 2 ||
                                   sn_type_size(src0_type) == 4 ||
                                   sn_type_size(src0_type) == 8
                               )
                           )
                       );
            }
        case SN_OP_CONV_TRANSPOSE_1D:
            {
                sn_type src0_type = op->src[0]->type;
                sn_type src1_type = op->src[1]->type;
                if (src0_type == SN_TYPE_F32 && src1_type == SN_TYPE_F32) {
                    return true;
                }
                return false;
            }
        case SN_OP_COL2IM_1D:
            {
                sn_type src0_type = op->src[0]->type;
                return (src0_type == SN_TYPE_F32 || src0_type == SN_TYPE_F16 || src0_type == SN_TYPE_BF16) &&
                    op->type == src0_type &&
                    sn_is_contiguous(op->src[0]) &&
                    sn_is_contiguous(op);
            }
        case SN_OP_SILU_BACK:
            return sn_is_contiguous(op->src[0]) && op->src[0]->type == SN_TYPE_F32;
        case SN_OP_NORM:
        case SN_OP_L2_NORM:
            return sn_is_contiguous_rows(op->src[0]);
        case SN_OP_RMS_NORM:
            return (op->src[0]->type == SN_TYPE_F32 || op->src[0]->type == SN_TYPE_BF16) && op->type == op->src[0]->type &&
                   sn_is_contiguous_rows(op->src[0]);
        case SN_OP_RMS_NORM_BACK:
            return sn_is_contiguous(op->src[0]);
        case SN_OP_NONE:
        case SN_OP_RESHAPE:
        case SN_OP_VIEW:
        case SN_OP_PERMUTE:
        case SN_OP_TRANSPOSE:
        case SN_OP_ADD_ID:
        case SN_OP_SQR:
        case SN_OP_SQRT:
        case SN_OP_SIN:
        case SN_OP_COS:
        case SN_OP_LOG:
            return true;
        case SN_OP_SCALE:
            return (op->src[0]->type == SN_TYPE_F32 || op->src[0]->type == SN_TYPE_BF16) && op->type == op->src[0]->type &&
                   sn_is_contiguous_rows(op->src[0]);
        case SN_OP_CLAMP:
            return sn_is_contiguous_rows(op->src[0]) && (op->src[0]->type == SN_TYPE_F32 || op->src[0]->type == SN_TYPE_F16);
        case SN_OP_ADD:
        case SN_OP_SUB:
        case SN_OP_MUL:
        case SN_OP_DIV:
            if (op->src[0]->type == SN_TYPE_BF16 || op->src[1]->type == SN_TYPE_BF16 || op->type == SN_TYPE_BF16) {
                return op->src[0]->type == SN_TYPE_BF16 && op->type == SN_TYPE_BF16 &&
                    (op->src[1]->type == SN_TYPE_BF16 || op->src[1]->type == SN_TYPE_F32);
            }
            return (op->src[0]->type == SN_TYPE_F32 || op->src[0]->type == SN_TYPE_F16) &&
                   (op->src[1]->type == SN_TYPE_F32 || op->src[1]->type == SN_TYPE_F16) &&
                   (op->type         == SN_TYPE_F32 || op->type         == SN_TYPE_F16);
        case SN_OP_SSM_SCAN: {
            const int32_t K = sn_get_op_params_i32(op, 0);

            if (op->src[3]->ne[0] == 1) {
                // Mamba2
                // (kernel only supports (d_state == 64 || d_state == 96 || d_state == 128 || d_state == 256) && d_head % 16 == 0)
                const int64_t d_state = op->src[0]->ne[0];
                return (d_state == 64 || d_state == 96 || d_state == 128 || d_state == 256) && op->src[0]->ne[1] % 16 == 0;
            } else {
                if (K > 1) {
                    return false;
                }

                // Mamba
                // (kernel only supports d_state == 16, d_head == 1, n_head % 128 == 0, n_group == 1)
                return op->src[0]->ne[0] == 16 && op->src[0]->ne[1] == 1 && op->src[0]->ne[2] % 128 == 0 && op->src[4]->ne[1] == 1;
            }
        }
        case SN_OP_SSM_CONV: {
            // assumes d_inner % threads == 0
            return op->src[0]->ne[1] % 128 == 0;
        }
        case SN_OP_CONT:
            return true;
        case SN_OP_SOFT_MAX:
            return true;
        case SN_OP_SOFT_MAX_BACK: {
            float max_bias = 0.0f;
            memcpy(&max_bias, (const float *) op->op_params + 1, sizeof(float));
            return max_bias == 0.0f;
        }
        case SN_OP_ROLL:
            if(op->src[0]->type == SN_TYPE_F32) {
                return true;
            }
            return false;
        case SN_OP_ROPE:
        case SN_OP_ROPE_BACK: {
            return (op->src[0]->type == SN_TYPE_F32 || op->src[0]->type == SN_TYPE_F16 || op->src[0]->type == SN_TYPE_BF16) &&
                   op->type == op->src[0]->type &&
                   op->src[0]->nb[0] == sn_type_size(op->src[0]->type) && sn_is_contiguous_2(op->src[0]);
        }
        case SN_OP_IM2COL:
        case SN_OP_IM2COL_3D:
        case SN_OP_CONV_2D:
            return (sn_is_contiguous(op->src[0]) && sn_is_contiguous(op->src[1]));
        case SN_OP_CONV_3D:
            return (op->src[0]->type == SN_TYPE_F16 || op->src[0]->type == SN_TYPE_F32) &&
                   op->src[1]->type == SN_TYPE_F32 && op->type == SN_TYPE_F32 &&
                   sn_is_contiguous(op->src[0]) && sn_is_contiguous(op->src[1]) && sn_is_contiguous(op);
        case SN_OP_CONV_2D_DW:
            return (op->src[0]->type == SN_TYPE_F16 || op->src[0]->type == SN_TYPE_F32) &&
                   op->src[1]->type == SN_TYPE_F32 && op->type == SN_TYPE_F32;
        case SN_OP_CONV_TRANSPOSE_2D:
        case SN_OP_POOL_1D:
        case SN_OP_POOL_2D:
            return true;
        case SN_OP_ACC:
            // TODO: extend support like so:
            //return sn_is_contiguous_rows(op->src[0]) && sn_is_contiguous_rows(op->src[1]);
            return sn_is_contiguous(op->src[0]) && sn_is_contiguous(op->src[1]);
        case SN_OP_SUM:
            return sn_is_contiguously_allocated(op->src[0]);
        case SN_OP_TOP_K:
            return op->src[0]->ne[0] <= INT_MAX;
        case SN_OP_ARGSORT:
#ifndef SN_CUDA_USE_CUB
            {
                // bitonic path: the padded row must fit in shared memory
                int64_t ncols_pad = 1;
                while (ncols_pad < op->src[0]->ne[0]) {
                    ncols_pad *= 2;
                }
                return ncols_pad * sizeof(int) <= sn_cuda_info().devices[dev_ctx->device].smpb;
            }
#else
            return op->src[0]->ne[0] <= INT_MAX;
#endif
        case SN_OP_SUM_ROWS:
            return op->src[0]->type == SN_TYPE_F32 && op->type == SN_TYPE_F32 && sn_is_contiguous_rows(op->src[0]);
        case SN_OP_MEAN:
            return op->src[0]->type == SN_TYPE_F32 && op->type == SN_TYPE_F32 && sn_is_contiguous_rows(op->src[0]);
        case SN_OP_GROUP_NORM:
            return sn_is_contiguous(op->src[0]);
        case SN_OP_PAD:
            return true;
        case SN_OP_UPSCALE:
        case SN_OP_PAD_REFLECT_1D:
        case SN_OP_ARANGE:
        case SN_OP_TIMESTEP_EMBEDDING:
            return true;
        case SN_OP_LEAKY_RELU:
            return op->src[0]->type == SN_TYPE_F32 || op->src[0]->type == SN_TYPE_F16;
        case SN_OP_RWKV_WKV6:
        case SN_OP_GATED_LINEAR_ATTN:
        case SN_OP_RWKV_WKV7:
            return true;
        case SN_OP_GATED_DELTA_NET:
            // 头维只实现 8/16/32/64/128/256 六档；其余形状留给 CPU 后端，别落到内核里 abort。
            return sn_are_same_stride(op->src[0], op->src[1]) &&
                   (op->src[2]->ne[0] == 8 || op->src[2]->ne[0] == 16 ||
                    op->src[2]->ne[0] == 32 || op->src[2]->ne[0] == 64 ||
                    op->src[2]->ne[0] == 128 || op->src[2]->ne[0] == 256);
        case SN_OP_DSV4_HC_COMB:
            return op->src[0]->type == SN_TYPE_F32 && op->src[1]->type == SN_TYPE_F32 &&
                op->src[2]->type == SN_TYPE_F32 && op->type == SN_TYPE_F32;
        case SN_OP_DSV4_HC_PRE:
            return op->src[0]->type == SN_TYPE_F32 && op->src[1]->type == SN_TYPE_F32 &&
                op->type == SN_TYPE_F32;
        case SN_OP_DSV4_HC_POST:
            return op->src[0]->type == SN_TYPE_F32 && op->src[1]->type == SN_TYPE_F32 &&
                op->src[2]->type == SN_TYPE_F32 && (op->src[3] == nullptr || op->src[3]->type == SN_TYPE_F32) &&
                op->type == SN_TYPE_F32;
        case SN_OP_FLASH_ATTN_EXT:
            return sn_cuda_flash_attn_ext_supported(dev_ctx->device, op);
        case SN_OP_CROSS_ENTROPY_LOSS:
        case SN_OP_CROSS_ENTROPY_LOSS_BACK:
        case SN_OP_OPT_STEP_ADAMW:
        case SN_OP_OPT_STEP_SGD:
        case SN_OP_FILL:
        case SN_OP_CUMSUM:
        case SN_OP_TRI:
            return true;
        case SN_OP_DIAG:
            return op->src[0]->type == SN_TYPE_F32 || op->src[0]->type == SN_TYPE_F16;
        case SN_OP_SOLVE_TRI:
            return true;
        case SN_OP_LIGHTNING_INDEXER:
            return sn_cuda_lightning_indexer_supported(dev_ctx->device, op);
        case SN_OP_TOP_K_MASK:
            return op->type == SN_TYPE_F16 || op->type == SN_TYPE_F32;
        case SN_OP_SLEEP:
#if defined(SN_USE_HIP) || defined(SN_USE_MUSA)
            return false;
#else
            return true;
#endif // defined(SN_USE_HIP) || defined(SN_USE_MUSA)

        default:
            return false;
    }
}

static bool sn_backend_cuda_device_supports_buft(sn_backend_dev_t dev, sn_backend_buffer_type_t buft) {
    sn_backend_cuda_device_context * dev_ctx = (sn_backend_cuda_device_context *) dev->context;
    const bool integrated = sn_cuda_info().devices[dev_ctx->device].integrated;
    return (sn_backend_buft_is_cuda(buft) && buft->device == dev) || (integrated && sn_backend_buft_is_cuda_host(buft));
}

static int64_t get_op_batch_size(const sn_tensor * op) {
    switch (op->op) {
        case SN_OP_GET_ROWS:
            return 0;
        case SN_OP_MUL_MAT:
            return op->ne[1];
        case SN_OP_MUL_MAT_ID:
        case SN_OP_ROPE:
        case SN_OP_ROPE_BACK:
            return op->ne[2];
        default:
            return sn_nrows(op);
    }
}

static bool sn_backend_cuda_device_offload_op(sn_backend_dev_t dev, const sn_tensor * op) {
    sn_backend_cuda_device_context * dev_ctx = (sn_backend_cuda_device_context *) dev->context;

    return get_op_batch_size(op) >= dev_ctx->op_offload_min_batch_size;
}

static sn_backend_event_t sn_backend_cuda_device_event_new(sn_backend_dev_t dev) {
#ifdef SN_CUDA_NO_PEER_COPY
    SN_UNUSED(dev);
    return nullptr;
#else
    sn_backend_cuda_device_context * dev_ctx = (sn_backend_cuda_device_context *)dev->context;

    sn_cuda_set_device(dev_ctx->device);

    cudaEvent_t event;
    CUDA_CHECK(cudaEventCreateWithFlags(&event, cudaEventDisableTiming));

    return new sn_backend_event {
        /* .device  = */ dev,
        /* .context = */ event,
    };
#endif
}

static void sn_backend_cuda_device_event_free(sn_backend_dev_t dev, sn_backend_event_t event) {
    SN_UNUSED(dev);

    CUDA_CHECK(cudaEventDestroy((cudaEvent_t)event->context));
    delete event;
}

static void sn_backend_cuda_device_event_synchronize(sn_backend_dev_t dev, sn_backend_event_t event) {
    SN_UNUSED(dev);
    CUDA_CHECK(cudaEventSynchronize((cudaEvent_t)event->context));
}

static const sn_backend_device_i sn_backend_cuda_device_interface = {
    /* .get_name                = */ sn_backend_cuda_device_get_name,
    /* .get_description         = */ sn_backend_cuda_device_get_description,
    /* .get_memory              = */ sn_backend_cuda_device_get_memory,
    /* .get_type                = */ sn_backend_cuda_device_get_type,
    /* .get_props               = */ sn_backend_cuda_device_get_props,
    /* .init_backend            = */ sn_backend_cuda_device_init_backend,
    /* .get_buffer_type         = */ sn_backend_cuda_device_get_buffer_type,
    /* .get_host_buffer_type    = */ sn_backend_cuda_device_get_host_buffer_type,
    /* .buffer_from_host_ptr    = */ NULL,
    /* .supports_op             = */ sn_backend_cuda_device_supports_op,
    /* .supports_buft           = */ sn_backend_cuda_device_supports_buft,
    /* .offload_op              = */ sn_backend_cuda_device_offload_op,
    /* .event_new               = */ sn_backend_cuda_device_event_new,
    /* .event_free              = */ sn_backend_cuda_device_event_free,
    /* .event_synchronize       = */ sn_backend_cuda_device_event_synchronize,
};

// backend reg

struct sn_backend_cuda_reg_context {
    std::vector<sn_backend_dev_t> devices;
};

static const char * sn_backend_cuda_reg_get_name(sn_backend_reg_t reg) {
    SN_UNUSED(reg);
    return SN_CUDA_NAME;
}

static size_t sn_backend_cuda_reg_get_device_count(sn_backend_reg_t reg) {
    sn_backend_cuda_reg_context * ctx = (sn_backend_cuda_reg_context *)reg->context;
    return ctx->devices.size();
}

static sn_backend_dev_t sn_backend_cuda_reg_get_device(sn_backend_reg_t reg, size_t index) {
    sn_backend_cuda_reg_context * ctx = (sn_backend_cuda_reg_context *)reg->context;
    SN_ASSERT(index < ctx->devices.size());
    return ctx->devices[index];
}

static sn_backend_feature * sn_backend_cuda_get_features(sn_backend_reg_t reg) {
    static std::vector<sn_backend_feature> features = []() {
        std::vector<sn_backend_feature> features;
    #define _STRINGIFY(...) #__VA_ARGS__
    #define STRINGIFY(...) _STRINGIFY(__VA_ARGS__)

    #ifdef __CUDA_ARCH_LIST__
        features.push_back({ "ARCHS", STRINGIFY(__CUDA_ARCH_LIST__) });
    #endif

    #ifdef SN_CUDA_FORCE_MMQ
        features.push_back({ "FORCE_MMQ", "1" });
    #endif

    #ifdef SN_CUDA_FORCE_CUBLAS
        features.push_back({ "FORCE_CUBLAS", "1" });
    #endif

    #ifndef SN_USE_VMM
        features.push_back({ "NO_VMM", "1" });
    #endif

    #ifdef SN_CUDA_NO_PEER_COPY
        features.push_back({ "NO_PEER_COPY", "1" });
    #endif

    #ifdef SN_CUDA_USE_GRAPHS
        features.push_back({ "USE_GRAPHS", "1" });
    #endif

    #ifdef SN_CUDA_FA_QUANTS
        features.push_back({ "FA_QUANTS", SN_CUDA_FA_QUANTS });
    #endif

    {
        const auto & info = sn_cuda_info();
        bool has_fp8 = false;
        bool has_fp4 = false;
        for (int id = 0; id < info.device_count; ++id) {
            has_fp8 |= fp8_mma_hardware_available(info.devices[id].cc);
            has_fp4 |= blackwell_mma_available(info.devices[id].cc);
            if (has_fp8 && has_fp4) {
                break;
            }
        }
        if (has_fp8) {
            features.push_back({ "NATIVE_FP8", "1"});
        }
        if (has_fp4) {
            features.push_back({ "BLACKWELL_NATIVE_FP4", "1"});
        }
    }

    #undef _STRINGIFY
    #undef STRINGIFY

        features.push_back({ nullptr, nullptr });

        return features;
    }();

    return features.data();

    SN_UNUSED(reg);
}

static void * sn_backend_cuda_reg_get_proc_address(sn_backend_reg_t reg, const char * name) {
    SN_UNUSED(reg);
    if (strcmp(name, "sn_backend_comm_init") == 0) {
        return (void *)sn_backend_cuda_comm_init;
    }
    if (strcmp(name, "sn_backend_comm_free") == 0) {
        return (void *)sn_backend_cuda_comm_free;
    }
    if (strcmp(name, "sn_backend_comm_allreduce_tensor") == 0) {
        return (void *)sn_backend_cuda_comm_allreduce_tensor;
    }
#ifdef SN_USE_NCCL
    if (strcmp(name, "sn_backend_comm_init_rank") == 0) {
        return (void *)sn_backend_cuda_comm_init_rank;
    }
#endif // SN_USE_NCCL
    if (strcmp(name, "sn_backend_register_host_buffer") == 0) {
        return (void *)sn_backend_cuda_register_host_buffer;
    }
    if (strcmp(name, "sn_backend_unregister_host_buffer") == 0) {
        return (void *)sn_backend_cuda_unregister_host_buffer;
    }
    if (strcmp(name, "sn_backend_get_features") == 0) {
        return (void *)sn_backend_cuda_get_features;
    }
    return nullptr;
}

static const sn_backend_reg_i sn_backend_cuda_reg_interface = {
    /* .get_name          = */ sn_backend_cuda_reg_get_name,
    /* .get_device_count  = */ sn_backend_cuda_reg_get_device_count,
    /* .get_device        = */ sn_backend_cuda_reg_get_device,
    /* .get_proc_address  = */ sn_backend_cuda_reg_get_proc_address,
};

// backend registry
sn_backend_reg_t sn_backend_cuda_reg() {
    static sn_backend_reg reg;
    static bool initialized = false;

    {
        static std::mutex mutex;
        std::lock_guard<std::mutex> lock(mutex);
        if (!initialized) {
            sn_backend_cuda_reg_context * ctx = new sn_backend_cuda_reg_context;
            const int min_batch_size = sn_cuda_op_offload_min_batch();

            const sn_cuda_device_info & info = sn_cuda_info();
            const bool virtual_devices = info.device_count > info.physical_device_count;

            for (int i = 0; i < info.device_count; i++) {
                const int physical_id = info.devices[i].physical_device;

                sn_backend_cuda_device_context * dev_ctx = new sn_backend_cuda_device_context;
                dev_ctx->device = i;
                dev_ctx->name = SN_CUDA_NAME + std::to_string(i);
                dev_ctx->description = sn_cuda_device_description(i);

                char pci_bus_id[32] = {};
                CUDA_CHECK(cudaDeviceGetPCIBusId(pci_bus_id, sizeof(pci_bus_id), physical_id));
                dev_ctx->pci_bus_id = pci_bus_id;
                if (virtual_devices) {
                    // make the pci bus id unique for virtual devices
                    dev_ctx->pci_bus_id += "-v" + std::to_string(i);
                }
                for (char & c : dev_ctx->pci_bus_id) {
                    c = std::tolower(c);
                }
                dev_ctx->op_offload_min_batch_size = min_batch_size;

                sn_backend_dev_t dev = new sn_backend_device {
                    /* .iface   = */ sn_backend_cuda_device_interface,
                    /* .reg     = */ &reg,
                    /* .context = */ dev_ctx
                };
                ctx->devices.push_back(dev);
            }

            reg = sn_backend_reg {
                /* .api_version = */ SN_BACKEND_API_VERSION,
                /* .iface       = */ sn_backend_cuda_reg_interface,
                /* .context     = */ ctx
            };
        }

        initialized = true;
    }

    return &reg;
}

sn_backend_t sn_backend_cuda_init(int device) {
    if (device < 0 || device >= sn_backend_cuda_get_device_count()) {
        SN_LOG_ERROR("%s: invalid device %d\n", __func__, device);
        return nullptr;
    }

    sn_backend_cuda_context * ctx = new sn_backend_cuda_context(device);
    if (ctx == nullptr) {
        SN_LOG_ERROR("%s: failed to allocate context\n", __func__);
        return nullptr;
    }

    sn_backend_t cuda_backend = new sn_backend {
        /* .guid    = */ sn_backend_cuda_guid(),
        /* .iface   = */ sn_backend_cuda_interface,
        /* .device  = */ sn_backend_reg_dev_get(sn_backend_cuda_reg(), device),
        /* .context = */ ctx,
    };

    return cuda_backend;
}

SN_BACKEND_DL_IMPL(sn_backend_cuda_reg)
