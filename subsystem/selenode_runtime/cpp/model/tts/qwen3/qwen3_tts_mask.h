/* qwen3_tts_mask.h — sn 1.0 因果掩码辅助
 *
 * sn 1.0 移除了 sn_diag_mask_inf；这里用 arange/step 组合重建等价语义：
 * 对形状 [n_kv, n_tokens, n_head, 1] 的注意力分数，i0 > i1 + n_past 的位置加 -inf。
 */
#ifndef QWEN3_TTS_MASK_H
#define QWEN3_TTS_MASK_H

#include "selenode_kernel.h"

static inline struct sn_tensor * qwen_diag_mask_inf(
        struct sn_context * ctx,
        struct sn_tensor  * a,
        int                   n_past) {
    const int64_t n_kv  = a->ne[0];
    const int64_t n_tok = a->ne[1];

    // 只有一个查询 token 时可见区间覆盖全部 KV，掩码为空操作，直接返回以省掉图节点。
    if (n_tok == 1) {
        return a;
    }

    struct sn_tensor * rows = sn_reshape_4d(ctx,
        sn_arange(ctx, 0.0f, (float) n_kv, 1.0f), n_kv, 1, 1, 1);
    struct sn_tensor * cols = sn_reshape_4d(ctx,
        sn_arange(ctx, (float) n_past + 0.5f, (float) (n_past + n_tok) + 0.5f, 1.0f),
        1, n_tok, 1, 1);

    // d = (i1 + n_past + 0.5) - i0，> 0 表示该位置可见
    struct sn_tensor * cols_exp = sn_repeat_4d(ctx, cols, n_kv, n_tok, 1, 1);
    struct sn_tensor * d = sn_sub(ctx, cols_exp, rows);
    struct sn_tensor * keep = sn_step(ctx, d);

    // keep=1 -> 0，keep=0 -> -1e30
    struct sn_tensor * mask = sn_scale_bias(ctx, keep, 1.0e30f, -1.0e30f);
    return sn_add(ctx, a, mask);
}

#endif /* QWEN3_TTS_MASK_H */
