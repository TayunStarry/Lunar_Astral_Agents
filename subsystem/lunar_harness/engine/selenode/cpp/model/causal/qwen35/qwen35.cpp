#include "selenode/model/qwen35.h"

#include "selenode/foundation/gguf_file.h"
#include "selenode/foundation/graph.h"
#include "selenode/foundation/mask.h"
#include "selenode/model/kv_snapshot.h"
#include "selenode/model/runtime_types.h"
#include "selenode/model/sampling.h"
#include "selenode/operator/ops.h"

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

// 27B 混合模型：KV（16 层）+ DeltaNet 卷积/循环状态 + MTP 层 KV 都在同一块持久缓冲里，
// 上下文上限收敛到 32K，避免一次占满显存。
constexpr int kMaxKvContext = 32768;
constexpr int kMaxGraphNodes = 32768;

// 快照恢复要整段拷贝 KV 与循环状态，前缀太短不如直接 prefill。
constexpr size_t kSnapshotMinPrefix = 64;

// 混合架构（DeltaNet 循环状态）不能只复用一段公共前缀：循环状态只能整段
// 前进、不能回退，因此只接受「快照确实是请求前缀」的复用。
bool is_prefix(const std::vector<int32_t>& prefix, const std::vector<int32_t>& full) {
    return prefix.size() <= full.size() &&
           std::equal(prefix.begin(), prefix.end(), full.begin());
}

int32_t argmax_id(const std::vector<float>& values) {
    int32_t best = 0;
    for (size_t i = 1; i < values.size(); ++i) {
        if (values[i] > values[static_cast<size_t>(best)]) {
            best = static_cast<int32_t>(i);
        }
    }
    return best;
}

// 验证批次里按列取 argmax（一列就是一个位置的完整词表分布）。
int32_t argmax_span(const float* values, int64_t n) {
    int32_t best = 0;
    for (int64_t i = 1; i < n; ++i) {
        if (values[i] > values[best]) {
            best = static_cast<int32_t>(i);
        }
    }
    return best;
}

std::string layer_name(int layer, const char* suffix) {
    char buf[128];
    std::snprintf(buf, sizeof(buf), "blk.%d.%s", layer, suffix);
    return std::string(buf);
}

bool ends_with(const std::string& text, const std::string& suffix) {
    return text.size() >= suffix.size() &&
           text.compare(text.size() - suffix.size(), suffix.size(), suffix) == 0;
}

// GGUF 里的 int32 数组既可能是 INT32 也可能是 UINT32。
bool read_i32_array(const GgufFile& file, const char* key, std::vector<int32_t>* out) {
    if (!file.has_key(key)) {
        return false;
    }
    const size_t n = file.arr_n(key);
    const gguf_type type = file.arr_type(key);
    if (type != GGUF_TYPE_INT32 && type != GGUF_TYPE_UINT32) {
        return false;
    }
    const void* raw = file.arr_data(key);
    out->resize(n);
    if (type == GGUF_TYPE_INT32) {
        std::memcpy(out->data(), raw, sizeof(int32_t) * n);
    } else {
        const auto* u = static_cast<const uint32_t*>(raw);
        for (size_t i = 0; i < n; ++i) {
            (*out)[i] = static_cast<int32_t>(u[i]);
        }
    }
    return true;
}

} // namespace

Qwen35Model::Qwen35Model() = default;

Qwen35Model::~Qwen35Model() { unload(); }

Context& Qwen35Model::work_context(size_t work_bytes, bool no_alloc) {
    if (!work_ || work_->size() < work_bytes) {
        work_ = std::make_unique<Context>(work_bytes, no_alloc);
    } else {
        work_->reset();
    }
    return *work_;
}

void Qwen35Model::unload() {
    park_snapshots();
    if (!fingerprint_.empty() && snapshots_.enabled()) {
        kv_snapshot_registry().put(fingerprint_, std::move(snapshots_));
        snapshots_ = KvSnapshotCache{};
    }
    fingerprint_.clear();
    session_key_.clear();
    session_tokens_.clear();
    session_media_ = 0;
    session_valid_ = false;

    tokenizer_.reset();
    chat_template_.reset();
    chat_template_error_.clear();
    vision_.reset();
    media_begin_token_ = -1;
    media_end_token_ = -1;
    media_placeholder_token_ = 0;
    sched_.reset();
    sched_reserved_ = false;
    layers_.clear();
    k_caches_.clear();
    v_caches_.clear();
    conv_states_.clear();
    ssm_states_.clear();
    spec_conv_.clear();
    spec_ssm_.clear();
    token_embd_ = Tensor();
    output_norm_ = Tensor();
    output_ = Tensor();
    hdmd_rot_ = Tensor();
    hdmd_signs_.clear();
    folded_weights_.clear();
    token_embd_folded_ = false;
    state_buf_ = Buffer();
    host_state_buf_ = Buffer();
    weights_buf_ = Buffer();
    host_weights_buf_ = Buffer();
    state_ctx_.reset();
    host_state_ctx_.reset();
    kv_bytes_ = 0;
    kv_k_type_ = DType::F16;
    kv_v_type_ = DType::F16;
    weights_.reset();
    host_weights_.reset();
    work_.reset();
    mtp_work_.reset();
    gpu_.reset();
    cpu_.reset();
    backend_name_ = "cpu";
    cfg_ = Qwen35Config{};
    cfg_.eos_token = -1;
    meta_prefix_ = "qwen35";
    gpu_layers_ = 0;
}

channel::Status Qwen35Model::load(const channel::LoadConfig& config) {
    unload();

    std::string open_error;
    auto file = GgufFile::open(config.model_path, &open_error);
    if (!file) {
        return error(channel::StatusCode::InvalidArgument, open_error);
    }

    const std::string arch = file->kv_str("general.architecture");
    if (arch != "qwen35" && arch != "qwen35moe") {
        return error(channel::StatusCode::Unsupported, "只支持 qwen35/qwen35moe 架构，实际: " + arch);
    }
    meta_prefix_ = arch;
    const auto meta = [&](const char* key, uint32_t def) {
        return file->kv_u32((meta_prefix_ + "." + key).c_str(), def);
    };
    const auto meta_f32 = [&](const char* key, float def) {
        return file->kv_f32((meta_prefix_ + "." + key).c_str(), def);
    };

    cfg_.n_layer_all = static_cast<int>(meta("block_count", 0));
    cfg_.n_embd = static_cast<int>(meta("embedding_length", 0));
    cfg_.n_ff = static_cast<int>(meta("feed_forward_length", 0));
    cfg_.n_head = static_cast<int>(meta("attention.head_count", 0));
    cfg_.n_head_kv = static_cast<int>(meta("attention.head_count_kv", 0));
    cfg_.head_dim = static_cast<int>(meta("attention.key_length",
                                          cfg_.n_head > 0 ? cfg_.n_embd / cfg_.n_head : 0));
    cfg_.eps = meta_f32("attention.layer_norm_rms_epsilon", 1e-6f);
    cfg_.rope_base = meta_f32("rope.freq_base", 1e7f);
    cfg_.rope_dims = static_cast<int>(meta("rope.dimension_count",
                                           static_cast<uint32_t>(cfg_.head_dim)));
    cfg_.rope_mode = 8;  // SN_ROPE_TYPE_MROPE
    cfg_.n_ctx_train = static_cast<int>(meta("context_length", 4096));
    cfg_.eos_token = file->has_key("tokenizer.ggml.eos_token_id")
                         ? static_cast<int32_t>(file->kv_u32("tokenizer.ggml.eos_token_id", 0))
                         : -1;

    cfg_.ssm_conv_kernel = static_cast<int>(meta("ssm.conv_kernel", 4));
    cfg_.ssm_inner = static_cast<int>(meta("ssm.inner_size", 0));
    cfg_.ssm_state = static_cast<int>(meta("ssm.state_size", 0));
    cfg_.ssm_dt_rank = static_cast<int>(meta("ssm.time_step_rank", 0));
    cfg_.ssm_group = static_cast<int>(meta("ssm.group_count", 0));
    cfg_.full_attention_interval = static_cast<int>(meta("full_attention_interval", 4));

    if (arch == "qwen35moe") {
        cfg_.has_moe = true;
        cfg_.n_expert = static_cast<int>(meta("expert_count", 0));
        cfg_.n_expert_used = static_cast<int>(meta("expert_used_count", 0));
        cfg_.n_ff_exp = static_cast<int>(meta("expert_feed_forward_length", 0));
        cfg_.n_ff_shexp = static_cast<int>(meta("expert_shared_feed_forward_length", 0));
        if (cfg_.n_expert <= 0 || cfg_.n_expert_used <= 0 || cfg_.n_ff_exp <= 0) {
            return error(channel::StatusCode::Internal, "qwen35moe 专家超参数不完整");
        }
        if (cfg_.n_expert_used > cfg_.n_expert) {
            return error(channel::StatusCode::Internal, "expert_used_count 大于 expert_count");
        }
    }

    if (cfg_.n_layer_all <= 0 || cfg_.n_embd <= 0 || cfg_.n_head <= 0 || cfg_.n_head_kv <= 0 ||
        cfg_.head_dim <= 0) {
        return error(channel::StatusCode::Internal, "GGUF 超参数不完整");
    }

    // 主干层数 = 总层数 - MTP 层数；MTP 层在主干之后。
    int nextn = static_cast<int>(meta("nextn_predict_layers", 0));
    if (nextn <= 0) {
        const std::string probe = layer_name(cfg_.n_layer_all - 1, "nextn.eh_proj.weight");
        if (file->find_tensor(probe) != nullptr) {
            nextn = 1;
        }
    }
    cfg_.n_layers = cfg_.n_layer_all - nextn;
    cfg_.has_mtp = nextn > 0;

    {
        std::vector<int32_t> sections;
        if (read_i32_array(*file, (meta_prefix_ + ".rope.dimension_sections").c_str(),
                           &sections)) {
            for (size_t i = 0; i < sections.size() && i < 4; ++i) {
                cfg_.rope_sections[i] = sections[i];
            }
        }
    }

    const int want_ctx = config.n_ctx > 0 ? config.n_ctx : 4096;
    cfg_.n_ctx = std::min(want_ctx, std::min(cfg_.n_ctx_train, kMaxKvContext));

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

    pooling_ = config.pooling.empty() ? "mean" : config.pooling;
    normalize_ = config.normalize;
    embedding_ = config.embedding;
    threads_ = config.threads;
    mtp_draft_max_ = config.spec_draft_max;
    mtp_active_ = cfg_.has_mtp && config.spec_draft_max > 0;

    // Hadamard 折叠元数据。
    const bool hadamard = file->has_key("prism.hadamard.block_size");
    if (hadamard) {
        cfg_.hdmd_enabled = true;
        cfg_.hdmd_block = static_cast<int>(file->kv_u32("prism.hadamard.block_size", 0));
        cfg_.hdmd_gdn_v_grouped = file->kv_bool("prism.hadamard.gdn_v_grouped", false);
        const size_t n_names = file->arr_n("prism.hadamard.weight_names");
        for (size_t i = 0; i < n_names; ++i) {
            const char* name = file->arr_str("prism.hadamard.weight_names", i);
            if (name != nullptr) {
                folded_weights_.insert(name);
            }
        }
        const size_t n_inv = file->arr_n("prism.hadamard.inverse_weight_names");
        for (size_t i = 0; i < n_inv; ++i) {
            const char* name = file->arr_str("prism.hadamard.inverse_weight_names", i);
            if (name != nullptr && std::string(name) == "token_embd.weight") {
                token_embd_folded_ = true;
            }
        }
    }

    // 快照 fingerprint：模型文件 + 上下文长度 + 结构参数。
    {
        std::error_code ec;
        const uintmax_t file_size = std::filesystem::file_size(config.model_path, ec);
        const std::string key = config.model_path + "|" + std::to_string(ec ? 0 : file_size) + "|" +
                                std::to_string(cfg_.n_ctx) + "|" + std::to_string(cfg_.n_layers) +
                                "|" + std::to_string(cfg_.n_head_kv) + "|" +
                                std::to_string(cfg_.head_dim) + "|" + dtype_name(kv_k_type_) +
                                "|" + dtype_name(kv_v_type_) + "|" + meta_prefix_;
        char buf[32];
        std::snprintf(buf, sizeof(buf), "%llx",
                      static_cast<unsigned long long>(std::hash<std::string>{}(key)));
        fingerprint_ = buf;
    }
    snapshots_ = KvSnapshotCache{};
    snapshots_.configure(static_cast<int64_t>(config.kv_prefix_cache_mb) * 1024 * 1024);
    if (snapshots_.enabled()) {
        KvSnapshotCache parked;
        if (kv_snapshot_registry().take(fingerprint_, &parked)) {
            snapshots_ = std::move(parked);
            snapshots_.configure(static_cast<int64_t>(config.kv_prefix_cache_mb) * 1024 * 1024);
        }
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
            if (!sched_->init({gpu_.raw(), cpu_.raw()}, kMaxGraphNodes, true)) {
                return error(channel::StatusCode::Backend, "图调度器初始化失败");
            }
        }
    }

    const bool use_gpu = backend_name_ != "cpu";

    // MoE 整层放置：前置层（注意力 + 专家）进显存，其余层整体下沉主机内存。
    // 这是 12GB 单卡装载 18GB 模型的唯一可行切法；专家级混排在调度器里会按层反复
    // GPU↔CPU 切换，实测比整层下沉慢一个数量级。
    gpu_layers_ = use_gpu ? std::clamp(config.n_gpu_layers, 0, cfg_.n_layer_all) : 0;
    const bool split_weights = use_gpu && cfg_.has_moe && gpu_layers_ < cfg_.n_layer_all;

    // 权重：GPU 只建元数据；CPU 把整份权重读入主机内存池。
    size_t weight_data_bytes = 0;
    for (const auto& info : file->tensors()) {
        weight_data_bytes += info.size + 4096;
    }
    weight_data_bytes += 32ull << 20;
    const size_t weight_ctx_bytes =
        use_gpu ? (64ull << 20) + file->tensors().size() * 512 : weight_data_bytes;
    weights_ = std::make_unique<Context>(weight_ctx_bytes, use_gpu);
    if (split_weights) {
        host_weights_ = std::make_unique<Context>(weight_ctx_bytes, true);
    }

    struct PendingUpload {
        sn_tensor* tensor = nullptr;
        const void* data = nullptr;
        size_t size = 0;
    };
    std::vector<PendingUpload> pending;

    std::string missing;
    std::string bad_type;
    auto bind = [&](const std::string& name, bool host = false) -> Tensor {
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
        Context& target = host ? *host_weights_ : *weights_;
        Tensor t = target.create_raw(info->type, info->n_dims, info->ne, name.c_str());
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
        output_ = token_embd_;
    }

    layers_.resize(static_cast<size_t>(cfg_.n_layer_all));
    for (int i = 0; i < cfg_.n_layers && missing.empty() && bad_type.empty(); ++i) {
        Layer& layer = layers_[static_cast<size_t>(i)];
        layer.recurrent = ((i + 1) % cfg_.full_attention_interval != 0);
        const bool host = split_weights && i >= gpu_layers_;
        layer.attn_norm = bind(layer_name(i, "attn_norm.weight"), host);
        layer.attn_post_norm = bind(layer_name(i, "post_attention_norm.weight"), host);
        if (cfg_.has_moe) {
            layer.ffn_gate_inp = bind(layer_name(i, "ffn_gate_inp.weight"), host);
            layer.ffn_gate_inp_shexp = bind(layer_name(i, "ffn_gate_inp_shexp.weight"), host);
            layer.ffn_gate_exps = bind(layer_name(i, "ffn_gate_exps.weight"), host);
            layer.ffn_up_exps = bind(layer_name(i, "ffn_up_exps.weight"), host);
            layer.ffn_down_exps = bind(layer_name(i, "ffn_down_exps.weight"), host);
            layer.ffn_gate_shexp = bind(layer_name(i, "ffn_gate_shexp.weight"), host);
            layer.ffn_up_shexp = bind(layer_name(i, "ffn_up_shexp.weight"), host);
            layer.ffn_down_shexp = bind(layer_name(i, "ffn_down_shexp.weight"), host);
        } else {
            layer.ffn_gate = bind(layer_name(i, "ffn_gate.weight"), host);
            layer.ffn_up = bind(layer_name(i, "ffn_up.weight"), host);
            layer.ffn_down = bind(layer_name(i, "ffn_down.weight"), host);
        }
        if (layer.recurrent) {
            layer.attn_qkv = bind(layer_name(i, "attn_qkv.weight"), host);
            layer.attn_gate = bind(layer_name(i, "attn_gate.weight"), host);
            layer.ssm_conv1d = bind(layer_name(i, "ssm_conv1d.weight"), host);
            layer.ssm_dt = bind(layer_name(i, "ssm_dt.bias"), host);
            layer.ssm_a = bind(layer_name(i, "ssm_a"), host);
            layer.ssm_alpha = bind(layer_name(i, "ssm_alpha.weight"), host);
            layer.ssm_beta = bind(layer_name(i, "ssm_beta.weight"), host);
            layer.ssm_norm = bind(layer_name(i, "ssm_norm.weight"), host);
            layer.ssm_out = bind(layer_name(i, "ssm_out.weight"), host);
        } else {
            layer.attn_q = bind(layer_name(i, "attn_q.weight"), host);
            layer.attn_k = bind(layer_name(i, "attn_k.weight"), host);
            layer.attn_v = bind(layer_name(i, "attn_v.weight"), host);
            layer.attn_output = bind(layer_name(i, "attn_output.weight"), host);
            layer.q_norm = bind(layer_name(i, "attn_q_norm.weight"), host);
            layer.k_norm = bind(layer_name(i, "attn_k_norm.weight"), host);
        }
    }
    if (cfg_.has_mtp && missing.empty()) {
        Layer& layer = layers_[static_cast<size_t>(cfg_.n_layers)];
        layer.recurrent = false;
        const int il = cfg_.n_layers;
        const bool host = split_weights && il >= gpu_layers_;
        layer.attn_norm = bind(layer_name(il, "attn_norm.weight"), host);
        layer.attn_post_norm = bind(layer_name(il, "post_attention_norm.weight"), host);
        layer.attn_q = bind(layer_name(il, "attn_q.weight"), host);
        layer.attn_k = bind(layer_name(il, "attn_k.weight"), host);
        layer.attn_v = bind(layer_name(il, "attn_v.weight"), host);
        layer.attn_output = bind(layer_name(il, "attn_output.weight"), host);
        layer.q_norm = bind(layer_name(il, "attn_q_norm.weight"), host);
        layer.k_norm = bind(layer_name(il, "attn_k_norm.weight"), host);
        if (cfg_.has_moe) {
            layer.ffn_gate_inp = bind(layer_name(il, "ffn_gate_inp.weight"), host);
            layer.ffn_gate_inp_shexp = bind(layer_name(il, "ffn_gate_inp_shexp.weight"), host);
            layer.ffn_gate_exps = bind(layer_name(il, "ffn_gate_exps.weight"), host);
            layer.ffn_up_exps = bind(layer_name(il, "ffn_up_exps.weight"), host);
            layer.ffn_down_exps = bind(layer_name(il, "ffn_down_exps.weight"), host);
            layer.ffn_gate_shexp = bind(layer_name(il, "ffn_gate_shexp.weight"), host);
            layer.ffn_up_shexp = bind(layer_name(il, "ffn_up_shexp.weight"), host);
            layer.ffn_down_shexp = bind(layer_name(il, "ffn_down_shexp.weight"), host);
        } else {
            layer.ffn_gate = bind(layer_name(il, "ffn_gate.weight"), host);
            layer.ffn_up = bind(layer_name(il, "ffn_up.weight"), host);
            layer.ffn_down = bind(layer_name(il, "ffn_down.weight"), host);
        }
        layer.nextn_eh_proj = bind(layer_name(il, "nextn.eh_proj.weight"), host);
        layer.nextn_enorm = bind(layer_name(il, "nextn.enorm.weight"), host);
        layer.nextn_hnorm = bind(layer_name(il, "nextn.hnorm.weight"), host);
        layer.nextn_shared_head_norm = bind(layer_name(il, "nextn.shared_head_norm.weight"), host);
    }
    if (!bad_type.empty()) {
        return error(channel::StatusCode::Unsupported, bad_type);
    }
    if (!missing.empty()) {
        return error(channel::StatusCode::Internal, "GGUF 缺少张量: " + missing);
    }
    cfg_.n_vocab = static_cast<int>(token_embd_.ne(1));

    // Hadamard 旋转矩阵与 signs（GGUF 只存 signs，矩阵在装载时生成）。
    std::vector<std::vector<float>> sign_host;
    std::vector<int> sign_widths;
    std::vector<float> rot_host;
    if (cfg_.hdmd_enabled && cfg_.hdmd_block > 0) {
        const std::string sign_mode = file->kv_str("prism.hadamard.sign_mode");
        if (sign_mode == "explicit") {
            std::vector<int32_t> widths;
            std::vector<int32_t> values;
            if (!read_i32_array(*file, "prism.hadamard.sign_widths", &widths) ||
                !read_i32_array(*file, "prism.hadamard.sign_values", &values)) {
                return error(channel::StatusCode::Internal, "hadamard signs 缺失或不合法");
            }
            size_t off = 0;
            sign_host.resize(widths.size());
            for (size_t i = 0; i < widths.size(); ++i) {
                const int width = widths[i];
                if (width <= 0 || off + static_cast<size_t>(width) > values.size()) {
                    return error(channel::StatusCode::Internal, "hadamard sign 宽度不合法");
                }
                sign_host[i].resize(static_cast<size_t>(width));
                for (int k = 0; k < width; ++k) {
                    sign_host[i][static_cast<size_t>(k)] =
                        values[off + static_cast<size_t>(k)] < 0 ? -1.0f : 1.0f;
                }
                off += static_cast<size_t>(width);
                sign_widths.push_back(width);
            }
        }
        const int block = cfg_.hdmd_block;
        rot_host.resize(static_cast<size_t>(block) * block);
        const float scale = 1.0f / std::sqrt(static_cast<float>(block));
        for (int row = 0; row < block; ++row) {
            for (int col = 0; col < block; ++col) {
                uint32_t parity = static_cast<uint32_t>(row & col);
                parity ^= parity >> 16;
                parity ^= parity >> 8;
                parity ^= parity >> 4;
                parity ^= parity >> 2;
                parity ^= parity >> 1;
                rot_host[static_cast<size_t>(row) * block + col] =
                    (parity & 1) ? -scale : scale;
            }
        }

        hdmd_rot_ = weights_->create_2d(DType::F32, block, block, "prism.hadamard.rot");
        if (!hdmd_rot_.valid()) {
            return error(channel::StatusCode::Internal, "hadamard 旋转矩阵创建失败");
        }
        if (use_gpu) {
            pending.push_back({hdmd_rot_.raw(), rot_host.data(),
                               rot_host.size() * sizeof(float)});
        } else {
            std::memcpy(hdmd_rot_.data(), rot_host.data(), rot_host.size() * sizeof(float));
        }
        for (size_t i = 0; i < sign_widths.size(); ++i) {
            Tensor t = weights_->create_1d(DType::F32, sign_widths[i], "prism.hadamard.signs");
            if (!t.valid()) {
                return error(channel::StatusCode::Internal, "hadamard signs 创建失败");
            }
            const size_t bytes = sign_host[i].size() * sizeof(float);
            if (use_gpu) {
                pending.push_back({t.raw(), sign_host[i].data(), bytes});
            } else {
                std::memcpy(t.data(), sign_host[i].data(), bytes);
            }
            hdmd_signs_[sign_widths[i]] = t;
        }
    }

    if (use_gpu) {
        weights_buf_ = gpu_.alloc_tensors(*weights_);
        if (!weights_buf_.valid()) {
            return error(channel::StatusCode::Backend, "权重显存分配失败");
        }
        weights_buf_.set_usage(SN_BACKEND_BUFFER_USAGE_WEIGHTS);
        if (host_weights_) {
            host_weights_buf_ = cpu_.alloc_tensors(*host_weights_);
            if (!host_weights_buf_.valid()) {
                return error(channel::StatusCode::Backend, "专家权重主机内存分配失败");
            }
        }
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

    // 视觉投影（mmproj）：Qwen3.5 与 Qwen3-VL 共用融合式视觉塔。
    if (!config.mmproj_path.empty()) {
        vision_ = std::make_unique<Qwen3VLVisionEncoder>();
        const channel::Status vst = vision_->load(config.mmproj_path, backend_name_, threads_);
        if (!vst.ok()) {
            vision_.reset();
            return vst;
        }
        if (vision_->feature_dim() != embd_width()) {
            return error(channel::StatusCode::Unsupported,
                         "mmproj 视觉输出维度与文本隐藏维度不匹配");
        }
        media_begin_token_ = tokenizer_->token_id("<|vision_start|>");
        media_end_token_ = tokenizer_->token_id("<|vision_end|>");
        media_placeholder_token_ = tokenizer_->token_id("<|image_pad|>");
        if (media_begin_token_ < 0 || media_end_token_ < 0 || media_placeholder_token_ < 0) {
            return error(channel::StatusCode::Unsupported, "词表缺少 Qwen3.5 图像标记");
        }
    }

    // 持久状态：全注意力层 KV（F16 / Q8_0）+ DeltaNet 卷积/循环状态（F32）+ MTP KV。
    const size_t k_row = dtype_row_size(kv_k_type_, cfg_.head_dim);
    const size_t v_row = dtype_row_size(kv_v_type_, cfg_.head_dim);
    const size_t kv_per_layer =
        (k_row + v_row) * static_cast<size_t>(cfg_.n_head_kv) * static_cast<size_t>(cfg_.n_ctx);
    const size_t conv_bytes =
        static_cast<size_t>(cfg_.ssm_conv_kernel - 1) * conv_dim() * sizeof(float);
    const size_t ssm_bytes =
        static_cast<size_t>(cfg_.ssm_state) * cfg_.ssm_state * cfg_.ssm_dt_rank * sizeof(float);
    size_t state_data_bytes = 64ull << 20;
    int n_full = 0;
    int n_delta = 0;
    for (int i = 0; i < cfg_.n_layer_all; ++i) {
        if (layers_[static_cast<size_t>(i)].recurrent) {
            ++n_delta;
        } else {
            ++n_full;
        }
    }
    state_data_bytes += static_cast<size_t>(n_full) * kv_per_layer;
    state_data_bytes +=
        static_cast<size_t>(n_delta) *
        (conv_bytes + ssm_bytes + conv_bytes * static_cast<size_t>(kSpecMaxDraft + 2));
    if (cfg_.has_mtp) {
        // 投机解码的循环状态候选槽（K 份快照 + 回退用的第 0 份）。
        state_data_bytes +=
            static_cast<size_t>(n_delta) * ssm_bytes * static_cast<size_t>(kSpecMaxDraft + 1);
    }
    const size_t state_ctx_bytes = use_gpu ? (32ull << 20) : state_data_bytes;
    state_ctx_ = std::make_unique<Context>(state_ctx_bytes, use_gpu);
    if (split_weights) {
        host_state_ctx_ = std::make_unique<Context>(32ull << 20, true);
    }

    k_caches_.resize(static_cast<size_t>(cfg_.n_layer_all));
    v_caches_.resize(static_cast<size_t>(cfg_.n_layer_all));
    conv_states_.resize(static_cast<size_t>(cfg_.n_layer_all));
    ssm_states_.resize(static_cast<size_t>(cfg_.n_layer_all));
    spec_conv_.resize(static_cast<size_t>(cfg_.n_layer_all));
    spec_ssm_.resize(static_cast<size_t>(cfg_.n_layer_all));
    for (int i = 0; i < cfg_.n_layer_all; ++i) {
        Context& sctx = (split_weights && i >= gpu_layers_) ? *host_state_ctx_ : *state_ctx_;
        if (layers_[static_cast<size_t>(i)].recurrent) {
            conv_states_[static_cast<size_t>(i)] =
                sctx.create_1d(DType::F32, static_cast<int64_t>(cfg_.ssm_conv_kernel - 1) *
                                                 conv_dim(), "conv_state");
            ssm_states_[static_cast<size_t>(i)] =
                sctx.create_1d(DType::F32, static_cast<int64_t>(cfg_.ssm_state) *
                                                 cfg_.ssm_state * cfg_.ssm_dt_rank,
                                "ssm_state");
            if (cfg_.has_mtp) {
                // 投机解码的候选槽：卷积要 j=0..T（T ≤ 草稿上限+1），循环状态要 s=0..T-1。
                spec_conv_[static_cast<size_t>(i)] = sctx.create_1d(
                    DType::F32, static_cast<int64_t>(cfg_.ssm_conv_kernel - 1) * conv_dim() *
                                    (kSpecMaxDraft + 2),
                    "spec_conv");
                spec_ssm_[static_cast<size_t>(i)] = sctx.create_1d(
                    DType::F32, static_cast<int64_t>(cfg_.ssm_state) * cfg_.ssm_state *
                                    cfg_.ssm_dt_rank * (kSpecMaxDraft + 1),
                    "spec_ssm");
            }
        } else {
            k_caches_[static_cast<size_t>(i)] =
                sctx.create_3d(kv_k_type_, cfg_.head_dim, cfg_.n_head_kv, cfg_.n_ctx,
                               "k_cache");
            v_caches_[static_cast<size_t>(i)] =
                sctx.create_3d(kv_v_type_, cfg_.head_dim, cfg_.n_head_kv, cfg_.n_ctx,
                               "v_cache");
        }
    }

    kv_bytes_ = 0;
    for (int i = 0; i < cfg_.n_layer_all; ++i) {
        const Tensor& k = k_caches_[static_cast<size_t>(i)];
        const Tensor& v = v_caches_[static_cast<size_t>(i)];
        if (k.valid()) {
            kv_bytes_ += k.bytes();
        }
        if (v.valid()) {
            kv_bytes_ += v.bytes();
        }
    }

    auto clear_tensor = [&](Tensor& t) {
        if (!t.valid()) {
            return;
        }
        if (use_gpu) {
            return;  // 缓冲整体清零在下面统一做
        }
        std::memset(t.data(), 0, t.bytes());
    };

    if (use_gpu) {
        if (gpu_layers_ > 0) {
            state_buf_ = gpu_.alloc_tensors(*state_ctx_);
            if (!state_buf_.valid()) {
                return error(channel::StatusCode::Backend, "状态显存分配失败");
            }
            state_buf_.clear();
        }
        if (host_state_ctx_) {
            host_state_buf_ = cpu_.alloc_tensors(*host_state_ctx_);
            if (!host_state_buf_.valid()) {
                return error(channel::StatusCode::Backend, "状态主机内存分配失败");
            }
            host_state_buf_.clear();
        }

        // 用最坏情况（一个 prefill 分块 + 满上下文 KV 视图）预留计算缓冲。
        Context measure(128ull << 20, /*no_alloc=*/true);
        Graph measure_graph(measure, kMaxGraphNodes);
        auto mtok = measure.create_1d(DType::I32, prefill_chunk(), "tokens");
        auto mpos = measure.create_1d(DType::I32, prefill_chunk() * 4, "pos");
        auto mmask = measure.create_2d(DType::F16, cfg_.n_ctx, prefill_chunk(), "mask");
        auto mkv_idx = measure.create_1d(DType::I64, prefill_chunk(), "kv_idx");
        std::vector<Tensor> mwrites;
        Tensor mfinal = build_forward(measure, mtok, mpos, mmask, mkv_idx, prefill_chunk(),
                                      cfg_.n_ctx, 0, nullptr, nullptr, &mwrites);
        std::vector<Tensor> mex = mwrites;
        mex.push_back(mfinal);
        if (!measure_graph.build(mex) || !sched_->reserve(measure_graph.raw())) {
            return error(channel::StatusCode::Backend, "CUDA 计算缓冲预留失败");
        }
        if (cfg_.has_mtp) {
            // 投机验证批次：T = 草稿上限 + 1，同时带状态快照与 MTP 层。
            const int spec_t = kSpecMaxDraft + 1;
            Context sctx_measure(128ull << 20, /*no_alloc=*/true);
            Graph sgraph(sctx_measure, kMaxGraphNodes);
            auto stok = sctx_measure.create_1d(DType::I32, spec_t, "tokens");
            auto spos = sctx_measure.create_1d(DType::I32, spec_t * 4, "pos");
            auto smask = sctx_measure.create_2d(DType::F16, cfg_.n_ctx, spec_t, "mask");
            auto skv_idx = sctx_measure.create_1d(DType::I64, spec_t, "kv_idx");
            SpecSnapshots sspec;
            sspec.ssm.resize(static_cast<size_t>(cfg_.n_layer_all));
            sspec.conv.resize(static_cast<size_t>(cfg_.n_layer_all));
            std::vector<float> sprev(static_cast<size_t>(cfg_.n_embd), 0.0f);
            std::vector<MediaUpload> suploads;
            std::vector<Tensor> swrites;
            Tensor sfinal = build_forward(sctx_measure, stok, spos, smask, skv_idx, spec_t,
                                          cfg_.n_ctx, 1, nullptr, &suploads, &swrites, spec_t,
                                          &sspec, sprev.data());
            swrites.push_back(sfinal);
            if (!sgraph.build(swrites) || !sched_->reserve(sgraph.raw())) {
                return error(channel::StatusCode::Backend, "CUDA 投机缓冲预留失败");
            }
        }
        sched_reserved_ = true;
    } else {
        for (auto& v : k_caches_) clear_tensor(v);
        for (auto& v : v_caches_) clear_tensor(v);
        for (auto& v : conv_states_) clear_tensor(v);
        for (auto& v : ssm_states_) clear_tensor(v);
    }
    return channel::Status::success();
}

channel::Status Qwen35Model::tokenize(const std::string& text, std::vector<int32_t>* out) {
    return tokenize_ex(text, false, true, out);
}

channel::Status Qwen35Model::tokenize_ex(const std::string& text, bool add_special,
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

Tensor Qwen35Model::hadamard_input(Context& ctx, Tensor x, const Tensor& w,
                                   const std::string& weight_name, int T) {
    if (!cfg_.hdmd_enabled || folded_weights_.count(weight_name) == 0) {
        return x;
    }
    const int width = static_cast<int>(w.ne(0));
    if (width <= 0 || cfg_.hdmd_block <= 0 || width % cfg_.hdmd_block != 0) {
        return x;
    }

    // ssm_out 的折叠用的是 grouped 头序，运行时输入是 tiled 头序，先重排。
    if (cfg_.hdmd_gdn_v_grouped && ends_with(weight_name, "ssm_out.weight") &&
        cfg_.ssm_group > 0 && cfg_.ssm_dt_rank % cfg_.ssm_group == 0) {
        const int perm_hd = width / cfg_.ssm_dt_rank;
        const int perm_nk = cfg_.ssm_group;
        const int perm_rep = cfg_.ssm_dt_rank / cfg_.ssm_group;
        x = op::cont(ctx, x);
        x = op::reshape_4d(ctx, x, perm_hd, perm_nk, perm_rep, T);
        x = op::permute(ctx, x, 0, 2, 1, 3);
        x = op::cont(ctx, x);
        x = op::reshape_2d(ctx, x, width, T);
    }

    if (!x.is_contiguous()) {
        x = op::cont(ctx, x);
    }
    const auto sign_it = hdmd_signs_.find(width);
    if (sign_it != hdmd_signs_.end()) {
        x = op::mul(ctx, x, sign_it->second, "hdmd_signs");
    }
    const int blocks = width / cfg_.hdmd_block;
    Tensor r = op::reshape_2d(ctx, x, cfg_.hdmd_block, static_cast<int64_t>(blocks) * T,
                              "hdmd_blocks");
    r = op::matmul(ctx, hdmd_rot_, r, "hdmd_rot");
    return op::reshape_2d(ctx, r, width, T, "hdmd_out");
}

Tensor Qwen35Model::hadamard_inverse_embedding(Context& ctx, Tensor x, int T) {
    if (!cfg_.hdmd_enabled || !token_embd_folded_ || cfg_.hdmd_block <= 0) {
        return x;
    }
    const int width = cfg_.n_embd;
    if (width % cfg_.hdmd_block != 0) {
        return x;
    }
    if (!x.is_contiguous()) {
        x = op::cont(ctx, x);
    }
    const int blocks = width / cfg_.hdmd_block;
    Tensor r = op::reshape_2d(ctx, x, cfg_.hdmd_block, static_cast<int64_t>(blocks) * T,
                              "inv_blocks");
    r = op::matmul(ctx, hdmd_rot_, r, "inv_rot");
    x = op::reshape_2d(ctx, r, width, T, "inv_out");
    const auto sign_it = hdmd_signs_.find(width);
    if (sign_it != hdmd_signs_.end()) {
        x = op::mul(ctx, x, sign_it->second, "inv_signs");
    }
    return x;
}

Tensor Qwen35Model::build_attention_layer(Context& ctx, const Layer& layer, const Tensor& x,
                                          const Tensor& pos, const Tensor& mask,
                                          const Tensor& kv_idx, int T, int kv_total, int p0, int il,
                                          std::vector<Tensor>* writes) {
    const int q_dim = cfg_.head_dim * cfg_.n_head;
    const int kv_dim = cfg_.head_dim * cfg_.n_head_kv;

    Tensor q_full = op::matmul(
        ctx, layer.attn_q,
        hadamard_input(ctx, x, layer.attn_q, layer_name(il, "attn_q.weight"), T), "q_full");
    // 每个头内是 [q(head_dim) | gate(head_dim)] 交错。
    const size_t head_stride = static_cast<size_t>(cfg_.head_dim) * 2 * sizeof(float);
    Tensor q = op::view_3d(ctx, q_full, cfg_.head_dim, cfg_.n_head, T, head_stride,
                           q_full.nb(1), 0, "q");
    Tensor gate = op::view_3d(ctx, q_full, cfg_.head_dim, cfg_.n_head, T, head_stride,
                              q_full.nb(1), static_cast<size_t>(cfg_.head_dim) * sizeof(float),
                              "gate");

    Tensor k = op::matmul(
        ctx, layer.attn_k,
        hadamard_input(ctx, x, layer.attn_k, layer_name(il, "attn_k.weight"), T), "k");
    Tensor v = op::matmul(
        ctx, layer.attn_v,
        hadamard_input(ctx, x, layer.attn_v, layer_name(il, "attn_v.weight"), T), "v");

    q = op::mul(ctx, op::rms_norm(ctx, q, cfg_.eps), layer.q_norm, "q_norm");
    k = op::reshape_3d(ctx, k, cfg_.head_dim, cfg_.n_head_kv, T, "k3");
    k = op::mul(ctx, op::rms_norm(ctx, k, cfg_.eps), layer.k_norm, "k_norm");
    v = op::reshape_3d(ctx, v, cfg_.head_dim, cfg_.n_head_kv, T, "v3");

    op::RopeMultiConfig rope;
    rope.n_dims = cfg_.rope_dims;
    for (int s = 0; s < 4; ++s) {
        rope.sections[s] = cfg_.rope_sections[s];
    }
    rope.type = static_cast<op::RopeType>(cfg_.rope_mode);
    rope.n_ctx_orig = cfg_.n_ctx_train;
    rope.freq_base = cfg_.rope_base;
    q = op::rope_multi(ctx, q, pos, rope, "q_rope");
    k = op::rope_multi(ctx, k, pos, rope, "k_rope");

    Tensor& k_cache = k_caches_[static_cast<size_t>(il)];
    Tensor& v_cache = v_caches_[static_cast<size_t>(il)];
    // 按行号索引写入：节点形状与地址逐 token 不变，后端才能整步回放。
    const int64_t kv_row = static_cast<int64_t>(cfg_.head_dim) * cfg_.n_head_kv;
    writes->push_back(op::set_rows(ctx, op::reshape_2d(ctx, k_cache, kv_row, cfg_.n_ctx),
                                   op::reshape_2d(ctx, k, kv_row, T), kv_idx, "k_write"));
    writes->push_back(op::set_rows(ctx, op::reshape_2d(ctx, v_cache, kv_row, cfg_.n_ctx),
                                   op::reshape_2d(ctx, v, kv_row, T), kv_idx, "v_write"));

    Tensor k_all = op::view_3d(ctx, k_cache, cfg_.head_dim, cfg_.n_head_kv, kv_total,
                               k_cache.nb(1), k_cache.nb(2), 0, "k_all");
    Tensor v_all = op::view_3d(ctx, v_cache, cfg_.head_dim, cfg_.n_head_kv, kv_total,
                               v_cache.nb(1), v_cache.nb(2), 0, "v_all");

    Tensor qp = op::permute(ctx, q, 0, 2, 1, 3, "q_perm");
    Tensor kp = op::permute(ctx, k_all, 0, 2, 1, 3, "k_perm");
    Tensor vp = op::permute(ctx, v_all, 0, 2, 1, 3, "v_perm");
    const float scale = 1.0f / std::sqrt(static_cast<float>(cfg_.head_dim));
    Tensor attn = op::flash_attn_ext(ctx, qp, kp, vp, mask, scale, 0.0f, 0.0f, "attn");
    attn = op::reshape_2d(ctx, attn, q_dim, T, "attn2d");

    Tensor gate2d = op::cont(ctx, gate, "gate_cont");
    gate2d = op::reshape_2d(ctx, gate2d, q_dim, T, "gate2d");
    attn = op::mul(ctx, attn, op::sigmoid(ctx, gate2d, "gate_sigmoid"), "attn_gated");

    return op::matmul(
        ctx, layer.attn_output,
        hadamard_input(ctx, attn, layer.attn_output, layer_name(il, "attn_output.weight"), T),
        "attn_proj");
}

Tensor Qwen35Model::build_delta_layer(Context& ctx, const Layer& layer, const Tensor& x, int T,
                                      int il, std::vector<Tensor>* writes, int snapshots,
                                      SpecSnapshots* spec) {
    const int conv_dim = this->conv_dim();
    const int head_k = cfg_.ssm_state;
    const int n_k = cfg_.ssm_group;
    const int n_v = cfg_.ssm_dt_rank;
    const int head_v = cfg_.ssm_state;
    const int key_dim = head_k * n_k;
    const int value_dim = head_v * n_v;

    Tensor qkv = op::matmul(
        ctx, layer.attn_qkv,
        hadamard_input(ctx, x, layer.attn_qkv, layer_name(il, "attn_qkv.weight"), T), "qkv");
    Tensor z = op::matmul(
        ctx, layer.attn_gate,
        hadamard_input(ctx, x, layer.attn_gate, layer_name(il, "attn_gate.weight"), T), "z");

    Tensor beta = op::matmul(
        ctx, layer.ssm_beta,
        hadamard_input(ctx, x, layer.ssm_beta, layer_name(il, "ssm_beta.weight"), T), "beta");
    beta = op::sigmoid(ctx, op::reshape_4d(ctx, beta, 1, n_v, T, 1, "beta4"), "beta_sig");

    Tensor alpha = op::matmul(
        ctx, layer.ssm_alpha,
        hadamard_input(ctx, x, layer.ssm_alpha, layer_name(il, "ssm_alpha.weight"), T), "alpha");
    alpha = op::reshape_3d(ctx, alpha, n_v, T, 1, "alpha3");
    alpha = op::add(ctx, alpha, layer.ssm_dt, "alpha_bias");
    alpha = op::softplus(ctx, alpha, "alpha_softplus");
    Tensor gate = op::mul(ctx, alpha, layer.ssm_a, "delta_gate");
    gate = op::reshape_4d(ctx, gate, 1, n_v, T, 1, "gate4");

    // 卷积：历史 3 行 + 当前 token 行，沿通道做 4 抽头短卷积。
    Tensor& conv_state = conv_states_[static_cast<size_t>(il)];
    Tensor cs3 = op::reshape_3d(ctx, conv_state, cfg_.ssm_conv_kernel - 1, conv_dim, 1,
                                "conv_state3");
    Tensor qkv_t = op::transpose(ctx, qkv, "qkv_t");
    Tensor conv_input = op::concat(ctx, cs3, qkv_t, "conv_input");

    Tensor last = op::view_3d(ctx, conv_input, cfg_.ssm_conv_kernel - 1, conv_dim, 1,
                              conv_input.nb(1), conv_input.nb(2),
                              static_cast<size_t>(T) * sizeof(float), "conv_last");
    Tensor cell = op::view_2d(ctx, conv_state,
                              static_cast<int64_t>(cfg_.ssm_conv_kernel - 1) * conv_dim, 1,
                              conv_state.nb(1), 0, "conv_cell");
    writes->push_back(op::cpy(ctx, last, cell, "conv_store"));

    Tensor conv = op::ssm_conv(ctx, conv_input, layer.ssm_conv1d, "conv");
    Tensor conv_silu = op::silu(ctx, conv, "conv_silu");

    Tensor q_conv = op::view_3d(ctx, conv_silu, head_k, n_k, T,
                                static_cast<size_t>(head_k) * sizeof(float), conv_silu.nb(1), 0,
                                "q_conv");
    Tensor k_conv = op::view_3d(ctx, conv_silu, head_k, n_k, T,
                                static_cast<size_t>(head_k) * sizeof(float), conv_silu.nb(1),
                                static_cast<size_t>(key_dim) * sizeof(float), "k_conv");
    Tensor v_conv = op::view_3d(ctx, conv_silu, head_v, n_v, T,
                                static_cast<size_t>(head_v) * sizeof(float), conv_silu.nb(1),
                                static_cast<size_t>(2 * key_dim) * sizeof(float), "v_conv");

    const float l2_scale = 1.0f / std::sqrt(static_cast<float>(head_k));
    q_conv = op::scale(ctx, op::rms_norm(ctx, q_conv, cfg_.eps / static_cast<float>(head_k)),
                       l2_scale, "q_l2");
    k_conv = op::scale(ctx, op::rms_norm(ctx, k_conv, cfg_.eps / static_cast<float>(head_k)),
                       l2_scale, "k_l2");

    Tensor& ssm_state = ssm_states_[static_cast<size_t>(il)];
    Tensor state = op::reshape_4d(ctx, ssm_state, head_v, head_v, n_v, 1, "state4");
    // K 份状态快照：slot 0 是推进后的最终状态，slot s 是回退 s 个 token 的状态。
    // 投机解码验证批次里用它把「只接受前 keep 个」的状态取回来。
    const int64_t snap_count = spec != nullptr ? static_cast<int64_t>(snapshots) : 1;
    Tensor gdn =
        op::gated_delta_net(ctx, q_conv, k_conv, v_conv, gate, beta, state, snap_count, "gdn");

    const size_t scores_bytes = static_cast<size_t>(head_v) * n_v * T * sizeof(float);
    const size_t state_bytes = static_cast<size_t>(head_v) * head_v * n_v * sizeof(float);
    Tensor scores = op::view_4d(ctx, gdn, head_v, n_v, T, 1,
                                static_cast<size_t>(head_v) * sizeof(float),
                                static_cast<size_t>(head_v) * n_v * sizeof(float),
                                scores_bytes, 0, "gdn_scores");
    Tensor new_state = op::view_4d(
        ctx, gdn, head_v, head_v, n_v, 1, static_cast<size_t>(head_v) * sizeof(float),
        static_cast<size_t>(head_v) * head_v * sizeof(float), state_bytes, scores_bytes,
        "gdn_state");
    Tensor state_cell = op::view_2d(ctx, ssm_state, ssm_state.ne(0), 1, ssm_state.nb(1), 0,
                                    "state_cell");
    writes->push_back(op::cpy(ctx, new_state, state_cell, "state_store"));

    if (spec != nullptr) {
        // 状态快照必须落在持久槽里：gdn 的输出在工作区，整图算完后会被后续层复用，
        // 而回退发生在图外，只能读图内已经搬走的那一份。
        const int64_t state_elems =
            static_cast<int64_t>(head_v) * head_v * n_v;
        Tensor& ssm_slots = spec_ssm_[static_cast<size_t>(il)];
        spec->ssm[static_cast<size_t>(il)].resize(static_cast<size_t>(snap_count));
        for (int64_t s = 0; s < snap_count; ++s) {
            Tensor src = op::view_1d(
                ctx, gdn, state_elems, scores_bytes + static_cast<size_t>(s) * state_bytes,
                "ssm_snap");
            Tensor dst = op::view_1d(ctx, ssm_slots, state_elems,
                                     static_cast<size_t>(s) * state_bytes, "ssm_slot");
            writes->push_back(op::cpy(ctx, src, dst, "ssm_snap_store"));
            spec->ssm[static_cast<size_t>(il)][static_cast<size_t>(s)] = dst;
        }
        // 卷积状态：每个「已处理 j 个 token」的三行都落到持久候选槽，回退时整块搬运。
        const int rows = cfg_.ssm_conv_kernel - 1;
        Tensor& slots = spec_conv_[static_cast<size_t>(il)];
        spec->conv[static_cast<size_t>(il)].resize(static_cast<size_t>(T) + 1);
        for (int j = 0; j <= T; ++j) {
            Tensor src = op::view_3d(ctx, conv_input, rows, conv_dim, 1, conv_input.nb(1),
                                     conv_input.nb(2), static_cast<size_t>(j) * sizeof(float),
                                     "conv_snap");
            Tensor dst = op::view_3d(
                ctx, slots, rows, conv_dim, 1, static_cast<size_t>(rows) * sizeof(float),
                slots.nb(1),
                static_cast<size_t>(j) * static_cast<size_t>(rows) * conv_dim * sizeof(float),
                "conv_slot");
            writes->push_back(op::cpy(ctx, src, dst, "conv_snap_store"));
            spec->conv[static_cast<size_t>(il)][static_cast<size_t>(j)] = op::view_1d(
                ctx, slots, static_cast<int64_t>(rows) * conv_dim,
                static_cast<size_t>(j) * static_cast<size_t>(rows) * conv_dim * sizeof(float),
                "conv_slot_flat");
        }
    }

    Tensor z3 = op::reshape_3d(ctx, z, head_v, n_v, T, "z3");
    Tensor normed = op::mul(ctx, op::rms_norm(ctx, scores, cfg_.eps), layer.ssm_norm, "gdn_norm");
    Tensor gated = op::mul(ctx, normed, op::silu(ctx, z3, "z_silu"), "gdn_gated");
    Tensor final2d = op::reshape_2d(ctx, gated, value_dim, T, "gdn_out");

    return op::matmul(
        ctx, layer.ssm_out,
        hadamard_input(ctx, final2d, layer.ssm_out, layer_name(il, "ssm_out.weight"), T),
        "delta_out");
}

Tensor Qwen35Model::build_dense_ffn(Context& ctx, const Layer& layer, const Tensor& x, int T,
                                    int il, const char* prefix) {
    const std::string gate_name = layer_name(il, "ffn_gate.weight");
    const std::string up_name = layer_name(il, "ffn_up.weight");
    const std::string down_name = layer_name(il, "ffn_down.weight");
    const std::string tag = std::string(prefix) + "_";
    Tensor hd_gate = hadamard_input(ctx, x, layer.ffn_gate, gate_name, T);
    Tensor hd_up = hadamard_input(ctx, x, layer.ffn_up, up_name, T);
    Tensor gate = op::matmul(ctx, layer.ffn_gate, hd_gate, (tag + "gate").c_str());
    Tensor up = op::matmul(ctx, layer.ffn_up, hd_up, (tag + "up").c_str());
    Tensor act = op::mul(ctx, op::silu(ctx, gate, (tag + "silu").c_str()), up, (tag + "act").c_str());
    Tensor hd_down = hadamard_input(ctx, act, layer.ffn_down, down_name, T);
    return op::matmul(ctx, layer.ffn_down, hd_down, (tag + "down").c_str());
}

Tensor Qwen35Model::build_moe_ffn(Context& ctx, const Layer& layer, const Tensor& x, int T, int il) {
    const int64_t n_embd = cfg_.n_embd;
    const int64_t n_expert = cfg_.n_expert;
    const int64_t n_used = cfg_.n_expert_used;

    // 路由：softmax(全专家 logits) → top-k → 归一化。
    Tensor logits = op::matmul(ctx, layer.ffn_gate_inp, x, "moe_logits");  // [n_expert, T]
    Tensor probs = op::softmax(ctx, logits, "moe_probs");
    Tensor selected = op::top_k(ctx, probs, cfg_.n_expert_used, "moe_topk");  // [k, T]
    Tensor probs3 = op::reshape_3d(ctx, probs, 1, n_expert, T, "moe_probs3");
    Tensor weights = op::get_rows(ctx, probs3, selected, "moe_weights");  // [1, k, T]

    Tensor w2 = op::reshape_2d(ctx, weights, n_used, T, "moe_weights2");  // [k, T]
    Tensor wsum = op::sum_rows(ctx, w2, "moe_weights_sum");                // [1, T]
    wsum = op::clamp(ctx, wsum, 6.103515625e-5f, std::numeric_limits<float>::infinity(),
                     "moe_weights_sum_clamp");
    w2 = op::div(ctx, w2, wsum, "moe_weights_norm");
    weights = op::reshape_3d(ctx, w2, 1, n_used, T, "moe_weights3");

    // 专家 GEMM：b 固定为 [n_embd, 1, T]，输出 [n_ff, k, T]。
    Tensor cur = op::reshape_3d(ctx, x, n_embd, 1, T, "moe_cur");
    Tensor up = op::mul_mat_id(ctx, layer.ffn_up_exps, cur, selected, "moe_up");
    Tensor gate = op::mul_mat_id(ctx, layer.ffn_gate_exps, cur, selected, "moe_gate");
    cur = op::mul(ctx, op::silu(ctx, gate, "moe_silu"), up, "moe_act");
    Tensor experts = op::mul_mat_id(ctx, layer.ffn_down_exps, cur, selected, "moe_down");
    experts = op::mul(ctx, experts, weights, "moe_weighted");  // [n_embd, k, T]

    // 逐专家切片相加（与参考实现的聚合顺序一致）。
    Tensor moe_out = op::view_2d(ctx, experts, n_embd, T, experts.nb(2), 0, "moe_exp0");
    for (int64_t i = 1; i < n_used; ++i) {
        Tensor part = op::view_2d(ctx, experts, n_embd, T, experts.nb(2),
                                  static_cast<size_t>(i) * experts.nb(1), "moe_exp");
        moe_out = op::add(ctx, moe_out, part, "moe_sum");
    }

    // 共享专家：dense FFN 输出再乘 sigmoid(x·gate_inp_shexp)。
    if (layer.ffn_up_shexp.valid()) {
        Tensor gate_name_t = layer.ffn_gate_shexp;
        Tensor up_name_t = layer.ffn_up_shexp;
        Tensor down_name_t = layer.ffn_down_shexp;
        Tensor sh_gate = op::matmul(ctx, gate_name_t, x, "shexp_gate");
        Tensor sh_up = op::matmul(ctx, up_name_t, x, "shexp_up");
        Tensor sh_act = op::mul(ctx, op::silu(ctx, sh_gate, "shexp_silu"), sh_up, "shexp_act");
        Tensor sh = op::matmul(ctx, down_name_t, sh_act, "shexp_down");
        Tensor sh_gate_inp = op::matmul(ctx, layer.ffn_gate_inp_shexp, x, "shexp_gate_inp");
        sh_gate_inp = op::sigmoid(ctx, sh_gate_inp, "shexp_gate_sigmoid");
        moe_out = op::add(ctx, moe_out, op::mul(ctx, sh, sh_gate_inp, "shexp_gated"), "moe_out");
    }
    return moe_out;
}

Tensor Qwen35Model::build_forward(Context& ctx, const Tensor& tok, const Tensor& pos,
                                  const Tensor& mask, const Tensor& kv_idx, int T, int kv_total,
                                  int p0, const std::vector<MediaRows>* media,
                                  std::vector<MediaUpload>* uploads,
                                  std::vector<Tensor>* writes, int snapshots,
                                  SpecSnapshots* spec, const float* mtp_prev_h,
                                  Tensor* pre_norm_hidden) {
    Tensor cur = op::get_rows(ctx, token_embd_, tok, "embd");
    cur = hadamard_inverse_embedding(ctx, cur, T);
    // 图像嵌入直接替换对应行的最终输入嵌入（Hadamard 逆变换之后）。
    if (media != nullptr) {
        for (const MediaRows& rows : *media) {
            if (rows.n <= 0 || rows.data == nullptr) {
                continue;
            }
            Tensor src = ctx.create_2d(DType::F32, embd_width(), rows.n, "media_embd");
            cur = op::set_2d(ctx, cur, src, cur.nb(1),
                             static_cast<size_t>(rows.offset) * cur.nb(1), "media_write");
            if (uploads != nullptr) {
                uploads->push_back({src, rows.data,
                                    sizeof(float) * static_cast<size_t>(embd_width()) *
                                        static_cast<size_t>(rows.n)});
            }
        }
    }

    for (int i = 0; i < cfg_.n_layers; ++i) {
        const Layer& layer = layers_[static_cast<size_t>(i)];
        Tensor inp_sa = cur;
        Tensor x = op::mul(ctx, op::rms_norm(ctx, cur, cfg_.eps), layer.attn_norm, "attn_norm");
        Tensor layer_out =
            layer.recurrent
                ? build_delta_layer(ctx, layer, x, T, i, writes, snapshots, spec)
                : build_attention_layer(ctx, layer, x, pos, mask, kv_idx, T, kv_total, p0, i,
                                        writes);
        cur = op::add(ctx, layer_out, inp_sa, "attn_res");

        Tensor ffn_res = cur;
        Tensor xn = op::mul(ctx, op::rms_norm(ctx, cur, cfg_.eps), layer.attn_post_norm,
                            "post_norm");

        Tensor down = cfg_.has_moe ? build_moe_ffn(ctx, layer, xn, T, i)
                                   : build_dense_ffn(ctx, layer, xn, T, i, "ffn");
        cur = op::add(ctx, down, ffn_res, "ffn_res");
    }

    Tensor final = op::mul(ctx, op::rms_norm(ctx, cur, cfg_.eps), output_norm_, "output_norm");
    if (pre_norm_hidden != nullptr && cfg_.has_mtp) {
        *pre_norm_hidden = final;
    }

    // 投机解码：MTP 层与主干在同一张图里跑，顺便刷新它自己的 KV 缓存。
    // 与参考实现一致：位置 p 的 MTP 输入是 (h_p, token_p)，h_p 取本位置
    // output_norm 之后的隐藏状态（MTP 自己会再做 hnorm），输出预测 p+1。
    if (cfg_.has_mtp) {
        build_mtp_block(ctx, final, tok, pos, mask, kv_idx, p0, T, kv_total, writes, nullptr,
                        false);
    }
    return final;
}

Tensor Qwen35Model::build_mtp_block(Context& ctx, const Tensor& h_prev, const Tensor& tok,
                                    const Tensor& pos, const Tensor& mask, const Tensor& kv_idx,
                                    int p0, int T, int kv_total, std::vector<Tensor>* writes,
                                    Tensor* hidden_out, bool want_logits) {
    const int il = cfg_.n_layers;
    const Layer& layer = layers_[static_cast<size_t>(il)];

    Tensor tok_embd = op::get_rows(ctx, token_embd_, tok, "mtp_tok_embd");
    tok_embd = hadamard_inverse_embedding(ctx, tok_embd, T);
    Tensor e_norm = op::mul(ctx, op::rms_norm(ctx, tok_embd, cfg_.eps), layer.nextn_enorm,
                            "mtp_enorm");
    Tensor h_norm = op::mul(ctx, op::rms_norm(ctx, h_prev, cfg_.eps), layer.nextn_hnorm,
                            "mtp_hnorm");
    Tensor cat = op::concat(ctx, e_norm, h_norm, "mtp_concat");
    Tensor cur = op::matmul(ctx, layer.nextn_eh_proj, cat, "mtp_eh_proj");

    Tensor inp_sa = cur;
    Tensor x = op::mul(ctx, op::rms_norm(ctx, cur, cfg_.eps), layer.attn_norm, "mtp_attn_norm");
    Tensor attn =
        build_attention_layer(ctx, layer, x, pos, mask, kv_idx, T, kv_total, p0, il, writes);
    cur = op::add(ctx, attn, inp_sa, "mtp_attn_res");

    Tensor ffn_res = cur;
    Tensor xn = op::mul(ctx, op::rms_norm(ctx, cur, cfg_.eps), layer.attn_post_norm,
                        "mtp_post_norm");
    Tensor down = cfg_.has_moe ? build_moe_ffn(ctx, layer, xn, T, il)
                               : build_dense_ffn(ctx, layer, xn, T, il, "mtp_ffn");
    cur = op::add(ctx, down, ffn_res, "mtp_ffn_res");

    Tensor hn = op::mul(ctx, op::rms_norm(ctx, cur, cfg_.eps), layer.nextn_shared_head_norm,
                        "mtp_head_norm");
    if (hidden_out != nullptr) {
        // 多步草稿要复用本块的隐藏状态：下一步的输入是 (h'_k, d_k)。
        *hidden_out = hn;
    }
    if (!want_logits) {
        return Tensor();
    }
    // 草稿只需要批次最后一个位置的词表分布。
    Tensor last = op::view_2d(ctx, hn, cfg_.n_embd, 1, hn.nb(1),
                              static_cast<size_t>(T - 1) * hn.nb(1), "mtp_last");
    Tensor head_in = hadamard_input(ctx, last, output_, "output.weight", 1);
    return op::matmul(ctx, output_, head_in, "mtp_logits");
}

channel::Status Qwen35Model::mtp_forward(const std::vector<float>& h_last, int32_t token, int pos,
                                         std::vector<float>* logits,
                                         std::vector<float>* hidden_out) {
    if (!mtp_active_ || !cfg_.has_mtp) {
        return error(channel::StatusCode::Unsupported, "MTP 未启用");
    }
    if (logits == nullptr || static_cast<int>(h_last.size()) != cfg_.n_embd) {
        return error(channel::StatusCode::InvalidArgument, "MTP 输入不合法");
    }
    if (pos < 0 || pos >= cfg_.n_ctx) {
        return error(channel::StatusCode::InvalidArgument, "MTP 位置越界");
    }

    const bool use_gpu = backend_name_ != "cpu";
    const size_t work_bytes = (64ull << 20) + static_cast<size_t>(cfg_.n_ctx) * 2;
    // 地址稳定的工作区：每次新建上下文会让图节点换地址，CUDA 图只能反复重捕获。
    if (!mtp_work_ || mtp_work_->size() < work_bytes) {
        mtp_work_ = std::make_unique<Context>(work_bytes, use_gpu);
    } else {
        mtp_work_->reset();
    }
    Context& ctx = *mtp_work_;
    Graph graph(ctx, 8192);

    auto h = ctx.create_2d(DType::F32, cfg_.n_embd, 1, "h");
    auto tok = ctx.create_1d(DType::I32, 1, "tok");
    auto ppos = ctx.create_1d(DType::I32, 4, "pos");
    auto mask = ctx.create_2d(DType::F16, cfg_.n_ctx, 1, "mask");
    auto kv_idx = ctx.create_1d(DType::I64, 1, "kv_idx");

    std::vector<Tensor> writes;
    Tensor mtp_hidden;
    Tensor logits_t =
        build_mtp_block(ctx, h, tok, ppos, mask, kv_idx, pos, 1, cfg_.n_ctx, &writes,
                        &mtp_hidden, true);
    writes.push_back(logits_t);
    if (hidden_out != nullptr) {
        hidden_out->resize(static_cast<size_t>(cfg_.n_embd));
        writes.push_back(mtp_hidden);
    }

    const int32_t tok_host = token;
    const int32_t pos_host[4] = {pos, pos, pos, 0};
    const int64_t kv_idx_host = pos;
    const std::vector<sn_fp16_t> mask_host = MaskHost::causal(1, cfg_.n_ctx, pos);

    logits->resize(static_cast<size_t>(cfg_.n_vocab));
    if (!use_gpu) {
        std::memcpy(h.data(), h_last.data(), sizeof(float) * static_cast<size_t>(cfg_.n_embd));
        std::memcpy(tok.data(), &tok_host, sizeof(int32_t));
        std::memcpy(ppos.data(), pos_host, sizeof(pos_host));
        std::memcpy(mask.data(), mask_host.data(), sizeof(sn_fp16_t) * mask_host.size());
        std::memcpy(kv_idx.data(), &kv_idx_host, sizeof(kv_idx_host));
        if (!graph.compute(writes, threads_)) {
            return error(channel::StatusCode::Backend, "MTP 前向计算失败");
        }
        std::memcpy(logits->data(), logits_t.data(),
                    sizeof(float) * static_cast<size_t>(cfg_.n_vocab));
        if (hidden_out != nullptr) {
            std::memcpy(hidden_out->data(), mtp_hidden.data(),
                        sizeof(float) * static_cast<size_t>(cfg_.n_embd));
        }
        return channel::Status::success();
    }

    if (!sched_reserved_ || !graph.build(writes)) {
        return error(channel::StatusCode::Backend, "MTP 图构建失败");
    }
    sched_->reset();
    if (!sched_->alloc(graph.raw())) {
        return error(channel::StatusCode::Backend, "MTP 图分配失败");
    }
    h.upload(h_last.data(), 0,
                            sizeof(float) * static_cast<size_t>(cfg_.n_embd));
    tok.upload(&tok_host, 0, sizeof(int32_t));
    ppos.upload(pos_host, 0, sizeof(pos_host));
    mask.upload(mask_host.data(), 0,
                            sizeof(sn_fp16_t) * mask_host.size());
    kv_idx.upload(&kv_idx_host, 0, sizeof(kv_idx_host));
    if (!sched_->compute(graph.raw())) {
        return error(channel::StatusCode::Backend, "MTP 前向计算失败");
    }
    logits_t.download(logits->data(), 0,
                            sizeof(float) * static_cast<size_t>(cfg_.n_vocab));
    if (hidden_out != nullptr) {
        mtp_hidden.download(hidden_out->data(), 0,
                            sizeof(float) * static_cast<size_t>(cfg_.n_embd));
    }
    return channel::Status::success();
}

channel::Status Qwen35Model::run(const std::vector<int32_t>& tokens, int p0, const int32_t* pos,
                                 bool want_logits, std::vector<float>* logits,
                                 const std::vector<MediaRows>* media,
                                 std::vector<MediaUpload>* uploads,
                                 std::vector<float>* hidden_out,
                                 std::vector<float>* all_logits, SpecSnapshots* spec,
                                 const float* mtp_prev_h) {
    if (!weights_ || !state_ctx_ || layers_.empty()) {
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
    // 图宽按 256 对齐到真实长度：未占用的 cell 由掩码屏蔽，短上下文时不必让注意力
    // 扫过整段缓存；同一 256 区间内图属性不变，可复用同一张 CUDA 图。
    const int kv_len = std::min(cfg_.n_ctx, ((p0 + T + 255) / 256) * 256);

    const bool use_gpu = backend_name_ != "cpu";
    size_t work_bytes = 96ull << 20;
    work_bytes += static_cast<size_t>(kv_len) * T * sizeof(sn_fp16_t);
    if (!use_gpu) {
        // 每层每 token 的激活约占 conv_dim + 2*n_ff + 少量；再加每层一份 DeltaNet 状态快照。
        // MoE 的 FFN 宽度按 top-k 专家 + 共享专家的总宽度估算。
        const int64_t ffn_width = cfg_.has_moe
                                      ? static_cast<int64_t>(cfg_.n_expert_used) * cfg_.n_ff_exp +
                                            cfg_.n_ff_shexp
                                      : cfg_.n_ff;
        const int64_t per_token = static_cast<int64_t>(cfg_.n_layers) *
                                  (6 * cfg_.n_embd + 4 * conv_dim() + 2 * ffn_width + 8 * cfg_.ssm_inner);
        work_bytes += static_cast<size_t>(T) * static_cast<size_t>(per_token) * sizeof(float);
        int n_delta = 0;
        for (int i = 0; i < cfg_.n_layers; ++i) {
            if (layers_[static_cast<size_t>(i)].recurrent) {
                ++n_delta;
            }
        }
        work_bytes += static_cast<size_t>(n_delta) *
                      static_cast<size_t>(T + 1) *
                      (cfg_.ssm_state * cfg_.ssm_state * cfg_.ssm_dt_rank +
                       cfg_.ssm_state * cfg_.ssm_dt_rank) *
                      sizeof(float);
        work_bytes += work_bytes / 2;
    }
    if (media != nullptr) {
        for (const MediaRows& rows : *media) {
            work_bytes += sizeof(float) * static_cast<size_t>(embd_width()) *
                          static_cast<size_t>(std::max(rows.n, 0));
        }
    }
    Context& ctx = work_context(work_bytes, use_gpu);
    Graph graph(ctx, kMaxGraphNodes);

    auto tok = ctx.create_1d(DType::I32, T, "tokens");
    // MRoPE 每个 token 需要 4 份位置（t/h/w/e）；纯文本四者相同，图像块带二维偏移。
    auto pos_t = ctx.create_1d(DType::I32, T * 4, "pos");
    auto mask = ctx.create_2d(DType::F16, kv_len, T, "mask");
    auto kv_idx = ctx.create_1d(DType::I64, T, "kv_idx");

    std::vector<int32_t> pos_host(pos, pos + static_cast<size_t>(T) * 4);
    std::vector<int64_t> kv_idx_host(static_cast<size_t>(T));
    for (int i = 0; i < T; ++i) {
        kv_idx_host[static_cast<size_t>(i)] = p0 + i;
    }
    std::vector<sn_fp16_t> mask_host = MaskHost::causal(T, kv_len, p0);

    if (!use_gpu) {
        std::memcpy(tok.data(), tokens.data(), sizeof(int32_t) * static_cast<size_t>(T));
        std::memcpy(pos_t.data(), pos_host.data(), sizeof(int32_t) * pos_host.size());
        std::memcpy(mask.data(), mask_host.data(), sizeof(sn_fp16_t) * mask_host.size());
        std::memcpy(kv_idx.data(), kv_idx_host.data(), sizeof(int64_t) * kv_idx_host.size());
    }

    std::vector<Tensor> writes;
    writes.reserve(static_cast<size_t>(cfg_.n_layers) * 4 + 8);
    Tensor pre_norm;
    Tensor final = build_forward(ctx, tok, pos_t, mask, kv_idx, T, kv_len, p0, media, uploads,
                                 &writes, spec != nullptr ? T : 1, spec, mtp_prev_h,
                                 hidden_out != nullptr ? &pre_norm : nullptr);

    Tensor result;
    size_t result_bytes = 0;
    void* result_dst = nullptr;
    if (want_logits) {
        if (logits == nullptr) {
            return error(channel::StatusCode::InvalidArgument, "logits 输出为空");
        }
        Tensor last = op::view_2d(ctx, final, cfg_.n_embd, 1, final.nb(1),
                                  static_cast<size_t>(T - 1) * final.nb(1), "last");
        Tensor hd_last = hadamard_input(ctx, last, output_, "output.weight", 1);
        result = op::matmul(ctx, output_, hd_last, "logits");
        writes.push_back(result);
        logits->resize(static_cast<size_t>(cfg_.n_vocab));
        result_dst = logits->data();
        result_bytes = sizeof(float) * static_cast<size_t>(cfg_.n_vocab);
    }
    // 验证批次要逐位置比对草稿，因此额外算出整批 [n_vocab, T] 的词表投影。
    Tensor all;
    size_t all_bytes = 0;
    if (all_logits != nullptr) {
        Tensor hd_all = hadamard_input(ctx, final, output_, "output.weight", T);
        all = op::matmul(ctx, output_, hd_all, "logits_all");
        writes.push_back(all);
        all_logits->resize(static_cast<size_t>(cfg_.n_vocab) * static_cast<size_t>(T));
        all_bytes = sizeof(float) * static_cast<size_t>(cfg_.n_vocab) * static_cast<size_t>(T);
    }
    const size_t hidden_bytes = sizeof(float) * static_cast<size_t>(cfg_.n_embd) *
                                static_cast<size_t>(T);
    if (hidden_out != nullptr) {
        hidden_out->resize(static_cast<size_t>(cfg_.n_embd) * static_cast<size_t>(T));
        if (!want_logits) {
            writes.push_back(pre_norm.valid() ? pre_norm : final);
        }
    }

    if (!use_gpu) {
        if (uploads != nullptr) {
            for (const MediaUpload& item : *uploads) {
                std::memcpy(item.tensor.data(), item.data, item.bytes);
            }
        }
        if (!graph.compute(writes, threads_)) {
            return error(channel::StatusCode::Backend, "前向计算失败");
        }
        if (result.valid()) {
            std::memcpy(result_dst, result.data(), result_bytes);
        }
        if (all.valid()) {
            std::memcpy(all_logits->data(), all.data(), all_bytes);
        }
        if (hidden_out != nullptr) {
            std::memcpy(hidden_out->data(), (pre_norm.valid() ? pre_norm : final).data(), hidden_bytes);
        }
        return channel::Status::success();
    }

    if (!sched_reserved_) {
        return error(channel::StatusCode::Backend, "CUDA 计算缓冲未预留");
    }
    if (!graph.build(writes)) {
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
    if (all.valid()) {
        all.download(all_logits->data(), 0, all_bytes);
    }
    if (hidden_out != nullptr) {
        (pre_norm.valid() ? pre_norm : final).download(hidden_out->data(), 0, hidden_bytes);
    }
    return channel::Status::success();
}

// 投机验证结束后把 DeltaNet 状态退回到「只接受前 keep 个 token」的位置。
// 注意力层的 KV 不需要回退：被拒的位置下一轮直接被 set_rows 覆盖，掩码也不会读到。
void Qwen35Model::commit_spec_state(const SpecSnapshots& spec, int T, int keep) {
    if (keep <= 0 || keep > T) {
        return;
    }
    const int slot = T - keep;
    for (int i = 0; i < cfg_.n_layers; ++i) {
        const size_t li = static_cast<size_t>(i);
        if (!layers_[li].recurrent || !ssm_states_[li].valid() || !conv_states_[li].valid()) {
            continue;
        }
        const auto& ssm = spec.ssm[li];
        if (slot >= 0 && static_cast<size_t>(slot) < ssm.size() && ssm[static_cast<size_t>(slot)].valid()) {
            sn_backend_tensor_copy(ssm[static_cast<size_t>(slot)].raw(), ssm_states_[li].raw());
        }
        const auto& conv = spec.conv[li];
        if (static_cast<size_t>(keep) < conv.size() && conv[static_cast<size_t>(keep)].valid()) {
            sn_backend_tensor_copy(conv[static_cast<size_t>(keep)].raw(), conv_states_[li].raw());
        }
    }
}

int32_t Qwen35Model::sample(const std::vector<float>& logits,
                            const channel::SamplingConfig& sampling,
                            const std::vector<int32_t>& generated) {
    return sample_logits(logits, sampling, generated, &rng_);
}

channel::Status Qwen35Model::generate_tokens(const std::vector<int32_t>& prompt, int max_tokens,
                                             const channel::SamplingConfig& sampling,
                                             channel::GenerateResult* out) {
    return generate_range(prompt, 0, max_tokens, sampling, {}, nullptr, nullptr, nullptr, out);
}

channel::Status Qwen35Model::generate_range(const std::vector<int32_t>& prompt, int start,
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

    // MTP 投机解码在从零开始时启用。草稿按 argmax 出，验证时主模型在每个位置
    // 用请求的采样参数重新抽签，只有抽到同一个 token 才接受，因此温度 / top-k /
    // top-p 都不必退化成贪心，输出分布与逐 token 解码一致。
    const bool mtp = mtp_active_ && start == 0 && (media == nullptr || media->empty());
    out->draft_proposed = 0;
    out->draft_accepted = 0;

    const auto prefill_begin = clock::now();
    if (start == 0) {
        reset_recurrent_state();
    }
    std::vector<float> logits;
    std::vector<float> prev_h(static_cast<size_t>(cfg_.n_embd), 0.0f);
    int off = start;
    const int chunk_limit = prefill_chunk();
    const int total = static_cast<int>(prompt.size());
    while (off < total) {
        const int n = std::min(chunk_limit, total - off);
        const int end = off + n;
        const bool last = end == total;
        std::vector<int32_t> chunk(prompt.begin() + off, prompt.begin() + off + n);
        const std::vector<MediaRows> rows = slice_media(media, off, n);
        std::vector<MediaUpload> uploads;
        std::vector<float> chunk_hidden;
        const channel::Status st =
            run(chunk, off, pos.data() + static_cast<size_t>(off) * 4, last,
                last ? &logits : nullptr, rows.empty() ? nullptr : &rows, &uploads,
                mtp ? &chunk_hidden : nullptr, nullptr, nullptr, nullptr);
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
    bool first_emitted = false;
    std::vector<float> hidden = std::move(prev_h);
    const int spec_max = mtp ? std::min(mtp_draft_max_, kSpecMaxDraft) : 0;
    // 上一轮起草留下的 MTP 草稿，按位置顺序在下一批里一起送验证。
    std::vector<int32_t> drafts;

    int produced = 0;
    // 验证被拒时，主模型已经在该位置采出了正确的 token：下一轮直接用它，
    // 不要重新抽签（重复抽签既浪费一次前向，也会让输出分布偏离逐 token 解码）。
    bool have_pending = false;
    int32_t pending_token = -1;
    std::vector<float> verify_row;
    while (produced < budget) {
        if (cancel != nullptr && cancel->load(std::memory_order_acquire)) {
            out->gen_ms = ms_since(gen_begin);
            return error(channel::StatusCode::Canceled, "请求已取消");
        }
        int32_t next = -1;
        if (have_pending) {
            next = pending_token;
            have_pending = false;
        } else {
            next = sample(logits, sampling, out->tokens);
        }
        out->tokens.push_back(next);
        ++produced;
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
        if (produced >= budget) {
            break;
        }

        // ---- 草稿：MTP 逐层推演，主模型一批验证 ----
        // batch[0] 是本轮已确定的 token，其后是上一轮留下的草稿；验证时一次前向给出
        // 每个位置的词表分布，前缀一致的最长部分直接接受，状态按接受数回退。
        std::vector<int32_t> batch;
        batch.reserve(static_cast<size_t>(spec_max) + 1);
        batch.push_back(next);
        for (int32_t d : drafts) {
            if (static_cast<int>(batch.size()) - 1 >= spec_max) {
                break;
            }
            if (produced + static_cast<int>(batch.size()) > budget) {
                break;
            }
            batch.push_back(d);
        }
        drafts.clear();

        const int T = static_cast<int>(batch.size());
        std::vector<int32_t> gen_pos(static_cast<size_t>(T) * 4);
        for (int t = 0; t < T; ++t) {
            const int row = logical + t;
            gen_pos[static_cast<size_t>(t) * 4 + 0] = row;
            gen_pos[static_cast<size_t>(t) * 4 + 1] = row;
            gen_pos[static_cast<size_t>(t) * 4 + 2] = row;
            gen_pos[static_cast<size_t>(t) * 4 + 3] = 0;
        }
        std::vector<float> all_logits;
        std::vector<float> batch_hidden;
        SpecSnapshots spec;
        if (T > 1) {
            spec.ssm.resize(static_cast<size_t>(cfg_.n_layer_all));
            spec.conv.resize(static_cast<size_t>(cfg_.n_layer_all));
        }
        std::vector<MediaUpload> uploads;
        const channel::Status st =
            run(batch, p0, gen_pos.data(), true, &logits, nullptr, &uploads, &batch_hidden,
                T > 1 ? &all_logits : nullptr, T > 1 ? &spec : nullptr, nullptr);
        if (!st.ok()) {
            return st;
        }

        int keep = 1;
        if (T > 1) {
            const int64_t n_vocab = cfg_.n_vocab;
            if (static_cast<int64_t>(verify_row.size()) < n_vocab) {
                verify_row.resize(static_cast<size_t>(n_vocab));
            }
            std::vector<int32_t> hist = out->tokens;
            // 逐位置在主模型分布上按请求的采样参数抽签，与草稿相同才接受。
            // 采出的就是该位置的真实样本，因此输出分布与逐 token 解码一致，
            // 温度 / top-k / top-p 都不必退化成贪心。
            for (int i = 1; i < T; ++i) {
                const float* row = all_logits.data() +
                    static_cast<size_t>(i - 1) * static_cast<size_t>(n_vocab);
                std::copy(row, row + n_vocab, verify_row.begin());
                const int32_t main_tok = sample(verify_row, sampling, hist);
                if (main_tok != batch[static_cast<size_t>(i)]) {
                    // 草稿错了：这一枚仍是主模型的合法样本，下一轮直接发出去。
                    pending_token = main_tok;
                    have_pending = true;
                    break;
                }
                hist.push_back(main_tok);
                ++keep;
            }
            out->draft_proposed += T - 1;
            out->draft_accepted += keep - 1;
            if (produced + keep - 1 > budget) {
                keep = budget - produced + 1;
            }
            // 终止符落在被接受的草稿里：只保留到该 token 为止。
            for (int t = 1; t < keep; ++t) {
                const int32_t tok = batch[static_cast<size_t>(t)];
                if (tok == cfg_.eos_token ||
                    std::find(stop_tokens.begin(), stop_tokens.end(), tok) != stop_tokens.end()) {
                    keep = t + 1;
                    break;
                }
            }
            commit_spec_state(spec, T, keep);
            logits.assign(all_logits.begin() + static_cast<size_t>(keep - 1) * cfg_.n_vocab,
                          all_logits.begin() + static_cast<size_t>(keep) * cfg_.n_vocab);
        }
        hidden.assign(batch_hidden.begin() + static_cast<size_t>(keep - 1) * cfg_.n_embd,
                      batch_hidden.begin() + static_cast<size_t>(keep) * cfg_.n_embd);
        p0 += keep;
        logical += keep;

        // ---- 下一轮的草稿：MTP 从「本批最后一个被接受的 token」出发 ----
        // MTP 的位置 p 输入是 (h_p, token_p)：h 与本 token 同一位置，预测 p+1。
        // 因此只有整批都被接受（keep == T）时最后一行的隐藏状态才连绵有效；
        // 一旦发生回退，多算的那些行的 h 属于错误的 token，不能再拿来起草。
        if (spec_max > 0 && keep == T && produced < budget) {
            std::vector<float> draft_h = hidden;
            int32_t draft_tok = batch[static_cast<size_t>(T - 1)];
            int at = p0 - 1;
            for (int d = 0; d < spec_max; ++d) {
                if (produced + d + 1 > budget) {
                    break;
                }
                std::vector<float> draft_logits;
                std::vector<float> next_h;
                if (!mtp_forward(draft_h, draft_tok, at, &draft_logits, &next_h).ok()) {
                    break;
                }
                draft_tok = argmax_id(draft_logits);
                drafts.push_back(draft_tok);
                draft_h.swap(next_h);
                ++at;
            }
        }

        bool stopped = false;
        for (int t = 1; t < keep; ++t) {
            const int32_t tok = batch[static_cast<size_t>(t)];
            out->tokens.push_back(tok);
            ++produced;
            if (tok == cfg_.eos_token) {
                out->stop = "eos";
                stopped = true;
                break;
            }
            if (std::find(stop_tokens.begin(), stop_tokens.end(), tok) != stop_tokens.end()) {
                out->stop = "stop";
                stopped = true;
                break;
            }
            if (on_token != nullptr && !(*on_token)(tok)) {
                out->gen_ms = ms_since(gen_begin);
                return error(channel::StatusCode::Canceled, "流式输出被取消");
            }
        }
        if (stopped) {
            break;
        }
    }
    out->gen_ms = ms_since(gen_begin);
    return channel::Status::success();
}

channel::Status Qwen35Model::generate(const channel::GenerateRequest& request,
                                      channel::GenerateResult* out) {
    if (out == nullptr) {
        return error(channel::StatusCode::InvalidArgument, "结果指针为空");
    }
    // 带图请求的 token 序列无法区分图片内容，用编码结果指纹参与前缀比对。
    const bool has_media = !request.media.empty();
    const uint64_t media_hash = kv_media_hash(request.media);
    const bool use_cache = snapshots_.enabled() && !request.cache_key.empty();
    // 显式 seed 让同一条请求可复现（回归对比用）；0 表示沿用进程内随机序列。
    if (request.sampling.seed != 0) {
        rng_.seed(request.sampling.seed);
    }
    int start = 0;
    if (use_cache) {
        if (session_valid_ && (session_key_ != request.cache_key || session_media_ != media_hash)) {
            park_snapshots();
        }
        if (session_valid_ && session_key_ == request.cache_key && session_media_ == media_hash &&
            is_prefix(session_tokens_, request.prompt_tokens)) {
            start = static_cast<int>(session_tokens_.size());
        }
        if (start <= 0) {
            KvSnapshot snap;
            if (snapshots_.get(request.cache_key, &snap)) {
                const bool usable = snap.media_hash == media_hash &&
                                    is_prefix(snap.tokens, request.prompt_tokens) &&
                                    snap.tokens.size() >= kSnapshotMinPrefix;
                if (usable &&
                    restore_state(snap.state,
                                  static_cast<int>(std::min<size_t>(snap.tokens.size(), cfg_.n_ctx)))
                        .ok()) {
                    session_key_ = request.cache_key;
                    session_media_ = media_hash;
                    session_priority_ = request.cache_priority;
                    session_tokens_ = std::move(snap.tokens);
                    session_valid_ = true;
                    start = static_cast<int>(session_tokens_.size());
                } else if (!usable) {
                    // 这份快照对当前请求不适用，但可能被其它请求复用：放回表里。
                    snapshots_.put(request.cache_key, std::move(snap));
                }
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

channel::Status Qwen35Model::capture_state(std::vector<uint8_t>* out, int used) {
    if (out == nullptr) {
        return error(channel::StatusCode::Internal, "快照输出为空");
    }
    // 混合层：卷积/SSM 状态是固定大小，整段保存；K/V cache 只保存前 used 个 token
    // （缓存按 n_ctx 分配，整段搬运会让每次换标识都拷贝一大块空行）。
    std::vector<std::pair<Tensor*, size_t>> items;
    items.reserve(static_cast<size_t>(cfg_.n_layer_all) * 2);
    for (int i = 0; i < cfg_.n_layer_all; ++i) {
        const Layer& layer = layers_[static_cast<size_t>(i)];
        if (layer.recurrent) {
            Tensor& conv = conv_states_[static_cast<size_t>(i)];
            Tensor& ssm = ssm_states_[static_cast<size_t>(i)];
            if (conv.valid()) {
                items.emplace_back(&conv, conv.bytes());
            }
            if (ssm.valid()) {
                items.emplace_back(&ssm, ssm.bytes());
            }
        } else {
            Tensor& k = k_caches_[static_cast<size_t>(i)];
            Tensor& v = v_caches_[static_cast<size_t>(i)];
            if (k.valid()) {
                items.emplace_back(&k, kv_used_bytes(k.nb(2), k.bytes(), used));
            }
            if (v.valid()) {
                items.emplace_back(&v, kv_used_bytes(v.nb(2), v.bytes(), used));
            }
        }
    }
    size_t total = 0;
    for (const auto& item : items) {
        total += item.second;
    }
    out->resize(total);
    size_t off = 0;
    for (const auto& item : items) {
        if (backend_name_ == "cpu") {
            std::memcpy(out->data() + off, item.first->data(), item.second);
        } else {
            item.first->download(out->data() + off, 0, item.second);
        }
        off += item.second;
    }
    return channel::Status::success();
}

channel::Status Qwen35Model::restore_state(const std::vector<uint8_t>& state, int used) {
    std::vector<std::pair<Tensor*, size_t>> items;
    items.reserve(static_cast<size_t>(cfg_.n_layer_all) * 2);
    for (int i = 0; i < cfg_.n_layer_all; ++i) {
        const Layer& layer = layers_[static_cast<size_t>(i)];
        if (layer.recurrent) {
            Tensor& conv = conv_states_[static_cast<size_t>(i)];
            Tensor& ssm = ssm_states_[static_cast<size_t>(i)];
            if (conv.valid()) {
                items.emplace_back(&conv, conv.bytes());
            }
            if (ssm.valid()) {
                items.emplace_back(&ssm, ssm.bytes());
            }
        } else {
            Tensor& k = k_caches_[static_cast<size_t>(i)];
            Tensor& v = v_caches_[static_cast<size_t>(i)];
            if (k.valid()) {
                items.emplace_back(&k, kv_used_bytes(k.nb(2), k.bytes(), used));
            }
            if (v.valid()) {
                items.emplace_back(&v, kv_used_bytes(v.nb(2), v.bytes(), used));
            }
        }
    }
    size_t total = 0;
    for (const auto& item : items) {
        total += item.second;
    }
    if (state.size() != total) {
        return error(channel::StatusCode::Internal, "状态快照尺寸不匹配");
    }
    size_t off = 0;
    for (const auto& item : items) {
        if (backend_name_ == "cpu") {
            std::memcpy(item.first->data(), state.data() + off, item.second);
        } else {
            item.first->upload(state.data() + off, 0, item.second);
        }
        off += item.second;
    }
    return channel::Status::success();
}

void Qwen35Model::reset_recurrent_state() {
    if (!state_ctx_ || layers_.empty()) {
        return;
    }
    std::vector<uint8_t> zeros;
    auto zero_tensor = [&](Tensor& t) {
        if (!t.valid()) {
            return;
        }
        const size_t bytes = t.bytes();
        if (zeros.size() < bytes) {
            zeros.assign(bytes, 0);
        }
        if (backend_name_ == "cpu") {
            std::memset(t.data(), 0, bytes);
        } else {
            t.upload(zeros.data(), 0, bytes);
        }
    };
    for (int i = 0; i < cfg_.n_layers; ++i) {
        if (!layers_[static_cast<size_t>(i)].recurrent) {
            continue;
        }
        zero_tensor(conv_states_[static_cast<size_t>(i)]);
        zero_tensor(ssm_states_[static_cast<size_t>(i)]);
    }
    if (cfg_.has_mtp) {
        zero_tensor(k_caches_[static_cast<size_t>(cfg_.n_layers)]);
        zero_tensor(v_caches_[static_cast<size_t>(cfg_.n_layers)]);
    }
}

void Qwen35Model::park_snapshots() {
    if (!session_valid_) {
        return;
    }
    // 一次性调用（优先级 0）的上下文只在同一标识的连续调用内有效，不落快照。
    if (session_priority_ >= 1 && !session_key_.empty() && snapshots_.enabled()) {
        KvSnapshot snap;
        snap.tokens = session_tokens_;
        snap.media_hash = session_media_;
        if (capture_state(&snap.state,
                          static_cast<int>(std::min<size_t>(session_tokens_.size(), cfg_.n_ctx)))
                .ok()) {
            snapshots_.put(session_key_, std::move(snap));
        }
    }
    session_valid_ = false;
    session_key_.clear();
    session_tokens_.clear();
    session_media_ = 0;
    session_priority_ = 0;
}

channel::Status Qwen35Model::compute_logits(const std::vector<int32_t>& prompt,
                                            std::vector<float>* logits) {
    if (logits == nullptr || prompt.empty()) {
        return error(channel::StatusCode::InvalidArgument, "prompt 或输出为空");
    }
    reset_recurrent_state();
    std::vector<int32_t> pos(static_cast<size_t>(prompt.size()) * 4);
    {
        int cursor = 0;
        const int total = static_cast<int>(prompt.size());
        for (int i = 0; i < total; ++i) {
            for (int j = 0; j < 3; ++j) {
                pos[static_cast<size_t>(j) * total + static_cast<size_t>(i)] = cursor;
            }
            pos[static_cast<size_t>(3) * total + static_cast<size_t>(i)] = 0;
            ++cursor;
        }
    }
    int off = 0;
    const int chunk_limit = prefill_chunk();
    while (off < static_cast<int>(prompt.size())) {
        const int n = std::min(chunk_limit, static_cast<int>(prompt.size()) - off);
        const bool last = off + n == static_cast<int>(prompt.size());
        std::vector<int32_t> chunk(prompt.begin() + off, prompt.begin() + off + n);
        const channel::Status st =
            run(chunk, off, pos.data() + static_cast<size_t>(off) * 4, last,
                last ? logits : nullptr, nullptr, nullptr);
        if (!st.ok()) {
            return st;
        }
        off += n;
    }
    return channel::Status::success();
}

channel::Status Qwen35Model::encode_image(const channel::ImageInput& image,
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

channel::Status Qwen35Model::media_tokens(channel::MediaTokens* out) const {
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

channel::Status Qwen35Model::build_positions(const std::vector<int32_t>& prompt,
                                             const std::vector<channel::MediaEmbedding>* media,
                                             std::vector<int32_t>* pos, int* next_pos) const {
    const int total = static_cast<int>(prompt.size());
    pos->assign(static_cast<size_t>(total) * 4, 0);
    int cursor = 0;
    size_t mi = 0;
    int i = 0;
    while (i < total) {
        if (media != nullptr && mi < media->size() && (*media)[mi].token_offset == i) {
            const channel::MediaEmbedding& item = (*media)[mi];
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

std::vector<Qwen35Model::MediaRows> Qwen35Model::slice_media(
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

channel::Status Qwen35Model::embed(const std::string& text, channel::EmbeddingResult* out) {
    (void)text;
    (void)out;
    return error(channel::StatusCode::Unsupported, "Qwen3.5 通道不提供嵌入");
}

channel::Status Qwen35Model::apply_chat_template(const std::string& vars_json, std::string* out) {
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

channel::Status Qwen35Model::token_piece(int32_t id, std::string* out) const {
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










