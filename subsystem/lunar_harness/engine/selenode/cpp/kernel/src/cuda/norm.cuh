#include "common.cuh"

void sn_cuda_op_norm(sn_backend_cuda_context & ctx,
                       sn_tensor *               dst,
                       sn_tensor *               mul = nullptr,
                       sn_tensor *               add = nullptr);

void sn_cuda_op_group_norm(sn_backend_cuda_context & ctx, sn_tensor * dst);

void sn_cuda_op_rms_norm(sn_backend_cuda_context & ctx, sn_tensor * dst);

void sn_cuda_op_rms_norm_fused(sn_backend_cuda_context & ctx, sn_tensor * dst, sn_tensor * mul_tensor);

void sn_cuda_op_rms_norm_scale_fused(sn_backend_cuda_context & ctx, sn_tensor * dst, sn_tensor * scale_tensor);

void sn_cuda_op_rms_norm_fused_add(sn_backend_cuda_context & ctx,
                                     sn_tensor *               dst,
                                     sn_tensor *               mul_tensor,
                                     sn_tensor *               add_tensor);

void sn_cuda_op_rms_norm_back(sn_backend_cuda_context & ctx, sn_tensor * dst);

void sn_cuda_op_l2_norm(sn_backend_cuda_context & ctx, sn_tensor * dst);
