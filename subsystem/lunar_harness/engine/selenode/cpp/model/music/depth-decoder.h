// depth-decoder.h: RVQ depth decoder (0.6B), intra frame transformer (SN)
//
// For each 25 Hz frame it runs a short causal sequence over codebook
// positions and autoregressively predicts the 7 acoustic codebooks. The
// caller (pipeline) assembles the raw step sequence: the global LM last
// hidden state, then the LM embedding of the semantic code, then the audio
// embedding of each sampled acoustic code. Every step goes through
// `projection`, gets the learned positional embedding, runs 4 causal
// attention layers (16 heads x 256, no RoPE, RMSNorm eps 1e-6, SwiGLU
// 6144), and the final RMSNorm. The last hidden state feeds
// audio_heads[S - 2]: a sequence of length S predicts codebook S - 1.
//
// The normalized per-step hidden states are what the condition encoder
// fuses (one global LM state + 7 depth states per frame).
//
// Two execution paths share the same model body:
// - forward(): one cached graph per sequence length (S in 2..8), single
//   stream, host-side sampling between steps. This is the parity path.
// - forward_frame(): one cached graph for the whole frame under CFG. The
//   7 autoregressive steps run batch-2 (cond, uncond) with the CFG
//   sampling chain in graph (argsort top-k of the conditional logits,
//   guided softmax, cumsum CDF crossing against a host-drawn uniform),
//   and each sampled code feeds the next step through the device audio
//   embedding table.
//
// The audio embedding table is kept both as a device tensor for the fused
// in-graph code embedding steps and as a host F32 copy for the single
// path and the global LM frame feedback sum.
//
// Tensors (rvq_depth_decoder/): projection.weight [4096, 4096],
// pos_embedding.weight [16, 4096], audio_embeddings.weight [7168, 4096],
// layers.N.{input_layernorm.weight, attn.to_{q,k,v,out}.weight,
// post_attention_layernorm.weight, gate_proj, up_proj, down_proj},
// norm.weight, audio_heads.{0..6}.weight [1024, 4096].
#pragma once

#include "backend.h"
#include "selenode_backend.h"
#include "selenode_kernel.h"
#include "gguf-weights.h"

#include <cmath>
#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <vector>

struct DepthLayer {
    struct sn_tensor * attn_norm;
    struct sn_tensor * wq, *wk, *wv, *wo;
    struct sn_tensor * ffn_norm;
    struct sn_tensor * w_gate, *w_up, *w_down;
};

struct DepthDecoder {
    static const int DIM       = 4096;
    static const int N_LAYERS  = 4;
    static const int N_HEADS   = 16;
    static const int HEAD_DIM  = 256;
    static const int FF_INNER  = 6144;
    static const int VOCAB     = 1024;
    static const int CODEBOOKS = 8;
    static const int MAX_POS   = 16;
    static const int MAX_SEQ   = CODEBOOKS;  // last predicting sequence: 8 steps

    struct sn_tensor * projection;
    struct sn_tensor * pos_embedding;
    DepthLayer           layers[N_LAYERS];
    struct sn_tensor * out_norm;
    struct sn_tensor * audio_heads[CODEBOOKS - 1];
    struct sn_tensor * audio_embeddings;  // device [7168, 4096] for the fused code embedding steps

    std::vector<float> audio_emb;           // host F32 [7168, 4096] for the single path and LM feedback

    sn_backend_t backend     = nullptr;
    sn_backend_t cpu_backend = nullptr;
    BackendPair    bp          = {};
    WeightCtx      wctx        = {};

    // One cached graph per sequence length S in 2..MAX_SEQ.
    // Each slot owns its scheduler: a shared one would drop the previous
    // slot's compute buffer allocation on every sn_backend_sched_alloc_graph.
    struct GraphSlot {
        struct sn_context * ctx     = nullptr;
        uint8_t *             buf     = nullptr;
        sn_backend_sched_t  sched   = nullptr;
        struct sn_cgraph *  graph   = nullptr;
        struct sn_tensor *  input   = nullptr;
        struct sn_tensor *  hiddens = nullptr;
        struct sn_tensor *  logits  = nullptr;
    };

    // One cached fused frame graph, keyed on the baked sampling params
    // and the song count. Batch dim 2 in song blocks: [cond 0..N-1,
    // uncond N..2N-1].
    struct FusedSlot {
        struct sn_context * ctx          = nullptr;
        uint8_t *             buf          = nullptr;
        sn_backend_sched_t  sched        = nullptr;
        struct sn_cgraph *  graph        = nullptr;
        struct sn_tensor *  seq_init     = nullptr;  // [4096, 2, 2N]
        struct sn_tensor *  rand         = nullptr;  // [7N] song-major
        struct sn_tensor *  cond_hiddens = nullptr;  // [4096, 7N] song-major
        struct sn_tensor *  codes        = nullptr;  // [1, 7N] F32 song-major
        float                 cfg          = 0.0f;
        int                   top_k        = 0;
        int                   n_songs      = 0;
    };

    GraphSlot slots[MAX_SEQ + 1];  // single sequence graphs
    FusedSlot fused;               // whole frame CFG graph

    bool load(const char * gguf_path);

    // seq: [S, 4096] time-major raw step embeddings (projection applied in
    // graph). Writes the normalized hidden states [S, 4096] time-major and
    // the logits [1024] of audio_heads[S - 2] on the last step.
    bool forward(const float * seq, int S, float * hiddens, float * logits);

    // Fused CFG frame: seq2 is the initial two-step sequences of both
    // streams concatenated [2, 2, 4096] (cond first: global LM hidden then
    // the semantic code embedding). rand7 holds one uniform(0, 1) draw per
    // acoustic codebook. Samples the 7 codes in graph and writes them to
    // codes7, plus the 7 conditional last-step hidden states [7, 4096]
    // time-major to cond_hiddens.
    bool forward_frame(const float * seq_init,
                       const float * rand,
                       float         cfg,
                       int           top_k,
                       int           n_songs,
                       int *         codes,
                       float *       cond_hiddens);

    // Row of the audio embedding table for acoustic codebook cb (1..7)
    // entry code (0..1023).
    const float * audio_embedding_row(int cb, int code) const {
        return audio_emb.data() + ((size_t) (cb - 1) * VOCAB + code) * DIM;
    }

    void free();
};

inline bool DepthDecoder::load(const char * gguf_path) {
    GGUFModel gf = {};
    if (!gf_load(&gf, gguf_path)) {
        fprintf(stderr, "[Depth] FATAL: cannot load %s\n", gguf_path);
        return false;
    }

    bp          = backend_init("Depth");
    backend     = bp.backend;
    cpu_backend = bp.cpu_backend;

    wctx_init(&wctx, 64);

    projection    = gf_load_tensor(&wctx, gf, "projection.weight");
    pos_embedding = gf_load_tensor_f32(&wctx, gf, "pos_embedding.weight");
    out_norm      = gf_load_tensor_f32(&wctx, gf, "norm.weight");
    for (int i = 0; i < N_LAYERS; i++) {
        DepthLayer & l  = layers[i];
        std::string  pf = "layers." + std::to_string(i) + ".";
        l.attn_norm     = gf_load_tensor_f32(&wctx, gf, pf + "input_layernorm.weight");
        l.wq            = gf_load_tensor(&wctx, gf, pf + "attn.to_q.weight");
        l.wk            = gf_load_tensor(&wctx, gf, pf + "attn.to_k.weight");
        l.wv            = gf_load_tensor(&wctx, gf, pf + "attn.to_v.weight");
        l.wo            = gf_load_tensor(&wctx, gf, pf + "attn.to_out.weight");
        l.ffn_norm      = gf_load_tensor_f32(&wctx, gf, pf + "post_attention_layernorm.weight");
        l.w_gate        = gf_load_tensor(&wctx, gf, pf + "gate_proj.weight");
        l.w_up          = gf_load_tensor(&wctx, gf, pf + "up_proj.weight");
        l.w_down        = gf_load_tensor(&wctx, gf, pf + "down_proj.weight");
    }
    for (int i = 0; i < CODEBOOKS - 1; i++) {
        audio_heads[i] = gf_load_tensor(&wctx, gf, "audio_heads." + std::to_string(i) + ".weight");
    }
    audio_embeddings = gf_load_tensor(&wctx, gf, "audio_embeddings.weight");

    if (!wctx_alloc(&wctx, backend)) {
        return false;
    }

    // Host F32 copy of the audio embedding table
    if (!gf_host_f32(gf, "audio_embeddings.weight", audio_emb)) {
        fprintf(stderr, "[Depth] FATAL: missing audio_embeddings.weight\n");
        return false;
    }

    fprintf(stderr, "[Depth] Loaded: %d layers, dim %d, %d heads\n", N_LAYERS, DIM, CODEBOOKS - 1);
    gf_close(&gf);
    return true;
}

static struct sn_tensor * depth_rms_norm(struct sn_context * ctx, struct sn_tensor * x, struct sn_tensor * w) {
    return sn_mul(ctx, sn_rms_norm(ctx, x, 1e-6f), w);
}

static struct sn_tensor * depth_layer(struct sn_context * ctx,
                                        DepthLayer *          l,
                                        struct sn_tensor *  x,
                                        struct sn_tensor *  mask,
                                        int                   S,
                                        int                   B) {
    const int D  = DepthDecoder::HEAD_DIM;
    const int Nh = DepthDecoder::N_HEADS;

    // Causal attention, no RoPE. Batch rides dim 3, broadcast everywhere.
    struct sn_tensor * h = depth_rms_norm(ctx, x, l->attn_norm);
    struct sn_tensor * q = sn_reshape_4d(ctx, sn_mul_mat(ctx, l->wq, h), D, Nh, S, B);
    struct sn_tensor * k = sn_reshape_4d(ctx, sn_mul_mat(ctx, l->wk, h), D, Nh, S, B);
    struct sn_tensor * v = sn_reshape_4d(ctx, sn_mul_mat(ctx, l->wv, h), D, Nh, S, B);

    q = sn_permute(ctx, q, 0, 2, 1, 3);
    k = sn_permute(ctx, k, 0, 2, 1, 3);
    v = sn_permute(ctx, v, 0, 2, 1, 3);

    struct sn_tensor * scores = sn_mul_mat(ctx, k, q);
    scores                      = sn_soft_max_ext(ctx, scores, mask, 1.0f / sqrtf((float) D), 0.0f);
    struct sn_tensor * vt     = sn_cont(ctx, sn_transpose(ctx, v));
    struct sn_tensor * attn   = sn_mul_mat(ctx, vt, scores);
    attn                        = sn_cont(ctx, sn_permute(ctx, attn, 0, 2, 1, 3));
    attn                        = sn_reshape_2d(ctx, attn, Nh * D, (int64_t) S * B);

    x = sn_add(ctx, x, sn_mul_mat(ctx, l->wo, attn));

    // SwiGLU
    h                         = depth_rms_norm(ctx, x, l->ffn_norm);
    struct sn_tensor * gate = sn_mul_mat(ctx, l->w_gate, h);
    struct sn_tensor * up   = sn_mul_mat(ctx, l->w_up, h);
    struct sn_tensor * act  = sn_swiglu_split(ctx, gate, up);
    return sn_add(ctx, x, sn_mul_mat(ctx, l->w_down, act));
}

// Full model body over an in-graph input [DIM, S, B]: projection,
// positional add over the first S table columns, layers, final norm, and
// the head of the last step. The batch rides dim 2; the last-step view
// keeps the batch stride so logits come out [VOCAB, B].
struct DepthStep {
    struct sn_tensor * hiddens;
    struct sn_tensor * logits;
};

static DepthStep depth_model(struct sn_context * ctx, DepthDecoder * m, struct sn_tensor * input, int S, int B) {
    const int DIM = DepthDecoder::DIM;

    struct sn_tensor * x   = sn_mul_mat(ctx, m->projection, input);
    struct sn_tensor * pos = sn_view_2d(ctx, m->pos_embedding, DIM, S, m->pos_embedding->nb[1], 0);
    x                        = sn_add(ctx, x, pos);

    // Causal mask shared by every layer: -INF where the key comes after the
    // query, 0 elsewhere, broadcast over heads and batch.
    struct sn_tensor * mask = sn_new_tensor_2d(ctx, SN_TYPE_F32, S, S);
    mask                      = sn_tri(ctx, sn_fill(ctx, mask, -INFINITY), SN_TRI_TYPE_UPPER);

    // the layers run on [DIM, S * B]: both CFG rows share the columns of each GEMM
    x = sn_reshape_2d(ctx, x, DIM, (int64_t) S * B);
    for (int i = 0; i < DepthDecoder::N_LAYERS; i++) {
        x = depth_layer(ctx, &m->layers[i], x, mask, S, B);
    }
    x                            = sn_reshape_3d(ctx, x, DIM, S, B);
    struct sn_tensor * hiddens = depth_rms_norm(ctx, x, m->out_norm);

    struct sn_tensor * last =
        sn_view_3d(ctx, hiddens, DIM, 1, B, hiddens->nb[1], hiddens->nb[2], (size_t) (S - 1) * hiddens->nb[1]);
    struct sn_tensor * last2d = sn_reshape_2d(ctx, sn_cont(ctx, last), DIM, B);
    struct sn_tensor * logits = sn_mul_mat(ctx, m->audio_heads[S - 2], last2d);
    return { hiddens, logits };
}

// Build one cached single-stream graph for sequence length S.
inline bool depth_build_slot(DepthDecoder * m, DepthDecoder::GraphSlot & slot, int S) {
    const int DIM      = DepthDecoder::DIM;
    size_t    ctx_size = sn_tensor_overhead() * 512 + sn_graph_overhead_custom(512, false);
    slot.buf           = (uint8_t *) malloc(ctx_size);
    if (!slot.buf) {
        fprintf(stderr, "[Depth] FATAL: OOM allocating graph context for S=%d\n", S);
        return false;
    }
    struct sn_init_params p   = { ctx_size, slot.buf, true };
    struct sn_context *   ctx = sn_init(p);

    slot.input = sn_new_tensor_3d(ctx, SN_TYPE_F32, DIM, S, 1);
    sn_set_input(slot.input);

    DepthStep out = depth_model(ctx, m, slot.input, S, 1);
    slot.hiddens  = out.hiddens;
    slot.logits   = out.logits;
    sn_set_output(slot.hiddens);
    sn_set_output(slot.logits);

    slot.graph = sn_new_graph_custom(ctx, 512, false);
    sn_build_forward_expand(slot.graph, slot.hiddens);
    sn_build_forward_expand(slot.graph, slot.logits);

    slot.sched = backend_sched_new(m->bp, 512);
    if (!sn_backend_sched_alloc_graph(slot.sched, slot.graph)) {
        fprintf(stderr, "[Depth] FATAL: graph alloc failed for S=%d\n", S);
        sn_backend_sched_free(slot.sched);
        sn_free(ctx);
        std::free(slot.buf);
        slot = {};
        return false;
    }
    slot.ctx = ctx;
    return true;
}

// Build the fused CFG frame graph with the sampling params baked in.
// Per step: batch-2 model forward, argsort top-k of the conditional
// logits (contractual descending order on every backend), guided logits
// on those k candidates, softmax, cumsum CDF crossed against the step's
// uniform draw (clamped: the draw can land past the CDF tail), gather of
// the vocab id, then the code's device embedding row appended to both
// streams for the next step.
inline bool depth_build_fused(DepthDecoder * m, DepthDecoder::FusedSlot & slot, float cfg, int top_k, int N) {
    const int DIM = DepthDecoder::DIM;
    const int V   = DepthDecoder::VOCAB;
    const int NC  = DepthDecoder::CODEBOOKS - 1;
    const int k   = top_k < 1 ? 1 : (top_k > V ? V : top_k);

    size_t ctx_size = sn_tensor_overhead() * 8192 + sn_graph_overhead_custom(8192, false);
    slot.buf        = (uint8_t *) malloc(ctx_size);
    if (!slot.buf) {
        fprintf(stderr, "[Depth] FATAL: OOM allocating fused graph context\n");
        return false;
    }
    struct sn_init_params p   = { ctx_size, slot.buf, true };
    struct sn_context *   ctx = sn_init(p);

    slot.seq_init = sn_new_tensor_3d(ctx, SN_TYPE_F32, DIM, 2, 2 * N);
    sn_set_input(slot.seq_init);
    slot.rand = sn_new_tensor_1d(ctx, SN_TYPE_F32, (int64_t) NC * N);
    sn_set_input(slot.rand);

    // Scalar gather over a row vector: values reshaped to one column per row
    auto gather = [ctx](struct sn_tensor * vals, struct sn_tensor * idx) {
        struct sn_tensor * cols = sn_reshape_2d(ctx, vals, 1, vals->ne[0]);
        return sn_reshape_1d(ctx, sn_get_rows(ctx, cols, idx), idx->ne[0]);
    };

    struct sn_tensor *              seq = slot.seq_init;
    std::vector<struct sn_tensor *> hid_parts((size_t) N * NC);
    std::vector<struct sn_tensor *> code_parts((size_t) N * NC);

    for (int cb = 1; cb <= NC; cb++) {
        int       S   = cb + 1;
        DepthStep out = depth_model(ctx, m, seq, S, 2 * N);

        std::vector<struct sn_tensor *> rows(N);
        for (int i = 0; i < N; i++) {
            hid_parts[(size_t) i * NC + cb - 1] = sn_reshape_2d(
                ctx, sn_view_1d(ctx, out.hiddens, DIM, (size_t) (i * S + S - 1) * out.hiddens->nb[1]), DIM, 1);

            struct sn_tensor * cond   = sn_view_1d(ctx, out.logits, V, (size_t) i * out.logits->nb[1]);
            struct sn_tensor * uncond = sn_view_1d(ctx, out.logits, V, (size_t) (N + i) * out.logits->nb[1]);

            struct sn_tensor * guided_full = sn_add(ctx, uncond, sn_scale(ctx, sn_sub(ctx, cond, uncond), cfg));
            struct sn_tensor * idxk        = sn_cont(ctx, sn_argsort_top_k(ctx, guided_full, k));
            struct sn_tensor * guided      = gather(guided_full, idxk);

            struct sn_tensor * cdf = sn_cumsum(ctx, sn_soft_max(ctx, guided));
            struct sn_tensor * u   = sn_view_1d(ctx, slot.rand, 1, (size_t) (i * NC + cb - 1) * sizeof(float));
            struct sn_tensor * idxf =
                sn_scale_bias(ctx, sn_sum(ctx, sn_step(ctx, sn_sub(ctx, cdf, u))), -1.0f, (float) k);
            struct sn_tensor * pick = sn_cast(ctx, sn_clamp(ctx, idxf, 0.0f, (float) (k - 1)), SN_TYPE_I32);

            struct sn_tensor * idxk2 = sn_reshape_2d(ctx, idxk, 1, k);
            struct sn_tensor * code  = sn_get_rows(ctx, idxk2, pick);
            code_parts[(size_t) i * NC + cb - 1] =
                sn_get_rows(ctx, sn_reshape_2d(ctx, sn_cast(ctx, idxk, SN_TYPE_F32), 1, k), pick);

            if (cb < NC) {
                struct sn_tensor * table = sn_view_2d(ctx, m->audio_embeddings, DIM, V, m->audio_embeddings->nb[1],
                                                          (size_t) (cb - 1) * V * m->audio_embeddings->nb[1]);
                struct sn_tensor * row   = sn_get_rows(ctx, table, sn_reshape_1d(ctx, code, 1));
                rows[i]                    = sn_reshape_3d(ctx, row, DIM, 1, 1);
            }
        }

        if (cb < NC) {
            struct sn_tensor * rows_cond = rows[0];
            for (int i = 1; i < N; i++) {
                rows_cond = sn_concat(ctx, rows_cond, rows[i], 2);
            }
            struct sn_tensor * new_col = sn_concat(ctx, rows_cond, rows_cond, 2);
            seq                          = sn_concat(ctx, seq, new_col, 1);
        }
    }

    slot.cond_hiddens = hid_parts[0];
    for (size_t i = 1; i < hid_parts.size(); i++) {
        slot.cond_hiddens = sn_concat(ctx, slot.cond_hiddens, hid_parts[i], 1);
    }
    sn_set_output(slot.cond_hiddens);

    slot.codes = code_parts[0];
    for (size_t i = 1; i < code_parts.size(); i++) {
        slot.codes = sn_concat(ctx, slot.codes, code_parts[i], 1);
    }
    sn_set_output(slot.codes);

    slot.graph = sn_new_graph_custom(ctx, 8192, false);
    sn_build_forward_expand(slot.graph, slot.cond_hiddens);
    sn_build_forward_expand(slot.graph, slot.codes);

    slot.sched = backend_sched_new(m->bp, 8192);
    if (!sn_backend_sched_alloc_graph(slot.sched, slot.graph)) {
        fprintf(stderr, "[Depth] FATAL: fused graph alloc failed\n");
        sn_backend_sched_free(slot.sched);
        sn_free(ctx);
        std::free(slot.buf);
        slot = {};
        return false;
    }
    slot.ctx     = ctx;
    slot.cfg     = cfg;
    slot.top_k   = top_k;
    slot.n_songs = N;
    return true;
}

inline bool DepthDecoder::forward(const float * seq, int S, float * hiddens, float * logits) {
    if (S < 2 || S > MAX_SEQ) {
        fprintf(stderr, "[Depth] invalid sequence length %d\n", S);
        return false;
    }

    GraphSlot & slot = slots[S];
    if (!slot.ctx && !depth_build_slot(this, slot, S)) {
        return false;
    }

    sn_backend_tensor_set(slot.input, seq, 0, (size_t) DIM * S * sizeof(float));
    sn_backend_sched_graph_compute(slot.sched, slot.graph);

    sn_backend_tensor_get(slot.hiddens, hiddens, 0, (size_t) DIM * S * sizeof(float));
    sn_backend_tensor_get(slot.logits, logits, 0, VOCAB * sizeof(float));
    return true;
}

inline bool DepthDecoder::forward_frame(const float * seq_init,
                                        const float * rand,
                                        float         cfg,
                                        int           top_k,
                                        int           n_songs,
                                        int *         codes,
                                        float *       cond_hiddens) {
    // The graph bakes the sampling params and the song count: rebuild
    // when any of them changes
    if (fused.ctx && (fused.cfg != cfg || fused.top_k != top_k || fused.n_songs != n_songs)) {
        sn_backend_sched_free(fused.sched);
        sn_free(fused.ctx);
        std::free(fused.buf);
        fused = {};
    }
    if (!fused.ctx && !depth_build_fused(this, fused, cfg, top_k, n_songs)) {
        return false;
    }

    const int NC = CODEBOOKS - 1;
    sn_backend_tensor_set(fused.seq_init, seq_init, 0, (size_t) 2 * n_songs * 2 * DIM * sizeof(float));
    sn_backend_tensor_set(fused.rand, rand, 0, (size_t) NC * n_songs * sizeof(float));
    sn_backend_sched_graph_compute(fused.sched, fused.graph);

    std::vector<float> codes_f((size_t) NC * n_songs);
    sn_backend_tensor_get(fused.codes, codes_f.data(), 0, codes_f.size() * sizeof(float));
    for (size_t i = 0; i < codes_f.size(); i++) {
        codes[i] = (int) lroundf(codes_f[i]);
    }
    sn_backend_tensor_get(fused.cond_hiddens, cond_hiddens, 0, (size_t) NC * n_songs * DIM * sizeof(float));
    return true;
}

inline void DepthDecoder::free() {
    for (int s = 0; s <= MAX_SEQ; s++) {
        if (slots[s].ctx) {
            sn_backend_sched_free(slots[s].sched);
            sn_free(slots[s].ctx);
            std::free(slots[s].buf);
            slots[s] = {};
        }
    }
    if (fused.ctx) {
        sn_backend_sched_free(fused.sched);
        sn_free(fused.ctx);
        std::free(fused.buf);
        fused = {};
    }
    wctx_free(&wctx);
    // backends are refcounted and shared across all modules
    backend_release(backend, cpu_backend);
    backend     = nullptr;
    cpu_backend = nullptr;
}
