#include "common.cuh"

#define CUDA_CPY_BLOCK_SIZE 64

void sn_cuda_cpy(sn_backend_cuda_context & ctx, const sn_tensor * src0, sn_tensor * src1);

void sn_cuda_dup(sn_backend_cuda_context & ctx, sn_tensor * dst);
