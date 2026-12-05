#include "common.cuh"

#define CUDA_SOFTCAP_BLOCK_SIZE 256

void sn_cuda_op_softcap(sn_backend_cuda_context & ctx, sn_tensor * dst, sn_tensor * src);
