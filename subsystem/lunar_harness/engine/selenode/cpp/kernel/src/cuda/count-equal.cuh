#include "common.cuh"

#define CUDA_COUNT_EQUAL_CHUNK_SIZE 128

void sn_cuda_count_equal(sn_backend_cuda_context & ctx, sn_tensor * dst);
