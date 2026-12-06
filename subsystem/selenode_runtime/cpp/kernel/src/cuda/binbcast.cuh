#include "common.cuh"

void sn_cuda_op_repeat(sn_backend_cuda_context & ctx, sn_tensor * dst);
void sn_cuda_op_add(sn_backend_cuda_context & ctx, sn_tensor * dst);
void sn_cuda_op_sub(sn_backend_cuda_context & ctx, sn_tensor * dst);
void sn_cuda_op_mul(sn_backend_cuda_context & ctx, sn_tensor * dst);
void sn_cuda_op_div(sn_backend_cuda_context & ctx, sn_tensor * dst);

void sn_cuda_op_repeat_back(sn_backend_cuda_context & ctx, sn_tensor * dst);

void sn_cuda_op_fused_add(sn_backend_cuda_context & ctx, sn_tensor * dst, int n_fuse);
void sn_cuda_op_fused_mul(sn_backend_cuda_context & ctx, sn_tensor * dst, int n_fuse);
