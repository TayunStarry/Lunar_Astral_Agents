#include "common.cuh"

// Fusion entry point. Caller supplies x/a/inv_b explicitly.
void sn_cuda_op_snake_fused(sn_backend_cuda_context & ctx,
                              const sn_tensor * x,
                              const sn_tensor * a,
                              const sn_tensor * inv_b,
                              sn_tensor *       dst);
