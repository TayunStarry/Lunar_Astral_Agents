#include "common.cuh"

#define CUDA_UPSCALE_BLOCK_SIZE 256

void sn_cuda_op_upscale(sn_backend_cuda_context & ctx, sn_tensor * dst);
