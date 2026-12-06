#include "common.cuh"

#define CUDA_PAD_REFLECT_1D_BLOCK_SIZE 256

void sn_cuda_op_pad_reflect_1d(sn_backend_cuda_context & ctx, sn_tensor * dst);
