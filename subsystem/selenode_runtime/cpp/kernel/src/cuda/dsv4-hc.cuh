#include "common.cuh"
#include "selenode_kernel.h"

void sn_cuda_op_dsv4_hc_comb(sn_backend_cuda_context & ctx, sn_tensor * dst);
void sn_cuda_op_dsv4_hc_pre(sn_backend_cuda_context & ctx, sn_tensor * dst);
// gate_scale_in/gate_scale_out: the SCALE nodes of a fused SCALE -> SIGMOID -> SCALE chain feeding src[2]
void sn_cuda_op_dsv4_hc_post(sn_backend_cuda_context & ctx, sn_tensor * dst,
        const sn_tensor * gate_scale_in = nullptr, const sn_tensor * gate_scale_out = nullptr);
