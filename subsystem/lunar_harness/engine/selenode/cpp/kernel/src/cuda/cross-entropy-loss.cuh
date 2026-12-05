#include "common.cuh"

#define CUDA_CROSS_ENTROPY_LOSS_BLOCK_SIZE 256

void sn_cuda_cross_entropy_loss(sn_backend_cuda_context & ctx, sn_tensor * dst);

void sn_cuda_cross_entropy_loss_back(sn_backend_cuda_context & ctx, sn_tensor * dst);
