/* qwen3_tts_mask.h — ggml 1.0 因果掩码辅助
 *
 * ggml 1.0 移除了 ggml_diag_mask_inf；这里用 arange/step 组合重建等价语义：
 * 对形状 [n_kv, n_tokens, n_head, 1] 的注意力分数，i0 > i1 + n_past 的位置加 -inf。
 */
#ifndef QWEN3_TTS_MASK_H
#define QWEN3_TTS_MASK_H

#include "ggml.h"

static inline struct ggml_tensor * qwen_diag_mask_inf(
        struct ggml_context * ctx,
        struct ggml_tensor  * a,
        int                   n_past) {
    const int64_t n_kv  = a->ne[0];
    const int64_t n_tok = a->ne[1];

    // 只有一个查询 token 时可见区间覆盖全部 KV，掩码为空操作，直接返回以省掉图节点。
    if (n_tok == 1) {
        return a;
    }

    struct ggml_tensor * rows = ggml_reshape_4d(ctx,
        ggml_arange(ctx, 0.0f, (float) n_kv, 1.0f), n_kv, 1, 1, 1);
    struct ggml_tensor * cols = ggml_reshape_4d(ctx,
        ggml_arange(ctx, (float) n_past + 0.5f, (float) (n_past + n_tok) + 0.5f, 1.0f),
        1, n_tok, 1, 1);

    // d = (i1 + n_past + 0.5) - i0，> 0 表示该位置可见
    struct ggml_tensor * cols_exp = ggml_repeat_4d(ctx, cols, n_kv, n_tok, 1, 1);
    struct ggml_tensor * d = ggml_sub(ctx, cols_exp, rows);
    struct ggml_tensor * keep = ggml_step(ctx, d);

    // keep=1 -> 0，keep=0 -> -1e30
    struct ggml_tensor * mask = ggml_scale_bias(ctx, keep, 1.0e30f, -1.0e30f);
    return ggml_add(ctx, a, mask);
}

#endif /* QWEN3_TTS_MASK_H */
