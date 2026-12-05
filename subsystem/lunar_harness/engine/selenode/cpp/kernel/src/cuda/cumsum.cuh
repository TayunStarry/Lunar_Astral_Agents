#include "common.cuh"

#define CUDA_CUMSUM_BLOCK_SIZE 256

void sn_cuda_op_cumsum(sn_backend_cuda_context & ctx, sn_tensor * dst);
