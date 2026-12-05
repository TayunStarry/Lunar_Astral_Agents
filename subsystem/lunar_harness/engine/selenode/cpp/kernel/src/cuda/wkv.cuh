#include "common.cuh"

#define CUDA_WKV_BLOCK_SIZE 64

void sn_cuda_op_rwkv_wkv6(sn_backend_cuda_context & ctx, sn_tensor * dst);

void sn_cuda_op_rwkv_wkv7(sn_backend_cuda_context & ctx, sn_tensor * dst);
