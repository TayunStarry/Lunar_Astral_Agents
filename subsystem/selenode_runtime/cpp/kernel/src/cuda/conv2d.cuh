#pragma once
#include "common.cuh"

#define CUDA_CONV2D_BLOCK_SIZE 256
void sn_cuda_op_conv2d(sn_backend_cuda_context & ctx, sn_tensor * dst);
