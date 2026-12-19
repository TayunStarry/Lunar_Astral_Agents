#include "model/qwen3vl.h"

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
#include <exception>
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

// KV cache 的上下文上限：只是防呆上界，真正取多少由模型清单的 ctx 决定。
constexpr int kMaxKvContext = 32768;

// 快照恢复要整段拷贝 KV，前缀太短不如直接 prefill。
constexpr size_t kSnapshotMinPrefix = 64;

std::string layer_name(int layer, const char* suffix) {
    char buf[96];
    std::snprintf(buf, sizeof(buf), "blk.%d.%s", layer, suffix);
    return std::string(buf);
}

bool read_i32_array(const GgufFile& file, const char* key, int* out, int n) {
    const gguf_type type = file.arr_type(key);
    if (file.arr_n(key) != static_cast<size_t>(n) ||
        (type != GGUF_TYPE_INT32 && type != GGUF_TYPE_UINT32)) {
        return false;
    }
    const void* data = file.arr_data(key);
    const auto* s = static_cast<const int32_t*>(data);
    const auto* u = static_cast<const uint32_t*>(data);
    for (int i = 0; i < n; ++i) {
        out[i] = type == GGUF_TYPE_INT32 ? s[i] : static_cast<int>(u[i]);
    }
    return true;
}

} // namespace

Qwen3VLModel::Qwen3VLModel() = default;

Qwen3VLModel::~Qwen3VLModel() { unload(); }

Context& Qwen3VLModel::work_context(size_t work_bytes, bool no_alloc) {
    if (!work_ || work_->size() < work_bytes) {
        work_ = std::make_unique<Context>(work_bytes, no_alloc);
    } else {
        work_->reset();
    }
    return *work_;
}

void Qwen3VLModel::unload() {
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
    audio_.reset();
    media_begin_token_ = -1;
    media_end_token_ = -1;
    media_placeholder_token_ = 0;
    audio_begin_token_ = -1;
    audio_end_token_ = -1;
    audio_placeholder_token_ = 0;
    sched_.reset();
    sched_reserved_ = false;
    layers_.clear();
    k_caches_.clear();
    v_caches_.clear();
    token_embd_ = Tensor();
    output_norm_ = Tensor();
    output_ = Tensor();
    kv_buf_ = Buffer();
    weights_buf_ = Buffer();
    kv_.reset();
    kv_bytes_ = 0;
    kv_k_type_ = DType::F16;
    kv_v_type_ = DType::F16;
    weights_.reset();
    work_.reset();
    gpu_.reset();
    cpu_.reset();
    backend_name_ = "cpu";
    cfg_ = Qwen3VLConfig{};
    cfg_.eos_token = -1;
}

channel::Status Qwen3VLModel::load(const channel::LoadConfig& config) {
    unload();

    std::string open_error;
    auto file = GgufFile::open(config.model_path, &open_error);
    if (!file) {
        return error(channel::StatusCode::InvalidArgument, open_error);
    }

    const std::string arch = file->kv_str("general.architecture");
    if (arch != "qwen3vl") {
        return error(channel::StatusCode::Unsupported, "只支持 qwen3vl 架构，实际: " + arch);
    }

    cfg_.n_layers = static_cast<int>(file->kv_u32("qwen3vl.block_count", 0));
    cfg_.n_embd = static_cast<int>(file->kv_u32("qwen3vl.embedding_length", 0));
    cfg_.n_ff = static_cast<int>(file->kv_u32("qwen3vl.feed_forward_length", 0));
    cfg_.n_head = static_cast<int>(file->kv_u32("qwen3vl.attention.head_count", 0));
    cfg_.n_head_kv = static_cast<int>(file->kv_u32("qwen3vl.attention.head_count_kv", 0));
    cfg_.head_dim = static_cast<int>(file->kv_u32("qwen3vl.attention.key_length",
                                                  cfg_.n_head > 0 ? cfg_.n_embd / cfg_.n_head : 0));
    cfg_.eps = file->kv_f32("qwen3vl.attention.layer_norm_rms_epsilon", 1e-6f);
    cfg_.rope_base = file->kv_f32("qwen3vl.rope.freq_base", 5000000.0f);
    cfg_.rope_dims = cfg_.head_dim;
    cfg_.n_ctx_train = static_cast<int>(file->kv_u32("qwen3vl.context_length", 4096));
    cfg_.n_deepstack = static_cast<int>(file->kv_u32("qwen3vl.n_deepstack_layers", 0));
    cfg_.n_batch = config.n_batch > 0 ? config.n_batch : 2048;
    cfg_.n_ubatch = config.n_ubatch > 0 ? config.n_ubatch : 512;
    if (!read_i32_array(*file, "qwen3vl.rope.dimension_sections", cfg_.rope_sections, 4)) {
        cfg_.rope_sections[0] = cfg_.rope_sections[1] = cfg_.rope_sections[2] =
            cfg_.rope_dims / 4;
        cfg_.rope_sections[3] = 0;
    }
    cfg_.eos_token = file->has_key("tokenizer.ggml.eos_token_id")
                         ? static_cast<int32_t>(file->kv_u32("tokenizer.ggml.eos_token_id", 0))
                         : -1;

    if (cfg_.n_layers <= 0 || cfg_.n_embd <= 0 || cfg_.n_head <= 0 || cfg_.n_head_kv <= 0 ||
        cfg_.head_dim <= 0 || cfg_.n_deepstack < 0 || cfg_.n_deepstack > 8) {
        return error(channel::StatusCode::Internal, "GGUF 超参数不完整");
    }

    {
        channel::Status kvst = parse_kv_type(config.kv_k, "kv_k", &kv_k_type_);
        if (!kvst.ok()) {
            return kvst;
        }
        kvst = parse_kv_type(config.kv_v, "kv_v", &kv_v_type_);
        if (!kvst.ok()) {
            return kvst;
        }
        // Q8_0 以 32 个元素为一块，head_dim 必须整块对齐，否则无法按行量化。
        if ((kv_k_type_ == DType::Q8_0 || kv_v_type_ == DType::Q8_0) &&
            cfg_.head_dim % 32 != 0) {
            return error(channel::StatusCode::Unsupported,
                         "Q8_0 KV 要求 head_dim 为 32 的倍数，实际: " +
                             std::to_string(cfg_.head_dim));
        }
    }

    const int want_ctx = config.n_ctx > 0 ? config.n_ctx : kMaxKvContext;
    cfg_.n_ctx = std::min(want_ctx, std::min(cfg_.n_ctx_train, kMaxKvContext));

    embedding_ = config.embedding;
    pooling_ = config.pooling.empty() ? "mean" : config.pooling;
    normalize_ = config.normalize;
    threads_ = config.threads;

    // 快照 fingerprint：模型文件 + 上下文长度 + KV 布局，任一变化都不复用旧快照。
    {
        std::error_code ec;
        const uintmax_t file_size = std::filesystem::file_size(config.model_path, ec);
        const std::string key = config.model_path + "|" +
                                std::to_string(ec ? 0 : file_size) + "|" +
                                std::to_string(cfg_.n_ctx) + "|" +
                                std::to_string(cfg_.n_layers) + "|" +
                                std::to_string(cfg_.n_head_kv) + "|" +
                                std::to_string(cfg_.head_dim) + "|" + dtype_name(kv_k_type_) +
                                "|" + dtype_name(kv_v_type_);
        char buf[32];
        std::snprintf(buf, sizeof(buf), "%llx",
                      static_cast<unsigned long long>(std::hash<std::string>{}(key)));
        fingerprint_ = buf;
    }

    // 后端选择：auto 优先 CUDA，不可用时回落 CPU；cuda 为强约束。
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
            if (!sched_->init({gpu_.raw(), cpu_.raw()}, 8192, true)) {
                return error(channel::StatusCode::Backend, "图调度器初始化失败");
            }
        }
    }

    // 权重：CPU 读入上下文；GPU 只建元数据，由设备缓冲承接。
    const bool use_gpu = backend_name_ != "cpu";
    size_t weight_bytes = 32ull << 20;
    for (const auto& info : file->tensors()) {
        weight_bytes += info.size + 4096;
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

    token_embd_ = bind("token_embd.weight");
    output_norm_ = bind("output_norm.weight");
    if (file->find_tensor("output.weight") != nullptr) {
        output_ = bind("output.weight");
    } else {
        output_ = token_embd_;  // 权重绑定（tied embeddings）
    }

    layers_.resize(static_cast<size_t>(cfg_.n_layers));
    for (int i = 0; i < cfg_.n_layers && missing.empty() && bad_type.empty(); ++i) {
        Layer& layer = layers_[static_cast<size_t>(i)];
        layer.attn_norm = bind(layer_name(i, "attn_norm.weight"));
        layer.attn_q = bind(layer_name(i, "attn_q.weight"));
        layer.attn_k = bind(layer_name(i, "attn_k.weight"));
        layer.attn_v = bind(layer_name(i, "attn_v.weight"));
        layer.attn_output = bind(layer_name(i, "attn_output.weight"));
        layer.q_norm = bind(layer_name(i, "attn_q_norm.weight"));
        layer.k_norm = bind(layer_name(i, "attn_k_norm.weight"));
        layer.ffn_norm = bind(layer_name(i, "ffn_norm.weight"));
        layer.ffn_gate = bind(layer_name(i, "ffn_gate.weight"));
        layer.ffn_up = bind(layer_name(i, "ffn_up.weight"));
        layer.ffn_down = bind(layer_name(i, "ffn_down.weight"));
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
        if (!tokenizer_->config().chat_template.empty()) {
            chat_template_ = ChatTemplate::parse(tokenizer_->config().chat_template,
                                                 &chat_template_error_);
        }
    }

    if (!config.mmproj_path.empty()) {
        // mmproj 分两类：音频（Qwen3-ASR）与视觉（Qwen3-VL）。
        bool has_audio = false;
        {
            std::string probe_error;
            auto mmproj = GgufFile::open(config.mmproj_path, &probe_error);
            if (!mmproj) {
                return error(channel::StatusCode::InvalidArgument, probe_error);
            }
            has_audio = mmproj->kv_bool("clip.has_audio_encoder", false);
        }
        if (has_audio) {
            audio_ = std::make_unique<Qwen3ASRAudioEncoder>();
            const channel::Status st =
                audio_->load(config.mmproj_path, backend_name_, threads_);
            if (!st.ok()) {
                audio_.reset();
                return st;
            }
            if (audio_->feature_dim() != embd_width()) {
                return error(channel::StatusCode::Unsupported,
                             "mmproj 音频输出维度与文本隐藏维度不匹配");
            }
            audio_begin_token_ = tokenizer_->token_id("<|audio_start|>");
            audio_end_token_ = tokenizer_->token_id("<|audio_end|>");
            audio_placeholder_token_ = tokenizer_->token_id("<|audio_pad|>");
            if (audio_begin_token_ < 0 || audio_end_token_ < 0 || audio_placeholder_token_ < 0) {
                return error(channel::StatusCode::Unsupported, "词表缺少 Qwen3-ASR 音频标记");
            }
        } else {
            vision_ = std::make_unique<Qwen3VLVisionEncoder>();
            const channel::Status st = vision_->load(config.mmproj_path, backend_name_, threads_);
            if (!st.ok()) {
                return st;
            }
            if (vision_->feature_dim() != embd_width()) {
                return error(channel::StatusCode::Unsupported,
                             "mmproj 视觉输出维度与 deepstack 配置不匹配");
            }
            media_begin_token_ = tokenizer_->token_id("<|vision_start|>");
            media_end_token_ = tokenizer_->token_id("<|vision_end|>");
            media_placeholder_token_ = tokenizer_->token_id("<|image_pad|>");
            if (media_begin_token_ < 0 || media_end_token_ < 0 || media_placeholder_token_ < 0) {
                return error(channel::StatusCode::Unsupported, "词表缺少 Qwen3-VL 图像标记");
            }
        }
    }

    // 与参考实现一致：后端支持 kv_rows 注意力时走该路径（CUDA 为 MMA 内核）。
    {
        SharedBackend cpu_probe;
        SharedBackend* probe_backend = nullptr;
        if (use_gpu) {
            probe_backend = &gpu_;
        } else {
            cpu_probe = SharedBackend::cpu(threads_);
            if (cpu_probe.valid()) {
                probe_backend = &cpu_probe;
            }
        }
        if (probe_backend != nullptr) {
            Context probe(1ull << 20, /*no_alloc=*/true);
            constexpr int kProbeKv = 256;
            auto pq = probe.create_4d(DType::F32, cfg_.head_dim, 1, cfg_.n_head, 1, "probe_q");
            auto pk = probe.create_4d(kv_k_type_, cfg_.head_dim, kProbeKv, cfg_.n_head_kv, 1,
                                      "probe_k");
            auto pv = probe.create_4d(kv_v_type_, cfg_.head_dim, kProbeKv, cfg_.n_head_kv, 1,
                                      "probe_v");
            auto pm = probe.create_2d(DType::F16, kProbeKv, 1, "probe_mask");
            auto pr = probe.create_2d(DType::I32, kProbeKv, 1, "probe_rows");
            Tensor node = op::flash_attn_ext_rows(probe, pq, pk, pv, pm, pr, 1.0f);
            op::flash_attn_ext_set_n_kv_max(node, kProbeKv);
            op::flash_attn_ext_set_acc_f32(node);
            fused_kv_rows_ = probe_backend->supports_op(node.raw());
        }
    }

    // KV cache：按配置使用 F16 或 Q8_0，按层独立分配。
    const size_t k_row = dtype_row_size(kv_k_type_, cfg_.head_dim);
    const size_t v_row = dtype_row_size(kv_v_type_, cfg_.head_dim);
    const size_t per_token = (k_row + v_row) * static_cast<size_t>(cfg_.n_head_kv);
    kv_bytes_ =
        per_token * static_cast<size_t>(cfg_.n_ctx) * static_cast<size_t>(cfg_.n_layers);
    kv_ = std::make_unique<Context>(kv_bytes_ + (32ull << 20), use_gpu);
    k_caches_.reserve(static_cast<size_t>(cfg_.n_layers));
    v_caches_.reserve(static_cast<size_t>(cfg_.n_layers));
    for (int i = 0; i < cfg_.n_layers; ++i) {
        k_caches_.push_back(kv_->create_3d(kv_k_type_, cfg_.head_dim, cfg_.n_head_kv, cfg_.n_ctx,
                                           "k_cache"));
        v_caches_.push_back(kv_->create_3d(kv_v_type_, cfg_.head_dim, cfg_.n_head_kv, cfg_.n_ctx,
                                           "v_cache"));
    }
    kv_bytes_ = 0;
    for (int i = 0; i < cfg_.n_layers; ++i) {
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
        Graph measure_graph(measure);
        const int measure_t = cfg_.n_ubatch;
        const int measure_kv = std::min(cfg_.n_ctx, std::max(256, ((measure_t + 255) / 256) * 256));
        auto mtok = measure.create_1d(DType::I32, measure_t, "tokens");
        auto mpos = measure.create_1d(DType::I32, 4LL * measure_t, "pos");
        auto mmask = measure.create_2d(DType::F16, measure_kv, measure_t, "mask");
        auto mrows = measure.create_2d(DType::I32, measure_kv, 1, "kv_rows");
        auto mkv_idx = measure.create_1d(DType::I64, measure_t, "kv_idx");
        std::vector<Tensor> mwrites;
        Tensor mfinal = build_forward(measure, mtok, mpos, mmask, mrows, mkv_idx, measure_t,
                                      measure_kv, 0, nullptr, nullptr, &mwrites);
        Tensor mlast = op::view_2d(measure, mfinal, cfg_.n_embd, 1, mfinal.nb(1),
                                   static_cast<size_t>(measure_t - 1) * mfinal.nb(1), "last");
        mwrites.push_back(op::matmul(measure, output_, mlast, "logits"));
        if (!measure_graph.build(mwrites)) {
            return error(channel::StatusCode::Backend, "CUDA 计算缓冲预留失败");
        }
        if (!sched_->reserve(measure_graph.raw())) {
            return error(channel::StatusCode::Backend, "CUDA 计算缓冲预留失败");
        }        sched_reserved_ = true;
    } else {
        for (Tensor& t : k_caches_) {
            std::memset(t.data(), 0, t.bytes());
        }
        for (Tensor& t : v_caches_) {
            std::memset(t.data(), 0, t.bytes());
        }
    }
    return channel::Status::success();
}

channel::Status Qwen3VLModel::tokenize(const std::string& text, std::vector<int32_t>* out) {
    return tokenize_ex(text, false, true, out);
}

channel::Status Qwen3VLModel::tokenize_ex(const std::string& text, bool add_special,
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

Tensor Qwen3VLModel::build_forward(Context& ctx, const Tensor& tok, const Tensor& pos,
                                   const Tensor& mask, const Tensor& kv_rows, const Tensor& kv_idx,
                                   int T, int kv_total, int p0,
                                   const std::vector<MediaRows>* media,
                                   std::vector<MediaUpload>* uploads,
                                   std::vector<Tensor>* kv_writes) {
    std::vector<Tensor> writes;
    writes.reserve(static_cast<size_t>(cfg_.n_layers) * 2);

    const int width = embd_width();
    Tensor base = op::get_rows(ctx, token_embd_, tok, "embd");
    Tensor emb = base;
    if (cfg_.n_deepstack > 0) {
        // 文本 token 的 deepstack 段为零；图像嵌入会整行替换。
        Tensor zero = op::scale(ctx, base, 0.0f, "embd_zero");
        for (int i = 0; i < cfg_.n_deepstack; ++i) {
            emb = op::concat(ctx, emb, zero, "embd_pad");
        }
    }
    if (media != nullptr) {
        for (const MediaRows& rows : *media) {
            if (rows.n <= 0 || rows.data == nullptr) {
                continue;
            }
            Tensor src = ctx.create_2d(DType::F32, width, rows.n, "media_embd");
            emb = op::set_2d(ctx, emb, src, emb.nb(1),
                             static_cast<size_t>(rows.offset) * emb.nb(1), "media_write");
            if (uploads != nullptr) {
                uploads->push_back(
                    {src, rows.data,
                     sizeof(float) * static_cast<size_t>(width) * static_cast<size_t>(rows.n)});
            }
        }
    }
    // 前向只使用前 n_embd 列；deepstack 段按层从同一张量里取。
    Tensor cur = (cfg_.n_deepstack > 0)
                     ? op::view_2d(ctx, emb, cfg_.n_embd, T, emb.nb(1), 0, "embd_main")
                     : emb;

    op::RopeMultiConfig rope;
    rope.n_dims = cfg_.rope_dims;
    for (int i = 0; i < 4; ++i) {
        rope.sections[i] = cfg_.rope_sections[i];
    }
    rope.type = op::RopeType::IMRoPE;
    rope.n_ctx_orig = cfg_.n_ctx_train;
    rope.freq_base = cfg_.rope_base;

    const float attn_scale = 1.0f / std::sqrt(static_cast<float>(cfg_.head_dim));

    for (int i = 0; i < cfg_.n_layers; ++i) {
        const Layer& layer = layers_[static_cast<size_t>(i)];
        Tensor x = op::mul(ctx, op::rms_norm(ctx, cur, cfg_.eps), layer.attn_norm, "attn_norm");

        Tensor q = op::matmul(ctx, layer.attn_q, x, "q");
        Tensor k = op::matmul(ctx, layer.attn_k, x, "k");
        Tensor v = op::matmul(ctx, layer.attn_v, x, "v");
        q = op::reshape_3d(ctx, q, cfg_.head_dim, cfg_.n_head, T, "q3");
        k = op::reshape_3d(ctx, k, cfg_.head_dim, cfg_.n_head_kv, T, "k3");
        v = op::reshape_3d(ctx, v, cfg_.head_dim, cfg_.n_head_kv, T, "v3");

        q = op::mul(ctx, op::rms_norm(ctx, q, cfg_.eps), layer.q_norm, "q_norm");
        k = op::mul(ctx, op::rms_norm(ctx, k, cfg_.eps), layer.k_norm, "k_norm");
        q = op::rope_multi(ctx, q, pos, rope, "q_rope");
        k = op::rope_multi(ctx, k, pos, rope, "k_rope");

        Tensor& k_cache = k_caches_[static_cast<size_t>(i)];
        Tensor& v_cache = v_caches_[static_cast<size_t>(i)];
        // 按行号索引写入：节点形状与地址逐 token 不变，后端才能整步回放。
        const int64_t kv_row = static_cast<int64_t>(cfg_.head_dim) * cfg_.n_head_kv;
        writes.push_back(op::set_rows(ctx, op::reshape_2d(ctx, k_cache, kv_row, cfg_.n_ctx),
                                      op::reshape_2d(ctx, k, kv_row, T), kv_idx, "k_write"));
        writes.push_back(op::set_rows(ctx, op::reshape_2d(ctx, v_cache, kv_row, cfg_.n_ctx),
                                      op::reshape_2d(ctx, v, kv_row, T), kv_idx, "v_write"));

        Tensor k_all = op::view_3d(ctx, k_cache, cfg_.head_dim, cfg_.n_head_kv, kv_total,
                                   k_cache.nb(1), k_cache.nb(2), 0, "k_all");
        Tensor v_all = op::view_3d(ctx, v_cache, cfg_.head_dim, cfg_.n_head_kv, kv_total,
                                   v_cache.nb(1), v_cache.nb(2), 0, "v_all");

        Tensor qp = op::permute(ctx, q, 0, 2, 1, 3, "q_perm");
        Tensor kp = op::permute(ctx, k_all, 0, 2, 1, 3, "k_perm");
        Tensor vp = op::permute(ctx, v_all, 0, 2, 1, 3, "v_perm");
        Tensor attn =
            fused_kv_rows_
                ? op::flash_attn_ext_rows(ctx, qp, kp, vp, mask, kv_rows, attn_scale, 0.0f, 0.0f,
                                          "attn")
                : op::flash_attn_ext(ctx, qp, kp, vp, mask, attn_scale, 0.0f, 0.0f, "attn");
        op::flash_attn_ext_set_n_kv_max(attn, kv_total);
        op::flash_attn_ext_set_acc_f32(attn);
        attn = op::reshape_2d(ctx, attn, cfg_.head_dim * cfg_.n_head, T, "attn2d");
        Tensor proj = op::matmul(ctx, layer.attn_output, attn, "attn_out");
        cur = op::add(ctx, cur, proj, "cur_attn");

        Tensor xn = op::mul(ctx, op::rms_norm(ctx, cur, cfg_.eps), layer.ffn_norm, "ffn_norm");
        Tensor gate = op::matmul(ctx, layer.ffn_gate, xn, "ffn_gate");
        Tensor up = op::matmul(ctx, layer.ffn_up, xn, "ffn_up");
        Tensor act = op::mul(ctx, op::silu(ctx, gate), up, "ffn_act");
        Tensor down = op::matmul(ctx, layer.ffn_down, act, "ffn_down");
        cur = op::add(ctx, cur, down, "cur_ffn");

        if (i < cfg_.n_deepstack) {
            Tensor ds = op::view_2d(
                ctx, emb, cfg_.n_embd, T, emb.nb(1),
                static_cast<size_t>(i + 1) * static_cast<size_t>(cfg_.n_embd) * sizeof(float),
                "embd_ds");
            cur = op::add(ctx, cur, ds, "deepstack_add");
        }
    }

    if (kv_writes != nullptr) {
        *kv_writes = std::move(writes);
    }
    return op::mul(ctx, op::rms_norm(ctx, cur, cfg_.eps), output_norm_, "output_norm");
}

channel::Status Qwen3VLModel::run(const std::vector<int32_t>& tokens, int p0, const int32_t* pos,
                                  bool want_logits, std::vector<float>* logits,
                                  const std::vector<MediaRows>* media,
                                  std::vector<MediaUpload>* uploads,
                                  std::vector<float>* hidden) {
    if (!weights_ || !kv_ || layers_.empty()) {
        return error(channel::StatusCode::NotLoaded, "模型未加载");
    }
    const int T = static_cast<int>(tokens.size());
    if (T <= 0) {
        return error(channel::StatusCode::InvalidArgument, "空 token 序列");
    }
    if (pos == nullptr) {
        return error(channel::StatusCode::InvalidArgument, "位置表为空");
    }
    const int kv_total = p0 + T;
    if (p0 < 0 || kv_total > cfg_.n_ctx) {
        return error(channel::StatusCode::InvalidArgument, "超出上下文长度");
    }
    // KV 跨度按 256 对齐：参考实现按 256 补齐注意力的 KV 长度，既避免每步
    // 都对整个上下文做无效计算，也保证与参考的归约跨度一致。
    constexpr int kKvPad = 256;
    const int kv_len = std::min(
        cfg_.n_ctx, std::max(kKvPad, ((kv_total + kKvPad - 1) / kKvPad) * kKvPad));

    const bool use_gpu = backend_name_ != "cpu";
    size_t work_bytes = 64ull << 20;
    work_bytes += static_cast<size_t>(kv_len) * T * sizeof(sn_fp16_t);
    if (!use_gpu) {
        const int64_t q_dim = static_cast<int64_t>(cfg_.n_head) * cfg_.head_dim;
        const int64_t kv_dim = static_cast<int64_t>(cfg_.n_head_kv) * cfg_.head_dim;
        const int64_t per_token = static_cast<int64_t>(cfg_.n_layers) *
                                      (5 * q_dim + 8 * cfg_.n_embd + 5 * kv_dim +
                                       4 * cfg_.n_ff) +
                                  embd_width();
        const size_t graph_bytes =
            static_cast<size_t>(T) * static_cast<size_t>(per_token) * sizeof(float);
        work_bytes += graph_bytes + graph_bytes / 4;
    }
    if (media != nullptr) {
        for (const MediaRows& rows : *media) {
            work_bytes += sizeof(float) * static_cast<size_t>(embd_width()) *
                          static_cast<size_t>(std::max(rows.n, 0));
        }
    }
    if (want_logits) {
        work_bytes += sizeof(float) * static_cast<size_t>(cfg_.n_vocab);
    }
    Context& ctx = work_context(work_bytes, use_gpu);
    Graph graph(ctx);

    auto tok = ctx.create_1d(DType::I32, T, "tokens");
    auto pos_t = ctx.create_1d(DType::I32, 4LL * T, "pos");
    auto mask = ctx.create_2d(DType::F16, kv_len, T, "mask");
    // 单序列连续缓存：行号即物理位置，256 对齐后的尾部为填充（负值）。
    auto kv_rows = ctx.create_2d(DType::I32, kv_len, 1, "kv_rows");
    auto kv_idx = ctx.create_1d(DType::I64, T, "kv_idx");

    std::vector<int32_t> pos_host(pos, pos + 4LL * T);
    std::vector<int64_t> kv_idx_host(static_cast<size_t>(T));
    for (int i = 0; i < T; ++i) {
        kv_idx_host[static_cast<size_t>(i)] = p0 + i;
    }
    std::vector<int32_t> rows_host(static_cast<size_t>(kv_len), -1);
    for (int i = 0; i < kv_len; ++i) {
        rows_host[static_cast<size_t>(i)] = i < kv_total ? i : -1;
    }
    std::vector<sn_fp16_t> mask_host = MaskHost::causal(T, kv_len, p0);

    if (!use_gpu) {
        std::memcpy(tok.data(), tokens.data(), sizeof(int32_t) * static_cast<size_t>(T));
        std::memcpy(pos_t.data(), pos_host.data(), sizeof(int32_t) * pos_host.size());
        std::memcpy(mask.data(), mask_host.data(), sizeof(sn_fp16_t) * mask_host.size());
        std::memcpy(kv_rows.data(), rows_host.data(), sizeof(int32_t) * rows_host.size());
        std::memcpy(kv_idx.data(), kv_idx_host.data(), sizeof(int64_t) * kv_idx_host.size());
    }

    std::vector<Tensor> outputs;
    outputs.reserve(static_cast<size_t>(cfg_.n_layers) * 2 + 1);
    Tensor final = build_forward(ctx, tok, pos_t, mask, kv_rows, kv_idx, T, kv_len, p0, media,
                                 uploads, &outputs);

    Tensor result;
    size_t result_bytes = 0;
    void* result_dst = nullptr;
    const bool want_hidden = hidden != nullptr;
    if (want_hidden) {
        hidden->resize(static_cast<size_t>(cfg_.n_embd) * static_cast<size_t>(T));
    }
    if (want_logits) {
        if (logits == nullptr) {
            return error(channel::StatusCode::InvalidArgument, "logits 输出为空");
        }
        Tensor last = op::view_2d(ctx, final, cfg_.n_embd, 1, final.nb(1),
                                  static_cast<size_t>(T - 1) * final.nb(1), "last");
        result = op::matmul(ctx, output_, last, "logits");
        outputs.push_back(result);
        logits->resize(static_cast<size_t>(cfg_.n_vocab));
        result_dst = logits->data();
        result_bytes = sizeof(float) * static_cast<size_t>(cfg_.n_vocab);
    }
    if (want_hidden) {
        // 隐藏状态独立成图输出，保证 compute 会展开到它。
        outputs.push_back(final);
    }

    if (!use_gpu) {
        if (uploads != nullptr) {
            for (const MediaUpload& item : *uploads) {
                std::memcpy(item.tensor.data(), item.data, item.bytes);
            }
        }
        if (!graph.compute(outputs, threads_)) {
            return error(channel::StatusCode::Backend, "前向计算失败");
        }
        if (result.valid()) {
            std::memcpy(result_dst, result.data(), result_bytes);
        }
        if (want_hidden) {
            std::memcpy(hidden->data(), final.data(),
                        sizeof(float) * hidden->size());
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
    pos_t.upload(pos_host.data(), 0,
                            sizeof(int32_t) * pos_host.size());
    mask.upload(mask_host.data(), 0,
                            sizeof(sn_fp16_t) * mask_host.size());
    kv_rows.upload(rows_host.data(), 0,
                            sizeof(int32_t) * rows_host.size());
    kv_idx.upload(kv_idx_host.data(), 0,
                            sizeof(int64_t) * kv_idx_host.size());
    if (uploads != nullptr) {
        for (const MediaUpload& item : *uploads) {
            item.tensor.upload(item.data, 0, item.bytes);
        }
    }
    if (!sched_->compute(graph.raw())) {
        return error(channel::StatusCode::Backend, "前向计算失败");
    }
    if (result.valid()) {
        result.download(result_dst, 0, result_bytes);
    }
    if (want_hidden) {
        final.download(hidden->data(), 0,
                                sizeof(float) * hidden->size());
    }
    return channel::Status::success();
}

int32_t Qwen3VLModel::sample(const std::vector<float>& logits,
                             const channel::SamplingConfig& sampling,
                             const std::vector<int32_t>& generated) {
    return sample_logits(logits, sampling, generated, &rng_);
}

channel::Status Qwen3VLModel::build_positions(const std::vector<int32_t>& prompt,
                                              const std::vector<channel::MediaEmbedding>* media,
                                              std::vector<int32_t>* pos,
                                              int* next_pos) const {
    const int total = static_cast<int>(prompt.size());
    pos->assign(static_cast<size_t>(total) * 4, 0);
    int cursor = 0;
    size_t mi = 0;
    int i = 0;
    while (i < total) {
        if (media != nullptr && mi < media->size() &&
            (*media)[mi].token_offset == i) {
            const channel::MediaEmbedding& item = (*media)[mi];
            if (item.linear_positions) {
                if (item.n_tokens <= 0 || i + item.n_tokens > total) {
                    return error(channel::StatusCode::InvalidArgument, "音频嵌入的 token 数无效");
                }
                for (int k = 0; k < item.n_tokens; ++k) {
                    // 参考 mtmd 的音频位置是 [p,p,p,p]：第四段参与 IMROPE 高位扇区。
                    for (int j = 0; j < 4; ++j) {
                        (*pos)[static_cast<size_t>(j) * total + static_cast<size_t>(i + k)] =
                            cursor + k;
                    }
                }
                cursor += item.n_tokens;
                i += item.n_tokens;
                ++mi;
                continue;
            }
            if (item.grid_w <= 0 || item.grid_h <= 0 ||
                item.grid_w * item.grid_h != item.n_tokens || i + item.n_tokens > total) {
                return error(channel::StatusCode::InvalidArgument, "图像嵌入的网格信息无效");
            }
            const int base = cursor;
            for (int k = 0; k < item.n_tokens; ++k) {
                const int row = k / item.grid_w;
                const int col = k % item.grid_w;
                (*pos)[static_cast<size_t>(i + k)] = base;
                (*pos)[static_cast<size_t>(total) + static_cast<size_t>(i + k)] = base + row;
                (*pos)[static_cast<size_t>(2) * total + static_cast<size_t>(i + k)] = base + col;
                (*pos)[static_cast<size_t>(3) * total + static_cast<size_t>(i + k)] = 0;
            }
            cursor += std::max(item.grid_w, item.grid_h);
            i += item.n_tokens;
            ++mi;
            continue;
        }
        (*pos)[static_cast<size_t>(i)] = cursor;
        (*pos)[static_cast<size_t>(total) + static_cast<size_t>(i)] = cursor;
        (*pos)[static_cast<size_t>(2) * total + static_cast<size_t>(i)] = cursor;
        (*pos)[static_cast<size_t>(3) * total + static_cast<size_t>(i)] = 0;
        ++cursor;
        ++i;
    }
    if (media != nullptr && mi != media->size()) {
        return error(channel::StatusCode::InvalidArgument, "图像嵌入未对齐到 prompt");
    }
    *next_pos = cursor;
    return channel::Status::success();
}

std::vector<Qwen3VLModel::MediaRows> Qwen3VLModel::slice_media(
    const std::vector<channel::MediaEmbedding>* media, int off, int n) const {
    std::vector<MediaRows> rows;
    if (media == nullptr) {
        return rows;
    }
    const int width = embd_width();
    for (const channel::MediaEmbedding& item : *media) {
        const int begin = std::max(item.token_offset, off);
        const int end = std::min(item.token_offset + item.n_tokens, off + n);
        if (begin >= end) {
            continue;
        }
        rows.push_back({begin - off, end - begin,
                        item.values.data() +
                            static_cast<size_t>(begin - item.token_offset) * width});
    }
    return rows;
}

int Qwen3VLModel::next_chunk_end(const std::vector<channel::MediaEmbedding>* media, int off,
                                 int total, int limit) const {
    if (media != nullptr) {
        for (const channel::MediaEmbedding& item : *media) {
            const int begin = item.token_offset;
            const int end = begin + item.n_tokens;
            if (off >= begin && off < end) {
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

channel::Status Qwen3VLModel::generate_tokens(const std::vector<int32_t>& prompt,
                                              int max_tokens,
                                              const channel::SamplingConfig& sampling,
                                              channel::GenerateResult* out) {
    return generate_range(prompt, 0, max_tokens, sampling, {}, nullptr, nullptr, nullptr, out);
}

channel::Status Qwen3VLModel::generate_range(
    const std::vector<int32_t>& prompt, int start, int max_tokens,
    const channel::SamplingConfig& sampling, const std::vector<int32_t>& stop_tokens,
    const std::function<bool(int32_t)>* on_token, const std::atomic<bool>* cancel,
    const std::vector<channel::MediaEmbedding>* media, channel::GenerateResult* out,
    const GenerateParams* params) {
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
    if (start != 0 && media != nullptr && !media->empty()) {
        int media_end = 0;
        for (const channel::MediaEmbedding& item : *media) {
            media_end = std::max(media_end, item.token_offset + item.n_tokens);
        }
        // 续算点在图像块之后：图像嵌入已经在前缀 KV 里，不必重新注入；
        // 落在块内会破坏块内非因果注意力，直接拒绝。
        if (start < media_end) {
            return error(channel::StatusCode::InvalidArgument, "带图请求不能从中间续算");
        }
    }

    std::vector<int32_t> pos;
    int logical = 0;
    const channel::Status pst = build_positions(prompt, media, &pos, &logical);
    if (!pst.ok()) {
        return pst;
    }

    const bool has_hidden_sink = params != nullptr && static_cast<bool>(params->hidden_sink);
    int64_t hidden_generation_index = 0;
    auto emit_hidden = [&](const std::vector<float>& hidden, int row, int64_t position,
                           int32_t token_id) -> channel::Status {
        if (!has_hidden_sink) {
            return channel::Status::success();
        }
        const int dim = cfg_.n_embd;
        if (row < 0 || hidden.size() != static_cast<size_t>(dim) * (row + 1)) {
            return error(channel::StatusCode::Internal, "hidden 回读尺寸与请求位置不符");
        }
        GenerateParams::HiddenState event;
        event.request_id = params->request_id;
        event.sequence = params->sequence;
        event.generation_index = hidden_generation_index;
        event.position = position;
        event.token_id = token_id;
        event.dim = dim;
        event.values = hidden.data() + static_cast<size_t>(row) * dim;
        try {
            params->hidden_sink(event);
        } catch (const std::exception& e) {
            return error(channel::StatusCode::Internal,
                         std::string("hidden sink 回调异常: ") + e.what());
        } catch (...) {
            return error(channel::StatusCode::Internal, "hidden sink 回调发生未知异常");
        }
        ++hidden_generation_index;
        return channel::Status::success();
    };

    const auto prefill_begin = clock::now();
    std::vector<float> logits;
    std::vector<float> hidden;
    int off = start;
    const int chunk_limit = prefill_chunk();
    const int total = static_cast<int>(prompt.size());
    while (off < total) {
        const int end = next_chunk_end(media, off, total, chunk_limit);
        const int n = end - off;
        const bool last = end == total;
        std::vector<int32_t> chunk(prompt.begin() + off, prompt.begin() + off + n);
        const std::vector<MediaRows> rows = slice_media(media, off, n);
        std::vector<MediaUpload> uploads;
        const channel::Status st =
            run(chunk, off, pos.data() + static_cast<size_t>(off) * 4, last,
                last ? &logits : nullptr, rows.empty() ? nullptr : &rows, &uploads,
                last && has_hidden_sink ? &hidden : nullptr);
        if (!st.ok()) {
            return st;
        }
        if (last && has_hidden_sink) {
            const channel::Status est = emit_hidden(hidden, n - 1, total - 1, prompt.back());
            if (!est.ok()) {
                return est;
            }
        }
        off = end;
    }
    hidden.clear();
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
    bool first_emitted = false;
    for (int i = 0; i < budget; ++i) {
        if (cancel != nullptr && cancel->load(std::memory_order_acquire)) {
            out->gen_ms = ms_since(gen_begin);
            return error(channel::StatusCode::Canceled, "请求已取消");
        }
        const int32_t next = sample(logits, sampling, out->tokens);
        out->tokens.push_back(next);
        if (next == cfg_.eos_token) {
            out->stop = "eos";
            break;
        }
        if (std::find(stop_tokens.begin(), stop_tokens.end(), next) != stop_tokens.end()) {
            out->stop = "stop";
            break;
        }
        if (!first_emitted) {
            out->first_token_ms = ms_since(gen_begin);
            first_emitted = true;
        }
        if (on_token != nullptr && !(*on_token)(next)) {
            out->gen_ms = ms_since(gen_begin);
            return error(channel::StatusCode::Canceled, "流式输出被取消");
        }
        if (i + 1 >= budget) {
            break;
        }
        const int32_t gen_pos[4] = {logical, logical, logical, 0};
        std::vector<MediaUpload> uploads;
        const channel::Status st =
            run({next}, p0, gen_pos, true, &logits, nullptr, &uploads,
                has_hidden_sink ? &hidden : nullptr);
        if (!st.ok()) {
            return st;
        }
        if (has_hidden_sink) {
            const channel::Status est = emit_hidden(hidden, 0, p0, next);
            if (!est.ok()) {
                return est;
            }
        }
        ++p0;
        ++logical;
    }
    out->gen_ms = ms_since(gen_begin);
    return channel::Status::success();
}

channel::KvCapability Qwen3VLModel::kv_capability() const {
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

channel::Status Qwen3VLModel::generate(const channel::GenerateRequest& request,
                                       channel::GenerateResult* out) {
    return generate(request, out, GenerateParams{});
}

channel::Status Qwen3VLModel::generate(const channel::GenerateRequest& request,
                                       channel::GenerateResult* out,
                                       const GenerateParams& params) {
    if (out == nullptr) {
        return error(channel::StatusCode::InvalidArgument, "结果指针为空");
    }
    // 带图请求的 token 序列无法区分图片内容，用编码结果指纹参与前缀比对。
    const bool has_media = !request.media.empty();
    const uint64_t media_hash = kvstore::media_hash(request.media);
    const bool use_cache = kvstore::store().enabled() && !request.cache_key.empty();
    // 显式 seed 让同一条请求可复现（回归对比用）；0 表示沿用进程内随机序列。
    if (request.sampling.seed != 0) {
        rng_.seed(request.sampling.seed);
    }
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
    const channel::Status st = generate_range(
        request.prompt_tokens, start, request.max_tokens, request.sampling, request.stop_tokens,
        request.on_token ? &request.on_token : nullptr, request.cancel,
        has_media ? &request.media : nullptr, out, &params);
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

channel::Status Qwen3VLModel::compute_logits(
    const std::vector<int32_t>& prompt, std::vector<float>* logits,
    const std::vector<channel::MediaEmbedding>* media, std::vector<float>* hidden) {
    if (logits == nullptr || prompt.empty()) {
        return error(channel::StatusCode::InvalidArgument, "prompt 或输出为空");
    }
    std::vector<int32_t> pos;
    int logical = 0;
    const channel::Status pst = build_positions(prompt, media, &pos, &logical);
    if (!pst.ok()) {
        return pst;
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
        std::vector<MediaUpload> uploads;
        const channel::Status st =
            run(chunk, off, pos.data() + static_cast<size_t>(off) * 4, last,
                last ? logits : nullptr, rows.empty() ? nullptr : &rows, &uploads,
                last ? hidden : nullptr);
        if (!st.ok()) {
            return st;
        }
        off = end;
    }
    return channel::Status::success();
}

channel::Status Qwen3VLModel::capture_kv(std::vector<uint8_t>* out, int used) {
    if (out == nullptr || k_caches_.empty() || v_caches_.size() != k_caches_.size()) {
        return error(channel::StatusCode::Internal, "KV 缓存未就绪");
    }
    // 只保存前 used 个 token 的 KV：缓存按 n_ctx 分配，整段拷贝会让每次换标识都搬
    // 一大块显存，快照预算也会被空行吃掉。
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

channel::Status Qwen3VLModel::restore_kv(const std::vector<uint8_t>& state, int used) {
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

void Qwen3VLModel::park_snapshots() {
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

channel::Status Qwen3VLModel::encode_image(const channel::ImageInput& image,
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
    return vision_->encode_image(image.rgb, image.width, image.height, &out->values,
                                 &out->n_tokens, &out->grid_w, &out->grid_h);
}

channel::Status Qwen3VLModel::media_tokens(channel::MediaTokens* out) const {
    if (out == nullptr) {
        return error(channel::StatusCode::InvalidArgument, "图像 token 输出为空");
    }
    if (media_begin_token_ < 0 || media_end_token_ < 0) {
        return error(channel::StatusCode::Unsupported, "词表缺少图像边界 token");
    }
    out->begin = media_begin_token_;
    out->end = media_end_token_;
    out->placeholder = media_placeholder_token_;
    return channel::Status::success();
}

channel::Status Qwen3VLModel::encode_audio(const channel::AudioInput& audio,
                                           channel::MediaEmbedding* out) {
    if (audio_ == nullptr) {
        return error(channel::StatusCode::Unsupported, "模型未装载音频投影（mmproj）");
    }
    if (out == nullptr) {
        return error(channel::StatusCode::InvalidArgument, "音频输出指针为空");
    }
    if (audio.pcm == nullptr || audio.n_samples <= 0) {
        return error(channel::StatusCode::InvalidArgument, "音频 PCM 为空");
    }
    if (audio.sample_rate != 16000) {
        return error(channel::StatusCode::InvalidArgument,
                     "音频必须重采样为 16000 Hz 单声道 PCM");
    }
    *out = channel::MediaEmbedding{};
    out->linear_positions = true;
    return audio_->encode(audio.pcm, audio.n_samples, &out->values, &out->n_tokens);
}

channel::Status Qwen3VLModel::audio_tokens(channel::MediaTokens* out) const {
    if (out == nullptr) {
        return error(channel::StatusCode::InvalidArgument, "音频 token 输出为空");
    }
    if (audio_begin_token_ < 0 || audio_end_token_ < 0 || audio_placeholder_token_ < 0) {
        return error(channel::StatusCode::Unsupported, "词表缺少 Qwen3-ASR 音频边界 token");
    }
    out->begin = audio_begin_token_;
    out->end = audio_end_token_;
    out->placeholder = audio_placeholder_token_;
    return channel::Status::success();
}

channel::Status Qwen3VLModel::transcribe(const uint8_t* wav, size_t size, std::string* text) {
    if (audio_ == nullptr) {
        return error(channel::StatusCode::Unsupported, "模型未装载音频投影（mmproj）");
    }
    if (text == nullptr) {
        return error(channel::StatusCode::InvalidArgument, "转写输出为空");
    }
    std::vector<float> pcm;
    if (!Qwen3ASRAudioEncoder::decode_wav(wav, size, &pcm)) {
        return error(channel::StatusCode::InvalidArgument, "WAV 解码失败");
    }
    channel::MediaEmbedding embedding;
    const channel::Status est =
        encode_audio(channel::AudioInput{pcm.data(), static_cast<int>(pcm.size()), 16000},
                     &embedding);
    if (!est.ok()) {
        return est;
    }

    // 与参考一致：ChatML 一轮 user + 音频占位，再由 assistant 续写。
    std::vector<int32_t> prompt;
    channel::Status st = tokenize_ex("<|im_start|>user\n", false, true, &prompt);
    if (!st.ok()) {
        return st;
    }
    embedding.token_offset = static_cast<int>(prompt.size()) + 1;
    prompt.push_back(audio_begin_token_);
    prompt.insert(prompt.end(), static_cast<size_t>(embedding.n_tokens), audio_placeholder_token_);
    prompt.push_back(audio_end_token_);
    std::vector<int32_t> tail;
    st = tokenize_ex("<|im_end|>\n<|im_start|>assistant\n", false, true, &tail);
    if (!st.ok()) {
        return st;
    }
    prompt.insert(prompt.end(), tail.begin(), tail.end());

    channel::GenerateRequest req;
    req.prompt_tokens = prompt;
    req.media.push_back(std::move(embedding));
    req.max_tokens = 512;
    req.sampling.temperature = 0.0f;
    req.sampling.top_k = 1;
    req.sampling.top_p = 1.0f;
    req.sampling.min_p = 0.0f;
    channel::GenerateResult result;
    st = generate(req, &result);
    if (!st.ok()) {
        return st;
    }

    std::string raw;
    for (int32_t id : result.tokens) {
        if (id < 0 || id == cfg_.eos_token || id == audio_begin_token_ ||
            id == audio_end_token_ || id == audio_placeholder_token_) {
            continue;
        }
        std::string piece;
        if (token_piece(id, &piece).ok()) {
            raw += piece;
        }
    }
    // Qwen3-ASR 原始输出形如 "language Chinese<asr_text>正文"：
    // 语言标签只用于提示，正文从 <asr_text> 之后开始，不能把标签带进转写结果。
    constexpr char kAsrTextTag[] = "<asr_text>";
    if (const size_t tag = raw.find(kAsrTextTag); tag != std::string::npos) {
        raw.erase(0, tag + sizeof(kAsrTextTag) - 1);
    }
    const size_t begin = raw.find_first_not_of(" \t\r\n");
    const size_t end = raw.find_last_not_of(" \t\r\n");
    *text = begin == std::string::npos ? std::string() : raw.substr(begin, end - begin + 1);
    return channel::Status::success();
}

channel::Status Qwen3VLModel::embed_tokens(const std::vector<int32_t>& tokens,
                                           channel::EmbeddingResult* out) {
    if (out == nullptr) {
        return error(channel::StatusCode::InvalidArgument, "结果指针为空");
    }
    const int T = static_cast<int>(tokens.size());
    if (T <= 0) {
        return error(channel::StatusCode::InvalidArgument, "空 token 序列");
    }
    std::vector<int32_t> pos(static_cast<size_t>(T) * 4);
    for (int i = 0; i < T; ++i) {
        pos[static_cast<size_t>(i)] = i;
        pos[static_cast<size_t>(T) + static_cast<size_t>(i)] = i;
        pos[static_cast<size_t>(2) * T + static_cast<size_t>(i)] = i;
        pos[static_cast<size_t>(3) * T + static_cast<size_t>(i)] = 0;
    }
    std::vector<float> hidden;
    const channel::Status st = run(tokens, 0, pos.data(), false, nullptr, nullptr, nullptr, &hidden);
    if (!st.ok()) {
        return st;
    }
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
        for (float& value : out->values) {
            value *= inv;
        }
    }
    if (normalize_) {
        double sq = 0.0;
        for (float value : out->values) {
            sq += static_cast<double>(value) * value;
        }
        const float norm = static_cast<float>(std::sqrt(sq));
        if (norm > 0.0f) {
            for (float& value : out->values) {
                value /= norm;
            }
        }
    }
    out->dim = d;
    return channel::Status::success();
}

channel::Status Qwen3VLModel::embed(const std::string& text, channel::EmbeddingResult* out) {
    if (!tokenizer_) {
        return error(channel::StatusCode::NotLoaded, "分词器未加载");
    }
    std::vector<int32_t> tokens;
    tokenizer_->tokenize(text, true, false, &tokens);
    if (tokens.empty()) {
        return error(channel::StatusCode::InvalidArgument, "文本分词为空");
    }
    return embed_tokens(tokens, out);
}

channel::Status Qwen3VLModel::apply_chat_template(const std::string& vars_json,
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

channel::Status Qwen3VLModel::token_piece(int32_t id, std::string* out) const {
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
