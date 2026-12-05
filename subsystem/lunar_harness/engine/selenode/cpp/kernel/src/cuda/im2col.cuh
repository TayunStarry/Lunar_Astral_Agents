#include "common.cuh"

#define CUDA_IM2COL_BLOCK_SIZE 256

void sn_cuda_op_im2col(sn_backend_cuda_context & ctx, sn_tensor * dst);
void sn_cuda_op_im2col_3d(sn_backend_cuda_context & ctx, sn_tensor * dst);
