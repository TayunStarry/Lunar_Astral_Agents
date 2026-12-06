#pragma once
// weight-ctx.h: format-independent weight loading context for sn backends
//
// Manages a sn_context for weight tensors + their backend buffer.
// Used by gguf-weights.h for all model loaders.
//
// Usage:
//   WeightCtx wctx;
//   wctx_init(&wctx, n_tensors);
//   sn_tensor * w = <loader>_load_tensor(&wctx, source, "name");
//   wctx_alloc(&wctx, backend);

#include "selenode_backend.h"
#include "selenode_kernel.h"
#include "ov-error.h"

#include <cstddef>
#include <cstdio>
#include <memory>
#include <vector>

struct WeightCtx {
    struct sn_context * ctx;
    sn_backend_buffer_t buffer;

    struct PendingCopy {
        struct sn_tensor * tensor;
        const void *         src;
        size_t               nbytes;
        size_t               offset;  // byte offset into dst tensor (0 for regular loads)
    };

    std::vector<PendingCopy> pending;

    // Staging buffers for type-converted data, kept alive until wctx_alloc.
    // unique_ptr keeps the data address stable even when the outer vector grows,
    // so src pointers stored in pending stay valid across staging.push_back().
    std::vector<std::unique_ptr<float[]>> staging;
};

static void wctx_init(WeightCtx * wctx, int n_tensors) {
    size_t                  ctx_size = (size_t) n_tensors * sn_tensor_overhead() + 1024;
    struct sn_init_params params   = {
        /*.mem_size   =*/ctx_size,
        /*.mem_buffer =*/NULL,
        /*.no_alloc   =*/true,
    };
    wctx->ctx    = sn_init(params);
    wctx->buffer = NULL;
    wctx->pending.clear();
    wctx->pending.reserve(n_tensors);
}

static bool wctx_alloc(WeightCtx * wctx, sn_backend_t backend) {
    wctx->buffer = sn_backend_alloc_ctx_tensors(wctx->ctx, backend);
    if (!wctx->buffer) {
        ov_log(OV_LOG_ERROR, "[WeightCtx] FATAL: failed to allocate backend buffer");
        return false;
    }
    // Mark as weight buffer so sn_backend_sched assigns ops to the correct
    // backend based on weight location (avoids fallback through expansion).
    sn_backend_buffer_set_usage(wctx->buffer, SN_BACKEND_BUFFER_USAGE_WEIGHTS);
    size_t total = 0;
    for (auto & pc : wctx->pending) {
        sn_backend_tensor_set(pc.tensor, pc.src, pc.offset, pc.nbytes);
        total += pc.nbytes;
    }
    ov_log(OV_LOG_INFO, "[WeightCtx] Loaded %zu tensors, %.1f MB into backend", wctx->pending.size(),
           (float) total / (1024 * 1024));
    wctx->pending.clear();
    wctx->staging.clear();
    return true;
}

static void wctx_free(WeightCtx * wctx) {
    if (wctx->buffer) {
        sn_backend_buffer_free(wctx->buffer);
    }
    if (wctx->ctx) {
        sn_free(wctx->ctx);
    }
    wctx->buffer = NULL;
    wctx->ctx    = NULL;
}
