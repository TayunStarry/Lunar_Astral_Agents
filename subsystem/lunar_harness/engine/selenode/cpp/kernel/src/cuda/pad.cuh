#include "common.cuh"

#define CUDA_PAD_BLOCK_SIZE 256

void sn_cuda_op_pad(sn_backend_cuda_context & ctx, sn_tensor * dst);
