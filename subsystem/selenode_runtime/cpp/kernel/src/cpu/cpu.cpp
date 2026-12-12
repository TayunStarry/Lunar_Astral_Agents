#include "selenode_backend.h"
#include "backend_impl.h"
#include "selenode_cpu.h"
#include "repack.h"
#include "traits.h"
#include "impl.h"
#include "amx/amx.h"

#include <cctype>
#include <string>
#include <vector>

#ifdef SN_USE_CPU_HBM
#    include "hbm.h"
#endif

#ifdef SN_USE_CPU_KLEIDIAI
#    include "kleidiai/kleidiai.h"
#endif

#ifdef SN_USE_CPU_RISCV64_SPACEMIT
#    include "spacemit/ime.h"
#endif

#if defined(_WIN32)
#    ifndef WIN32_LEAN_AND_MEAN
#        define WIN32_LEAN_AND_MEAN
#    endif
#    ifndef NOMINMAX
#        define NOMINMAX
#    endif
#    include <windows.h>
#else
#    include <unistd.h>
#endif

#if defined(__APPLE__)
#    include <sys/sysctl.h>
#    include <sys/types.h>
#endif

// sn-backend interface

std::vector<sn_backend_buffer_type_t> & sn_backend_cpu_get_extra_buffer_types() {
    static std::vector<sn_backend_buffer_type_t> bufts = []() {
        std::vector<sn_backend_buffer_type_t> bufts;

#if defined(__AMX_INT8__) && defined(__AVX512VNNI__)
        if (sn_backend_amx_buffer_type()) {
            bufts.push_back(sn_backend_amx_buffer_type());
        }
#endif

#ifdef SN_USE_CPU_RISCV64_SPACEMIT
        if (sn_backend_cpu_riscv64_spacemit_buffer_type()) {
            bufts.push_back(sn_backend_cpu_riscv64_spacemit_buffer_type());
        }
#endif

#ifdef SN_USE_CPU_KLEIDIAI
        if (sn_backend_cpu_kleidiai_buffer_type()) {
            bufts.push_back(sn_backend_cpu_kleidiai_buffer_type());
        }
#endif

#ifdef SN_USE_CPU_REPACK
        if (sn_backend_cpu_repack_buffer_type()) {
            bufts.push_back(sn_backend_cpu_repack_buffer_type());
        }
#endif

        return bufts;
    }();

    return bufts;
}

static sn_backend_buffer_type_t * sn_backend_cpu_device_get_extra_buffers_type(sn_backend_dev_t device) {
    static std::vector<sn_backend_buffer_type_t> extra_bufts = [] {
        std::vector<sn_backend_buffer_type_t> bufts = sn_backend_cpu_get_extra_buffer_types();
        bufts.push_back(nullptr);
        return bufts;
    }();

    return extra_bufts.data();

    SN_UNUSED(device);
}

static bool sn_backend_cpu_is_extra_buffer_type(sn_backend_buffer_type_t buft) {
    for (auto * extra : sn_backend_cpu_get_extra_buffer_types()) {
        if (extra == buft) {
            return true;
        }
    }
    return false;
}

// CPU backend - backend (stream)

struct sn_backend_cpu_context {
    int                 n_threads;
    sn_threadpool_t   threadpool;

    uint8_t *           work_data;
    size_t              work_size;

    sn_abort_callback abort_callback;
    void *              abort_callback_data;

    bool                use_ref;  // use reference implementation
};

static const char * sn_backend_cpu_get_name(sn_backend_t backend) {
    return "CPU";

    SN_UNUSED(backend);
}

static void sn_backend_cpu_free(sn_backend_t backend) {
    struct sn_backend_cpu_context * cpu_ctx = (struct sn_backend_cpu_context *)backend->context;
    delete[] cpu_ctx->work_data;
    delete cpu_ctx;
    delete backend;
}

struct sn_backend_plan_cpu {
    struct sn_cplan cplan;
    struct sn_cgraph cgraph;
};

static sn_backend_graph_plan_t sn_backend_cpu_graph_plan_create(sn_backend_t backend, const struct sn_cgraph * cgraph) {
    struct sn_backend_cpu_context * cpu_ctx = (struct sn_backend_cpu_context *)backend->context;

    struct sn_backend_plan_cpu * cpu_plan = new sn_backend_plan_cpu;

    cpu_plan->cplan = sn_graph_plan(cgraph, cpu_ctx->n_threads, cpu_ctx->threadpool);
    cpu_plan->cgraph = *cgraph; // FIXME: deep copy

    if (cpu_plan->cplan.work_size > 0) {
        cpu_plan->cplan.work_data = new uint8_t[cpu_plan->cplan.work_size];
        if (cpu_plan->cplan.work_data == NULL) {
            delete cpu_plan;
            return NULL;
        }
    }

    cpu_plan->cplan.abort_callback      = cpu_ctx->abort_callback;
    cpu_plan->cplan.abort_callback_data = cpu_ctx->abort_callback_data;
    cpu_plan->cplan.use_ref             = cpu_ctx->use_ref;

    return cpu_plan;
}

static void sn_backend_cpu_graph_plan_free(sn_backend_t backend, sn_backend_graph_plan_t plan) {
    struct sn_backend_plan_cpu * cpu_plan = (struct sn_backend_plan_cpu *)plan;

    delete[] cpu_plan->cplan.work_data;
    delete cpu_plan;

    SN_UNUSED(backend);
}

static enum sn_status sn_backend_cpu_graph_plan_compute(sn_backend_t backend, sn_backend_graph_plan_t plan) {
    struct sn_backend_plan_cpu * cpu_plan = (struct sn_backend_plan_cpu *)plan;

    return sn_graph_compute(&cpu_plan->cgraph, &cpu_plan->cplan);

    SN_UNUSED(backend);
}

static enum sn_status sn_backend_cpu_graph_compute(sn_backend_t backend, struct sn_cgraph * cgraph) {
    struct sn_backend_cpu_context * cpu_ctx = (struct sn_backend_cpu_context *)backend->context;

    struct sn_cplan cplan = sn_graph_plan(cgraph, cpu_ctx->n_threads, cpu_ctx->threadpool);

    if (cpu_ctx->work_size < cplan.work_size) {
        delete[] cpu_ctx->work_data;
        cpu_ctx->work_data = new uint8_t[cplan.work_size];
        if (cpu_ctx->work_data == NULL) {
            cpu_ctx->work_size = 0;
            return SN_STATUS_ALLOC_FAILED;
        }
        cpu_ctx->work_size = cplan.work_size;
    }
    cplan.work_data = (uint8_t *)cpu_ctx->work_data;

    cplan.abort_callback      = cpu_ctx->abort_callback;
    cplan.abort_callback_data = cpu_ctx->abort_callback_data;
    cplan.use_ref             = cpu_ctx->use_ref;

    return sn_graph_compute(cgraph, &cplan);
}

static const struct sn_backend_i sn_backend_cpu_i = {
    /* .get_name                = */ sn_backend_cpu_get_name,
    /* .free                    = */ sn_backend_cpu_free,
    /* .set_tensor_async        = */ NULL,
    /* .get_tensor_async        = */ NULL,
    /* .set_tensor_2d_async     = */ NULL,
    /* .get_tensor_2d_async     = */ NULL,
    /* .cpy_tensor_async        = */ NULL,
    /* .synchronize             = */ NULL,
    /* .graph_plan_create       = */ sn_backend_cpu_graph_plan_create,
    /* .graph_plan_free         = */ sn_backend_cpu_graph_plan_free,
    /* .graph_plan_update       = */ NULL,
    /* .graph_plan_compute      = */ sn_backend_cpu_graph_plan_compute,
    /* .graph_compute           = */ sn_backend_cpu_graph_compute,
    /* .event_record            = */ NULL,
    /* .event_wait              = */ NULL,
    /* .graph_optimize          = */ NULL,
};

static sn_guid_t sn_backend_cpu_guid(void) {
    static sn_guid guid = { 0xaa, 0x67, 0xc7, 0x43, 0x96, 0xe6, 0xa3, 0x8a, 0xe3, 0xaf, 0xea, 0x92, 0x36, 0xbc, 0xfc, 0x89 };
    return &guid;
}

sn_backend_t sn_backend_cpu_init(void) {
    // initialize CPU backend now to avoid slowing the first graph computation
    sn_cpu_init();

    struct sn_backend_cpu_context * ctx = new sn_backend_cpu_context;
    if (ctx == NULL) {
        return NULL;
    }

    ctx->n_threads           = SN_DEFAULT_N_THREADS;
    ctx->threadpool          = NULL;
    ctx->work_data           = NULL;
    ctx->work_size           = 0;
    ctx->abort_callback      = NULL;
    ctx->abort_callback_data = NULL;
    ctx->use_ref             = false;

    sn_backend_t cpu_backend = new sn_backend {
        /* .guid    = */ sn_backend_cpu_guid(),
        /* .iface   = */ sn_backend_cpu_i,
        /* .device  = */ sn_backend_reg_dev_get(sn_backend_cpu_reg(), 0),
        /* .context = */ ctx,
    };

    if (cpu_backend == NULL) {
        delete ctx;
        return NULL;
    }

    return cpu_backend;
}

bool sn_backend_is_cpu(sn_backend_t backend) {
    return backend != NULL && sn_guid_matches(backend->guid, sn_backend_cpu_guid());
}

void sn_backend_cpu_set_n_threads(sn_backend_t backend_cpu, int n_threads) {
    SN_ASSERT(sn_backend_is_cpu(backend_cpu));

    struct sn_backend_cpu_context * ctx = (struct sn_backend_cpu_context *)backend_cpu->context;
    ctx->n_threads = n_threads;
}

void sn_backend_cpu_set_threadpool(sn_backend_t backend_cpu, sn_threadpool_t threadpool) {
    SN_ASSERT(sn_backend_is_cpu(backend_cpu));

    struct sn_backend_cpu_context * ctx = (struct sn_backend_cpu_context *)backend_cpu->context;

    if (ctx->threadpool && ctx->threadpool != threadpool) {
        // already had a different threadpool, pause/suspend it before switching
        sn_threadpool_pause(ctx->threadpool);
    }
    ctx->threadpool = threadpool;
}

void sn_backend_cpu_set_abort_callback(sn_backend_t backend_cpu, sn_abort_callback abort_callback, void * abort_callback_data) {
    SN_ASSERT(sn_backend_is_cpu(backend_cpu));

    struct sn_backend_cpu_context * ctx = (struct sn_backend_cpu_context *)backend_cpu->context;
    ctx->abort_callback = abort_callback;
    ctx->abort_callback_data = abort_callback_data;
}

void sn_backend_cpu_set_use_ref(sn_backend_t backend_cpu, bool use_ref) {
    SN_ASSERT(sn_backend_is_cpu(backend_cpu));

    struct sn_backend_cpu_context * ctx = (struct sn_backend_cpu_context *)backend_cpu->context;
    ctx->use_ref = use_ref;
}

// CPU backend - device

struct sn_backend_cpu_device_context {
    std::string description = "CPU";

    sn_backend_cpu_device_context() {
#ifdef __APPLE__
        size_t len = 0;
        if (!sysctlbyname("machdep.cpu.brand_string", NULL, &len, NULL, 0)) {
            description.resize(len);
            sysctlbyname("machdep.cpu.brand_string", &description[0], &len, NULL, 0); // NOLINT
        }
#elif defined(__linux__)
        FILE * f = fopen("/proc/cpuinfo", "r");
        if (f) {
            char buf[1024];
            while (fgets(buf, sizeof(buf), f)) {
                if (strncmp(buf, "model name", 10) == 0) {
                    char * p = strchr(buf, ':');
                    if (p) {
                        p++;
                        while (std::isspace(*p)) {
                            p++;
                        }
                        while (std::isspace(p[strlen(p) - 1])) {
                            p[strlen(p) - 1] = '\0';
                        }
                        description = p;
                        break;
                    }
                }
            }
            fclose(f);
        }
#elif defined(_WIN32)
        HKEY hKey;
        if (RegOpenKeyEx(HKEY_LOCAL_MACHINE,
                        TEXT("HARDWARE\\DESCRIPTION\\System\\CentralProcessor\\0"),
                        0,
                        KEY_READ,
                        &hKey) == ERROR_SUCCESS) {
            DWORD cpu_brand_size = 0;
            if (RegQueryValueExA(hKey,
                                "ProcessorNameString",
                                NULL,
                                NULL,
                                NULL,
                                &cpu_brand_size) == ERROR_SUCCESS) {
                description.resize(cpu_brand_size);
                if (RegQueryValueExA(hKey,
                                    "ProcessorNameString",
                                    NULL,
                                    NULL,
                                    (LPBYTE)&description[0], // NOLINT
                                    &cpu_brand_size) == ERROR_SUCCESS) {
                    if (description.find('\0') != std::string::npos) {
                        description.resize(description.find('\0'));
                    }
                }
            }
            RegCloseKey(hKey);
        }
#endif
    }
};

static const char * sn_backend_cpu_device_get_name(sn_backend_dev_t dev) {
    return "CPU";

    SN_UNUSED(dev);
}

static const char * sn_backend_cpu_device_get_description(sn_backend_dev_t dev) {
    struct sn_backend_cpu_device_context * ctx = (struct sn_backend_cpu_device_context *)dev->context;

    return ctx->description.c_str();
}

static void sn_backend_cpu_device_get_memory(sn_backend_dev_t dev, size_t * free, size_t * total) {
#ifdef _WIN32
    MEMORYSTATUSEX status;
    status.dwLength = sizeof(status);
    GlobalMemoryStatusEx(&status);
    *total = status.ullTotalPhys;
    *free = status.ullAvailPhys;
#else
    long pages = sysconf(_SC_PHYS_PAGES);
    long page_size = sysconf(_SC_PAGE_SIZE);
    *total = pages * page_size;

    // "free" system memory is ill-defined, for practical purposes assume that all of it is free:
    *free = *total;
#endif // _WIN32

    SN_UNUSED(dev);
}

static enum sn_backend_dev_type sn_backend_cpu_device_get_type(sn_backend_dev_t dev) {
    return SN_BACKEND_DEVICE_TYPE_CPU;

    SN_UNUSED(dev);
}

static void sn_backend_cpu_device_get_props(sn_backend_dev_t dev, struct sn_backend_dev_props * props) {
    props->name        = sn_backend_cpu_device_get_name(dev);
    props->description = sn_backend_cpu_device_get_description(dev);
    props->type        = sn_backend_cpu_device_get_type(dev);
    sn_backend_cpu_device_get_memory(dev, &props->memory_free, &props->memory_total);
    props->caps = {
        /* .async                 = */ false,
        /* .host_buffer           = */ false,
        /* .buffer_from_host_ptr  = */ true,
        /* .events                = */ false,
        /* .mmap_support          = */ true,
    };
}

static sn_backend_t sn_backend_cpu_device_init_backend(sn_backend_dev_t dev, const char * params) {
    return sn_backend_cpu_init();

    SN_UNUSED(dev);
    SN_UNUSED(params);
}

static sn_backend_buffer_type_t sn_backend_cpu_device_get_buffer_type(sn_backend_dev_t dev) {
    return sn_backend_cpu_buffer_type();

    SN_UNUSED(dev);
}

static sn_backend_buffer_t sn_backend_cpu_device_buffer_from_host_ptr(sn_backend_dev_t dev, void * ptr, size_t size, size_t max_tensor_size) {
    return sn_backend_cpu_buffer_from_ptr(ptr, size);

    SN_UNUSED(dev);
    SN_UNUSED(max_tensor_size);
}

static bool sn_backend_cpu_device_supports_op(sn_backend_dev_t dev, const struct sn_tensor * op) {
    const struct sn_tensor * src0 = op->src[0];
    const struct sn_tensor * src1 = op->src[1];

    if (op->op == SN_OP_NONE || op->op == SN_OP_RESHAPE || op->op == SN_OP_VIEW || op->op == SN_OP_PERMUTE || op->op == SN_OP_TRANSPOSE) {
        return true;
    }

    // check extra buffer types
    // note: only the first sources are checked for extra buffer types to reduce overhead, increase if necessary
    for (int i = 0; i < 4; i++) {
        if (op->src[i] && op->src[i]->buffer &&
            sn_backend_cpu_is_extra_buffer_type(op->src[i]->buffer->buft)) {
            auto * buf_extra = (sn::cpu::extra_buffer_type *) op->src[i]->buffer->buft->context;
            return buf_extra->supports_op(dev, op);
        }
    }

    switch (op->op) {
        case SN_OP_CPY:
        case SN_OP_SET_ROWS:
            return
                op->type != SN_TYPE_IQ3_XXS &&
                op->type != SN_TYPE_IQ3_S   &&
                op->type != SN_TYPE_IQ2_XXS &&
                op->type != SN_TYPE_IQ2_XS  &&
                op->type != SN_TYPE_IQ2_S   &&
                op->type != SN_TYPE_IQ1_S   &&
                op->type != SN_TYPE_IQ1_M; // missing type_traits.from_float
        case SN_OP_MUL_MAT:
            if (sn_get_op_params_i32(op, 1) == SN_HINT_SRC0_IS_HADAMARD &&
                src0->type == SN_TYPE_F32 && op->type == SN_TYPE_F32) {
                return src1->type == SN_TYPE_F32 || src1->type == SN_TYPE_F16;
            }
            // F16 or BF16 in src1 is widened into the F32 work buffer
            return src1->type == SN_TYPE_F32 ||
                   src1->type == sn_get_type_traits_cpu(src0->type)->vec_dot_type ||
                   ((src1->type == SN_TYPE_F16 || src1->type == SN_TYPE_BF16) &&
                    sn_get_type_traits_cpu(src0->type)->vec_dot_type == SN_TYPE_F32);
        case SN_OP_SOFT_MAX_BACK: {
            if (op->src[0]->type != SN_TYPE_F32 || op->src[1]->type != SN_TYPE_F32) {
                return false;
            }
            float max_bias = 0.0f;

            memcpy(&max_bias, (const float *) op->op_params + 1, sizeof(float));

            return max_bias == 0.0f;
        }
        case SN_OP_IM2COL_BACK:
            return src0->type == SN_TYPE_F32 && (src1->type == SN_TYPE_F32 || src1->type == SN_TYPE_F16);
        case SN_OP_GET_ROWS_BACK:
            return src0->type == SN_TYPE_F32 || src0->type == SN_TYPE_F16;
        case SN_OP_OUT_PROD:
            return (src0->type == SN_TYPE_F32 ||
                    ((src0->type == SN_TYPE_F16 || sn_is_quantized(src0->type)) && src0->ne[2] == src1->ne[2] && src0->ne[3] == src1->ne[3])) &&
                src1->type == SN_TYPE_F32 && op->type == SN_TYPE_F32;
        case SN_OP_CONV_2D:
            return sn_is_contiguous(op->src[0]);
        case SN_OP_SSM_SCAN:
            return sn_get_op_params_i32(op, 0) == 1 || op->src[3]->ne[0] == 1;
        default:
            return true;
    }
}

static bool sn_backend_cpu_device_supports_buft(sn_backend_dev_t dev, sn_backend_buffer_type_t buft) {
    return sn_backend_buft_is_host(buft) || sn_backend_cpu_is_extra_buffer_type(buft);
    SN_UNUSED(dev);
}

static const struct sn_backend_device_i sn_backend_cpu_device_i = {
    /* .get_name             = */ sn_backend_cpu_device_get_name,
    /* .get_description      = */ sn_backend_cpu_device_get_description,
    /* .get_memory           = */ sn_backend_cpu_device_get_memory,
    /* .get_type             = */ sn_backend_cpu_device_get_type,
    /* .get_props            = */ sn_backend_cpu_device_get_props,
    /* .init_backend         = */ sn_backend_cpu_device_init_backend,
    /* .get_buffer_type      = */ sn_backend_cpu_device_get_buffer_type,
    /* .get_host_buffer_type = */ NULL,
    /* .buffer_from_host_ptr = */ sn_backend_cpu_device_buffer_from_host_ptr,
    /* .supports_op          = */ sn_backend_cpu_device_supports_op,
    /* .supports_buft        = */ sn_backend_cpu_device_supports_buft,
    /* .offload_op           = */ NULL,
    /* .event_new            = */ NULL,
    /* .event_free           = */ NULL,
    /* .event_synchronize    = */ NULL,
};

// CPU backend - backend (reg)

static const char * sn_backend_cpu_reg_get_name(sn_backend_reg_t reg) {
    return "CPU";

    SN_UNUSED(reg);
}

static size_t sn_backend_cpu_reg_get_device_count(sn_backend_reg_t reg) {
    return 1;

    SN_UNUSED(reg);
}

static sn_backend_dev_t sn_backend_cpu_reg_get_device(sn_backend_reg_t reg, size_t index) {
    SN_ASSERT(index == 0);

    static sn_backend_cpu_device_context ctx;
    static sn_backend_device sn_backend_cpu_device = {
        /* .iface   = */ sn_backend_cpu_device_i,
        /* .reg     = */ reg,
        /* .context = */ &ctx,
    };

    return &sn_backend_cpu_device;
}

// This is intended to replace the the sn_cpu_has_* functions when loading the CPU backend dynamically,
// and additionally to allow other backends to expose their own list of features that applications can query using the same API
static sn_backend_feature * sn_backend_cpu_get_features(sn_backend_reg_t reg) {
    static std::vector<sn_backend_feature> features = []() {
        sn_cpu_init();

        std::vector<sn_backend_feature> features;
        if (sn_cpu_has_sse3()) {
            features.push_back({ "SSE3", "1" });
        }
        if (sn_cpu_has_ssse3()) {
            features.push_back({ "SSSE3", "1" });
        }
        if (sn_cpu_has_avx()) {
            features.push_back({ "AVX", "1" });
        }
        if (sn_cpu_has_avx_vnni()) {
            features.push_back({ "AVX_VNNI", "1" });
        }
        if (sn_cpu_has_avx2()) {
            features.push_back({ "AVX2", "1" });
        }
        if (sn_cpu_has_f16c()) {
            features.push_back({ "F16C", "1" });
        }
        if (sn_cpu_has_fma()) {
            features.push_back({ "FMA", "1" });
        }
        if (sn_cpu_has_bmi2()) {
            features.push_back({ "BMI2", "1" });
        }
        if (sn_cpu_has_avx512()) {
            features.push_back({ "AVX512", "1" });
        }
        if (sn_cpu_has_avx512_vbmi()) {
            features.push_back({ "AVX512_VBMI", "1" });
        }
        if (sn_cpu_has_avx512_vnni()) {
            features.push_back({ "AVX512_VNNI", "1" });
        }
        if (sn_cpu_has_avx512_bf16()) {
            features.push_back({ "AVX512_BF16", "1" });
        }
        if (sn_cpu_has_amx_int8()) {
            features.push_back({ "AMX_INT8", "1" });
        }
        if (sn_cpu_has_neon()) {
            features.push_back({ "NEON", "1" });
        }
        if (sn_cpu_has_arm_fma()) {
            features.push_back({ "ARM_FMA", "1" });
        }
        if (sn_cpu_has_fp16_va()) {
            features.push_back({ "FP16_VA", "1" });
        }
        if (sn_cpu_has_matmul_int8()) {
            features.push_back({ "MATMUL_INT8", "1" });
        }
        if (sn_cpu_has_sve()) {
            features.push_back({ "SVE", "1" });
        }
        if (sn_cpu_has_dotprod()) {
            features.push_back({ "DOTPROD", "1" });
        }
        if (sn_cpu_get_sve_cnt() > 0) {
            static std::string sve_cnt = std::to_string(sn_cpu_get_sve_cnt());
            features.push_back({ "SVE_CNT", sve_cnt.c_str() });
        }
        if (sn_cpu_has_sme()) {
            features.push_back({ "SME", "1" });
        }
        if (sn_cpu_has_sme2()) {
            features.push_back({ "SME2", "1" });
        }
        if (sn_cpu_has_riscv_v()) {
            features.push_back({ "RISCV_V", "1" });
        }
        if (sn_cpu_get_rvv_vlen() > 0) {
            static std::string rvv_vlen = std::to_string(sn_cpu_get_rvv_vlen());
            features.push_back({ "RVV_VLEN", rvv_vlen.c_str() });
        }
        if (sn_cpu_has_vsx()) {
            features.push_back({ "VSX", "1" });
        }
        if (sn_cpu_has_vxe()) {
            features.push_back({ "VXE", "1" });
        }
        if (sn_cpu_has_wasm_simd()) {
            features.push_back({ "WASM_SIMD", "1" });
        }
        if (sn_cpu_has_sgemm()) {
            features.push_back({ "SGEMM", "1" });
        }
    #ifdef SN_USE_ACCELERATE
        features.push_back({ "ACCELERATE", "1" });
    #endif
    #ifdef SN_USE_CPU_HBM
        features.push_back({ "CPU_HBM", "1" });
    #endif
    #ifdef SN_USE_OPENMP
        features.push_back({ "OPENMP", "1" });
    #endif
    #ifdef SN_USE_CPU_KLEIDIAI
        features.push_back({ "KLEIDIAI", "1" });
    #endif
    #ifdef SN_USE_CPU_REPACK
        features.push_back({ "REPACK", "1" });
    #endif

        features.push_back({ nullptr, nullptr });

        return features;
    }();

    return features.data();

    SN_UNUSED(reg);
}

static void * sn_backend_cpu_get_proc_address(sn_backend_reg_t reg, const char * name) {
    if (strcmp(name, "sn_backend_set_n_threads") == 0) {
        sn_backend_set_n_threads_t fct = sn_backend_cpu_set_n_threads;
        return (void *)fct;
    }
    if (strcmp(name, "sn_backend_dev_get_extra_bufts") == 0) {
        sn_backend_dev_get_extra_bufts_t fct = sn_backend_cpu_device_get_extra_buffers_type;
        return (void *)fct;
    }
    if (strcmp(name, "sn_backend_get_features") == 0) {
        return (void *)sn_backend_cpu_get_features;
    }
    if (strcmp(name, "sn_backend_set_abort_callback") == 0) {
        return (void *)sn_backend_cpu_set_abort_callback;
    }
    if (strcmp(name, "sn_backend_cpu_numa_init") == 0) {
        return (void *)sn_numa_init;
    }
    if (strcmp(name, "sn_backend_cpu_is_numa") == 0) {
        return (void *)sn_is_numa;
    }
    if (strcmp(name, "sn_backend_cpu_set_use_ref") == 0) {
        return (void *)sn_backend_cpu_set_use_ref;
    }

    // threadpool - TODO:  move to sn-base
    if (strcmp(name, "sn_threadpool_new") == 0) {
        return (void *)sn_threadpool_new;
    }
    if (strcmp(name, "sn_threadpool_free") == 0) {
        return (void *)sn_threadpool_free;
    }
    if (strcmp(name, "sn_backend_cpu_set_threadpool") == 0) {
        return (void *)sn_backend_cpu_set_threadpool;
    }

    return NULL;

    SN_UNUSED(reg);
}

static const struct sn_backend_reg_i sn_backend_cpu_reg_i = {
    /* .get_name         = */ sn_backend_cpu_reg_get_name,
    /* .get_device_count = */ sn_backend_cpu_reg_get_device_count,
    /* .get_device       = */ sn_backend_cpu_reg_get_device,
    /* .get_proc_address = */ sn_backend_cpu_get_proc_address,
};

sn_backend_reg_t sn_backend_cpu_reg(void) {
    // init CPU feature detection
    sn_cpu_init();

    static struct sn_backend_reg sn_backend_cpu_reg = {
        /* .api_version = */ SN_BACKEND_API_VERSION,
        /* .iface       = */ sn_backend_cpu_reg_i,
        /* .context     = */ NULL,
    };

    return &sn_backend_cpu_reg;
}

SN_BACKEND_DL_IMPL(sn_backend_cpu_reg)
