#include "common.cuh"

void sn_cuda_flash_attn_ext(sn_backend_cuda_context & ctx, sn_tensor * dst);

bool sn_cuda_flash_attn_ext_supported(int device, const sn_tensor * dst);

size_t sn_cuda_flash_attn_ext_get_alloc_size(int device, const sn_tensor * dst);
