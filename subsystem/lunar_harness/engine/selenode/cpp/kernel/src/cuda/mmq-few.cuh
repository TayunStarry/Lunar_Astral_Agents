#pragma once

#include "common.cuh"

// ids != nullptr: MUL_MAT_ID
bool sn_cuda_should_use_mmq_few(const sn_tensor * src0, const sn_tensor * src1, const sn_tensor * ids, int cc);

void sn_cuda_mul_mat_q_few(sn_backend_cuda_context & ctx, const sn_tensor * src0, const sn_tensor * src1, const sn_tensor * ids, sn_tensor * dst);
