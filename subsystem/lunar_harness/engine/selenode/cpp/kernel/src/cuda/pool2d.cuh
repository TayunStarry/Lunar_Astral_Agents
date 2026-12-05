#include "common.cuh"

#define CUDA_POOL2D_BLOCK_SIZE 256
#define CUDA_POOL2D_WARP_KERNEL_MIN_WINDOW 32

void sn_cuda_op_pool2d(sn_backend_cuda_context & ctx, sn_tensor * dst);
