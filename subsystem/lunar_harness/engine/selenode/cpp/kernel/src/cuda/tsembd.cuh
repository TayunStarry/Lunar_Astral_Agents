#include "common.cuh"

#define CUDA_TIMESTEP_EMBEDDING_BLOCK_SIZE 256

void sn_cuda_op_timestep_embedding(sn_backend_cuda_context & ctx, sn_tensor * dst);
