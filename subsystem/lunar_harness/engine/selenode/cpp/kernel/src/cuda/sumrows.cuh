#include "common.cuh"

void sum_rows_f32_cuda(const float * x, float * dst, const int ncols, const int nrows, cudaStream_t stream);
void sn_cuda_op_sum_rows(sn_backend_cuda_context & ctx, sn_tensor * dst);
