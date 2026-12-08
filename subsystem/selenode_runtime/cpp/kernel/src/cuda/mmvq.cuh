#include "common.cuh"

#define MMVQ_MAX_BATCH_SIZE 8 // Max. batch size for which to use MMVQ kernels.

bool sn_cuda_should_use_mmvq(enum sn_type type, int cc, int64_t ne11);

// Returns the maximum batch size for which MMVQ should be used for MUL_MAT_ID,
// based on the quantization type and GPU architecture (compute capability).
int get_mmvq_mmid_max_batch(sn_type type, int cc);

void sn_cuda_mul_mat_vec_q(sn_backend_cuda_context & ctx,
    const sn_tensor * src0, const sn_tensor * src1, const sn_tensor * ids, sn_tensor * dst, const sn_cuda_mm_fusion_args_host * fusion = nullptr);

void sn_cuda_op_mul_mat_vec_q(
    sn_backend_cuda_context & ctx,
    const sn_tensor * src0, const sn_tensor * src1, sn_tensor * dst, const char * src0_dd_i, const float * src1_ddf_i,
    const char * src1_ddq_i, float * dst_dd_i, const int64_t row_low, const int64_t row_high, const int64_t src1_ncols,
    const int64_t src1_padded_row_size, cudaStream_t stream);

// 整层 MoE 融合（SN_OP_MOE_FWD）：两个内核完成 gate/up/激活/down/加权求和。
bool sn_cuda_moe_fwd_supported(const sn_tensor * dst);
void sn_cuda_moe_fwd(sn_backend_cuda_context & ctx, sn_tensor * dst);
