#include "selenode/operator/ops.h"


namespace selenode { namespace op {
namespace {

Tensor named(sn_tensor* t, const char* name) {
    if (t != nullptr && name != nullptr) {
        sn_set_name(t, name);
    }
    return Tensor(t);
}

} // namespace

Tensor add(Context& ctx, Tensor a, Tensor b, const char* name) {
    return named(sn_add(ctx.raw(), a.raw(), b.raw()), name);
}

Tensor mul(Context& ctx, Tensor a, Tensor b, const char* name) {
    return named(sn_mul(ctx.raw(), a.raw(), b.raw()), name);
}

Tensor scale(Context& ctx, Tensor a, float factor, const char* name) {
    return named(sn_scale(ctx.raw(), a.raw(), factor), name);
}

Tensor matmul(Context& ctx, Tensor a, Tensor b, const char* name) {
    return named(sn_mul_mat(ctx.raw(), a.raw(), b.raw()), name);
}

Tensor rms_norm(Context& ctx, Tensor a, float eps, const char* name) {
    return named(sn_rms_norm(ctx.raw(), a.raw(), eps), name);
}

Tensor softmax(Context& ctx, Tensor a, const char* name) {
    return named(sn_soft_max(ctx.raw(), a.raw()), name);
}

Tensor softmax_scaled(Context& ctx, Tensor a, float scale, const char* name) {
    return named(sn_soft_max_ext(ctx.raw(), a.raw(), nullptr, scale, 0.0f), name);
}

Tensor silu(Context& ctx, Tensor a, const char* name) {
    return named(sn_silu(ctx.raw(), a.raw()), name);
}

Tensor gelu(Context& ctx, Tensor a, const char* name) {
    return named(sn_gelu(ctx.raw(), a.raw()), name);
}

Tensor gelu_erf(Context& ctx, Tensor a, const char* name) {
    return named(sn_gelu_erf(ctx.raw(), a.raw()), name);
}

Tensor cast(Context& ctx, Tensor a, DType type, const char* name) {
    return named(sn_cast(ctx.raw(), a.raw(), to_kernel_type(type)), name);
}

Tensor norm(Context& ctx, Tensor a, float eps, const char* name) {
    return named(sn_norm(ctx.raw(), a.raw(), eps), name);
}

Tensor im2col(Context& ctx, Tensor kernel, Tensor a, int s0, int s1, int p0, int p1, int d0,
              int d1, bool is_2d, const char* name, DType dst) {
    return named(sn_im2col(ctx.raw(), kernel.raw(), a.raw(), s0, s1, p0, p1, d0, d1, is_2d,
                             to_kernel_type(dst)),
                 name);
}

Tensor tanh(Context& ctx, Tensor a, const char* name) {
    return named(sn_tanh(ctx.raw(), a.raw()), name);
}

Tensor sigmoid(Context& ctx, Tensor a, const char* name) {
    return named(sn_sigmoid(ctx.raw(), a.raw()), name);
}

Tensor softplus(Context& ctx, Tensor a, const char* name) {
    return named(sn_softplus(ctx.raw(), a.raw()), name);
}

Tensor get_rows(Context& ctx, Tensor table, Tensor ids, const char* name) {
    return named(sn_get_rows(ctx.raw(), table.raw(), ids.raw()), name);
}

Tensor concat(Context& ctx, Tensor a, Tensor b, const char* name) {
    return named(sn_concat(ctx.raw(), a.raw(), b.raw(), 0), name);
}

Tensor concat_tokens(Context& ctx, Tensor a, Tensor b, const char* name) {
    return named(sn_concat(ctx.raw(), a.raw(), b.raw(), 1), name);
}

Tensor top_k(Context& ctx, Tensor a, int k, const char* name) {
    return named(sn_top_k(ctx.raw(), a.raw(), k), name);
}

Tensor mul_mat_id(Context& ctx, Tensor as, Tensor b, Tensor ids, const char* name) {
    return named(sn_mul_mat_id(ctx.raw(), as.raw(), b.raw(), ids.raw()), name);
}

Tensor sum_rows(Context& ctx, Tensor a, const char* name) {
    return named(sn_sum_rows(ctx.raw(), a.raw()), name);
}

Tensor div(Context& ctx, Tensor a, Tensor b, const char* name) {
    return named(sn_div(ctx.raw(), a.raw(), b.raw()), name);
}

Tensor clamp(Context& ctx, Tensor a, float min, float max, const char* name) {
    return named(sn_clamp(ctx.raw(), a.raw(), min, max), name);
}

Tensor abs(Context& ctx, Tensor a, const char* name) {
    return named(sn_abs(ctx.raw(), a.raw()), name);
}

Tensor sgn(Context& ctx, Tensor a, const char* name) {
    return named(sn_sgn(ctx.raw(), a.raw()), name);
}

Tensor sqrt(Context& ctx, Tensor a, const char* name) {
    return named(sn_sqrt(ctx.raw(), a.raw()), name);
}

Tensor repeat_to(Context& ctx, Tensor a, int64_t ne0, int64_t ne1, int64_t ne2, const char* name) {
    return named(sn_repeat_4d(ctx.raw(), a.raw(), ne0, ne1, ne2, 1), name);
}

Tensor rope(Context& ctx, Tensor a, Tensor pos, const RopeConfig& cfg, const char* name) {
    return named(sn_rope_ext(ctx.raw(), a.raw(), pos.raw(),
                               cfg.factors.valid() ? cfg.factors.raw() : nullptr, cfg.n_dims,
                               static_cast<int>(cfg.type), cfg.n_ctx_orig, cfg.freq_base, cfg.freq_scale,
                               cfg.ext_factor, cfg.attn_factor, cfg.beta_fast, cfg.beta_slow),
                 name);
}

Tensor rope_multi(Context& ctx, Tensor a, Tensor pos, const RopeMultiConfig& cfg,
                  const char* name) {
    int sections[4] = {cfg.sections[0], cfg.sections[1], cfg.sections[2], cfg.sections[3]};
    return named(sn_rope_multi(ctx.raw(), a.raw(), pos.raw(), nullptr, cfg.n_dims, sections,
                                 static_cast<int>(cfg.type), cfg.n_ctx_orig, cfg.freq_base,
                                 cfg.freq_scale,
                                 cfg.ext_factor, cfg.attn_factor, cfg.beta_fast, cfg.beta_slow),
                 name);
}

Tensor view_1d(Context& ctx, Tensor a, int64_t ne0, size_t offset, const char* name) {
    return named(sn_view_1d(ctx.raw(), a.raw(), ne0, offset), name);
}

Tensor view_2d(Context& ctx, Tensor a, int64_t ne0, int64_t ne1, size_t nb1, size_t offset,
               const char* name) {
    return named(sn_view_2d(ctx.raw(), a.raw(), ne0, ne1, nb1, offset), name);
}

Tensor view_3d(Context& ctx, Tensor a, int64_t ne0, int64_t ne1, int64_t ne2, size_t nb1,
               size_t nb2, size_t offset, const char* name) {
    return named(sn_view_3d(ctx.raw(), a.raw(), ne0, ne1, ne2, nb1, nb2, offset), name);
}

Tensor view_4d(Context& ctx, Tensor a, int64_t ne0, int64_t ne1, int64_t ne2, int64_t ne3,
               size_t nb1, size_t nb2, size_t nb3, size_t offset, const char* name) {
    return named(sn_view_4d(ctx.raw(), a.raw(), ne0, ne1, ne2, ne3, nb1, nb2, nb3, offset),
                 name);
}

Tensor cpy(Context& ctx, Tensor src, Tensor dst, const char* name) {
    return named(sn_cpy(ctx.raw(), src.raw(), dst.raw()), name);
}

Tensor set_2d(Context& ctx, Tensor a, Tensor src, size_t nb1, size_t offset, const char* name) {
    return named(sn_set_2d(ctx.raw(), a.raw(), src.raw(), nb1, offset), name);
}

Tensor set_rows(Context& ctx, Tensor cache, Tensor src, Tensor idx, const char* name) {
    return named(sn_set_rows(ctx.raw(), cache.raw(), src.raw(), idx.raw()), name);
}

Tensor flash_attn_ext(Context& ctx, Tensor q, Tensor k, Tensor v, Tensor mask, float scale,
                      float max_bias, float logit_softcap, const char* name) {
    return named(sn_flash_attn_ext(ctx.raw(), q.raw(), k.raw(), v.raw(),
                                     mask.valid() ? mask.raw() : nullptr, scale, max_bias,
                                     logit_softcap),
                 name);
}

Tensor flash_attn_ext_rows(Context& ctx, Tensor q, Tensor k, Tensor v, Tensor mask, Tensor kv_rows,
                           float scale, float max_bias, float logit_softcap, const char* name) {
    return named(sn_flash_attn_ext_rows(ctx.raw(), q.raw(), k.raw(), v.raw(),
                                          mask.valid() ? mask.raw() : nullptr, kv_rows.raw(),
                                          scale, max_bias, logit_softcap),
                 name);
}

void flash_attn_ext_set_n_kv_max(Tensor t, int32_t n_kv_max) {
    sn_flash_attn_ext_set_n_kv_max(t.raw(), n_kv_max);
}

void flash_attn_ext_set_acc_f32(Tensor t) {
    sn_prec_set_acc(t.raw(), SN_PREC_F32);
}

Tensor lightning_indexer(Context& ctx, Tensor q, Tensor k, Tensor weights, Tensor mask,
                         const char* name) {
    return named(sn_lightning_indexer(ctx.raw(), q.raw(), k.raw(), weights.raw(), mask.raw()), name);
}

Tensor top_k_mask(Context& ctx, Tensor mask, Tensor top_k, Tensor score, Tensor blocks, Tensor extra,
                  const char* name) {
    return named(sn_top_k_mask(ctx.raw(), mask.raw(), top_k.raw(),
                               score.valid() ? score.raw() : nullptr,
                               blocks.valid() ? blocks.raw() : nullptr,
                               extra.valid() ? extra.raw() : nullptr),
                 name);
}

Tensor reshape_2d(Context& ctx, Tensor a, int64_t ne0, int64_t ne1, const char* name) {
    return named(sn_reshape_2d(ctx.raw(), a.raw(), ne0, ne1), name);
}

Tensor reshape_3d(Context& ctx, Tensor a, int64_t ne0, int64_t ne1, int64_t ne2,
                  const char* name) {
    return named(sn_reshape_3d(ctx.raw(), a.raw(), ne0, ne1, ne2), name);
}

Tensor reshape_4d(Context& ctx, Tensor a, int64_t ne0, int64_t ne1, int64_t ne2, int64_t ne3,
                  const char* name) {
    return named(sn_reshape_4d(ctx.raw(), a.raw(), ne0, ne1, ne2, ne3), name);
}

Tensor ssm_conv(Context& ctx, Tensor sx, Tensor c, const char* name) {
    return named(sn_ssm_conv(ctx.raw(), sx.raw(), c.raw()), name);
}

Tensor gated_delta_net(Context& ctx, Tensor q, Tensor k, Tensor v, Tensor g, Tensor beta,
                       Tensor state, int64_t K, const char* name) {
    return named(sn_gated_delta_net(ctx.raw(), q.raw(), k.raw(), v.raw(), g.raw(), beta.raw(),
                                      state.raw(), K),
                 name);
}

Tensor dsv4_hc_pre_gated(Context& ctx, Tensor x, Tensor gate, float scale, const char* name) {
    return named(sn_dsv4_hc_pre_gated(ctx.raw(), x.raw(), gate.raw(), scale), name);
}

Tensor dsv4_hc_post(Context& ctx, Tensor x, Tensor residual, Tensor post, const char* name) {
    return named(sn_dsv4_hc_post(ctx.raw(), x.raw(), residual.raw(), post.raw(), nullptr), name);
}

Tensor permute(Context& ctx, Tensor a, int axis0, int axis1, int axis2, int axis3,
               const char* name) {
    return named(sn_permute(ctx.raw(), a.raw(), axis0, axis1, axis2, axis3), name);
}

Tensor transpose(Context& ctx, Tensor a, const char* name) {
    return named(sn_transpose(ctx.raw(), a.raw()), name);
}

Tensor cont(Context& ctx, Tensor a, const char* name) {
    return named(sn_cont(ctx.raw(), a.raw()), name);
}

} } // namespace selenode::op

