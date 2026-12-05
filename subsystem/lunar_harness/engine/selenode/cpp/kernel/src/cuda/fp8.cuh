#pragma once

#include "common.cuh"

bool sn_cuda_mul_mat_fp8(
        sn_backend_cuda_context & ctx, const sn_tensor * src0, const sn_tensor * src1, sn_tensor * dst,
        const sn_tensor * weight_scale = nullptr);
