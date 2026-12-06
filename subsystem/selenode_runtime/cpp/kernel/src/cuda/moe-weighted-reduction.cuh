#include "common.cuh"

void sn_cuda_op_moe_weighted_reduction(sn_backend_cuda_context & ctx,
                                         const sn_tensor *         experts,
                                         const sn_tensor *         expert_scale,
                                         const sn_tensor *         weights,
                                         sn_tensor *               dst);
