// dit.h: flow matching transformer (2.4B), 1D DiT over VAE latents (SN)
//
// 36 self attention blocks, model dim 2048 (32 heads x 64), fused SwiGLU FF
// (ff_in emits value then gate, output = ff_out(value * silu(gate))),
// LayerNorm with bias, partial NeoX RoPE on the first 32 dims per head,
// theta 10000, bidirectional attention.
//
// The input concatenates [latent(128), zeros(128), condition(2048)] along
// channels (the zeros slot carries context latents during training),
// preprocess_conv and postprocess_conv are residual k=1 convs
// (conv(x) + x). The timestep enters as one prefix token: trained Fourier
// features -> linear -> SiLU -> linear, prepended before the blocks and
// dropped after them. The timestep embedding runs on CPU (4.7M MACs), the
// transformer runs as a cached SN graph on the compute backend.
//
// Tensors (transformer/): time_proj.weight [128, 1],
// time_embed.linear_{1,2}.{weight, bias}, preprocess_conv.weight,
// proj_in.weight, transformer_blocks.N.{norm1.{weight, bias},
// attn.to_{q,k,v}.weight, attn.to_out.0.weight, norm2.{weight, bias},
// ff_in.{weight, bias}, ff_out.{weight, bias}}, proj_out.weight,
// postprocess_conv.weight.
#pragma once

#include "backend.h"
#include "debug.h"
#include "selenode_backend.h"
#include "selenode_kernel.h"
#include "gguf-weights.h"

#include <cmath>
#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <vector>

#ifndef M_PI
#    define M_PI 3.14159265358979323846
#endif

struct DiTBlock {
    struct sn_tensor *norm1_w, *norm1_b;
    struct sn_tensor *wq, *wk, *wv, *wo;
    struct sn_tensor *norm2_w, *norm2_b;
    struct sn_tensor *ff_in_w, *ff_in_b;
    struct sn_tensor *ff_out_w, *ff_out_b;
};

struct DiT {
    static const int DIM        = 2048;
    static const int IN_CH      = 128;
    static const int COND_DIM   = 2048;
    static const int CONCAT_CH  = 2 * IN_CH + COND_DIM;
    static const int N_LAYERS   = 36;
    static const int N_HEADS    = 32;
    static const int HEAD_DIM   = 64;
    static const int ROTARY_DIM = 32;
    static const int FOURIER    = 256;

    struct sn_tensor * pre_w;   // preprocess_conv [2304, 2304] reshaped at load
    struct sn_tensor * in_w;    // proj_in [2304, 2048]
    DiTBlock             blocks[N_LAYERS];
    struct sn_tensor * out_w;   // proj_out [2048, 128]
    struct sn_tensor * post_w;  // postprocess_conv [128, 128] reshaped at load

    // Timestep embedding, host side F32 copies
    std::vector<float> fourier_w;     // [128]
    std::vector<float> te1_w, te1_b;  // [2048, 256], [2048]
    std::vector<float> te2_w, te2_b;  // [2048, 2048], [2048]

    sn_backend_t       backend        = nullptr;
    sn_backend_t       cpu_backend    = nullptr;
    sn_backend_sched_t sched          = nullptr;
    WeightCtx            wctx           = {};
    bool                 use_flash_attn = false;
    bool                 clamp_fp16     = false;  // clamp hidden states on sub-Ampere CUDA (FP16 accumulation overflow)

    // Graph cache: rebuilt only when T changes
    struct sn_context * graph_ctx    = nullptr;
    uint8_t *             graph_buf    = nullptr;
    struct sn_cgraph *  graph        = nullptr;
    struct sn_tensor *  in_xt        = nullptr;
    struct sn_tensor *  in_cond      = nullptr;
    struct sn_tensor *  in_temb      = nullptr;
    struct sn_tensor *  in_pos       = nullptr;
    struct sn_tensor *  graph_output = nullptr;
    int                   graph_T      = 0;
    int                   graph_B      = 0;

    bool load(const char * gguf_path);

    // One denoising evaluation for a batch of B sequences sharing the
    // schedule step. xt: B contiguous [T, 128] time-major blocks, cond:
    // B contiguous [T, 2048] time-major blocks (zeros for unconditional
    // CFG branches), t in [0, 1] (0 = noise, 1 = data). Writes B
    // contiguous velocity [T, 128] time-major blocks.
    bool forward(const float * xt, const float * cond, int T, int B, float t, float * velocity);

    // Dump the named probe tensors of the last computed graph (cossim harness)
    void dump_named(const DebugDumper * dbg);

    void free();
};

inline bool DiT::load(const char * gguf_path) {
    GGUFModel gf = {};
    if (!gf_load(&gf, gguf_path)) {
        fprintf(stderr, "[DiT] FATAL: cannot load %s\n", gguf_path);
        return false;
    }

    BackendPair bp = backend_init("DiT");
    backend        = bp.backend;
    cpu_backend    = bp.cpu_backend;
    sched          = backend_sched_new(bp, 4096);
    use_flash_attn = bp.has_gpu;

    wctx_init(&wctx, 512);

    // k=1 convs [1, C, C] flattened to 2D [C_in, C_out] for mul_mat
    static const int64_t pre_shape[2]  = { CONCAT_CH, CONCAT_CH };
    static const int64_t post_shape[2] = { IN_CH, IN_CH };
    pre_w                              = gf_load_tensor(&wctx, gf, "preprocess_conv.weight", pre_shape, 2);
    in_w                               = gf_load_tensor(&wctx, gf, "proj_in.weight");
    out_w                              = gf_load_tensor(&wctx, gf, "proj_out.weight");
    post_w                             = gf_load_tensor(&wctx, gf, "postprocess_conv.weight", post_shape, 2);

    for (int i = 0; i < N_LAYERS; i++) {
        DiTBlock &  b   = blocks[i];
        std::string pfx = "transformer_blocks." + std::to_string(i) + ".";
        b.norm1_w       = gf_load_tensor_f32(&wctx, gf, pfx + "norm1.weight");
        b.norm1_b       = gf_load_tensor_f32(&wctx, gf, pfx + "norm1.bias");
        b.wq            = gf_load_tensor(&wctx, gf, pfx + "attn.to_q.weight");
        b.wk            = gf_load_tensor(&wctx, gf, pfx + "attn.to_k.weight");
        b.wv            = gf_load_tensor(&wctx, gf, pfx + "attn.to_v.weight");
        b.wo            = gf_load_tensor(&wctx, gf, pfx + "attn.to_out.0.weight");
        b.norm2_w       = gf_load_tensor_f32(&wctx, gf, pfx + "norm2.weight");
        b.norm2_b       = gf_load_tensor_f32(&wctx, gf, pfx + "norm2.bias");
        b.ff_in_w       = gf_load_tensor(&wctx, gf, pfx + "ff_in.weight");
        b.ff_in_b       = gf_load_tensor_f32(&wctx, gf, pfx + "ff_in.bias");
        b.ff_out_w      = gf_load_tensor(&wctx, gf, pfx + "ff_out.weight");
        b.ff_out_b      = gf_load_tensor_f32(&wctx, gf, pfx + "ff_out.bias");
    }

    if (!wctx_alloc(&wctx, backend)) {
        return false;
    }

    gf_host_f32(gf, "time_proj.weight", fourier_w);
    gf_host_f32(gf, "time_embed.linear_1.weight", te1_w);
    gf_host_f32(gf, "time_embed.linear_1.bias", te1_b);
    gf_host_f32(gf, "time_embed.linear_2.weight", te2_w);
    gf_host_f32(gf, "time_embed.linear_2.bias", te2_b);

    fprintf(stderr, "[DiT] Loaded: %d layers, dim %d, flash_attn=%d\n", N_LAYERS, DIM, use_flash_attn);
    gf_close(&gf);
    return true;
}

// LayerNorm with weight and bias, eps 1e-5
static struct sn_tensor * dit_layer_norm(struct sn_context * ctx,
                                           struct sn_tensor *  x,
                                           struct sn_tensor *  w,
                                           struct sn_tensor *  b) {
    struct sn_tensor * n = sn_norm(ctx, x, 1e-5f);
    n                      = sn_mul(ctx, n, w);
    return sn_add(ctx, n, b);
}

// F32 manual attention (CPU fallback), bidirectional, no mask
static struct sn_tensor * dit_attn_f32(struct sn_context * ctx,
                                         struct sn_tensor *  q,
                                         struct sn_tensor *  k,
                                         struct sn_tensor *  v,
                                         float                 scale) {
    struct sn_tensor * scores = sn_mul_mat(ctx, k, q);
    scores                      = sn_soft_max_ext(ctx, scores, NULL, scale, 0.0f);
    struct sn_tensor * vt     = sn_cont(ctx, sn_transpose(ctx, v));
    struct sn_tensor * out    = sn_mul_mat(ctx, vt, scores);
    return sn_cont(ctx, sn_permute(ctx, out, 0, 2, 1, 3));
}

static struct sn_tensor * dit_block(struct sn_context * ctx,
                                      DiT *                 m,
                                      DiTBlock *            b,
                                      struct sn_tensor *  x,  // [2048, S * B]
                                      struct sn_tensor *  pos,
                                      int                   S,
                                      int                   B,
                                      const char *          sa_name) {
    const int D  = DiT::HEAD_DIM;
    const int Nh = DiT::N_HEADS;

    // Attention
    struct sn_tensor * h = dit_layer_norm(ctx, x, b->norm1_w, b->norm1_b);

    struct sn_tensor * q = sn_mul_mat(ctx, b->wq, h);
    struct sn_tensor * k = sn_mul_mat(ctx, b->wk, h);
    struct sn_tensor * v = sn_mul_mat(ctx, b->wv, h);

    q = sn_reshape_4d(ctx, q, D, Nh, S, B);
    k = sn_reshape_4d(ctx, k, D, Nh, S, B);
    v = sn_reshape_4d(ctx, v, D, Nh, S, B);

    // Partial NeoX RoPE: only the first 32 dims of each head rotate
    q = sn_rope_ext(ctx, q, pos, NULL, DiT::ROTARY_DIM, SN_ROPE_TYPE_NEOX, 0, 10000.0f, 1.0f, 0.0f, 1.0f, 0.0f,
                      0.0f);
    k = sn_rope_ext(ctx, k, pos, NULL, DiT::ROTARY_DIM, SN_ROPE_TYPE_NEOX, 0, 10000.0f, 1.0f, 0.0f, 1.0f, 0.0f,
                      0.0f);

    // [D, Nh, S] -> [D, S, Nh]
    q = sn_permute(ctx, q, 0, 2, 1, 3);
    k = sn_permute(ctx, k, 0, 2, 1, 3);
    v = sn_permute(ctx, v, 0, 2, 1, 3);

    float                scale = 1.0f / sqrtf((float) D);
    struct sn_tensor * attn;
    if (m->use_flash_attn) {
        k    = sn_cast(ctx, k, SN_TYPE_F16);
        v    = sn_cast(ctx, v, SN_TYPE_F16);
        attn = sn_flash_attn_ext(ctx, q, k, v, NULL, scale, 0.0f, 0.0f);
        sn_prec_set_acc(attn, SN_PREC_F32);
    } else {
        attn = dit_attn_f32(ctx, q, k, v, scale);
    }
    attn = sn_reshape_2d(ctx, attn, Nh * D, (int64_t) S * B);

    struct sn_tensor * sa_out = sn_mul_mat(ctx, b->wo, attn);
    if (sa_name) {
        sn_set_name(sa_out, sa_name);
        sn_set_output(sa_out);
    }
    x = sn_add(ctx, x, sa_out);

    // FF: ff_in emits [value(8192), gate(8192)], out = ff_out(value * silu(gate))
    h                        = dit_layer_norm(ctx, x, b->norm2_w, b->norm2_b);
    struct sn_tensor * ff  = sn_mul_mat(ctx, b->ff_in_w, h);
    ff                       = sn_add(ctx, ff, b->ff_in_b);
    struct sn_tensor * act = sn_swiglu_swapped(ctx, ff);
    struct sn_tensor * out = sn_mul_mat(ctx, b->ff_out_w, act);
    out                      = sn_add(ctx, out, b->ff_out_b);

    return sn_add(ctx, x, out);
}

static struct sn_tensor * dit_build_graph(struct sn_context * ctx, DiT * m, int T, int B) {
    int S = T + 1;

    // Channel concat [latent, zeros, condition] -> [2304, T]
    struct sn_tensor * x = sn_pad_ext(ctx, m->in_xt, 0, DiT::IN_CH, 0, 0, 0, 0, 0, 0);
    x                      = sn_concat(ctx, x, m->in_cond, 0);

    // Residual k=1 convs as mul_mat
    x = sn_add(ctx, sn_mul_mat(ctx, m->pre_w, x), x);
    sn_set_name(x, "hidden_after_preprocess");
    sn_set_output(x);

    // proj_in then prepend the timestep token
    x = sn_mul_mat(ctx, m->in_w, x);
    sn_set_name(x, "hidden_after_proj_in");
    sn_set_output(x);
    x = sn_concat(ctx, m->in_temb, x, 1);

    // the blocks run on [2048, S * B]: the cond and uncond rows share the columns of each GEMM
    x = sn_reshape_2d(ctx, x, x->ne[0], (int64_t) S * B);
    for (int i = 0; i < DiT::N_LAYERS; i++) {
        x = dit_block(ctx, m, &m->blocks[i], x, m->in_pos, S, B, i == 0 ? "layer0_sa_output" : NULL);
        if (m->clamp_fp16) {
            x = sn_clamp(ctx, x, -65504.0f, 65504.0f);
        }
        // Named probes at key depths for the cossim harness
        if (i == 0 || i == 6 || i == 12 || i == 18 || i == DiT::N_LAYERS - 1) {
            char lname[64];
            snprintf(lname, sizeof(lname), "hidden_after_layer%d", i);
            sn_set_name(x, lname);
            sn_set_output(x);
        }
    }

    x = sn_reshape_3d(ctx, x, x->ne[0], S, B);

    // Drop the timestep token, project back to latent channels
    struct sn_tensor * tokens = sn_view_3d(ctx, x, DiT::DIM, T, B, x->nb[1], x->nb[2], x->nb[1]);
    struct sn_tensor * y      = sn_mul_mat(ctx, m->out_w, sn_cont(ctx, tokens));
    y                           = sn_add(ctx, sn_mul_mat(ctx, m->post_w, y), y);
    return y;  // [128, T, B]
}

// CPU timestep embedding: Fourier features -> linear -> SiLU -> linear
static void dit_time_embed(DiT * m, float t, std::vector<float> & temb) {
    float emb[DiT::FOURIER];
    for (int i = 0; i < 128; i++) {
        float angle  = 2.0f * (float) M_PI * t * m->fourier_w[i];
        emb[i]       = cosf(angle);
        emb[128 + i] = sinf(angle);
    }
    std::vector<float> h(DiT::DIM);
    for (int j = 0; j < DiT::DIM; j++) {
        float acc = m->te1_b[j];
        for (int i = 0; i < DiT::FOURIER; i++) {
            acc += m->te1_w[(size_t) j * DiT::FOURIER + i] * emb[i];
        }
        h[j] = acc / (1.0f + expf(-acc)) * 1.0f;  // SiLU
    }
    temb.resize(DiT::DIM);
    for (int j = 0; j < DiT::DIM; j++) {
        float acc = m->te2_b[j];
        for (int i = 0; i < DiT::DIM; i++) {
            acc += m->te2_w[(size_t) j * DiT::DIM + i] * h[i];
        }
        temb[j] = acc;
    }
}

inline bool DiT::forward(const float * xt, const float * cond, int T, int B, float t, float * velocity) {
    if (graph_T != T || graph_B != B) {
        if (graph_ctx) {
            sn_backend_sched_reset(sched);
            sn_free(graph_ctx);
            std::free(graph_buf);
        }

        size_t ctx_size = sn_tensor_overhead() * 4096 + sn_graph_overhead_custom(4096, false);
        graph_buf       = (uint8_t *) malloc(ctx_size);
        if (!graph_buf) {
            fprintf(stderr, "[DiT] FATAL: OOM allocating graph context for T=%d\n", T);
            graph_T = 0;
            return false;
        }
        struct sn_init_params p   = { ctx_size, graph_buf, true };
        struct sn_context *   ctx = sn_init(p);

        in_xt   = sn_new_tensor_3d(ctx, SN_TYPE_F32, IN_CH, T, B);
        in_cond = sn_new_tensor_3d(ctx, SN_TYPE_F32, COND_DIM, T, B);
        in_temb = sn_new_tensor_3d(ctx, SN_TYPE_F32, DIM, 1, B);
        sn_set_name(in_temb, "temb_t");
        in_pos = sn_new_tensor_1d(ctx, SN_TYPE_I32, T + 1);
        sn_set_input(in_xt);
        sn_set_input(in_cond);
        sn_set_input(in_temb);
        sn_set_input(in_pos);

        graph_output = dit_build_graph(ctx, this, T, B);
        sn_set_name(graph_output, "dit_output");
        sn_set_output(graph_output);

        graph = sn_new_graph_custom(ctx, 4096, false);
        sn_build_forward_expand(graph, graph_output);

        if (!sn_backend_sched_alloc_graph(sched, graph)) {
            fprintf(stderr, "[DiT] FATAL: graph alloc failed for T=%d B=%d\n", T, B);
            sn_free(ctx);
            std::free(graph_buf);
            graph_ctx = NULL;
            graph_buf = NULL;
            graph_T   = 0;
            graph_B   = 0;
            return false;
        }

        graph_ctx = ctx;
        graph_T   = T;
        graph_B   = B;
        fprintf(stderr, "[DiT] Graph: %d nodes, T=%d, B=%d\n", sn_graph_n_nodes(graph), T, B);
    }

    // The schedule step is shared: one embedding replicated per element
    std::vector<float> temb1;
    dit_time_embed(this, t, temb1);
    std::vector<float> temb((size_t) DIM * B);
    for (int b = 0; b < B; b++) {
        memcpy(temb.data() + (size_t) b * DIM, temb1.data(), DIM * sizeof(float));
    }

    std::vector<int32_t> pos(T + 1);
    for (int i = 0; i <= T; i++) {
        pos[i] = i;
    }

    sn_backend_tensor_set(in_xt, xt, 0, (size_t) IN_CH * T * B * sizeof(float));
    sn_backend_tensor_set(in_cond, cond, 0, (size_t) COND_DIM * T * B * sizeof(float));
    sn_backend_tensor_set(in_temb, temb.data(), 0, (size_t) DIM * B * sizeof(float));
    sn_backend_tensor_set(in_pos, pos.data(), 0, (T + 1) * sizeof(int32_t));

    sn_backend_sched_graph_compute(sched, graph);

    sn_backend_tensor_get(graph_output, velocity, 0, (size_t) IN_CH * T * B * sizeof(float));
    return true;
}

inline void DiT::free() {
    if (graph_ctx) {
        sn_free(graph_ctx);
        std::free(graph_buf);
        graph_ctx = nullptr;
        graph_buf = nullptr;
        graph_T   = 0;
        graph_B   = 0;
    }
    if (sched) {
        sn_backend_sched_free(sched);
        sched = nullptr;
    }
    wctx_free(&wctx);
    // backends are refcounted and shared across all modules
    backend_release(backend, cpu_backend);
    backend     = nullptr;
    cpu_backend = nullptr;
}

// Reads each named probe tensor from the cached graph and dumps it
// time-major [ne1, ne0], matching the torch reference hook layouts.
inline void DiT::dump_named(const DebugDumper * dbg) {
    if (!dbg || !dbg->enabled || !graph) {
        return;
    }
    const char * names[] = { "temb_t",
                             "hidden_after_preprocess",
                             "hidden_after_proj_in",
                             "layer0_sa_output",
                             "hidden_after_layer0",
                             "hidden_after_layer6",
                             "hidden_after_layer12",
                             "hidden_after_layer18",
                             "hidden_after_layer35" };
    for (const char * name : names) {
        struct sn_tensor * t = sn_graph_get_tensor(graph, name);
        if (!t) {
            continue;
        }
        int64_t            n0 = t->ne[0];
        int64_t            n1 = t->ne[1];
        std::vector<float> buf((size_t) n0 * n1);
        sn_backend_tensor_get(t, buf.data(), 0, (size_t) n0 * n1 * sizeof(float));
        if (n1 <= 1) {
            debug_dump_1d(dbg, name, buf.data(), (int) n0);
        } else {
            debug_dump_2d(dbg, name, buf.data(), (int) n1, (int) n0);
        }
    }
}
