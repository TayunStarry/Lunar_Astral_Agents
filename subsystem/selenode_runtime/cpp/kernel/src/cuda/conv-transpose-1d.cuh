#include "common.cuh"

#define CUDA_CONV_TRANPOSE_1D_BLOCK_SIZE 256

void sn_cuda_op_conv_transpose_1d(sn_backend_cuda_context & ctx, sn_tensor * dst);
