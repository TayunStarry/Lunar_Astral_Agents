#include "common.cuh"

#define CUDA_ROLL_BLOCK_SIZE 256

void sn_cuda_op_roll(sn_backend_cuda_context & ctx, sn_tensor * dst);
