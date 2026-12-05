#include "common.cuh"

#define CUDA_ARANGE_BLOCK_SIZE 256

void sn_cuda_op_arange(sn_backend_cuda_context & ctx, sn_tensor * dst);
