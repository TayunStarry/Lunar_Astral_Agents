#include "unary.cuh"
#include "convert.cuh"

static __device__ __forceinline__ float op_abs(float x) {
    return fabsf(x);
}

static __device__ __forceinline__ float op_sgn(float x) {
    return (x > 0.f ? 1.f : ((x < 0.f ? -1.f : 0.f)));
}

static __device__ __forceinline__ float op_neg(float x) {
    return -x;
}

static __device__ __forceinline__ float op_step(float x) {
    return x > 0.0f;
}

static __device__ __forceinline__ float op_gelu(float x) {
    return sn_cuda_op_gelu_single(x);
}

static __device__ __forceinline__ float op_gelu_erf(float x) {
    const float SQRT_2_INV = 0.70710678118654752440084436210484f;

    return 0.5f*x*(1.0f + erff(x*SQRT_2_INV));
}

static __device__ __forceinline__ float op_gelu_quick(float x) {
    const float GELU_QUICK_COEF = -1.702f;

    return x * (1.0f / (1.0f + expf(GELU_QUICK_COEF * x)));
}

static __device__ __forceinline__ float op_silu(float x) {
    return sn_cuda_op_silu_single(x);
}

static __device__ __forceinline__ float op_tanh(float x) {
    return tanhf(x);
}

static __device__ __forceinline__ float op_relu(float x) {
    return fmaxf(x, 0);
}

static __device__ __forceinline__ float op_sigmoid(float x) {
    return 1.0f / (1.0f + expf(-x));
}

static __device__ __forceinline__ float op_hardsigmoid(float x) {
    return fminf(1.0f, fmaxf(0.0f, (x + 3.0f) / 6.0f));
}

static __device__ __forceinline__ float op_hardswish(float x) {
    return x * fminf(1.0f, fmaxf(0.0f, (x + 3.0f) / 6.0f));
}

static __device__ __forceinline__ float op_exp(float x) {
    return expf(x);
}

static __device__ __forceinline__ float op_sqr(float x) {
    return x * x;
}

static __device__ __forceinline__ float op_relu_sqr(float x) {
    const float r = fmaxf(x, 0.0f);
    return r * r;
}

static __device__ __forceinline__ float op_sqrt(float x) {
    return sqrtf(x);
}

static __device__ __forceinline__ float op_sin(float x) {
    return sinf(x);
}

static __device__ __forceinline__ float op_cos(float x) {
    return cosf(x);
}

static __device__ __forceinline__ float op_log(float x) {
    return logf(x);
}

static __device__ __forceinline__ float op_expm1(float x) {
    return expm1f(x);
}

static __device__ __forceinline__ float op_softplus(float x) {
    return (x > 20.0f) ? x : log1pf(expf(x));
}

static __device__ __forceinline__ float op_elu(float x) {
    return (x > 0.f) ? x : expm1f(x);
}

static __device__ __forceinline__ float op_floor(float x) {
    return floorf(x);
}

static __device__ __forceinline__ float op_ceil(float x) {
    return ceilf(x);
}

static __device__ __forceinline__ float op_round(float x) {
    return roundf(x);
}

static __device__ __forceinline__ float op_trunc(float x) {
    return trunc(x);
}

template <float (*op)(float), typename T>
static __global__ void unary_op_kernel(const T * x, T * dst, const int k) {
    sn_cuda_pdl_lc();
    const int i = blockDim.x*blockIdx.x + threadIdx.x;

    if (i >= k) {
        return;
    }

    sn_cuda_pdl_sync();
    dst[i] = sn_cuda_cast<T>(op(sn_cuda_cast<float>(x[i])));
}

template <float (*op)(float), typename T>
static void unary_cuda(const T * x, T * dst, const int k, cudaStream_t stream) {
    const int num_blocks = (k + CUDA_NEG_BLOCK_SIZE - 1) / CUDA_NEG_BLOCK_SIZE;
    const sn_cuda_kernel_launch_params launch_params = sn_cuda_kernel_launch_params((dim3)num_blocks, CUDA_NEG_BLOCK_SIZE, 0, stream);
    sn_cuda_kernel_launch(unary_op_kernel<op, T>, launch_params, x, dst, k);
}

template <float (*op)(float), typename T>
static __global__ void unary_op_kernel_strided(const T * x, T * dst, const int k,const int64_t ne00,const int64_t ne01,const int64_t ne02,const size_t nb00,const size_t nb01,const size_t nb02,const size_t nb03) {
    sn_cuda_pdl_lc();
    const int i = blockDim.x*blockIdx.x + threadIdx.x;

    if (i >= k) {
        return;
    }

    int64_t rem = i;
    const int64_t i0 = rem % ne00; rem /= ne00;
    const int64_t i1 = rem % ne01; rem /= ne01;
    const int64_t i2 = rem % ne02;
    const int64_t i3 = rem / ne02;
    const size_t src_byte_offset = i0 * nb00 + i1 * nb01 + i2 * nb02 + i3 * nb03;
    const T * src_ptr = (const T *)((const char *)x + src_byte_offset);

    sn_cuda_pdl_sync();
    dst[i] = sn_cuda_cast<T>(op(sn_cuda_cast<float>(*src_ptr)));
}

template <float (*op)(float), typename T>
static void unary_cuda_strided(const T * x, T * dst, const int k,const int64_t ne00,const int64_t ne01,const int64_t ne02,const size_t nb00,const size_t nb01,const size_t nb02,const size_t nb03, cudaStream_t stream) {
    const int num_blocks = (k + CUDA_NEG_BLOCK_SIZE - 1) / CUDA_NEG_BLOCK_SIZE;
    const sn_cuda_kernel_launch_params launch_params = sn_cuda_kernel_launch_params((dim3)num_blocks, CUDA_NEG_BLOCK_SIZE, 0, stream);
    sn_cuda_kernel_launch(unary_op_kernel_strided<op, T>, launch_params, x, dst, k, ne00,ne01,ne02,nb00,nb01,nb02,nb03);
}

template <float (*op)(float)>
void sn_cuda_op_unary(sn_backend_cuda_context & ctx, sn_tensor * dst) {
    const sn_tensor * src0 = dst->src[0];
    const void * src0_d = src0->data;
    void * dst_d = dst->data;

    cudaStream_t stream = ctx.stream();

    SN_ASSERT(src0->type == SN_TYPE_F32 || src0->type == SN_TYPE_F16 || src0->type == SN_TYPE_BF16);
    SN_ASSERT(src0->type == dst->type);

    if (sn_is_contiguous(src0)) {
        if (src0->type == SN_TYPE_F16) {
            unary_cuda<op>((const half *)src0_d, (half *)dst_d, sn_nelements(src0), stream);
        } else if (src0->type == SN_TYPE_BF16) {
            unary_cuda<op>((const nv_bfloat16 *)src0_d, (nv_bfloat16 *)dst_d, sn_nelements(src0), stream);
        } else {
            unary_cuda<op>((const float *)src0_d, (float *)dst_d, sn_nelements(src0), stream);
        }
    } else {
        if (src0->type == SN_TYPE_F16) {
            unary_cuda_strided<op>((const half *)src0_d, (half *)dst_d, sn_nelements(src0),
                src0->ne[0], src0->ne[1], src0->ne[2],
                src0->nb[0], src0->nb[1], src0->nb[2], src0->nb[3], stream);
        } else if (src0->type == SN_TYPE_BF16) {
            unary_cuda_strided<op>((const nv_bfloat16 *)src0_d, (nv_bfloat16 *)dst_d, sn_nelements(src0),
                src0->ne[0], src0->ne[1], src0->ne[2],
                src0->nb[0], src0->nb[1], src0->nb[2], src0->nb[3], stream);
        } else {
            unary_cuda_strided<op>((const float *)src0_d, (float *)dst_d, sn_nelements(src0),
                src0->ne[0], src0->ne[1], src0->ne[2],
                src0->nb[0], src0->nb[1], src0->nb[2], src0->nb[3], stream);
        }
    }
}

void sn_cuda_op_abs(sn_backend_cuda_context & ctx, sn_tensor * dst) {
    sn_cuda_op_unary<op_abs>(ctx, dst);
}

void sn_cuda_op_sgn(sn_backend_cuda_context & ctx, sn_tensor * dst) {
    sn_cuda_op_unary<op_sgn>(ctx, dst);
}

void sn_cuda_op_neg(sn_backend_cuda_context & ctx, sn_tensor * dst) {
    sn_cuda_op_unary<op_neg>(ctx, dst);
}

void sn_cuda_op_step(sn_backend_cuda_context & ctx, sn_tensor * dst) {
    sn_cuda_op_unary<op_step>(ctx, dst);
}

void sn_cuda_op_gelu(sn_backend_cuda_context & ctx, sn_tensor * dst) {
    sn_cuda_op_unary<op_gelu>(ctx, dst);
}

void sn_cuda_op_gelu_erf(sn_backend_cuda_context & ctx, sn_tensor * dst) {
    sn_cuda_op_unary<op_gelu_erf>(ctx, dst);
}

void sn_cuda_op_gelu_quick(sn_backend_cuda_context & ctx, sn_tensor * dst) {
    sn_cuda_op_unary<op_gelu_quick>(ctx, dst);
}

void sn_cuda_op_silu(sn_backend_cuda_context & ctx, sn_tensor * dst) {
    sn_cuda_op_unary<op_silu>(ctx, dst);
}

void sn_cuda_op_tanh(sn_backend_cuda_context & ctx, sn_tensor * dst) {
    sn_cuda_op_unary<op_tanh>(ctx, dst);
}

void sn_cuda_op_relu(sn_backend_cuda_context & ctx, sn_tensor * dst) {
    sn_cuda_op_unary<op_relu>(ctx, dst);
}

void sn_cuda_op_sigmoid(sn_backend_cuda_context & ctx, sn_tensor * dst) {
    sn_cuda_op_unary<op_sigmoid>(ctx, dst);
}

void sn_cuda_op_hardsigmoid(sn_backend_cuda_context & ctx, sn_tensor * dst) {
    sn_cuda_op_unary<op_hardsigmoid>(ctx, dst);
}

void sn_cuda_op_hardswish(sn_backend_cuda_context & ctx, sn_tensor * dst) {
    sn_cuda_op_unary<op_hardswish>(ctx, dst);
}

void sn_cuda_op_exp(sn_backend_cuda_context & ctx, sn_tensor * dst) {
    sn_cuda_op_unary<op_exp>(ctx, dst);
}

void sn_cuda_op_sqr(sn_backend_cuda_context & ctx, sn_tensor * dst) {
    sn_cuda_op_unary<op_sqr>(ctx, dst);
}

void sn_cuda_op_sqrt(sn_backend_cuda_context & ctx, sn_tensor * dst) {
    sn_cuda_op_unary<op_sqrt>(ctx, dst);
}

void sn_cuda_op_sin(sn_backend_cuda_context & ctx, sn_tensor * dst) {
    sn_cuda_op_unary<op_sin>(ctx, dst);
}

void sn_cuda_op_cos(sn_backend_cuda_context & ctx, sn_tensor * dst) {
    sn_cuda_op_unary<op_cos>(ctx, dst);
}

void sn_cuda_op_log(sn_backend_cuda_context & ctx, sn_tensor * dst) {
    sn_cuda_op_unary<op_log>(ctx, dst);
}

void sn_cuda_op_elu(sn_backend_cuda_context & ctx, sn_tensor * dst) {
    sn_cuda_op_unary<op_elu>(ctx, dst);
}

void sn_cuda_op_floor(sn_backend_cuda_context & ctx, sn_tensor * dst) {
    sn_cuda_op_unary<op_floor>(ctx, dst);
}

void sn_cuda_op_ceil(sn_backend_cuda_context & ctx, sn_tensor * dst) {
    sn_cuda_op_unary<op_ceil>(ctx, dst);
}

void sn_cuda_op_round(sn_backend_cuda_context & ctx, sn_tensor * dst) {
    sn_cuda_op_unary<op_round>(ctx, dst);
}

void sn_cuda_op_trunc(sn_backend_cuda_context & ctx, sn_tensor * dst) {
    sn_cuda_op_unary<op_trunc>(ctx, dst);
}

void sn_cuda_op_expm1(sn_backend_cuda_context & ctx, sn_tensor * dst) {
    sn_cuda_op_unary<op_expm1>(ctx, dst);
}

void sn_cuda_op_softplus(sn_backend_cuda_context & ctx, sn_tensor * dst) {
    sn_cuda_op_unary<op_softplus>(ctx, dst);
}
/* gated ops */

template <float (*op)(float), typename T>
static __global__ void unary_gated_op_kernel(const T * x, const T * g, T * dst, const int64_t k, const int64_t n, const int64_t o0, const int64_t o1) {
    sn_cuda_pdl_lc();
    const int64_t i = int64_t(blockDim.x)*blockIdx.x + threadIdx.x;

    if (i >= k) {
        return;
    }

    // perform base op and multiply with gate (either offset in same tensor or a separate one)
    const int64_t j0 = (i / n) * o0 + (i % n);
    const int64_t j1 = o0 == o1 ? j0 : (i / n) * o1 + (i % n);

    sn_cuda_pdl_sync();
    dst[i] = sn_cuda_cast<T>(op(sn_cuda_cast<float>(x[j0])) * sn_cuda_cast<float>(g[j1]));
}

template <float (*op)(float), typename T>
static void unary_gated_cuda(const T * x, const T * g, T * dst, const int64_t k, const int64_t n, const int64_t o0, const int64_t o1, cudaStream_t stream) {
    const int64_t num_blocks = (k + CUDA_GLU_BLOCK_SIZE - 1) / CUDA_GLU_BLOCK_SIZE;
    const sn_cuda_kernel_launch_params launch_params = sn_cuda_kernel_launch_params((dim3)num_blocks, CUDA_GLU_BLOCK_SIZE, 0, stream);
    sn_cuda_kernel_launch(unary_gated_op_kernel<op, T>, launch_params, x, g, dst, k, n, o0, o1);
}

template <float (*op)(float)>
void sn_cuda_op_unary_gated(sn_backend_cuda_context & ctx, sn_tensor * dst) {
    const sn_tensor * src0 = dst->src[0];
    const sn_tensor * src1 = dst->src[1];
    void * src0_d = src0->data;
    void * src1_d = src1 ? src1->data : src0->data;
    const int64_t src0_o = src0->nb[1];
    const int64_t src1_o = src1 ? src1->nb[1] : src0->nb[1];
    void * dst_d = dst->data;
    const int64_t nc = src1 ? src0->ne[0] : src0->ne[0] / 2;
    cudaStream_t stream = ctx.stream();

    SN_ASSERT(sn_is_contiguous_1(src0));
    SN_ASSERT(src0->nb[0] == sn_element_size(src0));
    SN_ASSERT(sn_is_contiguous(dst));

    SN_ASSERT(src0->type == SN_TYPE_F32 || src0->type == SN_TYPE_F16 || src0->type == SN_TYPE_BF16);
    SN_ASSERT(src0->type == dst->type);
    SN_ASSERT(dst->ne[0] == nc);
    SN_ASSERT(sn_nrows(dst) == sn_nrows(src0));

    if (src1) {
        SN_ASSERT(sn_is_contiguous_1(src1));
        SN_ASSERT(src1->nb[0] == sn_element_size(src1));
        SN_ASSERT(src1->ne[0] == nc);
        SN_ASSERT(src0->type == src1->type);
    }

    const int32_t swapped = ((const int32_t *) dst->op_params)[1];

    if (src0->type == SN_TYPE_F16) {
        half * src0_p = (half *) src0_d;
        half * src1_p = (half *) src1_d;

        if (!src1) {
            src0_p += swapped ? nc : 0;
            src1_p += swapped ? 0 : nc;
        }

        unary_gated_cuda<op>(src0_p, src1_p, (half *)dst_d, sn_nelements(dst), nc, src0_o / sizeof(half), src1_o / sizeof(half), stream);
    } else if (src0->type == SN_TYPE_BF16) {
        nv_bfloat16 * src0_p = (nv_bfloat16 *) src0_d;
        nv_bfloat16 * src1_p = (nv_bfloat16 *) src1_d;

        if (!src1) {
            src0_p += swapped ? nc : 0;
            src1_p += swapped ? 0 : nc;
        }

        unary_gated_cuda<op>(src0_p, src1_p, (nv_bfloat16 *)dst_d, sn_nelements(dst), nc, src0_o / sizeof(nv_bfloat16), src1_o / sizeof(nv_bfloat16), stream);
    } else {
        float * src0_p = (float *) src0_d;
        float * src1_p = (float *) src1_d;

        if (!src1) {
            src0_p += swapped ? nc : 0;
            src1_p += swapped ? 0 : nc;
        }

        unary_gated_cuda<op>(src0_p, src1_p, (float *)dst_d, sn_nelements(dst), nc, src0_o / sizeof(float), src1_o / sizeof(float), stream);
    }
}

void sn_cuda_op_reglu(sn_backend_cuda_context & ctx, sn_tensor * dst) {
    sn_cuda_op_unary_gated<op_relu>(ctx, dst);
}

void sn_cuda_op_geglu(sn_backend_cuda_context & ctx, sn_tensor * dst) {
    sn_cuda_op_unary_gated<op_gelu>(ctx, dst);
}

void sn_cuda_op_swiglu(sn_backend_cuda_context & ctx, sn_tensor * dst) {
    sn_cuda_op_unary_gated<op_silu>(ctx, dst);
}

void sn_cuda_op_geglu_erf(sn_backend_cuda_context & ctx, sn_tensor * dst) {
    sn_cuda_op_unary_gated<op_gelu_erf>(ctx, dst);
}

void sn_cuda_op_geglu_quick(sn_backend_cuda_context & ctx, sn_tensor * dst) {
    sn_cuda_op_unary_gated<op_gelu_quick>(ctx, dst);
}

// swiglu_oai

template <typename T>
static __global__ void swiglu_oai_kernel(const T * x, const T * g, T * dst, const int64_t k, const int64_t n, const int64_t o0, const int64_t o1, float alpha, float limit) {
    const int64_t i = int64_t(blockDim.x)*blockIdx.x + threadIdx.x;

    if (i >= k) {
        return;
    }

    // perform base op and multiply with gate (either offset in same tensor or a separate one)
    const int64_t j0 = (i / n) * o0 + (i % n);
    const int64_t j1 = o0 == o1 ? j0 : (i / n) * o1 + (i % n);

    float xi = x[j0];
    float gi = g[j1];

    dst[i] = sn_cuda_op_swiglu_oai_single(xi, gi, alpha, limit);
}

template <typename T>
static void swiglu_oai_cuda(const T * x, const T * g, T * dst, const int64_t k, const int64_t n, const int64_t o0, const int64_t o1, const float alpha, const float limit, cudaStream_t stream) {
    const int64_t num_blocks = (k + CUDA_GLU_BLOCK_SIZE - 1) / CUDA_GLU_BLOCK_SIZE;
    swiglu_oai_kernel<<<num_blocks, CUDA_GLU_BLOCK_SIZE, 0, stream>>>(x, g, dst, k, n, o0, o1, alpha, limit);
}

void sn_cuda_op_swiglu_oai(sn_backend_cuda_context & ctx, sn_tensor * dst) {
    const sn_tensor * src0 = dst->src[0];
    const sn_tensor * src1 = dst->src[1];
    void * src0_d = src0->data;
    void * src1_d = src1 ? src1->data : src0->data;
    const int64_t src0_o = src0->nb[1];
    const int64_t src1_o = src1 ? src1->nb[1] : src0->nb[1];
    void * dst_d = dst->data;
    const int64_t nc = src1 ? src0->ne[0] : src0->ne[0] / 2;
    cudaStream_t stream = ctx.stream();

    SN_ASSERT(sn_is_contiguous_1(src0));
    SN_ASSERT(src0->nb[0] == sn_element_size(src0));
    SN_ASSERT(sn_is_contiguous(dst));

    SN_ASSERT(src0->type == SN_TYPE_F32);
    SN_ASSERT( dst->type == SN_TYPE_F32);
    SN_ASSERT(src0->type == dst->type);
    SN_ASSERT(dst->ne[0] == nc);
    SN_ASSERT(sn_nrows(dst) == sn_nrows(src0));

    if (src1) {
        SN_ASSERT(sn_is_contiguous_1(src1));
        SN_ASSERT(src1->nb[0] == sn_element_size(src1));
        SN_ASSERT(src1->ne[0] == nc);
        SN_ASSERT(src0->type == src1->type);
    }

    //const int32_t swapped = ((const int32_t *) dst->op_params)[1];
    const int32_t swapped = sn_get_op_params_i32(dst, 1);
    const float alpha = sn_get_op_params_f32(dst, 2);
    const float limit = sn_get_op_params_f32(dst, 3);

    float * src0_p = (float *) src0_d;
    float * src1_p = (float *) src1_d;

    if (!src1) {
        src0_p += swapped ? nc : 0;
        src1_p += swapped ? 0 : nc;
    }

    swiglu_oai_cuda(src0_p, src1_p, (float *)dst_d, sn_nelements(dst), nc, src0_o / sizeof(float), src1_o / sizeof(float), alpha, limit, stream);
}

// swiglu_clamp

template <typename T>
static __global__ void swiglu_clamp_kernel(const T * gate, const T * up, T * dst, const int64_t k, const int64_t n, const int64_t o0, const int64_t o1, float limit) {
    const int64_t i = int64_t(blockDim.x)*blockIdx.x + threadIdx.x;

    if (i >= k) {
        return;
    }

    const int64_t j0 = (i / n) * o0 + (i % n);
    const int64_t j1 = o0 == o1 ? j0 : (i / n) * o1 + (i % n);

    dst[i] = (T) sn_cuda_op_swiglu_clamp_single((float) gate[j0], (float) up[j1], limit);
}

template <typename T>
static void swiglu_clamp_cuda(const T * gate, const T * up, T * dst, const int64_t k, const int64_t n, const int64_t o0, const int64_t o1, const float limit, cudaStream_t stream) {
    const int64_t num_blocks = (k + CUDA_GLU_BLOCK_SIZE - 1) / CUDA_GLU_BLOCK_SIZE;
    swiglu_clamp_kernel<<<num_blocks, CUDA_GLU_BLOCK_SIZE, 0, stream>>>(gate, up, dst, k, n, o0, o1, limit);
}

void sn_cuda_op_swiglu_clamp(sn_backend_cuda_context & ctx, sn_tensor * dst) {
    const sn_tensor * src0 = dst->src[0];
    const sn_tensor * src1 = dst->src[1];
    void * src0_d = src0->data;
    void * src1_d = src1 ? src1->data : src0->data;
    const int64_t src0_o = src0->nb[1];
    const int64_t src1_o = src1 ? src1->nb[1] : src0->nb[1];
    void * dst_d = dst->data;
    const int64_t nc = src1 ? src0->ne[0] : src0->ne[0] / 2;
    cudaStream_t stream = ctx.stream();

    SN_ASSERT(sn_is_contiguous_1(src0));
    SN_ASSERT(src0->nb[0] == sn_element_size(src0));
    SN_ASSERT(sn_is_contiguous(dst));

    SN_ASSERT(src0->type == SN_TYPE_F32 || src0->type == SN_TYPE_F16);
    SN_ASSERT(src0->type == dst->type);
    SN_ASSERT(dst->ne[0] == nc);
    SN_ASSERT(sn_nrows(dst) == sn_nrows(src0));

    if (src1) {
        SN_ASSERT(sn_is_contiguous_1(src1));
        SN_ASSERT(src1->nb[0] == sn_element_size(src1));
        SN_ASSERT(src1->ne[0] == nc);
        SN_ASSERT(src0->type == src1->type);
    }

    const int32_t swapped = sn_get_op_params_i32(dst, 1);
    const float limit = sn_get_op_params_f32(dst, 3);

    if (src0->type == SN_TYPE_F16) {
        half * src0_p = (half *) src0_d;
        half * src1_p = (half *) src1_d;

        if (!src1) {
            src0_p += swapped ? nc : 0;
            src1_p += swapped ? 0 : nc;
        }

        swiglu_clamp_cuda(src0_p, src1_p, (half *) dst_d, sn_nelements(dst), nc, src0_o / sizeof(half), src1_o / sizeof(half), limit, stream);
    } else {
        float * src0_p = (float *) src0_d;
        float * src1_p = (float *) src1_d;

        if (!src1) {
            src0_p += swapped ? nc : 0;
            src1_p += swapped ? 0 : nc;
        }

        swiglu_clamp_cuda(src0_p, src1_p, (float *) dst_d, sn_nelements(dst), nc, src0_o / sizeof(float), src1_o / sizeof(float), limit, stream);
    }
}

/* CUDA kernel + launcher for xIELU */

template <typename T>
static __global__ void xielu_kernel(const T * x, T * dst, const int k, float alpha_n, float alpha_p, float beta, float eps) {
    const int i = blockDim.x*blockIdx.x + threadIdx.x;

    if (i >= k) {
        return;
    }

    const float xi = sn_cuda_cast<float>(x[i]);

    const float gate_pos = (xi > 0.0f);
    const float y_pos = alpha_p * xi * xi + beta * xi;
    const float min_v_eps = fminf(xi, eps);
    const float y_neg = (expm1f(min_v_eps) - xi) * alpha_n + beta * xi;
    const float out = gate_pos * y_pos + (1.0f - gate_pos) * y_neg;

    dst[i] = sn_cuda_cast<T>(out);
}

template <typename T>
static void xielu_cuda(const T * x, T * dst, const int k, float alpha_n, float alpha_p, float beta, float eps, cudaStream_t stream) {
    const int num_blocks = (k + CUDA_XIELU_BLOCK_SIZE) / CUDA_XIELU_BLOCK_SIZE;
    xielu_kernel<<<num_blocks, CUDA_XIELU_BLOCK_SIZE, 0, stream>>>(x, dst, k, alpha_n, alpha_p, beta, eps);
}

void sn_cuda_op_xielu(sn_backend_cuda_context & ctx, sn_tensor * dst) {
    const sn_tensor * src0 = dst->src[0];
    const void * src0_d = src0->data;
    void * dst_d = dst->data;
    cudaStream_t stream = ctx.stream();

    SN_ASSERT(sn_is_contiguous(src0));

    SN_ASSERT(src0->type == SN_TYPE_F32 || src0->type == SN_TYPE_F16 || src0->type == SN_TYPE_BF16);
    SN_ASSERT( dst->type == SN_TYPE_F32 ||  dst->type == SN_TYPE_F16 ||  dst->type == SN_TYPE_BF16);
    SN_ASSERT(src0->type == dst->type);

    const float alpha_n = sn_get_op_params_f32(dst, 1);
    const float alpha_p = sn_get_op_params_f32(dst, 2);
    const float beta    = sn_get_op_params_f32(dst, 3);
    const float eps     = sn_get_op_params_f32(dst, 4);

    if (src0->type == SN_TYPE_F16) {
        xielu_cuda((const half *)src0_d, (half *)dst_d, sn_nelements(src0), alpha_n, alpha_p, beta, eps, stream);
    } else if (src0->type == SN_TYPE_BF16) {
        xielu_cuda((const nv_bfloat16 *)src0_d, (nv_bfloat16 *)dst_d, sn_nelements(src0), alpha_n, alpha_p, beta, eps, stream);
    } else {
        xielu_cuda((const float *)src0_d, (float *)dst_d, sn_nelements(src0), alpha_n, alpha_p, beta, eps, stream);
    }
}



/* silu_back */

static __device__ __forceinline__ float op_silu_back(float grad, float x) {
    const float s = 1.0f / (1.0f + expf(-x));
    return grad * s * (1.0f + x * (1.0f - s));
}

template <class T>
static __global__ void silu_back_kernel(const T * grad, const T * xf, T * dst, const int k) {
    const int i = blockDim.x*blockIdx.x + threadIdx.x;

    if (i >= k) {
        return;
    }

    dst[i] = (T)op_silu_back((float)grad[i], (float)xf[i]);
}

template <class T>
static void silu_back_cuda(const T * grad, const T * x, T * dst, const int k, cudaStream_t stream) {
    const int num_blocks = (k + CUDA_SILU_BACK_BLOCK_SIZE - 1) / CUDA_SILU_BLOCK_SIZE;
    silu_back_kernel<<<num_blocks, CUDA_SILU_BACK_BLOCK_SIZE, 0, stream>>>(grad, x, dst, k);
}

void sn_cuda_op_silu_back(sn_backend_cuda_context & ctx, sn_tensor * dst) {
    const sn_tensor * src0 = dst->src[0]; // input from forward pass
    const sn_tensor * src1 = dst->src[1]; // grads of forward pass output

    const float * src0_d = (const float *) src0->data;
    const float * src1_d = (const float *) src1->data;
    float       * dst_d  = (float       *) dst->data;

    cudaStream_t stream = ctx.stream();

    SN_ASSERT(sn_is_contiguous(src0));

    SN_ASSERT(src0->type == SN_TYPE_F32 || src0->type == SN_TYPE_F16);
    SN_ASSERT( dst->type == SN_TYPE_F32 ||  dst->type == SN_TYPE_F16);
    SN_ASSERT(src0->type == dst->type);

    if (src0->type == SN_TYPE_F16) {
        silu_back_cuda((const half *)src0_d, (const half *)src1_d, (half *)dst_d, sn_nelements(src0), stream);
    } else {
        silu_back_cuda((const float*)src0_d, (const float*)src1_d, (float *)dst_d, sn_nelements(src0), stream);
    }
}

/* leaky relu */

static __device__ __forceinline__ float op_leaky_relu(float x, const float negative_slope) {
    return fmaxf(x, 0) + fminf(x, 0.0f) * negative_slope;
}

template <class T>
static __global__ void leaky_relu_kernel(const T * x, T * dst, const int k, const float negative_slope) {
    const int i  = blockDim.x*blockIdx.x + threadIdx.x;

    if (i >= k) {
        return;
    }

    dst[i] = (T)op_leaky_relu((float)x[i], negative_slope);
}

template <class T>
static void leaky_relu_cuda(const T * x, T * dst, const int k, const float negative_slope, cudaStream_t stream) {
    const int num_blocks = (k + CUDA_RELU_BLOCK_SIZE - 1) / CUDA_RELU_BLOCK_SIZE;
    leaky_relu_kernel<<<num_blocks, CUDA_RELU_BLOCK_SIZE, 0, stream>>>(x, dst, k, negative_slope);
}

void sn_cuda_op_leaky_relu(sn_backend_cuda_context & ctx, sn_tensor * dst) {
    const sn_tensor * src0 = dst->src[0];
    const void * src0_d = src0->data;
    void * dst_d = dst->data;
    cudaStream_t stream = ctx.stream();

    SN_ASSERT(sn_is_contiguous(src0));

    SN_ASSERT(src0->type == SN_TYPE_F32 || src0->type == SN_TYPE_F16);
    SN_ASSERT( dst->type == SN_TYPE_F32 ||  dst->type == SN_TYPE_F16);
    SN_ASSERT(src0->type == dst->type);

    float negative_slope;
    memcpy(&negative_slope, dst->op_params, sizeof(float));

    if (src0->type == SN_TYPE_F16) {
        leaky_relu_cuda((const half *)src0_d, (half *)dst_d, sn_nelements(src0), negative_slope, stream);
    } else {
        leaky_relu_cuda((const float *)src0_d, (float *)dst_d, sn_nelements(src0), negative_slope, stream);
    }
}

/* fused unary + mul */

template <float (*op)(float)>
static void sn_cuda_op_unary_mul_impl(sn_backend_cuda_context & ctx, sn_tensor * unary_node, sn_tensor * mul_node) {
    // unary_node: UNARY op applied to unary_node->src[0]
    // mul_node:   MUL(a, b) where one of a/b is unary_node
    // Output goes to mul_node->data

    const sn_tensor * unary_src = unary_node->src[0];  // input to the unary op
    const sn_tensor * other_src = (mul_node->src[0] == unary_node) ? mul_node->src[1] : mul_node->src[0];

    SN_ASSERT(sn_is_contiguous_1(unary_src));
    SN_ASSERT(unary_src->nb[0] == sn_element_size(unary_src));
    SN_ASSERT(sn_is_contiguous_1(other_src));
    SN_ASSERT(other_src->nb[0] == sn_element_size(other_src));
    SN_ASSERT(sn_are_same_shape(unary_src, other_src));

    SN_ASSERT(unary_src->type == SN_TYPE_F32 || unary_src->type == SN_TYPE_F16 || unary_src->type == SN_TYPE_BF16);
    SN_ASSERT(unary_src->type == other_src->type);
    SN_ASSERT(unary_src->type == mul_node->type);

    cudaStream_t stream = ctx.stream();

    const int64_t k  = sn_nelements(mul_node);
    const int64_t nc = unary_src->ne[0];
    const int64_t unary_stride = unary_src->nb[1];
    const int64_t other_stride = other_src->nb[1];

    if (unary_src->type == SN_TYPE_F16) {
        unary_gated_cuda<op>((const half *) unary_src->data, (const half *) other_src->data,
                             (half *) mul_node->data, k, nc,
                             unary_stride / sizeof(half), other_stride / sizeof(half), stream);
    } else if (unary_src->type == SN_TYPE_BF16) {
        unary_gated_cuda<op>((const nv_bfloat16 *) unary_src->data, (const nv_bfloat16 *) other_src->data,
                             (nv_bfloat16 *) mul_node->data, k, nc,
                             unary_stride / sizeof(nv_bfloat16), other_stride / sizeof(nv_bfloat16), stream);
    } else {
        unary_gated_cuda<op>((const float *) unary_src->data, (const float *) other_src->data,
                             (float *) mul_node->data, k, nc,
                             unary_stride / sizeof(float), other_stride / sizeof(float), stream);
    }
}

void sn_cuda_op_unary_mul(sn_backend_cuda_context & ctx, sn_tensor * unary_node, sn_tensor * mul_node) {
    switch (sn_get_unary_op(unary_node)) {
        case SN_UNARY_OP_SILU:
            sn_cuda_op_unary_mul_impl<op_silu>(ctx, unary_node, mul_node);
            break;
        case SN_UNARY_OP_SIGMOID:
            sn_cuda_op_unary_mul_impl<op_sigmoid>(ctx, unary_node, mul_node);
            break;
        case SN_UNARY_OP_SOFTPLUS:
            sn_cuda_op_unary_mul_impl<op_softplus>(ctx, unary_node, mul_node);
            break;
        default:
            SN_ABORT("Unsupported unary op for fused unary+mul");
    }
}

/* fused relu + sqr */

void sn_cuda_op_relu_sqr(sn_backend_cuda_context & ctx, sn_tensor * relu_node, sn_tensor * sqr_node) {
    const sn_tensor * src = relu_node->src[0];
    cudaStream_t stream = ctx.stream();

    SN_ASSERT(sn_is_contiguous(src));
    SN_ASSERT(src->type == SN_TYPE_F32 || src->type == SN_TYPE_F16);
    SN_ASSERT(src->type == sqr_node->type);

    const int k = sn_nelements(src);
    if (src->type == SN_TYPE_F16) {
        unary_cuda<op_relu_sqr>((const half *)src->data, (half *)sqr_node->data, k, stream);
    } else {
        unary_cuda<op_relu_sqr>((const float *)src->data, (float *)sqr_node->data, k, stream);
    }
}
