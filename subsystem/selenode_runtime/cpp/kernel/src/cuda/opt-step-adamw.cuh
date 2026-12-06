#include "common.cuh"

#define CUDA_OPT_STEP_ADAMW_BLOCK_SIZE 256

void sn_cuda_opt_step_adamw(sn_backend_cuda_context & ctx, sn_tensor * dst);
