#include "common.cuh"

#define CUDA_ACC_BLOCK_SIZE 256

void sn_cuda_op_acc(sn_backend_cuda_context & ctx, sn_tensor * dst);
