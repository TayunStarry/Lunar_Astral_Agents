#include "model/gemma4.h"

#include "foundation/gguf_file.h"
#include "foundation/graph.h"
#include "foundation/mask.h"
#include "kvstore/kv_stats.h"
#include "model/runtime_types.h"
#include "model/sampling.h"
#include "operator/ops.h"

#include <algorithm>
#include <chrono>
#include <cmath>
#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <filesystem>
#include <functional>
#include <limits>
#include <numeric>
#include <system_error>
#include <utility>

namespace selenode::model {
namespace {

channel::Status error(channel::StatusCode code, std::string message) {
    return channel::Status::error(code, std::move(message));
}

// KV cache 的上下文上限：只是防呆上界，真正取多少由模型清单的 ctx 决定
// （20480 是否装得下由显存决定，引擎不替配置做取舍）。
constexpr int kMaxKvContext = 32768;
constexpr int kPrefillChunk = 256;
// 12B 的前向节点数超过默认的 2048（每层约 35 个节点 × 48 层），图容量按上限预留。
constexpr int kMaxGraphNodes = 8192;

// 快照恢复要整段拷贝 KV（几十到几百 MB），前缀太短不如直接 prefill。
constexpr size_t kSnapshotMinPrefix = 64;


std::string layer_name(int layer, const char* suffix) {
    char buf[96];
    std::snprintf(buf, sizeof(buf), "blk.%d.%s", layer, suffix);
    return std::string(buf);
}

// GGUF 的逐层数组既可能是 INT32 也可能是 UINT32。
bool read_i32_array(const GgufFile& file, const char* key, std::vector<int32_t>* out) {
    const gguf_type type = file.arr_type(key);
    const size_t n = file.arr_n(key);
    if (n == 0 || (type != GGUF_TYPE_INT32 && type != GGUF_TYPE_UINT32)) {
        return false;
    }
    const void* data = file.arr_data(key);
    const auto* s = static_cast<const int32_t*>(data);
    const auto* u = static_cast<const uint32_t*>(data);
    out->resize(n);
    for (size_t i = 0; i < n; ++i) {
        (*out)[i] = type == GGUF_TYPE_INT32 ? s[i] : static_cast<int32_t>(u[i]);
    }
    return true;
}

bool read_bool_array(const GgufFile& file, const char* key, std::vector<bool>* out) {
    if (file.arr_type(key) != GGUF_TYPE_BOOL) {
        return false;
    }
    const size_t n = file.arr_n(key);
    const void* data = file.arr_data(key);
    if (n == 0 || data == nullptr) {
        return false;
    }
    const auto* b = static_cast<const uint8_t*>(data);
    out->resize(n);
    for (size_t i = 0; i < n; ++i) {
        (*out)[i] = b[i] != 0;
    }
    return true;
}

float fp16_bits_to_float(uint16_t h) {
    const uint32_t sign = static_cast<uint32_t>(h >> 15) << 31;
    const uint32_t exp = (h >> 10) & 0x1Fu;
    const uint32_t frac = h & 0x3FFu;
    uint32_t bits = 0;
    if (exp == 0) {
        if (frac == 0) {
            bits = sign;
        } else {
            float v = static_cast<float>(frac) / 1024.0f;
            v *= std::ldexp(1.0f, -14);
            return sign ? -v : v;
        }
    } else if (exp == 31) {
        bits = sign | 0x7F800000u | (frac << 13);
    } else {
        bits = sign | ((exp + 112u) << 23) | (frac << 13);
    }
    float f = 0.0f;
    std::memcpy(&f, &bits, sizeof(f));
    return f;
}

// EmbeddingGemma 2 的 output.weight 是 [in=512, out=768] 的 Q8_0 矩阵；池化在主机侧完成后
// 直接做一次线性投影，避免为一次小投影占用调度器。返回按 [out][in] 行主序排列的浮点矩阵。
bool decode_output_matrix(const GgufFile& file, const GgufFile::TensorInfo& info, int in_dim,
                          int out_dim, std::vector<float>* out, std::string* err) {
    if (static_cast<int>(info.ne[0]) != in_dim || static_cast<int>(info.ne[1]) != out_dim) {
        *err = "output.weight 形状与 EmbeddingGemma 2 维度不匹配";
        return false;
    }
    out->assign(static_cast<size_t>(in_dim) * static_cast<size_t>(out_dim), 0.0f);
    const uint8_t* raw = static_cast<const uint8_t*>(file.tensor_data(info));
    if (raw == nullptr) {
        *err = "output.weight 无法读取";
        return false;
    }
    if (info.type == SN_TYPE_F32) {
        std::memcpy(out->data(), raw, sizeof(float) * out->size());
        return true;
    }
    if (info.type == SN_TYPE_Q8_0 && in_dim % 32 == 0) {
        const int blocks_per_row = in_dim / 32;
        const size_t block_bytes = 2 + 32;
        const size_t row_bytes = static_cast<size_t>(blocks_per_row) * block_bytes;
        for (int o = 0; o < out_dim; ++o) {
            const uint8_t* row = raw + static_cast<size_t>(o) * row_bytes;
            for (int b = 0; b < blocks_per_row; ++b) {
                const uint8_t* block = row + static_cast<size_t>(b) * block_bytes;
                const uint16_t dh =
                    static_cast<uint16_t>(block[0]) | (static_cast<uint16_t>(block[1]) << 8);
                const float d = fp16_bits_to_float(dh);
                const int8_t* qs = reinterpret_cast<const int8_t*>(block + 2);
                for (int i = 0; i < 32; ++i) {
                    (*out)[static_cast<size_t>(o) * in_dim + b * 32 + i] =
                        d * static_cast<float>(qs[i]);
                }
            }
        }
        return true;
    }
    *err = std::string("output.weight 类型不支持: ") + dtype_name(info.type);
    return false;
}

} // namespace

Gemma4Model::Gemma4Model() = default;

Gemma4Model::~Gemma4Model() { unload(); }

Context& Gemma4Model::work_context(size_t work_bytes, bool no_alloc) {
    if (!work_ || work_->size() < work_bytes) {
        work_ = std::make_unique<Context>(work_bytes, no_alloc);
    } else {
        work_->reset();
    }
    return *work_;
}

void Gemma4Model::unload() {
    park_snapshots();

    fingerprint_.clear();
    session_key_.clear();
    session_tokens_.clear();
    session_media_ = 0;
    session_valid_ = false;

    tokenizer_.reset();
    chat_template_.reset();
    chat_template_error_.clear();
    vision_.reset();
    concept_reverse_.reset();
    embed2_proj_host_.clear();
    media_begin_token_ = -1;
    media_end_token_ = -1;
    draft_layers_.clear();
    draft_pre_ = Tensor();
    draft_post_ = Tensor();
    draft_norm_ = Tensor();
    draft_tok_embd_ = Tensor();
    draft_weights_buf_ = Buffer();
    draft_weights_.reset();
    dcfg_ = Gemma4DraftConfig{};
    draft_loaded_ = false;
    spec_draft_max_ = 0;
    sched_.reset();
    sched_reserved_ = false;
    layers_.clear();
    k_caches_.clear();
    v_caches_.clear();
    moe_scale_host_.clear();
    moe_scale_cols_ = 0;
    token_embd_ = Tensor();
    output_norm_ = Tensor();
    output_ = Tensor();
    rope_freqs_ = Tensor();
    per_layer_tok_embd_ = Tensor();
    per_layer_model_proj_ = Tensor();
    per_layer_proj_norm_ = Tensor();
    kv_buf_ = Buffer();
    weights_buf_ = Buffer();
    kv_.reset();
    kv_bytes_ = 0;
    kv_k_type_ = DType::F16;
    kv_v_type_ = DType::F16;
    weights_.reset();
    work_.reset();
    draft_work_.reset();
    gpu_.reset();
    cpu_.reset();
    backend_name_ = "cpu";
    cfg_ = Gemma4Config{};
    cfg_.bos_token = -1;
    cfg_.eos_token = -1;
    cfg_.eot_token = -1;
}

channel::Status Gemma4Model::load(const channel::LoadConfig& config) {
    unload();

    std::string open_error;
    auto file = GgufFile::open(config.model_path, &open_error);
    if (!file) {
        return error(channel::StatusCode::InvalidArgument, open_error);
    }

    const std::string arch = file->kv_str("general.architecture");
    const bool embedding2 = arch == "gemma-embedding2";
    if (arch != "gemma4" && !embedding2) {
        return error(channel::StatusCode::Unsupported,
                     "只支持 gemma4 / gemma-embedding2 架构，实际: " + arch);
    }
    cfg_.is_embedding2 = embedding2;
    const std::string pre = arch + ".";
    auto ku32 = [&](const char* suffix, uint32_t fallback) {
        return file->kv_u32((pre + suffix).c_str(), fallback);
    };
    auto kf32 = [&](const char* suffix, float fallback) {
        return file->kv_f32((pre + suffix).c_str(), fallback);
    };
    auto kbool = [&](const char* suffix, bool fallback) {
        return file->kv_bool((pre + suffix).c_str(), fallback);
    };
    auto ktype = [&](const char* suffix) {
        return file->kv_type((pre + suffix).c_str());
    };
    auto ki32arr = [&](const char* suffix, std::vector<int32_t>* out) {
        return read_i32_array(*file, (pre + suffix).c_str(), out);
    };
    auto kbarr = [&](const char* suffix, std::vector<bool>* out) {
        return read_bool_array(*file, (pre + suffix).c_str(), out);
    };

    cfg_.n_layers = static_cast<int>(ku32("block_count", 0));
    cfg_.n_embd = static_cast<int>(ku32("embedding_length", 0));
    if (ktype("feed_forward_length") == GGUF_TYPE_ARRAY) {
        // E2B 的混合宽度 MLP 把每层 FFN 宽度写成数组；n_ff 只参与 CPU 工作池估算，取最大值即可。
        std::vector<int32_t> ffns;
        if (!ki32arr("feed_forward_length", &ffns) || ffns.empty()) {
            return error(channel::StatusCode::Internal, "GGUF 缺少 " + pre + "feed_forward_length");
        }
        cfg_.n_ff = *std::max_element(ffns.begin(), ffns.end());
    } else {
        cfg_.n_ff = static_cast<int>(ku32("feed_forward_length", 0));
    }
    cfg_.n_head = static_cast<int>(ku32("attention.head_count", 0));
    cfg_.eps = kf32("attention.layer_norm_rms_epsilon", 1e-6f);
    cfg_.rope_base_full = kf32("rope.freq_base", 1e6f);
    cfg_.rope_base_swa = kf32("rope.freq_base_swa", 10000.0f);
    cfg_.rope_dims_full = static_cast<int>(ku32("rope.dimension_count", 0));
    cfg_.rope_dims_swa = static_cast<int>(
        ku32("rope.dimension_count_swa", static_cast<uint32_t>(cfg_.rope_dims_full)));
    cfg_.n_ctx_train = static_cast<int>(ku32("context_length", 4096));
    cfg_.swa_window = static_cast<int>(ku32("attention.sliding_window", 0));
    cfg_.final_logit_softcap = kf32("final_logit_softcapping", 0.0f);
    cfg_.n_expert = static_cast<int>(ku32("expert_count", 0));
    cfg_.n_embd_per_layer = static_cast<int>(ku32("embedding_length_per_layer_input", 0));
    if (cfg_.n_expert > 0) {
        cfg_.n_expert_used = static_cast<int>(ku32("expert_used_count", 0));
        cfg_.n_ff_exp = static_cast<int>(ku32("expert_feed_forward_length", 0));
        if (cfg_.n_expert_used <= 0 || cfg_.n_expert_used > cfg_.n_expert || cfg_.n_ff_exp <= 0) {
            return error(channel::StatusCode::Internal, "GGUF 的专家超参数不完整");
        }
    }
    if (embedding2) {
        cfg_.out_dim = static_cast<int>(ku32("embedding_length_out", 0));
        if (cfg_.out_dim <= 0) {
            return error(channel::StatusCode::Internal,
                         "GGUF 缺少 " + pre + "embedding_length_out");
        }
    }

    std::vector<int32_t> head_count_kv;
    std::vector<bool> swa_pattern;
    // 小档模型（E4B/E2B）把这两项写成标量，大档写成逐层数组，两种形态都要接。
    if (ktype("attention.head_count_kv") == GGUF_TYPE_ARRAY) {
        if (!ki32arr("attention.head_count_kv", &head_count_kv)) {
            return error(channel::StatusCode::Internal,
                         "GGUF 缺少 " + pre + "attention.head_count_kv");
        }
    } else {
        const uint32_t scalar = ku32("attention.head_count_kv", 0);
        if (scalar == 0) {
            return error(channel::StatusCode::Internal,
                         "GGUF 缺少 " + pre + "attention.head_count_kv");
        }
        head_count_kv.assign(static_cast<size_t>(cfg_.n_layers), static_cast<int32_t>(scalar));
    }
    if (ktype("attention.sliding_window_pattern") == GGUF_TYPE_ARRAY) {
        if (!kbarr("attention.sliding_window_pattern", &swa_pattern)) {
            return error(channel::StatusCode::Internal,
                         "GGUF 缺少 " + pre + "attention.sliding_window_pattern");
        }
    } else {
        const bool scalar = kbool("attention.sliding_window_pattern", false);
        swa_pattern.assign(static_cast<size_t>(cfg_.n_layers), scalar);
    }
    if (cfg_.n_layers <= 0 || cfg_.n_embd <= 0 || cfg_.n_head <= 0 ||
        static_cast<int>(head_count_kv.size()) != cfg_.n_layers ||
        static_cast<int>(swa_pattern.size()) != cfg_.n_layers) {
        return error(channel::StatusCode::Internal, "GGUF 超参数不完整");
    }

    const int head_dim_full = static_cast<int>(ku32("attention.key_length", 0));
    const int head_dim_swa = static_cast<int>(ku32("attention.key_length_swa", head_dim_full));
    if (head_dim_full <= 0 || head_dim_swa <= 0) {
        return error(channel::StatusCode::Internal, "GGUF 缺少注意力头维度");
    }

    cfg_.head_dim.resize(static_cast<size_t>(cfg_.n_layers));
    cfg_.n_head_kv.resize(static_cast<size_t>(cfg_.n_layers));
    cfg_.is_swa.resize(static_cast<size_t>(cfg_.n_layers));
    for (int i = 0; i < cfg_.n_layers; ++i) {
        const bool swa = swa_pattern[static_cast<size_t>(i)];
        cfg_.is_swa[static_cast<size_t>(i)] = swa;
        cfg_.head_dim[static_cast<size_t>(i)] = swa ? head_dim_swa : head_dim_full;
        const int32_t n_kv = head_count_kv[static_cast<size_t>(i)];
        if (n_kv <= 0) {
            return error(channel::StatusCode::Internal, "GGUF 的 KV 头数非法");
        }
        cfg_.n_head_kv[static_cast<size_t>(i)] = n_kv;
    }

    // 共享 KV：只有前 n_kv_layers 层持有 KV，后段层读取供体层的缓存（SWA 取倒数第 2 层、
    // 全注意力取倒数第 1 层），因此这些层没有自己的 K/V 投影与写入。
    const int shared_kv = static_cast<int>(ku32("attention.shared_kv_layers", 0));
    cfg_.n_kv_layers = cfg_.n_layers;
    cfg_.kv_src.resize(static_cast<size_t>(cfg_.n_layers));
    for (int i = 0; i < cfg_.n_layers; ++i) {
        cfg_.kv_src[static_cast<size_t>(i)] = i;
    }
    if (shared_kv > 0 && shared_kv < cfg_.n_layers) {
        cfg_.n_kv_layers = cfg_.n_layers - shared_kv;
        if (cfg_.n_kv_layers < 2) {
            return error(channel::StatusCode::Internal, "共享 KV 层数过多，供体层不足");
        }
        for (int i = cfg_.n_kv_layers; i < cfg_.n_layers; ++i) {
            cfg_.kv_src[static_cast<size_t>(i)] =
                cfg_.n_kv_layers - (cfg_.is_swa[static_cast<size_t>(i)] ? 2 : 1);
        }
    }

    const int want_ctx = config.n_ctx > 0 ? config.n_ctx : kMaxKvContext;
    cfg_.n_ctx = std::min(want_ctx, std::min(cfg_.n_ctx_train, kMaxKvContext));
    cfg_.n_batch = config.n_batch > 0 ? config.n_batch : 2048;

    {
        channel::Status kvst = parse_kv_type(config.kv_k, "kv_k", &kv_k_type_);
        if (!kvst.ok()) {
            return kvst;
        }
        kvst = parse_kv_type(config.kv_v, "kv_v", &kv_v_type_);
        if (!kvst.ok()) {
            return kvst;
        }
        // Q8_0 以 32 个元素为一块，每层 head_dim 都必须整块对齐。
        const bool quant = kv_k_type_ == DType::Q8_0 || kv_v_type_ == DType::Q8_0;
        for (int i = 0; quant && i < cfg_.n_layers; ++i) {
            if (cfg_.head_dim[static_cast<size_t>(i)] % 32 != 0) {
                return error(channel::StatusCode::Unsupported,
                             "Q8_0 KV 要求 head_dim 为 32 的倍数，层 " + std::to_string(i) +
                                 " 实际: " + std::to_string(cfg_.head_dim[static_cast<size_t>(i)]));
            }
        }
    }

    embedding_ = config.embedding;
    pooling_ = config.pooling.empty() ? "mean" : config.pooling;
    normalize_ = config.normalize;
    threads_ = config.threads;

    {
        std::error_code ec;
        const uintmax_t file_size = std::filesystem::file_size(config.model_path, ec);
        const std::string key = config.model_path + "|" +
                                std::to_string(ec ? 0 : file_size) + "|" +
                                std::to_string(cfg_.n_ctx) + "|" +
                                std::to_string(cfg_.n_layers) + "|" +
                                std::to_string(cfg_.n_embd) + "|" + dtype_name(kv_k_type_) + "|" +
                                dtype_name(kv_v_type_);
        char buf[32];
        std::snprintf(buf, sizeof(buf), "%llx",
                      static_cast<unsigned long long>(std::hash<std::string>{}(key)));
        fingerprint_ = buf;
    }

    backend_name_ = config.backend.empty() ? "cpu" : config.backend;
    if (backend_name_ != "cpu") {
        if (backend_name_ != "cuda" && backend_name_ != "auto") {
            return error(channel::StatusCode::Unsupported, "不支持的后端: " + backend_name_);
        }
        gpu_ = SharedBackend::gpu();
        if (!gpu_.valid()) {
            if (backend_name_ == "cuda") {
                return error(channel::StatusCode::Backend, "CUDA 后端不可用");
            }
            backend_name_ = "cpu";
        } else {
            backend_name_ = "cuda";
            cpu_ = SharedBackend::cpu(threads_);
            if (!cpu_.valid()) {
                return error(channel::StatusCode::Backend, "CPU 兜底后端初始化失败");
            }
            sched_ = std::make_unique<Scheduler>();
            // 48 层 + 667 个权重叶节点会超过默认 2048 节点上限，调度器预留更大的节点表。
            if (!sched_->init({gpu_.raw(), cpu_.raw()}, 8192, true)) {
                return error(channel::StatusCode::Backend, "图调度器初始化失败");
            }
        }
    }

    const bool use_gpu = backend_name_ != "cpu";
    size_t weight_bytes = 32ull << 20;
    for (const auto& info : file->tensors()) {
        weight_bytes += info.size + 4096;
    }
    // 专家缩放表（每层 [1, n_expert, cols] F32）也要落在权重上下文里。
    if (cfg_.n_expert > 0) {
        const size_t cols = static_cast<size_t>(std::max(2048, cfg_.n_batch));
        weight_bytes += static_cast<size_t>(cfg_.n_layers) *
                        static_cast<size_t>(cfg_.n_expert) * cols * sizeof(float);
    }
    weights_ = std::make_unique<Context>(weight_bytes, use_gpu);

    struct PendingUpload {
        sn_tensor* tensor = nullptr;
        const void* data = nullptr;
        size_t size = 0;
    };
    std::vector<PendingUpload> pending;

    std::string missing;
    std::string bad_type;
    auto bind = [&](const std::string& name) -> Tensor {
        if (!missing.empty() || !bad_type.empty()) {
            return Tensor();
        }
        const GgufFile::TensorInfo* info = file->find_tensor(name);
        if (info == nullptr) {
            missing = name;
            return Tensor();
        }
        if (!weight_type_allowed(info->type)) {
            bad_type = "张量 " + name + " 的权重类型不受支持: " + dtype_name(info->type);
            return Tensor();
        }
        Tensor t = weights_->create_raw(info->type, info->n_dims, info->ne, name.c_str());
        if (!t.valid()) {
            missing = name;
            return Tensor();
        }
        if (use_gpu) {
            pending.push_back({t.raw(), file->tensor_data(*info), info->size});
        } else {
            std::memcpy(t.data(), file->tensor_data(*info), info->size);
        }
        return t;
    };
    auto bind_optional = [&](const std::string& name) -> Tensor {
        if (!missing.empty() || !bad_type.empty()) {
            return Tensor();
        }
        const GgufFile::TensorInfo* info = file->find_tensor(name);
        if (info == nullptr) {
            return Tensor();
        }
        if (!weight_type_allowed(info->type)) {
            bad_type = "张量 " + name + " 的权重类型不受支持: " + dtype_name(info->type);
            return Tensor();
        }
        Tensor t = weights_->create_raw(info->type, info->n_dims, info->ne, name.c_str());
        if (!t.valid()) {
            missing = name;
            return Tensor();
        }
        if (use_gpu) {
            pending.push_back({t.raw(), file->tensor_data(*info), info->size});
        } else {
            std::memcpy(t.data(), file->tensor_data(*info), info->size);
        }
        return t;
    };

    token_embd_ = bind("token_embd.weight");
    output_norm_ = bind("output_norm.weight");
    rope_freqs_ = bind_optional("rope_freqs.weight");
    if (cfg_.n_embd_per_layer > 0) {
        // EmbeddingGemma 2 没有逐层 token 嵌入表：PLE 只由 token 嵌入经模型投影得到。
        per_layer_tok_embd_ = embedding2 ? Tensor() : bind("per_layer_token_embd.weight");
        per_layer_model_proj_ = bind("per_layer_model_proj.weight");
        per_layer_proj_norm_ = bind("per_layer_proj_norm.weight");
    }
    if (file->find_tensor("output.weight") != nullptr) {
        output_ = bind("output.weight");
    } else {
        output_ = token_embd_;
    }

    layers_.resize(static_cast<size_t>(cfg_.n_layers));
    for (int i = 0; i < cfg_.n_layers && missing.empty() && bad_type.empty(); ++i) {
        Layer& layer = layers_[static_cast<size_t>(i)];
        layer.attn_norm = bind(layer_name(i, "attn_norm.weight"));
        layer.attn_q = bind(layer_name(i, "attn_q.weight"));
        layer.has_kv = i < cfg_.n_kv_layers;
        if (layer.has_kv) {
            layer.attn_k = bind(layer_name(i, "attn_k.weight"));
            layer.attn_v = bind_optional(layer_name(i, "attn_v.weight"));
            layer.has_v = layer.attn_v.valid();
        }
        layer.attn_output = bind(layer_name(i, "attn_output.weight"));
        layer.attn_q_norm = bind(layer_name(i, "attn_q_norm.weight"));
        if (layer.has_kv) {
            layer.attn_k_norm = bind(layer_name(i, "attn_k_norm.weight"));
        }
        if (cfg_.n_embd_per_layer > 0) {
            layer.inp_gate = bind(layer_name(i, "inp_gate.weight"));
            layer.per_layer_proj = bind(layer_name(i, "proj.weight"));
            layer.per_layer_post_norm = bind(layer_name(i, "post_norm.weight"));
        }
        layer.post_attention_norm = bind(layer_name(i, "post_attention_norm.weight"));
        layer.ffn_norm = bind(layer_name(i, "ffn_norm.weight"));
        layer.ffn_gate = bind(layer_name(i, "ffn_gate.weight"));
        layer.ffn_up = bind(layer_name(i, "ffn_up.weight"));
        layer.ffn_down = bind(layer_name(i, "ffn_down.weight"));
        layer.post_ffw_norm = bind(layer_name(i, "post_ffw_norm.weight"));
        layer.layer_output_scale = bind_optional(layer_name(i, "layer_output_scale.weight"));
        if (cfg_.n_expert > 0) {
            layer.ffn_gate_inp = bind_optional(layer_name(i, "ffn_gate_inp.weight"));
            if (layer.ffn_gate_inp.valid()) {
                layer.has_moe = true;
                layer.ffn_gate_inp_s = bind(layer_name(i, "ffn_gate_inp.scale"));
                layer.ffn_pre_norm_2 = bind(layer_name(i, "pre_ffw_norm_2.weight"));
                layer.ffn_post_norm_1 = bind(layer_name(i, "post_ffw_norm_1.weight"));
                layer.ffn_post_norm_2 = bind(layer_name(i, "post_ffw_norm_2.weight"));
                layer.ffn_gate_up_exps = bind_optional(layer_name(i, "ffn_gate_up_exps.weight"));
                if (!layer.ffn_gate_up_exps.valid()) {
                    layer.ffn_gate_exps = bind(layer_name(i, "ffn_gate_exps.weight"));
                    layer.ffn_up_exps = bind(layer_name(i, "ffn_up_exps.weight"));
                }
                layer.ffn_down_exps = bind(layer_name(i, "ffn_down_exps.weight"));
                layer.ffn_down_exps_s = bind_optional(layer_name(i, "ffn_down_exps.scale"));
            }
        }
    }
    if (!bad_type.empty()) {
        return error(channel::StatusCode::Unsupported, bad_type);
    }
    if (!missing.empty()) {
        return error(channel::StatusCode::Internal, "GGUF 缺少张量: " + missing);
    }
    if (!token_embd_.valid() || !output_norm_.valid()) {
        return error(channel::StatusCode::Internal, "GGUF 缺少 token_embd/output_norm");
    }
    cfg_.n_vocab = static_cast<int>(token_embd_.ne(1));
    if (embedding2) {
        const GgufFile::TensorInfo* out_info = file->find_tensor("output.weight");
        if (out_info == nullptr) {
            return error(channel::StatusCode::Internal, "EmbeddingGemma 2 缺少 output.weight");
        }
        std::string decode_error;
        if (!decode_output_matrix(*file, *out_info, cfg_.n_embd, cfg_.out_dim,
                                  &embed2_proj_host_, &decode_error)) {
            return error(channel::StatusCode::Unsupported, decode_error);
        }
    }

    // 专家缩放表：把 [n_expert] 的 ffn_down_exps.scale 展开成 [1, n_expert, cols] 常量表。
    // get_rows 要求表的 ne[2] 与 ids 的 ne[1] 一致，只能按「列 = token 位」预先展开。
    if (cfg_.n_expert > 0) {
        const int cols = std::max(2048, cfg_.n_batch);
        moe_scale_cols_ = cols;
        moe_scale_host_.assign(layers_.size(), std::vector<float>());
        for (size_t li = 0; li < layers_.size(); ++li) {
            Layer& layer = layers_[li];
            if (!layer.ffn_down_exps_s.valid()) {
                continue;
            }
            const auto* info = file->find_tensor(layer_name(static_cast<int>(li), "ffn_down_exps.scale"));
            if (info == nullptr) {
                continue;
            }
            const float* src = static_cast<const float*>(file->tensor_data(*info));
            std::vector<float>& host = moe_scale_host_[li];
            host.resize(static_cast<size_t>(cols) * static_cast<size_t>(cfg_.n_expert));
            for (int c = 0; c < cols; ++c) {
                std::memcpy(host.data() + static_cast<size_t>(c) * cfg_.n_expert, src,
                            sizeof(float) * static_cast<size_t>(cfg_.n_expert));
            }
            layer.ffn_scale_table =
                weights_->create_3d(DType::F32, 1, cfg_.n_expert, cols, "moe_scale_table");
            if (!layer.ffn_scale_table.valid()) {
                return error(channel::StatusCode::Backend, "专家缩放表分配失败");
            }
            const size_t bytes = sizeof(float) * host.size();
            if (use_gpu) {
                pending.push_back({layer.ffn_scale_table.raw(), host.data(), bytes});
            } else {
                std::memcpy(layer.ffn_scale_table.data(), host.data(), bytes);
            }
        }
    }

    if (use_gpu) {
        weights_buf_ = gpu_.alloc_tensors(*weights_);
        if (!weights_buf_.valid()) {
            return error(channel::StatusCode::Backend, "权重显存分配失败");
        }
        weights_buf_.set_usage(SN_BACKEND_BUFFER_USAGE_WEIGHTS);
        for (const PendingUpload& item : pending) {
            Tensor(item.tensor).upload(item.data, 0, item.size);
        }
    }

    {
        std::string tokenizer_error;
        tokenizer_ = BpeTokenizer::load(*file, &tokenizer_error);
        if (!tokenizer_) {
            return error(channel::StatusCode::Internal, "加载分词器失败: " + tokenizer_error);
        }
        if (tokenizer_->config().eos >= 0) {
            cfg_.eos_token = tokenizer_->config().eos;
        }
        if (tokenizer_->config().bos >= 0) {
            cfg_.bos_token = tokenizer_->config().bos;
        }
        if (!tokenizer_->config().chat_template.empty()) {
            chat_template_ = ChatTemplate::parse(tokenizer_->config().chat_template,
                                                 &chat_template_error_);
        }
        media_begin_token_ = tokenizer_->token_id("<|image>");
        media_end_token_ = tokenizer_->token_id("<image|>");
    }
    // Gemma4 的回合结束标记 <turn|> 是 EOG 之一，生成时必须停止；
    // tokenizer.ggml.eos_token_id 只是 <eos>，单靠它会一直续写下一回合。
    const uint32_t eot = file->kv_u32("tokenizer.ggml.eot_token_id", UINT32_MAX);
    if (eot != UINT32_MAX) {
        cfg_.eot_token = static_cast<int32_t>(eot);
    }

    // KV cache：只有前 n_kv_layers 层持有（共享 KV 档里后段层复用供体层的缓存）。
    size_t kv_bytes = 32ull << 20;
    for (int i = 0; i < cfg_.n_kv_layers; ++i) {
        const int hd = cfg_.head_dim[static_cast<size_t>(i)];
        const int nkv = cfg_.n_head_kv[static_cast<size_t>(i)];
        kv_bytes += (dtype_row_size(kv_k_type_, hd) +
                     dtype_row_size(kv_v_type_, hd)) *
                    static_cast<size_t>(nkv) * static_cast<size_t>(cfg_.n_ctx);
    }
    kv_ = std::make_unique<Context>(kv_bytes, use_gpu);
    k_caches_.reserve(static_cast<size_t>(cfg_.n_kv_layers));
    v_caches_.reserve(static_cast<size_t>(cfg_.n_kv_layers));
    for (int i = 0; i < cfg_.n_kv_layers; ++i) {
        const int hd = cfg_.head_dim[static_cast<size_t>(i)];
        const int nkv = cfg_.n_head_kv[static_cast<size_t>(i)];
        k_caches_.push_back(kv_->create_3d(kv_k_type_, hd, nkv, cfg_.n_ctx, "k_cache"));
        v_caches_.push_back(kv_->create_3d(kv_v_type_, hd, nkv, cfg_.n_ctx, "v_cache"));
    }
    kv_bytes_ = 0;
    for (int i = 0; i < cfg_.n_kv_layers; ++i) {
        kv_bytes_ += k_caches_[static_cast<size_t>(i)].bytes() +
                     v_caches_[static_cast<size_t>(i)].bytes();
    }
    if (use_gpu) {
        kv_buf_ = gpu_.alloc_tensors(*kv_);
        if (!kv_buf_.valid()) {
            return error(channel::StatusCode::Backend, "KV 显存分配失败");
        }
        kv_buf_.clear();

        Context measure(64ull << 20, /*no_alloc=*/true);
        Graph measure_graph(measure, kMaxGraphNodes);
        // 图像块按非因果批次一次前向，最大 1120 个 patch，预留缓冲按该上限。
        const int measure_tokens = std::max(kPrefillChunk, 1120);
        auto mtok = measure.create_1d(DType::I32, measure_tokens, "tokens");
        auto mpos = measure.create_1d(DType::I32, measure_tokens, "pos");
        auto mmask_full = measure.create_2d(DType::F16, cfg_.n_ctx, measure_tokens, "mask_full");
        auto mmask_swa = measure.create_2d(DType::F16, cfg_.n_ctx, measure_tokens, "mask_swa");
        auto mkv_idx = measure.create_1d(DType::I64, measure_tokens, "kv_idx");
        std::vector<Tensor> mwrites;
        Tensor mfinal = build_forward(measure, mtok, mpos, mmask_full, mmask_swa, mkv_idx,
                                      measure_tokens, cfg_.n_ctx, 0, nullptr, nullptr, &mwrites);
        Tensor mlast = op::view_2d(measure, mfinal, cfg_.n_embd, 1, mfinal.nb(1),
                                   static_cast<size_t>(measure_tokens - 1) * mfinal.nb(1), "last");
        mwrites.push_back(op::matmul(measure, output_, mlast, "logits"));
        if (!measure_graph.build(mwrites) || !sched_->reserve(measure_graph.raw())) {
            return error(channel::StatusCode::Backend, "CUDA 计算缓冲预留失败");
        }
        sched_reserved_ = true;
    } else {
        for (Tensor& t : k_caches_) {
            std::memset(t.data(), 0, t.bytes());
        }
        for (Tensor& t : v_caches_) {
            std::memset(t.data(), 0, t.bytes());
        }
    }

    if (!config.mmproj_path.empty()) {
        vision_ = std::make_unique<Gemma4VisionEncoder>();
        if (embedding2) {
            vision_->set_embedding_gemma2(true);
        }
        const channel::Status vst = vision_->load(config.mmproj_path, backend_name_, threads_);
        if (!vst.ok()) {
            vision_.reset();
            return vst;
        }
    }
    if (!config.reverse_path.empty()) {
        std::string reverse_error;
        auto reverse_file = GgufFile::open(config.reverse_path, &reverse_error);
        if (!reverse_file) {
            return error(channel::StatusCode::InvalidArgument,
                         "反向概念模块: " + reverse_error);
        }
        concept_reverse_ = std::make_unique<Qwen35ConceptReverse>();
        const channel::Status rst =
            concept_reverse_->load_from_file(reverse_file.get(), cfg_.out_dim);
        if (!rst.ok()) {
            concept_reverse_.reset();
            return rst;
        }
    }
    // 0 表示沿用原生默认值 2（见 Go 侧 config）；负数表示关闭投机解码。
    spec_draft_max_ = config.spec_draft_max == 0 ? 2 : std::max(0, config.spec_draft_max);
    if (!config.draft_path.empty()) {
        const channel::Status dst = load_draft(config.draft_path);
        if (!dst.ok()) {
            return dst;
        }
    }
    return channel::Status::success();
}

channel::Status Gemma4Model::load_draft(const std::string& path) {
    std::string open_error;
    auto file = GgufFile::open(path, &open_error);
    if (!file) {
        return error(channel::StatusCode::InvalidArgument, "草稿模型: " + open_error);
    }
    const std::string arch = file->kv_str("general.architecture");
    if (arch != "gemma4-assistant") {
        return error(channel::StatusCode::Unsupported,
                     "草稿模型架构不是 gemma4-assistant: " + arch);
    }

    dcfg_.n_layers = static_cast<int>(file->kv_u32("gemma4-assistant.block_count", 0));
    dcfg_.n_embd = static_cast<int>(file->kv_u32("gemma4-assistant.embedding_length", 0));
    dcfg_.n_ff = static_cast<int>(file->kv_u32("gemma4-assistant.feed_forward_length", 0));
    dcfg_.n_head = static_cast<int>(file->kv_u32("gemma4-assistant.attention.head_count", 0));
    dcfg_.n_ctx_train =
        static_cast<int>(file->kv_u32("gemma4-assistant.context_length", 4096));
    dcfg_.out_dim = static_cast<int>(file->kv_u32("gemma4-assistant.embedding_length_out", 0));
    dcfg_.eps = file->kv_f32("gemma4-assistant.attention.layer_norm_rms_epsilon", 1e-6f);
    dcfg_.rope_base_full = file->kv_f32("gemma4-assistant.rope.freq_base", 1e6f);
    dcfg_.rope_base_swa = file->kv_f32("gemma4-assistant.rope.freq_base_swa", 10000.0f);
    dcfg_.rope_dims_full = static_cast<int>(
        file->kv_u32("gemma4-assistant.rope.dimension_count", 0));
    dcfg_.rope_dims_swa = static_cast<int>(file->kv_u32(
        "gemma4-assistant.rope.dimension_count_swa",
        static_cast<uint32_t>(dcfg_.rope_dims_full)));
    dcfg_.swa_window =
        static_cast<int>(file->kv_u32("gemma4-assistant.attention.sliding_window", 0));

    std::vector<int32_t> head_count_kv;
    std::vector<bool> swa_pattern;
    // 小档模型（E4B/E2B）的草稿头把这两项写成标量，大档写成逐层数组，两种形态都要接。
    if (file->kv_type("gemma4-assistant.attention.head_count_kv") == GGUF_TYPE_ARRAY) {
        if (!read_i32_array(*file, "gemma4-assistant.attention.head_count_kv", &head_count_kv)) {
            return error(channel::StatusCode::Internal,
                         "草稿模型缺少 gemma4-assistant.attention.head_count_kv");
        }
    } else {
        const uint32_t scalar = file->kv_u32("gemma4-assistant.attention.head_count_kv", 0);
        if (scalar == 0) {
            return error(channel::StatusCode::Internal,
                         "草稿模型缺少 gemma4-assistant.attention.head_count_kv");
        }
        head_count_kv.assign(static_cast<size_t>(dcfg_.n_layers), static_cast<int32_t>(scalar));
    }
    if (file->kv_type("gemma4-assistant.attention.sliding_window_pattern") == GGUF_TYPE_ARRAY) {
        if (!read_bool_array(*file, "gemma4-assistant.attention.sliding_window_pattern",
                             &swa_pattern)) {
            return error(channel::StatusCode::Internal,
                         "草稿模型缺少 gemma4-assistant.attention.sliding_window_pattern");
        }
    } else {
        const bool scalar =
            file->kv_bool("gemma4-assistant.attention.sliding_window_pattern", false);
        swa_pattern.assign(static_cast<size_t>(dcfg_.n_layers), scalar);
    }
    if (dcfg_.n_layers <= 0 || dcfg_.n_embd <= 0 || dcfg_.n_head <= 0 ||
        static_cast<int>(head_count_kv.size()) != dcfg_.n_layers ||
        static_cast<int>(swa_pattern.size()) != dcfg_.n_layers) {
        return error(channel::StatusCode::Internal, "草稿模型超参数不完整");
    }
    if (dcfg_.out_dim != cfg_.n_embd) {
        return error(channel::StatusCode::Internal,
                     "草稿模型输出维度与主模型隐藏维度不一致");
    }
    if (cfg_.n_kv_layers < 2) {
        return error(channel::StatusCode::Internal, "主模型 KV 供体层不足，无法共享 MTP 的 KV");
    }

    const int head_dim_full =
        static_cast<int>(file->kv_u32("gemma4-assistant.attention.key_length", 0));
    const int head_dim_swa = static_cast<int>(
        file->kv_u32("gemma4-assistant.attention.key_length_swa", head_dim_full));
    if (head_dim_full <= 0 || head_dim_swa <= 0) {
        return error(channel::StatusCode::Internal, "草稿模型缺少注意力头维度");
    }
    dcfg_.head_dim.resize(static_cast<size_t>(dcfg_.n_layers));
    dcfg_.n_head_kv.resize(static_cast<size_t>(dcfg_.n_layers));
    dcfg_.is_swa.resize(static_cast<size_t>(dcfg_.n_layers));
    for (int i = 0; i < dcfg_.n_layers; ++i) {
        const bool swa = swa_pattern[static_cast<size_t>(i)];
        dcfg_.is_swa[static_cast<size_t>(i)] = swa;
        dcfg_.head_dim[static_cast<size_t>(i)] = swa ? head_dim_swa : head_dim_full;
        const int32_t n_kv = head_count_kv[static_cast<size_t>(i)];
        if (n_kv <= 0) {
            return error(channel::StatusCode::Internal, "草稿模型 KV 头数非法");
        }
        dcfg_.n_head_kv[static_cast<size_t>(i)] = n_kv;
    }

    const bool use_gpu = backend_name_ != "cpu";
    size_t weight_bytes = 8ull << 20;
    for (const auto& info : file->tensors()) {
        weight_bytes += info.size + 4096;
    }
    draft_weights_ = std::make_unique<Context>(weight_bytes, use_gpu);

    struct PendingUpload {
        sn_tensor* tensor = nullptr;
        const void* data = nullptr;
        size_t size = 0;
    };
    std::vector<PendingUpload> pending;
    std::string missing;
    std::string bad_type;

    auto bind = [&](const std::string& name) -> Tensor {
        if (!missing.empty() || !bad_type.empty()) {
            return Tensor();
        }
        const GgufFile::TensorInfo* info = file->find_tensor(name);
        if (info == nullptr) {
            missing = name;
            return Tensor();
        }
        if (!weight_type_allowed(info->type)) {
            bad_type = "张量 " + name + " 的权重类型不受支持: " + dtype_name(info->type);
            return Tensor();
        }
        Tensor t = draft_weights_->create_raw(info->type, info->n_dims, info->ne, name.c_str());
        if (!t.valid()) {
            missing = name;
            return Tensor();
        }
        if (use_gpu) {
            pending.push_back({t.raw(), file->tensor_data(*info), info->size});
        } else {
            std::memcpy(t.data(), file->tensor_data(*info), info->size);
        }
        return t;
    };

    draft_tok_embd_ = bind("token_embd.weight");
    draft_norm_ = bind("output_norm.weight");
    draft_pre_ = bind("nextn.pre_projection.weight");
    draft_post_ = bind("nextn.post_projection.weight");
    draft_layers_.resize(static_cast<size_t>(dcfg_.n_layers));
    for (int i = 0; i < dcfg_.n_layers && missing.empty() && bad_type.empty(); ++i) {
        DraftLayer& layer = draft_layers_[static_cast<size_t>(i)];
        layer.attn_norm = bind(layer_name(i, "attn_norm.weight"));
        layer.attn_q = bind(layer_name(i, "attn_q.weight"));
        layer.attn_output = bind(layer_name(i, "attn_output.weight"));
        layer.attn_q_norm = bind(layer_name(i, "attn_q_norm.weight"));
        layer.post_attention_norm = bind(layer_name(i, "post_attention_norm.weight"));
        layer.ffn_norm = bind(layer_name(i, "ffn_norm.weight"));
        layer.ffn_gate = bind(layer_name(i, "ffn_gate.weight"));
        layer.ffn_up = bind(layer_name(i, "ffn_up.weight"));
        layer.ffn_down = bind(layer_name(i, "ffn_down.weight"));
        layer.post_ffw_norm = bind(layer_name(i, "post_ffw_norm.weight"));
        layer.layer_output_scale = bind(layer_name(i, "layer_output_scale.weight"));
        if (!dcfg_.is_swa[static_cast<size_t>(i)]) {
            // 草稿模型的 rope_freqs 是根级张量（与主模型一致），不带 blk 前缀。
            layer.rope_freqs = bind("rope_freqs.weight");
        }
    }
    if (!bad_type.empty()) {
        return error(channel::StatusCode::Unsupported, bad_type);
    }
    if (!missing.empty()) {
        return error(channel::StatusCode::Internal, "草稿模型缺少张量: " + missing);
    }
    if (!draft_tok_embd_.valid() || !draft_norm_.valid() || !draft_pre_.valid() ||
        !draft_post_.valid()) {
        return error(channel::StatusCode::Internal, "草稿模型缺少投影或归一化权重");
    }
    dcfg_.n_vocab = static_cast<int>(draft_tok_embd_.ne(1));
    if (dcfg_.n_vocab != cfg_.n_vocab) {
        return error(channel::StatusCode::Internal, "草稿模型词表与主模型不一致");
    }
    if (draft_pre_.ne(0) != 2 * dcfg_.out_dim || draft_pre_.ne(1) != dcfg_.n_embd ||
        draft_post_.ne(0) != dcfg_.n_embd || draft_post_.ne(1) != dcfg_.out_dim) {
        return error(channel::StatusCode::Internal, "草稿模型 nextn 投影维度不匹配");
    }

    if (use_gpu) {
        draft_weights_buf_ = gpu_.alloc_tensors(*draft_weights_);
        if (!draft_weights_buf_.valid()) {
            return error(channel::StatusCode::Backend, "草稿模型显存分配失败");
        }
        draft_weights_buf_.set_usage(SN_BACKEND_BUFFER_USAGE_WEIGHTS);
        for (const PendingUpload& item : pending) {
            Tensor(item.tensor).upload(item.data, 0, item.size);
        }
    }
    draft_loaded_ = true;
    return channel::Status::success();
}

int Gemma4Model::draft_shared_layer(int layer) const {
    // Gemma4 assistant 的层共享规则：SWA 层读取主模型最后一个 SWA 供体层的缓存，
    // 全注意力层读取最后一个全注意力供体层的缓存。
    // k_caches_ 只按供体层（前 n_kv_layers 层）分配，共享 KV 的模型不能用 cfg_.n_layers 下标。
    return dcfg_.is_swa[static_cast<size_t>(layer)] ? cfg_.n_kv_layers - 2
                                                     : cfg_.n_kv_layers - 1;
}

channel::Status Gemma4Model::draft_step(int32_t token, const float* h_in, int pos, int kv_len,
                                        std::vector<float>* logits,
                                        std::vector<float>* h_next) {
    if (!draft_loaded_ || draft_layers_.empty()) {
        return error(channel::StatusCode::NotLoaded, "MTP 草稿头未加载");
    }
    if (h_in == nullptr || logits == nullptr || h_next == nullptr) {
        return error(channel::StatusCode::InvalidArgument, "草稿输入输出为空");
    }
    if (pos < 0 || kv_len != pos || kv_len > cfg_.n_ctx) {
        return error(channel::StatusCode::InvalidArgument, "草稿位置越界");
    }
    if (kv_len <= 0) {
        return error(channel::StatusCode::InvalidArgument, "草稿共享 KV 为空");
    }

    const bool use_gpu = backend_name_ != "cpu";
    const int d = dcfg_.n_embd;
    const int out_dim = dcfg_.out_dim;
    size_t work_bytes = 64ull << 20;
    if (use_gpu) {
        work_bytes = 16ull << 20;
    }
    if (!draft_work_ || draft_work_->size() < work_bytes) {
        draft_work_ = std::make_unique<Context>(work_bytes, use_gpu);
    } else {
        draft_work_->reset();
    }
    Context& ctx = *draft_work_;
    Graph graph(ctx, kMaxGraphNodes);

    auto tok = ctx.create_1d(DType::I32, 1, "draft_token");
    auto pos_t = ctx.create_1d(DType::I32, 1, "draft_pos");
    auto mask_full = ctx.create_2d(DType::F16, kv_len, 1, "draft_mask_full");
    auto mask_swa = ctx.create_2d(DType::F16, kv_len, 1, "draft_mask_swa");
    auto h_t = ctx.create_2d(DType::F32, out_dim, 1, "draft_h");

    std::vector<sn_fp16_t> mask_full_host =
        MaskHost::build(1, kv_len, [](int, int) { return true; });
    std::vector<sn_fp16_t> mask_swa_host = MaskHost::build(
        1, kv_len,
        [&](int, int kv) { return dcfg_.swa_window <= 0 || (pos - kv) < dcfg_.swa_window; });

    Tensor x = op::get_rows(ctx, token_embd_, tok, "draft_embd");
    x = op::scale(ctx, x, std::sqrt(static_cast<float>(out_dim)), "draft_embd_scaled");
    Tensor xh = op::concat(ctx, x, h_t, "draft_xh");
    Tensor cur = op::matmul(ctx, draft_pre_, xh, "draft_pre");

    for (int il = 0; il < dcfg_.n_layers; ++il) {
        const DraftLayer& layer = draft_layers_[static_cast<size_t>(il)];
        const int hd = dcfg_.head_dim[static_cast<size_t>(il)];
        const int nkv = dcfg_.n_head_kv[static_cast<size_t>(il)];
        const bool swa = dcfg_.is_swa[static_cast<size_t>(il)];

        const Tensor inp = cur;
        Tensor xn = op::mul(ctx, op::rms_norm(ctx, cur, dcfg_.eps), layer.attn_norm,
                            "draft_attn_norm");
        Tensor q = op::matmul(ctx, layer.attn_q, xn, "draft_q");
        q = op::reshape_3d(ctx, q, hd, dcfg_.n_head, 1, "draft_q3");
        q = op::mul(ctx, op::rms_norm(ctx, q, dcfg_.eps), layer.attn_q_norm, "draft_q_norm");

        op::RopeConfig rope;
        rope.n_dims = swa ? dcfg_.rope_dims_swa : dcfg_.rope_dims_full;
        rope.type = op::RopeType::NeoX;
        rope.n_ctx_orig = dcfg_.n_ctx_train;
        rope.freq_base = swa ? dcfg_.rope_base_swa : dcfg_.rope_base_full;
        if (!swa) {
            rope.factors = layer.rope_freqs;
        }
        q = op::rope(ctx, q, pos_t, rope, "draft_q_rope");

        const int shared = draft_shared_layer(il);
        const Tensor& k_cache = k_caches_[static_cast<size_t>(shared)];
        const Tensor& v_cache = v_caches_[static_cast<size_t>(shared)];
        Tensor k_all = op::view_3d(ctx, k_cache, hd, nkv, kv_len, k_cache.nb(1), k_cache.nb(2),
                                   0, "draft_k");
        Tensor v_all = op::view_3d(ctx, v_cache, hd, nkv, kv_len, v_cache.nb(1), v_cache.nb(2),
                                   0, "draft_v");
        Tensor qp = op::permute(ctx, q, 0, 2, 1, 3, "draft_q_perm");
        Tensor kp = op::permute(ctx, k_all, 0, 2, 1, 3, "draft_k_perm");
        Tensor vp = op::permute(ctx, v_all, 0, 2, 1, 3, "draft_v_perm");
        Tensor attn = op::flash_attn_ext(ctx, qp, kp, vp, swa ? mask_swa : mask_full, 1.0f, 0.0f,
                                         0.0f, "draft_attn");
        attn = op::reshape_2d(ctx, attn, hd * dcfg_.n_head, 1, "draft_attn2d");
        Tensor proj = op::matmul(ctx, layer.attn_output, attn, "draft_attn_out");
        proj = op::mul(ctx, op::rms_norm(ctx, proj, dcfg_.eps), layer.post_attention_norm,
                       "draft_attn_post_norm");
        Tensor attn_out = op::add(ctx, inp, proj, "draft_attn_residual");

        Tensor xn2 = op::mul(ctx, op::rms_norm(ctx, attn_out, dcfg_.eps), layer.ffn_norm,
                             "draft_ffn_norm");
        Tensor gate = op::matmul(ctx, layer.ffn_gate, xn2, "draft_ffn_gate");
        Tensor up = op::matmul(ctx, layer.ffn_up, xn2, "draft_ffn_up");
        Tensor act = op::mul(ctx, op::gelu(ctx, gate), up, "draft_ffn_act");
        Tensor down = op::matmul(ctx, layer.ffn_down, act, "draft_ffn_down");
        down = op::mul(ctx, op::rms_norm(ctx, down, dcfg_.eps), layer.post_ffw_norm,
                       "draft_ffn_post_norm");
        cur = op::add(ctx, attn_out, down, "draft_ffn_residual");
        if (layer.layer_output_scale.valid()) {
            cur = op::mul(ctx, cur, layer.layer_output_scale, "draft_layer_scaled");
        }
    }

    cur = op::mul(ctx, op::rms_norm(ctx, cur, dcfg_.eps), draft_norm_, "draft_out_norm");
    Tensor lg = op::matmul(ctx, draft_tok_embd_, cur, "draft_logits");
    Tensor hn = op::matmul(ctx, draft_post_, cur, "draft_hnext");

    logits->resize(static_cast<size_t>(dcfg_.n_vocab));
    h_next->resize(static_cast<size_t>(out_dim));

    if (!use_gpu) {
        std::memcpy(tok.data(), &token, sizeof(int32_t));
        const int32_t pos_host = pos;
        std::memcpy(pos_t.data(), &pos_host, sizeof(int32_t));
        std::memcpy(mask_full.data(), mask_full_host.data(),
                    sizeof(sn_fp16_t) * mask_full_host.size());
        std::memcpy(mask_swa.data(), mask_swa_host.data(),
                    sizeof(sn_fp16_t) * mask_swa_host.size());
        std::memcpy(h_t.data(), h_in, sizeof(float) * static_cast<size_t>(out_dim));
        if (!graph.compute({lg, hn}, threads_)) {
            return error(channel::StatusCode::Backend, "草稿前向计算失败");
        }
        std::memcpy(logits->data(), lg.data(), sizeof(float) * logits->size());
        std::memcpy(h_next->data(), hn.data(), sizeof(float) * h_next->size());
        return channel::Status::success();
    }

    if (!sched_reserved_) {
        return error(channel::StatusCode::Backend, "CUDA 计算缓冲未预留");
    }
    if (!graph.build({lg, hn})) {
        return error(channel::StatusCode::Backend, "草稿前向图构建失败");
    }
    sched_->reset();
    if (!sched_->alloc(graph.raw())) {
        return error(channel::StatusCode::Backend, "草稿 CUDA 图分配失败");
    }
    const int32_t pos_host = pos;
    tok.upload(&token, 0, sizeof(int32_t));
    pos_t.upload(&pos_host, 0, sizeof(int32_t));
    mask_full.upload(mask_full_host.data(), 0,
                            sizeof(sn_fp16_t) * mask_full_host.size());
    mask_swa.upload(mask_swa_host.data(), 0,
                            sizeof(sn_fp16_t) * mask_swa_host.size());
    h_t.upload(h_in, 0, sizeof(float) * static_cast<size_t>(out_dim));
    if (!sched_->compute(graph.raw())) {
        return error(channel::StatusCode::Backend, "草稿前向计算失败");
    }
    lg.download(logits->data(), 0, sizeof(float) * logits->size());
    hn.download(h_next->data(), 0, sizeof(float) * h_next->size());
    return channel::Status::success();
}

channel::Status Gemma4Model::tokenize(const std::string& text, std::vector<int32_t>* out) {
    return tokenize_ex(text, false, true, out);
}

channel::Status Gemma4Model::tokenize_ex(const std::string& text, bool add_special,
                                         bool parse_special, std::vector<int32_t>* out) {
    if (!tokenizer_) {
        return error(channel::StatusCode::NotLoaded, "分词器未加载");
    }
    if (out == nullptr) {
        return error(channel::StatusCode::InvalidArgument, "分词输出为空");
    }
    tokenizer_->tokenize(text, add_special, parse_special, out);
    return channel::Status::success();
}

channel::Status Gemma4Model::encode_image(const channel::ImageInput& image,
                                          channel::MediaEmbedding* out) {
    if (vision_ == nullptr) {
        return error(channel::StatusCode::Unsupported, "模型未装载视觉投影（mmproj）");
    }
    if (out == nullptr) {
        return error(channel::StatusCode::InvalidArgument, "图像输出指针为空");
    }
    if (image.rgb == nullptr || image.width <= 0 || image.height <= 0) {
        return error(channel::StatusCode::InvalidArgument, "图像像素为空");
    }
    const channel::Status st = vision_->encode_image(image.rgb, image.width, image.height,
                                                     &out->values, &out->n_tokens);
    if (st.ok()) {
        // Gemma4 的文本位置按 token 序号递增，不使用二维网格。
        out->grid_w = 0;
        out->grid_h = 0;
    }
    return st;
}

channel::Status Gemma4Model::media_tokens(channel::MediaTokens* out) const {
    if (out == nullptr) {
        return error(channel::StatusCode::InvalidArgument, "图像 token 输出为空");
    }
    if (media_begin_token_ < 0 || media_end_token_ < 0) {
        return error(channel::StatusCode::Unsupported, "词表缺少图像边界 token");
    }
    out->begin = media_begin_token_;
    out->end = media_end_token_;
    out->placeholder = 0;
    return channel::Status::success();
}

// build_ffn Gemma4 的 FFN：dense 层是单路 MLP；专家层把 dense 分支当共享专家，
// 与「128 选 8」的专家分支并行相加后再统一走 post_ffw_norm。
Tensor Gemma4Model::build_ffn(Context& ctx, const Layer& layer, const Tensor& attn_out, int T) {
    Tensor xn = op::mul(ctx, op::rms_norm(ctx, attn_out, cfg_.eps), layer.ffn_norm, "ffn_norm");
    Tensor gate = op::matmul(ctx, layer.ffn_gate, xn, "ffn_gate");
    Tensor up = op::matmul(ctx, layer.ffn_up, xn, "ffn_up");
    Tensor act = op::mul(ctx, op::gelu(ctx, gate), up, "ffn_act");
    Tensor mlp = op::matmul(ctx, layer.ffn_down, act, "ffn_down");
    if (!layer.has_moe) {
        return mlp;
    }
    mlp = op::mul(ctx, op::rms_norm(ctx, mlp, cfg_.eps), layer.ffn_post_norm_1, "ffn_mlp_norm");

    const int64_t n_embd = cfg_.n_embd;
    const int64_t n_expert = cfg_.n_expert;
    const int64_t n_used = cfg_.n_expert_used;
    const int64_t n_ff = cfg_.n_ff_exp;

    // 路由输入与专家分支的归一化输入不同：路由读 rms(attn_out) * 1/sqrt(n_embd) * gate_inp_s。
    Tensor router = op::rms_norm(ctx, attn_out, cfg_.eps, "moe_router_norm");
    router = op::scale(ctx, router, 1.0f / std::sqrt(static_cast<float>(n_embd)),
                       "moe_router_scale");
    router = op::mul(ctx, router, layer.ffn_gate_inp_s, "moe_router_gate");
    Tensor logits = op::matmul(ctx, layer.ffn_gate_inp, router, "moe_logits");  // [n_expert, T]
    Tensor probs = op::softmax(ctx, logits, "moe_probs");
    Tensor selected = op::top_k(ctx, probs, cfg_.n_expert_used, "moe_topk");
    Tensor probs3 = op::reshape_3d(ctx, probs, 1, n_expert, T, "moe_probs3");
    Tensor weights = op::get_rows(ctx, probs3, selected, "moe_weights");
    Tensor w2 = op::reshape_2d(ctx, weights, n_used, T, "moe_weights2");
    Tensor wsum = op::sum_rows(ctx, w2, "moe_weights_sum");
    wsum = op::clamp(ctx, wsum, 6.103515625e-5f, std::numeric_limits<float>::infinity(),
                     "moe_weights_sum_clamp");
    w2 = op::div(ctx, w2, wsum, "moe_weights_norm");
    weights = op::reshape_3d(ctx, w2, 1, n_used, T, "moe_weights3");
    // Q5_1 专家权重带逐专家外部缩放：折算进路由权重（等价于按专家缩放 down 的输出）。
    if (layer.ffn_scale_table.valid() && T <= moe_scale_cols_) {
        Tensor table = op::view_3d(ctx, layer.ffn_scale_table, 1, n_expert, T,
                                   layer.ffn_scale_table.nb(1), layer.ffn_scale_table.nb(2), 0,
                                   "moe_scale_view");
        Tensor es = op::get_rows(ctx, table, selected, "moe_expert_scale");
        weights = op::mul(ctx, weights, es, "moe_weights_scaled");
    }

    Tensor xe = op::mul(ctx, op::rms_norm(ctx, attn_out, cfg_.eps), layer.ffn_pre_norm_2,
                        "moe_norm_in");
    Tensor xr = op::reshape_3d(ctx, xe, n_embd, 1, T, "moe_cur");

    // 26B-A4B 把 gate/up 融合成一张 [n_embd, 2*n_ff_exp, n_expert]，按列切成两份视图。
    Tensor gate_w = layer.ffn_gate_exps;
    Tensor up_w = layer.ffn_up_exps;
    if (layer.ffn_gate_up_exps.valid()) {
        const Tensor& fused = layer.ffn_gate_up_exps;
        gate_w = op::view_3d(ctx, fused, n_embd, n_ff, n_expert, fused.nb(1), fused.nb(2), 0,
                             "moe_gate_fused");
        up_w = op::view_3d(ctx, fused, n_embd, n_ff, n_expert, fused.nb(1), fused.nb(2),
                           static_cast<size_t>(n_ff) * fused.nb(1), "moe_up_fused");
    }
    Tensor eg = op::mul_mat_id(ctx, gate_w, xr, selected, "moe_gate_out");
    Tensor eu = op::mul_mat_id(ctx, up_w, xr, selected, "moe_up_out");
    Tensor eact = op::mul(ctx, op::gelu(ctx, eg), eu, "moe_act");
    Tensor experts = op::mul_mat_id(ctx, layer.ffn_down_exps, eact, selected, "moe_down");
    experts = op::mul(ctx, experts, weights, "moe_weighted");  // [n_embd, k, T]

    Tensor merged = op::view_2d(ctx, experts, n_embd, T, experts.nb(2), 0, "moe_exp0");
    for (int64_t i = 1; i < n_used; ++i) {
        Tensor part = op::view_2d(ctx, experts, n_embd, T, experts.nb(2),
                                  static_cast<size_t>(i) * experts.nb(1), "moe_exp");
        merged = op::add(ctx, merged, part, "moe_sum");
    }
    merged = op::mul(ctx, op::rms_norm(ctx, merged, cfg_.eps), layer.ffn_post_norm_2,
                     "ffn_moe_norm");
    return op::add(ctx, mlp, merged, "ffn_moe_combined");
}

Tensor Gemma4Model::build_forward(Context& ctx, const Tensor& tok, const Tensor& pos,
                                  const Tensor& mask_full, const Tensor& mask_swa,
                                  const Tensor& kv_idx, int T, int kv_total, int p0,
                                  const std::vector<MediaRows>* media,
                                  std::vector<MediaUpload>* uploads,
                                  std::vector<Tensor>* kv_writes) {
    std::vector<Tensor> writes;
    writes.reserve(static_cast<size_t>(cfg_.n_layers) * 2);

    Tensor cur = op::scale(ctx, op::get_rows(ctx, token_embd_, tok, "embd"),
                           std::sqrt(static_cast<float>(cfg_.n_embd)), "embd_scaled");

    // 图像嵌入直接替换对应位置的 token 嵌入（不参与 sqrt(n_embd) 缩放，
    // 写入的仍是未缩放的原始嵌入行）。必须先于 PLE 投影，保持与 HF 一致：
    // 图像位置的上下文投影使用图像嵌入，逐层 token 身份仍取占位 token 的 PLE 行。
    if (media != nullptr) {
        for (const MediaRows& rows : *media) {
            if (rows.n <= 0 || rows.data == nullptr) {
                continue;
            }
            Tensor src = ctx.create_2d(DType::F32, cfg_.n_embd, rows.n, "media_embd");
            // 用 set_2d 而不是原地 cpy：结果保留 [n_embd, T] 的完整形状，
            // 后续算子依赖该节点即可保证写入先于读取。
            cur = op::set_2d(ctx, cur, src, cur.nb(1),
                             static_cast<size_t>(rows.offset) * cur.nb(1), "media_write");
            if (uploads != nullptr) {
                uploads->push_back(
                    {src, rows.data,
                     sizeof(float) * static_cast<size_t>(cfg_.n_embd) *
                         static_cast<size_t>(rows.n)});
            }
        }
    }

    // 逐层输入嵌入（E4B/E2B）：token 表按行取 + 模型投影后相加，形状 [n_embd_per_layer, n_layer, T]。
    Tensor pe_table;
    if (per_layer_tok_embd_.valid()) {
        const int per = cfg_.n_embd_per_layer;
        Tensor rows = op::get_rows(ctx, per_layer_tok_embd_, tok, "pe_rows");
        rows = op::scale(ctx, rows, std::sqrt(static_cast<float>(per)) / std::sqrt(2.0f), "pe_scale");
        rows = op::reshape_3d(ctx, rows, per, cfg_.n_layers, T, "pe_rows3");
        Tensor proj = op::matmul(ctx, per_layer_model_proj_, cur, "pe_model_proj");
        proj = op::reshape_3d(ctx, proj, per, cfg_.n_layers, T, "pe_proj3");
        // 投影按 1/sqrt(n_embd) 缩放后再归一化，等价于把 eps 放大 n_embd 倍；
        // 1/sqrt(2) 折到归一化之后的标量缩放下（避免把 scale 节点当广播权重）。
        proj = op::rms_norm(ctx, proj, cfg_.eps * static_cast<float>(cfg_.n_embd), "pe_proj_norm");
        proj = op::mul(ctx, proj, per_layer_proj_norm_, "pe_proj_scaled");
        proj = op::scale(ctx, proj, 1.0f / std::sqrt(2.0f), "pe_proj_scale2");
        // 保持 [per, n_layer, T]，逐层用 view_2d 直接切（不依赖 permute 的轴语义）。
        pe_table = op::add(ctx, proj, rows, "pe_merged");
    } else if (cfg_.is_embedding2 && per_layer_model_proj_.valid()) {
        // EmbeddingGemma 2：没有逐层 token 表，PLE = rmsnorm(x @ Wplp^T / sqrt(d), w_plp)。
        const int per = cfg_.n_embd_per_layer;
        Tensor proj = op::matmul(ctx, per_layer_model_proj_, cur, "pe_model_proj");
        proj = op::reshape_3d(ctx, proj, per, cfg_.n_layers, T, "pe_proj3");
        proj = op::scale(ctx, proj, 1.0f / std::sqrt(static_cast<float>(cfg_.n_embd)),
                         "pe_proj_div");
        proj = op::rms_norm(ctx, proj, cfg_.eps, "pe_proj_norm");
        pe_table = op::mul(ctx, proj, per_layer_proj_norm_, "pe_proj_scaled");
    }

    for (int i = 0; i < cfg_.n_layers; ++i) {
        const Layer& layer = layers_[static_cast<size_t>(i)];
        const int hd = cfg_.head_dim[static_cast<size_t>(i)];
        const int nkv = cfg_.n_head_kv[static_cast<size_t>(i)];
        const bool swa = cfg_.is_swa[static_cast<size_t>(i)];

        const Tensor inp = cur;
        Tensor x = op::mul(ctx, op::rms_norm(ctx, cur, cfg_.eps), layer.attn_norm, "attn_norm");

        Tensor q = op::matmul(ctx, layer.attn_q, x, "q");
        q = op::reshape_3d(ctx, q, hd, cfg_.n_head, T, "q3");
        q = op::mul(ctx, op::rms_norm(ctx, q, cfg_.eps), layer.attn_q_norm, "q_norm");

        // 共享 KV 的层没有自己的 K/V 投影，直接读供体层的缓存。
        Tensor k;
        Tensor v;
        if (layer.has_kv) {
            Tensor k_raw = op::matmul(ctx, layer.attn_k, x, "k");
            k_raw = op::reshape_3d(ctx, k_raw, hd, nkv, T, "k3");
            Tensor v_raw = k_raw;
            if (layer.has_v) {
                v_raw = op::reshape_3d(ctx, op::matmul(ctx, layer.attn_v, x, "v"), hd, nkv, T,
                                       "v3");
            }
            k = op::mul(ctx, op::rms_norm(ctx, k_raw, cfg_.eps), layer.attn_k_norm, "k_norm");
            // Gemma4 对 V 只做无权重 RMS 归一化。
            v = op::rms_norm(ctx, v_raw, cfg_.eps, "v_norm");
        }

        op::RopeConfig rope;
        rope.n_dims = swa ? cfg_.rope_dims_swa : cfg_.rope_dims_full;
        rope.type = op::RopeType::NeoX;  // Gemma4 旋转前后半维成对
        rope.n_ctx_orig = cfg_.n_ctx_train;
        rope.freq_base = swa ? cfg_.rope_base_swa : cfg_.rope_base_full;
        if (!swa) {
            rope.factors = rope_freqs_;
        }
        q = op::rope(ctx, q, pos, rope, "q_rope");
        if (layer.has_kv) {
            k = op::rope(ctx, k, pos, rope, "k_rope");
        }

        const int kv_layer = cfg_.kv_src[static_cast<size_t>(i)];
        Tensor& k_cache = k_caches_[static_cast<size_t>(kv_layer)];
        Tensor& v_cache = v_caches_[static_cast<size_t>(kv_layer)];
        // 按行号索引写入：节点形状与地址逐 token 不变，后端才能整步回放。
        if (layer.has_kv) {
            writes.push_back(op::set_rows(ctx, op::reshape_2d(ctx, k_cache, hd * nkv, cfg_.n_ctx),
                                          op::reshape_2d(ctx, k, hd * nkv, T), kv_idx, "k_write"));
            writes.push_back(op::set_rows(ctx, op::reshape_2d(ctx, v_cache, hd * nkv, cfg_.n_ctx),
                                          op::reshape_2d(ctx, v, hd * nkv, T), kv_idx, "v_write"));
        }

        Tensor k_all = op::view_3d(ctx, k_cache, hd, nkv, kv_total, k_cache.nb(1), k_cache.nb(2),
                                   0, "k_all");
        Tensor v_all = op::view_3d(ctx, v_cache, hd, nkv, kv_total, v_cache.nb(1), v_cache.nb(2),
                                   0, "v_all");

        Tensor qp = op::permute(ctx, q, 0, 2, 1, 3, "q_perm");
        Tensor kp = op::permute(ctx, k_all, 0, 2, 1, 3, "k_perm");
        Tensor vp = op::permute(ctx, v_all, 0, 2, 1, 3, "v_perm");
        // Gemma4 不做 1/sqrt(head_dim) 缩放（注意力缩放固定为 1）。
        Tensor attn = op::flash_attn_ext(ctx, qp, kp, vp, swa ? mask_swa : mask_full, 1.0f, 0.0f,
                                         0.0f, "attn");
        attn = op::reshape_2d(ctx, attn, hd * cfg_.n_head, T, "attn2d");
        Tensor proj = op::matmul(ctx, layer.attn_output, attn, "attn_out");
        proj = op::mul(ctx, op::rms_norm(ctx, proj, cfg_.eps), layer.post_attention_norm,
                       "attn_post_norm");
        Tensor attn_out = op::add(ctx, inp, proj, "attn_residual");

        Tensor ffn = build_ffn(ctx, layer, attn_out, T);
        ffn = op::mul(ctx, op::rms_norm(ctx, ffn, cfg_.eps), layer.post_ffw_norm, "ffn_post_norm");
        cur = op::add(ctx, attn_out, ffn, "ffn_residual");

        if (pe_table.valid()) {
            // PLE：gelu(inp_gate·x) ⊙ 该层特征 → proj → 归一化，再与主干残差相加。
            Tensor pe_in = cur;
            Tensor pe = op::view_2d(ctx, pe_table, cfg_.n_embd_per_layer, T, pe_table.nb(2),
                                    static_cast<size_t>(i) * pe_table.nb(1), "pe_layer");
            Tensor g = op::gelu(ctx, op::matmul(ctx, layer.inp_gate, cur, "pe_gate"), "pe_gelu");
            g = op::mul(ctx, g, pe, "pe_gated");
            g = op::matmul(ctx, layer.per_layer_proj, g, "pe_out");
            g = op::mul(ctx, op::rms_norm(ctx, g, cfg_.eps), layer.per_layer_post_norm, "pe_norm");
            cur = op::add(ctx, pe_in, g, "pe_residual");
        }

        if (layer.layer_output_scale.valid()) {
            cur = op::mul(ctx, cur, layer.layer_output_scale, "layer_scaled");
        }
    }

    if (kv_writes != nullptr) {
        *kv_writes = std::move(writes);
    }
    return op::mul(ctx, op::rms_norm(ctx, cur, cfg_.eps), output_norm_, "output_norm");
}

channel::Status Gemma4Model::run(const std::vector<int32_t>& tokens, int p0, bool want_logits,
                                 bool want_hidden, std::vector<float>* logits,
                                 std::vector<float>* hidden,
                                 const std::vector<MediaRows>* media, bool non_causal,
                                 bool logits_all, bool hidden_last) {
    if (!weights_ || !kv_ || layers_.empty()) {
        return error(channel::StatusCode::NotLoaded, "模型未加载");
    }
    const int T = static_cast<int>(tokens.size());
    if (T <= 0) {
        return error(channel::StatusCode::InvalidArgument, "空 token 序列");
    }
    const int kv_total = p0 + T;
    if (p0 < 0 || kv_total > cfg_.n_ctx) {
        return error(channel::StatusCode::InvalidArgument, "超出上下文长度");
    }
    // 图宽按 256 对齐到真实长度，而不是撑满 n_ctx：短上下文时注意力不必扫过整段缓存
    // （20480 宽的空转约占解码 5%），同一 256 区间内图属性也不变，可复用同一张 CUDA 图。
    const int kv_len = std::min(cfg_.n_ctx, ((p0 + T + 255) / 256) * 256);

    const bool use_gpu = backend_name_ != "cpu";
    size_t work_bytes = 64ull << 20;
    work_bytes += static_cast<size_t>(kv_len) * T * sizeof(sn_fp16_t) * 2;
    if (!use_gpu) {
        int64_t q_dim = 0;
        int64_t kv_dim = 0;
        for (int i = 0; i < cfg_.n_layers; ++i) {
            q_dim = std::max<int64_t>(
                q_dim, static_cast<int64_t>(cfg_.head_dim[static_cast<size_t>(i)]) * cfg_.n_head);
            kv_dim = std::max<int64_t>(
                kv_dim, static_cast<int64_t>(cfg_.head_dim[static_cast<size_t>(i)]) *
                            cfg_.n_head_kv[static_cast<size_t>(i)]);
        }
        const int64_t per_token = static_cast<int64_t>(cfg_.n_layers) *
                                      (5 * q_dim + 8 * cfg_.n_embd + 5 * kv_dim +
                                       4 * cfg_.n_ff) +
                                  cfg_.n_embd;
        const size_t graph_bytes =
            static_cast<size_t>(T) * static_cast<size_t>(per_token) * sizeof(float);
        // CPU 前向的图节点随批次线性增长；图像块会一次跑满 1120 个 patch，
        // 比文本分片更容易顶到池上限，留一倍余量。
        work_bytes += graph_bytes * 2;
    }
    if (media != nullptr) {
        for (const MediaRows& rows : *media) {
            work_bytes += sizeof(float) * static_cast<size_t>(cfg_.n_embd) *
                          static_cast<size_t>(std::max(rows.n, 0));
        }
    }
    if (want_logits) {
        const size_t rows = logits_all ? static_cast<size_t>(T) : 1;
        work_bytes += sizeof(float) * static_cast<size_t>(cfg_.n_vocab) * rows;
    }
    Context& ctx = work_context(work_bytes, use_gpu);
    Graph graph(ctx, kMaxGraphNodes);

    auto tok = ctx.create_1d(DType::I32, T, "tokens");
    auto pos = ctx.create_1d(DType::I32, T, "pos");
    auto mask_full = ctx.create_2d(DType::F16, kv_len, T, "mask_full");
    auto mask_swa = ctx.create_2d(DType::F16, kv_len, T, "mask_swa");
    auto kv_idx = ctx.create_1d(DType::I64, T, "kv_idx");

    std::vector<int64_t> kv_idx_host(static_cast<size_t>(T));
    for (int i = 0; i < T; ++i) {
        kv_idx_host[static_cast<size_t>(i)] = p0 + i;
    }

    std::vector<int32_t> pos_host(static_cast<size_t>(T));
    for (int i = 0; i < T; ++i) {
        pos_host[static_cast<size_t>(i)] = p0 + i;
    }
    std::vector<sn_fp16_t> mask_full_host = MaskHost::build(
        T, kv_len, [&](int t, int kv) {
            // 图像批次整体按非因果解码（mtmd 的 mtmd_decode_use_non_causal 对
            // gemma4uv 返回 true，旧引擎会 llama_set_causal_attn(false)）：
            // 同一批次内的 token 互相可见，批次之前的位置仍按因果处理。
            const int abs_pos = p0 + t;
            const bool causal = kv <= abs_pos;
            return causal || (non_causal && kv >= p0 && kv < p0 + T);
        });
    std::vector<sn_fp16_t> mask_swa_host = MaskHost::build(
        T, kv_len, [&](int t, int kv) {
            const int abs_pos = p0 + t;
            if (cfg_.is_embedding2 && non_causal) {
                // EmbeddingGemma 2 的双向滑动窗口：|i - j| <= sliding_window / 2（512）。
                if (kv >= p0 + T) {
                    return false;
                }
                const int half = cfg_.swa_window / 2;
                return std::abs(abs_pos - kv) <= half;
            }
            const bool causal_swa = non_causal || kv <= abs_pos;
            const bool in_window =
                cfg_.swa_window <= 0 || (abs_pos - kv) < cfg_.swa_window;
            return causal_swa && in_window;
        });

    if (!use_gpu) {
        std::memcpy(tok.data(), tokens.data(), sizeof(int32_t) * static_cast<size_t>(T));
        std::memcpy(pos.data(), pos_host.data(), sizeof(int32_t) * static_cast<size_t>(T));
        std::memcpy(mask_full.data(), mask_full_host.data(),
                    sizeof(sn_fp16_t) * mask_full_host.size());
        std::memcpy(mask_swa.data(), mask_swa_host.data(),
                    sizeof(sn_fp16_t) * mask_swa_host.size());
        std::memcpy(kv_idx.data(), kv_idx_host.data(), sizeof(int64_t) * kv_idx_host.size());
    }

    std::vector<Tensor> outputs;
    outputs.reserve(static_cast<size_t>(cfg_.n_layers) * 2 + 1);
    std::vector<MediaUpload> uploads;
    Tensor final =
        build_forward(ctx, tok, pos, mask_full, mask_swa, kv_idx, T, kv_len, p0, media, &uploads,
                      &outputs);

    // 一个输出张量及其回读目标；src_offset 用于只取最后一行隐状态。
    struct CopyOut {
        Tensor tensor;
        void* dst = nullptr;
        size_t bytes = 0;
        size_t src_offset = 0;
    };
    std::vector<CopyOut> copies;

    if (want_logits) {
        if (logits == nullptr) {
            return error(channel::StatusCode::InvalidArgument, "logits 输出为空");
        }
        Tensor result;
        if (logits_all) {
            // 投机解码验证需要批次内每个位置的 logits。
            result = op::matmul(ctx, output_, final, "logits_all");
        } else {
            Tensor last = op::view_2d(ctx, final, cfg_.n_embd, 1, final.nb(1),
                                      static_cast<size_t>(T - 1) * final.nb(1), "last");
            result = op::matmul(ctx, output_, last, "logits");
        }
        if (cfg_.final_logit_softcap > 0.0f) {
            const float cap = cfg_.final_logit_softcap;
            result = op::scale(ctx, result, 1.0f / cap, "logits_scaled");
            result = op::tanh(ctx, result, "logits_tanh");
            result = op::scale(ctx, result, cap, "logits_capped");
        }
        outputs.push_back(result);
        const size_t rows = logits_all ? static_cast<size_t>(T) : 1;
        logits->resize(static_cast<size_t>(cfg_.n_vocab) * rows);
        copies.push_back({result, logits->data(),
                          sizeof(float) * static_cast<size_t>(cfg_.n_vocab) * rows, 0});
    }
    if (want_hidden) {
        if (hidden == nullptr) {
            return error(channel::StatusCode::InvalidArgument, "hidden 输出为空");
        }
        outputs.push_back(final);
        const size_t rows = hidden_last ? 1 : static_cast<size_t>(T);
        hidden->resize(static_cast<size_t>(cfg_.n_embd) * rows);
        const size_t row_bytes = sizeof(float) * static_cast<size_t>(cfg_.n_embd);
        copies.push_back({final, hidden->data(), row_bytes * rows,
                          hidden_last ? static_cast<size_t>(T - 1) * final.nb(1) : 0});
    }

    if (!use_gpu) {
        for (const MediaUpload& item : uploads) {
            std::memcpy(item.tensor.data(), item.data, item.bytes);
        }
        if (!graph.compute(outputs, threads_)) {
            return error(channel::StatusCode::Backend, "前向计算失败");
        }
        for (const CopyOut& item : copies) {
            if (item.tensor.valid()) {
                std::memcpy(item.dst, static_cast<const char*>(item.tensor.data()) + item.src_offset,
                            item.bytes);
            }
        }
        return channel::Status::success();
    }

    if (!sched_reserved_) {
        return error(channel::StatusCode::Backend, "CUDA 计算缓冲未预留");
    }
    if (!graph.build(outputs)) {
        return error(channel::StatusCode::Backend, "前向图构建失败");
    }
    sched_->reset();
    if (!sched_->alloc(graph.raw())) {
        return error(channel::StatusCode::Backend, "CUDA 图分配失败");
    }
    tok.upload(tokens.data(), 0,
                            sizeof(int32_t) * static_cast<size_t>(T));
    pos.upload(pos_host.data(), 0,
                            sizeof(int32_t) * static_cast<size_t>(T));
    mask_full.upload(mask_full_host.data(), 0,
                            sizeof(sn_fp16_t) * mask_full_host.size());
    mask_swa.upload(mask_swa_host.data(), 0,
                            sizeof(sn_fp16_t) * mask_swa_host.size());
    kv_idx.upload(kv_idx_host.data(), 0,
                            sizeof(int64_t) * kv_idx_host.size());
    for (const MediaUpload& item : uploads) {
        item.tensor.upload(item.data, 0, item.bytes);
    }
    if (!sched_->compute(graph.raw())) {
        return error(channel::StatusCode::Backend, "前向计算失败");
    }
    for (const CopyOut& item : copies) {
        if (item.tensor.valid()) {
            item.tensor.download(item.dst, item.src_offset, item.bytes);
        }
    }
    return channel::Status::success();
}

int32_t Gemma4Model::sample(const std::vector<float>& logits,
                            const channel::SamplingConfig& sampling,
                            const std::vector<int32_t>& generated) {
    return sample_logits(logits, sampling, generated, &rng_);
}

channel::Status Gemma4Model::generate_tokens(const std::vector<int32_t>& prompt, int max_tokens,
                                             const channel::SamplingConfig& sampling,
                                             channel::GenerateResult* out) {
    return generate_range(prompt, 0, max_tokens, sampling, {}, nullptr, nullptr, nullptr, out);
}

channel::Status Gemma4Model::generate_range(const std::vector<int32_t>& prompt, int start,
                                            int max_tokens,
                                            const channel::SamplingConfig& sampling,
                                            const std::vector<int32_t>& stop_tokens,
                                            const std::function<bool(int32_t)>* on_token,
                                            const std::atomic<bool>* cancel,
                                            const std::vector<channel::MediaEmbedding>* media,
                                            channel::GenerateResult* out) {
    using clock = std::chrono::steady_clock;
    const auto ms_since = [](clock::time_point from) {
        return std::chrono::duration<double, std::milli>(clock::now() - from).count();
    };

    if (out == nullptr) {
        return error(channel::StatusCode::InvalidArgument, "结果指针为空");
    }
    if (prompt.empty()) {
        return error(channel::StatusCode::InvalidArgument, "prompt token 为空");
    }
    if (static_cast<int>(prompt.size()) > cfg_.n_ctx) {
        return error(channel::StatusCode::InvalidArgument, "prompt 超过上下文长度");
    }
    if (start < 0 || start > static_cast<int>(prompt.size())) {
        return error(channel::StatusCode::InvalidArgument, "续算起点越界");
    }
    if (start == static_cast<int>(prompt.size())) {
        start = std::max(0, start - 1);
    }
    // 实际复用的起点以收敛后的值为准（全量命中也要重算最后一个 token）。
    out->cached_tokens = start;

    const auto prefill_begin = clock::now();
    const bool mtp = mtp_enabled();
    std::vector<float> logits;
    // MTP 草稿输入：主模型最后一个已处理位置的 nextn 隐状态（output_norm 之后）。
    std::vector<float> h_last(mtp ? static_cast<size_t>(cfg_.n_embd) : 0);
    int off = start;
    const int chunk_limit = prefill_chunk();
    const int total = static_cast<int>(prompt.size());
    while (off < total) {
        const int end = next_chunk_end(media, off, total, chunk_limit);
        const int n = end - off;
        const bool last = end == total;
        std::vector<int32_t> chunk(prompt.begin() + off, prompt.begin() + off + n);
        const std::vector<MediaRows> rows = slice_media(media, off, n);
        const bool non_causal = media_span_at(media, off);
        const channel::Status st =
            run(chunk, off, last, last && mtp, last ? &logits : nullptr,
                last && mtp ? &h_last : nullptr, rows.empty() ? nullptr : &rows, non_causal,
                false, true);
        if (!st.ok()) {
            return st;
        }
        off = end;
    }
    out->prefill_ms = ms_since(prefill_begin);

    const auto gen_begin = clock::now();
    int p0 = static_cast<int>(prompt.size());
    int budget = static_cast<int>(cfg_.n_ctx) - p0;
    if (max_tokens > 0) {
        budget = std::min(budget, max_tokens);
    }

    out->tokens.clear();
    out->stop = "length";
    out->first_token_ms = 0.0;
    out->draft_proposed = 0;
    out->draft_accepted = 0;
    bool first_emitted = false;

    std::vector<int32_t> proposed;
    std::vector<float> draft_logits;
    std::vector<float> draft_h;
    std::vector<float> verify_logits;
    std::vector<float> verify_hidden;
    int32_t next = -1;
    bool have_next = false;
    int emitted = 0;
    const bool debug_timing = std::getenv("HT_DEBUG_TIMING") != nullptr;
    double t_draft = 0.0;
    double t_verify = 0.0;
    double t_sample = 0.0;
    int steps = 0;
    const auto tick = [](const char* /*tag*/) { return clock::now(); };

    while (emitted < budget) {
        if (cancel != nullptr && cancel->load(std::memory_order_acquire)) {
            out->gen_ms = ms_since(gen_begin);
            return error(channel::StatusCode::Canceled, "请求已取消");
        }
        if (!have_next) {
            next = sample(logits, sampling, out->tokens);
        }
        have_next = false;
        // 结束标记本身不进入生成结果：它没有写入 KV，若留在 out->tokens 里，
        // 下一轮按 session_tokens_ 做前缀复用时就会多出一个没有 KV 的 token。
        if (next == cfg_.eos_token) {
            out->stop = "eos";
            break;
        }
        if (std::find(stop_tokens.begin(), stop_tokens.end(), next) != stop_tokens.end()) {
            out->stop = "stop";
            break;
        }
        out->tokens.push_back(next);
        ++emitted;
        if (!first_emitted) {
            out->first_token_ms = ms_since(gen_begin);
            first_emitted = true;
        }
        if (on_token != nullptr && !(*on_token)(next)) {
            out->gen_ms = ms_since(gen_begin);
            return error(channel::StatusCode::Canceled, "流式输出被取消");
        }
        if (emitted >= budget) {
            // 即使已达 max_tokens 也要把最后一个 token 写进 KV，保证
            // prompt + out->tokens 与缓存内容一一对应。
            const channel::Status st =
                run({next}, p0, true, mtp, &logits, mtp ? &h_last : nullptr, nullptr, false, false,
                    true);
            if (!st.ok()) {
                return st;
            }
            ++p0;
            break;
        }

        const int remaining = budget - emitted;
        const int k_max =
            mtp ? std::min(spec_draft_max_,
                           std::min(remaining, cfg_.n_ctx - p0 - 1))
                : 0;
        if (k_max <= 0) {
            // 普通单 token 解码（也在草稿不可用时兜底）。
            const channel::Status st =
                run({next}, p0, true, mtp, &logits, mtp ? &h_last : nullptr, nullptr, false, false,
                    true);
            if (!st.ok()) {
                return st;
            }
            ++p0;
            continue;
        }

        // 草稿：以当前 token 与主模型 nextn 隐状态为输入，连续草拟 k 个 token。
        proposed.clear();
        int32_t id_in = next;
        const float* h_in = h_last.data();
        const auto t_draft_begin = tick("draft");
        for (int d = 0; d < k_max; ++d) {
            const channel::Status dst = draft_step(id_in, h_in, p0, p0, &draft_logits, &draft_h);
            if (!dst.ok()) {
                return dst;
            }
            const int32_t dt = sample(draft_logits, sampling, out->tokens);
            if (dt == cfg_.eos_token ||
                std::find(stop_tokens.begin(), stop_tokens.end(), dt) != stop_tokens.end()) {
                break;
            }
            proposed.push_back(dt);
            id_in = dt;
            h_in = draft_h.data();
        }
        t_draft += std::chrono::duration<double, std::milli>(tick("draft") - t_draft_begin).count();
        ++steps;

        if (proposed.empty()) {
            const channel::Status st =
                run({next}, p0, true, mtp, &logits, mtp ? &h_last : nullptr, nullptr, false, false,
                    true);
            if (!st.ok()) {
                return st;
            }
            ++p0;
            continue;
        }
        out->draft_proposed += static_cast<int32_t>(proposed.size());

        // 验证：主模型一次解码 [当前 token, 草稿...]，逐位置采样比对。
        std::vector<int32_t> batch;
        batch.reserve(proposed.size() + 1);
        batch.push_back(next);
        batch.insert(batch.end(), proposed.begin(), proposed.end());
        const auto t_verify_begin = tick("verify");
        const channel::Status vst =
            run(batch, p0, true, true, &verify_logits, &verify_hidden, nullptr, false, true, false);
        if (!vst.ok()) {
            return vst;
        }
        t_verify += std::chrono::duration<double, std::milli>(tick("verify") - t_verify_begin).count();

        const auto t_sample_begin = tick("sample");
        const int nv = cfg_.n_vocab;
        int accepted = 0;
        int32_t next_tok = -1;
        for (size_t j = 0; j < proposed.size(); ++j) {
            const float* row = verify_logits.data() + j * static_cast<size_t>(nv);
            const int32_t t = sample(std::vector<float>(row, row + nv), sampling, out->tokens);
            if (t == proposed[j]) {
                ++accepted;
            } else {
                next_tok = t;
                break;
            }
        }
        if (next_tok < 0) {
            const float* row =
                verify_logits.data() + proposed.size() * static_cast<size_t>(nv);
            next_tok = sample(std::vector<float>(row, row + nv), sampling, out->tokens);
        }
        t_sample += std::chrono::duration<double, std::milli>(tick("sample") - t_sample_begin).count();
        out->draft_accepted += accepted;

        // 下一轮草拟所需的隐状态：保留前缀最后位置（当前 token + 已接受草稿）。
        std::memcpy(h_last.data(),
                    verify_hidden.data() + static_cast<size_t>(accepted) *
                                               static_cast<size_t>(cfg_.n_embd),
                    sizeof(float) * static_cast<size_t>(cfg_.n_embd));

        bool stop_hit = false;
        for (int j = 0; j < accepted; ++j) {
            const int32_t t = proposed[static_cast<size_t>(j)];
            if (t == cfg_.eos_token) {
                out->stop = "eos";
                stop_hit = true;
                break;
            }
            if (std::find(stop_tokens.begin(), stop_tokens.end(), t) != stop_tokens.end()) {
                out->stop = "stop";
                stop_hit = true;
                break;
            }
            out->tokens.push_back(t);
            ++emitted;
            if (on_token != nullptr && !(*on_token)(t)) {
                out->gen_ms = ms_since(gen_begin);
                return error(channel::StatusCode::Canceled, "流式输出被取消");
            }
            if (emitted >= budget) {
                stop_hit = true;
                break;
            }
        }
        if (stop_hit) {
            break;
        }
        // 保留 [当前 token, 已接受草稿] 的 KV，被拒绝的草稿位置由后续写入覆盖。
        p0 += 1 + accepted;
        next = next_tok;
        have_next = true;
    }
    out->gen_ms = ms_since(gen_begin);
    if (debug_timing && steps > 0) {
        std::fprintf(stderr,
                     "[decode] steps=%d tokens=%zu draft=%.0fms verify=%.0fms sample=%.0fms "
                     "per_step=%.1fms draft_per_step=%.1fms\n",
                     steps, out->tokens.size(), t_draft, t_verify, t_sample,
                     (t_draft + t_verify + t_sample) / steps, t_draft / steps);
    }
    return channel::Status::success();
}

channel::KvCapability Gemma4Model::kv_capability() const {
    channel::KvCapability cap;
    cap.truncatable = true;
    cap.append_only = false;
    cap.max_ctx = cfg_.n_ctx;
    cap.min_restore_tokens = static_cast<int32_t>(kSnapshotMinPrefix);
    cap.bytes_per_token =
        cfg_.n_ctx > 0 ? static_cast<int64_t>(kv_bytes_ / static_cast<size_t>(cfg_.n_ctx)) : 0;
    cap.media_sensitive = true;
    return cap;
}

channel::Status Gemma4Model::generate(const channel::GenerateRequest& request,
                                      channel::GenerateResult* out) {
    if (out == nullptr) {
        return error(channel::StatusCode::InvalidArgument, "结果指针为空");
    }
    // 带图请求的 token 序列无法区分图片内容，用编码结果指纹参与前缀比对。
    const bool has_media = !request.media.empty();
    const uint64_t media_hash = kvstore::media_hash(request.media);
    // 显式 seed 让同一条请求可复现（回归对比用）；0 表示沿用进程内随机序列。
    if (request.sampling.seed != 0) {
        rng_.seed(request.sampling.seed);
    }
    const bool use_cache = kvstore::store().enabled() && !request.cache_key.empty();
    int start = 0;
    if (use_cache) {
        if (session_valid_ && (session_key_ != request.cache_key || session_media_ != media_hash)) {
            park_snapshots();
        }
        if (session_valid_ && session_key_ == request.cache_key && session_media_ == media_hash) {
            start = static_cast<int>(kvstore::common_prefix(session_tokens_, request.prompt_tokens));
            if (start > 0) kvstore::stats().note(kvstore::Event::live_hit);
        }
        if (start <= 0) {
            kvstore::Entry snap;
            if (kvstore::store().take(fingerprint_, request.cache_key, &snap)) {
                const size_t common = snap.media_hash == media_hash
                                          ? kvstore::common_prefix(snap.tokens, request.prompt_tokens)
                                          : 0;
                const int64_t state_bytes = static_cast<int64_t>(snap.state.size());
                if (common >= kSnapshotMinPrefix &&
                    restore_kv(snap.state,
                               static_cast<int>(std::min<size_t>(snap.tokens.size(), cfg_.n_ctx)))
                        .ok()) {
                    session_key_ = request.cache_key;
                    session_media_ = media_hash;
                    session_priority_ = request.cache_priority;
                    session_tokens_.assign(
                        request.prompt_tokens.begin(),
                        request.prompt_tokens.begin() + static_cast<ptrdiff_t>(common));
                    session_valid_ = true;
                    start = static_cast<int>(common);
                    kvstore::stats().note(kvstore::Event::restored, state_bytes);
                } else if (common < kSnapshotMinPrefix) {
                    // 前缀太短或媒体不同：快照仍可能被后续请求复用，放回表里。
                    kvstore::store().put(fingerprint_, request.cache_key, std::move(snap), request.cache_priority);
                    kvstore::stats().note(kvstore::Event::skip_short);
                } else {
                    kvstore::stats().note(kvstore::Event::dropped_bad);
                }
            } else {
                kvstore::stats().note(kvstore::Event::skip_missing);
            }
        }
    } else if (session_valid_) {
        park_snapshots();
    }

    out->prompt_tokens = static_cast<int32_t>(request.prompt_tokens.size());
    out->cached_tokens = start;
    const channel::Status st =
        generate_range(request.prompt_tokens, start, request.max_tokens, request.sampling,
                       request.stop_tokens, request.on_token ? &request.on_token : nullptr,
                       request.cancel, has_media ? &request.media : nullptr, out);
    if (!st.ok()) {
        return st;
    }
    if (use_cache) {
        session_key_ = request.cache_key;
        session_media_ = media_hash;
        session_priority_ = request.cache_priority;
        session_tokens_ = request.prompt_tokens;
        session_tokens_.insert(session_tokens_.end(), out->tokens.begin(), out->tokens.end());
        session_valid_ = true;
    }
    return st;
}

channel::Status Gemma4Model::capture_kv(std::vector<uint8_t>* out, int used) {
    if (out == nullptr || k_caches_.empty() || v_caches_.size() != k_caches_.size()) {
        return error(channel::StatusCode::Internal, "KV 缓存未就绪");
    }
    // 只保存前 used 个 token 的 KV：缓存按 n_ctx 分配，整段拷贝会让每次换标识都
    // 搬几 GB 显存（快照预算也被这些空行吃掉，LRU 里存不下第二份）。
    size_t total = 0;
    for (size_t i = 0; i < k_caches_.size(); ++i) {
        total += kvstore::used_bytes(k_caches_[i].nb(2), k_caches_[i].bytes(), used) +
                 kvstore::used_bytes(v_caches_[i].nb(2), v_caches_[i].bytes(), used);
    }
    out->resize(total);
    size_t off = 0;
    for (size_t i = 0; i < k_caches_.size(); ++i) {
        const Tensor* tensors[2] = {&k_caches_[i], &v_caches_[i]};
        for (const Tensor* t : tensors) {
            const size_t bytes = kvstore::used_bytes(t->nb(2), t->bytes(), used);
            if (backend_name_ == "cpu") {
                std::memcpy(out->data() + off, t->data(), bytes);
            } else {
                t->download(out->data() + off, 0, bytes);
            }
            off += bytes;
        }
    }
    return channel::Status::success();
}

channel::Status Gemma4Model::restore_kv(const std::vector<uint8_t>& state, int used) {
    size_t total = 0;
    for (size_t i = 0; i < k_caches_.size(); ++i) {
        total += kvstore::used_bytes(k_caches_[i].nb(2), k_caches_[i].bytes(), used) +
                 kvstore::used_bytes(v_caches_[i].nb(2), v_caches_[i].bytes(), used);
    }
    if (state.size() != total) {
        return error(channel::StatusCode::Internal, "KV 快照尺寸不匹配");
    }
    size_t off = 0;
    for (size_t i = 0; i < k_caches_.size(); ++i) {
        Tensor* tensors[2] = {&k_caches_[i], &v_caches_[i]};
        for (Tensor* t : tensors) {
            const size_t bytes = kvstore::used_bytes(t->nb(2), t->bytes(), used);
            if (backend_name_ == "cpu") {
                std::memcpy(t->data(), state.data() + off, bytes);
            } else {
                t->upload(state.data() + off, 0, bytes);
            }
            off += bytes;
        }
    }
    return channel::Status::success();
}

void Gemma4Model::park_snapshots() {
    if (!session_valid_) {
        return;
    }
    // 一次性调用（优先级 0）的上下文只在同一标识的连续调用内有效，不落快照。
    if (session_priority_ >= 1 && !session_key_.empty() && kvstore::store().enabled()) {
        kvstore::Entry snap;
        snap.tokens = session_tokens_;
        snap.media_hash = session_media_;
        if (capture_kv(&snap.state,
                       static_cast<int>(std::min<size_t>(session_tokens_.size(), cfg_.n_ctx)))
                .ok()) {
            const int64_t saved_bytes = static_cast<int64_t>(snap.state.size());
            if (kvstore::store().put(fingerprint_, session_key_, std::move(snap), session_priority_)) {
                kvstore::stats().note(kvstore::Event::saved, saved_bytes);
            }
        }
    }
    session_valid_ = false;
    session_key_.clear();
    session_tokens_.clear();
    session_media_ = 0;
    session_priority_ = 0;
}

std::vector<Gemma4Model::MediaRows> Gemma4Model::slice_media(
    const std::vector<channel::MediaEmbedding>* media, int off, int n) const {
    std::vector<MediaRows> rows;
    if (media == nullptr) {
        return rows;
    }
    for (const channel::MediaEmbedding& item : *media) {
        const int begin = std::max(item.token_offset, off);
        const int end = std::min(item.token_offset + item.n_tokens, off + n);
        if (begin >= end) {
            continue;
        }
        rows.push_back({begin - off, end - begin,
                        item.values.data() +
                            static_cast<size_t>(begin - item.token_offset) * cfg_.n_embd});
    }
    return rows;
}

bool Gemma4Model::media_span_at(const std::vector<channel::MediaEmbedding>* media,
                                int off) const {
    if (media == nullptr) {
        return false;
    }
    for (const channel::MediaEmbedding& item : *media) {
        if (off >= item.token_offset && off < item.token_offset + item.n_tokens) {
            return true;
        }
    }
    return false;
}

int Gemma4Model::next_chunk_end(const std::vector<channel::MediaEmbedding>* media, int off,
                                int total, int limit) const {
    if (media != nullptr) {
        for (const channel::MediaEmbedding& item : *media) {
            const int begin = item.token_offset;
            const int end = begin + item.n_tokens;
            if (off >= begin && off < end) {
                // 图像块必须按非因果整批解码：批次内所有 token 互相可见。
                // 这里只受 n_batch 限制，不能套用文本分片上限，否则整块被切开后
                // 前后两片无法互看，特征会与旧引擎不一致。
                const int batch = cfg_.n_batch > 0 ? cfg_.n_batch : end - begin;
                return std::min(end, off + batch);
            }
        }
    }
    int end = std::min(off + limit, total);
    if (media != nullptr) {
        for (const channel::MediaEmbedding& item : *media) {
            if (item.token_offset > off && item.token_offset < end) {
                end = item.token_offset;
            }
        }
    }
    return end;
}

channel::Status Gemma4Model::compute_logits(const std::vector<int32_t>& prompt,
                                            std::vector<float>* logits,
                                            const std::vector<channel::MediaEmbedding>* media) {
    if (logits == nullptr || prompt.empty()) {
        return error(channel::StatusCode::InvalidArgument, "prompt 或输出为空");
    }
    int off = 0;
    const int chunk_limit = prefill_chunk();
    const int total = static_cast<int>(prompt.size());
    while (off < total) {
        const int end = next_chunk_end(media, off, total, chunk_limit);
        const int n = end - off;
        const bool last = end == total;
        std::vector<int32_t> chunk(prompt.begin() + off, prompt.begin() + off + n);
        const std::vector<MediaRows> rows = slice_media(media, off, n);
        const bool non_causal = media_span_at(media, off);
        const channel::Status st =
            run(chunk, off, last, false, last ? logits : nullptr, nullptr,
                rows.empty() ? nullptr : &rows, non_causal);
        if (!st.ok()) {
            return st;
        }
        off = end;
    }
    return channel::Status::success();
}

channel::Status Gemma4Model::finish_embedding2(const std::vector<float>& hidden, int n_rows,
                                               channel::EmbeddingResult* out) {
    if (out == nullptr) {
        return error(channel::StatusCode::InvalidArgument, "结果指针为空");
    }
    const int d = cfg_.n_embd;
    const int out_dim = cfg_.out_dim;
    if (n_rows <= 0 || hidden.size() < static_cast<size_t>(n_rows) * d ||
        static_cast<int>(embed2_proj_host_.size()) != d * out_dim) {
        return error(channel::StatusCode::Internal, "EmbeddingGemma 2 输出状态不完整");
    }
    std::vector<float> pooled(static_cast<size_t>(d), 0.0f);
    for (int t = 0; t < n_rows; ++t) {
        const float* row = hidden.data() + static_cast<size_t>(t) * d;
        for (int j = 0; j < d; ++j) {
            pooled[static_cast<size_t>(j)] += row[j];
        }
    }
    const float inv = 1.0f / static_cast<float>(n_rows);
    for (float& v : pooled) {
        v *= inv;
    }
    out->values.assign(static_cast<size_t>(out_dim), 0.0f);
    for (int o = 0; o < out_dim; ++o) {
        const float* w = embed2_proj_host_.data() + static_cast<size_t>(o) * d;
        float acc = 0.0f;
        for (int j = 0; j < d; ++j) {
            acc += w[j] * pooled[static_cast<size_t>(j)];
        }
        out->values[static_cast<size_t>(o)] = acc;
    }
    if (normalize_) {
        double sq = 0.0;
        for (float v : out->values) {
            sq += static_cast<double>(v) * v;
        }
        if (sq > 0.0) {
            const float scale = static_cast<float>(1.0 / std::sqrt(sq));
            for (float& v : out->values) {
                v *= scale;
            }
        }
    }
    out->dim = out_dim;
    return channel::Status::success();
}

channel::Status Gemma4Model::embed_tokens(const std::vector<int32_t>& tokens,
                                          channel::EmbeddingResult* out) {
    if (out == nullptr) {
        return error(channel::StatusCode::InvalidArgument, "结果指针为空");
    }
    if (cfg_.is_embedding2) {
        std::vector<float> hidden;
        // EmbeddingGemma 2 是双向注意力：掩码全开、滑动窗口按 |i-j| <= 512。
        const channel::Status st = run(tokens, 0, false, true, nullptr, &hidden, nullptr, true);
        if (!st.ok()) {
            return st;
        }
        return finish_embedding2(hidden, static_cast<int>(tokens.size()), out);
    }
    std::vector<float> hidden;
    const channel::Status st = run(tokens, 0, false, true, nullptr, &hidden);
    if (!st.ok()) {
        return st;
    }
    const int T = static_cast<int>(tokens.size());
    const int d = cfg_.n_embd;
    out->values.assign(static_cast<size_t>(d), 0.0f);

    if (pooling_ == "last") {
        std::memcpy(out->values.data(), hidden.data() + static_cast<size_t>(T - 1) * d,
                    sizeof(float) * static_cast<size_t>(d));
    } else if (pooling_ == "cls") {
        std::memcpy(out->values.data(), hidden.data(), sizeof(float) * static_cast<size_t>(d));
    } else {
        for (int t = 0; t < T; ++t) {
            for (int i = 0; i < d; ++i) {
                out->values[static_cast<size_t>(i)] += hidden[static_cast<size_t>(t) * d + i];
            }
        }
        const float inv = 1.0f / static_cast<float>(T);
        for (float& v : out->values) {
            v *= inv;
        }
    }

    if (normalize_) {
        double sq = 0.0;
        for (float v : out->values) {
            sq += static_cast<double>(v) * v;
        }
        if (sq > 0.0) {
            const float inv = static_cast<float>(1.0 / std::sqrt(sq));
            for (float& v : out->values) {
                v *= inv;
            }
        }
    }
    out->dim = d;
    return channel::Status::success();
}

channel::Status Gemma4Model::embed(const std::string& text, channel::EmbeddingResult* out) {
    if (!tokenizer_) {
        return error(channel::StatusCode::NotLoaded, "分词器未加载");
    }
    std::vector<int32_t> tokens;
    tokenizer_->tokenize(text, true, cfg_.is_embedding2, &tokens);
    if (tokens.empty()) {
        return error(channel::StatusCode::InvalidArgument, "文本分词为空");
    }
    if (cfg_.is_embedding2) {
        // llama-server 的 embedding 输入统一为 [BOS] tokens [EOS]。
        if (cfg_.eos_token >= 0 && tokens.back() != cfg_.eos_token) {
            tokens.push_back(cfg_.eos_token);
        }
        if (static_cast<int>(tokens.size()) > cfg_.n_ctx) {
            return error(channel::StatusCode::InvalidArgument, "文本超出上下文长度");
        }
    }
    return embed_tokens(tokens, out);
}

channel::Status Gemma4Model::image_embedding(const channel::ImageInput& image,
                                             std::vector<float>* out) {
    if (out == nullptr) {
        return error(channel::StatusCode::InvalidArgument, "输出指针为空");
    }
    if (!cfg_.is_embedding2) {
        return error(channel::StatusCode::Unsupported, "当前模型不支持图像嵌入");
    }
    if (vision_ == nullptr) {
        return error(channel::StatusCode::Unsupported, "模型未装载视觉投影（mmproj）");
    }
    if (image.rgb == nullptr || image.width <= 0 || image.height <= 0) {
        return error(channel::StatusCode::InvalidArgument, "图像像素为空");
    }
    std::vector<float> values;
    int n_tokens = 0;
    const channel::Status vst =
        vision_->encode_image(image.rgb, image.width, image.height, &values, &n_tokens);
    if (!vst.ok()) {
        return vst;
    }
    if (n_tokens <= 0 || cfg_.bos_token < 0 || cfg_.eos_token < 0 || media_begin_token_ < 0 ||
        media_end_token_ < 0) {
        return error(channel::StatusCode::Internal, "EmbeddingGemma 2 图像边界 token 不完整");
    }
    // mtmd: [BOS][<|image>] v_1..v_T [<image|>][EOS]；图像行直接进入残差流，不乘 sqrt(d)。
    std::vector<int32_t> tokens;
    tokens.reserve(static_cast<size_t>(n_tokens) + 4);
    tokens.push_back(cfg_.bos_token);
    tokens.push_back(media_begin_token_);
    for (int i = 0; i < n_tokens; ++i) {
        tokens.push_back(media_end_token_);
    }
    tokens.push_back(media_end_token_);
    tokens.push_back(cfg_.eos_token);
    const int total = static_cast<int>(tokens.size());
    if (total > cfg_.n_ctx) {
        return error(channel::StatusCode::InvalidArgument, "图像嵌入序列超出上下文长度");
    }
    const std::vector<MediaRows> rows{{2, n_tokens, values.data()}};
    std::vector<float> hidden;
    const channel::Status st =
        run(tokens, 0, false, true, nullptr, &hidden, &rows, /*non_causal=*/true);
    if (!st.ok()) {
        return st;
    }
    channel::EmbeddingResult result;
    const channel::Status fst = finish_embedding2(hidden, total, &result);
    if (!fst.ok()) {
        return fst;
    }
    *out = std::move(result.values);
    return channel::Status::success();
}

channel::Status Gemma4Model::concept_reverse(const std::vector<float>& vector,
                                             const std::string& modality,
                                             Qwen35ConceptReverse::Result* out) const {
    if (!concept_reverse_) {
        return error(channel::StatusCode::Unsupported, "模型未装载 reverse.concept 模块");
    }
    return concept_reverse_->infer(vector.data(), modality, out);
}

channel::Status Gemma4Model::apply_chat_template(const std::string& vars_json,
                                                 std::string* out) {
    if (out == nullptr) {
        return error(channel::StatusCode::InvalidArgument, "输出指针为空");
    }
    if (!tokenizer_) {
        return error(channel::StatusCode::NotLoaded, "分词器未加载");
    }
    if (!chat_template_) {
        return error(channel::StatusCode::Unsupported,
                     chat_template_error_.empty()
                         ? "模型未携带 GGUF 聊天模板"
                         : "聊天模板解析失败: " + chat_template_error_);
    }
    std::string render_error;
    if (!chat_template_->render(vars_json, tokenizer_->token_text(tokenizer_->config().bos),
                                tokenizer_->token_text(cfg_.eos_token), out, &render_error)) {
        return error(channel::StatusCode::Internal, "聊天模板渲染失败: " + render_error);
    }
    return channel::Status::success();
}

channel::Status Gemma4Model::token_piece(int32_t id, std::string* out) const {
    if (out == nullptr) {
        return error(channel::StatusCode::InvalidArgument, "输出指针为空");
    }
    if (!tokenizer_) {
        return error(channel::StatusCode::NotLoaded, "分词器未加载");
    }
    *out = tokenizer_->decode_token(id);
    return channel::Status::success();
}

} // namespace selenode::model
