#include "common.cuh"

#define CUDA_ROPE_BLOCK_SIZE 256

void sn_cuda_op_rope(sn_backend_cuda_context & ctx, sn_tensor * dst);

void sn_cuda_op_rope_back(sn_backend_cuda_context & ctx, sn_tensor * dst);

void sn_cuda_op_rope_fused(sn_backend_cuda_context & ctx, sn_tensor * dst, sn_tensor * set_rows);

void sn_cuda_op_rms_norm_mul_rope_fused(sn_backend_cuda_context & ctx, sn_tensor * rms_norm, sn_tensor * mul, sn_tensor * rope, sn_tensor * set_rows);
