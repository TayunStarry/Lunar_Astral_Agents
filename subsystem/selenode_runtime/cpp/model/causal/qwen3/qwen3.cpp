#include "model/qwen3.h"

#include "foundation/gguf_file.h"
#include "foundation/graph.h"
#include "foundation/mask.h"
#include "kvstore/kv_stats.h"
#include "kvstore/kv_store.h"
#include "model/runtime_types.h"
#include "model/sampling.h"
#include "operator/ops.h"

#include <algorithm>
#include <chrono>
#include <cmath>
#include <cstdio>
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
// （0.6B 在 32768 上约 3.7GB，是否装得下由显存决定，引擎不替配置做取舍）。
constexpr int kMaxKvContext = 32768;
constexpr int kPrefillChunk = 256;

// 快照恢复要整段拷贝 KV，前缀太短不如直接 prefill。
constexpr size_t kSnapshotMinPrefix = 64;

std::string layer_name(int layer, const char* suffix) {
    char buf[96];
    std::snprintf(buf, sizeof(buf), "blk.%d.%s", layer, suffix);
    return std::string(buf);
}

} // namespace

Qwen3Model::Qwen3Model() = default;

Qwen3Model::~Qwen3Model() { unload(); }

Context& Qwen3Model::work_context(size_t work_bytes, bool no_alloc) {
    if (!work_ || work_->size() < work_bytes) {
        work_ = std::make_unique<Context>(work_bytes, no_alloc);
    } else {
        work_->reset();
    }
    return *work_;
}

void Qwen3Model::unload() {
    // 先把活动会话落进全局仓库再释放 KV/后端：同一个指纹再次装载时快照还在库里。
    park_snapshots();
    fingerprint_.clear();
    session_key_.clear();
    session_tokens_.clear();
    session_valid_ = false;

    tokenizer_.reset();
    chat_template_.reset();
    chat_template_error_.clear();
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
    cfg_ = Qwen3Config{};
    cfg_.eos_token = -1;
}

channel::Status Qwen3Model::load(const channel::LoadConfig& config) {
    unload();

    std::string open_error;
    auto file = GgufFile::open(config.model_path, &open_error);
    if (!file) {
        return error(channel::StatusCode::InvalidArgument, open_error);
    }

    const std::string arch = file->kv_str("general.architecture");
    if (arch != "qwen3") {
        return error(channel::StatusCode::Unsupported, "只支持 qwen3 架构，实际: " + arch);
    }

    cfg_.n_layers = static_cast<int>(file->kv_u32("qwen3.block_count", 0));
    cfg_.n_embd = static_cast<int>(file->kv_u32("qwen3.embedding_length", 0));
    cfg_.n_ff = static_cast<int>(file->kv_u32("qwen3.feed_forward_length", 0));
    cfg_.n_head = static_cast<int>(file->kv_u32("qwen3.attention.head_count", 0));
    cfg_.n_head_kv = static_cast<int>(file->kv_u32("qwen3.attention.head_count_kv", 0));
    cfg_.head_dim = static_cast<int>(file->kv_u32("qwen3.attention.key_length",
                                                  cfg_.n_head > 0 ? cfg_.n_embd / cfg_.n_head : 0));
    cfg_.eps = file->kv_f32("qwen3.attention.layer_norm_rms_epsilon", 1e-6f);
    cfg_.rope_base = file->kv_f32("qwen3.rope.freq_base", 10000.0f);
    cfg_.rope_dims = static_cast<int>(
        file->kv_u32("qwen3.rope.dimension_count", static_cast<uint32_t>(cfg_.head_dim)));
    cfg_.n_ctx_train = static_cast<int>(file->kv_u32("qwen3.context_length", 4096));
    cfg_.eos_token = file->has_key("tokenizer.ggml.eos_token_id")
                         ? static_cast<int32_t>(file->kv_u32("tokenizer.ggml.eos_token_id", 0))
                         : -1;

    if (cfg_.n_layers <= 0 || cfg_.n_embd <= 0 || cfg_.n_head <= 0 || cfg_.n_head_kv <= 0 ||
        cfg_.head_dim <= 0) {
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
            // 节点表按最大模型规模预留，避免大层数模型的图触顶。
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
        // 未占用的 cell 会参与整段注意力（由掩码屏蔽），先清零避免 NaN 参与计算。
        kv_buf_.clear();

        // 用最坏情况（一个 prefill 分块 + 满上下文 KV 视图）预留计算缓冲，
        // 避免解码每步因掩码增长触发重新分配。
        Context measure(64ull << 20, /*no_alloc=*/true);
        Graph measure_graph(measure);
        auto mtok = measure.create_1d(DType::I32, kPrefillChunk, "tokens");
        auto mpos = measure.create_1d(DType::I32, kPrefillChunk, "pos");
        auto mmask = measure.create_2d(DType::F16, cfg_.n_ctx, kPrefillChunk, "mask");
        auto mkv_idx = measure.create_1d(DType::I64, kPrefillChunk, "kv_idx");
        std::vector<Tensor> mwrites;
        Tensor mfinal = build_forward(measure, mtok, mpos, mmask, mkv_idx, kPrefillChunk,
                                      cfg_.n_ctx, 0, &mwrites);
        Tensor mlast = op::view_2d(measure, mfinal, cfg_.n_embd, 1, mfinal.nb(1),
                                   static_cast<size_t>(kPrefillChunk - 1) * mfinal.nb(1), "last");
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
    return channel::Status::success();
}

channel::Status Qwen3Model::tokenize(const std::string& text, std::vector<int32_t>* out) {
    return tokenize_ex(text, false, true, out);
}

channel::Status Qwen3Model::tokenize_ex(const std::string& text, bool add_special,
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

Tensor Qwen3Model::build_forward(Context& ctx, const Tensor& tok, const Tensor& pos,
                                 const Tensor& mask, const Tensor& kv_idx, int T, int kv_total,
                                 int p0, std::vector<Tensor>* kv_writes) {
    std::vector<Tensor> writes;
    writes.reserve(static_cast<size_t>(cfg_.n_layers) * 2);

    Tensor cur = op::get_rows(ctx, token_embd_, tok, "embd");

    op::RopeConfig rope;
    rope.n_dims = cfg_.rope_dims;
    rope.type = op::RopeType::NeoX;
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
        q = op::rope(ctx, q, pos, rope, "q_rope");
        k = op::rope(ctx, k, pos, rope, "k_rope");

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
        Tensor attn = op::flash_attn_ext(ctx, qp, kp, vp, mask, attn_scale, 0.0f, 0.0f, "attn");
        attn = op::reshape_2d(ctx, attn, cfg_.head_dim * cfg_.n_head, T, "attn2d");
        Tensor proj = op::matmul(ctx, layer.attn_output, attn, "attn_out");
        cur = op::add(ctx, cur, proj, "cur_attn");

        Tensor xn = op::mul(ctx, op::rms_norm(ctx, cur, cfg_.eps), layer.ffn_norm, "ffn_norm");
        Tensor gate = op::matmul(ctx, layer.ffn_gate, xn, "ffn_gate");
        Tensor up = op::matmul(ctx, layer.ffn_up, xn, "ffn_up");
        Tensor act = op::mul(ctx, op::silu(ctx, gate), up, "ffn_act");
        Tensor down = op::matmul(ctx, layer.ffn_down, act, "ffn_down");
        cur = op::add(ctx, cur, down, "cur_ffn");
    }

    if (kv_writes != nullptr) {
        *kv_writes = std::move(writes);
    }
    return op::mul(ctx, op::rms_norm(ctx, cur, cfg_.eps), output_norm_, "output_norm");
}

channel::Status Qwen3Model::run(const std::vector<int32_t>& tokens, int p0, bool want_logits,
                                bool want_hidden, std::vector<float>* logits,
                                std::vector<float>* hidden) {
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
    // 图宽按 256 对齐到真实长度：未占用的 cell 由掩码屏蔽，短上下文时不必让注意力
    // 扫过整段缓存；同一 256 区间内图属性不变，可复用同一张 CUDA 图。
    const int kv_len = std::min(cfg_.n_ctx, ((p0 + T + 255) / 256) * 256);

    const bool use_gpu = backend_name_ != "cpu";
    // CPU 路径的中间张量全部落在上下文内存池，按每层每 token 的算子输出估算；
    // GPU 路径只建元数据，设备缓冲由调度器分配。
    size_t work_bytes = 64ull << 20;
    work_bytes += static_cast<size_t>(kv_len) * T * sizeof(sn_fp16_t);
    if (!use_gpu) {
        const int64_t q_dim = static_cast<int64_t>(cfg_.n_head) * cfg_.head_dim;
        const int64_t kv_dim = static_cast<int64_t>(cfg_.n_head_kv) * cfg_.head_dim;
        const int64_t per_token = static_cast<int64_t>(cfg_.n_layers) *
                                      (5 * q_dim + 8 * cfg_.n_embd + 5 * kv_dim +
                                       4 * cfg_.n_ff) +
                                  cfg_.n_embd;
        const size_t graph_bytes =
            static_cast<size_t>(T) * static_cast<size_t>(per_token) * sizeof(float);
        work_bytes += graph_bytes + graph_bytes / 4;
    }
    Context& ctx = work_context(work_bytes, use_gpu);
    Graph graph(ctx);

    auto tok = ctx.create_1d(DType::I32, T, "tokens");
    auto pos = ctx.create_1d(DType::I32, T, "pos");
    auto mask = ctx.create_2d(DType::F16, kv_len, T, "mask");
    auto kv_idx = ctx.create_1d(DType::I64, T, "kv_idx");

    // 设备后端在分配完成后才能写入张量，先准备主机侧输入。
    std::vector<int32_t> pos_host(static_cast<size_t>(T));
    std::vector<int64_t> kv_idx_host(static_cast<size_t>(T));
    for (int i = 0; i < T; ++i) {
        pos_host[static_cast<size_t>(i)] = p0 + i;
        kv_idx_host[static_cast<size_t>(i)] = p0 + i;
    }
    // 因果掩码：F16，0 表示可见，-inf 表示屏蔽（含尚未占用的 KV cell）。
    std::vector<sn_fp16_t> mask_host = MaskHost::causal(T, kv_len, p0);

    if (!use_gpu) {
        std::memcpy(tok.data(), tokens.data(), sizeof(int32_t) * static_cast<size_t>(T));
        std::memcpy(pos.data(), pos_host.data(), sizeof(int32_t) * static_cast<size_t>(T));
        std::memcpy(mask.data(), mask_host.data(),
                    sizeof(sn_fp16_t) * mask_host.size());
        std::memcpy(kv_idx.data(), kv_idx_host.data(), sizeof(int64_t) * kv_idx_host.size());
    }

    std::vector<Tensor> outputs;
    outputs.reserve(static_cast<size_t>(cfg_.n_layers) * 2 + 1);
    Tensor final = build_forward(ctx, tok, pos, mask, kv_idx, T, kv_len, p0, &outputs);

    Tensor result;
    size_t result_bytes = 0;
    void* result_dst = nullptr;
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
    } else if (want_hidden) {
        if (hidden == nullptr) {
            return error(channel::StatusCode::InvalidArgument, "hidden 输出为空");
        }
        result = final;
        outputs.push_back(result);
        hidden->resize(static_cast<size_t>(cfg_.n_embd) * static_cast<size_t>(T));
        result_dst = hidden->data();
        result_bytes = sizeof(float) * hidden->size();
    }

    if (!use_gpu) {
        if (!graph.compute(outputs, threads_)) {
            return error(channel::StatusCode::Backend, "前向计算失败");
        }
        if (result.valid()) {
            std::memcpy(result_dst, result.data(), result_bytes);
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
    mask.upload(mask_host.data(), 0,
                            sizeof(sn_fp16_t) * mask_host.size());
    kv_idx.upload(kv_idx_host.data(), 0,
                            sizeof(int64_t) * kv_idx_host.size());
    if (!sched_->compute(graph.raw())) {
        return error(channel::StatusCode::Backend, "前向计算失败");
    }
    if (result.valid()) {
        result.download(result_dst, 0, result_bytes);
    }
    return channel::Status::success();
}

int32_t Qwen3Model::sample(const std::vector<float>& logits,
                           const channel::SamplingConfig& sampling,
                           const std::vector<int32_t>& generated) {
    return sample_logits(logits, sampling, generated, &rng_);
}

channel::Status Qwen3Model::generate_tokens(const std::vector<int32_t>& prompt, int max_tokens,
                                            const channel::SamplingConfig& sampling,
                                            channel::GenerateResult* out) {
    return generate_range(prompt, 0, max_tokens, sampling, {}, nullptr, nullptr, out);
}

channel::Status Qwen3Model::generate_range(const std::vector<int32_t>& prompt, int start,
                                           int max_tokens,
                                           const channel::SamplingConfig& sampling,
                                           const std::vector<int32_t>& stop_tokens,
                                           const std::function<bool(int32_t)>* on_token,
                                           const std::atomic<bool>* cancel,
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
    // 后缀为空时至少重算最后一个 token，才能拿到下一 token 的 logits。
    if (start == static_cast<int>(prompt.size())) {
        start = std::max(0, start - 1);
    }
    // 实际复用的起点以收敛后的值为准（全量命中也要重算最后一个 token）。
    out->cached_tokens = start;

    const auto prefill_begin = clock::now();
    std::vector<float> logits;
    int off = start;
    const int chunk_limit = prefill_chunk();
    while (off < static_cast<int>(prompt.size())) {
        const int n = std::min(chunk_limit, static_cast<int>(prompt.size()) - off);
        const bool last = off + n == static_cast<int>(prompt.size());
        std::vector<int32_t> chunk(prompt.begin() + off, prompt.begin() + off + n);
        const channel::Status st = run(chunk, off, last, false, last ? &logits : nullptr, nullptr);
        if (!st.ok()) {
            return st;
        }
        off += n;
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
        const channel::Status st = run({next}, p0, true, false, &logits, nullptr);
        if (!st.ok()) {
            return st;
        }
        ++p0;
    }
    out->gen_ms = ms_since(gen_begin);
    return channel::Status::success();
}

channel::KvCapability Qwen3Model::kv_capability() const {
    channel::KvCapability cap;
    cap.truncatable = true;
    cap.append_only = false;
    cap.max_ctx = cfg_.n_ctx;
    cap.min_restore_tokens = static_cast<int32_t>(kSnapshotMinPrefix);
    cap.bytes_per_token =
        cfg_.n_ctx > 0 ? static_cast<int64_t>(kv_bytes_ / static_cast<size_t>(cfg_.n_ctx)) : 0;
    cap.media_sensitive = false;
    return cap;
}

channel::Status Qwen3Model::generate(const channel::GenerateRequest& request,
                                     channel::GenerateResult* out) {
    if (out == nullptr) {
        return error(channel::StatusCode::InvalidArgument, "结果指针为空");
    }
    const bool use_cache = kvstore::store().enabled() && !request.cache_key.empty();
    // 显式 seed 让同一条请求可复现（回归对比用）；0 表示沿用进程内随机序列。
    if (request.sampling.seed != 0) {
        rng_.seed(request.sampling.seed);
    }
    int start = 0;
    if (use_cache) {
        // 切换智能体前先把当前上下文落盘，避免被下一次 prefill 覆盖。
        if (session_valid_ && session_key_ != request.cache_key) {
            park_snapshots();
        }
        if (session_valid_ && session_key_ == request.cache_key) {
            start = static_cast<int>(kvstore::common_prefix(session_tokens_, request.prompt_tokens));
            if (start > 0) kvstore::stats().note(kvstore::Event::live_hit);
        }
        if (start <= 0) {
            kvstore::Entry snap;
            if (kvstore::store().take(fingerprint_, request.cache_key, &snap)) {
                const size_t common = kvstore::common_prefix(snap.tokens, request.prompt_tokens);
                const int64_t state_bytes = static_cast<int64_t>(snap.state.size());
                if (common >= kSnapshotMinPrefix &&
                    restore_kv(snap.state,
                               static_cast<int>(std::min<size_t>(snap.tokens.size(), cfg_.n_ctx)))
                        .ok()) {
                    session_key_ = request.cache_key;
                    session_priority_ = request.cache_priority;
                    session_tokens_.assign(
                        request.prompt_tokens.begin(),
                        request.prompt_tokens.begin() + static_cast<ptrdiff_t>(common));
                    session_valid_ = true;
                    start = static_cast<int>(common);
                    kvstore::stats().note(kvstore::Event::restored, state_bytes);
                } else if (common < kSnapshotMinPrefix) {
                    // 前缀太短：整段 KV 拷贝不如重新 prefill，快照放回库里。
                    kvstore::store().put(fingerprint_, request.cache_key, std::move(snap),
                                         request.cache_priority);
                    kvstore::stats().note(kvstore::Event::skip_short);
                } else {
                    // 尺寸不符：这张快照用不了，但其它标识的快照与本次请求无关。
                    kvstore::stats().note(kvstore::Event::dropped_bad);
                }
            } else {
                kvstore::stats().note(kvstore::Event::skip_missing);
            }
        }
    } else if (session_valid_) {
        // 未指定 cache_key 的请求会覆盖整段 KV，先把活动会话落盘。
        park_snapshots();
    }

    out->prompt_tokens = static_cast<int32_t>(request.prompt_tokens.size());
    out->cached_tokens = start;
    const channel::Status st =
        generate_range(request.prompt_tokens, start, request.max_tokens, request.sampling,
                       request.stop_tokens, request.on_token ? &request.on_token : nullptr,
                       request.cancel, out);
    if (!st.ok()) {
        return st;
    }
    if (use_cache) {
        session_key_ = request.cache_key;
        session_priority_ = request.cache_priority;
        session_tokens_ = request.prompt_tokens;
        session_tokens_.insert(session_tokens_.end(), out->tokens.begin(), out->tokens.end());
        session_valid_ = true;
    }
    return st;
}

channel::Status Qwen3Model::capture_kv(std::vector<uint8_t>* out, int used) {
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

channel::Status Qwen3Model::restore_kv(const std::vector<uint8_t>& state, int used) {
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

void Qwen3Model::park_snapshots() {
    if (!session_valid_) {
        return;
    }
    // 一次性调用（优先级 0）的上下文只在同一标识的连续调用内有效，不落快照。
    if (session_priority_ >= 1 && !session_key_.empty() && kvstore::store().enabled()) {
        kvstore::Entry snap;
        snap.tokens = session_tokens_;
        if (capture_kv(&snap.state,
                       static_cast<int>(std::min<size_t>(session_tokens_.size(), cfg_.n_ctx)))
                .ok()) {
            const int64_t saved_bytes = static_cast<int64_t>(snap.state.size());
            if (kvstore::store().put(fingerprint_, session_key_, std::move(snap),
                                     session_priority_)) {
                kvstore::stats().note(kvstore::Event::saved, saved_bytes);
            }
        }
    }
    session_valid_ = false;
    session_key_.clear();
    session_tokens_.clear();
    session_priority_ = 0;
}

channel::Status Qwen3Model::compute_logits(const std::vector<int32_t>& prompt,
                                           std::vector<float>* logits) {
    if (logits == nullptr || prompt.empty()) {
        return error(channel::StatusCode::InvalidArgument, "prompt 或输出为空");
    }
    int off = 0;
    const int chunk_limit = prefill_chunk();
    while (off < static_cast<int>(prompt.size())) {
        const int n = std::min(chunk_limit, static_cast<int>(prompt.size()) - off);
        const bool last = off + n == static_cast<int>(prompt.size());
        std::vector<int32_t> chunk(prompt.begin() + off, prompt.begin() + off + n);
        const channel::Status st = run(chunk, off, last, false, last ? logits : nullptr, nullptr);
        if (!st.ok()) {
            return st;
        }
        off += n;
    }
    return channel::Status::success();
}

channel::Status Qwen3Model::embed_tokens(const std::vector<int32_t>& tokens,
                                         channel::EmbeddingResult* out) {
    if (out == nullptr) {
        return error(channel::StatusCode::InvalidArgument, "结果指针为空");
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

channel::Status Qwen3Model::embed(const std::string& text, channel::EmbeddingResult* out) {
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

channel::Status Qwen3Model::apply_chat_template(const std::string& vars_json, std::string* out) {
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

channel::Status Qwen3Model::token_piece(int32_t id, std::string* out) const {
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
