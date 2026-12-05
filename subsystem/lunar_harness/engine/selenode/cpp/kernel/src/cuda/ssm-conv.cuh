#include "common.cuh"

void sn_cuda_op_ssm_conv(sn_backend_cuda_context & ctx, sn_tensor * dst, sn_tensor * bias_add_node = nullptr, sn_tensor * silu_dst = nullptr);
