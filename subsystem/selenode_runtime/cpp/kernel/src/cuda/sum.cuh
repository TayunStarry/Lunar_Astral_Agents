#include "common.cuh"

void sum_f32_cuda(sn_cuda_pool & pool, const float * x, float * dst, const int64_t ne, cudaStream_t stream);

void sn_cuda_op_sum(sn_backend_cuda_context & ctx, sn_tensor * dst);
