#pragma once

#include "selenode_kernel.h"

//
// cache line
//
// TODO: rework CACHE_LINE_SIZE so std::hardware_destructive_interference_size
// can be used consistently between C and C++ TUs; the previous macro form
// diverged based on include order and undersized the work buffer.
#if defined(__POWER9_VECTOR__)
#define CACHE_LINE_SIZE 128
#elif defined(__VXE__) || defined(__VXE2__)
#define CACHE_LINE_SIZE 256
#else
#define CACHE_LINE_SIZE 64
#endif

static const size_t CACHE_LINE_SIZE_F32 = CACHE_LINE_SIZE/sizeof(float);

// Work buffer size for im2col operations in CONV2D
#define SN_IM2COL_WORK_SIZE (16 * 1024 * 1024)

#ifdef __cplusplus
extern "C" {
#endif

void sn_compute_forward_dup(const struct sn_compute_params * params, struct sn_tensor * dst);
void sn_compute_forward_add(const struct sn_compute_params * params, struct sn_tensor * dst);
void sn_compute_forward_add_id(const struct sn_compute_params * params, struct sn_tensor * dst);
void sn_compute_forward_add1(const struct sn_compute_params * params, struct sn_tensor * dst);
void sn_compute_forward_acc(const struct sn_compute_params * params, struct sn_tensor * dst);
void sn_compute_forward_sum(const struct sn_compute_params * params, struct sn_tensor * dst);
void sn_compute_forward_sum_rows(const struct sn_compute_params * params, struct sn_tensor * dst);
void sn_compute_forward_cumsum(const struct sn_compute_params * params, struct sn_tensor * dst);
void sn_compute_forward_mean(const struct sn_compute_params * params, struct sn_tensor * dst);
void sn_compute_forward_argmax(const struct sn_compute_params * params, struct sn_tensor * dst);
void sn_compute_forward_count_equal(const struct sn_compute_params * params, struct sn_tensor * dst);
void sn_compute_forward_repeat(const struct sn_compute_params * params, struct sn_tensor * dst);
void sn_compute_forward_repeat_back(const struct sn_compute_params * params, struct sn_tensor * dst);
void sn_compute_forward_concat(const struct sn_compute_params * params, struct sn_tensor * dst);
void sn_compute_forward_silu_back(const struct sn_compute_params * params, struct sn_tensor * dst);
void sn_compute_forward_sigmoid_back(const struct sn_compute_params * params, struct sn_tensor * dst);
void sn_compute_forward_norm(const struct sn_compute_params * params, struct sn_tensor * dst);
void sn_compute_forward_rms_norm(const struct sn_compute_params * params, struct sn_tensor * dst);
void sn_compute_forward_rms_norm_mul_fused(const struct sn_compute_params * params, struct sn_tensor * dst_rms_norm, struct sn_tensor * dst_mul);
void sn_compute_forward_rms_norm_back(const struct sn_compute_params * params, struct sn_tensor * dst);
void sn_compute_forward_group_norm(const struct sn_compute_params * params, struct sn_tensor * dst);
void sn_compute_forward_l2_norm(const struct sn_compute_params * params, struct sn_tensor * dst);
void sn_compute_forward_out_prod(const struct sn_compute_params * params, struct sn_tensor * dst);
void sn_compute_forward_scale(const struct sn_compute_params * params, struct sn_tensor * dst);
void sn_compute_forward_set(const struct sn_compute_params * params, struct sn_tensor * dst);
void sn_compute_forward_cpy(const struct sn_compute_params * params, struct sn_tensor * dst);
void sn_compute_forward_cont(const struct sn_compute_params * params, struct sn_tensor * dst);
void sn_compute_forward_get_rows(const struct sn_compute_params * params, struct sn_tensor * dst);
void sn_compute_forward_get_rows_back(const struct sn_compute_params * params, struct sn_tensor * dst);
void sn_compute_forward_set_rows(const struct sn_compute_params * params, struct sn_tensor * dst);
void sn_compute_forward_diag(const struct sn_compute_params * params, struct sn_tensor * dst);
void sn_compute_forward_soft_max(const struct sn_compute_params * params, struct sn_tensor * dst);
void sn_compute_forward_soft_max_ext_back(const struct sn_compute_params * params, struct sn_tensor * dst);
void sn_compute_forward_rope(const struct sn_compute_params * params, struct sn_tensor * dst);
void sn_compute_forward_rope_back(const struct sn_compute_params * params, struct sn_tensor * dst);
void sn_compute_forward_clamp(const struct sn_compute_params * params, struct sn_tensor * dst);
void sn_compute_forward_conv_transpose_1d(const struct sn_compute_params * params, struct sn_tensor * dst);
void sn_compute_forward_im2col(const struct sn_compute_params * params, struct sn_tensor * dst);
void sn_compute_forward_im2col_back_f32(const struct sn_compute_params * params, struct sn_tensor * dst);
void sn_compute_forward_im2col_3d(const struct sn_compute_params * params, struct sn_tensor * dst);
void sn_compute_forward_col2im_1d(const struct sn_compute_params * params, struct sn_tensor * dst);
void sn_compute_forward_conv_2d(const struct sn_compute_params * params, struct sn_tensor * dst);
void sn_compute_forward_conv_3d(const struct sn_compute_params * params, struct sn_tensor * dst);
void sn_compute_forward_conv_transpose_2d(const struct sn_compute_params * params, struct sn_tensor * dst);
void sn_compute_forward_conv_2d_dw(const struct sn_compute_params * params, struct sn_tensor * dst);
void sn_compute_forward_pool_1d(const struct sn_compute_params * params, struct sn_tensor * dst);
void sn_compute_forward_pool_2d(const struct sn_compute_params * params, struct sn_tensor * dst);
void sn_compute_forward_pool_2d_back(const struct sn_compute_params * params, struct sn_tensor * dst);
void sn_compute_forward_upscale(const struct sn_compute_params * params, struct sn_tensor * dst);
void sn_compute_forward_pad(const struct sn_compute_params * params, struct sn_tensor * dst);
void sn_compute_forward_pad_reflect_1d(const struct sn_compute_params * params, struct sn_tensor * dst);
void sn_compute_forward_roll(const struct sn_compute_params * params, struct sn_tensor * dst);
void sn_compute_forward_arange(const struct sn_compute_params * params, struct sn_tensor * dst);
void sn_compute_forward_timestep_embedding(const struct sn_compute_params * params, struct sn_tensor * dst);
void sn_compute_forward_argsort(const struct sn_compute_params * params, struct sn_tensor * dst);
void sn_compute_forward_top_k(const struct sn_compute_params * params, struct sn_tensor * dst);
void sn_compute_forward_leaky_relu(const struct sn_compute_params * params, struct sn_tensor * dst);
void sn_compute_forward_tri(const struct sn_compute_params * params, struct sn_tensor * dst);
void sn_compute_forward_fill(const struct sn_compute_params * params, struct sn_tensor * dst);
void sn_compute_forward_sleep(const struct sn_compute_params * params, struct sn_tensor * dst);
void sn_compute_forward_flash_attn_ext(const struct sn_compute_params * params, struct sn_tensor * dst);
void sn_compute_forward_flash_attn_back(
        const struct sn_compute_params * params,
        const bool masked,
        struct sn_tensor * dst);
void sn_compute_forward_ssm_conv(const struct sn_compute_params * params, struct sn_tensor * dst);
void sn_compute_forward_ssm_scan(const struct sn_compute_params * params, struct sn_tensor * dst);
void sn_compute_forward_win_part(const struct sn_compute_params * params, struct sn_tensor * dst);
void sn_compute_forward_win_unpart(const struct sn_compute_params * params, struct sn_tensor * dst);
void sn_compute_forward_unary(const struct sn_compute_params * params, struct sn_tensor * dst);
void sn_compute_forward_glu(const struct sn_compute_params * params, struct sn_tensor * dst);
void sn_compute_forward_get_rel_pos(const struct sn_compute_params * params, struct sn_tensor * dst);
void sn_compute_forward_add_rel_pos(const struct sn_compute_params * params, struct sn_tensor * dst);
void sn_compute_forward_rwkv_wkv6(const struct sn_compute_params * params, struct sn_tensor * dst);
void sn_compute_forward_rwkv_wkv7(const struct sn_compute_params * params, struct sn_tensor * dst);
void sn_compute_forward_solve_tri(const struct sn_compute_params * params, struct sn_tensor * dst);
void sn_compute_forward_gla(const struct sn_compute_params * params, struct sn_tensor * dst);
void sn_compute_forward_gated_delta_net(const struct sn_compute_params * params, struct sn_tensor * dst);
void sn_compute_forward_lightning_indexer(const struct sn_compute_params * params, struct sn_tensor * dst);
void sn_compute_forward_dsv4_hc_comb(const struct sn_compute_params * params, struct sn_tensor * dst);
void sn_compute_forward_dsv4_hc_pre(const struct sn_compute_params * params, struct sn_tensor * dst);
void sn_compute_forward_dsv4_hc_post(const struct sn_compute_params * params, struct sn_tensor * dst);
void sn_compute_forward_top_k_mask(const struct sn_compute_params * params, struct sn_tensor * dst);
void sn_compute_forward_map_custom1(const struct sn_compute_params * params, struct sn_tensor * dst);
void sn_compute_forward_map_custom2(const struct sn_compute_params * params, struct sn_tensor * dst);
void sn_compute_forward_map_custom3(const struct sn_compute_params * params, struct sn_tensor * dst);
void sn_compute_forward_custom(const struct sn_compute_params * params, struct sn_tensor * dst);
void sn_compute_forward_cross_entropy_loss(const struct sn_compute_params * params, struct sn_tensor * dst);
void sn_compute_forward_cross_entropy_loss_back(const struct sn_compute_params * params, struct sn_tensor * dst);
void sn_compute_forward_opt_step_adamw(const struct sn_compute_params * params, struct sn_tensor * dst);
void sn_compute_forward_mul_mat(const struct sn_compute_params * params, struct sn_tensor * dst);
void sn_compute_forward_fwht(const struct sn_compute_params * params, struct sn_tensor * dst);
void sn_compute_forward_opt_step_sgd(const struct sn_compute_params * params, struct sn_tensor * dst);
#ifdef __cplusplus
}
#endif
