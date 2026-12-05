#pragma once
// gguf-weights.h: 把 GGUF 里的权重登记到 WeightCtx，再一次性上传后端。
//
// GGUF 解析与 mmap 统一由 selenode::GgufFile 提供；本文件只保留 OmniVoice
// 需要的权重装载策略（F32 转换、QKV 融合、conv 权重转 F16 等）。

#include "weight-ctx.h"
#include "ov-error.h"
#include "selenode/foundation/gguf_file.h"

#include <cstring>
#include <memory>
#include <string>
#include <vector>

using selenode::GgufFile;

namespace omnivoice_detail {

static size_t info_nelements(const GgufFile::TensorInfo & info) {
    size_t n = 1;
    for (int i = 0; i < info.n_dims; ++i) {
        n *= (size_t) info.ne[i];
    }
    return n;
}

} // namespace omnivoice_detail

// Load a tensor from GGUF into the weight context.
// Returns sn_tensor (not yet backed by memory; call wctx_alloc after all loads).
// Tensor shapes are already in sn order (ne[0]=innermost).
static struct sn_tensor * gf_load_tensor(WeightCtx *         wctx,
                                           const GgufFile &    gf,
                                           const std::string & name,
                                           const int64_t *     shape_override  = nullptr,
                                           int                 n_dims_override = 0) {
    const GgufFile::TensorInfo * src = gf.find_tensor(name);
    if (!src) {
        ov_throw("[GGUF] tensor '%s' not found", name.c_str());
    }

    int     n_dims;
    int64_t ne[4] = { 1, 1, 1, 1 };

    if (shape_override && n_dims_override > 0) {
        n_dims = n_dims_override;
        for (int i = 0; i < n_dims; i++) {
            ne[i] = shape_override[i];
        }
    } else {
        n_dims = src->n_dims;
        for (int i = 0; i < n_dims; i++) {
            ne[i] = src->ne[i];
        }
    }

    struct sn_tensor * tensor = sn_new_tensor(wctx->ctx, src->type, n_dims, ne);
    sn_set_name(tensor, name.c_str());

    wctx->pending.push_back({ tensor, gf.tensor_data(*src), src->size, 0 });
    return tensor;
}

// Try to load, returns nullptr if not found (no exit)
static struct sn_tensor * gf_try_load_tensor(WeightCtx * wctx, const GgufFile & gf, const std::string & name) {
    if (!gf.find_tensor(name)) {
        return nullptr;
    }
    return gf_load_tensor(wctx, gf, name);
}

// Load tensor, converting to F32 at load time (eliminates runtime cast nodes).
// Best for small tensors: norms [H], QK-norms [D], scale_shift_table [H,6], biases.
static struct sn_tensor * gf_load_tensor_f32(WeightCtx * wctx, const GgufFile & gf, const std::string & name) {
    const GgufFile::TensorInfo * src = gf.find_tensor(name);
    if (!src) {
        ov_throw("[GGUF] tensor '%s' not found (f32 load)", name.c_str());
    }
    int     n_dims = src->n_dims;
    int64_t ne[4]  = { 1, 1, 1, 1 };
    for (int i = 0; i < n_dims; i++) {
        ne[i] = src->ne[i];
    }

    // If already F32, just load normally
    if (src->type == SN_TYPE_F32) {
        return gf_load_tensor(wctx, gf, name);
    }

    // Bail early on unsupported types (before creating tensor in ctx)
    if (src->type != SN_TYPE_BF16 && src->type != SN_TYPE_F16) {
        ov_log(OV_LOG_WARN, "[GGUF] WARNING: gf_load_tensor_f32 unsupported type %d for '%s', loading as-is", src->type,
               name.c_str());
        return gf_load_tensor(wctx, gf, name);
    }

    // Create F32 tensor
    struct sn_tensor * tensor = sn_new_tensor(wctx->ctx, SN_TYPE_F32, n_dims, ne);
    sn_set_name(tensor, name.c_str());

    // Convert data into staging buffer. unique_ptr keeps .get() stable even
    // when wctx->staging grows on subsequent calls.
    size_t  n    = omnivoice_detail::info_nelements(*src);
    auto    buf  = std::make_unique<float[]>(n);
    float * data = buf.get();

    const void * raw = gf.tensor_data(*src);

    if (src->type == SN_TYPE_BF16) {
        const uint16_t * p = (const uint16_t *) raw;
        for (size_t i = 0; i < n; i++) {
            data[i] = sn_bf16_to_fp32(*(const sn_bf16_t *) &p[i]);
        }
    } else {
        sn_fp16_to_fp32_row((const sn_fp16_t *) raw, data, (int) n);
    }

    wctx->pending.push_back({ tensor, data, n * sizeof(float), 0 });
    wctx->staging.push_back(std::move(buf));
    return tensor;
}

// Get raw pointer to tensor data in the mmapped file.
// Useful for CPU-side operations (e.g. bf16 embed lookup for lyrics).
// Returns NULL if not found.
static const void * gf_get_data(const GgufFile & gf, const char * name) {
    const GgufFile::TensorInfo * info = gf.find_tensor(name);
    if (!info) {
        return NULL;
    }
    return gf.tensor_data(*info);
}

// Look up the native sn type of a tensor stored in the GGUF, so callers
// can mirror it on the backend allocation and let dtype-agnostic memcpy
// handle the bytes. Aborts if the tensor is missing.
static enum sn_type gf_get_type(const GgufFile & gf, const std::string & name) {
    const GgufFile::TensorInfo * info = gf.find_tensor(name);
    if (!info) {
        ov_throw("[GGUF] tensor '%s' not found (gf_get_type)", name.c_str());
    }
    return info->type;
}

// Load a Conv1d weight onto an F16 backend tensor regardless of the source
// dtype. Mandatory on ARM aarch64: the CPU im2col op asserts src0 is F16,
// while x86 silently accepts BF16 / F32. F16 source memcpy passes through;
// F32 / BF16 widen; Q8_0 / Q4_K / Q5_K / Q6_K dequantize via type traits.
// The destination tensor must be allocated as SN_TYPE_F16.
static void gf_load_conv_f16(struct sn_tensor * dst, const GgufFile & gf, const std::string & name) {
    const GgufFile::TensorInfo * src = gf.find_tensor(name);
    if (!src) {
        ov_throw("[GGUF] tensor '%s' not found (conv f16 load)", name.c_str());
    }
    SN_ASSERT(dst->type == SN_TYPE_F16);
    size_t n = omnivoice_detail::info_nelements(*src);
    SN_ASSERT((size_t) sn_nelements(dst) == n);

    const void * raw = gf.tensor_data(*src);

    // F16 source: direct memcpy, no conversion needed.
    if (src->type == SN_TYPE_F16) {
        sn_backend_tensor_set(dst, raw, 0, (size_t) sn_nbytes(dst));
        return;
    }

    // All other types widen / dequantize to F32, then cast down to F16.
    std::vector<float> f32(n);
    if (src->type == SN_TYPE_F32) {
        memcpy(f32.data(), raw, n * sizeof(float));
    } else if (src->type == SN_TYPE_BF16) {
        const uint16_t * p = (const uint16_t *) raw;
        for (size_t i = 0; i < n; i++) {
            f32[i] = sn_bf16_to_fp32(*(const sn_bf16_t *) &p[i]);
        }
    } else {
        const struct sn_type_traits * tr = sn_get_type_traits(src->type);
        if (!tr || !tr->to_float) {
            ov_throw("[GGUF] unsupported conv weight type %s for '%s'", sn_type_name(src->type), name.c_str());
        }
        tr->to_float(raw, f32.data(), (int64_t) n);
    }

    std::vector<sn_fp16_t> f16(n);
    sn_fp32_to_fp16_row(f32.data(), f16.data(), (int) n);
    sn_backend_tensor_set(dst, f16.data(), 0, n * sizeof(sn_fp16_t));
}

// Fuse Q, K, V projection weights into a single tensor [ne0, q_ne1 + k_ne1 + v_ne1].
// Works for any quantized type since quantization is per-row (along ne[0]).
// The fused tensor data is q rows || k rows || v rows (contiguous).
static struct sn_tensor * gf_load_qkv_fused(WeightCtx *         wctx,
                                              const GgufFile &    gf,
                                              const std::string & q_name,
                                              const std::string & k_name,
                                              const std::string & v_name) {
    const GgufFile::TensorInfo * q_src = gf.find_tensor(q_name);
    const GgufFile::TensorInfo * k_src = gf.find_tensor(k_name);
    const GgufFile::TensorInfo * v_src = gf.find_tensor(v_name);
    if (!q_src || !k_src || !v_src) {
        ov_throw("[GGUF] QKV tensor not found: %s / %s / %s", q_name.c_str(), k_name.c_str(), v_name.c_str());
    }
    // All must share ne[0] (input dim) and type - otherwise can't fuse
    SN_ASSERT(q_src->ne[0] == k_src->ne[0] && k_src->ne[0] == v_src->ne[0]);
    if (q_src->type != k_src->type || k_src->type != v_src->type) {
        return NULL;  // caller should fall back to separate loads
    }

    int64_t              ne0       = q_src->ne[0];
    int64_t              fused_ne1 = q_src->ne[1] + k_src->ne[1] + v_src->ne[1];
    int64_t              ne[2]     = { ne0, fused_ne1 };
    struct sn_tensor * fused     = sn_new_tensor(wctx->ctx, q_src->type, 2, ne);

    size_t row_size = sn_row_size(q_src->type, ne0);
    size_t q_bytes  = q_src->ne[1] * row_size;
    size_t k_bytes  = k_src->ne[1] * row_size;
    size_t v_bytes  = v_src->ne[1] * row_size;

    wctx->pending.push_back({ fused, gf.tensor_data(*q_src), q_bytes, 0 });
    wctx->pending.push_back({ fused, gf.tensor_data(*k_src), k_bytes, q_bytes });
    wctx->pending.push_back({ fused, gf.tensor_data(*v_src), v_bytes, q_bytes + k_bytes });
    return fused;
}

// Fuse two projection weights [ne0, a_ne1 + b_ne1] when types match.
// Returns NULL if types differ.
static struct sn_tensor * gf_load_pair_fused(WeightCtx *         wctx,
                                               const GgufFile &    gf,
                                               const std::string & a_name,
                                               const std::string & b_name) {
    const GgufFile::TensorInfo * a_src = gf.find_tensor(a_name);
    const GgufFile::TensorInfo * b_src = gf.find_tensor(b_name);
    if (!a_src || !b_src) {
        return NULL;
    }
    if (a_src->ne[0] != b_src->ne[0] || a_src->type != b_src->type) {
        return NULL;
    }

    int64_t              ne0   = a_src->ne[0];
    int64_t              ne[2] = { ne0, a_src->ne[1] + b_src->ne[1] };
    struct sn_tensor * fused = sn_new_tensor(wctx->ctx, a_src->type, 2, ne);

    size_t row_size = sn_row_size(a_src->type, ne0);
    size_t a_bytes  = a_src->ne[1] * row_size;
    size_t b_bytes  = b_src->ne[1] * row_size;

    wctx->pending.push_back({ fused, gf.tensor_data(*a_src), a_bytes, 0 });
    wctx->pending.push_back({ fused, gf.tensor_data(*b_src), b_bytes, a_bytes });
    return fused;
}

// Read a uint32 KV value (returns 0 if not found)
static uint32_t gf_get_u32(const GgufFile & gf, const char * key) {
    return gf.kv_u32(key, 0);
}

// Read a float32 KV value (returns 0 if not found)
static float gf_get_f32(const GgufFile & gf, const char * key) {
    return gf.kv_f32(key, 0.0f);
}
