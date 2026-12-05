#include "common.cuh"

#define CUDA_SCALE_BLOCK_SIZE 256

void sn_cuda_op_scale(sn_backend_cuda_context & ctx, sn_tensor * dst);
