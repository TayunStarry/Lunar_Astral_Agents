#include "common.cuh"

#define MMVF_MAX_BATCH_SIZE 8 // Max. batch size for which to use MMVF kernels.

void sn_cuda_mul_mat_vec_f(sn_backend_cuda_context & ctx, const sn_tensor * src0, const sn_tensor * src1, const sn_tensor * ids, sn_tensor * dst,
    const sn_cuda_mm_fusion_args_host * fusion = nullptr);

void sn_cuda_op_mul_mat_vec_f(
    sn_backend_cuda_context & ctx,
    const sn_tensor * src0, const sn_tensor * src1, sn_tensor * dst, const char * src0_dd_i, const float * src1_ddf_i,
    const char * src1_ddq_i, float * dst_dd_i, const int64_t row_low, const int64_t row_high, const int64_t src1_ncols,
    const int64_t src1_padded_row_size, cudaStream_t stream);

bool sn_cuda_should_use_mmvf(const sn_tensor * src0, int cc, int warp_size, int64_t ne11);
