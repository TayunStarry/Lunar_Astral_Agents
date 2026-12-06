#include "common.cuh"

#define CUDA_CONV2D_TRANSPOSE_BLOCK_SIZE 256

void sn_cuda_conv_2d_transpose_p0(sn_backend_cuda_context & ctx, sn_tensor * dst);
