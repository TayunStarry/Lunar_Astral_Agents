#pragma once
#include "common.cuh"

#define CUDA_CONV2D_DW_BLOCK_SIZE 256
void sn_cuda_op_conv2d_dw(sn_backend_cuda_context & ctx, sn_tensor * dst);
