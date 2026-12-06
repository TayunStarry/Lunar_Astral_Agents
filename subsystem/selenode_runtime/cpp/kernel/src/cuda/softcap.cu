#include "softcap.cuh"

static __global__ void softcap_f32(const float * x, float * dst, const float scale, const float softcap, const int k) {
    sn_cuda_pdl_lc();
    const int i = blockDim.x*blockIdx.x + threadIdx.x;

    if (i >= k) {
        return;
    }

    sn_cuda_pdl_sync();
    dst[i] = tanhf(scale * x[i]) * softcap;
}

static void softcap_f32_cuda(const float * x, float * dst, const float scale, const float softcap, const int k, cudaStream_t stream) {
    const int num_blocks = (k + CUDA_SOFTCAP_BLOCK_SIZE - 1) / CUDA_SOFTCAP_BLOCK_SIZE;
    const sn_cuda_kernel_launch_params launch_params = sn_cuda_kernel_launch_params(num_blocks, CUDA_SOFTCAP_BLOCK_SIZE, 0, stream);
    sn_cuda_kernel_launch(softcap_f32, launch_params, x, dst, scale, softcap, k);
}

// fused SN_OP_SCALE + SN_UNARY_OP_TANH + SN_OP_SCALE
void sn_cuda_op_softcap(sn_backend_cuda_context & ctx, sn_tensor * dst, sn_tensor * src) {
    const sn_tensor * src0 = src->src[0];
    const float * src0_d = (const float *)src0->data;
    float * dst_d = (float *)dst->data;
    cudaStream_t stream = ctx.stream();

    SN_ASSERT(src0->type == SN_TYPE_F32);
    SN_ASSERT( dst->type == SN_TYPE_F32);

    float scale;
    float softcap;
    memcpy(&scale,   (float *) src->op_params + 0, sizeof(float));
    memcpy(&softcap, (float *) dst->op_params + 0, sizeof(float));

    softcap_f32_cuda(src0_d, dst_d, scale, softcap, sn_nelements(src0), stream);
}
