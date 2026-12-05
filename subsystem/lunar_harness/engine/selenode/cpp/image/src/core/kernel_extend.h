#ifndef __SNI_CORE_KERNEL_EXTEND_H__
#define __SNI_CORE_KERNEL_EXTEND_H__

#include <cstdint>
#include <vector>

#include "selenode_backend.h"
#include "selenode_kernel.h"

struct SNRunnerContext;

constexpr uint32_t SN_PRECISION_F32_VULKAN = 1u << 0;
constexpr uint32_t SN_PRECISION_F32_ROCM   = 1u << 1;

#define EPS 1e-05f

static_assert(SN_MAX_NAME >= 160, "SN_MAX_NAME must be at least 160");

sn_tensor* sn_ext_cont(SNRunnerContext* runner_ctx, sn_tensor* x);

// torch like permute
sn_tensor* sn_ext_torch_permute(SNRunnerContext* runner_ctx,
                                    sn_tensor* x,
                                    int axis0,
                                    int axis1,
                                    int axis2,
                                    int axis3);

sn_tensor* sn_ext_slice(SNRunnerContext* runner_ctx,
                            sn_tensor* x,
                            int dim,
                            int64_t start,
                            int64_t end,
                            bool cont = true);

// example: [N, 3*C, H, W] => ([N, C, H, W], [N, C, H, W], [N, C, H, W])
std::vector<sn_tensor*> sn_ext_chunk(SNRunnerContext* runner_ctx,
                                         sn_tensor* x,
                                         int num,
                                         int64_t dim,
                                         bool cont = true);

sn_tensor* sn_ext_silu_act(SNRunnerContext* runner_ctx, sn_tensor* x, bool gate_first = true);

// Without gate, hidden contains [hidden, gate] packed along ne[0].
sn_tensor* sn_ext_situ(SNRunnerContext* runner_ctx, sn_tensor* hidden, sn_tensor* gate = nullptr);

sn_tensor* sn_ext_scale(SNRunnerContext* runner_ctx, sn_tensor* x, float factor, bool inplace = false);

// scale and optional shift must already be broadcastable to x in sn layout.
// Computes (x + x * scale) + shift; F32 uses sd.modulate.v1 when supported by ctx->backend.
sn_tensor* sn_ext_modulate(SNRunnerContext* runner_ctx,
                               sn_tensor* x,
                               sn_tensor* shift,
                               sn_tensor* scale);

sn_tensor* sn_ext_gelu(SNRunnerContext* runner_ctx, sn_tensor* x, bool inplace = false);

sn_tensor* sn_ext_gelu_quick(SNRunnerContext* runner_ctx, sn_tensor* x, bool inplace = false);

sn_tensor* sn_ext_linear(SNRunnerContext* runner_ctx,
                             sn_tensor* x,
                             sn_tensor* w,
                             sn_tensor* b,
                             bool force_prec_f32 = false,
                             float scale         = 1.f);

sn_tensor* sn_ext_pad_ext(SNRunnerContext* runner_ctx,
                              sn_tensor* x,
                              int lp0,
                              int rp0,
                              int lp1,
                              int rp1,
                              int lp2,
                              int rp2,
                              int lp3,
                              int rp3,
                              bool circular_x = false,
                              bool circular_y = false);

sn_tensor* sn_ext_pad(SNRunnerContext* runner_ctx,
                          sn_tensor* x,
                          int p0,
                          int p1,
                          int p2          = 0,
                          int p3          = 0,
                          bool circular_x = false,
                          bool circular_y = false);

// sn layout: x [L, IC, N], w [K, IC/groups, OC], b [OC], result [OL, OC, N].
// force_prec_f32 keeps both input patches and weights in F32.
sn_tensor* sn_ext_conv_1d(SNRunnerContext* runner_ctx,
                              sn_tensor* x,
                              sn_tensor* w,
                              sn_tensor* b,
                              int s0              = 1,
                              int p0              = 0,
                              int d0              = 1,
                              int64_t groups      = 1,
                              bool force_prec_f32 = false);

// w: [OC，IC, KH, KW]
// x: [N, IC, IH, IW]
// b: [OC,]
// result: [N, OC, OH, OW]
sn_tensor* sn_ext_conv_2d(SNRunnerContext* runner_ctx,
                              sn_tensor* x,
                              sn_tensor* w,
                              sn_tensor* b,
                              int s0          = 1,
                              int s1          = 1,
                              int p0          = 0,
                              int p1          = 0,
                              int d0          = 1,
                              int d1          = 1,
                              bool direct     = false,
                              bool circular_x = false,
                              bool circular_y = false,
                              float scale     = 1.f);

// w: [OC，IC, KD, 1 * 1]
// x: [N, IC, IH, IW]
// b: [OC,]
// result: [N*OC, OD, OH, OW]
sn_tensor* sn_ext_conv_3d(SNRunnerContext* runner_ctx,
                              sn_tensor* x,
                              sn_tensor* w,
                              sn_tensor* b,
                              int64_t IC,
                              int s0              = 1,
                              int s1              = 1,
                              int s2              = 1,
                              int p0              = 0,
                              int p1              = 0,
                              int p2              = 0,
                              int d0              = 1,
                              int d1              = 1,
                              int d2              = 1,
                              bool force_prec_f32 = false,
                              bool direct         = false,
                              float scale         = 1.f,
                              bool allow_conv2d   = false);

// Constant and cast helpers require the built-in tensors initialized by SNRunner.
sn_tensor* sn_ext_full(SNRunnerContext* runner_ctx,
                           float value,
                           int64_t ne0,
                           int64_t ne1,
                           int64_t ne2,
                           int64_t ne3);

sn_tensor* sn_ext_zeros(SNRunnerContext* runner_ctx, int64_t ne0, int64_t ne1, int64_t ne2, int64_t ne3);

sn_tensor* sn_ext_zeros_like(SNRunnerContext* runner_ctx, sn_tensor* x);

sn_tensor* sn_ext_ones(SNRunnerContext* runner_ctx, int64_t ne0, int64_t ne1, int64_t ne2, int64_t ne3);

sn_tensor* sn_ext_ones_like(SNRunnerContext* runner_ctx, sn_tensor* x);

sn_tensor* sn_ext_cast_f32(SNRunnerContext* runner_ctx, sn_tensor* a);

// q: [N, L_q, C(n_head*d_head)] or [N*n_head, L_q, d_head]
// k: [N, L_k, n_kv_head*d_head] or [N*n_kv_head, L_k, d_head]
// v: [N, L_k, n_kv_head*d_head] or [N, L_k, n_kv_head, d_head]
// mask: [N, L_q, L_k]
// return: [N, L_q, C]
sn_tensor* sn_ext_attention_ext(SNRunnerContext* runner_ctx,
                                    sn_tensor* q,
                                    sn_tensor* k,
                                    sn_tensor* v,
                                    int64_t n_head,
                                    sn_tensor* mask     = nullptr,
                                    bool skip_reshape     = false,
                                    bool flash_attn       = false,
                                    float kv_scale        = 1.0f,
                                    bool* used_flash_attn = nullptr);

sn_tensor* sn_ext_layer_norm(SNRunnerContext* runner_ctx,
                                 sn_tensor* x,
                                 sn_tensor* w,
                                 sn_tensor* b,
                                 float eps = EPS);

sn_tensor* sn_ext_group_norm(SNRunnerContext* runner_ctx,
                                 sn_tensor* x,
                                 sn_tensor* w,
                                 sn_tensor* b,
                                 int num_groups = 32,
                                 float eps      = 1e-6f);

sn_tensor* sn_ext_timestep_embedding(SNRunnerContext* runner_ctx,
                                         sn_tensor* timesteps,
                                         int dim,
                                         int max_period    = 10000,
                                         float time_factor = 1.0f);

sn_tensor* sn_ext_vec_concat(SNRunnerContext* runner_ctx, std::vector<sn_tensor*>& tensors, int dim);

// x: F32 [head_dim, heads, tokens, batch], pe: F32 [2, 2, rot_dim/2, tokens].
// Returns [head_dim, tokens, heads*batch]; channels beyond rot_dim are unchanged.
sn_tensor* sn_ext_rope_apply(SNRunnerContext* runner_ctx,
                                 sn_tensor* x,
                                 sn_tensor* pe,
                                 bool interleaved = true);

sn_tensor* sn_ext_repeat_4d(SNRunnerContext* runner_ctx,
                                sn_tensor* x,
                                int64_t ne0,
                                int64_t ne1,
                                int64_t ne2,
                                int64_t ne3);

sn_tensor* sn_ext_repeat(SNRunnerContext* runner_ctx, sn_tensor* x, sn_tensor* shape);

sn_tensor* sn_ext_embedding(SNRunnerContext* runner_ctx,
                                sn_tensor* weight,
                                sn_tensor* input_ids,
                                sn_tensor* weight_scale = nullptr,
                                int group_size            = 0);

sn_tensor* sn_ext_prepare_linear_weight(SNRunnerContext* runner_ctx,
                                            sn_tensor* w,
                                            sn_tensor* x,
                                            bool force_prec_f32);

bool sn_ext_force_prec_f32(SNRunnerContext* runner_ctx,
                             bool requested,
                             uint32_t flags);

sn_tensor* sn_ext_conv_2d_grouped(SNRunnerContext* runner_ctx,
                                      sn_tensor* x,
                                      sn_tensor* w,
                                      sn_tensor* b,
                                      int groups,
                                      int s0          = 1,
                                      int s1          = 1,
                                      int p0          = 0,
                                      int p1          = 0,
                                      int d0          = 1,
                                      int d1          = 1,
                                      bool direct     = false,
                                      bool circular_x = false,
                                      bool circular_y = false,
                                      float scale     = 1.f);

#endif  // __SNI_CORE_KERNEL_EXTEND_H__
