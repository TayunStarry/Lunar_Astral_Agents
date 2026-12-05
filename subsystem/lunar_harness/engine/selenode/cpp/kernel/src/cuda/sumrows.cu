#include "reduce_rows.cuh"
#include "sumrows.cuh"

void sum_rows_f32_cuda(const float * x, float * dst, const int ncols, const int nrows, cudaStream_t stream) {
    const int  id  = sn_cuda_get_device();
    const int  nsm = sn_cuda_info().devices[id].nsm;
    const dim3 block_nums(nrows, 1, 1);
    if ((nrows / nsm) < 2) {
        const dim3 block_dims(512, 1, 1);
        const sn_cuda_kernel_launch_params launch_params = sn_cuda_kernel_launch_params(block_nums, block_dims, 0, stream);
        sn_cuda_kernel_launch(reduce_rows_f32</*norm=*/false>, launch_params, x, dst, ncols);
    } else {
        const dim3 block_dims(ncols < 1024 ? 32 : 128, 1, 1);
        const sn_cuda_kernel_launch_params launch_params = sn_cuda_kernel_launch_params(block_nums, block_dims, 0, stream);
        sn_cuda_kernel_launch(reduce_rows_f32</*norm=*/false>, launch_params, x, dst, ncols);
    }
}

void sn_cuda_op_sum_rows(sn_backend_cuda_context & ctx, sn_tensor * dst) {
    const sn_tensor * src0 = dst->src[0];
    const float * src0_d = (const float *)src0->data;
    float * dst_d = (float *)dst->data;
    cudaStream_t stream = ctx.stream();

    SN_ASSERT(src0->type == SN_TYPE_F32);
    SN_ASSERT( dst->type == SN_TYPE_F32);
    SN_ASSERT(sn_is_contiguous_rows(src0));

    const int64_t ncols = src0->ne[0];
    const int64_t nrows = sn_nrows(src0);

    if (sn_is_contiguous(src0)) {
        sum_rows_f32_cuda(src0_d, dst_d, ncols, nrows, stream);
        return;
    }

    const dim3 block_nums(nrows, 1, 1);

    const int id  = sn_cuda_get_device();
    const int nsm = sn_cuda_info().devices[id].nsm;
    dim3 block_dims;
    if ((nrows / nsm) < 2) {
        // Increase num threads to 512 for small nrows to better hide the latency
        block_dims = dim3(512, 1, 1);
    } else {
        // Enough active SMs to hide latency, use smaller blocks to allow better scheduling
        block_dims = dim3(ncols < 1024 ? 32 : 128, 1, 1);
    }
    const sn_cuda_kernel_launch_params launch_params = sn_cuda_kernel_launch_params(block_nums, block_dims, 0, stream);
    const char * src0_d_bytes = (const char *) src0->data;
    sn_cuda_kernel_launch(reduce_rows_f32_strided</*norm=*/false>, launch_params, src0_d_bytes, dst_d, ncols,
            src0->ne[1], src0->ne[2], src0->nb[1], src0->nb[2], src0->nb[3]);
}
