#pragma once

#include "common.cuh"

#define CUDA_SET_BLOCK_SIZE 256

void sn_cuda_op_set(sn_backend_cuda_context & ctx, sn_tensor * dst);
