#include "common.cuh"

#define CUDA_DIAG_BLOCK_SIZE 256

void sn_cuda_op_diag(sn_backend_cuda_context & ctx, sn_tensor * dst);
