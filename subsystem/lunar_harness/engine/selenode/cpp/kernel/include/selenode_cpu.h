#pragma once

#include "selenode_kernel.h"
#include "selenode_backend.h"

#ifdef  __cplusplus
extern "C" {
#endif

    // the compute plan that needs to be prepared for sn_graph_compute()
    // work_size 由 sn_graph_plan() 决定，work_data 由调用方在计算前分配
    struct sn_cplan {
        size_t    work_size; // size of work buffer, calculated by `sn_graph_plan()`
        uint8_t * work_data; // work buffer, to be allocated by caller before calling to `sn_graph_compute()`

        int n_threads;
        struct sn_threadpool * threadpool;

        // abort sn_graph_compute when true
        sn_abort_callback abort_callback;
        void *              abort_callback_data;

        // use only reference implementations
        bool use_ref;
    };

    // numa strategies
    enum sn_numa_strategy {
        SN_NUMA_STRATEGY_DISABLED   = 0,
        SN_NUMA_STRATEGY_DISTRIBUTE = 1,
        SN_NUMA_STRATEGY_ISOLATE    = 2,
        SN_NUMA_STRATEGY_NUMACTL    = 3,
        SN_NUMA_STRATEGY_MIRROR     = 4,
        SN_NUMA_STRATEGY_COUNT
    };

    SN_BACKEND_API void    sn_numa_init(enum sn_numa_strategy numa); // call once for better performance on NUMA systems
    SN_BACKEND_API bool    sn_is_numa(void); // true if init detected that system has >1 NUMA node

    SN_BACKEND_API struct sn_tensor * sn_new_i32(struct sn_context * ctx, int32_t value);
    SN_BACKEND_API struct sn_tensor * sn_new_f32(struct sn_context * ctx, float value);

    SN_BACKEND_API struct sn_tensor * sn_set_i32 (struct sn_tensor * tensor, int32_t value);
    SN_BACKEND_API struct sn_tensor * sn_set_f32 (struct sn_tensor * tensor, float value);

    SN_BACKEND_API int32_t sn_get_i32_1d(const struct sn_tensor * tensor, int i);
    SN_BACKEND_API void    sn_set_i32_1d(const struct sn_tensor * tensor, int i, int32_t value);

    SN_BACKEND_API int32_t sn_get_i32_nd(const struct sn_tensor * tensor, int i0, int i1, int i2, int i3);
    SN_BACKEND_API void    sn_set_i32_nd(const struct sn_tensor * tensor, int i0, int i1, int i2, int i3, int32_t value);

    SN_BACKEND_API float   sn_get_f32_1d(const struct sn_tensor * tensor, int i);
    SN_BACKEND_API void    sn_set_f32_1d(const struct sn_tensor * tensor, int i, float value);

    SN_BACKEND_API float   sn_get_f32_nd(const struct sn_tensor * tensor, int i0, int i1, int i2, int i3);
    SN_BACKEND_API void    sn_set_f32_nd(const struct sn_tensor * tensor, int i0, int i1, int i2, int i3, float value);

    SN_BACKEND_API struct sn_threadpool *      sn_threadpool_new           (struct sn_threadpool_params  * params);
    SN_BACKEND_API void                          sn_threadpool_free          (struct sn_threadpool * threadpool);
    SN_BACKEND_API int                           sn_threadpool_get_n_threads (struct sn_threadpool * threadpool);
    SN_BACKEND_API void                          sn_threadpool_pause         (struct sn_threadpool * threadpool);
    SN_BACKEND_API void                          sn_threadpool_resume        (struct sn_threadpool * threadpool);

    // sn_graph_plan() has to be called before sn_graph_compute()
    // when plan.work_size > 0, caller must allocate memory for plan.work_data
    SN_BACKEND_API struct sn_cplan sn_graph_plan(
                  const struct sn_cgraph * cgraph,
                                       int   n_threads, /* = SN_DEFAULT_N_THREADS */
                    struct sn_threadpool * threadpool /* = NULL */ );
    SN_BACKEND_API enum sn_status  sn_graph_compute(struct sn_cgraph * cgraph, struct sn_cplan * cplan);

    // same as sn_graph_compute() but the work data is allocated as a part of the context
    // note: the drawback of this API is that you must have ensured that the context has enough memory for the work data
    SN_BACKEND_API enum sn_status  sn_graph_compute_with_ctx(struct sn_context * ctx, struct sn_cgraph * cgraph, int n_threads);

    //
    // system info
    //

    // x86
    SN_BACKEND_API int sn_cpu_has_sse3       (void);
    SN_BACKEND_API int sn_cpu_has_ssse3      (void);
    SN_BACKEND_API int sn_cpu_has_avx        (void);
    SN_BACKEND_API int sn_cpu_has_avx_vnni   (void);
    SN_BACKEND_API int sn_cpu_has_avx2       (void);
    SN_BACKEND_API int sn_cpu_has_bmi2       (void);
    SN_BACKEND_API int sn_cpu_has_f16c       (void);
    SN_BACKEND_API int sn_cpu_has_fma        (void);
    SN_BACKEND_API int sn_cpu_has_avx512     (void);
    SN_BACKEND_API int sn_cpu_has_avx512_vbmi(void);
    SN_BACKEND_API int sn_cpu_has_avx512_vnni(void);
    SN_BACKEND_API int sn_cpu_has_avx512_bf16(void);
    SN_BACKEND_API int sn_cpu_has_amx_int8   (void);
    // ARM
    SN_BACKEND_API int sn_cpu_has_neon       (void);
    SN_BACKEND_API int sn_cpu_has_arm_fma    (void);
    SN_BACKEND_API int sn_cpu_has_fp16_va    (void);
    SN_BACKEND_API int sn_cpu_has_dotprod    (void);
    SN_BACKEND_API int sn_cpu_has_matmul_int8(void);
    SN_BACKEND_API int sn_cpu_has_sve        (void);
    SN_BACKEND_API int sn_cpu_get_sve_cnt    (void);  // sve vector length in bytes
    SN_BACKEND_API int sn_cpu_has_sme        (void);
    SN_BACKEND_API int sn_cpu_has_sme2       (void);
    // other
    SN_BACKEND_API int sn_cpu_has_riscv_v    (void);
    SN_BACKEND_API int sn_cpu_get_rvv_vlen   (void);  // risc-v vector length in bytes
    SN_BACKEND_API int sn_cpu_has_vsx        (void);
    SN_BACKEND_API int sn_cpu_has_vxe        (void);
    SN_BACKEND_API int sn_cpu_has_wasm_simd  (void);
    SN_BACKEND_API int sn_cpu_has_sgemm      (void);

    // Internal types and functions exposed for tests and benchmarks

    typedef void (*sn_vec_dot_t)  (int n, float * SN_RESTRICT s, size_t bs, const void * SN_RESTRICT x, size_t bx,
                                       const void * SN_RESTRICT y, size_t by, int nrc);

    struct sn_type_traits_cpu {
        sn_from_float_t        from_float;
        sn_vec_dot_t           vec_dot;
        enum sn_type           vec_dot_type;
        int64_t                  nrows; // number of rows to process simultaneously
    };

    SN_BACKEND_API const struct sn_type_traits_cpu * sn_get_type_traits_cpu(enum sn_type type);

    SN_BACKEND_API void sn_cpu_init(void);

    //
    // CPU backend
    //

    SN_BACKEND_API sn_backend_t sn_backend_cpu_init(void);

    SN_BACKEND_API bool sn_backend_is_cpu                (sn_backend_t backend);
    SN_BACKEND_API void sn_backend_cpu_set_n_threads     (sn_backend_t backend_cpu, int n_threads);
    SN_BACKEND_API void sn_backend_cpu_set_threadpool    (sn_backend_t backend_cpu, sn_threadpool_t threadpool);
    SN_BACKEND_API void sn_backend_cpu_set_abort_callback(sn_backend_t backend_cpu, sn_abort_callback abort_callback, void * abort_callback_data);

    SN_BACKEND_API void sn_backend_cpu_set_use_ref(sn_backend_t backend_cpu, bool use_ref);

    SN_BACKEND_API sn_backend_reg_t sn_backend_cpu_reg(void);

    SN_BACKEND_API void sn_cpu_fp32_to_fp32(const float *,       float *, int64_t);
    SN_BACKEND_API void sn_cpu_fp32_to_i32 (const float *,     int32_t *, int64_t);
    SN_BACKEND_API void sn_cpu_fp32_to_fp16(const float *, sn_fp16_t *, int64_t);
    SN_BACKEND_API void sn_cpu_fp16_to_fp32(const sn_fp16_t *, float *, int64_t);
    SN_BACKEND_API void sn_cpu_fp32_to_bf16(const float *, sn_bf16_t *, int64_t);
    SN_BACKEND_API void sn_cpu_bf16_to_fp32(const sn_bf16_t *, float *, int64_t);

#ifdef __cplusplus
}
#endif
