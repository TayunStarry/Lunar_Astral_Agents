#include "core/kernel_extend.h"

#include <cmath>
#include <stdexcept>
#include <utility>
#include <vector>

#include "core/kernel_backend.h"
#include "core/graph_runner.h"

sn_tensor* sn_ext_cont(SNRunnerContext* runner_ctx, sn_tensor* x) {
    auto ctx = runner_ctx->sn_ctx;
    if (sn_is_contiguous(x)) {
        return x;
    }
    return sn_cont(ctx, x);
}

sn_tensor* sn_ext_torch_permute(SNRunnerContext* runner_ctx,
                                    sn_tensor* x,
                                    int axis0,
                                    int axis1,
                                    int axis2,
                                    int axis3) {
    auto ctx          = runner_ctx->sn_ctx;
    int torch_axes[4] = {axis0, axis1, axis2, axis3};

    int sn_axes[4] = {0};
    for (int i = 0; i < 4; ++i) {
        int found = 0;
        for (int j = 0; j < 4; ++j) {
            if (torch_axes[j] == i) {
                sn_axes[i] = j;
                found        = 1;
                break;
            }
        }
        SN_ASSERT(found && "Invalid permute input: must be a permutation of 0-3");
    }

    return sn_permute(ctx, x, sn_axes[0], sn_axes[1], sn_axes[2], sn_axes[3]);
}

sn_tensor* sn_ext_slice(SNRunnerContext* runner_ctx,
                            sn_tensor* x,
                            int dim,
                            int64_t start,
                            int64_t end,
                            bool cont) {
    auto ctx = runner_ctx->sn_ctx;
    SN_ASSERT(dim >= 0 && dim < 4);
    if (x->ne[dim] == 1) {
        return x;
    }
    while (start < 0) {
        start = x->ne[dim] + start;
    }
    while (end < 0) {
        end = x->ne[dim] + end;
    }
    SN_ASSERT(end > start);
    SN_ASSERT(start >= 0 && start < x->ne[dim]);
    SN_ASSERT(end > start && end <= x->ne[dim]);

    int64_t slice_size  = end - start;
    int64_t slice_ne[4] = {x->ne[0], x->ne[1], x->ne[2], x->ne[3]};
    slice_ne[dim]       = slice_size;

    x = sn_view_4d(ctx, x,
                     slice_ne[0], slice_ne[1], slice_ne[2], slice_ne[3],
                     x->nb[1], x->nb[2], x->nb[3], start * x->nb[dim]);

    if (cont) {
        x = sn_cont(ctx, x);
    }

    return x;
}

std::vector<sn_tensor*> sn_ext_chunk(SNRunnerContext* runner_ctx,
                                         sn_tensor* x,
                                         int num,
                                         int64_t dim,
                                         bool cont) {
    auto ctx = runner_ctx->sn_ctx;
    SN_ASSERT(dim >= 0 && dim < 4);
    SN_ASSERT(x->ne[dim] % num == 0);

    std::vector<sn_tensor*> chunks;
    int64_t chunk_size  = x->ne[dim] / num;
    int64_t stride      = chunk_size * x->nb[dim];
    int64_t chunk_ne[4] = {x->ne[0], x->ne[1], x->ne[2], x->ne[3]};
    chunk_ne[dim]       = chunk_size;
    for (int i = 0; i < num; i++) {
        auto chunk = sn_view_4d(
            ctx, x,
            chunk_ne[0], chunk_ne[1], chunk_ne[2], chunk_ne[3],
            x->nb[1], x->nb[2], x->nb[3], stride * i);
        if (cont) {
            chunk = sn_cont(ctx, chunk);
        }
        chunks.push_back(chunk);
    }

    return chunks;
}

sn_tensor* sn_ext_silu_act(SNRunnerContext* runner_ctx, sn_tensor* x, bool gate_first) {
    auto ctx = runner_ctx->sn_ctx;
    // x: [ne3, ne2, ne1, ne0]
    // return: [ne3, ne2, ne1, ne0/2]

    SN_ASSERT(x->ne[0] % 2 == 0);
    if (!sn_is_contiguous_1(x)) {
        x = sn_cont(ctx, x);
    }
    return gate_first ? sn_swiglu(ctx, x) : sn_swiglu_swapped(ctx, x);
}

sn_tensor* sn_ext_situ(SNRunnerContext* runner_ctx, sn_tensor* hidden, sn_tensor* gate) {
    if (!gate) {
        const auto dim = hidden->ne[0] / 2;
        gate           = sn_ext_slice(runner_ctx, hidden, 0, dim, 2 * dim);
        hidden         = sn_ext_slice(runner_ctx, hidden, 0, 0, dim);
    }
    auto a = sn_scale(runner_ctx->sn_ctx, sn_tanh(runner_ctx->sn_ctx, sn_scale(runner_ctx->sn_ctx, gate, 0.25f)), 4.f);
    a      = sn_mul(runner_ctx->sn_ctx, a, sn_sigmoid(runner_ctx->sn_ctx, gate));
    auto b = sn_scale(runner_ctx->sn_ctx, sn_tanh(runner_ctx->sn_ctx, sn_scale(runner_ctx->sn_ctx, hidden, 1.f / 25.f)), 25.f);
    return sn_mul(runner_ctx->sn_ctx, a, b);
}

static bool sn_ext_is_padded_1d(const sn_tensor* x) {
    return x->nb[0] == sn_type_size(x->type) &&
           x->nb[2] == x->nb[1] * x->ne[1] &&
           x->nb[3] == x->nb[2] * x->ne[2];
}

sn_tensor* sn_ext_modulate(SNRunnerContext* runner_ctx,
                               sn_tensor* x,
                               sn_tensor* shift,
                               sn_tensor* scale) {
    // Preserve separate multiply/add nodes for rounding and backend fusion matching.
    x = sn_add(runner_ctx->sn_ctx, x, sn_mul(runner_ctx->sn_ctx, x, scale));
    if (shift != nullptr) {
        x = sn_add(runner_ctx->sn_ctx, x, shift);
    }
    return x;
}

sn_tensor* sn_ext_scale(SNRunnerContext* runner_ctx, sn_tensor* x, float factor, bool inplace) {
    auto ctx = runner_ctx->sn_ctx;
    if (!sn_ext_is_padded_1d(x)) {
        x = sn_cont(ctx, x);
    }
    if (inplace) {
        x = sn_scale_inplace(ctx, x, factor);
    } else {
        x = sn_scale(ctx, x, factor);
    }
    return x;
}

sn_tensor* sn_ext_gelu(SNRunnerContext* runner_ctx, sn_tensor* x, bool inplace) {
    auto ctx = runner_ctx->sn_ctx;
    if (!sn_is_contiguous(x)) {
        x = sn_cont(ctx, x);
    }
    if (inplace) {
        x = sn_gelu_inplace(ctx, x);
    } else {
        x = sn_gelu(ctx, x);
    }
    return x;
}

sn_tensor* sn_ext_gelu_quick(SNRunnerContext* runner_ctx, sn_tensor* x, bool inplace) {
    auto ctx = runner_ctx->sn_ctx;
    if (!sn_is_contiguous(x)) {
        x = sn_cont(ctx, x);
    }
    if (inplace) {
        x = sn_gelu_quick_inplace(ctx, x);
    } else {
        x = sn_gelu_quick(ctx, x);
    }
    return x;
}

sn_tensor* sn_ext_linear(SNRunnerContext* runner_ctx,
                             sn_tensor* x,
                             sn_tensor* w,
                             sn_tensor* b,
                             bool force_prec_f32,
                             float scale) {
    auto ctx = runner_ctx->sn_ctx;
    w        = sn_ext_prepare_linear_weight(runner_ctx, w, x, force_prec_f32);
    if (scale != 1.f) {
        x = sn_ext_scale(runner_ctx, x, scale);
    }
    if (x->ne[2] * x->ne[3] > 1024) {
        // workaround: avoid sn cuda error
        int64_t ne2 = x->ne[2];
        int64_t ne3 = x->ne[3];
        x           = sn_reshape_2d(ctx, x, x->ne[0], x->ne[1] * x->ne[2] * x->ne[3]);
        x           = sn_mul_mat(ctx, w, x);
        if (force_prec_f32) {
            sn_prec_set_acc(x, SN_PREC_F32);
        }
        x = sn_reshape_4d(ctx, x, x->ne[0], x->ne[1] / ne2 / ne3, ne2, ne3);
    } else {
        x = sn_mul_mat(ctx, w, x);
        if (force_prec_f32) {
            sn_prec_set_acc(x, SN_PREC_F32);
        }
    }
    if (scale != 1.f) {
        x = sn_ext_scale(runner_ctx, x, 1.f / scale);
    }
    if (b != nullptr) {
        x = sn_add_inplace(ctx, x, b);
    }
    return x;
}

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
                              bool circular_x,
                              bool circular_y) {
    auto ctx     = runner_ctx->sn_ctx;
    auto backend = runner_ctx->backend;
    if (circular_x && circular_y) {
        return sn_pad_ext_circular(ctx, x, lp0, rp0, lp1, rp1, lp2, rp2, lp3, rp3);
    }

    if (circular_x && (lp0 != 0 || rp0 != 0)) {
        x   = sn_pad_ext_circular(ctx, x, lp0, rp0, 0, 0, 0, 0, 0, 0);
        lp0 = rp0 = 0;
    }
    if (circular_y && (lp1 != 0 || rp1 != 0)) {
        x   = sn_pad_ext_circular(ctx, x, 0, 0, lp1, rp1, 0, 0, 0, 0);
        lp1 = rp1 = 0;
    }

    if (lp0 != 0 || rp0 != 0 || lp1 != 0 || rp1 != 0 || lp2 != 0 || rp2 != 0 || lp3 != 0 || rp3 != 0) {
        sn_tensor* padded = sn_pad_ext(ctx, x, lp0, rp0, lp1, rp1, lp2, rp2, lp3, rp3);
        if (backend == nullptr || sn_backend_supports_op(backend, padded)) {
            x = padded;
        } else {
            // Some backends (e.g. Metal) only implement right-padding for
            // SN_OP_PAD (see #850): pad right by lp+rp instead, then roll
            // the padding around to the left. shift < ne always holds because
            // ne grew by lp+rp.
            x = sn_pad_ext(ctx, x, 0, lp0 + rp0, 0, lp1 + rp1, 0, lp2 + rp2, 0, lp3 + rp3);
            x = sn_roll(ctx, x, lp0, lp1, lp2, lp3);
        }
    }
    return x;
}

sn_tensor* sn_ext_pad(SNRunnerContext* runner_ctx,
                          sn_tensor* x,
                          int p0,
                          int p1,
                          int p2,
                          int p3,
                          bool circular_x,
                          bool circular_y) {
    return sn_ext_pad_ext(runner_ctx, x, 0, p0, 0, p1, 0, p2, 0, p3, circular_x, circular_y);
}

static sn_tensor* conv_1d(sn_context* ctx, sn_tensor* x, sn_tensor* w, int s0, int p0, int d0, bool force_prec_f32) {
    if (!force_prec_f32) {
        return sn_conv_1d(ctx, w, x, s0, p0, d0);
    }
    sn_tensor* patches = sn_im2col(ctx, w, x, s0, 0, p0, 0, d0, 0, false, SN_TYPE_F32);
    sn_tensor* result  = sn_mul_mat(ctx,
                                        sn_reshape_2d(ctx, patches, patches->ne[0], patches->ne[2] * patches->ne[1]),
                                        sn_reshape_2d(ctx, w, w->ne[0] * w->ne[1], w->ne[2]));
    result               = sn_reshape_3d(ctx, result, patches->ne[1], patches->ne[2], w->ne[2]);
    return sn_cont(ctx, sn_permute(ctx, result, 0, 2, 1, 3));
}

sn_tensor* sn_ext_conv_1d(SNRunnerContext* runner_ctx,
                              sn_tensor* x,
                              sn_tensor* w,
                              sn_tensor* b,
                              int s0,
                              int p0,
                              int d0,
                              int64_t groups,
                              bool force_prec_f32) {
    auto ctx = runner_ctx->sn_ctx;
    SN_ASSERT(s0 > 0 && p0 >= 0 && d0 > 0 && groups > 0);
    SN_ASSERT(x->type == SN_TYPE_F32 && x->ne[3] == 1 && w->ne[3] == 1);
    SN_ASSERT(x->ne[1] % groups == 0 && w->ne[2] % groups == 0);
    SN_ASSERT(w->ne[1] == x->ne[1] / groups);
    SN_ASSERT(b == nullptr || (b->type == SN_TYPE_F32 && sn_is_vector(b) && b->ne[0] == w->ne[2]));

    // im2col requires contiguous time rows; group views must retain the real channel and batch strides.
    if (!sn_is_contiguous(x)) {
        x = sn_cont(ctx, x);
    }
    if (force_prec_f32 && w->type != SN_TYPE_F32) {
        w = sn_cast(ctx, w, SN_TYPE_F32);
    }
    if (!sn_is_contiguous(w)) {
        w = sn_cont(ctx, w);
    }

    sn_tensor* result = nullptr;
    if (groups == 1) {
        result = conv_1d(ctx, x, w, s0, p0, d0, force_prec_f32);
    } else {
        const int64_t ic_g = x->ne[1] / groups;
        const int64_t oc_g = w->ne[2] / groups;
        std::vector<sn_tensor*> outputs;
        outputs.reserve(groups);
        for (int64_t group = 0; group < groups; ++group) {
            sn_tensor* x_i = sn_view_3d(ctx, x, x->ne[0], ic_g, x->ne[2], x->nb[1], x->nb[2], group * ic_g * x->nb[1]);
            sn_tensor* w_i = sn_view_3d(ctx, w, w->ne[0], ic_g, oc_g, w->nb[1], w->nb[2], group * oc_g * w->nb[2]);
            outputs.push_back(conv_1d(ctx, x_i, w_i, s0, p0, d0, force_prec_f32));
        }
        result = sn_ext_vec_concat(runner_ctx, outputs, 1);
    }
    if (b != nullptr) {
        if (!sn_is_contiguous(b)) {
            b = sn_cont(ctx, b);
        }
        b      = sn_reshape_3d(ctx, b, 1, w->ne[2], 1);
        result = sn_add_inplace(ctx, result, b);
    }
    return result;
}

sn_tensor* sn_ext_conv_2d(SNRunnerContext* runner_ctx,
                              sn_tensor* x,
                              sn_tensor* w,
                              sn_tensor* b,
                              int s0,
                              int s1,
                              int p0,
                              int p1,
                              int d0,
                              int d1,
                              bool direct,
                              bool circular_x,
                              bool circular_y,
                              float scale) {
    auto ctx = runner_ctx->sn_ctx;
    if (scale != 1.f) {
        x = sn_ext_scale(runner_ctx, x, scale);
    }
    if (w->ne[2] != x->ne[2] && sn_n_dims(w) == 2) {
        w = sn_reshape_4d(ctx, w, 1, 1, w->ne[0], w->ne[1]);
    }

    if ((p0 != 0 || p1 != 0) && (circular_x || circular_y)) {
        x  = sn_ext_pad_ext(runner_ctx, x, p0, p0, p1, p1, 0, 0, 0, 0, circular_x, circular_y);
        p0 = 0;
        p1 = 0;
    }

    if (direct) {
        x = sn_conv_2d_direct(ctx, w, x, s0, s1, p0, p1, d0, d1);
    } else {
        x = sn_conv_2d(ctx, w, x, s0, s1, p0, p1, d0, d1);
    }
    if (scale != 1.f) {
        x = sn_ext_scale(runner_ctx, x, 1.f / scale);
    }
    if (b != nullptr) {
        b = sn_reshape_4d(ctx, b, 1, 1, b->ne[0], 1);
        x = sn_add_inplace(ctx, x, b);
    }
    return x;
}

sn_tensor* sn_ext_conv_3d(SNRunnerContext* runner_ctx,
                              sn_tensor* x,
                              sn_tensor* w,
                              sn_tensor* b,
                              int64_t IC,
                              int s0,
                              int s1,
                              int s2,
                              int p0,
                              int p1,
                              int p2,
                              int d0,
                              int d1,
                              int d2,
                              bool force_prec_f32,
                              bool direct,
                              float scale,
                              bool allow_conv2d) {
    auto ctx     = runner_ctx->sn_ctx;
    auto backend = runner_ctx->backend;
    if (allow_conv2d && w->ne[2] == 1 && x->ne[2] == 1 && x->ne[3] == IC && p2 == 0) {
        auto x2 = sn_reshape_4d(ctx, sn_ext_cont(runner_ctx, x), x->ne[0], x->ne[1], IC, 1);
        auto w2 = sn_reshape_4d(ctx, w, w->ne[0], w->ne[1], IC, w->ne[3] / IC);
        x2      = sn_ext_conv_2d(runner_ctx, x2, w2, b, s0, s1, p0, p1, d0, d1, runner_ctx->conv2d_direct_enabled, false, false, scale);
        return sn_reshape_4d(ctx, x2, x2->ne[0], x2->ne[1], 1, w->ne[3] / IC);
    }
    if (scale != 1.f) {
        x = sn_ext_scale(runner_ctx, x, scale);
    }
    if (direct) {
        int64_t OC = w->ne[3] / IC;
        int64_t N  = x->ne[3] / IC;
        x          = sn_conv_3d_direct(ctx, w, x, s0, s1, s2, p0, p1, p2, d0, d1, d2, (int)IC, (int)N, (int)OC);
    } else if (force_prec_f32) {
        sn_tensor* im2col = sn_im2col_3d(ctx, w, x, IC, s0, s1, s2, p0, p1, p2, d0, d1, d2, w->type);

        int64_t OC = w->ne[3] / IC;
        int64_t N  = x->ne[3] / IC;
        x          = sn_mul_mat(ctx,
                                  sn_reshape_2d(ctx, im2col, im2col->ne[0], im2col->ne[3] * im2col->ne[2] * im2col->ne[1]),
                                  sn_reshape_2d(ctx, w, w->ne[0] * w->ne[1] * w->ne[2] * IC, OC));
        sn_prec_set_acc(x, SN_PREC_F32);

        int64_t OD = im2col->ne[3] / N;
        x          = sn_reshape_4d(ctx, x, im2col->ne[1] * im2col->ne[2], OD, N, OC);
        x          = sn_cont(ctx, sn_permute(ctx, x, 0, 1, 3, 2));
        x          = sn_reshape_4d(ctx, x, im2col->ne[1], im2col->ne[2], OD, OC * N);
    } else {
        auto convolution = sn_conv_3d(ctx, w, x, IC, s0, s1, s2, p0, p1, p2, d0, d1, d2);
        if (backend != nullptr) {
            // im2col can support large buffers that its reshape/GEMM consumers cannot.
            std::vector<sn_tensor*> nodes{convolution};
            bool supported = true;
            for (size_t i = 0; i < nodes.size() && supported; ++i) {
                auto node = nodes[i];
                if (node == x || node == w) {
                    continue;
                }
                supported = sn_backend_supports_op(backend, node);
                for (auto source : node->src) {
                    if (source != nullptr) {
                        nodes.push_back(source);
                    }
                }
            }
            if (!supported) {
                int64_t OC    = w->ne[3] / IC;
                int64_t N     = x->ne[3] / IC;
                auto fallback = sn_conv_3d_direct(ctx, w, x, s0, s1, s2, p0, p1, p2, d0, d1, d2, (int)IC, (int)N, (int)OC);
                if (sn_backend_supports_op(backend, fallback)) {
                    convolution = fallback;
                }
            }
        }
        x = convolution;
    }

    if (scale != 1.f) {
        x = sn_ext_scale(runner_ctx, x, 1.f / scale);
    }
    if (b != nullptr) {
        b = sn_reshape_4d(ctx, b, 1, 1, 1, b->ne[0]);  // [OC, 1, 1, 1]
        x = sn_add_inplace(ctx, x, b);
    }
    return x;
}

sn_tensor* sn_ext_full(SNRunnerContext* runner_ctx,
                           float value,
                           int64_t ne0,
                           int64_t ne1,
                           int64_t ne2,
                           int64_t ne3) {
    auto ctx = runner_ctx->sn_ctx;
    auto one = sn_get_tensor(ctx, "sn_runner_build_in_tensor:one");
    auto t   = sn_ext_scale(runner_ctx, one, value);      // [1,]
    t        = sn_repeat_4d(ctx, t, ne0, ne1, ne2, ne3);  // [ne0, ne1, ne2, ne3]
    return t;
}

sn_tensor* sn_ext_zeros(SNRunnerContext* runner_ctx, int64_t ne0, int64_t ne1, int64_t ne2, int64_t ne3) {
    return sn_ext_full(runner_ctx, 0.f, ne0, ne1, ne2, ne3);
}

sn_tensor* sn_ext_zeros_like(SNRunnerContext* runner_ctx, sn_tensor* x) {
    return sn_ext_zeros(runner_ctx, x->ne[0], x->ne[1], x->ne[2], x->ne[3]);
}

sn_tensor* sn_ext_ones(SNRunnerContext* runner_ctx, int64_t ne0, int64_t ne1, int64_t ne2, int64_t ne3) {
    return sn_ext_full(runner_ctx, 1.f, ne0, ne1, ne2, ne3);
}

sn_tensor* sn_ext_ones_like(SNRunnerContext* runner_ctx, sn_tensor* x) {
    return sn_ext_ones(runner_ctx, x->ne[0], x->ne[1], x->ne[2], x->ne[3]);
}

sn_tensor* sn_ext_cast_f32(SNRunnerContext* runner_ctx, sn_tensor* a) {
    auto ctx     = runner_ctx->sn_ctx;
    auto backend = runner_ctx->backend;
    if (sni_backend_is(backend, "Vulkan")) {
        auto zero_index = sn_get_tensor(ctx, "sn_runner_build_in_tensor:zero_int");
        auto out        = sn_reshape_1d(ctx, a, sn_nelements(a));
        out             = sn_get_rows(ctx, out, zero_index);
        out             = sn_reshape(ctx, out, a);
        // auto out = sn_cast(ctx, a, SN_TYPE_F32);
        return out;
    } else {
        auto out         = sn_reshape_2d(ctx, a, 1, sn_nelements(a));
        sn_tensor* one = sn_ext_ones(runner_ctx, 1, 1, 1, 1);  // [1,]
        if (sn_is_transposed(out)) {
            out = sn_mul_mat(ctx, one, out);
        } else {
            out = sn_mul_mat(ctx, out, one);
        }
        out = sn_reshape(ctx, out, a);
        return out;
    }
}

sn_tensor* sn_ext_attention_ext(SNRunnerContext* runner_ctx,
                                    sn_tensor* q,
                                    sn_tensor* k,
                                    sn_tensor* v,
                                    int64_t n_head,
                                    sn_tensor* mask,
                                    bool skip_reshape,
                                    bool flash_attn,
                                    float kv_scale,
                                    bool* used_flash_attn) {
    auto ctx     = runner_ctx->sn_ctx;
    auto backend = runner_ctx->backend;
    if (runner_ctx->attn_scale > 0.f) {
        kv_scale = runner_ctx->attn_scale;
    }
    const bool sage_attn = runner_ctx->sage_attn_enabled;
    SN_ASSERT(!sage_attn);
    if (used_flash_attn != nullptr) {
        *used_flash_attn = false;
    }
    int64_t L_q;
    int64_t L_k;
    int64_t C;
    int64_t N;
    int64_t d_head;
    int64_t n_kv_head;
    if (!skip_reshape) {
        L_q       = q->ne[1];
        L_k       = k->ne[1];
        C         = q->ne[0];
        N         = q->ne[2];
        d_head    = C / n_head;
        n_kv_head = k->ne[0] / d_head;

        q = sn_reshape_4d(ctx, q, d_head, n_head, L_q, N);              // [N, L_q, n_head, d_head]
        q = sn_ext_cont(runner_ctx, sn_permute(ctx, q, 0, 2, 1, 3));  // [N, n_head, L_q, d_head]
        q = sn_reshape_3d(ctx, q, d_head, L_q, n_head * N);             // [N * n_head, L_q, d_head]

        k = sn_reshape_4d(ctx, k, d_head, n_kv_head, L_k, N);           // [N, L_k, n_kv_head, d_head]
        k = sn_ext_cont(runner_ctx, sn_permute(ctx, k, 0, 2, 1, 3));  // [N, n_kv_head, L_k, d_head]
        k = sn_reshape_3d(ctx, k, d_head, L_k, n_kv_head * N);          // [N * n_kv_head, L_k, d_head]

        v = sn_reshape_4d(ctx, v, d_head, n_kv_head, L_k, N);  // [N, L_k, n_kv_head, d_head]
    } else {
        L_q       = q->ne[1];
        L_k       = k->ne[1];
        d_head    = v->ne[0];
        N         = v->ne[3];
        n_kv_head = k->ne[2] / N;
        C         = d_head * n_head;
    }

    float scale = (1.0f / sqrt((float)d_head));

    sn_tensor* kqv = nullptr;

    auto build_kqv = [&](sn_tensor* q_in, sn_tensor* k_in, sn_tensor* v_in, sn_tensor* mask_in) -> sn_tensor* {
        const bool pad_head = d_head > 0 && d_head < 64 && q_in->ne[0] == d_head && k_in->ne[0] == d_head &&
                              q_in->type == SN_TYPE_F32 && k_in->type == SN_TYPE_F32 &&
                              v_in->type == SN_TYPE_F32 && sni_backend_supports_cuda_mma(backend);
        if (pad_head) {
            // CUDA FA MMA starts at 64 channels; keep the original head's attention scale.
            q_in = sn_pad(ctx, q_in, static_cast<int>(64 - d_head), 0, 0, 0);
            k_in = sn_pad(ctx, k_in, static_cast<int>(64 - d_head), 0, 0, 0);
            v_in = sn_pad(ctx, v_in, static_cast<int>(64 - d_head), 0, 0, 0);
        }
        if (kv_scale != 1.0f) {
            k_in = sn_ext_scale(runner_ctx, k_in, kv_scale);
        }
        k_in = sn_cast(ctx, k_in, SN_TYPE_F16);

        if (kv_scale != 1.0f) {
            v_in = sn_ext_scale(runner_ctx, v_in, kv_scale);
        }
        v_in       = sn_permute(ctx, v_in, 0, 2, 1, 3);
        auto v_f16 = sn_cast(ctx, v_in, SN_TYPE_F16);
        if (!sn_backend_supports_op(backend, v_f16)) {
            v_f16 = sn_cast(ctx, sn_ext_cont(runner_ctx, v_in), SN_TYPE_F16);
        }
        v_in = v_f16;
        v_in = sn_reshape_3d(ctx, v_in, v_in->ne[0], L_k, n_kv_head * N);

        if (mask_in != nullptr) {
            // sn_flash_attn_ext expects the mask as a contiguous F16 tensor shaped
            // [n_kv, n_q, (heads), (batch)] (ne0 = key length, ne1 = query length) and,
            // unlike the manual-attention path, does not broadcast the query dimension.
            // Some callers (e.g. Chroma/T5) pass a per-key padding mask broadcast over
            // queries ([n_kv, 1, ...]); materialize the query dimension to L_q so the
            // kernel indexes it correctly. (A bare sn_transpose here produced a
            // [1, n_kv, ...] mask that the kernel silently misreads, yielding NaN/blank
            // output for masked flash attention.)
            if (mask_in->ne[1] != L_q) {
                mask_in = sn_repeat(ctx, mask_in,
                                      sn_new_tensor_4d(ctx, mask_in->type, mask_in->ne[0], L_q, mask_in->ne[2], mask_in->ne[3]));
            }
            mask_in = sn_cast(ctx, mask_in, SN_TYPE_F16);
        }

        auto out = sn_flash_attn_ext(ctx, q_in, k_in, v_in, mask_in, scale / kv_scale, 0, 0);
        if (!sn_backend_supports_op(backend, out)) {
            return nullptr;
        }
        sn_prec_set_acc(out, SN_PREC_F32);
        if (kv_scale != 1.0f) {
            out = sn_ext_scale(runner_ctx, out, 1.0f / kv_scale);
        }
        if (pad_head) {
            out = sn_ext_slice(runner_ctx, out, 0, 0, d_head);
        }
        return out;
    };

    if (kqv == nullptr && flash_attn) {
        // LOG_VERBOSE("attention_ext L_q:%d L_k:%d n_head:%d C:%d d_head:%d N:%d", L_q, L_k, n_head, C, d_head, N);
        bool can_use_flash_attn = true;
        if (mask != nullptr) {
            // TODO: figure out if we can bend t5 to work too
            can_use_flash_attn = can_use_flash_attn && mask->ne[3] == 1;
        }

        if (can_use_flash_attn) {
            kqv = build_kqv(q, k, v, mask);
            if (kqv != nullptr) {
                if (used_flash_attn != nullptr) {
                    *used_flash_attn = true;
                }
                kqv = sn_view_4d(ctx,
                                   kqv,
                                   d_head,
                                   n_head,
                                   L_q,
                                   N,
                                   kqv->nb[1],
                                   kqv->nb[2],
                                   kqv->nb[1] * n_head,
                                   0);
            }
        }
    }

    if (kqv == nullptr) {
        // if (flash_attn) {
        //     LOG_VERBOSE("fallback to default attention, L_q:%d L_k:%d n_head:%d C:%d d_head:%d N:%d", L_q, L_k, n_head, C, d_head, N);
        // }
        v = sn_ext_cont(runner_ctx, sn_permute(ctx, v, 1, 2, 0, 3));  // [N, n_kv_head, d_head, L_k]
        v = sn_reshape_3d(ctx, v, L_k, d_head, n_kv_head * N);          // [N * n_kv_head, d_head, L_k]

        auto kq = sn_mul_mat(ctx, k, q);  // [N * n_head, L_q, L_k]
        sn_prec_set_acc(kq, SN_PREC_F32);
        kq = sn_scale_inplace(ctx, kq, scale);
        if (mask) {
            kq = sn_add_inplace(ctx, kq, mask);
        }
        kq = sn_soft_max_inplace(ctx, kq);

        kqv = sn_mul_mat(ctx, v, kq);  // [N * n_head, L_q, d_head]

        kqv = sn_reshape_4d(ctx, kqv, d_head, L_q, n_head, N);  // [N, n_head, L_q, d_head]
        kqv = sn_permute(ctx, kqv, 0, 2, 1, 3);                 // [N, L_q, n_head, d_head]
    }

    kqv = sn_ext_cont(runner_ctx, kqv);
    kqv = sn_reshape_3d(ctx, kqv, d_head * n_head, L_q, N);  // [N, L_q, C]

    return kqv;
}

sn_tensor* sn_ext_layer_norm(SNRunnerContext* runner_ctx,
                                 sn_tensor* x,
                                 sn_tensor* w,
                                 sn_tensor* b,
                                 float eps) {
    auto ctx = runner_ctx->sn_ctx;
    x        = sn_norm(ctx, x, eps);
    if (w != nullptr) {
        x = sn_mul_inplace(ctx, x, w);
        if (b != nullptr) {
            x = sn_add_inplace(ctx, x, b);
        }
    }
    return x;
}

sn_tensor* sn_ext_group_norm(SNRunnerContext* runner_ctx,
                                 sn_tensor* x,
                                 sn_tensor* w,
                                 sn_tensor* b,
                                 int num_groups,
                                 float eps) {
    auto ctx = runner_ctx->sn_ctx;
    if (sn_n_dims(x) >= 3 && w != nullptr && b != nullptr) {
        w = sn_reshape_4d(ctx, w, 1, 1, w->ne[0], 1);
        b = sn_reshape_4d(ctx, b, 1, 1, b->ne[0], 1);
    }

    x = sn_group_norm(ctx, x, num_groups, eps);
    if (w != nullptr && b != nullptr) {
        x = sn_mul_inplace(ctx, x, w);
        x = sn_add_inplace(ctx, x, b);
    }
    return x;
}

sn_tensor* sn_ext_timestep_embedding(SNRunnerContext* runner_ctx,
                                         sn_tensor* timesteps,
                                         int dim,
                                         int max_period,
                                         float time_factor) {
    auto ctx  = runner_ctx->sn_ctx;
    timesteps = sn_ext_scale(runner_ctx, timesteps, time_factor);
    return sn_timestep_embedding(ctx, timesteps, dim, max_period);
}

sn_tensor* sn_ext_vec_concat(SNRunnerContext* runner_ctx, std::vector<sn_tensor*>& tensors, int dim) {
    auto ctx = runner_ctx->sn_ctx;
    while (tensors.size() > 1) {
        std::vector<sn_tensor*> next_level;
        for (size_t i = 0; i < tensors.size(); i += 2) {
            if (i + 1 < tensors.size()) {
                next_level.push_back(sn_concat(ctx, tensors[i], tensors[i + 1], dim));
            } else {
                next_level.push_back(tensors[i]);
            }
        }
        tensors = std::move(next_level);
    }
    return tensors[0];
}

sn_tensor* sn_ext_rope_apply(SNRunnerContext* runner_ctx,
                                 sn_tensor* x,
                                 sn_tensor* pe,
                                 bool rope_interleaved) {
    auto ctx              = runner_ctx->sn_ctx;
    const int64_t rot_dim = pe->ne[2] * 2;
    SN_ASSERT(rot_dim > 0 && rot_dim <= x->ne[0]);
    if (rot_dim < x->ne[0]) {
        auto rotated = sn_ext_rope_apply(runner_ctx, sn_ext_slice(runner_ctx, x, 0, 0, rot_dim), pe, rope_interleaved);
        auto tail    = sn_ext_slice(runner_ctx, x, 0, rot_dim, x->ne[0]);
        tail         = sn_cont(ctx, sn_permute(ctx, tail, 0, 2, 1, 3));
        tail         = sn_reshape_3d(ctx, tail, tail->ne[0], tail->ne[1], tail->ne[2] * tail->ne[3]);
        return sn_concat(ctx, rotated, tail, 0);
    }
    // x: [N, L, n_head, d_head]
    // pe: [L, d_head/2, 2, 2], [[cos, -sin], [sin, cos]]
    int64_t d_head = x->ne[0];
    int64_t n_head = x->ne[1];
    int64_t L      = x->ne[2];
    int64_t N      = x->ne[3];
    x              = sn_cont(ctx, sn_permute(ctx, x, 0, 2, 1, 3));  // [N, n_head, L, d_head]
    if (rope_interleaved) {
        x = sn_reshape_4d(ctx, x, 2, d_head / 2, L, n_head * N);  // [N * n_head, L, d_head/2, 2]
        x = sn_cont(ctx, sn_permute(ctx, x, 3, 0, 1, 2));       // [2, N * n_head, L, d_head/2]
    } else {
        auto x_0 = sn_view_3d(ctx, x, d_head / 2, L, n_head * N, x->nb[1], x->nb[2], 0);
        auto x_1 = sn_view_3d(ctx, x, d_head / 2, L, n_head * N, x->nb[1], x->nb[2], (d_head / 2) * x->nb[0]);

        auto pe_2 = sn_cont(ctx, sn_permute(ctx, pe, 2, 3, 0, 1));
        auto cos  = sn_view_2d(ctx, pe_2, d_head / 2, L, pe_2->nb[1], 0);
        auto sin  = sn_view_2d(ctx, pe_2, d_head / 2, L, pe_2->nb[1], pe_2->nb[3]);

        auto part_0 = sn_sub(ctx, sn_mul(ctx, x_0, cos), sn_mul(ctx, x_1, sin));
        auto part_1 = sn_add(ctx, sn_mul(ctx, x_0, sin), sn_mul(ctx, x_1, cos));
        return sn_concat(ctx, part_0, part_1, 0);
    }

    int64_t offset = x->nb[2] * x->ne[2];
    auto x_0       = sn_view_3d(ctx, x, x->ne[0], x->ne[1], x->ne[2], x->nb[1], x->nb[2], offset * 0);  // [N * n_head, L, d_head/2]
    auto x_1       = sn_view_3d(ctx, x, x->ne[0], x->ne[1], x->ne[2], x->nb[1], x->nb[2], offset * 1);  // [N * n_head, L, d_head/2]
    x_0            = sn_reshape_4d(ctx, x_0, 1, x_0->ne[0], x_0->ne[1], x_0->ne[2]);                    // [N * n_head, L, d_head/2, 1]
    x_1            = sn_reshape_4d(ctx, x_1, 1, x_1->ne[0], x_1->ne[1], x_1->ne[2]);                    // [N * n_head, L, d_head/2, 1]
    auto temp_x    = sn_new_tensor_4d(ctx, x_0->type, 2, x_0->ne[1], x_0->ne[2], x_0->ne[3]);
    x_0            = sn_repeat(ctx, x_0, temp_x);  // [N * n_head, L, d_head/2, 2]
    x_1            = sn_repeat(ctx, x_1, temp_x);  // [N * n_head, L, d_head/2, 2]

    pe        = sn_cont(ctx, sn_permute(ctx, pe, 3, 0, 1, 2));  // [2, L, d_head/2, 2]
    offset    = pe->nb[2] * pe->ne[2];
    auto pe_0 = sn_view_3d(ctx, pe, pe->ne[0], pe->ne[1], pe->ne[2], pe->nb[1], pe->nb[2], offset * 0);  // [L, d_head/2, 2]
    auto pe_1 = sn_view_3d(ctx, pe, pe->ne[0], pe->ne[1], pe->ne[2], pe->nb[1], pe->nb[2], offset * 1);  // [L, d_head/2, 2]

    auto x_out = sn_add_inplace(ctx, sn_mul(ctx, x_0, pe_0), sn_mul(ctx, x_1, pe_1));  // [N * n_head, L, d_head/2, 2]
    x_out      = sn_reshape_3d(ctx, x_out, d_head, L, n_head * N);                         // [N*n_head, L, d_head]
    return x_out;
}

sn_tensor* sn_ext_repeat_4d(SNRunnerContext* runner_ctx,
                                sn_tensor* x,
                                int64_t ne0,
                                int64_t ne1,
                                int64_t ne2,
                                int64_t ne3) {
    auto ctx = runner_ctx->sn_ctx;
    if ((x->type == SN_TYPE_F16 || x->type == SN_TYPE_BF16) && sni_backend_is(runner_ctx->backend, "Vulkan")) {
        auto repeated = sn_repeat_4d(ctx, sn_cast(ctx, x, SN_TYPE_F32), ne0, ne1, ne2, ne3);
        return sn_cast(ctx, repeated, x->type);
    }
    return sn_repeat_4d(ctx, x, ne0, ne1, ne2, ne3);
}

sn_tensor* sn_ext_repeat(SNRunnerContext* runner_ctx, sn_tensor* x, sn_tensor* shape) {
    return sn_ext_repeat_4d(runner_ctx, x, shape->ne[0], shape->ne[1], shape->ne[2], shape->ne[3]);
}

bool sn_ext_force_prec_f32(SNRunnerContext* runner_ctx,
                             bool requested,
                             uint32_t flags) {
    return requested ||
           ((flags & SN_PRECISION_F32_VULKAN) != 0 && sni_backend_is(runner_ctx->backend, "Vulkan")) ||
           ((flags & SN_PRECISION_F32_ROCM) != 0 && sni_backend_is(runner_ctx->backend, "ROCm"));
}

static void sn_ext_get_rows_i8(sn_tensor* dst, int ith, int nth, void* userdata) {
    const int group_size      = static_cast<int>(reinterpret_cast<intptr_t>(userdata));
    const auto* weight        = dst->src[0];
    const auto* input_ids     = static_cast<const int32_t*>(dst->src[1]->data);
    const auto* scales        = static_cast<const float*>(dst->src[2]->data);
    const bool scalar_scale   = sn_nelements(dst->src[2]) == 1;
    const float normalization = group_size > 0 ? 1.f / std::sqrt(static_cast<float>(group_size)) : 1.f;
    for (int64_t row = ith; row < dst->ne[1]; row += nth) {
        const int32_t token = input_ids[row];
        SN_ASSERT(token >= 0 && token < weight->ne[1]);
        const auto* src   = reinterpret_cast<const int8_t*>(static_cast<const char*>(weight->data) + token * weight->nb[1]);
        auto* out         = reinterpret_cast<float*>(static_cast<char*>(dst->data) + row * dst->nb[1]);
        const float scale = scales[scalar_scale ? 0 : token] * normalization;
        for (int64_t i = 0; i < weight->ne[0]; ++i) {
            out[i] = static_cast<float>(src[i]) * scale;
        }
        // The regular Hadamard rotation is symmetric and its own inverse.
        for (int stride = 1; stride < group_size; stride *= 4) {
            for (int64_t base = 0; base < weight->ne[0]; base += 4 * stride) {
                for (int j = 0; j < stride; ++j) {
                    float* values      = out + base + j;
                    const float a      = values[0];
                    const float b      = values[stride];
                    const float c      = values[2 * stride];
                    const float d      = values[3 * stride];
                    values[0]          = a + b + c - d;
                    values[stride]     = a + b - c + d;
                    values[2 * stride] = a - b + c + d;
                    values[3 * stride] = -a + b + c + d;
                }
            }
        }
    }
}

sn_tensor* sn_ext_embedding(SNRunnerContext* runner_ctx,
                                sn_tensor* weight,
                                sn_tensor* input_ids,
                                sn_tensor* weight_scale,
                                int group_size) {
    // input_ids: [N, n_token]

    // There are issues with sn batch inference, so we are expanding it here first.
    // TODO: fix sn batch inference
    int64_t n = input_ids->ne[1];
    input_ids = sn_reshape_1d(runner_ctx->sn_ctx, input_ids, input_ids->ne[0] * input_ids->ne[1]);

    sn_tensor* embedding;
    if (weight->type == SN_TYPE_I8) {
        SN_ASSERT(input_ids->type == SN_TYPE_I32);
        sn_tensor* args[] = {weight, input_ids, weight_scale};
        embedding           = sn_custom_4d(runner_ctx->sn_ctx, SN_TYPE_F32, weight->ne[0], input_ids->ne[0], 1, 1,
                                             args, 3, sn_ext_get_rows_i8, SN_N_TASKS_MAX, reinterpret_cast<void*>(static_cast<intptr_t>(group_size)));
    } else {
        input_ids = sn_reshape_3d(runner_ctx->sn_ctx, input_ids, input_ids->ne[0], 1, input_ids->ne[1]);
        embedding = sn_get_rows(runner_ctx->sn_ctx, weight, input_ids);
    }
    embedding = sn_reshape_3d(runner_ctx->sn_ctx, embedding, embedding->ne[0], embedding->ne[1] / n, n);

    // [N, n_token, weight->ne[0]]
    return embedding;
}

sn_tensor* sn_ext_prepare_linear_weight(SNRunnerContext* runner_ctx,
                                            sn_tensor* w,
                                            sn_tensor* x,
                                            bool force_prec_f32) {
    if (w->type == SN_TYPE_F8_E4M3) {
        bool supports_fp8_matmul = false;
        if (runner_ctx->backend != nullptr) {
            sn_tensor* fp8_matmul = sn_mul_mat(runner_ctx->sn_ctx, w, x);
            if (force_prec_f32) {
                sn_prec_set_acc(fp8_matmul, SN_PREC_F32);
            }
            supports_fp8_matmul = sn_backend_supports_op(runner_ctx->backend, fp8_matmul) && !sni_backend_is_cpu(runner_ctx->backend);
        }
        if (!supports_fp8_matmul) {
            w = sn_cast(runner_ctx->sn_ctx, w, SN_TYPE_BF16);
        }
    }
    return w;
}

sn_tensor* sn_ext_conv_2d_grouped(SNRunnerContext* runner_ctx,
                                      sn_tensor* x,
                                      sn_tensor* w,
                                      sn_tensor* b,
                                      int groups,
                                      int s0,
                                      int s1,
                                      int p0,
                                      int p1,
                                      int d0,
                                      int d1,
                                      bool direct,
                                      bool circular_x,
                                      bool circular_y,
                                      float scale) {
    auto ctx = runner_ctx->sn_ctx;
    SN_ASSERT(groups > 0 && x->ne[2] % groups == 0 && w->ne[3] % groups == 0);
    if (groups == 1) {
        return sn_ext_conv_2d(runner_ctx, x, w, b,
                                s0, s1, p0, p1, d0, d1,
                                direct, circular_x, circular_y, scale);
    }
    if (groups == x->ne[2] && groups == w->ne[3]) {
        auto out = direct ? sn_conv_2d_dw_direct(ctx, w, x, s0, s1, p0, p1, d0, d1)
                          : sn_conv_2d_dw(ctx, w, x, s0, s1, p0, p1, d0, d1);
        if (b) {
            out = sn_add_inplace(ctx, out, sn_reshape_4d(ctx, b, 1, 1, b->ne[0], 1));
        }
        return out;
    }
    const int64_t ic_g = x->ne[2] / groups, oc_g = w->ne[3] / groups;
    std::vector<sn_tensor*> outputs;
    for (int i = 0; i < groups; ++i) {
        auto xi = sn_view_4d(ctx, x, x->ne[0], x->ne[1], ic_g, x->ne[3], x->nb[1], x->nb[2], x->nb[3], i * ic_g * x->nb[2]);
        auto wi = sn_view_4d(ctx, w, w->ne[0], w->ne[1], w->ne[2], oc_g, w->nb[1], w->nb[2], w->nb[3], i * oc_g * w->nb[3]);
        auto bi = b ? sn_view_1d(ctx, b, oc_g, i * oc_g * b->nb[0]) : nullptr;
        outputs.push_back(sn_ext_conv_2d(runner_ctx, xi, wi, bi,
                                           s0, s1, p0, p1, d0, d1,
                                           direct, circular_x, circular_y, scale));
    }
    return sn_ext_vec_concat(runner_ctx, outputs, 2);
}
