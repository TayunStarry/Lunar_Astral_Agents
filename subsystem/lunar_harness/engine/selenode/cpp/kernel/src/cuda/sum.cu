#include "sum.cuh"
#include "sumrows.cuh"

#ifdef SN_CUDA_USE_CUB
#include <cub/cub.cuh>
using namespace cub;
#endif  // SN_CUDA_USE_CUB

#include <cstdint>

void sum_f32_cuda(sn_cuda_pool & pool, const float * x, float * dst, const int64_t ne, cudaStream_t stream) {
#ifdef SN_CUDA_USE_CUB
    size_t tmp_size = 0;
    DeviceReduce::Sum(nullptr,       tmp_size, x, dst, ne, stream);
    sn_cuda_pool_alloc<uint8_t> tmp_alloc(pool, tmp_size);
    DeviceReduce::Sum(tmp_alloc.ptr, tmp_size, x, dst, ne, stream);
#else
    // Use (inefficient) sum_rows implementation as a fallback.
    // For AMD there is rocPRIM which could be used as a drop-in replacement via hipcub but this would require C++11 -> C++14.
    sum_rows_f32_cuda(x, dst, ne, 1, stream);
    SN_UNUSED(pool);
#endif // SN_CUDA_USE_CUB
}

void sn_cuda_op_sum(sn_backend_cuda_context & ctx, sn_tensor * dst) {
    const sn_tensor * src0 = dst->src[0];

    SN_ASSERT(src0->type == SN_TYPE_F32);
    SN_ASSERT( dst->type == SN_TYPE_F32);
    SN_ASSERT(sn_is_contiguously_allocated(src0));

    const float * src0_d = (const float *) src0->data;
    float * dst_d = (float *) dst->data;

    const int64_t ne = sn_nelements(src0);

    sn_cuda_pool & pool = ctx.pool();
    cudaStream_t stream = ctx.stream();

    sum_f32_cuda(pool, src0_d, dst_d, ne, stream);
}
