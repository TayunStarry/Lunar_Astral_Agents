// qwen3-lm.h : Qwen3 causal LM with KV cache (SN)
// Autoregressive semantic code generation for MiniMax Music 3
// Loads from GGUF, supports prefill + decode, untied lm_head
#pragma once

#include "graph-arena.h"
#include "qwen3-enc.h"  // Qwen3Layer, Qwen3Config, layer build helpers
#include "static-graph.h"

#include <cmath>
#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <vector>

// LM config (superset of encoder config)
struct Qwen3LMConfig {
    int   vocab_size;
    int   hidden_size;
    int   intermediate_size;
    int   n_heads;
    int   n_kv_heads;
    int   head_dim;
    int   n_layers;
    float rope_theta;
    float rms_norm_eps;
    bool  tie_embeddings;
    int   max_seq_len;  // KV cache capacity
};

// KV cache set (one per CFG path: conditional + unconditional)
#define QW3LM_MAX_KV_SETS 32  // batch N * 2 (cond + uncond CFG)
#define QW3LM_MAX_LAYERS  64
#define QW3LM_GRAPH_NODES 16384

// Static batched decode graph. Built once per shape class and replayed with a
// fresh input upload per step: n_kv_pad advances every 256 steps, N, the batch
// base set, and the partial head window hold within a generation. A prefill
// forward clobbers the shared sched allocation, so it invalidates this cache.
struct Qw3lmGraphCache {
    bool                  built         = false;
    int                   key_n_kv_pad  = 0;
    int                   key_N         = 0;
    int                   key_s0        = 0;
    int                   key_lm_offset = 0;
    int                   key_lm_count  = 0;
    bool                  key_embeds    = false;
    int                   out_V         = 0;
    struct sn_cgraph *  gf            = nullptr;
    struct sn_tensor *  token_ids_t   = nullptr;
    struct sn_tensor *  embeds_t      = nullptr;
    struct sn_tensor *  positions     = nullptr;
    struct sn_tensor *  kv_rows       = nullptr;
    struct sn_tensor *  attn_mask     = nullptr;
    struct sn_tensor *  lgt           = nullptr;
    struct sn_tensor *  hidden_out    = nullptr;
    StaticGraph           graph;
    std::vector<int>      pos_data;
    std::vector<int64_t>  rows_data;
    std::vector<uint16_t> mask_data;
};

struct Qwen3LM {
    Qwen3LMConfig cfg;

    // Weights (on backend)
    struct sn_tensor * embed_tokens;  // [H, V] on GPU
    struct sn_tensor * lm_head;       // [H, V], embed_tokens when tie_embeddings
    struct sn_tensor * final_norm;    // [H]
    // lm_head = embed_tokens when tie_embeddings
    Qwen3Layer           layers[QW3LM_MAX_LAYERS];

    // Partial LM head: contiguous copy of embed_tokens rows [lm_offset..V).
    // Avoids sn_view_2d on quantized weights in mul_mat (broken on ROCm/HIP).
    struct sn_tensor *  lm_head_phase2;  // [H, V-lm_offset] same type as embed_tokens, or NULL
    struct sn_context * lm_head_ctx;
    sn_backend_buffer_t lm_head_buf;

    WeightCtx            wctx;
    sn_backend_t       backend;
    sn_backend_t       cpu_backend;
    sn_backend_sched_t sched;
    bool                 use_flash_attn;
    bool                 clamp_fp16;  // clamp hidden state on sub-Ampere CUDA (FP16 accumulation overflow)

    // KV cache: per-set, per-layer [D, max_seq, Nkv] f16
    struct sn_context * kv_ctx;
    sn_backend_buffer_t kv_buf;
    // 4D batched: per-layer [D, max_seq, Nkv, n_sets] for batched flash_attn
    struct sn_tensor *  kv_k4[QW3LM_MAX_LAYERS];
    struct sn_tensor *  kv_v4[QW3LM_MAX_LAYERS];
    // 3D views: per-set, per-layer [D, max_seq, Nkv] for prefill/copy_kv
    struct sn_tensor *  kv_k[QW3LM_MAX_KV_SETS][QW3LM_MAX_LAYERS];
    struct sn_tensor *  kv_v[QW3LM_MAX_KV_SETS][QW3LM_MAX_LAYERS];
    int                   kv_pos[QW3LM_MAX_KV_SETS];
    int                   n_kv_sets;

    // Persistent graph arenas, one per graph shape class: stable node
    // addresses across rebuilds keep the backend CUDA graph cache hot,
    // so decode steps replay a captured executable instead of paying
    // one kernel launch per node.
    GraphArena arena_prefill;
    GraphArena arena_decode;
    GraphArena arena_batch;

    // Static batched decode graph, replayed across the token loop.
    Qw3lmGraphCache batch_graph;
};

// Parse config.json integers, floats, bools
static int qw3lm_json_int(const char * json, const char * key, int fb) {
    char needle[128];
    snprintf(needle, sizeof(needle), "\"%s\"", key);
    const char * p = strstr(json, needle);
    if (!p) {
        return fb;
    }
    p = strchr(p + strlen(needle), ':');
    if (!p) {
        return fb;
    }
    p++;
    while (*p == ' ' || *p == '\t') {
        p++;
    }
    return atoi(p);
}

static float qw3lm_json_float(const char * json, const char * key, float fb) {
    char needle[128];
    snprintf(needle, sizeof(needle), "\"%s\"", key);
    const char * p = strstr(json, needle);
    if (!p) {
        return fb;
    }
    p = strchr(p + strlen(needle), ':');
    if (!p) {
        return fb;
    }
    p++;
    while (*p == ' ' || *p == '\t') {
        p++;
    }
    return (float) atof(p);
}

static bool qw3lm_json_bool(const char * json, const char * key, bool fb) {
    char needle[128];
    snprintf(needle, sizeof(needle), "\"%s\"", key);
    const char * p = strstr(json, needle);
    if (!p) {
        return fb;
    }
    p = strchr(p + strlen(needle), ':');
    if (!p) {
        return fb;
    }
    p++;
    while (*p == ' ' || *p == '\t') {
        p++;
    }
    return (strncmp(p, "true", 4) == 0);
}

// Load config from GGUF KV metadata (mm3.config_json)
static Qwen3LMConfig qw3lm_load_config(const GGUFModel & gf) {
    // MiniMax Music 3 global LM defaults (Qwen3 8B, language_model/config.json)
    Qwen3LMConfig c = {
        /*vocab_size*/ 200000,
        /*hidden_size*/ 4096,
        /*intermediate_size*/ 12288,
        /*n_heads*/ 32,
        /*n_kv_heads*/ 8,
        /*head_dim*/ 128,
        /*n_layers*/ 36,
        /*rope_theta*/ 1000000.0f,
        /*rms_norm_eps*/ 1e-6f,
        /*tie_embeddings*/ false,
        /*max_seq_len*/ 10240,
    };

    const char * j = gf_get_str(gf, "mm3.config_json");
    if (!j || !j[0]) {
        fprintf(stderr, "[LM-Config] No mm3.config_json, using 8B defaults\n");
        return c;
    }

    c.vocab_size        = qw3lm_json_int(j, "vocab_size", c.vocab_size);
    c.hidden_size       = qw3lm_json_int(j, "hidden_size", c.hidden_size);
    c.intermediate_size = qw3lm_json_int(j, "intermediate_size", c.intermediate_size);
    c.n_heads           = qw3lm_json_int(j, "num_attention_heads", c.n_heads);
    c.n_kv_heads        = qw3lm_json_int(j, "num_key_value_heads", c.n_kv_heads);
    c.head_dim          = qw3lm_json_int(j, "head_dim", c.head_dim);
    c.n_layers          = qw3lm_json_int(j, "num_hidden_layers", c.n_layers);
    c.rope_theta        = qw3lm_json_float(j, "rope_theta", c.rope_theta);
    c.rms_norm_eps      = qw3lm_json_float(j, "rms_norm_eps", c.rms_norm_eps);
    c.tie_embeddings    = qw3lm_json_bool(j, "tie_word_embeddings", c.tie_embeddings);

    fprintf(stderr, "[LM-Config] %dL, H=%d, V=%d, Nh=%d, Nkv=%d, D=%d, tied=%d\n", c.n_layers, c.hidden_size,
            c.vocab_size, c.n_heads, c.n_kv_heads, c.head_dim, c.tie_embeddings);
    return c;
}

// Init backend (same pattern as qwen3.h)
static void qw3lm_init_backend(Qwen3LM * m) {
    BackendPair bp    = backend_init("LM");
    m->backend        = bp.backend;
    m->cpu_backend    = bp.cpu_backend;
    m->sched          = backend_sched_new(bp, 8192);
    m->use_flash_attn = bp.has_gpu;
    m->clamp_fp16     = false;
}

// Allocate KV cache
static void qw3lm_alloc_kv_cache(Qwen3LM * m, int n_sets) {
    const Qwen3LMConfig & c   = m->cfg;
    int                   D   = c.head_dim;
    int                   Nkv = c.n_kv_heads;
    int                   L   = c.n_layers;
    int                   S   = c.max_seq_len;

    m->n_kv_sets = n_sets;

    // 4D tensors [D, S, Nkv, n_sets] + 3D views [D, S, Nkv] per set
    int                     n_tensors = L * 2 + n_sets * L * 2;  // 4D + views
    size_t                  ctx_size  = (size_t) n_tensors * sn_tensor_overhead() + 1024;
    struct sn_init_params gp        = { ctx_size, NULL, true };
    m->kv_ctx                         = sn_init(gp);

    for (int l = 0; l < L; l++) {
        // 4D batched tensors (allocated by backend)
        m->kv_k4[l] = sn_new_tensor_4d(m->kv_ctx, SN_TYPE_F16, D, S, Nkv, n_sets);
        m->kv_v4[l] = sn_new_tensor_4d(m->kv_ctx, SN_TYPE_F16, D, S, Nkv, n_sets);
        char name[64];
        snprintf(name, sizeof(name), "kv_k4_%d", l);
        sn_set_name(m->kv_k4[l], name);
        snprintf(name, sizeof(name), "kv_v4_%d", l);
        sn_set_name(m->kv_v4[l], name);

        // 3D views per set (backward compat for prefill/copy_kv)
        for (int s = 0; s < n_sets; s++) {
            size_t off = (size_t) s * D * S * Nkv * sn_type_size(SN_TYPE_F16);
            m->kv_k[s][l] =
                sn_view_3d(m->kv_ctx, m->kv_k4[l], D, S, Nkv, m->kv_k4[l]->nb[1], m->kv_k4[l]->nb[2], off);
            m->kv_v[s][l] =
                sn_view_3d(m->kv_ctx, m->kv_v4[l], D, S, Nkv, m->kv_v4[l]->nb[1], m->kv_v4[l]->nb[2], off);
        }
    }
    for (int s = 0; s < n_sets; s++) {
        m->kv_pos[s] = 0;
    }

    m->kv_buf = sn_backend_alloc_ctx_tensors(m->kv_ctx, m->backend);
    if (!m->kv_buf) {
        fprintf(stderr, "[LM-KV] FATAL: failed to allocate KV cache\n");
        exit(1);
    }

    // Zero the buffer once: the attention window is padded past kv_pos
    // and the masked tail must read finite values, never uninitialized
    // F16 bit patterns that can decode to NaN.
    sn_backend_buffer_clear(m->kv_buf, 0);

    size_t kv_bytes = (size_t) n_sets * L * 2 * D * S * Nkv * sn_type_size(SN_TYPE_F16);
    fprintf(stderr, "[LM-KV] Allocated %d sets x %d layers (4D batched), %.1f MB\n", n_sets, L,
            (float) kv_bytes / (1024 * 1024));
}

// Clear KV cache for a given set
static void qw3lm_reset_kv(Qwen3LM * m, int kv_set) {
    m->kv_pos[kv_set] = 0;
    // No rezero needed: stale values past kv_pos are finite (zeroed at
    // alloc, then overwritten by real K/V) and the mask carries neg inf
    // over the padded attention tail.
}

// Copy KV cache from one set to another (for batched prefill sharing)
static void qw3lm_copy_kv(Qwen3LM * m, int src, int dst) {
    for (int l = 0; l < m->cfg.n_layers; l++) {
        sn_backend_tensor_copy(m->kv_k[src][l], m->kv_k[dst][l]);
        sn_backend_tensor_copy(m->kv_v[src][l], m->kv_v[dst][l]);
    }
    m->kv_pos[dst] = m->kv_pos[src];
}

// Load model weights from GGUF
static bool qw3lm_load(Qwen3LM * m, const char * gguf_path, int max_seq_len, int n_kv_sets) {
    *m = {};

    qw3lm_init_backend(m);

    GGUFModel gf;
    if (!gf_load(&gf, gguf_path)) {
        fprintf(stderr, "[LM-Load] FATAL: cannot load %s\n", gguf_path);
        return false;
    }

    m->cfg = qw3lm_load_config(gf);
    if (max_seq_len > 0) {
        m->cfg.max_seq_len = max_seq_len;
    }
    const Qwen3LMConfig & c = m->cfg;

    if (c.n_layers <= 0 || c.n_layers > QW3LM_MAX_LAYERS) {
        fprintf(stderr, "[LM-Load] FATAL: invalid n_layers=%d (max %d)\n", c.n_layers, QW3LM_MAX_LAYERS);
        gf_close(&gf);
        return false;
    }

    // embed(1) + lm_head(1) + layers * 11 + final_norm(1) = 3 + n_layers * 11
    int n_tensors = 3 + c.n_layers * 11;
    wctx_init(&m->wctx, n_tensors);

    m->embed_tokens = gf_load_tensor(&m->wctx, gf, "model.embed_tokens.weight");
    m->lm_head      = c.tie_embeddings ? m->embed_tokens : gf_load_tensor(&m->wctx, gf, "lm_head.weight");
    m->final_norm   = gf_load_tensor_f32(&m->wctx, gf, "model.norm.weight");

    for (int i = 0; i < c.n_layers; i++) {
        char prefix[64];
        snprintf(prefix, sizeof(prefix), "model.layers.%d", i);
        qwen3_load_layer(&m->wctx, gf, &m->layers[i], prefix, i);
    }

    wctx_alloc(&m->wctx, m->backend);
    gf_close(&gf);

    // KV cache
    qw3lm_alloc_kv_cache(m, n_kv_sets > 0 ? n_kv_sets : 1);

    // Persistent graph arenas
    if (!graph_arena_init(&m->arena_prefill, QW3LM_GRAPH_NODES) ||
        !graph_arena_init(&m->arena_decode, QW3LM_GRAPH_NODES) ||
        !graph_arena_init(&m->arena_batch, QW3LM_GRAPH_NODES)) {
        return false;
    }

    return true;
}

// Build self-attention with KV cache write + read. The T fresh K/V rows write
// at the positions carried by kv_rows via set_rows: destinations travel as
// data, so the graph topology stays identical across decode steps and the
// captured CUDA graph replays without an update.
// x: [H, n_tokens], positions: [n_tokens], mask: [kv_len, n_tokens] or NULL,
// kv_rows: [n_tokens] i64
static struct sn_tensor * qw3lm_build_attn(struct sn_context * ctx,
                                             struct sn_cgraph *  gf,
                                             const Qwen3LMConfig & c,
                                             Qwen3Layer *          ly,
                                             struct sn_tensor *  x,
                                             struct sn_tensor *  positions,
                                             struct sn_tensor *  mask,
                                             struct sn_tensor *  kv_rows,
                                             struct sn_tensor *  cache_k,  // [D, max_seq, Nkv] f16
                                             struct sn_tensor *  cache_v,  // [D, max_seq, Nkv] f16
                                             int                   n_kv_pad,
                                             int                   n_tokens,
                                             bool                  use_flash_attn = true,
                                             bool                  clamp_fp16     = false) {
    int D   = c.head_dim;
    int Nh  = c.n_heads;
    int Nkv = c.n_kv_heads;
    int S   = n_tokens;

    // QKV projections (fused, partial, or separate)
    struct sn_tensor *q, *k, *v;
    int                 q_dim  = Nh * D;
    int                 kv_dim = Nkv * D;
    if (ly->qkv) {
        struct sn_tensor * qkv = qwen3_linear(ctx, ly->qkv, x);
        q                        = sn_cont(ctx, sn_view_2d(ctx, qkv, q_dim, S, qkv->nb[1], 0));
        k = sn_cont(ctx, sn_view_2d(ctx, qkv, kv_dim, S, qkv->nb[1], (size_t) q_dim * qkv->nb[0]));
        v = sn_cont(ctx, sn_view_2d(ctx, qkv, kv_dim, S, qkv->nb[1], (size_t) (q_dim + kv_dim) * qkv->nb[0]));
    } else if (ly->qk) {
        struct sn_tensor * qk = qwen3_linear(ctx, ly->qk, x);
        q                       = sn_cont(ctx, sn_view_2d(ctx, qk, q_dim, S, qk->nb[1], 0));
        k = sn_cont(ctx, sn_view_2d(ctx, qk, kv_dim, S, qk->nb[1], (size_t) q_dim * qk->nb[0]));
        v = qwen3_linear(ctx, ly->v_proj, x);
    } else {
        q = qwen3_linear(ctx, ly->q_proj, x);
        k = qwen3_linear(ctx, ly->k_proj, x);
        v = qwen3_linear(ctx, ly->v_proj, x);
    }

    // Reshape to heads: [X*D, S] -> [D, X, S]
    q = sn_reshape_3d(ctx, q, D, Nh, S);
    k = sn_reshape_3d(ctx, k, D, Nkv, S);
    v = sn_reshape_3d(ctx, v, D, Nkv, S);

    // QK-Norm
    q = sn_rms_norm(ctx, q, c.rms_norm_eps);
    q = sn_mul(ctx, q, qwen3_f32(ctx, ly->q_norm));
    k = sn_rms_norm(ctx, k, c.rms_norm_eps);
    k = sn_mul(ctx, k, qwen3_f32(ctx, ly->k_norm));

    // RoPE (NEOX mode=2)
    q = sn_rope_ext(ctx, q, positions, NULL, D, 2, 0, c.rope_theta, 1.0f, 0.0f, 1.0f, 0.0f, 0.0f);
    k = sn_rope_ext(ctx, k, positions, NULL, D, 2, 0, c.rope_theta, 1.0f, 0.0f, 1.0f, 0.0f, 0.0f);

    // Permute for flash_attn: [D, X, S] -> [D, S, X]
    q = sn_permute(ctx, q, 0, 2, 1, 3);  // [D, S, Nh]
    k = sn_permute(ctx, k, 0, 2, 1, 3);  // [D, S, Nkv]
    v = sn_permute(ctx, v, 0, 2, 1, 3);  // [D, S, Nkv]

    // Make contiguous for the f16 cache write
    k = sn_cont(ctx, k);
    v = sn_cont(ctx, v);

    // Clamp V before F16 cast: sub-Ampere tensor cores accumulate in FP16,
    // V projection can overflow to inf which corrupts all subsequent attention
    if (clamp_fp16) {
        v = sn_clamp(ctx, v, -65504.0f, 65504.0f);
    }

    // Write K,V to cache via set_rows: [D, S, Nkv] f32 rows convert into the
    // [D, max_seq, Nkv] f16 cache, row ids broadcast across the Nkv head dim
    size_t nb1 = (size_t) D * sn_type_size(SN_TYPE_F16);
    size_t nb2 = (size_t) D * c.max_seq_len * sn_type_size(SN_TYPE_F16);

    sn_build_forward_expand(gf, sn_set_rows(ctx, cache_k, k, kv_rows));
    sn_build_forward_expand(gf, sn_set_rows(ctx, cache_v, v, kv_rows));

    // Read the padded [0, n_kv_pad) window from cache. The width stays
    // constant across consecutive decode steps so the CUDA graph
    // executable updates in place; the mask carries neg inf past the
    // causal context so the padded tail contributes nothing.
    struct sn_tensor * k_full = sn_view_3d(ctx, cache_k, D, n_kv_pad, Nkv, nb1, nb2, 0);
    struct sn_tensor * v_full = sn_view_3d(ctx, cache_v, D, n_kv_pad, Nkv, nb1, nb2, 0);

    // Attention (flash or F32 manual fallback)
    float                scale = 1.0f / sqrtf((float) D);
    struct sn_tensor * attn  = use_flash_attn ? sn_flash_attn_ext(ctx, q, k_full, v_full, mask, scale, 0.0f, 0.0f) :
                                                  qwen3_attn_f32(ctx, q, k_full, v_full, mask, scale);
    if (use_flash_attn) {
        sn_prec_set_acc(attn, SN_PREC_F32);
    }

    // Reshape: [D, Nh, S] -> [Nh*D, S]
    attn = sn_reshape_2d(ctx, attn, Nh * D, S);

    // O projection
    return qwen3_linear(ctx, ly->o_proj, attn);
}

// Forward pass: token_ids[n_tokens] -> logits[vocab_size] (last token only)
// kv_set: which KV cache set to use (0=conditional, 1=unconditional for CFG)
// input_embeds: when non NULL, [n_tokens, H] raw embeddings replace the
// token id lookup (the frame feedback path feeds summed code embeddings).
// out_hidden: when non NULL, receives the last token hidden state [H]
// after the final norm (feeds the depth decoder and the condition fusion).
static void qw3lm_forward(Qwen3LM *     m,
                          const int *   token_ids,
                          int           n_tokens,
                          int           kv_set,
                          float *       logits,
                          const float * input_embeds   = nullptr,
                          float *       out_hidden     = nullptr,
                          float *       out_hidden_all = nullptr) {
    if (m->batch_graph.graph.sched_allocated) {
        static_graph_release(&m->batch_graph.graph, m->sched);
        m->batch_graph.built = false;
    }

    const Qwen3LMConfig & c      = m->cfg;
    int                   H      = c.hidden_size;
    int                   kv_pos = m->kv_pos[kv_set];
    int                   kv_len = kv_pos + n_tokens;

    if (kv_len > c.max_seq_len) {
        fprintf(stderr, "[LM-Forward] FATAL: kv_len %d > max_seq %d\n", kv_len, c.max_seq_len);
        return;
    }

    // Attention window rounded up to 256 and clamped to the cache size:
    // fixed shapes over spans of 256 decode steps keep the CUDA graph
    // executable updatable in place.
    const int kv_pad_raw = (int) SN_PAD(kv_len, 256);
    const int n_kv_pad   = kv_pad_raw < c.max_seq_len ? kv_pad_raw : c.max_seq_len;

    // Persistent arena per shape class: prefill (n_tokens > 1) and
    // decode (n_tokens == 1) keep separate stable first node addresses.
    GraphArena *          arena = (n_tokens > 1) ? &m->arena_prefill : &m->arena_decode;
    struct sn_context * ctx   = graph_arena_begin(arena);
    struct sn_cgraph *  gf    = sn_new_graph_custom(ctx, QW3LM_GRAPH_NODES, false);

    // Inputs
    struct sn_tensor * positions = sn_new_tensor_1d(ctx, SN_TYPE_I32, n_tokens);
    sn_set_name(positions, "positions");
    sn_set_input(positions);

    // Causal mask over the padded window: kills the tail past the causal
    // context on every path, prefill and decode alike.
    struct sn_tensor * mask = sn_new_tensor_2d(ctx, SN_TYPE_F16, n_kv_pad, n_tokens);
    sn_set_name(mask, "causal_mask");
    sn_set_input(mask);

    // Embedding via sn_get_rows, or direct embeddings on the feedback path
    struct sn_tensor * token_ids_t = nullptr;
    struct sn_tensor * embeds_t    = nullptr;
    struct sn_tensor * hidden      = nullptr;
    if (input_embeds) {
        embeds_t = sn_new_tensor_2d(ctx, SN_TYPE_F32, H, n_tokens);
        sn_set_name(embeds_t, "input_embeds");
        sn_set_input(embeds_t);
        hidden = embeds_t;
    } else {
        token_ids_t = sn_new_tensor_1d(ctx, SN_TYPE_I32, n_tokens);
        sn_set_name(token_ids_t, "token_ids");
        sn_set_input(token_ids_t);
        hidden = sn_get_rows(ctx, m->embed_tokens, token_ids_t);
    }

    // KV write positions as data: identical topology at every step, pure
    // CUDA graph replay across the decode loop.
    struct sn_tensor * kv_rows = sn_new_tensor_1d(ctx, SN_TYPE_I64, n_tokens);
    sn_set_name(kv_rows, "kv_rows");
    sn_set_input(kv_rows);

    // Transformer layers
    for (int l = 0; l < c.n_layers; l++) {
        Qwen3Layer * ly = &m->layers[l];

        // Pre-attention norm
        struct sn_tensor * norm = qwen3_rms_norm(ctx, hidden, ly->input_layernorm, c.rms_norm_eps);

        // Self-attention with KV cache
        struct sn_tensor * attn =
            qw3lm_build_attn(ctx, gf, c, ly, norm, positions, mask, kv_rows, m->kv_k[kv_set][l], m->kv_v[kv_set][l],
                             n_kv_pad, n_tokens, m->use_flash_attn, m->clamp_fp16);

        // Residual
        hidden = sn_add(ctx, hidden, attn);
        if (m->clamp_fp16) {
            hidden = sn_clamp(ctx, hidden, -65504.0f, 65504.0f);
        }

        // Post-attention norm + MLP
        norm                     = qwen3_rms_norm(ctx, hidden, ly->post_attn_layernorm, c.rms_norm_eps);
        struct sn_tensor * mlp = qwen3_build_mlp(ctx, ly, norm, n_tokens);
        hidden                   = sn_add(ctx, hidden, mlp);
        if (m->clamp_fp16) {
            hidden = sn_clamp(ctx, hidden, -65504.0f, 65504.0f);
        }
    }

    // Final norm
    hidden = qwen3_rms_norm(ctx, hidden, m->final_norm, c.rms_norm_eps);

    // Full-sequence hidden states after final norm, exposed for the
    // teacher-forced replay (one output per position)
    struct sn_tensor * all_hidden = nullptr;
    if (n_tokens > 1) {
        all_hidden = sn_cont(ctx, hidden);
        sn_set_name(all_hidden, "all_hidden");
        sn_set_output(all_hidden);
        sn_build_forward_expand(gf, all_hidden);
    }

    // Extract last token hidden state: [H, n_tokens] -> [H, 1]
    if (n_tokens > 1) {
        hidden = sn_view_1d(ctx, hidden, H, (int64_t) (n_tokens - 1) * H * sizeof(float));
    }

    // Last token hidden state after final norm, exposed for the depth stage
    struct sn_tensor * hidden_out = sn_cont(ctx, hidden);
    sn_set_name(hidden_out, "last_hidden");
    sn_set_output(hidden_out);
    sn_build_forward_expand(gf, hidden_out);

    // LM head: logits = lm_head^T @ hidden -> [V, 1]
    struct sn_tensor * lgt = sn_mul_mat(ctx, m->lm_head, hidden_out);
    sn_set_name(lgt, "logits");
    sn_set_output(lgt);
    sn_build_forward_expand(gf, lgt);

    // Schedule + allocate
    sn_backend_sched_reset(m->sched);
    if (!sn_backend_sched_alloc_graph(m->sched, gf)) {
        fprintf(stderr, "[LM] FATAL: failed to allocate graph (prefill, %d tokens)\n", n_tokens);
        exit(1);
    }

    // Set token IDs or raw embeddings
    if (input_embeds) {
        sn_backend_tensor_set(embeds_t, input_embeds, 0, (size_t) n_tokens * H * sizeof(float));
    } else {
        sn_backend_tensor_set(token_ids_t, token_ids, 0, n_tokens * sizeof(int));
    }

    {
        std::vector<int> pos_data(n_tokens);
        for (int i = 0; i < n_tokens; i++) {
            pos_data[i] = kv_pos + i;
        }
        sn_backend_tensor_set(positions, pos_data.data(), 0, n_tokens * sizeof(int));

        std::vector<int64_t> rows_data(n_tokens);
        for (int i = 0; i < n_tokens; i++) {
            rows_data[i] = (int64_t) (kv_pos + i);
        }
        sn_backend_tensor_set(kv_rows, rows_data.data(), 0, n_tokens * sizeof(int64_t));
    }

    {
        // Causal mask: [n_kv_pad, n_tokens]
        // Row i (query at position kv_pos+i) attends columns [0..kv_pos+i],
        // everything past that carries neg inf, padded tail included.
        std::vector<uint16_t> mask_data((size_t) n_kv_pad * n_tokens);
        for (int i = 0; i < n_tokens; i++) {
            int query_abs_pos = kv_pos + i;
            for (int j = 0; j < n_kv_pad; j++) {
                float v                              = (j <= query_abs_pos) ? 0.0f : -INFINITY;
                mask_data[(size_t) i * n_kv_pad + j] = sn_fp32_to_fp16(v);
            }
        }
        sn_backend_tensor_set(mask, mask_data.data(), 0, (size_t) n_kv_pad * n_tokens * sizeof(uint16_t));
    }

    // Compute
    sn_backend_sched_graph_compute(m->sched, gf);

    // Read logits [V] and optionally the last hidden state [H]
    sn_backend_tensor_get(lgt, logits, 0, c.vocab_size * sizeof(float));
    if (out_hidden) {
        sn_backend_tensor_get(hidden_out, out_hidden, 0, (size_t) H * sizeof(float));
    }
    if (out_hidden_all) {
        sn_backend_tensor_get(all_hidden ? all_hidden : hidden_out, out_hidden_all, 0,
                                (size_t) n_tokens * H * sizeof(float));
    }

    // Advance KV position. The arena and the sched allocation persist
    // into the next forward.
    m->kv_pos[kv_set] += n_tokens;
}

// Batched decode forward: N tokens (1 per sequence), batched weight matmuls.
// kv_pos per element from m->kv_pos[kv_sets[i]], supports different prompt lengths.
// kv_sets[N]: which KV set each token uses.
// logits: [N * out_V] output, N logit vectors concatenated.
// lm_offset/lm_count: when lm_count>0, project only [lm_offset..lm_offset+lm_count)
//   of vocab (partial LM head). out_V = lm_count. When 0: full vocab, out_V = V.
// input_embeds: [N * H] direct embeddings instead of token_ids (feedback path).
// out_hidden: [N * H] final-norm hidden states, one per sequence.
static void qw3lm_forward_batch(Qwen3LM *     m,
                                const int *   token_ids,
                                const int *   kv_sets,
                                int           N,
                                float *       logits,
                                int           lm_offset    = 0,
                                int           lm_count     = 0,
                                const float * input_embeds = nullptr,
                                float *       out_hidden   = nullptr) {
    const Qwen3LMConfig & c   = m->cfg;
    int                   H   = c.hidden_size;
    int                   D   = c.head_dim;
    int                   Nh  = c.n_heads;
    int                   Nkv = c.n_kv_heads;

    // Per-element kv_pos (supports different prompt lengths)
    int max_kv_len = 0;
    for (int i = 0; i < N; i++) {
        int kl = m->kv_pos[kv_sets[i]] + 1;
        if (kl > max_kv_len) {
            max_kv_len = kl;
        }
        if (kl > c.max_seq_len) {
            fprintf(stderr, "[LM-Batch] FATAL: kv_len %d > max_seq %d (set %d)\n", kl, c.max_seq_len, kv_sets[i]);
            exit(1);
        }
    }

    // Attention window rounded up to 256 and clamped to the cache size:
    // fixed shapes over spans of 256 decode steps keep the CUDA graph
    // executable updatable in place.
    const int kv_pad_raw = (int) SN_PAD(max_kv_len, 256);
    const int n_kv_pad   = kv_pad_raw < c.max_seq_len ? kv_pad_raw : c.max_seq_len;

    // Persistent arena: stable node addresses across decode steps.
    struct sn_cgraph * gf          = nullptr;
    struct sn_tensor * token_ids_t = nullptr;
    struct sn_tensor * positions   = nullptr;
    struct sn_tensor * attn_mask   = nullptr;
    struct sn_tensor * kv_rows     = nullptr;
    struct sn_tensor * lgt         = nullptr;
    int                  out_V       = 0;

    const int  s0         = kv_sets[0];
    const bool need_build = !m->batch_graph.built || m->batch_graph.key_n_kv_pad != n_kv_pad ||
                            m->batch_graph.key_N != N || m->batch_graph.key_s0 != s0 ||
                            m->batch_graph.key_lm_offset != lm_offset || m->batch_graph.key_lm_count != lm_count ||
                            m->batch_graph.key_embeds != (input_embeds != nullptr);
    if (need_build) {
        static_graph_release(&m->batch_graph.graph, m->sched);
        m->batch_graph.built      = false;
        struct sn_context * ctx = graph_arena_begin(&m->arena_batch);
        gf                        = sn_new_graph_custom(ctx, QW3LM_GRAPH_NODES, false);

        // Embedding via sn_get_rows, or direct embeddings on the feedback path
        struct sn_tensor * embeds_t = nullptr;
        if (input_embeds) {
            embeds_t = sn_new_tensor_2d(ctx, SN_TYPE_F32, H, N);
            sn_set_name(embeds_t, "input_embeds");
            sn_set_input(embeds_t);
        } else {
            token_ids_t = sn_new_tensor_1d(ctx, SN_TYPE_I32, N);
            sn_set_name(token_ids_t, "token_ids");
            sn_set_input(token_ids_t);
        }

        // Positions: [N], per-element kv_pos
        positions = sn_new_tensor_1d(ctx, SN_TYPE_I32, N);
        sn_set_name(positions, "positions");
        sn_set_input(positions);

        // Batched attention mask: [n_kv_pad, 1, 1, N] f16
        // Per-element: 0 for valid KV positions, neg inf past elem kv_len,
        // padded tail included
        attn_mask = sn_new_tensor_4d(ctx, SN_TYPE_F16, n_kv_pad, 1, 1, N);
        sn_set_name(attn_mask, "attn_mask");
        sn_set_input(attn_mask);

        // Per-element KV write positions as data: one row per set, broadcast
        // across the Nkv head dim. Identical topology at every step, pure CUDA
        // graph replay across the batched decode loop.
        kv_rows = sn_new_tensor_3d(ctx, SN_TYPE_I64, 1, 1, N);
        sn_set_name(kv_rows, "kv_rows");
        sn_set_input(kv_rows);

        struct sn_tensor * hidden = input_embeds ? embeds_t : sn_get_rows(ctx, m->embed_tokens, token_ids_t);

        for (int l = 0; l < c.n_layers; l++) {
            Qwen3Layer * ly = &m->layers[l];

            // Pre-attention norm [H, N]
            struct sn_tensor * norm = qwen3_rms_norm(ctx, hidden, ly->input_layernorm, c.rms_norm_eps);

            // Batched QKV projections (fused, partial, or separate)
            struct sn_tensor *q, *k, *v;
            int                 q_dim  = Nh * D;
            int                 kv_dim = Nkv * D;
            if (ly->qkv) {
                struct sn_tensor * qkv = qwen3_linear(ctx, ly->qkv, norm);
                q                        = sn_cont(ctx, sn_view_2d(ctx, qkv, q_dim, N, qkv->nb[1], 0));
                k = sn_cont(ctx, sn_view_2d(ctx, qkv, kv_dim, N, qkv->nb[1], (size_t) q_dim * qkv->nb[0]));
                v = sn_cont(ctx,
                              sn_view_2d(ctx, qkv, kv_dim, N, qkv->nb[1], (size_t) (q_dim + kv_dim) * qkv->nb[0]));
            } else if (ly->qk) {
                struct sn_tensor * qk = qwen3_linear(ctx, ly->qk, norm);
                q                       = sn_cont(ctx, sn_view_2d(ctx, qk, q_dim, N, qk->nb[1], 0));
                k = sn_cont(ctx, sn_view_2d(ctx, qk, kv_dim, N, qk->nb[1], (size_t) q_dim * qk->nb[0]));
                v = qwen3_linear(ctx, ly->v_proj, norm);
            } else {
                q = qwen3_linear(ctx, ly->q_proj, norm);
                k = qwen3_linear(ctx, ly->k_proj, norm);
                v = qwen3_linear(ctx, ly->v_proj, norm);
            }

            // Reshape to heads: [D, Heads, N]
            q = sn_reshape_3d(ctx, q, D, Nh, N);
            k = sn_reshape_3d(ctx, k, D, Nkv, N);
            v = sn_reshape_3d(ctx, v, D, Nkv, N);

            // QK-Norm (rms_norm on dim0=D, per head per seq)
            q = sn_rms_norm(ctx, q, c.rms_norm_eps);
            q = sn_mul(ctx, q, qwen3_f32(ctx, ly->q_norm));
            k = sn_rms_norm(ctx, k, c.rms_norm_eps);
            k = sn_mul(ctx, k, qwen3_f32(ctx, ly->k_norm));

            // RoPE: positions [N] maps to dim 2 of [D, Heads, N]
            q = sn_rope_ext(ctx, q, positions, NULL, D, 2, 0, c.rope_theta, 1.0f, 0.0f, 1.0f, 0.0f, 0.0f);
            k = sn_rope_ext(ctx, k, positions, NULL, D, 2, 0, c.rope_theta, 1.0f, 0.0f, 1.0f, 0.0f, 0.0f);

            // Contiguous for clean slicing
            q = sn_cont(ctx, q);
            k = sn_cont(ctx, k);
            v = sn_cont(ctx, v);

            // Clamp V before F16 cast (sub-Ampere FP16 accumulation overflow)
            if (m->clamp_fp16) {
                v = sn_clamp(ctx, v, -65504.0f, 65504.0f);
            }

            // Batched attention with 4D KV cache
            float scale = 1.0f / sqrtf((float) D);

            // Write new K,V to the 4D cache via set_rows over the N consecutive
            // sets: dst views the [D, max_seq, Nkv, N] slice starting at s0, src
            // reshapes the fresh [D, Nkv, N] to [D, 1, Nkv, N] (same layout), and
            // kv_rows [1, 1, N] carries one destination row per set, broadcast
            // across Nkv.
            // sets are always consecutive: [s0, s0+1, ..., s0+N-1]
            size_t off_s0 = (size_t) s0 * m->kv_k4[l]->nb[3];

            struct sn_tensor * k_sets = sn_view_4d(ctx, m->kv_k4[l], D, c.max_seq_len, Nkv, N, m->kv_k4[l]->nb[1],
                                                       m->kv_k4[l]->nb[2], m->kv_k4[l]->nb[3], off_s0);
            struct sn_tensor * v_sets = sn_view_4d(ctx, m->kv_v4[l], D, c.max_seq_len, Nkv, N, m->kv_v4[l]->nb[1],
                                                       m->kv_v4[l]->nb[2], m->kv_v4[l]->nb[3], off_s0);

            struct sn_tensor * k_new = sn_reshape_4d(ctx, k, D, 1, Nkv, N);
            struct sn_tensor * v_new = sn_reshape_4d(ctx, v, D, 1, Nkv, N);

            sn_build_forward_expand(gf, sn_set_rows(ctx, k_sets, k_new, kv_rows));
            sn_build_forward_expand(gf, sn_set_rows(ctx, v_sets, v_new, kv_rows));

            // Q: [D, Nh, N] -> [D, 1, Nh, N] (n_batch=1, ne3=N for batched flash_attn)
            struct sn_tensor * q4 = sn_reshape_4d(ctx, q, D, 1, Nh, N);

            // Batched KV read: [D, n_kv_pad, Nkv, N] view of 4D cache
            struct sn_tensor * k_batch = sn_view_4d(ctx, m->kv_k4[l], D, n_kv_pad, Nkv, N, m->kv_k4[l]->nb[1],
                                                        m->kv_k4[l]->nb[2], m->kv_k4[l]->nb[3], off_s0);
            struct sn_tensor * v_batch = sn_view_4d(ctx, m->kv_v4[l], D, n_kv_pad, Nkv, N, m->kv_v4[l]->nb[1],
                                                        m->kv_v4[l]->nb[2], m->kv_v4[l]->nb[3], off_s0);

            // Batched attention (flash or F32 manual fallback)
            struct sn_tensor * attn_result =
                m->use_flash_attn ? sn_flash_attn_ext(ctx, q4, k_batch, v_batch, attn_mask, scale, 0.0f, 0.0f) :
                                    qwen3_attn_f32(ctx, q4, k_batch, v_batch, attn_mask, scale);
            if (m->use_flash_attn) {
                sn_prec_set_acc(attn_result, SN_PREC_F32);
            }

            // Output: [D, Nh, 1, N] -> [Nh*D, N]
            struct sn_tensor * attn_cat = sn_reshape_2d(ctx, attn_result, Nh * D, N);

            // Batched O proj
            struct sn_tensor * attn_out = qwen3_linear(ctx, ly->o_proj, attn_cat);
            hidden                        = sn_add(ctx, hidden, attn_out);
            if (m->clamp_fp16) {
                hidden = sn_clamp(ctx, hidden, -65504.0f, 65504.0f);
            }

            // Batched FFN
            norm                     = qwen3_rms_norm(ctx, hidden, ly->post_attn_layernorm, c.rms_norm_eps);
            struct sn_tensor * mlp = qwen3_build_mlp(ctx, ly, norm, N);
            hidden                   = sn_add(ctx, hidden, mlp);
            if (m->clamp_fp16) {
                hidden = sn_clamp(ctx, hidden, -65504.0f, 65504.0f);
            }
        }

        // Final norm + LM head, hidden exposed for the depth decoder
        hidden = qwen3_rms_norm(ctx, hidden, m->final_norm, c.rms_norm_eps);
        sn_set_name(hidden, "hidden_out");
        sn_set_output(hidden);
        sn_build_forward_expand(gf, hidden);
        out_V                          = (lm_count > 0) ? lm_count : c.vocab_size;
        struct sn_tensor * lm_weight = m->lm_head;
        if (lm_count > 0 && m->lm_head_phase2) {
            // Pre-extracted partial head: contiguous tensor, no view needed
            lm_weight = m->lm_head_phase2;
        } else if (lm_count > 0) {
            // No pre-extracted head available, fall back to full vocab
            out_V = c.vocab_size;
        }
        lgt = sn_mul_mat(ctx, lm_weight, hidden);  // [out_V, N]
        sn_set_name(lgt, "logits");
        sn_set_output(lgt);
        sn_build_forward_expand(gf, lgt);

        if (!static_graph_alloc(&m->batch_graph.graph, m->backend, m->sched, gf)) {
            fprintf(stderr, "[LM] FATAL: failed to allocate graph (batch decode, N=%d)\n", N);
            exit(1);
        }

        m->batch_graph.gf            = gf;
        m->batch_graph.token_ids_t   = token_ids_t;
        m->batch_graph.embeds_t      = embeds_t;
        m->batch_graph.hidden_out    = hidden;
        m->batch_graph.positions     = positions;
        m->batch_graph.kv_rows       = kv_rows;
        m->batch_graph.attn_mask     = attn_mask;
        m->batch_graph.lgt           = lgt;
        m->batch_graph.out_V         = out_V;
        m->batch_graph.key_n_kv_pad  = n_kv_pad;
        m->batch_graph.key_N         = N;
        m->batch_graph.key_s0        = s0;
        m->batch_graph.key_lm_offset = lm_offset;
        m->batch_graph.key_lm_count  = lm_count;
        m->batch_graph.key_embeds    = (input_embeds != nullptr);
        m->batch_graph.pos_data.resize((size_t) N);
        m->batch_graph.rows_data.resize((size_t) N);
        m->batch_graph.mask_data.resize((size_t) n_kv_pad * (size_t) N);
        m->batch_graph.built = true;
    } else {
        gf          = m->batch_graph.gf;
        token_ids_t = m->batch_graph.token_ids_t;
        positions   = m->batch_graph.positions;
        kv_rows     = m->batch_graph.kv_rows;
        attn_mask   = m->batch_graph.attn_mask;
        lgt         = m->batch_graph.lgt;
        out_V       = m->batch_graph.out_V;
    }

    // Set token IDs or direct embeddings
    if (input_embeds) {
        sn_backend_tensor_set(m->batch_graph.embeds_t, input_embeds, 0, (size_t) N * c.hidden_size * sizeof(float));
    } else {
        sn_backend_tensor_set(token_ids_t, token_ids, 0, N * sizeof(int));
    }

    for (int i = 0; i < N; i++) {
        m->batch_graph.pos_data[(size_t) i]  = m->kv_pos[kv_sets[i]];
        m->batch_graph.rows_data[(size_t) i] = (int64_t) m->kv_pos[kv_sets[i]];
    }
    sn_backend_tensor_set(positions, m->batch_graph.pos_data.data(), 0, (size_t) N * sizeof(int));
    sn_backend_tensor_set(kv_rows, m->batch_graph.rows_data.data(), 0, (size_t) N * sizeof(int64_t));

    // Attention mask: [n_kv_pad, 1, 1, N] f16
    // 0.0 for valid KV positions, neg inf past each element's kv_len,
    // padded tail included
    for (int i = 0; i < N; i++) {
        int kvl = m->kv_pos[kv_sets[i]] + 1;
        for (int j = 0; j < n_kv_pad; j++) {
            m->batch_graph.mask_data[(size_t) i * (size_t) n_kv_pad + (size_t) j] =
                sn_fp32_to_fp16((j < kvl) ? 0.0f : -INFINITY);
        }
    }
    sn_backend_tensor_set(attn_mask, m->batch_graph.mask_data.data(), 0,
                            m->batch_graph.mask_data.size() * sizeof(uint16_t));
    static_graph_compute(&m->batch_graph.graph, m->backend, m->sched, gf);

    // Read logits [out_V, N] and optionally the hidden states [H, N]
    sn_backend_tensor_get(lgt, logits, 0, (size_t) out_V * N * sizeof(float));
    if (out_hidden) {
        sn_backend_tensor_get(m->batch_graph.hidden_out, out_hidden, 0, (size_t) c.hidden_size * N * sizeof(float));
    }

    // Advance all KV positions. The arena and the sched allocation
    // persist into the next forward.
    for (int i = 0; i < N; i++) {
        m->kv_pos[kv_sets[i]]++;
    }
}

// Free all resources
static void qw3lm_free(Qwen3LM * m) {
    static_graph_release(&m->batch_graph.graph, m->sched);
    graph_arena_free(&m->arena_batch);
    graph_arena_free(&m->arena_decode);
    graph_arena_free(&m->arena_prefill);
    if (m->sched) {
        sn_backend_sched_free(m->sched);
    }
    if (m->lm_head_buf) {
        sn_backend_buffer_free(m->lm_head_buf);
    }
    if (m->lm_head_ctx) {
        sn_free(m->lm_head_ctx);
    }
    if (m->kv_buf) {
        sn_backend_buffer_free(m->kv_buf);
    }
    if (m->kv_ctx) {
        sn_free(m->kv_ctx);
    }
    backend_release(m->backend, m->cpu_backend);
    wctx_free(&m->wctx);
    *m = {};
}
