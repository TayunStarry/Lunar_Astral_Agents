#include "model/adapter/lora_ops.h"

#include <cmath>

#include "core/kernel_extend.h"
#include "core/kernel_backend.h"
#include "core/graph_runner.h"

sn_tensor* sn_ext_mul_n_mode(SNRunnerContext* runner_ctx, sn_tensor* a, sn_tensor* b, int mode) {
    auto ctx = runner_ctx->sn_ctx;
    // reshape A
    // swap 0th and nth axis
    a           = sn_cont(ctx, sn_permute(ctx, a, mode, mode != 1 ? 1 : 0, mode != 2 ? 2 : 0, mode != 3 ? 3 : 0));
    int64_t ne1 = a->ne[1];
    int64_t ne2 = a->ne[2];
    int64_t ne3 = a->ne[3];
    // make 2D
    a = sn_cont(ctx, sn_reshape_2d(ctx, a, a->ne[0], (ne3 * ne2 * ne1)));

    sn_tensor* result = sn_cont(ctx, sn_transpose(ctx, sn_mul_mat(ctx, a, b)));

    // reshape output (same shape as a after permutation except first dim)
    result = sn_reshape_4d(ctx, result, result->ne[0], ne1, ne2, ne3);
    // swap back 0th and nth axis
    result = sn_permute(ctx, result, mode, mode != 1 ? 1 : 0, mode != 2 ? 2 : 0, mode != 3 ? 3 : 0);
    return result;
}

sn_tensor* sn_ext_kronecker(SNRunnerContext* runner_ctx, sn_tensor* a, sn_tensor* b) {
    auto ctx = runner_ctx->sn_ctx;
    return sn_mul(ctx,
                    sn_interpolate(ctx,
                                     a,
                                     a->ne[0] * b->ne[0],
                                     a->ne[1] * b->ne[1],
                                     a->ne[2] * b->ne[2],
                                     a->ne[3] * b->ne[3],
                                     SN_SCALE_MODE_NEAREST),
                    b);
}

sn_tensor* sn_ext_merge_lora(SNRunnerContext* runner_ctx,
                                 sn_tensor* lora_down,
                                 sn_tensor* lora_up,
                                 sn_tensor* lora_mid) {
    auto ctx = runner_ctx->sn_ctx;
    sn_tensor* updown;
    // flat lora tensors to multiply it
    // sn_n_dims drops the output dimension when a linear layer has one output.
    int lora_up_n_dims    = sn_n_dims(lora_up);
    int64_t lora_up_rows  = lora_up_n_dims == 1 ? 1 : lora_up->ne[lora_up_n_dims - 1];
    lora_up               = sn_reshape_2d(ctx, lora_up, sn_nelements(lora_up) / lora_up_rows, lora_up_rows);
    auto lora_down_n_dims = sn_n_dims(lora_down);
    // assume n_dims should always be a multiple of 2 (otherwise rank 1 doesn't work)
    lora_down_n_dims       = (lora_down_n_dims + lora_down_n_dims % 2);
    int64_t lora_down_rows = lora_down->ne[lora_down_n_dims - 1];
    lora_down              = sn_reshape_2d(ctx, lora_down, sn_nelements(lora_down) / lora_down_rows, lora_down_rows);

    // sn_mul_mat requires tensor b transposed
    lora_down = sn_cont(ctx, sn_transpose(ctx, lora_down));
    if (lora_mid == nullptr) {
        updown = sn_mul_mat(ctx, lora_up, lora_down);
        updown = sn_cont(ctx, sn_transpose(ctx, updown));
    } else {
        // undoing tucker decomposition for conv layers.
        // lora_mid  has shape (3,    3,   Rank, Rank)
        // lora_down has shape (Rank, In,  1,    1)
        // lora_up   has shape (Rank, Out, 1,    1)
        // conv layer shape is (3,    3,   Out,  In)
        updown = sn_ext_mul_n_mode(runner_ctx, sn_ext_mul_n_mode(runner_ctx, lora_mid, lora_down, 3), lora_up, 2);
        updown = sn_cont(ctx, updown);
    }
    return updown;
}

sn_tensor* sn_ext_lokr_forward(SNRunnerContext* runner_ctx,
                                   sn_tensor* h,    // Input: [q, batch] or [W, H, q, batch]
                                   sn_tensor* w1,   // Outer C (Full rank)
                                   sn_tensor* w1a,  // Outer A (Low rank part 1)
                                   sn_tensor* w1b,  // Outer B (Low rank part 2)
                                   sn_tensor* w2,   // Inner BA (Full rank)
                                   sn_tensor* w2a,  // Inner A (Low rank part 1)
                                   sn_tensor* w2b,  // Inner B (Low rank part 2)
                                   bool is_conv,
                                   WeightAdapter::ForwardParams::conv2d_params_t conv_params,
                                   float scale) {
    auto ctx     = runner_ctx->sn_ctx;
    auto backend = runner_ctx->backend;
    SN_ASSERT((w1 != nullptr || (w1a != nullptr && w1b != nullptr)));
    SN_ASSERT((w2 != nullptr || (w2a != nullptr && w2b != nullptr)));

    int uq = (w1 != nullptr) ? (int)w1->ne[0] : (int)w1a->ne[0];
    int up = (w1 != nullptr) ? (int)w1->ne[1] : (int)w1b->ne[1];

    int q_actual = is_conv ? (int)h->ne[2] : (int)h->ne[0];
    int vq       = q_actual / uq;

    int vp = (w2 != nullptr) ? (is_conv ? (int)w2->ne[3] : (int)w2->ne[1])
                             : (int)w2a->ne[1];
    SN_ASSERT(q_actual == (uq * vq) && "Input dimension mismatch for LoKR split");

    sn_tensor* hb;

    if (!is_conv) {
        int batch          = (int)h->ne[1];
        int merge_batch_uq = batch;
        int merge_batch_vp = batch;

        if (sni_backend_is(backend, "Vulkan")) {
            if (batch > 1) {
                int max_batch    = 65535;
                int max_batch_uq = max_batch / uq;
                merge_batch_uq   = 1;
                for (int i = max_batch_uq; i > 0; i--) {
                    if (batch % i == 0) {
                        merge_batch_uq = i;
                        break;
                    }
                }

                int max_batch_vp = max_batch / vp;
                merge_batch_vp   = 1;
                for (int i = max_batch_vp; i > 0; i--) {
                    if (batch % i == 0) {
                        merge_batch_vp = i;
                        break;
                    }
                }
            }
        }

        sn_tensor* h_split = sn_reshape_3d(ctx, h, vq, uq * merge_batch_uq, batch / merge_batch_uq);
        if (w2 != nullptr) {
            hb = sn_mul_mat(ctx, w2, h_split);
        } else {
            hb = sn_mul_mat(ctx, w2b, sn_mul_mat(ctx, w2a, h_split));
        }

        if (batch > 1) {
            hb = sn_reshape_3d(ctx, hb, vp, uq, batch);
        }
        sn_tensor* hb_t = sn_cont(ctx, sn_transpose(ctx, hb));
        hb_t              = sn_reshape_3d(ctx, hb_t, uq, vp * merge_batch_vp, batch / merge_batch_vp);

        sn_tensor* hc_t;
        if (w1 != nullptr) {
            hc_t = sn_mul_mat(ctx, w1, hb_t);
        } else {
            hc_t = sn_mul_mat(ctx, w1b, sn_mul_mat(ctx, w1a, hb_t));
        }

        if (batch > 1) {
            hc_t = sn_reshape_3d(ctx, hc_t, up, vp, batch);
        }

        sn_tensor* hc  = sn_transpose(ctx, hc_t);
        sn_tensor* out = sn_reshape_2d(ctx, sn_cont(ctx, hc), up * vp, batch);
        return sn_ext_scale(runner_ctx, out, scale);
    } else {
        int batch = (int)h->ne[3];
        // 1. Reshape input: [W, H, vq*uq, batch] -> [W, H, vq, uq * batch]
        sn_tensor* h_split = sn_reshape_4d(ctx, h, h->ne[0], h->ne[1], vq, uq * batch);

        if (w2 != nullptr) {
            hb = sn_ext_conv_2d(runner_ctx, h_split, w2, nullptr,
                                  conv_params.s0,
                                  conv_params.s1,
                                  conv_params.p0,
                                  conv_params.p1,
                                  conv_params.d0,
                                  conv_params.d1,
                                  conv_params.direct,
                                  conv_params.circular_x,
                                  conv_params.circular_y,
                                  conv_params.scale);
        } else {
            // swap a and b order for conv lora
            sn_tensor* a = w2b;
            sn_tensor* b = w2a;

            // unpack conv2d weights if needed
            if (sn_n_dims(a) < 4) {
                int k = (int)sqrt(a->ne[0] / h_split->ne[2]);
                SN_ASSERT(k * k * h_split->ne[2] == a->ne[0]);
                a = sn_reshape_4d(ctx, a, k, k, a->ne[0] / (k * k), a->ne[1]);
            } else if (a->ne[2] != h_split->ne[2]) {
                int k = (int)sqrt(a->ne[2] / h_split->ne[2]);
                SN_ASSERT(k * k * h_split->ne[2] == a->ne[2]);
                a = sn_reshape_4d(ctx, a, a->ne[0] * k, a->ne[1] * k, a->ne[2] / (k * k), a->ne[3]);
            }
            sn_tensor* ha = sn_ext_conv_2d(runner_ctx, h_split, a, nullptr,
                                               conv_params.s0,
                                               conv_params.s1,
                                               conv_params.p0,
                                               conv_params.p1,
                                               conv_params.d0,
                                               conv_params.d1,
                                               conv_params.direct,
                                               conv_params.circular_x,
                                               conv_params.circular_y,
                                               conv_params.scale);

            // not supporting lora_mid here
            hb = sn_ext_conv_2d(runner_ctx, ha,
                                  b,
                                  nullptr,
                                  1,
                                  1,
                                  0,
                                  0,
                                  1,
                                  1,
                                  conv_params.direct,
                                  conv_params.circular_x,
                                  conv_params.circular_y,
                                  conv_params.scale);
        }

        // Current hb shape: [W_out, H_out, vp, uq * batch]
        int w_out = (int)hb->ne[0];
        int h_out = (int)hb->ne[1];

        // sn_tensor* hb_cat = sn_reshape_4d(ctx, hb, w_out , h_out , vp * uq, batch);
        // [W_out, H_out, vp * uq,  batch]
        // Now left to compute (W1 kr Id) * hb_cat == (W1 kr W2) cv h

        // merge the uq groups of size vp*w_out*h_out
        sn_tensor* hb_merged = sn_reshape_2d(ctx, hb, w_out * h_out * vp, uq * batch);
        sn_tensor* hc_t;
        sn_tensor* hb_merged_t = sn_cont(ctx, sn_transpose(ctx, hb_merged));
        if (w1 != nullptr) {
            // Would be great to be able to transpose w1 instead to avoid transposing both hb and hc
            hc_t = sn_mul_mat(ctx, w1, hb_merged_t);
        } else {
            hc_t = sn_mul_mat(ctx, w1b, sn_mul_mat(ctx, w1a, hb_merged_t));
        }
        sn_tensor* hc = sn_transpose(ctx, hc_t);
        // ungroup
        sn_tensor* out = sn_reshape_4d(ctx, sn_cont(ctx, hc), w_out, h_out, up * vp, batch);
        return sn_ext_scale(runner_ctx, out, scale);
    }
}
