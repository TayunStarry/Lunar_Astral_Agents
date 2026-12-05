#include "common.cuh"

#define CUDA_SOFT_MAX_BLOCK_SIZE 1024

void sn_cuda_op_soft_max(sn_backend_cuda_context & ctx, sn_tensor * dst);

void sn_cuda_op_soft_max_back(sn_backend_cuda_context & ctx, sn_tensor * dst);
