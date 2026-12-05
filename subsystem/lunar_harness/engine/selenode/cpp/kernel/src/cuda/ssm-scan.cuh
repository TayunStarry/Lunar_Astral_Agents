#include "common.cuh"

// fused-kernel recurrent-state output; strides in elements (per-seq stride is always the state row size, set in-kernel)
struct sn_cuda_ssm_scan_fused_cache {
    float * data;        // rollback slot 0
    int64_t slot_stride; // between rollback slots
};

void sn_cuda_op_ssm_scan(sn_backend_cuda_context & ctx, sn_tensor * dst);

// same op, but writes the state snapshot(s) into the cache instead of dst (see sn_cuda_try_ssm_scan_cache_fusion)
void sn_cuda_op_ssm_scan_fused_cache(sn_backend_cuda_context & ctx, sn_tensor * dst,
                                       sn_cuda_ssm_scan_fused_cache cache);
