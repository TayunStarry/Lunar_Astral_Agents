#include "common.cuh"

#define CUDA_OPT_STEP_SGD_BLOCK_SIZE 256

void sn_cuda_opt_step_sgd(sn_backend_cuda_context & ctx, sn_tensor * dst);
