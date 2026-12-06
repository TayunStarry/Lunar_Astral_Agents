#include "common.cuh"

#define CUDA_ARGSORT_BLOCK_SIZE 1024

void sn_cuda_op_argsort(sn_backend_cuda_context & ctx, sn_tensor * dst);

int sn_cuda_chunk_nrows(const size_t row_bytes, const int64_t nrows);

#ifdef SN_CUDA_USE_CUB
void argsort_f32_i32_cuda_cub(sn_cuda_pool & pool,
                              const float *    x,
                              int *            dst,
                              const int        ncols,
                              const int        nrows,
                              sn_sort_order  order,
                              cudaStream_t     stream);
#endif  // SN_CUDA_USE_CUB
void argsort_f32_i32_cuda_bitonic(const float *   x,
                                  int *           dst,
                                  const int       ncols,
                                  const int       nrows,
                                  sn_sort_order order,
                                  cudaStream_t    stream);
