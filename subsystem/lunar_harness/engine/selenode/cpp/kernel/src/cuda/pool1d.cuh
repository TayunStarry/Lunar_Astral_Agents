#include "common.cuh"

#define CUDA_POOL1D_BLOCK_SIZE 256
#define CUDA_POOL1D_ROW_MIN_IW 256

void sn_cuda_op_pool1d(sn_backend_cuda_context & ctx, sn_tensor * dst);
