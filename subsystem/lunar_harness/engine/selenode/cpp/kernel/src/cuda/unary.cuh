#pragma once
#include "common.cuh"

#define CUDA_NEG_BLOCK_SIZE 256
#define CUDA_STEP_BLOCK_SIZE 256
#define CUDA_GELU_BLOCK_SIZE 256
#define CUDA_SILU_BLOCK_SIZE 256
#define CUDA_SILU_BACK_BLOCK_SIZE 256
#define CUDA_TANH_BLOCK_SIZE 256
#define CUDA_RELU_BLOCK_SIZE 256
#define CUDA_SIGMOID_BLOCK_SIZE 256
#define CUDA_HARDSIGMOID_BLOCK_SIZE 256
#define CUDA_EXP_BLOCK_SIZE 256
#define CUDA_HARDSWISH_BLOCK_SIZE 256
#define CUDA_SQR_BLOCK_SIZE 256
#define CUDA_SQRT_BLOCK_SIZE 256
#define CUDA_SIN_BLOCK_SIZE 256
#define CUDA_COS_BLOCK_SIZE 256
#define CUDA_GLU_BLOCK_SIZE 256
#define CUDA_XIELU_BLOCK_SIZE 256

void sn_cuda_op_abs(sn_backend_cuda_context & ctx, sn_tensor * dst);

void sn_cuda_op_sgn(sn_backend_cuda_context & ctx, sn_tensor * dst);

void sn_cuda_op_neg(sn_backend_cuda_context & ctx, sn_tensor * dst);

void sn_cuda_op_step(sn_backend_cuda_context & ctx, sn_tensor * dst);

void sn_cuda_op_gelu(sn_backend_cuda_context & ctx, sn_tensor * dst);

void sn_cuda_op_silu(sn_backend_cuda_context & ctx, sn_tensor * dst);

void sn_cuda_op_silu_back(sn_backend_cuda_context & ctx, sn_tensor * dst);

void sn_cuda_op_gelu_erf(sn_backend_cuda_context & ctx, sn_tensor * dst);

void sn_cuda_op_gelu_quick(sn_backend_cuda_context & ctx, sn_tensor * dst);

void sn_cuda_op_tanh(sn_backend_cuda_context & ctx, sn_tensor * dst);

void sn_cuda_op_relu(sn_backend_cuda_context & ctx, sn_tensor * dst);

void sn_cuda_op_sigmoid(sn_backend_cuda_context & ctx, sn_tensor * dst);

void sn_cuda_op_hardsigmoid(sn_backend_cuda_context & ctx, sn_tensor * dst);

void sn_cuda_op_exp(sn_backend_cuda_context & ctx, sn_tensor * dst);

void sn_cuda_op_hardswish(sn_backend_cuda_context & ctx, sn_tensor * dst);

void sn_cuda_op_leaky_relu(sn_backend_cuda_context & ctx, sn_tensor * dst);

void sn_cuda_op_sqr(sn_backend_cuda_context & ctx, sn_tensor * dst);

void sn_cuda_op_sqrt(sn_backend_cuda_context & ctx, sn_tensor * dst);

void sn_cuda_op_sin(sn_backend_cuda_context & ctx, sn_tensor * dst);

void sn_cuda_op_cos(sn_backend_cuda_context & ctx, sn_tensor * dst);

void sn_cuda_op_log(sn_backend_cuda_context & ctx, sn_tensor * dst);

void sn_cuda_op_expm1(sn_backend_cuda_context & ctx, sn_tensor * dst);

void sn_cuda_op_softplus(sn_backend_cuda_context & ctx, sn_tensor * dst);

void sn_cuda_op_elu(sn_backend_cuda_context & ctx, sn_tensor * dst);

void sn_cuda_op_floor(sn_backend_cuda_context & ctx, sn_tensor * dst);

void sn_cuda_op_ceil(sn_backend_cuda_context & ctx, sn_tensor * dst);

void sn_cuda_op_round(sn_backend_cuda_context & ctx, sn_tensor * dst);

void sn_cuda_op_trunc(sn_backend_cuda_context & ctx, sn_tensor * dst);

void sn_cuda_op_reglu(sn_backend_cuda_context & ctx, sn_tensor * dst);

void sn_cuda_op_geglu(sn_backend_cuda_context & ctx, sn_tensor * dst);

void sn_cuda_op_swiglu(sn_backend_cuda_context & ctx, sn_tensor * dst);

void sn_cuda_op_swiglu_oai(sn_backend_cuda_context & ctx, sn_tensor * dst);

void sn_cuda_op_swiglu_clamp(sn_backend_cuda_context & ctx, sn_tensor * dst);

void sn_cuda_op_geglu_erf(sn_backend_cuda_context & ctx, sn_tensor * dst);

void sn_cuda_op_geglu_quick(sn_backend_cuda_context & ctx, sn_tensor * dst);

void sn_cuda_op_xielu(sn_backend_cuda_context & ctx, sn_tensor * dst);

void sn_cuda_op_unary_mul(sn_backend_cuda_context & ctx, sn_tensor * unary_node, sn_tensor * mul_node);

void sn_cuda_op_relu_sqr(sn_backend_cuda_context & ctx, sn_tensor * relu_node, sn_tensor * sqr_node);

__device__ __forceinline__ float sn_cuda_op_silu_single(float x) {
    return x / (1.0f + expf(-x));
}

__device__ __forceinline__ float sn_cuda_op_gelu_single(float x) {
    const float GELU_COEF_A    = 0.044715f;
    const float SQRT_2_OVER_PI = 0.79788456080286535587989211986876f;

    return 0.5f * x * (1.0f + tanhf(SQRT_2_OVER_PI * x * (1.0f + GELU_COEF_A * x * x)));
}

__device__ __forceinline__ float sn_cuda_op_swiglu_oai_single(float x, float g, float alpha = 1.702f, float limit = 7.0f) {
    x = fminf(x, limit);
    g = fmaxf(fminf(g, limit), -limit);

    float out_glu = x / (1.0f + expf(-x * alpha));
    out_glu = out_glu * (1.0f + g);
    return out_glu;
}

__device__ __forceinline__ float sn_cuda_op_swiglu_clamp_single(float gate, float up, float limit) {
    gate = fminf(gate, limit);
    up = fmaxf(fminf(up, limit), -limit);

    return sn_cuda_op_silu_single(gate) * up;
}

__device__ __forceinline__ float sn_cuda_op_glu_single(sn_glu_op op, float gate, float up, float limit) {
    switch (op) {
        case SN_GLU_OP_SWIGLU:
            return up * sn_cuda_op_silu_single(gate);
        case SN_GLU_OP_GEGLU:
            return up * sn_cuda_op_gelu_single(gate);
        case SN_GLU_OP_SWIGLU_OAI:
            return sn_cuda_op_swiglu_oai_single(gate, up);
        case SN_GLU_OP_SWIGLU_CLAMP:
            return sn_cuda_op_swiglu_clamp_single(gate, up, limit);
        default:
            return up * gate;
    }
}
