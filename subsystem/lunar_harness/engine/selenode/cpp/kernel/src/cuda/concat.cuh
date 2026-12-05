#include "common.cuh"

#define CUDA_CONCAT_BLOCK_SIZE 256

void sn_cuda_op_concat(sn_backend_cuda_context & ctx, sn_tensor * dst);
