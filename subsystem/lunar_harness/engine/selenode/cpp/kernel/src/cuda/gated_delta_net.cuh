#include "common.cuh"
#include "selenode_kernel.h"

// fused-kernel recurrent-state output; strides in elements (per-seq stride is always D, set in-kernel)
struct sn_cuda_gated_delta_net_fused_cache {
    float * data;        // rollback slot 0
    int64_t slot_stride; // between rollback slots (0 when K==1)
};

void sn_cuda_op_gated_delta_net(sn_backend_cuda_context & ctx, sn_tensor * dst);

// same op, but writes the snapshot(s) into the cache instead of dst (see sn_cuda_try_gdn_cache_fusion)
void sn_cuda_op_gated_delta_net_fused_cache(sn_backend_cuda_context & ctx, sn_tensor * dst,
                                              sn_cuda_gated_delta_net_fused_cache cache);
