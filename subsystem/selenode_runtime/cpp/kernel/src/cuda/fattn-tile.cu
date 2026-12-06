#include "common.cuh"
#include "fattn-tile.cuh"

void sn_cuda_flash_attn_ext_tile(sn_backend_cuda_context & ctx, sn_tensor * dst) {
    const sn_tensor * K = dst->src[1];
    const sn_tensor * V = dst->src[2];
    switch (K->ne[0]) {
        case  40: {
            SN_ASSERT(V->ne[0] == K->ne[0]);
            sn_cuda_flash_attn_ext_tile_case< 40,  40>(ctx, dst);
        } break;
        case  64: {
            SN_ASSERT(V->ne[0] == K->ne[0]);
            sn_cuda_flash_attn_ext_tile_case< 64,  64>(ctx, dst);
        } break;
        case  72: {
            SN_ASSERT(V->ne[0] == K->ne[0]);
            sn_cuda_flash_attn_ext_tile_case< 72,  72>(ctx, dst);
        } break;
        case  80: {
            SN_ASSERT(V->ne[0] == K->ne[0]);
            sn_cuda_flash_attn_ext_tile_case< 80,  80>(ctx, dst);
        } break;
        case  96: {
            SN_ASSERT(V->ne[0] == K->ne[0]);
            sn_cuda_flash_attn_ext_tile_case< 96,  96>(ctx, dst);
        } break;
        case 112: {
            SN_ASSERT(V->ne[0] == K->ne[0]);
            sn_cuda_flash_attn_ext_tile_case<112, 112>(ctx, dst);
        } break;
        case 128: {
            SN_ASSERT(V->ne[0] == K->ne[0]);
            sn_cuda_flash_attn_ext_tile_case<128, 128>(ctx, dst);
        } break;
        case 192: {
            SN_ASSERT(V->ne[0] == 128);
            sn_cuda_flash_attn_ext_tile_case<192, 128>(ctx, dst);
        } break;
        case 256: {
            SN_ASSERT(V->ne[0] == K->ne[0]);
            sn_cuda_flash_attn_ext_tile_case<256, 256>(ctx, dst);
        } break;
        case 320: {
            SN_ASSERT(V->ne[0] == 256);
            sn_cuda_flash_attn_ext_tile_case<320, 256>(ctx, dst);
        } break;
        case 512: {
            SN_ASSERT(V->ne[0] == K->ne[0]);
            sn_cuda_flash_attn_ext_tile_case<512, 512>(ctx, dst);
        } break;
        case 576: {
            SN_ASSERT(V->ne[0] == 512);
            sn_cuda_flash_attn_ext_tile_case<576, 512>(ctx, dst);
        } break;
        default:
            SN_ABORT("Unsupported head size");
    }
}
