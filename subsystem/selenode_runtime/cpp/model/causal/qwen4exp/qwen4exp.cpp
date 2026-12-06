#include "selenode/model/qwen4exp.h"

#include "selenode/foundation/gguf_file.h"
#include "selenode/foundation/graph.h"
#include "selenode/foundation/mask.h"
#include "selenode/model/runtime_types.h"
#include "selenode/model/sampling.h"
#include "selenode/operator/ops.h"

#include <algorithm>
#include <chrono>
#include <cmath>
#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <filesystem>
#include <functional>
#include <limits>
#include <string>
#include <vector>

namespace selenode::model {
namespace {

channel::Status error(channel::StatusCode code, std::string message) {
    return channel::Status::error(code, std::move(message));
}

// KV 上限只是防呆上界，真正用多少由模型清单的 ctx 决定。
constexpr int kMaxKvContext = 32768;
constexpr int kMaxGraphNodes = 32768;

std::string layer_name(int layer, const char* suffix) {
    char buf[96];
    std::snprintf(buf, sizeof(buf), "blk.%d.%s", layer, suffix);
    return std::string(buf);
}

std::string fit(const char* fmt, int layer, int a = 0, int b = 0) {
    char buf[160];
    std::snprintf(buf, sizeof(buf), fmt, layer, a, b);
    return std::string(buf);
}

// 逐层数组既可能是 INT32 / UINT32，也可能是 UINT64（PLE 的 head 偏移按 64 位存）。
bool read_u32_array(const GgufFile& file, const char* key, std::vector<uint32_t>* out) {
    const gguf_type type = file.arr_type(key);
    const size_t n = file.arr_n(key);
    if (n == 0) {
        return false;
    }
    const void* data = file.arr_data(key);
    if (data == nullptr) {
        return false;
    }
    out->resize(n);
    switch (type) {
        case GGUF_TYPE_INT32: {
            const auto* p = static_cast<const int32_t*>(data);
            for (size_t i = 0; i < n; ++i) {
                (*out)[i] = p[i] < 0 ? 0u : static_cast<uint32_t>(p[i]);
            }
            return true;
        }
        case GGUF_TYPE_UINT32: {
            const auto* p = static_cast<const uint32_t*>(data);
            std::copy(p, p + n, out->begin());
            return true;
        }
        case GGUF_TYPE_INT64: {
            const auto* p = static_cast<const int64_t*>(data);
            for (size_t i = 0; i < n; ++i) {
                (*out)[i] = p[i] < 0 ? 0u : static_cast<uint32_t>(p[i]);
            }
            return true;
        }
        case GGUF_TYPE_UINT64: {
            const auto* p = static_cast<const uint64_t*>(data);
            for (size_t i = 0; i < n; ++i) {
                (*out)[i] = static_cast<uint32_t>(std::min<uint64_t>(p[i], UINT32_MAX));
            }
            return true;
        }
        default:
            return false;
    }
}

// Engram 的混合乘数是 64 位量级（如 23703573157769），必须按 64 位读入。
bool read_u64_array(const GgufFile& file, const char* key, std::vector<uint64_t>* out) {
    const size_t n = file.arr_n(key);
    const void* data = file.arr_data(key);
    if (n == 0 || data == nullptr) {
        return false;
    }
    out->resize(n);
    switch (file.arr_type(key)) {
        case GGUF_TYPE_UINT64: {
            const auto* p = static_cast<const uint64_t*>(data);
            std::copy(p, p + n, out->begin());
            return true;
        }
        case GGUF_TYPE_INT64: {
            const auto* p = static_cast<const int64_t*>(data);
            for (size_t i = 0; i < n; ++i) {
                (*out)[i] = p[i] < 0 ? 0ull : static_cast<uint64_t>(p[i]);
            }
            return true;
        }
        case GGUF_TYPE_UINT32: {
            const auto* p = static_cast<const uint32_t*>(data);
            for (size_t i = 0; i < n; ++i) {
                (*out)[i] = p[i];
            }
            return true;
        }
        case GGUF_TYPE_INT32: {
            const auto* p = static_cast<const int32_t*>(data);
            for (size_t i = 0; i < n; ++i) {
                (*out)[i] = p[i] < 0 ? 0ull : static_cast<uint64_t>(p[i]);
            }
            return true;
        }
        default:
            return false;
    }
}

bool read_bool_array(const GgufFile& file, const char* key, std::vector<bool>* out) {    const size_t n = file.arr_n(key);
    const void* data = file.arr_data(key);
    if (n == 0 || data == nullptr) {
        return false;
    }
    if (file.arr_type(key) == GGUF_TYPE_BOOL) {
        const auto* p = static_cast<const uint8_t*>(data);
        out->assign(p, p + n);
        return true;
    }
    std::vector<uint32_t> ints;
    if (!read_u32_array(file, key, &ints)) {
        return false;
    }
    out->resize(ints.size());
    for (size_t i = 0; i < ints.size(); ++i) {
        (*out)[i] = ints[i] != 0;
    }
    return true;
}

// 只保留 F32 / F16 / BF16 与常见量化块类型；其它类型在装载阶段就明确拒绝。
bool type_supported(sn_type type) { return weight_type_allowed(type); }

// 行反量化：量化类型走类型表的 to_float（F32/F16/BF16 在该表里没有 to_float）。
bool dequant_row(sn_type type, const void* src, float* dst, int64_t n) {
    const sn_type_traits* traits = sn_get_type_traits(type);
    if (traits != nullptr && traits->to_float != nullptr) {
        traits->to_float(src, dst, n);
        return true;
    }
    switch (type) {
        case SN_TYPE_F32:
            std::memcpy(dst, src, sizeof(float) * static_cast<size_t>(n));
            return true;
        case SN_TYPE_F16: {
            const sn_fp16_t* p = static_cast<const sn_fp16_t*>(src);
            for (int64_t i = 0; i < n; ++i) {
                dst[i] = sn_fp16_to_fp32(p[i]);
            }
            return true;
        }
        case SN_TYPE_BF16: {
            const uint16_t* p = static_cast<const uint16_t*>(src);
            for (int64_t i = 0; i < n; ++i) {
                const uint32_t bits = static_cast<uint32_t>(p[i]) << 16;
                std::memcpy(dst + i, &bits, sizeof(float));
            }
            return true;
        }
        default:
            return false;
    }
}

int32_t argmax_span(const float* values, int64_t n) {
    if (values == nullptr || n <= 0) {
        return -1;
    }
    int32_t best = 0;
    for (int64_t i = 1; i < n; ++i) {
        if (values[i] > values[best]) {
            best = static_cast<int32_t>(i);
        }
    }
    return best;
}

// 贪心校验：草稿与主模型验证都按 argmax 比对，采样参数一旦引入随机性就不再成立。
int32_t argmax_id(const std::vector<float>& values) {
    return argmax_span(values.data(), static_cast<int64_t>(values.size()));
}

} // namespace

Qwen4ExpModel::Qwen4ExpModel() = default;

Qwen4ExpModel::~Qwen4ExpModel() { unload(); }

void Qwen4ExpModel::unload() {
    // 卸载前把现场寄存到进程级注册表：同 fingerprint 再次装载时前缀仍然可用。
    park_snapshots();
    if (!fingerprint_.empty() && snapshots_.enabled() && snapshots_.entries() > 0) {
        kv_snapshot_registry().put(fingerprint_, std::move(snapshots_));
    }
    snapshots_ = KvSnapshotCache{};
    prefix_valid_ = false;
    prefix_state_.clear();
    prefix_tokens_.clear();
    tokenizer_.reset();
    chat_template_.reset();
    chat_template_error_.clear();
    sched_.reset();
    sched_reserved_ = false;
    layers_.clear();
    k_caches_.clear();
    v_caches_.clear();
    conv_states_.clear();
    ssm_states_.clear();
    indexer_k_.clear();
    pool_table_.clear();
    n_pool_max_ = 0;
    qsa_ = QsaBatch{};
    qsa_mtp_ = QsaBatch{};
    spec_conv_.clear();
    spec_ssm_.clear();
    spec_ple_.clear();
    mtp_active_ = false;
    mtp_draft_max_ = 0;
    token_embd_ = Tensor();
    output_ = Tensor();
    hc_head_norm_ = Tensor();
    hc_head_down_ = Tensor();
    hc_head_up_ = Tensor();
    ple_table_ = nullptr;
    ple_info_ = nullptr;
    ple_row_buf_.clear();
    ple_row_bytes_ = 0;
    ple_rows_ = 0;
    ple_row_type_ = SN_TYPE_COUNT;
    ple_conv1d_f32_ = Tensor();
    ple_conv_states_.clear();
    ple_hist_.clear();
    ple_embd_host_.clear();
    // 主机侧权重直挂映射：包装缓冲不拥有数据，张量失效后先释放包装，再释放映射。
    mmap_bufs_.clear();
    ple_conv_buf_ = Buffer();
    // 映射要在所有指向表数据的指针失效之后再释放。
    gguf_.reset();
    vision_.reset();
    media_begin_token_ = -1;
    media_end_token_ = -1;
    media_placeholder_token_ = 0;
    weights_buf_ = Buffer();
    host_weights_buf_ = Buffer();
    state_buf_ = Buffer();
    host_state_buf_ = Buffer();
    weights_.reset();
    host_weights_.reset();
    state_ctx_.reset();
    host_state_ctx_.reset();
    work_.reset();
    mtp_work_.reset();
    gpu_.reset();
    cpu_.reset();
    bind_issues_.clear();
    fingerprint_.clear();
    kv_bytes_ = 0;
    gpu_layers_ = 0;
    host_split_ = false;
    backend_name_ = "cpu";
    cfg_ = Qwen4ExpConfig{};
    arch_.clear();
}

channel::Status Qwen4ExpModel::load_hparams(const GgufFile& file) {
    const char* arch = "qwen4exp";
    auto kv = [&](const char* suffix) {
        static thread_local std::string buf;
        buf = std::string(arch) + "." + suffix;
        return buf.c_str();
    };

    // block_count 含 MTP 块：真正的主干层数是 block_count - nextn_predict_layers。
    const uint32_t blocks = file.kv_u32(kv("block_count"), 0);
    const uint32_t nextn = file.kv_u32(kv("nextn_predict_layers"), 0);
    if (blocks == 0 || nextn >= blocks) {
        return error(channel::StatusCode::Internal, "GGUF 的层数/MTP 层数不合法");
    }
    cfg_.n_layer_all = static_cast<int>(blocks);
    cfg_.n_layers = static_cast<int>(blocks - nextn);
    cfg_.has_mtp = nextn > 0;
    cfg_.n_embd = static_cast<int>(file.kv_u32(kv("embedding_length"), 0));
    cfg_.n_ff = static_cast<int>(file.kv_u32(kv("feed_forward_length"), 0));
    cfg_.n_head = static_cast<int>(file.kv_u32(kv("attention.head_count"), 0));
    cfg_.n_head_kv = static_cast<int>(file.kv_u32(kv("attention.head_count_kv"), 0));
    cfg_.head_dim = static_cast<int>(file.kv_u32(kv("attention.key_length"), 0));
    cfg_.n_ctx_train = static_cast<int>(file.kv_u32(kv("context_length"), 4096));
    cfg_.rope_dims = static_cast<int>(file.kv_u32(kv("rope.dimension_count"), 0));
    cfg_.rope_base = file.kv_f32(kv("rope.freq_base"), 1e7f);
    cfg_.eps = file.kv_f32(kv("attention.layer_norm_rms_epsilon"), 1e-6f);
    cfg_.attention_scale = file.kv_f32(kv("attention.scale"), 0.0f);
    cfg_.n_expert = static_cast<int>(file.kv_u32(kv("expert_count"), 0));
    cfg_.n_expert_used = static_cast<int>(file.kv_u32(kv("expert_used_count"), 0));
    cfg_.n_ff_exp = static_cast<int>(file.kv_u32(kv("expert_feed_forward_length"), 0));
    cfg_.n_ff_shexp = static_cast<int>(file.kv_u32(kv("expert_shared_feed_forward_length"), 0));
    cfg_.ssm_conv_kernel = static_cast<int>(file.kv_u32(kv("ssm.conv_kernel"), 0));
    cfg_.ssm_state = static_cast<int>(file.kv_u32(kv("ssm.state_size"), 0));
    cfg_.ssm_inner = static_cast<int>(file.kv_u32(kv("ssm.inner_size"), 0));
    cfg_.ssm_dt_rank = static_cast<int>(file.kv_u32(kv("ssm.time_step_rank"), 0));
    cfg_.ssm_group = static_cast<int>(file.kv_u32(kv("ssm.group_count"), 0));
    cfg_.full_attention_interval = static_cast<int>(file.kv_u32(kv("full_attention_interval"), 4));
    cfg_.hc = static_cast<int>(file.kv_u32(kv("hyper_connection.count"), 1));
    cfg_.hc_low_rank = static_cast<int>(file.kv_u32(kv("hyper_connection.low_rank"), 0));
    cfg_.indexer_n_head = static_cast<int>(file.kv_u32(kv("attention.indexer.head_count"), 0));
    cfg_.indexer_head_size = static_cast<int>(file.kv_u32(kv("attention.indexer.key_length"), 0));
    cfg_.indexer_top_k = static_cast<int>(file.kv_u32(kv("attention.indexer.top_k"), 0));

    std::vector<uint32_t> sections;
    if (read_u32_array(file, kv("rope.dimension_sections"), &sections) && sections.size() == 4) {
        for (int i = 0; i < 4; ++i) {
            cfg_.rope_sections[i] = static_cast<int>(sections[static_cast<size_t>(i)]);
        }
    }

    if (cfg_.n_layers <= 0 || cfg_.n_embd <= 0 || cfg_.n_head <= 0 || cfg_.n_head_kv <= 0 ||
        cfg_.head_dim <= 0) {
        return error(channel::StatusCode::Internal, "GGUF 的 qwen4exp 主干超参数不完整");
    }
    if (cfg_.n_expert > 0 &&
        (cfg_.n_expert_used <= 0 || cfg_.n_expert_used > cfg_.n_expert || cfg_.n_ff_exp <= 0)) {
        return error(channel::StatusCode::Internal, "GGUF 的 MoE 超参数不完整");
    }

    // 超连接：流数必须大于 1，低秩维度必须为正，否则残余流无法混合。
    if (cfg_.hc <= 1) {
        return error(channel::StatusCode::Internal,
                     "qwen4exp.hyper_connection.count 必须大于 1，实际: " +
                         std::to_string(cfg_.hc));
    }
    if (cfg_.hc_low_rank <= 0) {
        return error(channel::StatusCode::Internal,
                     "qwen4exp.hyper_connection.low_rank 必须为正，实际: " +
                         std::to_string(cfg_.hc_low_rank));
    }

    // 线性注意力 / 全注意力的逐层划分：优先读数组，缺失时按 full_attention_interval 推导。
    cfg_.recurrent.assign(static_cast<size_t>(cfg_.n_layers), false);
    std::vector<bool> recurrent;
    if (read_bool_array(file, kv("attention.recurrent_layers"), &recurrent)) {
        if (static_cast<int>(recurrent.size()) < cfg_.n_layers) {
            return error(channel::StatusCode::Internal,
                         "qwen4exp.attention.recurrent_layers 条目数少于层数");
        }
        for (int i = 0; i < cfg_.n_layers; ++i) {
            cfg_.recurrent[static_cast<size_t>(i)] = recurrent[static_cast<size_t>(i)];
        }
    } else {
        if (cfg_.full_attention_interval <= 0) {
            return error(channel::StatusCode::Internal,
                         "qwen4exp.full_attention_interval 必须为正");
        }
        for (int i = 0; i < cfg_.n_layers; ++i) {
            cfg_.recurrent[static_cast<size_t>(i)] = ((i + 1) % cfg_.full_attention_interval) != 0;
        }
    }
    for (int i = 0; i < cfg_.n_layers; ++i) {
        if (cfg_.recurrent[static_cast<size_t>(i)]) {
            if (cfg_.ssm_conv_kernel <= 0 || cfg_.ssm_state <= 0 || cfg_.ssm_inner <= 0 ||
                cfg_.ssm_dt_rank <= 0 || cfg_.ssm_group <= 0) {
                return error(channel::StatusCode::Internal, "线性注意力层的 SSM 超参数不完整");
            }
            break;
        }
    }

    // DSA indexer：压缩比缺失或全 0 表示这一版没有 QSA（按稠密注意力跑）。
    std::vector<uint32_t> ratios;
    if (read_u32_array(file, kv("attention.compress_ratios"), &ratios)) {
        cfg_.compress_ratios.assign(ratios.begin(), ratios.end());
    } else {
        cfg_.compress_ratios.assign(static_cast<size_t>(cfg_.n_layer_all), 0);
    }
    cfg_.compress_ratios.resize(static_cast<size_t>(cfg_.n_layer_all), 0);
    if (cfg_.indexer_n_head > 0) {
        if (cfg_.indexer_head_size <= 0 || cfg_.indexer_top_k <= 0) {
            return error(channel::StatusCode::Internal, "GGUF 的 indexer 超参数不完整");
        }
        for (int ratio : cfg_.compress_ratios) {
            if (ratio == 0) {
                continue;
            }
            if (cfg_.indexer_kpool != 0 && cfg_.indexer_kpool != ratio) {
                return error(channel::StatusCode::Internal, "QSA 层的压缩比必须一致");
            }
            cfg_.indexer_kpool = ratio;
        }
        if (cfg_.indexer_kpool == 1 ||
            (cfg_.indexer_kpool > 0 && cfg_.indexer_top_k % cfg_.indexer_kpool != 0)) {
            return error(channel::StatusCode::Internal, "QSA 的压缩比必须大于 1 且整除预算");
        }
    }

    // PLE n-gram 哈希嵌入（第二阶段接入）：键组缺失时所有字段保持 0。
    std::vector<uint32_t> ple_layers;
    if (read_u32_array(file, kv("ple.layers"), &ple_layers)) {
        if (ple_layers.size() != 1) {
            return error(channel::StatusCode::Internal,
                         "只支持一个 PLE 层，实际: " + std::to_string(ple_layers.size()));
        }
        for (uint32_t il : ple_layers) {
            if (il >= static_cast<uint32_t>(cfg_.n_layers)) {
                return error(channel::StatusCode::Internal, "PLE 层号越界");
            }
            cfg_.ple_layers.push_back(static_cast<int>(il));
        }
        cfg_.ple_ngram_size = static_cast<int>(file.kv_u32(kv("ple.ngram_size"), 0));
        cfg_.ple_heads_per_ngram = static_cast<int>(file.kv_u32(kv("ple.heads_per_ngram"), 0));
        cfg_.ple_conv_kernel = static_cast<int>(file.kv_u32(kv("ple.conv_kernel"), 0));
        cfg_.ple_eos_token_id =
            static_cast<int32_t>(file.kv_u32(kv("ple.eos_token_id"), UINT32_MAX));
        cfg_.ple_image_token_id =
            static_cast<int32_t>(file.kv_u32(kv("ple.image_token_id"), 0));
        cfg_.n_embd_per_layer = static_cast<int>(file.kv_u32(kv("embedding_length_per_layer_input"), 0));
        if (cfg_.ple_ngram_size < 2 || cfg_.ple_heads_per_ngram <= 0 || cfg_.ple_conv_kernel <= 0 ||
            cfg_.n_embd_per_layer <= 0 || cfg_.ple_eos_token_id < 0) {
            return error(channel::StatusCode::Internal, "GGUF 的 PLE 超参数不完整");
        }
        cfg_.ple_n_heads = (cfg_.ple_ngram_size - 1) * cfg_.ple_heads_per_ngram;
        cfg_.ple_head_dim = cfg_.n_embd_per_layer;
        read_u64_array(file, kv("ple.layer_multipliers"), &cfg_.ple_layer_multipliers);
        read_u32_array(file, kv("ple.head_offsets"), &cfg_.ple_head_offsets);
        read_u32_array(file, kv("ple.head_vocab_sizes"), &cfg_.ple_head_vocab_sizes);
        if (static_cast<int>(cfg_.ple_layer_multipliers.size()) < cfg_.ple_ngram_size ||
            static_cast<int>(cfg_.ple_head_offsets.size()) < cfg_.ple_n_heads ||
            static_cast<int>(cfg_.ple_head_vocab_sizes.size()) < cfg_.ple_n_heads) {
            return error(channel::StatusCode::Internal, "GGUF 的 PLE 哈希表参数长度不足");
        }
        // PLE 的卷积历史占一行循环状态，因此只能挂在线性注意力层上。
        for (int layer : cfg_.ple_layers) {
            if (!cfg_.recurrent[static_cast<size_t>(layer)]) {
                return error(channel::StatusCode::Internal,
                             "PLE 层必须是线性注意力层，实际第 " + std::to_string(layer) + " 层");
            }
        }
    }

    return channel::Status::success();
}

std::string Qwen4ExpModel::tensor_report() const {
    if (bind_issues_.empty()) {
        return "全部张量已绑定";
    }
    std::string out;
    for (const std::string& issue : bind_issues_) {
        out += issue;
        out += "\n";
    }
    return out;
}

namespace {
// 输入层张量（词表）没有可下放的槽位：llama 里 dev_input 固定为 CPU。
constexpr int kInputLayer = -2;
}  // namespace

bool Qwen4ExpModel::qsa_enabled_for_layer(int il) const {
    return cfg_.is_qsa(il) && il >= 0 &&
           static_cast<size_t>(il) < indexer_k_.size() && indexer_k_[static_cast<size_t>(il)].valid() &&
           std::getenv("QWEN4_NO_QSA") == nullptr;
}

bool Qwen4ExpModel::dense_mask_required(bool include_mtp) const {
    for (int il = 0; il < cfg_.n_layers; ++il) {
        if (!layers_[static_cast<size_t>(il)].recurrent && !qsa_enabled_for_layer(il)) {
            return true;
        }
    }
    if (include_mtp && cfg_.has_mtp && cfg_.n_layers < static_cast<int>(layers_.size())) {
        const int il = cfg_.n_layers;
        if (!layers_[static_cast<size_t>(il)].recurrent && !qsa_enabled_for_layer(il)) {
            return true;
        }
    }
    return false;
}

void Qwen4ExpModel::bind_tensors(GgufFile& file, bool use_gpu) {
    struct PendingUpload {
        sn_tensor* tensor = nullptr;
        const void* data = nullptr;
        size_t size = 0;
    };
    // 无页缓存模式：显存张量不能等到上传时才读文件（那时手里只有句柄），
    // 先登记，等权重缓冲分配好后按块读、按块传。
    struct PendingStream {
        sn_tensor* tensor = nullptr;
        const GgufFile::TensorInfo* info = nullptr;
    };
    std::vector<PendingUpload> pending;
    std::vector<PendingStream> stream;
    // PLE 卷积核的 F32 副本（文件里的类型可能是 BF16），要活到 pending 上传结束。
    std::vector<float> ple_conv_host;
    const bool streamed = !file.mapped();
    // 主机侧层直接引用映射：有映射时把张量数据指针指到映射内（llama 的 buffer_from_host_ptr），
    // 不再把整份权重拷进主机缓冲；无页缓存模式没有映射，只能读进自有缓冲。
    const bool host_mmap = !streamed;
    std::vector<uint8_t> read_buf;
    // 直挂映射成功的主机侧权重：绑定结束后统一预取，避免首次前向时集中缺页。
    std::vector<const GgufFile::TensorInfo*> mmap_host_tensors;

    // il >= 0 表示按槽位放置：低于 gpu_start_ 的槽位建到主机内存池，其余进显存；
    // il == kInputLayer 表示输入层，永远在主机内存。
    auto bind_impl = [&](const std::string& name, bool required, int il,
                         const std::vector<int64_t>* dims = nullptr) -> Tensor {
        const GgufFile::TensorInfo* info = file.find_tensor(name);
        if (info == nullptr) {
            if (required) {
                bind_issues_.push_back("缺少张量: " + name);
            }
            return Tensor();
        }
        if (!type_supported(info->type)) {
            bind_issues_.push_back("张量 " + name + " 的权重类型不受支持: " +
                                   dtype_name(info->type));
            return Tensor();
        }
        // il == kInputLayer：输入层张量常驻主机（llama 的 dev_input = CPU）。
        const bool on_host = host_split_ &&
            (il == kInputLayer || (il >= 0 && il < gpu_start_));
        Context& target = (on_host && host_weights_) ? *host_weights_ : *weights_;
        Tensor t = dims != nullptr
                      ? target.create_raw(info->type, static_cast<int>(dims->size()),
                                          dims->data(), name.c_str())
                      : target.create_raw(info->type, info->n_dims, info->ne, name.c_str());
        if (!t.valid()) {
            bind_issues_.push_back("张量 " + name + " 分配失败");
            return Tensor();
        }
        // 主机侧层（纯 CPU 的整份权重 / 混合放置的下沉层）：数据直接指向文件映射，
        // 只建一个不拥有数据的后端缓冲，让调度器知道张量在 CPU 上。形状覆盖（超连接
        // gamma 的 [n_embd, hc, 1]）只改维度不改字节数，字节数不一致时退回复制路径。
        if (host_mmap && (!use_gpu || on_host)) {
            const void* src = file.tensor_data(*info);
            if (src != nullptr && t.bytes() == info->size) {
                sn_backend_buffer_t buf =
                    sn_backend_cpu_buffer_from_ptr(const_cast<void*>(src), info->size);
                if (buf != nullptr) {
                    // 必须标成 WEIGHTS：调度器靠这个标记把算子钉在权重所在的设备上。
                    sn_backend_buffer_set_usage(buf, SN_BACKEND_BUFFER_USAGE_WEIGHTS);
                    sn_backend_tensor_alloc(buf, t.raw(), const_cast<void*>(src));
                    mmap_bufs_.emplace_back(Buffer(buf));
                    mmap_host_tensors.push_back(info);
                    return t;
                }
            }
        }
        if (use_gpu) {
            if (streamed) {
                stream.push_back({t.raw(), info});
            } else {
                pending.push_back({t.raw(), file.tensor_data(*info), info->size});
            }
        } else if (streamed) {
            const size_t chunk = std::min<size_t>(info->size, 4u << 20);
            if (read_buf.size() < chunk) {
                read_buf.resize(chunk);
            }
            for (size_t off = 0; off < info->size; off += read_buf.size()) {
                const size_t n = std::min(read_buf.size(), info->size - off);
                if (!file.read_tensor_range(*info, off, n, read_buf.data())) {
                    bind_issues_.push_back("读取张量失败: " + name);
                    return Tensor();
                }
                std::memcpy(static_cast<uint8_t*>(t.data()) + off, read_buf.data(), n);
            }
        } else {
            std::memcpy(t.data(), file.tensor_data(*info), info->size);
        }
        return t;
    };
    auto bind = [&](const std::string& name, int il = -1) { return bind_impl(name, true, il); };
    auto bind_optional = [&](const std::string& name, int il = -1) {
        return bind_impl(name, false, il);
    };
    auto bind_dims = [&](const std::string& name, int il, std::vector<int64_t> dims) {
        return bind_impl(name, true, il, &dims);
    };

    // 与 llama 的 dev_input / dev_output 对齐：输入词表常驻主机，输出头跟随输出槽。
    token_embd_ = bind("token_embd.weight", kInputLayer);
    // 没有 output_norm：输出归一化由最后一个超连接混合器承担。
    const std::vector<int64_t> hc_head_dims{cfg_.n_embd, cfg_.hc, 1};
    hc_head_norm_ = bind_dims("output_hc_norm.weight", cfg_.n_layers, hc_head_dims);
    hc_head_down_ = bind("output_hc_down.weight");
    hc_head_up_ = bind("output_hc_up.weight");
    output_ = bind_optional("output.weight", cfg_.n_layers);
    if (!output_.valid() && token_embd_.valid()) {
        // 词表投影与输入嵌入绑定同一份权重（llama 用 TENSOR_DUPLICATED 表达）。
        output_ = token_embd_;
    }
    if (cfg_.ple_n_heads > 0) {
        // Engram 表按行从内存映射里取：只记下行宽、行数与数据指针，不拷进权重上下文。
        const GgufFile::TensorInfo* info = file.find_tensor("per_layer_token_embd.weight");
        if (info == nullptr) {
            bind_issues_.push_back("缺少张量: per_layer_token_embd.weight");
        } else if (info->ne[0] != cfg_.ple_head_dim) {
            bind_issues_.push_back("per_layer_token_embd 的行宽应为 " +
                                   std::to_string(cfg_.ple_head_dim) + "，实际 " +
                                   std::to_string(info->ne[0]));
        } else {
            // 行字节数用内核的行宽计算：IQ4_NL 每 32 个值 18 字节。
            // 即使普通权重禁用页缓存，也给这张随机行表单独建立只读映射：
            // 无缓冲 pread 会把几十字节的行放大成 4KiB 扇区读，且无法利用页缓存。
            ple_table_ = static_cast<const uint8_t*>(file.map_tensor_data(*info));
            // 映射不可用时记下张量描述，取行时仍可按偏移读文件。
            ple_info_ = ple_table_ != nullptr ? nullptr : info;
            ple_row_type_ = info->type;
            ple_row_bytes_ = sn_row_size(info->type, info->ne[0]);
            ple_rows_ = info->ne[1];
            if (ple_info_ != nullptr) {
                ple_row_buf_.resize(ple_row_bytes_);
            }
        }
    }

    const int head_out = cfg_.head_dim * cfg_.n_head;
    const int kv_out = cfg_.head_dim * cfg_.n_head_kv;

    layers_.resize(static_cast<size_t>(cfg_.n_layer_all));
    for (int il = 0; il < cfg_.n_layer_all; ++il) {
        Layer& layer = layers_[static_cast<size_t>(il)];
        const bool mtp_layer = il >= cfg_.n_layers;
        layer.recurrent = !mtp_layer && cfg_.is_recurrent(il);

        layer.hc_attn_norm = bind(layer_name(il, "hc_attn_norm.weight"), il);
        layer.hc_attn_up = bind(layer_name(il, "hc_attn_up.weight"), il);
        layer.hc_attn_down_inject = bind_optional(layer_name(il, "hc_attn_down_inject.weight"), il);
        if (!layer.hc_attn_down_inject.valid()) {
            layer.hc_attn_down = bind(layer_name(il, "hc_attn_down.weight"), il);
            layer.hc_attn_inject = bind(layer_name(il, "hc_attn_inject.weight"), il);
        }
        const std::vector<int64_t> gamma_dims{cfg_.n_embd, cfg_.hc, 1};
        layer.hc_attn_gamma = bind_dims(layer_name(il, "hc_attn_norm.weight"), il, gamma_dims);
        layer.hc_ffn_norm = bind(layer_name(il, "hc_ffn_norm.weight"), il);
        layer.hc_ffn_gamma = bind_dims(layer_name(il, "hc_ffn_norm.weight"), il, gamma_dims);
        layer.hc_ffn_up = bind(layer_name(il, "hc_ffn_up.weight"), il);
        layer.hc_ffn_down_inject = bind_optional(layer_name(il, "hc_ffn_down_inject.weight"), il);
        if (!layer.hc_ffn_down_inject.valid()) {
            layer.hc_ffn_down = bind(layer_name(il, "hc_ffn_down.weight"), il);
            layer.hc_ffn_inject = bind(layer_name(il, "hc_ffn_inject.weight"), il);
        }

        if (!layer.recurrent) {
            // 全注意力：q 投影一次输出 q|gate（逐头交错，宽度是 head_out 的两倍）。
            layer.attn_q = bind(layer_name(il, "attn_q.weight"), il);
            if (layer.attn_q.valid() && layer.attn_q.ne(1) != head_out * 2) {
                bind_issues_.push_back(fit("第 %d 层的 attn_q 宽度应为 %d（q|gate），实际 %d", il,
                                           head_out * 2, static_cast<int>(layer.attn_q.ne(1))));
            }
            layer.attn_k = bind(layer_name(il, "attn_k.weight"), il);
            layer.attn_v = bind(layer_name(il, "attn_v.weight"), il);
            layer.attn_output = bind(layer_name(il, "attn_output.weight"), il);
            layer.q_norm = bind(layer_name(il, "attn_q_norm.weight"), il);
            layer.k_norm = bind(layer_name(il, "attn_k_norm.weight"), il);
            if (cfg_.indexer_n_head > 0) {
                layer.index_q_proj = bind_optional(layer_name(il, "indexer.q_proj.weight"), il);
                layer.index_k_proj = bind_optional(layer_name(il, "indexer.k_proj.weight"), il);
                layer.index_q_norm = bind_optional(layer_name(il, "indexer.q_norm.weight"), il);
                layer.index_k_norm = bind_optional(layer_name(il, "indexer.k_norm.weight"), il);
            }
            // 融合档的 k/v 由 attn_kv 给出时暂不接入（骨架阶段只认分开的张量）。
            if (!layer.attn_k.valid() || !layer.attn_v.valid()) {
                if (file.find_tensor(layer_name(il, "attn_kv.weight")) != nullptr) {
                    bind_issues_.push_back(
                        fit("第 %d 层使用融合 attn_kv，本阶段尚未接入", il, 0, 0));
                }
            }
            if (kv_out <= 0) {
                bind_issues_.push_back("head_count_kv 非法");
            }
        } else {
            layer.attn_qkv_z = bind_optional(layer_name(il, "attn_qkv_gate.weight"), il);
            if (!layer.attn_qkv_z.valid()) {
                layer.attn_qkv = bind(layer_name(il, "attn_qkv.weight"), il);
                layer.attn_gate = bind(layer_name(il, "attn_gate.weight"), il);
            }
            layer.ssm_conv1d = bind(layer_name(il, "ssm_conv1d.weight"), il);
            layer.ssm_dt = bind(layer_name(il, "ssm_dt.bias"), il);
            layer.ssm_a = bind(layer_name(il, "ssm_a"), il);
            layer.ssm_beta_alpha_cat = bind_optional(layer_name(il, "ssm_beta_alpha.weight"), il);
            if (!layer.ssm_beta_alpha_cat.valid()) {
                layer.ssm_beta = bind(layer_name(il, "ssm_beta.weight"), il);
                layer.ssm_alpha = bind(layer_name(il, "ssm_alpha.weight"), il);
            }
            layer.ssm_norm = bind(layer_name(il, "ssm_norm.weight"), il);
            layer.ssm_out = bind(layer_name(il, "ssm_out.weight"), il);
        }

        if (cfg_.is_ple(il)) {
            layer.ple_key = bind(layer_name(il, "ple_key.weight"), il);
            layer.ple_value = bind(layer_name(il, "ple_value.weight"), il);
            layer.ple_norm_key = bind(layer_name(il, "ple_norm_key.weight"), il);
            layer.ple_norm_query = bind(layer_name(il, "ple_norm_query.weight"), il);
            layer.ple_norm_conv = bind(layer_name(il, "ple_norm_conv.weight"), il);
            layer.ple_conv1d = bind(layer_name(il, "ple_conv1d.weight"), il);
        }

        layer.ffn_gate_inp = bind(layer_name(il, "ffn_gate_inp.weight"), il);
        layer.ffn_down_exps = bind(layer_name(il, "ffn_down_exps.weight"), il);
        layer.ffn_gate_up_exps = bind_optional(layer_name(il, "ffn_gate_up_exps.weight"), il);
        if (!layer.ffn_gate_up_exps.valid()) {
            layer.ffn_gate_exps = bind(layer_name(il, "ffn_gate_exps.weight"), il);
            layer.ffn_up_exps = bind(layer_name(il, "ffn_up_exps.weight"), il);
        }
        layer.ffn_gate_inp_shexp = bind_optional(layer_name(il, "ffn_gate_inp_shexp.weight"), il);
        layer.ffn_gate_shexp = bind_optional(layer_name(il, "ffn_gate_shexp.weight"), il);
        layer.ffn_up_shexp = bind_optional(layer_name(il, "ffn_up_shexp.weight"), il);
        layer.ffn_down_shexp = bind_optional(layer_name(il, "ffn_down_shexp.weight"), il);

        if (mtp_layer) {
            // MTP 块由 [enorm(e) ; hnorm(h)] 经 eh_proj 投到 hc 宽残余，再走一层 QSA 全注意力。
            layer.nextn_eh_proj = bind(layer_name(il, "nextn.eh_proj.weight"), il);
            layer.nextn_enorm = bind(layer_name(il, "nextn.enorm.weight"), il);
            layer.nextn_hnorm = bind(layer_name(il, "nextn.hnorm.weight"), il);
            layer.nextn_hc_head_norm =
            bind_dims(layer_name(il, "nextn.hc_head_norm.weight"), il,
                      {cfg_.n_embd, cfg_.hc, 1});
            layer.nextn_hc_head_down = bind(layer_name(il, "nextn.hc_head_down.weight"), il);
            layer.nextn_hc_head_up = bind(layer_name(il, "nextn.hc_head_up.weight"), il);
        }
    }

    // PLE 卷积核按 F32 重建：抽头乘法要求与 F32 激活动作同类型（文件里可能是 BF16）。
    if (cfg_.ple_n_heads > 0) {
        const int il = cfg_.ple_layers.front();
        const int64_t kern = cfg_.ple_conv_kernel;
        const int64_t width = cfg_.n_embd_out();
        const GgufFile::TensorInfo* info = file.find_tensor(layer_name(il, "ple_conv1d.weight"));
        if (info == nullptr) {
            bind_issues_.push_back("缺少张量: " + layer_name(il, "ple_conv1d.weight"));
        } else if (info->ne[0] != kern || info->ne[1] != width) {
            bind_issues_.push_back(fit("第 %d 层的 ple_conv1d 形状应为 [%d, %d]", il,
                                       static_cast<int>(kern), static_cast<int>(width)));
        } else {
            ple_conv_host.resize(static_cast<size_t>(kern * width));
            std::vector<uint8_t> conv_raw;
            const void* conv_src = file.tensor_data(*info);
            if (conv_src == nullptr) {
                // 无页缓存模式：卷积核很小，直接读进临时缓冲再反量化。
                conv_raw.resize(info->size);
                if (!file.read_tensor_range(*info, 0, info->size, conv_raw.data())) {
                    bind_issues_.push_back("读取张量失败: " + info->name);
                    return;
                }
                conv_src = conv_raw.data();
            }
            if (!dequant_row(info->type, conv_src, ple_conv_host.data(), kern * width)) {
                bind_issues_.push_back("ple_conv1d 的类型无法反量化: " + std::string(dtype_name(info->type)));
            } else {
                const int ple_il = cfg_.ple_layers.front();
                const bool conv_on_host = !use_gpu || (host_split_ && ple_il < gpu_start_);
                Context& target = (host_split_ && ple_il < gpu_start_) ? *host_weights_ : *weights_;
                ple_conv1d_f32_ = target.create_2d(DType::F32, kern, width, "ple_conv1d_f32");
                const size_t conv_bytes = ple_conv_host.size() * sizeof(float);
                if (!ple_conv1d_f32_.valid()) {
                    bind_issues_.push_back("ple_conv1d 的 F32 副本分配失败");
                } else if (conv_on_host && host_mmap) {
                    // 权重上下文只放元数据（主机层直挂映射），F32 副本要自己持有一块主机缓冲。
                    ple_conv_buf_ = Buffer(sn_backend_buft_alloc_buffer(sn_backend_cpu_buffer_type(),
                                                                        conv_bytes));
                    if (!ple_conv_buf_.valid() ||
                        ple_conv_buf_.size() < conv_bytes ||
                        sn_backend_tensor_alloc(ple_conv_buf_.raw(), ple_conv1d_f32_.raw(),
                                                ple_conv_buf_.base()) != SN_STATUS_SUCCESS) {
                        bind_issues_.push_back("ple_conv1d 的 F32 副本分配失败");
                    } else {
                        std::memcpy(ple_conv1d_f32_.data(), ple_conv_host.data(), conv_bytes);
                    }
                } else if (use_gpu) {
                    pending.push_back({ple_conv1d_f32_.raw(), ple_conv_host.data(), conv_bytes});
                } else {
                    std::memcpy(ple_conv1d_f32_.data(), ple_conv_host.data(), conv_bytes);
                }
            }
        }
    }

    if (use_gpu) {
        weights_buf_ = gpu_.alloc_tensors(*weights_);
        if (!weights_buf_.valid()) {
            bind_issues_.push_back("权重显存分配失败");
            return;
        }
        weights_buf_.set_usage(SN_BACKEND_BUFFER_USAGE_WEIGHTS);
        if (host_split_ && !host_mmap) {
            host_weights_buf_ = cpu_.alloc_tensors(*host_weights_);
            if (!host_weights_buf_.valid()) {
                bind_issues_.push_back("下沉层权重的主机内存分配失败");
                return;
            }
            // 必须标成 WEIGHTS：调度器靠这个标记把算子钉在权重所在的设备上，
            // 否则这些层会被当成普通激活张量，算子和权重一起搬到显卡上。
            host_weights_buf_.set_usage(SN_BACKEND_BUFFER_USAGE_WEIGHTS);
        }
        for (const PendingUpload& item : pending) {
            Tensor(item.tensor).upload(item.data, 0, item.size);
        }
        // 无页缓存模式：按块读文件、按块上传，主机侧只留一块 4MiB 的中转缓冲。
        if (!stream.empty()) {
            std::vector<uint8_t> chunk_buf;
            for (const PendingStream& item : stream) {
                const size_t total = item.info->size;
                const size_t chunk = std::min<size_t>(total, 4u << 20);
                if (chunk_buf.size() < chunk) {
                    chunk_buf.resize(chunk);
                }
                for (size_t off = 0; off < total; off += chunk_buf.size()) {
                    const size_t n = std::min(chunk_buf.size(), total - off);
                    if (!file.read_tensor_range(*item.info, off, n, chunk_buf.data())) {
                        bind_issues_.push_back("读取张量失败: " + item.info->name);
                        return;
                    }
                    Tensor(item.tensor).upload(chunk_buf.data(), off, n);
                }
            }
        }
    }

    // 主机侧权重直挂映射时，一次性提示内核预读这些页（不复制、不锁页）。
    if (!mmap_host_tensors.empty()) {
        file.prefetch_tensors(mmap_host_tensors);
    }
}

channel::Status Qwen4ExpModel::load(const channel::LoadConfig& config) {
    unload();

    std::string open_error;
    auto opened = GgufFile::open(config.model_path, &open_error, config.no_page_cache);
    if (!opened) {
        return error(channel::StatusCode::InvalidArgument, open_error);
    }
    // Engram 表按行取用，文件句柄必须活到卸载：文件挂在模型上。
    gguf_ = std::move(opened);
    GgufFile* file = gguf_.get();
    arch_ = file->kv_str("general.architecture");    if (arch_ != "qwen4exp") {
        return error(channel::StatusCode::Unsupported, "只支持 qwen4exp 架构，实际: " + arch_);
    }

    channel::Status st = load_hparams(*file);
    if (!st.ok()) {
        return st;
    }
    cfg_.n_ctx = std::min(config.n_ctx > 0 ? config.n_ctx : kMaxKvContext,
                          std::min(cfg_.n_ctx_train > 0 ? cfg_.n_ctx_train : kMaxKvContext,
                                   kMaxKvContext));
    qsa_mask_zeros_.assign(static_cast<size_t>(cfg_.n_ctx), sn_fp32_to_fp16(0.0f));
    // Qwen4 的 prefill 图与 MoE 工作区按 token 块构建；沿用通用 ubatch 配置。
    // 原生调用方传 0 时仍使用后端保守默认（GPU 32 / CPU 4）。
    if (config.n_ubatch > 0) {
        prefill_chunk_override_ = config.n_ubatch;
    }
    threads_ = config.threads;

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
            // 混合放置时，默认禁止把主机权重的大批量算子提升到 GPU：
            // 否则 prefill 会把每个 CPU 权重跨 PCIe 复制到 GPU，产生大量 split。
            // 全 GPU/纯 CPU 不经过这个混合调度器；显式 op_offload=1 可恢复上游默认行为。
            const bool full_gpu = config.n_gpu_layers < 0 ||
                                  config.n_gpu_layers >= cfg_.n_layer_all;
            const bool op_offload = config.op_offload > 0 ||
                                    (config.op_offload < 0 && full_gpu);
            if (!sched_->init({gpu_.raw(), cpu_.raw()}, 8192, op_offload)) {
                return error(channel::StatusCode::Backend, "图调度器初始化失败");
            }
        }
    }

    // 权重上下文按文件里全部张量的字节数预留（含 MTP 块）；GPU 只建元数据，
    // 前 gpu_layers_ 层的权重进显存缓冲，其余层的权重落在主机内存池（llama 的整层放置）。
    const bool use_gpu = backend_name_ != "cpu";
    // 槽位数 = 主干层数 + 1 个输出/MTP 槽（llama 的 n_layer_all + 1）。
    const int slots = cfg_.n_layer_all;
    gpu_layers_ = use_gpu ? std::clamp(config.n_gpu_layers, 0, slots) : 0;
    gpu_start_ = slots - gpu_layers_;
    host_split_ = use_gpu && gpu_layers_ < slots;
    // 有内存映射时主机侧权重直接挂在映射上，权重上下文只放张量元数据；
    // 只有无页缓存模式（没有映射）才需要一块装得下全部权重的内存池。
    const bool host_mmap = !config.no_page_cache;
    size_t weight_ctx_bytes = (use_gpu ? 64ull : 16ull) << 20;
    weight_ctx_bytes += file->tensors().size() * 512;
    if (!use_gpu && !host_mmap) {
        weight_ctx_bytes = 32ull << 20;
        for (const auto& info : file->tensors()) {
            // Engram 表只做内存映射、按行取用，不进权重池：预留这 10.7GB 等于白占内存。
            if (info.name == "per_layer_token_embd.weight") {
                continue;
            }
            weight_ctx_bytes += info.size + 4096;
        }
    }
    weights_ = std::make_unique<Context>(weight_ctx_bytes, use_gpu || host_mmap);
    if (host_split_) {
        host_weights_ = std::make_unique<Context>(weight_ctx_bytes, /*no_alloc=*/true);
    }
    bind_tensors(*file, use_gpu);

    if (!bind_issues_.empty()) {
        return error(channel::StatusCode::Internal,
                     "qwen4exp 张量绑定未通过:\n" + tensor_report());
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
    cfg_.n_vocab = tokenizer_->vocab_size() > 0 ? static_cast<int>(tokenizer_->vocab_size())
                                                : static_cast<int>(token_embd_.ne(1));

    // 视觉投影（mmproj）：与小模型共用 Qwen3-VL 视觉塔（qwen3vl_merger 投影）。
    // 编码器默认走主机侧：12GB 卡上文本层吃满后给塔留不出空间，塔上卡会把可用层数压到
    // 速度台阶以下；一张图只编码一次，慢约 0.5s，换来省下约 3.6GB 主机内存。
    // SN_MMPROJ_BACKEND=cuda 可强制上卡，载入失败自动回落主机。
    if (!config.mmproj_path.empty()) {
        std::string mmproj_backend = "cpu";
        if (const char* env = std::getenv("SN_MMPROJ_BACKEND")) {
            mmproj_backend = env;
        }
        vision_ = std::make_unique<Qwen3VLVisionEncoder>();
        channel::Status vst = vision_->load(config.mmproj_path, mmproj_backend, threads_);
        if (!vst.ok() && mmproj_backend != "cpu") {
            vision_ = std::make_unique<Qwen3VLVisionEncoder>();
            vst = vision_->load(config.mmproj_path, "cpu", threads_);
        }
        if (!vst.ok()) {
            vision_.reset();
            return vst;
        }
        if (vision_->feature_dim() != cfg_.n_embd) {
            vision_.reset();
            return error(channel::StatusCode::Unsupported,
                         "mmproj 视觉输出维度与文本隐藏维度不匹配");
        }
        media_begin_token_ = tokenizer_->token_id("<|vision_start|>");
        media_end_token_ = tokenizer_->token_id("<|vision_end|>");
        media_placeholder_token_ = tokenizer_->token_id("<|image_pad|>");
        if (media_placeholder_token_ <= 0) {
            media_placeholder_token_ = cfg_.ple_image_token_id;
        }
        if (media_begin_token_ < 0 || media_end_token_ < 0 || media_placeholder_token_ <= 0) {
            vision_.reset();
            return error(channel::StatusCode::Internal, "词表缺少图像边界 token");
        }
    }

    if (!parse_kv_type(config.kv_k, "kv_k", &kv_k_type_).ok()) {
        return error(channel::StatusCode::InvalidArgument, "kv_k 类型非法: " + config.kv_k);
    }
    if (!parse_kv_type(config.kv_v, "kv_v", &kv_v_type_).ok()) {
        return error(channel::StatusCode::InvalidArgument, "kv_v 类型非法: " + config.kv_v);
    }

    // PLE 的嵌入宽度必须正好铺满一条残余流：key/value 都按 n_embd 投影。
    if (cfg_.ple_n_heads > 0) {
        if (cfg_.ple_head_dim * cfg_.ple_n_heads != cfg_.n_embd) {
            return error(channel::StatusCode::Internal,
                         "PLE 的 head_dim*heads 应等于 embedding_length，实际 " +
                             std::to_string(cfg_.ple_head_dim * cfg_.ple_n_heads) + " vs " +
                             std::to_string(cfg_.n_embd));
        }
        if (ple_table_ == nullptr && ple_info_ == nullptr) {
            return error(channel::StatusCode::Internal, "缺少 Engram 表 per_layer_token_embd");
        }
        if (!ple_conv1d_f32_.valid()) {
            return error(channel::StatusCode::Internal, "PLE 卷积核重建失败");
        }
    }

    // 持久状态：全注意力层 KV（F16 / Q8_0）+ 线性注意力卷积/循环状态 + PLE 卷积历史。
    const size_t k_row = dtype_row_size(kv_k_type_, cfg_.head_dim);
    const size_t v_row = dtype_row_size(kv_v_type_, cfg_.head_dim);
    const size_t kv_per_layer =
        (k_row + v_row) * static_cast<size_t>(cfg_.n_head_kv) * static_cast<size_t>(cfg_.n_ctx);
    const size_t conv_bytes =
        static_cast<size_t>(cfg_.ssm_conv_kernel - 1) * conv_dim() * sizeof(float);
    const size_t ssm_bytes =
        static_cast<size_t>(cfg_.ssm_state) * cfg_.ssm_state * cfg_.ssm_dt_rank * sizeof(float);
    const size_t ple_conv_bytes = static_cast<size_t>(cfg_.ple_conv_kernel - 1) *
                                  static_cast<size_t>(cfg_.ple_ngram_size) *
                                  static_cast<size_t>(cfg_.n_embd_out()) * sizeof(float);

    int n_full = 0;
    int n_delta = 0;
    int n_ple = 0;
    int n_qsa = 0;
    for (int i = 0; i < cfg_.n_layer_all; ++i) {
        if (layers_[static_cast<size_t>(i)].recurrent) {
            ++n_delta;
        } else {
            ++n_full;
        }
        if (cfg_.is_ple(i)) {
            ++n_ple;
        }
        if (cfg_.is_qsa(i)) {
            ++n_qsa;
        }
    }
    // QSA 的索引缓存（原始 key，按 token 位置对齐）与池表（末尾多一行哑元）。
    const int64_t idx_dim = cfg_.indexer_head_size;
    n_pool_max_ = cfg_.indexer_kpool > 0 ? std::max(1, cfg_.n_ctx / cfg_.indexer_kpool) : 0;
    const size_t idx_cache_bytes =
        n_qsa > 0 ? static_cast<size_t>(idx_dim) * static_cast<size_t>(cfg_.n_ctx) * sizeof(float)
                  : 0;
    const size_t pool_bytes =
        n_qsa > 0 ? static_cast<size_t>(idx_dim) * static_cast<size_t>(n_pool_max_ + 1) * sizeof(float)
                  : 0;

    // 投机解码：草稿是模型自带的 MTP 块，验证批次的候选槽按草稿上限预留。
    mtp_draft_max_ = config.spec_draft_max;
    mtp_active_ = cfg_.has_mtp && config.spec_draft_max > 0;

    size_t state_data_bytes = 64ull << 20;
    state_data_bytes += static_cast<size_t>(n_full) * kv_per_layer;
    state_data_bytes += static_cast<size_t>(n_delta) * (conv_bytes + ssm_bytes);
    state_data_bytes += static_cast<size_t>(n_ple) * ple_conv_bytes;
    state_data_bytes += static_cast<size_t>(n_qsa) * (idx_cache_bytes + pool_bytes);
    if (cfg_.has_mtp) {
        // 卷积要 j=0..T，循环状态要 s=0..T-1，T 最大为草稿上限 + 1。
        // 槽位与草稿开关无关，按模型能力一次性分配：允许运行期开关而不必重载。
        state_data_bytes += static_cast<size_t>(n_delta) * (conv_bytes + ssm_bytes) *
                            static_cast<size_t>(kSpecMaxDraft + 2);
        state_data_bytes += static_cast<size_t>(n_ple) * ple_conv_bytes *
                            static_cast<size_t>(kSpecMaxDraft + 2);
    }
    state_ctx_ = std::make_unique<Context>(use_gpu ? (32ull << 20) : state_data_bytes, use_gpu);
    if (host_split_) {
        host_state_ctx_ = std::make_unique<Context>(32ull << 20, /*no_alloc=*/true);
    }

    const size_t n_all = static_cast<size_t>(cfg_.n_layer_all);
    k_caches_.assign(n_all, Tensor());
    v_caches_.assign(n_all, Tensor());
    conv_states_.assign(n_all, Tensor());
    ssm_states_.assign(n_all, Tensor());
    ple_conv_states_.assign(n_all, Tensor());
    indexer_k_.assign(n_all, Tensor());
    pool_table_.assign(n_all, Tensor());
    spec_conv_.assign(n_all, Tensor());
    spec_ssm_.assign(n_all, Tensor());
    spec_ple_.assign(n_all, Tensor());
    const int64_t ple_hist_len =
        static_cast<int64_t>(cfg_.ple_conv_kernel - 1) * cfg_.ple_ngram_size *
        static_cast<int64_t>(cfg_.n_embd_out());
    for (int i = 0; i < cfg_.n_layer_all; ++i) {
        // 状态跟着层走：下沉层的 KV / 卷积 / 循环状态都留在主机内存。
        Context& sctx =
            (host_split_ && i < gpu_start_) ? *host_state_ctx_ : *state_ctx_;
        if (layers_[static_cast<size_t>(i)].recurrent) {
            conv_states_[static_cast<size_t>(i)] =
                sctx.create_1d(DType::F32,
                                      static_cast<int64_t>(cfg_.ssm_conv_kernel - 1) * conv_dim(),
                                      "conv_state");
            ssm_states_[static_cast<size_t>(i)] =
                sctx.create_1d(DType::F32,
                                      static_cast<int64_t>(cfg_.ssm_state) * cfg_.ssm_state *
                                          cfg_.ssm_dt_rank,
                                      "ssm_state");
            if (cfg_.has_mtp) {
                spec_conv_[static_cast<size_t>(i)] = sctx.create_1d(
                    DType::F32,
                    static_cast<int64_t>(cfg_.ssm_conv_kernel - 1) * conv_dim() *
                        (kSpecMaxDraft + 2),
                    "spec_conv");
                spec_ssm_[static_cast<size_t>(i)] = sctx.create_1d(
                    DType::F32,
                    static_cast<int64_t>(cfg_.ssm_state) * cfg_.ssm_state * cfg_.ssm_dt_rank *
                        (kSpecMaxDraft + 1),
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
        if (cfg_.is_ple(i)) {
            ple_conv_states_[static_cast<size_t>(i)] =
                sctx.create_1d(DType::F32, ple_hist_len, "ple_conv_state");
            if (cfg_.has_mtp) {
                spec_ple_[static_cast<size_t>(i)] = sctx.create_1d(
                    DType::F32, ple_hist_len * (kSpecMaxDraft + 2), "spec_ple");
            }
        }
        if (cfg_.is_qsa(i)) {
            const Layer& layer = layers_[static_cast<size_t>(i)];
            if (!layer.index_q_proj.valid() || !layer.index_k_proj.valid() ||
                !layer.index_q_norm.valid() || !layer.index_k_norm.valid()) {
                return error(channel::StatusCode::Internal,
                             "QSA 层的 indexer 张量缺失: 第 " + std::to_string(i) + " 层");
            }
            indexer_k_[static_cast<size_t>(i)] =
                sctx.create_2d(DType::F32, idx_dim, cfg_.n_ctx, "indexer_k");
            pool_table_[static_cast<size_t>(i)] =
                sctx.create_2d(DType::F32, idx_dim, n_pool_max_ + 1, "pool_table");
        }
    }
    for (int i = 0; i < cfg_.n_layer_all; ++i) {
        if (k_caches_[static_cast<size_t>(i)].valid()) {
            kv_bytes_ += k_caches_[static_cast<size_t>(i)].bytes();
        }
        if (v_caches_[static_cast<size_t>(i)].valid()) {
            kv_bytes_ += v_caches_[static_cast<size_t>(i)].bytes();
        }
    }

    ple_hist_.assign(static_cast<size_t>(cfg_.n_ctx), -1);

    if (use_gpu) {
        state_buf_ = gpu_.alloc_tensors(*state_ctx_);
        if (!state_buf_.valid()) {
            return error(channel::StatusCode::Backend, "状态显存分配失败");
        }
        state_buf_.clear();
        if (host_split_) {
            host_state_buf_ = cpu_.alloc_tensors(*host_state_ctx_);
            if (!host_state_buf_.valid()) {
                return error(channel::StatusCode::Backend, "下沉层状态内存分配失败");
            }
            host_state_buf_.clear();
        }

        // 用最坏情况（一个 prefill 分块 + 满上下文 KV 视图）预留计算缓冲。
        const int chunk = prefill_chunk();
        Context measure(512ull << 20, /*no_alloc=*/true);
        Graph measure_graph(measure, kMaxGraphNodes);
        auto mtok = measure.create_1d(DType::I32, chunk, "tokens");
        auto mpos = measure.create_1d(DType::I32, chunk * 4, "pos");
        Tensor mmask;
        if (dense_mask_required(mtp_active_)) {
            mmask = measure.create_2d(DType::F16, cfg_.n_ctx, chunk, "mask");
        }
        auto mkv = measure.create_1d(DType::I64, chunk, "kv_idx");
        std::vector<float> ple_host(static_cast<size_t>(cfg_.n_embd) * static_cast<size_t>(chunk),
                                    0.0f);
        std::vector<Tensor> mwrites;
        // 用最坏情况建图：满上下文（含最长池列表）下的一个 prefill 分块。
        Tensor mh;
        Tensor mfinal = build_forward(measure, mtok, mpos, mmask, mkv, chunk, cfg_.n_ctx, cfg_.n_ctx,
                                      std::max(0, cfg_.n_ctx - chunk),
                                      cfg_.ple_n_heads > 0 ? ple_host.data() : nullptr, nullptr,
                                      nullptr, nullptr, &mwrites, &mh);
        mwrites.push_back(mfinal);
        if (!measure_graph.build(mwrites) || !sched_->reserve(measure_graph.raw())) {
            return error(channel::StatusCode::Backend, "CUDA 计算缓冲预留失败");
        }
        if (mtp_active_) {
            // 投机验证批次：T = 草稿上限 + 1，带状态快照与 MTP 层。
            const int spec_t = kSpecMaxDraft + 1;
            Context sctx(256ull << 20, /*no_alloc=*/true);
            Graph sgraph(sctx, kMaxGraphNodes);
            auto stok = sctx.create_1d(DType::I32, spec_t, "tokens");
            auto spos = sctx.create_1d(DType::I32, spec_t * 4, "pos");
            Tensor smask;
            if (dense_mask_required(true)) {
                smask = sctx.create_2d(DType::F16, cfg_.n_ctx, spec_t, "mask");
            }
            auto skv = sctx.create_1d(DType::I64, spec_t, "kv_idx");
            SpecSnapshots sspec;
            sspec.ssm.resize(static_cast<size_t>(cfg_.n_layer_all));
            sspec.conv.resize(static_cast<size_t>(cfg_.n_layer_all));
            sspec.ple.resize(static_cast<size_t>(cfg_.n_layer_all));
            std::vector<float> sple(static_cast<size_t>(cfg_.n_embd) * static_cast<size_t>(spec_t),
                                    0.0f);
            std::vector<float> sprev(static_cast<size_t>(cfg_.n_embd_out()), 0.0f);
            std::vector<Tensor> swrites;
            Tensor sh;
            Tensor sfinal = build_forward(
                sctx, stok, spos, smask, skv, spec_t, cfg_.n_ctx, cfg_.n_ctx, 1,
                cfg_.ple_n_heads > 0 ? sple.data() : nullptr, nullptr, nullptr, nullptr,
                &swrites, &sh, spec_t, &sspec);
            swrites.push_back(sfinal);
            // MTP 层与主干同图：预留时也要把它算进来（含它自己那份 QSA 批次）。
            build_mtp_block(sctx, sh, stok, spos, smask, skv, 1, spec_t, cfg_.n_ctx, &swrites,
                            nullptr, false);
            if (!sgraph.build(swrites) || !sched_->reserve(sgraph.raw())) {
                return error(channel::StatusCode::Backend, "CUDA 投机缓冲预留失败");
            }
        }
        sched_reserved_ = true;
    } else {
        auto clear = [](Tensor& t) {
            if (t.valid()) {
                std::memset(t.data(), 0, t.bytes());
            }
        };
        for (auto& v : k_caches_) {
            clear(v);
        }
        for (auto& v : v_caches_) {
            clear(v);
        }
        for (auto& v : conv_states_) {
            clear(v);
        }
        for (auto& v : ssm_states_) {
            clear(v);
        }
        for (auto& v : ple_conv_states_) {
            clear(v);
        }
        for (auto& v : indexer_k_) {
            clear(v);
        }
        for (auto& v : pool_table_) {
            clear(v);
        }
        for (auto& v : spec_conv_) {
            clear(v);
        }
        for (auto& v : spec_ssm_) {
            clear(v);
        }
        for (auto& v : spec_ple_) {
            clear(v);
        }
    }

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
    snapshots_ = KvSnapshotCache{};
    snapshots_.configure(static_cast<int64_t>(config.kv_prefix_cache_mb) * 1024 * 1024);
    if (snapshots_.enabled()) {
        KvSnapshotCache parked;
        if (kv_snapshot_registry().take(fingerprint_, &parked)) {
            snapshots_ = std::move(parked);
            snapshots_.configure(static_cast<int64_t>(config.kv_prefix_cache_mb) * 1024 * 1024);
        }
    }
    session_valid_ = false;
    session_key_.clear();
    session_tokens_.clear();
    session_priority_ = 0;
    prefix_valid_ = false;
    prefix_state_.clear();
    prefix_tokens_.clear();
    return channel::Status::success();
}

Context& Qwen4ExpModel::work_context(size_t work_bytes, bool no_alloc) {
    if (!work_ || work_->size() < work_bytes) {
        work_ = std::make_unique<Context>(work_bytes, no_alloc);
    } else {
        work_->reset();
    }
    return *work_;
}

Qwen4ExpModel::HcMix Qwen4ExpModel::build_hc_mix(Context& ctx, const Tensor& x,
                                                 const Tensor& w_norm, const Tensor& w_down,
                                                 const Tensor& w_down_inject, const Tensor& w_up,
                                                 const Tensor& w_inject, int T, int il,
                                                 const char* tag) {
    const int hc = cfg_.hc;
    const int n_embd = cfg_.n_embd;
    const int hc_dim = cfg_.n_embd_out();
    const std::string p(tag);

    // 分组 RMSNorm：每条残余流各自按 n_embd 归一化，再乘 [n_embd, hc, 1] 的 gamma。
    // gamma 在加载时已按 3 维单独建张量，这里直接广播，避免用权重视图。
    Tensor gamma = w_norm;
    Tensor xn3 = op::mul(ctx, op::rms_norm(ctx, x, cfg_.eps), gamma, (p + "_norm").c_str());
    Tensor xn = op::reshape_2d(ctx, xn3, hc_dim, T, (p + "_xn").c_str());

    Tensor lo;
    Tensor inject;
    if (w_down_inject.valid()) {
        // 融合档：一次 matmul 得到 [hc_low_rank | hc]，两段都乘 1/hc 再切开。
        Tensor li = op::matmul(ctx, w_down_inject, xn, (p + "_down_inject").c_str());
        li = op::scale(ctx, li, 1.0f / static_cast<float>(hc), (p + "_down_scale").c_str());
        const size_t row = li.nb(1);
        lo = op::view_2d(ctx, li, cfg_.hc_low_rank, T, row, 0, (p + "_lo").c_str());
        Tensor inj = op::view_2d(ctx, li, hc, T, row,
                                 sizeof(float) * static_cast<size_t>(cfg_.hc_low_rank),
                                 (p + "_inject").c_str());
        inject = op::cont(ctx, inj, (p + "_inject_cont").c_str());
    } else {
        lo = op::scale(ctx, op::matmul(ctx, w_down, xn, (p + "_down").c_str()),
                       1.0f / static_cast<float>(hc), (p + "_down_scale").c_str());
        if (w_inject.valid()) {
            inject = op::scale(ctx, op::matmul(ctx, w_inject, xn, (p + "_inject").c_str()),
                               1.0f / static_cast<float>(hc), (p + "_inject_scale").c_str());
        }
    }
    lo = op::silu(ctx, lo, (p + "_lo_silu").c_str());
    Tensor gate = op::matmul(ctx, w_up, lo, (p + "_gate").c_str());  // [hc_dim, T]
    Tensor mixed;
    if (il >= 0) {
        Tensor x3 = op::reshape_3d(ctx, xn, n_embd, hc, T, (p + "_xn3").c_str());
        Tensor g3 = op::reshape_3d(ctx, gate, n_embd, hc, T, (p + "_gate3").c_str());
        mixed = op::dsv4_hc_pre_gated(ctx, x3, g3, 1.0f / static_cast<float>(hc),
                                      (p + "_mixed").c_str());
    } else {
        Tensor gated = op::mul(ctx, xn, op::sigmoid(ctx, gate, (p + "_sigmoid").c_str()),
                               (p + "_gated").c_str());
        Tensor g3 = op::reshape_3d(ctx, gated, n_embd, hc, T, (p + "_gated3").c_str());
        mixed = op::view_2d(ctx, g3, n_embd, T, g3.nb(2), 0, (p + "_stream0").c_str());
        for (int c = 1; c < hc; ++c) {
            Tensor s = op::view_2d(ctx, g3, n_embd, T, g3.nb(2),
                                   static_cast<size_t>(c) * g3.nb(1), (p + "_stream").c_str());
            mixed = op::add(ctx, mixed, s, (p + "_stream_sum").c_str());
        }
        mixed = op::scale(ctx, mixed, 1.0f / static_cast<float>(hc), (p + "_mixed").c_str());
    }
    return {mixed, inject};
}

Tensor Qwen4ExpModel::build_hc_combine(Context& ctx, const Tensor& residual, const Tensor& block_out,
                                       const Tensor& inject, int T, int il, const char* tag) {
    const int hc = cfg_.hc;
    const int n_embd = cfg_.n_embd;
    const std::string p(tag);

    // 2*sigmoid 让散播权重以 1 为中心：零注入时退化成普通残差相加。
    // 通用后端使用变换后的 w；CUDA 融合器识别 SCALE -> SIGMOID -> SCALE -> HC_POST
    // 后会直接读取 inject，并在融合 kernel 内完成两次缩放与 sigmoid。
    Tensor w = op::scale(ctx, op::sigmoid(ctx, inject, (p + "_sig").c_str()), 2.0f,
                         (p + "_w").c_str());
    if (il >= 0) {
        return op::dsv4_hc_post(ctx, block_out, residual, w, (p + "_out").c_str());
    }
    Tensor w3 = op::reshape_3d(ctx, w, 1, hc, T, (p + "_w3").c_str());
    Tensor b = op::reshape_3d(ctx, block_out, n_embd, 1, T, (p + "_b3").c_str());
    b = op::repeat_to(ctx, b, n_embd, hc, T, (p + "_b_rep").c_str());
    return op::add(ctx, residual, op::mul(ctx, b, w3, (p + "_scatter").c_str()),
                   (p + "_out").c_str());
}

// ---- QSA（DSA indexer）：按块池化的稀疏注意力 ----
//
// 把缓存的 cell 按 compress_ratio 分块：块满 kpool 个 cell 后，用成员 key 的均值
// （norm + 首位成员位置旋转）得到该块的 pooled key。每个 token 只对「块尾不晚于自己」
// 的池打分，取前 top_k/kpool 个池的成员 cell，加上自己所在未完成块的尾部 cell，
// 构成稀疏注意力掩码；其余 cell 全屏蔽。

void Qwen4ExpModel::build_qsa_batch(int p0, int T, QsaBatch* out) {
    QsaBatch& b = *out;
    const int kpool = cfg_.indexer_kpool;
    const int n_kv = p0 + T;
    const int n_pool_real = n_kv / kpool;
    // 图里的池数量补齐到 32 的倍数：形状稳定，哑元池由掩码屏蔽。
    int n_pool = std::min(n_pool_max_, ((std::max(1, n_pool_real) + 31) / 32) * 32);
    n_pool = std::max(n_pool, 1);

    // 本批新完成的池：块尾落在 [p0, p0 + T) 内。
    const int first_new = p0 / kpool;
    const int n_new_real = std::max(0, n_pool_real - first_new);
    const int n_new = std::max(1, n_new_real);
    const int n_top_pool = std::max(1, std::min(n_pool, cfg_.indexer_top_k / kpool));

    b.n_pool = n_pool;
    b.n_pool_real = n_pool_real;
    b.n_new = n_new;
    b.n_top_pool = n_top_pool;
    b.n_sel = std::min(n_kv, kpool * n_top_pool + (kpool - 1));

    // 新池的成员 cell 与写回行号；补齐项写哑元行，成员取本批首个 cell（只为让图内数值有限）。
    b.new_cells.assign(static_cast<size_t>(n_new) * static_cast<size_t>(kpool), 0);
    b.new_rep.assign(static_cast<size_t>(n_new), 0);
    b.new_pos.assign(static_cast<size_t>(n_new) * 4, 0);
    for (int p = 0; p < n_new; ++p) {
        const bool real = p < n_new_real;
        const int pool = first_new + p;
        const int32_t first_cell = real ? static_cast<int32_t>(pool * kpool) : p0;
        const int32_t cell = std::min(std::max(first_cell, 0), n_kv - 1);
        b.new_rep[static_cast<size_t>(p)] = real ? pool : n_pool_max_;
        for (int k = 0; k < kpool; ++k) {
            b.new_cells[static_cast<size_t>(p * kpool + k)] =
                real ? static_cast<int32_t>(pool * kpool + k) : cell;
        }
        for (int s = 0; s < 3; ++s) {
            b.new_pos[static_cast<size_t>(s) * static_cast<size_t>(n_new) +
                      static_cast<size_t>(p)] = real ? first_cell : cell;
        }
        b.new_pos[static_cast<size_t>(3) * static_cast<size_t>(n_new) +
                  static_cast<size_t>(p)] = 0;
    }

    // 池可见性：块尾不晚于 token 位置；补齐池与尚不可见的池一律 -inf。
    const sn_fp16_t keep = sn_fp32_to_fp16(0.0f);
    const sn_fp16_t drop = sn_fp32_to_fp16(-std::numeric_limits<float>::infinity());
    b.pool_mask.assign(static_cast<size_t>(n_pool) * static_cast<size_t>(T), drop);
    for (int t = 0; t < T; ++t) {
        const int nv = (p0 + t + 1) / kpool;
        for (int j = 0; j < std::min(nv, n_pool); ++j) {
            b.pool_mask[static_cast<size_t>(j) + static_cast<size_t>(t) *
                                                 static_cast<size_t>(n_pool)] = keep;
        }
    }

    // 池成员 cell（所有 token 共用）：真实池按块内顺序，补齐池指向 0 号 cell。
    b.pool_idxs.assign(static_cast<size_t>(kpool) * static_cast<size_t>(n_pool), 0);
    for (int j = 0; j < n_pool; ++j) {
        for (int k = 0; k < kpool; ++k) {
            b.pool_idxs[static_cast<size_t>(j * kpool + k)] =
                (j < n_pool_real) ? j * kpool + k : 0;
        }
    }

    // 尾部 cell：token 所在未完成块中位置不大于它的 cell；缺失写 -1（图内跳过）。
    b.tail_idxs.assign(static_cast<size_t>(kpool - 1) * static_cast<size_t>(T), -1);
    for (int t = 0; t < T; ++t) {
        const int p = p0 + t;
        const int n_tail = (p + 1) % kpool;
        for (int k = 0; k < kpool - 1; ++k) {
            b.tail_idxs[static_cast<size_t>(t) * static_cast<size_t>(kpool - 1) +
                        static_cast<size_t>(k)] = (k < n_tail) ? (p - k) : -1;
        }
    }

    // 逐头权重：参考实现是「每个头都取 1/sqrt(idx_dim)」的整流和。
    const float w = 1.0f / std::sqrt(static_cast<float>(cfg_.indexer_head_size));
    b.weights.assign(static_cast<size_t>(cfg_.indexer_n_head) * static_cast<size_t>(T), w);
}

void Qwen4ExpModel::create_qsa_tensors(Context& ctx, int T, int kv_len, QsaBatch* out) {
    const int kpool = cfg_.indexer_kpool;
    QsaBatch& b = *out;
    b.t_new_cells = ctx.create_1d(DType::I32, static_cast<int64_t>(b.n_new) * kpool,
                                  "qsa_new_cells");
    b.t_new_rep = ctx.create_1d(DType::I64, b.n_new, "qsa_new_rep");
    b.t_new_pos = ctx.create_1d(DType::I32, static_cast<int64_t>(b.n_new) * 4, "qsa_new_pos");
    b.t_pool_mask = ctx.create_2d(DType::F16, b.n_pool, T, "qsa_pool_mask");
    b.t_pool_idxs = ctx.create_2d(DType::I32, kpool, b.n_pool, "qsa_pool_idxs");
    b.t_tail = ctx.create_2d(DType::I32, kpool - 1, T, "qsa_tail");
    b.t_weights = ctx.create_4d(DType::F32, cfg_.indexer_n_head, T, 1, 1, "qsa_weights");
    b.t_mask_base = ctx.create_4d(DType::F16, kv_len, 1, 1, 1, "qsa_mask_base");
}

Tensor Qwen4ExpModel::build_qsa_mask(Context& ctx, const Layer& layer, const Tensor& x,
                                     const Tensor& pos, const Tensor& kv_idx, int T, int kv_len,
                                     int il, QsaBatch& qsa, std::vector<Tensor>* writes) {
    const int idx_dim = cfg_.indexer_head_size;
    const int n_idx_h = cfg_.indexer_n_head;
    const int kpool = cfg_.indexer_kpool;
    const int n_pool = qsa.n_pool;
    const int n_new = qsa.n_new;

    op::RopeMultiConfig rope;
    rope.n_dims = cfg_.rope_dims;
    for (int s = 0; s < 4; ++s) {
        rope.sections[s] = cfg_.rope_sections[s];
    }
    rope.type = op::RopeType::MRoPE;
    rope.n_ctx_orig = cfg_.n_ctx_train;
    rope.freq_base = cfg_.rope_base;

    // 1. 原始 key 写入索引缓存（按 token 位置对齐）。
    Tensor& idx_cache = indexer_k_[static_cast<size_t>(il)];
    Tensor idx_view = op::reshape_2d(ctx, idx_cache, idx_dim, cfg_.n_ctx, "idx_k");
    Tensor k_raw = op::matmul(ctx, layer.index_k_proj, x, "idx_k_raw");
    writes->push_back(op::set_rows(ctx, idx_view, k_raw, kv_idx, "idx_k_write"));

    // 2. 新完成的池：成员原始 key 的均值 → norm → 按首位成员位置旋转 → 写回池表。
    Tensor rows = op::get_rows(ctx, idx_view, qsa.t_new_cells, "idx_pool_rows");
    Tensor rows3 = op::reshape_3d(ctx, rows, idx_dim, kpool, n_new, "idx_pool_rows3");
    Tensor pooled = op::view_2d(ctx, rows3, idx_dim, n_new, rows3.nb(2), 0, "idx_pool_first");
    for (int k = 1; k < kpool; ++k) {
        Tensor part = op::view_2d(ctx, rows3, idx_dim, n_new, rows3.nb(2),
                                  static_cast<size_t>(k) * rows3.nb(1), "idx_pool_part");
        pooled = op::add(ctx, pooled, part, "idx_pool_sum");
    }
    pooled = op::scale(ctx, pooled, 1.0f / static_cast<float>(kpool), "idx_pool_mean");
    pooled = op::mul(ctx, op::rms_norm(ctx, pooled, cfg_.eps), layer.index_k_norm, "idx_pool_norm");
    Tensor pooled3 = op::reshape_3d(ctx, pooled, idx_dim, 1, n_new, "idx_pool3");
    pooled3 = op::rope_multi(ctx, pooled3, qsa.t_new_pos, rope, "idx_pool_rope");
    pooled = op::reshape_2d(ctx, pooled3, idx_dim, n_new, "idx_pool_flat");
    writes->push_back(op::set_rows(ctx, pool_table_[static_cast<size_t>(il)], pooled, qsa.t_new_rep,
                                   "idx_pool_store"));

    // 3. 查询向量：投影 → norm → 旋转。
    Tensor q = op::matmul(ctx, layer.index_q_proj, x, "idx_q");
    q = op::reshape_3d(ctx, q, idx_dim, n_idx_h, T, "idx_q3");
    q = op::mul(ctx, op::rms_norm(ctx, q, cfg_.eps), layer.index_q_norm, "idx_q_norm");
    q = op::rope_multi(ctx, q, pos, rope, "idx_q_rope");
    Tensor q4 = op::reshape_4d(ctx, q, idx_dim, n_idx_h, T, 1, "idx_q4");

    // 4. 逐池打分（池表前 n_pool 行），不可见池的掩码把分数压到 -inf。
    Tensor table = pool_table_[static_cast<size_t>(il)];
    Tensor pool_view = op::view_2d(ctx, table, idx_dim, n_pool, table.nb(1), 0, "idx_pool_view");
    Tensor k4 = op::reshape_4d(ctx, pool_view, idx_dim, 1, n_pool, 1, "idx_k4");
    Tensor score = op::lightning_indexer(ctx, q4, k4, qsa.t_weights, qsa.t_pool_mask, "idx_score");
    Tensor score2 = op::reshape_2d(ctx, score, n_pool, T, "idx_score2");

    // 5. top-k 池 → 稀疏掩码：只保留被选中池的成员 cell 与尾部 cell。
    Tensor top = op::top_k(ctx, score2, qsa.n_top_pool, "idx_topk");
    Tensor sel = op::top_k_mask(ctx, qsa.t_mask_base, top, score2, qsa.t_pool_idxs, qsa.t_tail,
                                "idx_sel");
    Tensor sel2d = op::reshape_2d(ctx, sel, kv_len, T, "idx_sel2d");
    if (std::getenv("QWEN4_DUMP_SEL") != nullptr && sel_dump_.empty()) {
        sel_dump_.push_back(sel2d);
    }
    return sel2d;
}

Tensor Qwen4ExpModel::build_attention_layer(Context& ctx, const Layer& layer, const Tensor& x,
                                            const Tensor& pos, const Tensor& mask,
                                            const Tensor& kv_idx, int T, int kv_total, int kv_len,
                                            int il, QsaBatch* qsa, std::vector<Tensor>* writes) {
    const int q_dim = cfg_.head_dim * cfg_.n_head;

    // q 投影一次给出 [q | gate]，每个头内两段交错。
    Tensor q_full = op::matmul(ctx, layer.attn_q, x, "q_full");
    const size_t head_stride = static_cast<size_t>(cfg_.head_dim) * 2 * sizeof(float);
    Tensor q = op::view_3d(ctx, q_full, cfg_.head_dim, cfg_.n_head, T, head_stride, q_full.nb(1), 0,
                           "q");
    Tensor gate = op::view_3d(ctx, q_full, cfg_.head_dim, cfg_.n_head, T, head_stride,
                              q_full.nb(1), static_cast<size_t>(cfg_.head_dim) * sizeof(float),
                              "gate");

    Tensor k = op::matmul(ctx, layer.attn_k, x, "k");
    Tensor v = op::matmul(ctx, layer.attn_v, x, "v");

    q = op::mul(ctx, op::rms_norm(ctx, q, cfg_.eps), layer.q_norm, "q_norm");
    k = op::reshape_3d(ctx, k, cfg_.head_dim, cfg_.n_head_kv, T, "k3");
    k = op::mul(ctx, op::rms_norm(ctx, k, cfg_.eps), layer.k_norm, "k_norm");
    v = op::reshape_3d(ctx, v, cfg_.head_dim, cfg_.n_head_kv, T, "v3");

    op::RopeMultiConfig rope;
    rope.n_dims = cfg_.rope_dims;
    for (int s = 0; s < 4; ++s) {
        rope.sections[s] = cfg_.rope_sections[s];
    }
    rope.type = op::RopeType::MRoPE;
    rope.n_ctx_orig = cfg_.n_ctx_train;
    rope.freq_base = cfg_.rope_base;
    q = op::rope_multi(ctx, q, pos, rope, "q_rope");
    k = op::rope_multi(ctx, k, pos, rope, "k_rope");

    Tensor& k_cache = k_caches_[static_cast<size_t>(il)];
    Tensor& v_cache = v_caches_[static_cast<size_t>(il)];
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
    const float scale = cfg_.attention_scale > 0.0f
                            ? cfg_.attention_scale
                            : 1.0f / std::sqrt(static_cast<float>(cfg_.head_dim));

    // QSA 层把稠密因果掩码换成「按块池化后挑 top-k」的稀疏掩码。
    Tensor used_mask = mask;
    if (qsa != nullptr && qsa_enabled_for_layer(il)) {
        used_mask = build_qsa_mask(ctx, layer, x, pos, kv_idx, T, kv_len, il, *qsa, writes);
    }
    Tensor attn = op::flash_attn_ext(ctx, qp, kp, vp, used_mask, scale, 0.0f, 0.0f, "attn");
    if (qsa != nullptr && used_mask.raw() != mask.raw()) {
        // 稀疏掩码：每行最多 n_sel 个有限项，显式收紧内核算法的 KV 上界。
        op::flash_attn_ext_set_n_kv_max(attn, qsa->n_sel);
    }
    attn = op::reshape_2d(ctx, attn, q_dim, T, "attn2d");

    Tensor gate2d = op::cont(ctx, gate, "gate_cont");
    gate2d = op::reshape_2d(ctx, gate2d, q_dim, T, "gate2d");
    attn = op::mul(ctx, attn, op::sigmoid(ctx, gate2d, "gate_sigmoid"), "attn_gated");

    return op::matmul(ctx, layer.attn_output, attn, "attn_proj");
}

Tensor Qwen4ExpModel::build_delta_layer(Context& ctx, const Layer& layer, const Tensor& x, int T,
                                        int il, std::vector<Tensor>* writes, int snapshots,
                                        SpecSnapshots* spec) {
    const int conv_dim = this->conv_dim();
    const int head_k = cfg_.ssm_state;
    const int n_k = cfg_.ssm_group;
    const int n_v = cfg_.ssm_dt_rank;
    const int head_v = cfg_.ssm_state;
    const int key_dim = head_k * n_k;
    const int value_dim = head_v * n_v;

    // 融合档一次 matmul 给出 [qkv | z]，z 是后 value_dim 行。
    Tensor qkv;
    Tensor z;
    if (layer.attn_qkv_z.valid()) {
        Tensor qkvz = op::matmul(ctx, layer.attn_qkv_z, x, "qkvz");
        qkv = op::view_2d(ctx, qkvz, conv_dim, T, qkvz.nb(1), 0, "qkv");
        z = op::view_2d(ctx, qkvz, value_dim, T, qkvz.nb(1),
                        sizeof(float) * static_cast<size_t>(conv_dim), "z");
    } else {
        qkv = op::matmul(ctx, layer.attn_qkv, x, "qkv");
        z = op::matmul(ctx, layer.attn_gate, x, "z");
    }

    // beta / alpha 也可以融合成一次 matmul（前 n_v 行 beta，后 n_v 行 alpha）。
    Tensor beta;
    Tensor alpha;
    if (layer.ssm_beta_alpha_cat.valid()) {
        Tensor ba = op::matmul(ctx, layer.ssm_beta_alpha_cat, x, "beta_alpha");
        // 融合档的两段是同一个 matmul 的视图，reshape 前必须先物化（行跨距不连续）。
        Tensor b2 = op::cont(ctx, op::view_2d(ctx, ba, n_v, T, ba.nb(1), 0, "beta_row"),
                             "beta_cont");
        beta = op::reshape_4d(ctx, b2, 1, n_v, T, 1, "beta4");
        Tensor a2 = op::cont(ctx,
                             op::view_2d(ctx, ba, n_v, T, ba.nb(1),
                                         sizeof(float) * static_cast<size_t>(n_v), "alpha_row"),
                             "alpha_cont");
        alpha = op::reshape_3d(ctx, a2, n_v, T, 1, "alpha3");
    } else {
        beta = op::reshape_4d(ctx, op::matmul(ctx, layer.ssm_beta, x, "beta"), 1, n_v, T, 1,
                              "beta4");
        alpha = op::reshape_3d(ctx, op::matmul(ctx, layer.ssm_alpha, x, "alpha"), n_v, T, 1,
                               "alpha3");
    }
    beta = op::sigmoid(ctx, beta, "beta_sig");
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
    // 投机验证批次里用它把「只接受前 keep 个」的状态取回来。
    const int64_t snap_count = spec != nullptr ? static_cast<int64_t>(snapshots) : 1;
    Tensor gdn = op::gated_delta_net(ctx, q_conv, k_conv, v_conv, gate, beta, state, snap_count,
                                     "gdn");

    const size_t scores_bytes = static_cast<size_t>(head_v) * n_v * T * sizeof(float);
    const size_t state_bytes = static_cast<size_t>(head_v) * head_v * n_v * sizeof(float);
    Tensor scores = op::view_4d(ctx, gdn, head_v, n_v, T, 1,
                                static_cast<size_t>(head_v) * sizeof(float),
                                static_cast<size_t>(head_v) * n_v * sizeof(float), scores_bytes,
                                0, "gdn_scores");
    Tensor new_state = op::view_4d(
        ctx, gdn, head_v, head_v, n_v, 1, static_cast<size_t>(head_v) * sizeof(float),
        static_cast<size_t>(head_v) * head_v * sizeof(float), state_bytes, scores_bytes,
        "gdn_state");
    Tensor state_cell = op::view_2d(ctx, ssm_state, ssm_state.ne(0), 1, ssm_state.nb(1), 0,
                                    "state_cell");
    writes->push_back(op::cpy(ctx, new_state, state_cell, "state_store"));

    if (spec != nullptr) {
        // 快照必须落在持久槽里：gdn 的输出在工作区，整图算完后会被后续层复用，
        // 而回退发生在图外，只能读图内已经搬走的那一份。
        const int64_t state_elems = static_cast<int64_t>(head_v) * head_v * n_v;
        Tensor& ssm_slots = spec_ssm_[static_cast<size_t>(il)];
        spec->ssm[static_cast<size_t>(il)].resize(static_cast<size_t>(snap_count));
        for (int64_t s = 0; s < snap_count; ++s) {
            Tensor src = op::view_1d(ctx, gdn, state_elems,
                                     scores_bytes + static_cast<size_t>(s) * state_bytes,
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

    // 输出门控：qwen4exp 用 sigmoid（qwen3.5 是 silu）。
    Tensor z3 = op::view_3d(ctx, z, head_v, n_v, T,
                            static_cast<size_t>(head_v) * sizeof(float), z.nb(1), 0, "z3");
    Tensor normed = op::mul(ctx, op::rms_norm(ctx, scores, cfg_.eps), layer.ssm_norm, "gdn_norm");
    Tensor gated = op::mul(ctx, normed, op::sigmoid(ctx, op::cont(ctx, z3, "z_cont"), "z_sigmoid"),
                           "gdn_gated");
    Tensor final2d = op::reshape_2d(ctx, gated, value_dim, T, "gdn_out");
    return op::matmul(ctx, layer.ssm_out, final2d, "delta_out");
}

Tensor Qwen4ExpModel::build_moe_ffn(Context& ctx, const Layer& layer, const Tensor& x, int T) {
    const int64_t n_embd = cfg_.n_embd;
    const int64_t n_expert = cfg_.n_expert;
    const int64_t n_used = cfg_.n_expert_used;

    Tensor logits = op::matmul(ctx, layer.ffn_gate_inp, x, "moe_logits");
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

    Tensor cur = op::reshape_3d(ctx, x, n_embd, 1, T, "moe_cur");
    Tensor up;
    Tensor gate;
    if (layer.ffn_gate_up_exps.valid()) {
        // 融合档：一次 mul_mat_id 出 [2*n_ff, k, T]，前段 gate、后段 up。
        Tensor gu = op::mul_mat_id(ctx, layer.ffn_gate_up_exps, cur, selected, "moe_gate_up");
        const int64_t n_ff = cfg_.n_ff_exp;
        gate = op::view_3d(ctx, gu, n_ff, n_used, T, gu.nb(1), gu.nb(2), 0, "moe_gate");
        up = op::view_3d(ctx, gu, n_ff, n_used, T, gu.nb(1), gu.nb(2),
                         sizeof(float) * static_cast<size_t>(n_ff), "moe_up");
    } else {
        up = op::mul_mat_id(ctx, layer.ffn_up_exps, cur, selected, "moe_up");
        gate = op::mul_mat_id(ctx, layer.ffn_gate_exps, cur, selected, "moe_gate");
    }
    cur = op::mul(ctx, op::silu(ctx, gate, "moe_silu"), up, "moe_act");
    Tensor experts = op::mul_mat_id(ctx, layer.ffn_down_exps, cur, selected, "moe_down");
    experts = op::mul(ctx, experts, weights, "moe_weighted");

    Tensor moe_out = op::view_2d(ctx, experts, n_embd, T, experts.nb(2), 0, "moe_exp0");
    for (int64_t i = 1; i < n_used; ++i) {
        Tensor part = op::view_2d(ctx, experts, n_embd, T, experts.nb(2),
                                  static_cast<size_t>(i) * experts.nb(1), "moe_exp");
        moe_out = op::add(ctx, moe_out, part, "moe_sum");
    }

    // 共享专家：dense FFN 输出再乘 sigmoid(x·gate_inp_shexp)。
    if (layer.ffn_up_shexp.valid()) {
        Tensor sh_gate = op::matmul(ctx, layer.ffn_gate_shexp, x, "shexp_gate");
        Tensor sh_up = op::matmul(ctx, layer.ffn_up_shexp, x, "shexp_up");
        Tensor sh_act = op::mul(ctx, op::silu(ctx, sh_gate, "shexp_silu"), sh_up, "shexp_act");
        Tensor sh = op::matmul(ctx, layer.ffn_down_shexp, sh_act, "shexp_down");
        Tensor sh_gate_inp = op::matmul(ctx, layer.ffn_gate_inp_shexp, x, "shexp_gate_inp");
        sh_gate_inp = op::sigmoid(ctx, sh_gate_inp, "shexp_gate_sigmoid");
        moe_out = op::add(ctx, moe_out, op::mul(ctx, sh, sh_gate_inp, "shexp_gated"), "moe_out");
    }
    return moe_out;
}

Tensor Qwen4ExpModel::build_ple_layer(Context& ctx, const Layer& layer, const Tensor& emb,
                                      const Tensor& res, int T, int il,
                                      std::vector<Tensor>* writes, int snapshots,
                                      SpecSnapshots* spec) {
    const int hc = cfg_.hc;
    const int n_embd = cfg_.n_embd;
    const int hc_dim = cfg_.n_embd_out();
    const int kern = cfg_.ple_conv_kernel;
    const int dil = cfg_.ple_ngram_size;
    const int hist = (kern - 1) * dil;

    Tensor key = op::matmul(ctx, layer.ple_key, emb, "ple_key");      // [hc_dim, T]
    Tensor value = op::matmul(ctx, layer.ple_value, emb, "ple_value");  // [n_embd, T]
    if (std::getenv("QWEN4_DUMP_PLE") != nullptr && ple_key_dump_.empty()) {
        ple_key_dump_.push_back(key);
        ple_value_dump_.push_back(value);
        writes->push_back(key);
        writes->push_back(value);
    }

    Tensor key3 = op::reshape_3d(ctx, key, n_embd, hc, T, "ple_key3");
    key3 = op::mul(ctx, op::rms_norm(ctx, key3, cfg_.eps),
                   op::reshape_3d(ctx, layer.ple_norm_key, n_embd, hc, 1, "ple_key_gamma"),
                   "ple_key_norm");
    Tensor query3 = op::mul(ctx, op::rms_norm(ctx, res, cfg_.eps),
                            op::reshape_3d(ctx, layer.ple_norm_query, n_embd, hc, 1,
                                           "ple_query_gamma"),
                            "ple_query_norm");

    // 逐流点积 → 带符号开方 → sigmoid：门控以 0.5 为中心，正相关时放大嵌入。
    Tensor s = op::sum_rows(ctx, op::mul(ctx, key3, query3, "ple_dot"), "ple_sum");
    s = op::scale(ctx, s, 1.0f / std::sqrt(static_cast<float>(n_embd)), "ple_scale");
    Tensor mag = op::sqrt(ctx, op::clamp(ctx, op::abs(ctx, s, "ple_abs"), 1e-6f,
                                         std::numeric_limits<float>::infinity(), "ple_clamp"),
                          "ple_mag");
    Tensor gate = op::sigmoid(ctx, op::mul(ctx, op::sgn(ctx, s, "ple_sgn"), mag, "ple_signed"),
                              "ple_gate");

    Tensor v3 = op::repeat_to(ctx, op::reshape_3d(ctx, value, n_embd, 1, T, "ple_value3"), n_embd,
                              hc, T, "ple_value_rep");
    Tensor gated = op::mul(ctx, v3, gate, "ple_gated");  // [n_embd, hc, T]

    Tensor normed = op::mul(ctx, op::rms_norm(ctx, gated, cfg_.eps),
                            op::reshape_3d(ctx, layer.ple_norm_conv, n_embd, hc, 1,
                                           "ple_conv_gamma"),
                            "ple_conv_norm");
    Tensor flat = op::reshape_2d(ctx, normed, hc_dim, T, "ple_flat");

    // 膨胀因果卷积：历史 (kern-1)*dilation 步 + 本批，逐抽头移位相乘再相加。
    Tensor& state = ple_conv_states_[static_cast<size_t>(il)];
    Tensor s2 = op::reshape_2d(ctx, state, hist, hc_dim, "ple_state2");
    Tensor ple_flat_t = op::transpose(ctx, flat, "ple_flat_t");
    Tensor padded = op::concat(ctx, s2, ple_flat_t, "ple_padded");
    Tensor state_new = op::view_2d(ctx, padded, hist, hc_dim, padded.nb(1),
                                   static_cast<size_t>(T) * sizeof(float), "ple_state_new");
    writes->push_back(op::cpy(ctx, state_new, s2, "ple_state_store"));

    if (spec != nullptr) {
        // 历史推进是就地的：把「已处理 j 个 token」的 hist 行放进持久候选槽。
        Tensor& slots = spec_ple_[static_cast<size_t>(il)];
        const int64_t slot_elems = static_cast<int64_t>(hist) * hc_dim;
        spec->ple[static_cast<size_t>(il)].resize(static_cast<size_t>(T) + 1);
        for (int j = 0; j <= T; ++j) {
            Tensor src = op::view_2d(ctx, padded, hist, hc_dim, padded.nb(1),
                                     static_cast<size_t>(j) * sizeof(float), "ple_snap");
            Tensor dst = op::view_1d(ctx, slots, slot_elems,
                                     static_cast<size_t>(j) * static_cast<size_t>(slot_elems) *
                                         sizeof(float),
                                     "ple_slot");
            writes->push_back(op::cpy(ctx, src, dst, "ple_snap_store"));
            spec->ple[static_cast<size_t>(il)][static_cast<size_t>(j)] = dst;
        }
    }

    Tensor conv_out;
    for (int k = 0; k < kern; ++k) {
        const int start = hist - (kern - 1 - k) * dil;
        Tensor shifted = op::view_2d(ctx, padded, T, hc_dim, padded.nb(1),
                                     static_cast<size_t>(start) * sizeof(float), "ple_tap");
        // 每个抽头一列权重 [1, hc_dim]：第 c 列就是通道 c 的该抽头系数。
        Tensor wk = op::view_2d(ctx, ple_conv1d_f32_, 1, hc_dim, ple_conv1d_f32_.nb(1),
                                static_cast<size_t>(k) * sizeof(float), "ple_tap_w");
        Tensor term = op::mul(ctx, shifted, wk, "ple_tap_mul");
        conv_out = conv_out.valid() ? op::add(ctx, conv_out, term, "ple_conv_sum") : term;
    }
    conv_out = op::silu(ctx, conv_out, "ple_conv_silu");
    conv_out = op::reshape_3d(ctx, op::cont(ctx, op::transpose(ctx, conv_out, "ple_conv_t"),
                                            "ple_conv_cont"),
                              n_embd, hc, T, "ple_conv3");

    if (ple_mode_ == 2) {
        return op::add(ctx, res, conv_out, "ple_add_conv_only");
    }
    if (ple_mode_ == 3) {
        return op::add(ctx, res, gated, "ple_add_gated_only");
    }
    return op::add(ctx, op::add(ctx, res, gated, "ple_add_gated"), conv_out, "ple_add_conv");
}

channel::Status Qwen4ExpModel::build_ple_embd(const int32_t* tokens, int T, int p0, float* out) {
    if ((ple_table_ == nullptr && ple_info_ == nullptr) || T <= 0 || out == nullptr) {
        return error(channel::StatusCode::Internal, "Engram 表未就绪");
    }
    const int n_gram = cfg_.ple_ngram_size;
    const int n_heads = cfg_.ple_n_heads;
    const int per_gram = cfg_.ple_heads_per_ngram;
    const int head_dim = cfg_.ple_head_dim;
    const int32_t eos = cfg_.ple_eos_token_id;
    if (p0 < 0 || p0 + T > static_cast<int>(ple_hist_.size())) {
        return error(channel::StatusCode::InvalidArgument, "Engram 历史越界");
    }
    for (int i = 0; i < T; ++i) {
        ple_hist_[static_cast<size_t>(p0 + i)] = tokens[i];
    }

    // 行号：mixed_n = t[0]*m[0] ^ ... ^ t[n-1]*m[n-1]，row = mixed % vocab[h] + offset[h]。
    // EOS（或缺失前驱）把窗口在它之前的位置全部截断，自身不截断自己的上下文。
    std::vector<int64_t> ctx_tok(static_cast<size_t>(n_gram), eos);
    std::vector<int64_t> rows(static_cast<size_t>(n_heads) * static_cast<size_t>(T), 0);
    for (int i = 0; i < T; ++i) {
        ctx_tok[0] = tokens[i];
        bool cut = false;
        for (int s = 1; s < n_gram; ++s) {
            const int at = p0 + i - s;
            const int32_t t = (cut || at < 0) ? -1 : ple_hist_[static_cast<size_t>(at)];
            cut = cut || t < 0 || t == eos;
            ctx_tok[static_cast<size_t>(s)] = cut ? eos : t;
        }
        for (int n = 2; n <= n_gram; ++n) {
            uint64_t mixed = static_cast<uint64_t>(ctx_tok[0]) * cfg_.ple_layer_multipliers[0];
            for (int j = 1; j < n; ++j) {
                mixed ^= static_cast<uint64_t>(ctx_tok[static_cast<size_t>(j)]) *
                         cfg_.ple_layer_multipliers[static_cast<size_t>(j)];
            }
            const int base = (n - 2) * per_gram;
            for (int g = 0; g < per_gram; ++g) {
                const int h = base + g;
                const int64_t row =
                    static_cast<int64_t>(mixed % cfg_.ple_head_vocab_sizes[static_cast<size_t>(h)]) +
                    cfg_.ple_head_offsets[static_cast<size_t>(h)];
                if (row < 0 || row >= ple_rows_) {
                    return error(channel::StatusCode::Internal,
                                 "Engram 行号越界: " + std::to_string(row));
                }
                // get_rows 让 head 维最慢：列 j = 批内第 i 个 token 的第 head 个头。
                rows[static_cast<size_t>(i) * static_cast<size_t>(n_heads) +
                     static_cast<size_t>(h)] = row;
            }
        }
    }

    // 与 llama.cpp 的 PLE 路径一致：先一次性预取本批全部随机行，再逐行反量化。
    // 合并同页范围后由操作系统并发读入，避免逐行同步等待 SSD。
    if (ple_table_ != nullptr && ple_info_ == nullptr) {
        const GgufFile::TensorInfo* info = gguf_->find_tensor("per_layer_token_embd.weight");
        if (info != nullptr) {
            gguf_->prefetch_tensor_rows(*info, rows.data(), rows.size(), ple_row_bytes_);
        }
    }

    // 按行反量化：表不常驻显存。有映射时直接取行指针；映射不可用时
    // 按行偏移读文件（每行只有几十字节，读进行缓冲后立即反量化）。
    for (size_t j = 0; j < rows.size(); ++j) {
        const uint8_t* src = nullptr;
        if (ple_table_ != nullptr) {
            src = ple_table_ + static_cast<size_t>(rows[j]) * ple_row_bytes_;
        } else {
            if (ple_row_buf_.size() < ple_row_bytes_) {
                ple_row_buf_.resize(ple_row_bytes_);
            }
            const size_t offset = static_cast<size_t>(rows[j]) * ple_row_bytes_;
            if (!gguf_->read_tensor_range(*ple_info_, offset, ple_row_bytes_, ple_row_buf_.data())) {
                return error(channel::StatusCode::Internal, "Engram 表的行读取失败");
            }
            src = ple_row_buf_.data();
        }
        if (!dequant_row(ple_row_type_, src, out + j * static_cast<size_t>(head_dim), head_dim)) {
            return error(channel::StatusCode::Internal, "Engram 表的行类型无法反量化");
        }
    }
    return channel::Status::success();
}

Tensor Qwen4ExpModel::build_forward(Context& ctx, const Tensor& tok, const Tensor& pos,
                                    const Tensor& mask, const Tensor& kv_idx, int T, int kv_total,
                                    int kv_len, int p0, const float* ple_embd, Tensor* ple_tensor,
                                    const std::vector<MediaRows>* media,
                                    std::vector<MediaUpload>* uploads,
                                    std::vector<Tensor>* writes, Tensor* h_nextn, int snapshots,
                                    SpecSnapshots* spec) {
    const int hc = cfg_.hc;
    const int n_embd = cfg_.n_embd;

    // QSA 的池布局只取决于 (p0, T)，每批算一次、各层共用同一组输入节点。
    const bool qsa_active = cfg_.indexer_kpool > 0 && !indexer_k_.empty();
    if (qsa_active) {
        build_qsa_batch(p0, T, &qsa_);
        create_qsa_tensors(ctx, T, kv_len, &qsa_);
    }

    Tensor embd = op::get_rows(ctx, token_embd_, tok, "embd");  // [n_embd, T]

    // 图文混合：图像嵌入整行替换对应位置的 token 嵌入（列 = prompt 内的下标）。
    if (media != nullptr) {
        for (const MediaRows& rows : *media) {
            if (rows.n <= 0 || rows.data == nullptr) {
                continue;
            }
            if (embd.type() != SN_TYPE_F32) {
                embd = op::cast(ctx, embd, DType::F32, "embd_f32");
            }
            Tensor src = ctx.create_2d(DType::F32, n_embd, rows.n, "media_embd");
            embd = op::set_2d(ctx, embd, src, embd.nb(1),
                              static_cast<size_t>(rows.offset) * embd.nb(1), "media_write");
            if (uploads != nullptr) {
                uploads->push_back({src, rows.data,
                                    sizeof(float) * static_cast<size_t>(n_embd) *
                                        static_cast<size_t>(rows.n)});
            }
        }
    }

    // Engram 嵌入：主机侧算好行号并反量化，这里只负责按列灌进工作区。
    Tensor ple;
    if (ple_embd != nullptr) {
        ple = ctx.create_2d(DType::F32, cfg_.n_embd, T, "ple_embd");
        if (ple_tensor != nullptr) {
            *ple_tensor = ple;
        }
    }

    // 宽残余流：hc 份相同副本 [n_embd, hc, T]。
    Tensor res = op::repeat_to(ctx, op::reshape_3d(ctx, embd, n_embd, 1, T, "embd3"), n_embd, hc,
                               T, "hc_init");

    for (int il = 0; il < cfg_.n_layers; ++il) {
        const Layer& layer = layers_[static_cast<size_t>(il)];
        if (dump_res_) {
            // 诊断：层输入 = hc 流均值，与参考实现的 layer_inp 对齐。
            Tensor g3 = op::reshape_3d(ctx, res, n_embd, hc, T, "dump_res3");
            Tensor m = op::view_2d(ctx, g3, n_embd, T, g3.nb(2), 0, "dump_res0");
            for (int c = 1; c < hc; ++c) {
                m = op::add(ctx, m, op::view_2d(ctx, g3, n_embd, T, g3.nb(2),
                                                static_cast<size_t>(c) * g3.nb(1), "dump_resc"),
                            "dump_ressum");
            }
            m = op::scale(ctx, m, 1.0f / static_cast<float>(hc), "dump_resmean");
            writes->push_back(m);
            res_dump_tensors_.push_back(m);
        }
        if (ple.valid() && cfg_.is_ple(il) && ple_mode_ != 0) {
            res = build_ple_layer(ctx, layer, ple, res, T, il, writes, snapshots, spec);
        }

        HcMix attn_mix = build_hc_mix(ctx, res, layer.hc_attn_gamma, layer.hc_attn_down,
                                      layer.hc_attn_down_inject, layer.hc_attn_up,
                                      layer.hc_attn_inject, T, il, "hc_attn");
        Tensor mixed = layer.recurrent
                           ? build_delta_layer(ctx, layer, attn_mix.cur, T, il, writes, snapshots,
                                               spec)
                           : build_attention_layer(ctx, layer, attn_mix.cur, pos, mask, kv_idx, T,
                                                   kv_total, kv_len, il,
                                                   cfg_.is_qsa(il) ? &qsa_ : nullptr, writes);
        res = build_hc_combine(ctx, res, mixed, attn_mix.inject, T, il, "hc_attn_post");

        HcMix ffn_mix = build_hc_mix(ctx, res, layer.hc_ffn_gamma, layer.hc_ffn_down,
                                     layer.hc_ffn_down_inject, layer.hc_ffn_up,
                                     layer.hc_ffn_inject, T, il, "hc_ffn");
        Tensor down = build_moe_ffn(ctx, layer, ffn_mix.cur, T);
        res = build_hc_combine(ctx, res, down, ffn_mix.inject, T, il, "hc_ffn_post");
    }

    // 主干交给 MTP 的「历史」是最终混合器之前的 hc 宽残余：MTP 在位置 p 上读的是
    // h_{p-1}，所以这一份必须按 token 对齐保留，而不是取混合后的 [n_embd, T]。
    Tensor flat_res = op::reshape_2d(ctx, res, cfg_.n_embd_out(), T, "h_nextn");
    if (h_nextn != nullptr) {
        *h_nextn = flat_res;
    }

    // 没有 output_norm：最后一个混合器就是输出归一化。
    HcMix head = build_hc_mix(ctx, res, hc_head_norm_, hc_head_down_, Tensor(), hc_head_up_,
                              Tensor(), T, -1, "hc_head");
    return head.cur;
}

Tensor Qwen4ExpModel::build_mtp_block(Context& ctx, const Tensor& h_prev, const Tensor& tok,
                                      const Tensor& pos, const Tensor& mask, const Tensor& kv_idx,
                                      int p0, int T, int kv_total, std::vector<Tensor>* writes,
                                      Tensor* h_out, bool want_logits) {
    const int n_embd = cfg_.n_embd;
    const int hc = cfg_.hc;
    const int il = cfg_.n_layers;  // MTP 层紧跟在主干层之后，就是 block_count-1。
    const Layer& layer = layers_[static_cast<size_t>(il)];

    // MTP 层的位置比主干晚一个 token，池布局与尾部 cell 都不同，自己一份批次。
    build_qsa_batch(p0, T, &qsa_mtp_);
    create_qsa_tensors(ctx, T, kv_total, &qsa_mtp_);

    // 每个流都取「归一化后的 token 嵌入」与「归一化后的历史」拼接，再投回 n_embd 宽。
    Tensor tok_embd = op::get_rows(ctx, token_embd_, tok, "mtp_embd");
    Tensor e_norm = op::mul(ctx, op::rms_norm(ctx, tok_embd, cfg_.eps), layer.nextn_enorm,
                            "mtp_e_norm");
    Tensor e3 = op::repeat_to(ctx, op::reshape_3d(ctx, e_norm, n_embd, 1, T, "mtp_e3"), n_embd, hc,
                              T, "mtp_e_rep");
    Tensor h3 = op::reshape_3d(ctx, h_prev, n_embd, hc, T, "mtp_h3");
    // hnorm 在 GGUF 里是 1-D [n_embd*hc]，语义上按 {n_embd, hc} 二维作用在每个流上。
    Tensor h_norm = op::mul(ctx, op::rms_norm(ctx, h3, cfg_.eps),
                            op::reshape_3d(ctx, layer.nextn_hnorm, n_embd, hc, 1, "mtp_hnorm3"),
                            "mtp_h_norm");
    Tensor cat = op::concat(ctx, e3, h_norm, "mtp_cat");  // [2*n_embd, hc, T]
    Tensor res = op::matmul(ctx, layer.nextn_eh_proj, cat, "mtp_eh");

    HcMix attn_mix = build_hc_mix(ctx, res, layer.hc_attn_gamma, layer.hc_attn_down,
                                  layer.hc_attn_down_inject, layer.hc_attn_up,
                                  layer.hc_attn_inject, T, il, "mtp_hc_attn");
    Tensor mixed = build_attention_layer(ctx, layer, attn_mix.cur, pos, mask, kv_idx, T, kv_total,
                                         kv_total, il, cfg_.is_qsa(il) ? &qsa_mtp_ : nullptr,
                                         writes);
    res = build_hc_combine(ctx, res, mixed, attn_mix.inject, T, il, "mtp_hc_attn_post");

    HcMix ffn_mix = build_hc_mix(ctx, res, layer.hc_ffn_gamma, layer.hc_ffn_down,
                                 layer.hc_ffn_down_inject, layer.hc_ffn_up, layer.hc_ffn_inject,
                                 T, il, "mtp_hc_ffn");
    Tensor down = build_moe_ffn(ctx, layer, ffn_mix.cur, T);
    res = build_hc_combine(ctx, res, down, ffn_mix.inject, T, il, "mtp_hc_ffn_post");

    if (h_out != nullptr) {
        *h_out = op::reshape_2d(ctx, res, cfg_.n_embd_out(), T, "mtp_h_out");
        // 视图本身不产生节点：把源张量登记为输出，视图随它一起算出来。
        if (writes != nullptr) {
            writes->push_back(res);
        }
    }
    if (!want_logits) {
        return Tensor();
    }
    // MTP 块用自己的 hc 头混合器做输出归一化，再复用主干的词表投影。
    HcMix head = build_hc_mix(ctx, res, layer.nextn_hc_head_norm, layer.nextn_hc_head_down,
                              Tensor(), layer.nextn_hc_head_up, Tensor(), T, -1, "mtp_head");
    Tensor last = op::view_2d(ctx, head.cur, n_embd, 1, head.cur.nb(1),
                              static_cast<size_t>(T - 1) * head.cur.nb(1), "mtp_last");
    Tensor logits = op::matmul(ctx, output_, last, "mtp_logits");
    if (writes != nullptr) {
        writes->push_back(logits);
    }
    return logits;
}

channel::Status Qwen4ExpModel::run(const std::vector<int32_t>& tokens, int p0, const int32_t* pos,
                                   bool want_logits, std::vector<float>* logits,
                                   const std::vector<MediaRows>* media,
                                   std::vector<MediaUpload>* uploads,
                                   std::vector<float>* hidden_out, std::vector<float>* all_logits,
                                   SpecSnapshots* spec, const float* mtp_prev_h) {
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
    if (want_logits && logits == nullptr) {
        return error(channel::StatusCode::InvalidArgument, "logits 输出为空");
    }
    const int kv_total = p0 + T;
    if (p0 < 0 || kv_total > cfg_.n_ctx) {
        return error(channel::StatusCode::InvalidArgument, "超出上下文长度");
    }
    // 图宽按 256 对齐到真实长度：未占用的 cell 由掩码屏蔽，同一区间内图属性不变。
    const int kv_len = std::min(cfg_.n_ctx, ((p0 + T + 255) / 256) * 256);

    // MTP：位置 p 的输入是 (h_{p-1}, token_p)。p0 == 0 时第一条没有前驱，整批左移一格。
    const bool with_mtp = cfg_.has_mtp && mtp_prev_h != nullptr;
    const bool mtp_skip = p0 == 0;
    const int mtp_t = with_mtp ? (mtp_skip ? T - 1 : T) : 0;
    const int n_ctx_layers = cfg_.n_layers + (mtp_t > 0 ? 1 : 0);

    const bool use_gpu = backend_name_ != "cpu";
    size_t work_bytes = 128ull << 20;
    work_bytes += static_cast<size_t>(kv_len) * static_cast<size_t>(T) * sizeof(sn_fp16_t);
    if (!use_gpu) {
        // 每层每 token：两次超连接混合（hc 宽）+ token mixer + MoE 专家。
        const int64_t hc_dim = cfg_.n_embd_out();
        const int64_t ffn_width = static_cast<int64_t>(cfg_.n_expert_used) * cfg_.n_ff_exp +
                                  cfg_.n_ff_shexp;
        const int64_t per_layer = 12 * hc_dim + 8 * cfg_.n_embd + 4 * conv_dim() +
                                  2 * ffn_width + 8 * cfg_.ssm_inner;
        work_bytes += static_cast<size_t>(std::max(T, mtp_t)) *
                      static_cast<size_t>(n_ctx_layers) * static_cast<size_t>(per_layer) *
                      sizeof(float);
        // 上面是逐层逐 token 的估算，拼接/混合器等零碎张量按同一量级的余量兜住。
        work_bytes += work_bytes * 3 / 5;
    }

    Context& ctx = work_context(work_bytes, use_gpu);
    Graph graph(ctx, kMaxGraphNodes);
    res_dump_tensors_.clear();
    dump_res_ = std::getenv("QWEN4_DUMP_RES") != nullptr;
    if (const char* ple_env = std::getenv("QWEN4_PLE")) {
        ple_mode_ = std::atoi(ple_env);
    }

    auto tok = ctx.create_1d(DType::I32, T, "tokens");
    auto pos_t = ctx.create_1d(DType::I32, T * 4, "pos");
    const bool need_dense_mask = dense_mask_required(mtp_t > 0);
    Tensor mask;
    std::vector<sn_fp16_t> mask_host;
    if (need_dense_mask) {
        mask = ctx.create_2d(DType::F16, kv_len, T, "mask");
        mask_host = MaskHost::causal(T, kv_len, p0);
    }
    auto kv_idx = ctx.create_1d(DType::I64, T, "kv_idx");

    std::vector<int32_t> pos_host(pos, pos + static_cast<size_t>(T) * 4);
    std::vector<int64_t> kv_idx_host(static_cast<size_t>(T));
    for (int i = 0; i < T; ++i) {
        kv_idx_host[static_cast<size_t>(i)] = p0 + i;
    }

    std::vector<Tensor> writes;
    writes.reserve(static_cast<size_t>(n_ctx_layers) * 8 + 24);

    // Engram：主机侧算行号并反量化（表只在 SSD 上按行取，不进显存）。
    const float* ple_data = nullptr;
    if (cfg_.ple_n_heads > 0) {
        const size_t need = static_cast<size_t>(cfg_.n_embd) * static_cast<size_t>(T);
        if (ple_embd_host_.size() < need) {
            ple_embd_host_.resize(need);
        }
        const channel::Status pst = build_ple_embd(tokens.data(), T, p0, ple_embd_host_.data());
        if (!pst.ok()) {
            return pst;
        }
        ple_data = ple_embd_host_.data();
    }

    Tensor ple_tensor;
    Tensor h_flat;
    Tensor final =
        build_forward(ctx, tok, pos_t, mask, kv_idx, T, kv_len, kv_len, p0, ple_data, &ple_tensor,
                      media, uploads, &writes, with_mtp ? &h_flat : nullptr,
                      spec != nullptr ? T : 1, spec);

    // 残余要下载给草稿器：视图张量在 GPU 后端上的取址语义与主机侧不一致，
    // 先在图里整块搬进一张真正分配了缓冲的 2D 张量，再按连续内存下载。
    Tensor h_out_buf;
    if (hidden_out != nullptr && h_flat.valid()) {
        h_out_buf = ctx.create_2d(DType::F32, cfg_.n_embd_out(), T, "h_out_buf");
        writes.push_back(op::cpy(ctx, h_flat, h_out_buf, "h_out_store"));
        hidden_out->resize(static_cast<size_t>(cfg_.n_embd_out()) * static_cast<size_t>(T));
    }

    // MTP 层：主干同一张图里再挂一层，把「草稿器」的 KV 顺手补齐。
    Tensor mtp_tok;
    Tensor mtp_pos;
    Tensor mtp_kv;
    Tensor mtp_mask;
    Tensor mtp_prev;
    if (mtp_t > 0) {
        const size_t shift = mtp_skip ? 1 : 0;
        mtp_tok = ctx.create_1d(DType::I32, mtp_t, "mtp_tokens");
        mtp_pos = ctx.create_1d(DType::I32, mtp_t * 4, "mtp_pos");
        mtp_kv = ctx.create_1d(DType::I64, mtp_t, "mtp_kv");
        if (mask.valid()) {
            mtp_mask = op::view_2d(ctx, mask, kv_len, mtp_t, mask.nb(1),
                                   shift * static_cast<size_t>(kv_len) * sizeof(sn_fp16_t),
                                   "mtp_mask");
        }
        Tensor h_in;
        if (mtp_skip) {
            h_in = op::view_2d(ctx, h_flat, cfg_.n_embd_out(), mtp_t, h_flat.nb(1), h_flat.nb(1),
                               "mtp_h_in");
        } else {
            // 上一批最后一行的残余直接作为「前驱」：建成 [n_embd_out, 1] 的算子输入，
            // 而不是先建一维再 view，否则只有视图引用它的张量拿不到调度器缓冲。
            // 标成图输入后调度器会把它放在主机侧再拷进计算后端，跨分片也成立。
            mtp_prev = ctx.create_2d(DType::F32, cfg_.n_embd_out(), 1, "mtp_prev");
            sn_set_input(mtp_prev.raw());
            if (T == 1) {
                // 只有历史、没有本批行：MTP 只需要看 (h_{p0-1}, token_{p0}) 这一条。
                h_in = mtp_prev;
            } else {
                Tensor rows = op::view_2d(ctx, h_flat, cfg_.n_embd_out(), T - 1, h_flat.nb(1), 0,
                                          "mtp_rows");
                h_in = op::concat_tokens(ctx, mtp_prev, rows, "mtp_h_in");
            }
        }
        build_mtp_block(ctx, h_in, mtp_tok, mtp_pos, mtp_mask, mtp_kv,
                        p0 + static_cast<int>(shift), mtp_t, kv_len, &writes, nullptr, false);
    }

    // QSA 的主机侧输入（池布局、可见性、尾部 cell、逐头权重）在建图后灌入。
    auto fill_qsa = [&](QsaBatch& b) {
        if (!b.t_new_cells.valid()) {
            return;
        }
        auto put = [&](const Tensor& t, const void* src, size_t bytes) {
            if (!t.valid() || src == nullptr || bytes == 0) {
                return;
            }
            // 未被任何算子引用的输入不会被调度器分配缓冲（例如空批的池掩码），跳过。
            if (use_gpu && !t.raw()->buffer) {
                return;
            }
            if (use_gpu) {
                t.upload(src, 0, bytes);
            } else {
                std::memcpy(t.data(), src, bytes);
            }
        };
        put(b.t_new_cells, b.new_cells.data(), b.new_cells.size() * sizeof(int32_t));
        put(b.t_new_rep, b.new_rep.data(), b.new_rep.size() * sizeof(int64_t));
        put(b.t_new_pos, b.new_pos.data(), b.new_pos.size() * sizeof(int32_t));
        put(b.t_pool_mask, b.pool_mask.data(), b.pool_mask.size() * sizeof(sn_fp16_t));
        put(b.t_pool_idxs, b.pool_idxs.data(), b.pool_idxs.size() * sizeof(int32_t));
        put(b.t_tail, b.tail_idxs.data(), b.tail_idxs.size() * sizeof(int32_t));
        put(b.t_weights, b.weights.data(), b.weights.size() * sizeof(float));
        // 掩码基底全 0：被选中的 cell 保留 0，其余由 top_k_mask 置 -inf。
        const size_t n_base = static_cast<size_t>(b.t_mask_base.elements());
        if (n_base > qsa_mask_zeros_.size()) {
            qsa_mask_zeros_.resize(n_base, sn_fp32_to_fp16(0.0f));
        }
        put(b.t_mask_base, qsa_mask_zeros_.data(), n_base * sizeof(sn_fp16_t));
    };

    Tensor result;
    Tensor all_proj;
    size_t result_bytes = 0;
    size_t all_bytes = 0;
    if (all_logits != nullptr) {
        all_proj = op::matmul(ctx, output_, final, "all_logits");
        writes.push_back(all_proj);
        all_bytes = sizeof(float) * static_cast<size_t>(cfg_.n_vocab) * static_cast<size_t>(T);
        all_logits->resize(static_cast<size_t>(cfg_.n_vocab) * static_cast<size_t>(T));
    } else if (want_logits) {
        Tensor last = op::view_2d(ctx, final, cfg_.n_embd, 1, final.nb(1),
                                  static_cast<size_t>(T - 1) * final.nb(1), "last");
        result = op::matmul(ctx, output_, last, "logits");
        writes.push_back(result);
        logits->resize(static_cast<size_t>(cfg_.n_vocab));
        result_bytes = sizeof(float) * static_cast<size_t>(cfg_.n_vocab);
    }
    if (hidden_out != nullptr) {
        hidden_out->resize(static_cast<size_t>(cfg_.n_embd_out()) * static_cast<size_t>(T));
    }

    if (!use_gpu) {
        std::memcpy(tok.data(), tokens.data(), sizeof(int32_t) * static_cast<size_t>(T));
        std::memcpy(pos_t.data(), pos_host.data(), sizeof(int32_t) * pos_host.size());
        if (mask.valid()) {
            std::memcpy(mask.data(), mask_host.data(), sizeof(sn_fp16_t) * mask_host.size());
        }
        std::memcpy(kv_idx.data(), kv_idx_host.data(), sizeof(int64_t) * kv_idx_host.size());
        if (ple_tensor.valid()) {
            std::memcpy(ple_tensor.data(), ple_data,
                        sizeof(float) * static_cast<size_t>(cfg_.n_embd) * static_cast<size_t>(T));
        }
        if (mtp_t > 0) {
            const size_t shift = mtp_skip ? 1 : 0;
            std::vector<int32_t> mpos(static_cast<size_t>(mtp_t) * 4, 0);
            for (int c = 0; c < 3; ++c) {
                for (int t = 0; t < mtp_t; ++t) {
                    mpos[static_cast<size_t>(c) * static_cast<size_t>(mtp_t) +
                         static_cast<size_t>(t)] =
                        pos_host[static_cast<size_t>(c) * static_cast<size_t>(T) + shift +
                                 static_cast<size_t>(t)];
                }
            }
            std::vector<int64_t> mkv(static_cast<size_t>(mtp_t));
            for (int t = 0; t < mtp_t; ++t) {
                mkv[static_cast<size_t>(t)] = p0 + static_cast<int64_t>(shift) + t;
            }
            std::memcpy(mtp_tok.data(), tokens.data() + shift, sizeof(int32_t) * static_cast<size_t>(mtp_t));
            std::memcpy(mtp_pos.data(), mpos.data(), sizeof(int32_t) * mpos.size());
            std::memcpy(mtp_kv.data(), mkv.data(), sizeof(int64_t) * mkv.size());
            if (mtp_prev.valid()) {
                std::memcpy(mtp_prev.data(), mtp_prev_h,
                            sizeof(float) * static_cast<size_t>(cfg_.n_embd_out()));
            }
        }
        fill_qsa(qsa_);
        if (mtp_t > 0) {
            fill_qsa(qsa_mtp_);
        }
        if (uploads != nullptr) {
            for (const MediaUpload& item : *uploads) {
                std::memcpy(item.tensor.data(), item.data, item.bytes);
            }
        }
        if (!graph.compute(writes, threads_)) {
            return error(channel::StatusCode::Backend, "前向计算失败");
        }
        if (result.valid()) {
            std::memcpy(logits->data(), result.data(), result_bytes);
        }
        if (all_proj.valid()) {
            std::memcpy(all_logits->data(), all_proj.data(), all_bytes);
        }
        if (dump_res_ && !res_dump_tensors_.empty()) {
            const char* path = std::getenv("QWEN4_DUMP_RES");
            FILE* f = std::fopen(path, "wb");
            if (f != nullptr) {
                const int32_t hdr[2] = {static_cast<int32_t>(res_dump_tensors_.size()), T};
                std::fwrite(hdr, sizeof(int32_t), 2, f);
                std::vector<float> buf;
                for (const Tensor& t : res_dump_tensors_) {
                    const size_t n = static_cast<size_t>(cfg_.n_embd) * static_cast<size_t>(T);
                    buf.resize(n);
                    std::memcpy(buf.data(), t.data(), n * sizeof(float));
                    std::fwrite(buf.data(), sizeof(float), n, f);
                }
                std::fclose(f);
            }
            res_dump_tensors_.clear();
        }
        if (!ple_key_dump_.empty()) {
            const char* dir = std::getenv("QWEN4_DUMP_PLE");
            const Tensor& kt = ple_key_dump_[0];
            const Tensor& vt = ple_value_dump_[0];
            const size_t nk = static_cast<size_t>(cfg_.n_embd_out()) * static_cast<size_t>(T);
            const size_t nv = static_cast<size_t>(cfg_.n_embd) * static_cast<size_t>(T);
            std::string kp = std::string(dir) + "\\key.bin";
            std::string vp = std::string(dir) + "\\value.bin";
            std::string ep = std::string(dir) + "\\emb.bin";
            if (FILE* f = std::fopen(kp.c_str(), "wb")) {
                std::fwrite(kt.data(), sizeof(float), nk, f);
                std::fclose(f);
            }
            if (FILE* f = std::fopen(vp.c_str(), "wb")) {
                std::fwrite(vt.data(), sizeof(float), nv, f);
                std::fclose(f);
            }
            if (FILE* f = std::fopen(ep.c_str(), "wb")) {
                std::fwrite(ple_data, sizeof(float),
                            static_cast<size_t>(cfg_.n_embd) * static_cast<size_t>(T), f);
                std::fclose(f);
            }
            ple_key_dump_.clear();
            ple_value_dump_.clear();
        }
        if (!sel_dump_.empty()) {            const Tensor& s = sel_dump_[0];
            const int64_t n_kv_d = s.ne(0);
            const int64_t n_t_d = s.ne(1);
            const auto* m = static_cast<const sn_fp16_t*>(s.data());
            std::fprintf(stderr, "[sel] p0=%d T=%d kv_len=%lld\n", p0, T,
                         static_cast<long long>(n_kv_d));
            for (int64_t t = 0; t < n_t_d; ++t) {
                std::string line;
                int64_t kept = 0;
                for (int64_t c = 0; c < std::min<int64_t>(n_kv_d, p0 + T); ++c) {
                    const float v = sn_fp16_to_fp32(m[t * n_kv_d + c]);
                    const bool on = v > -1e30f;
                    kept += on ? 1 : 0;
                    line.push_back(on ? '1' : '.');
                }
                std::fprintf(stderr, "[sel] t=%lld kept=%lld %s\n", static_cast<long long>(t),
                             static_cast<long long>(kept), line.c_str());
            }
            sel_dump_.clear();
        }
        if (hidden_out != nullptr && h_flat.valid()) {
            std::memcpy(hidden_out->data(), h_flat.data(), sizeof(float) * hidden_out->size());
        }        return channel::Status::success();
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
    // 只上传进到前向图里的输入：没被任何算子引用的（例如全 QSA 时的稠密掩码）
    // 不会被调度器分配缓冲，跳过即可。
    auto upload = [&](const char* tag, Tensor& t, const void* host, size_t bytes) {
        if (t.raw()->buffer) {
            t.upload(host, 0, bytes);
        } else if (t.data() != nullptr) {
            // 标成图输入的张量由调度器分配在主机侧，直接写内存，计算前再由它拷到后端。
            std::memcpy(t.data(), host, bytes);
        }
    };
    upload("tok", tok, tokens.data(), sizeof(int32_t) * static_cast<size_t>(T));
    upload("pos", pos_t, pos_host.data(), sizeof(int32_t) * pos_host.size());
    if (mask.valid()) {
        upload("mask", mask, mask_host.data(), sizeof(sn_fp16_t) * mask_host.size());
    }
    upload("kv_idx", kv_idx, kv_idx_host.data(), sizeof(int64_t) * kv_idx_host.size());
    if (ple_tensor.valid()) {
        upload("ple", ple_tensor, ple_data,
               sizeof(float) * static_cast<size_t>(cfg_.n_embd) * static_cast<size_t>(T));
    }
    if (uploads != nullptr) {
        for (const MediaUpload& item : *uploads) {
            if (!item.tensor.raw()->buffer) {
                continue;
            }
            item.tensor.upload(item.data, 0, item.bytes);
        }
    }
    if (mtp_t > 0) {
        const size_t shift = mtp_skip ? 1 : 0;
        std::vector<int32_t> mpos(static_cast<size_t>(mtp_t) * 4, 0);
        for (int c = 0; c < 3; ++c) {
            for (int t = 0; t < mtp_t; ++t) {
                mpos[static_cast<size_t>(c) * static_cast<size_t>(mtp_t) +
                     static_cast<size_t>(t)] =
                    pos_host[static_cast<size_t>(c) * static_cast<size_t>(T) + shift +
                             static_cast<size_t>(t)];
            }
        }
        std::vector<int64_t> mkv(static_cast<size_t>(mtp_t));
        for (int t = 0; t < mtp_t; ++t) {
            mkv[static_cast<size_t>(t)] = p0 + static_cast<int64_t>(shift) + t;
        }
        upload("mtp_tok", mtp_tok, tokens.data() + shift,
               sizeof(int32_t) * static_cast<size_t>(mtp_t));
        upload("mtp_pos", mtp_pos, mpos.data(), sizeof(int32_t) * mpos.size());
        upload("mtp_kv", mtp_kv, mkv.data(), sizeof(int64_t) * mkv.size());
        if (mtp_prev.valid()) {
            upload("mtp_prev", mtp_prev, mtp_prev_h,
                   sizeof(float) * static_cast<size_t>(cfg_.n_embd_out()));
        }
    }
    fill_qsa(qsa_);
    if (mtp_t > 0) {
        fill_qsa(qsa_mtp_);
    }
    if (!sched_->compute(graph.raw())) {
        return error(channel::StatusCode::Backend, "前向计算失败");
    }
    // 没被任何算子引用的输出（例如全 QSA 时用不到的稠密结果）调度器不会分配，跳过下载。
    // 视图张量自身没有 data，但 view_src 里有缓冲，仍可下载。
    auto download = [](const Tensor& t, void* dst, size_t bytes) {
        if (!t.valid() || dst == nullptr || bytes == 0) {
            return;
        }
        const sn_tensor* raw = t.raw();
        if (raw->buffer == nullptr && t.data() == nullptr) {
            return;
        }
        t.download(dst, 0, bytes);
    };
    if (result.valid() && logits != nullptr) {
        download(result, logits->data(), result_bytes);
    }
    if (all_proj.valid() && all_logits != nullptr) {
        download(all_proj, all_logits->data(), all_bytes);
    }
    if (hidden_out != nullptr && h_out_buf.valid()) {
        download(h_out_buf, hidden_out->data(), sizeof(float) * hidden_out->size());
    }
    return channel::Status::success();
}

channel::Status Qwen4ExpModel::mtp_forward(const std::vector<float>& h_last, int32_t token,
                                           int pos, std::vector<float>* logits,
                                           std::vector<float>* hidden_out) {
    if (!weights_ || !state_ctx_ || !cfg_.has_mtp) {
        return error(channel::StatusCode::NotLoaded, "模型未加载或不带 MTP 块");
    }
    if (static_cast<int>(h_last.size()) != cfg_.n_embd_out()) {
        return error(channel::StatusCode::InvalidArgument, "MTP 历史维度不匹配");
    }
    if (pos <= 0 || pos >= cfg_.n_ctx) {
        return error(channel::StatusCode::InvalidArgument, "MTP 位置越界");
    }
    const bool use_gpu = backend_name_ != "cpu";
    size_t work_bytes = 128ull << 20;
    if (!use_gpu) {
        work_bytes += static_cast<size_t>(cfg_.n_embd_out()) * 64 * sizeof(float);
        work_bytes += work_bytes / 2;
    }
    if (!mtp_work_ || mtp_work_->size() < work_bytes) {
        mtp_work_ = std::make_unique<Context>(work_bytes, use_gpu);
    } else {
        mtp_work_->reset();
    }
    Context& ctx = *mtp_work_;
    Graph graph(ctx, kMaxGraphNodes);

    auto tok = ctx.create_1d(DType::I32, 1, "mtp_tokens");
    auto pos_t = ctx.create_1d(DType::I32, 4, "mtp_pos");
    Tensor mask;
    std::vector<sn_fp16_t> mask_host;
    if (dense_mask_required(true)) {
        mask = ctx.create_2d(DType::F16, cfg_.n_ctx, 1, "mtp_mask");
        mask_host = MaskHost::causal(1, cfg_.n_ctx, pos);
    }
    auto kv_idx = ctx.create_1d(DType::I64, 1, "mtp_kv");
    auto h_prev = ctx.create_2d(DType::F32, cfg_.n_embd_out(), 1, "mtp_prev");
    sn_set_input(h_prev.raw());

    std::vector<Tensor> writes;
    writes.reserve(64);
    Tensor h_out;
    Tensor mtp_logits =
        build_mtp_block(ctx, h_prev, tok, pos_t, mask, kv_idx, pos, 1, cfg_.n_ctx, &writes, &h_out,
                        logits != nullptr);

    const int32_t pos_host[4] = {pos, pos, pos, 0};
    const int64_t kv_host = pos;

    if (!use_gpu) {
        std::memcpy(tok.data(), &token, sizeof(int32_t));
        std::memcpy(pos_t.data(), pos_host, sizeof(pos_host));
        if (mask.valid()) {
            std::memcpy(mask.data(), mask_host.data(), sizeof(sn_fp16_t) * mask_host.size());
        }
        std::memcpy(kv_idx.data(), &kv_host, sizeof(int64_t));
        std::memcpy(h_prev.data(), h_last.data(), sizeof(float) * h_last.size());
        auto fill_qsa = [&]() {
            QsaBatch& b = qsa_mtp_;
            auto put = [&](const Tensor& t, const void* src, size_t bytes) {
                if (!t.valid() || src == nullptr || bytes == 0) {
                    return;
                }
                std::memcpy(t.data(), src, bytes);
            };
            put(b.t_new_cells, b.new_cells.data(), b.new_cells.size() * sizeof(int32_t));
            put(b.t_new_rep, b.new_rep.data(), b.new_rep.size() * sizeof(int64_t));
            put(b.t_new_pos, b.new_pos.data(), b.new_pos.size() * sizeof(int32_t));
            put(b.t_pool_mask, b.pool_mask.data(), b.pool_mask.size() * sizeof(sn_fp16_t));
            put(b.t_pool_idxs, b.pool_idxs.data(), b.pool_idxs.size() * sizeof(int32_t));
            put(b.t_tail, b.tail_idxs.data(), b.tail_idxs.size() * sizeof(int32_t));
            put(b.t_weights, b.weights.data(), b.weights.size() * sizeof(float));
            const size_t n_base = static_cast<size_t>(b.t_mask_base.elements());
            if (n_base > qsa_mask_zeros_.size()) {
                qsa_mask_zeros_.resize(n_base, sn_fp32_to_fp16(0.0f));
            }
            put(b.t_mask_base, qsa_mask_zeros_.data(), n_base * sizeof(sn_fp16_t));
        };
        fill_qsa();
        if (!graph.compute(writes, threads_)) {
            return error(channel::StatusCode::Backend, "MTP 前向计算失败");
        }
        if (mtp_logits.valid() && logits != nullptr) {
            logits->resize(static_cast<size_t>(cfg_.n_vocab));
            std::memcpy(logits->data(), mtp_logits.data(), sizeof(float) * static_cast<size_t>(cfg_.n_vocab));
        }
        if (hidden_out != nullptr && h_out.valid()) {
            hidden_out->resize(static_cast<size_t>(cfg_.n_embd_out()));
            std::memcpy(hidden_out->data(), h_out.data(), sizeof(float) * hidden_out->size());
        }
        return channel::Status::success();
    }

    if (!sched_reserved_) {
        return error(channel::StatusCode::Backend, "CUDA 计算缓冲未预留");
    }
    if (!graph.build(writes)) {
        return error(channel::StatusCode::Backend, "MTP 图构建失败");
    }
    sched_->reset();
    if (!sched_->alloc(graph.raw())) {
        return error(channel::StatusCode::Backend, "MTP 图分配失败");
    }
    auto up = [](Tensor& t, const void* host, size_t bytes) {
        if (!t.valid() || host == nullptr || bytes == 0) {
            return;
        }
        if (t.raw()->buffer) {
            t.upload(host, 0, bytes);
        } else if (t.data() != nullptr) {
            std::memcpy(t.data(), host, bytes);
        }
    };
    up(tok, &token, sizeof(int32_t));
    up(pos_t, pos_host, sizeof(pos_host));
    if (mask.valid()) {
        up(mask, mask_host.data(), sizeof(sn_fp16_t) * mask_host.size());
    }
    up(kv_idx, &kv_host, sizeof(int64_t));
    up(h_prev, h_last.data(), sizeof(float) * h_last.size());
    auto fill_qsa = [&]() {
        QsaBatch& b = qsa_mtp_;
        auto put = [&](const Tensor& t, const void* src, size_t bytes) {
            if (!t.valid() || !t.raw()->buffer || src == nullptr || bytes == 0) {
                return;
            }
            t.upload(src, 0, bytes);
        };
        put(b.t_new_cells, b.new_cells.data(), b.new_cells.size() * sizeof(int32_t));
        put(b.t_new_rep, b.new_rep.data(), b.new_rep.size() * sizeof(int64_t));
        put(b.t_new_pos, b.new_pos.data(), b.new_pos.size() * sizeof(int32_t));
        put(b.t_pool_mask, b.pool_mask.data(), b.pool_mask.size() * sizeof(sn_fp16_t));
        put(b.t_pool_idxs, b.pool_idxs.data(), b.pool_idxs.size() * sizeof(int32_t));
        put(b.t_tail, b.tail_idxs.data(), b.tail_idxs.size() * sizeof(int32_t));
        put(b.t_weights, b.weights.data(), b.weights.size() * sizeof(float));
        const size_t n_base = static_cast<size_t>(b.t_mask_base.elements());
        if (n_base > qsa_mask_zeros_.size()) {
            qsa_mask_zeros_.resize(n_base, sn_fp32_to_fp16(0.0f));
        }
        put(b.t_mask_base, qsa_mask_zeros_.data(), n_base * sizeof(sn_fp16_t));
    };
    fill_qsa();
    if (!sched_->compute(graph.raw())) {
        return error(channel::StatusCode::Backend, "MTP 前向计算失败");
    }
    // 未被算子引用的输出拿不到调度缓冲，跳过下载。
    if (mtp_logits.valid() && logits != nullptr &&
        (mtp_logits.raw()->buffer != nullptr || mtp_logits.data() != nullptr)) {
        logits->resize(static_cast<size_t>(cfg_.n_vocab));
        mtp_logits.download(logits->data(), 0, sizeof(float) * static_cast<size_t>(cfg_.n_vocab));
    }
    if (hidden_out != nullptr && h_out.valid() &&
        (h_out.raw()->buffer != nullptr || h_out.data() != nullptr)) {
        hidden_out->resize(static_cast<size_t>(cfg_.n_embd_out()));
        h_out.download(hidden_out->data(), 0, sizeof(float) * hidden_out->size());
    }
    return channel::Status::success();
}

void Qwen4ExpModel::commit_spec_state(const SpecSnapshots& spec, int T, int keep) {
    if (keep <= 0 || keep >= T) {
        return;  // 全部拒绝：状态没动；全部接受：就地状态已经是最终状态
    }
    const int rollback = T - keep;
    Context& ctx = work_context(32ull << 20, backend_name_ != "cpu");
    Graph graph(ctx, 256);
    std::vector<Tensor> writes;
    for (int il = 0; il < cfg_.n_layer_all; ++il) {
        const size_t li = static_cast<size_t>(il);
        const auto& ssm = spec.ssm[li];
        if (rollback < static_cast<int>(ssm.size()) && ssm_states_[li].valid()) {
            writes.push_back(op::cpy(ctx, ssm[static_cast<size_t>(rollback)], ssm_states_[li],
                                     "spec_ssm_commit"));
        }
        const auto& conv = spec.conv[li];
        if (keep < static_cast<int>(conv.size()) && conv_states_[li].valid()) {
            writes.push_back(op::cpy(ctx, conv[static_cast<size_t>(keep)], conv_states_[li],
                                     "spec_conv_commit"));
        }
        const auto& ple = spec.ple[li];
        if (keep < static_cast<int>(ple.size()) && ple_conv_states_[li].valid()) {
            writes.push_back(op::cpy(ctx, ple[static_cast<size_t>(keep)], ple_conv_states_[li],
                                     "spec_ple_commit"));
        }
    }
    if (writes.empty()) {
        return;
    }
    if (backend_name_ == "cpu") {
        graph.compute(writes, threads_);
        return;
    }
    if (!graph.build(writes)) {
        return;
    }
    sched_->reset();
    if (sched_->alloc(graph.raw())) {
        sched_->compute(graph.raw());
    }
}

void Qwen4ExpModel::reset_recurrent_state() {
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
    for (int i = 0; i < cfg_.n_layer_all; ++i) {
        zero_tensor(conv_states_[static_cast<size_t>(i)]);
        zero_tensor(ssm_states_[static_cast<size_t>(i)]);
        zero_tensor(ple_conv_states_[static_cast<size_t>(i)]);
        zero_tensor(indexer_k_[static_cast<size_t>(i)]);
        zero_tensor(pool_table_[static_cast<size_t>(i)]);
    }
    std::fill(ple_hist_.begin(), ple_hist_.end(), -1);
}

namespace {
constexpr uint32_t kStateMagic = 0x34503451u;  // "Q4P4"
constexpr uint32_t kStateVersion = 1;
}  // namespace

channel::Status Qwen4ExpModel::capture_state(std::vector<uint8_t>* out, int used,
                                             const std::vector<float>& logits,
                                             const std::vector<float>* hidden) {
    if (out == nullptr || !state_ctx_ || layers_.empty()) {
        return error(channel::StatusCode::NotLoaded, "状态未就绪");
    }
    if (used < 0 || used > cfg_.n_ctx) {
        return error(channel::StatusCode::InvalidArgument, "状态位置越界");
    }
    const std::vector<std::pair<Tensor*, size_t>> parts = state_parts(used);
    size_t body = static_cast<size_t>(used) * sizeof(int32_t);
    for (const auto& part : parts) {
        body += part.second;
    }
    // 长上下文整份状态搬运会拖住整轮回复：超过上限就不留检查点，退回逐轮重算。
    constexpr size_t kMaxCaptureBytes = 512ull << 20;
    if (body > kMaxCaptureBytes) {
        return error(channel::StatusCode::Internal, "状态快照超过上限");
    }

    const size_t head = 4 * sizeof(uint32_t) + sizeof(uint64_t) * 2 +
                        logits.size() * sizeof(float) +
                        (hidden != nullptr ? hidden->size() : 0) * sizeof(float);
    out->assign(head + body, 0);
    uint8_t* p = out->data();
    auto put = [&p](const void* src, size_t n) {
        if (n > 0) {
            std::memcpy(p, src, n);
            p += n;
        }
    };
    const uint64_t n_tokens = static_cast<uint64_t>(used);
    const uint64_t n_logits = static_cast<uint64_t>(logits.size());
    const uint64_t n_hidden = static_cast<uint64_t>(hidden != nullptr ? hidden->size() : 0);
    put(&kStateMagic, sizeof(kStateMagic));
    put(&kStateVersion, sizeof(kStateVersion));
    put(&n_tokens, sizeof(n_tokens));
    put(&n_logits, sizeof(n_logits));
    put(logits.data(), logits.size() * sizeof(float));
    put(&n_hidden, sizeof(n_hidden));
    if (hidden != nullptr) {
        put(hidden->data(), hidden->size() * sizeof(float));
    }
    const bool cpu = backend_name_ == "cpu";
    for (const auto& part : parts) {
        const size_t bytes = part.second;
        if (bytes == 0) {
            continue;
        }
        if (cpu) {
            std::memcpy(p, part.first->data(), bytes);
        } else {
            part.first->download(p, 0, bytes);
        }
        p += bytes;
    }
    if (used > 0) {
        put(ple_hist_.data(), static_cast<size_t>(used) * sizeof(int32_t));
    }
    return channel::Status::success();
}

std::vector<std::pair<Tensor*, size_t>> Qwen4ExpModel::state_parts(int used) {
    // 逐位置对齐的缓存只取前 used 个位置；卷积/循环/PLE/池表是整块定长状态。
    std::vector<std::pair<Tensor*, size_t>> parts;
    parts.reserve(static_cast<size_t>(cfg_.n_layer_all) * 6);
    for (int i = 0; i < cfg_.n_layer_all; ++i) {
        const size_t li = static_cast<size_t>(i);
        Tensor* streaming[3] = {&k_caches_[li], &v_caches_[li], &indexer_k_[li]};
        for (Tensor* t : streaming) {
            if (!t->valid()) {
                continue;
            }
            const int dims = t->n_dims();
            const size_t per = dims > 0 ? t->nb(dims - 1) : 0;
            const size_t bytes = kv_used_bytes(per, t->bytes(), used);
            if (bytes > 0) {
                parts.emplace_back(t, bytes);
            }
        }
        Tensor* whole[3] = {&conv_states_[li], &ssm_states_[li], &ple_conv_states_[li]};
        for (Tensor* t : whole) {
            if (t->valid() && t->bytes() > 0) {
                parts.emplace_back(t, t->bytes());
            }
        }
        if (pool_table_[li].valid() && pool_table_[li].bytes() > 0) {
            parts.emplace_back(&pool_table_[li], pool_table_[li].bytes());
        }
    }
    return parts;
}

channel::Status Qwen4ExpModel::restore_state(const std::vector<uint8_t>& state, int used,
                                             std::vector<float>* logits,
                                             std::vector<float>* hidden) {
    if (!state_ctx_ || layers_.empty()) {
        return error(channel::StatusCode::NotLoaded, "状态未就绪");
    }
    if (used < 0 || used > cfg_.n_ctx) {
        return error(channel::StatusCode::InvalidArgument, "状态位置越界");
    }
    const size_t base = 4 * sizeof(uint32_t) + sizeof(uint64_t) * 2;
    if (state.size() < base) {
        return error(channel::StatusCode::Internal, "状态快照过短");
    }
    size_t pos = 0;
    auto take = [&](void* dst, size_t n) {
        if (n > state.size() - pos) {
            return false;
        }
        if (n > 0 && dst != nullptr) {
            std::memcpy(dst, state.data() + pos, n);
        }
        pos += n;
        return true;
    };
    uint32_t magic = 0;
    uint32_t version = 0;
    uint64_t n_tokens = 0;
    uint64_t n_logits = 0;
    uint64_t n_hidden = 0;
    if (!take(&magic, sizeof(magic)) || !take(&version, sizeof(version)) ||
        !take(&n_tokens, sizeof(n_tokens)) || !take(&n_logits, sizeof(n_logits))) {
        return error(channel::StatusCode::Internal, "状态快照损坏");
    }
    if (magic != kStateMagic || version != kStateVersion) {
        return error(channel::StatusCode::Internal, "状态快照版本不符");
    }
    if (n_tokens != static_cast<uint64_t>(used)) {
        return error(channel::StatusCode::Internal, "状态快照位置不匹配");
    }
    // logits 在这里只做搬运，调用方自行判断词表宽度。
    const size_t logits_at = pos;
    if (n_logits > (state.size() - pos) / sizeof(float) ||
        !take(nullptr, static_cast<size_t>(n_logits) * sizeof(float))) {
        return error(channel::StatusCode::Internal, "状态快照 logits 越界");
    }
    if (!take(&n_hidden, sizeof(n_hidden))) {
        return error(channel::StatusCode::Internal, "状态快照缺少历史宽度");
    }
    const size_t hidden_at = pos;
    if (n_hidden > (state.size() - pos) / sizeof(float) ||
        !take(nullptr, static_cast<size_t>(n_hidden) * sizeof(float))) {
        return error(channel::StatusCode::Internal, "状态快照历史越界");
    }

    // 先按同一口径量一遍尺寸，尺寸不符时一个字节都不写。
    const std::vector<std::pair<Tensor*, size_t>> parts = state_parts(used);
    size_t body = static_cast<size_t>(used) * sizeof(int32_t);
    for (const auto& part : parts) {
        body += part.second;
    }
    if (pos + body != state.size()) {
        return error(channel::StatusCode::Internal, "状态快照尺寸不匹配");
    }
    const bool cpu = backend_name_ == "cpu";
    for (const auto& part : parts) {
        const size_t bytes = part.second;
        if (bytes == 0) {
            continue;
        }
        if (cpu) {
            std::memcpy(part.first->data(), state.data() + pos, bytes);
        } else {
            part.first->upload(state.data() + pos, 0, bytes);
        }
        pos += bytes;
    }
    if (used > 0) {
        std::memcpy(ple_hist_.data(), state.data() + pos, static_cast<size_t>(used) * sizeof(int32_t));
        pos += static_cast<size_t>(used) * sizeof(int32_t);
        // 前缀之外的历史不再有效：留着会让 n-gram 哈希读到被丢弃后缀的 token。
        std::fill(ple_hist_.begin() + used, ple_hist_.end(), -1);
    }
    if (logits != nullptr) {
        logits->resize(static_cast<size_t>(n_logits));
        if (n_logits > 0) {
            std::memcpy(logits->data(), state.data() + logits_at,
                        static_cast<size_t>(n_logits) * sizeof(float));
        }
    }
    if (hidden != nullptr) {
        hidden->resize(static_cast<size_t>(n_hidden));
        if (n_hidden > 0) {
            std::memcpy(hidden->data(), state.data() + hidden_at,
                        static_cast<size_t>(n_hidden) * sizeof(float));
        }
    }
    return channel::Status::success();
}

void Qwen4ExpModel::park_snapshots() {
    if (session_valid_ && session_priority_ >= 1 && !session_key_.empty() &&
        snapshots_.enabled() && prefix_valid_ && !prefix_tokens_.empty()) {
        KvSnapshot snap;
        snap.tokens = prefix_tokens_;
        snap.state = std::move(prefix_state_);
        snapshots_.put(session_key_, std::move(snap));
    }
    session_valid_ = false;
    session_key_.clear();
    session_tokens_.clear();
    session_priority_ = 0;
    prefix_valid_ = false;
    prefix_state_.clear();
    prefix_tokens_.clear();
}

int32_t Qwen4ExpModel::sample(const std::vector<float>& logits,
                              const channel::SamplingConfig& sampling,
                              const std::vector<int32_t>& generated) {
    return sample_logits(logits, sampling, generated, &rng_);
}

channel::Status Qwen4ExpModel::tokenize(const std::string& text, std::vector<int32_t>* out) {
    return tokenize_ex(text, false, true, out);
}

channel::Status Qwen4ExpModel::tokenize_ex(const std::string& text, bool add_special,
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

channel::Status Qwen4ExpModel::token_piece(int32_t id, std::string* out) const {
    if (out == nullptr) {
        return error(channel::StatusCode::InvalidArgument, "输出指针为空");
    }
    if (!tokenizer_) {
        return error(channel::StatusCode::NotLoaded, "分词器未加载");
    }
    *out = tokenizer_->decode_token(id);
    return channel::Status::success();
}

channel::Status Qwen4ExpModel::apply_chat_template(const std::string& vars_json,
                                                   std::string* out) {
    if (out == nullptr) {
        return error(channel::StatusCode::InvalidArgument, "输出指针为空");
    }
    if (!tokenizer_) {
        return error(channel::StatusCode::NotLoaded, "分词器未加载");
    }
    if (!chat_template_) {
        return error(channel::StatusCode::Unsupported,
                     chat_template_error_.empty() ? "模型未携带 GGUF 聊天模板"
                                                  : "聊天模板解析失败: " + chat_template_error_);
    }
    std::string render_error;
    if (!chat_template_->render(vars_json, tokenizer_->token_text(tokenizer_->config().bos),
                                tokenizer_->token_text(cfg_.eos_token), out, &render_error)) {
        return error(channel::StatusCode::Internal, "聊天模板渲染失败: " + render_error);
    }
    return channel::Status::success();
}

channel::Status Qwen4ExpModel::embed(const std::string& text, channel::EmbeddingResult* out) {
    (void)text;
    (void)out;
    return error(channel::StatusCode::Unsupported, "qwen4exp 暂不支持嵌入输出");
}

// MRoPE 纯文本位置：四个分量取同一个递增游标（第四段固定 0）。
// 位置表是分量优先的 [4, n]，因此按块构造，不做跨块的指针偏移。
namespace {

std::vector<int32_t> text_positions(int from, int n) {
    std::vector<int32_t> pos(static_cast<size_t>(n) * 4);
    for (int i = 0; i < n; ++i) {
        const int32_t row = static_cast<int32_t>(from + i);
        pos[static_cast<size_t>(i)] = row;
        pos[static_cast<size_t>(n) + static_cast<size_t>(i)] = row;
        pos[static_cast<size_t>(2) * n + static_cast<size_t>(i)] = row;
        pos[static_cast<size_t>(3) * n + static_cast<size_t>(i)] = 0;
    }
    return pos;
}

} // namespace

channel::Status Qwen4ExpModel::build_positions(const std::vector<int32_t>& prompt,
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
            // 图像块内：三个位置分量分别是「块起点 / 块起点+行 / 块起点+列」。
            const int base = cursor;
            for (int k = 0; k < item.n_tokens; ++k) {
                const int row = k / item.grid_w;
                const int col = k % item.grid_w;
                (*pos)[static_cast<size_t>(i + k)] = base;
                (*pos)[static_cast<size_t>(total) + static_cast<size_t>(i + k)] = base + row;
                (*pos)[static_cast<size_t>(2) * total + static_cast<size_t>(i + k)] = base + col;
                (*pos)[static_cast<size_t>(3) * total + static_cast<size_t>(i + k)] = 0;
            }
            // 一个图像块只消耗 max(宽, 高) 个位置（与 Qwen3-VL 的 MRoPE 一致）。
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

std::vector<Qwen4ExpModel::MediaRows> Qwen4ExpModel::slice_media(
    const std::vector<channel::MediaEmbedding>* media, int off, int n) const {
    std::vector<MediaRows> rows;
    if (media == nullptr) {
        return rows;
    }
    const int width = cfg_.n_embd;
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

channel::Status Qwen4ExpModel::encode_image(const channel::ImageInput& image,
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

channel::Status Qwen4ExpModel::media_tokens(channel::MediaTokens* out) const {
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

channel::Status Qwen4ExpModel::generate(const channel::GenerateRequest& request,
                                        channel::GenerateResult* out) {
    using clock = std::chrono::steady_clock;
    const auto ms_since = [](clock::time_point from) {
        return std::chrono::duration<double, std::milli>(clock::now() - from).count();
    };

    if (out == nullptr) {
        return error(channel::StatusCode::InvalidArgument, "结果指针为空");
    }
    const std::vector<int32_t>& prompt = request.prompt_tokens;
    if (prompt.empty()) {
        return error(channel::StatusCode::InvalidArgument, "prompt token 为空");
    }
    if (static_cast<int>(prompt.size()) > cfg_.n_ctx) {
        return error(channel::StatusCode::InvalidArgument, "prompt 超过上下文长度");
    }
    const std::vector<channel::MediaEmbedding>* media =
        request.media.empty() ? nullptr : &request.media;
    if (media != nullptr) {
        if (vision_ == nullptr) {
            return error(channel::StatusCode::Unsupported, "模型未装载视觉投影（mmproj）");
        }
        for (const channel::MediaEmbedding& item : *media) {
            const int64_t width = static_cast<int64_t>(cfg_.n_embd);
            if (item.n_tokens <= 0 || item.token_offset < 0 ||
                item.token_offset + item.n_tokens > static_cast<int>(prompt.size()) ||
                static_cast<int64_t>(item.values.size()) !=
                    width * static_cast<int64_t>(item.n_tokens)) {
                return error(channel::StatusCode::InvalidArgument, "图像嵌入与 prompt 未对齐");
            }
        }
    }
    if (request.sampling.seed != 0) {
        rng_.seed(request.sampling.seed);
    }

    out->prompt_tokens = static_cast<int32_t>(prompt.size());
    out->cached_tokens = 0;
    out->draft_proposed = 0;
    out->draft_accepted = 0;
    out->tokens.clear();
    out->stop = "length";
    out->first_token_ms = 0.0;

    // ---- prefill：按块前向，只在最后一块要 logits ----
    // 投机解码要靠主干交出 hc 宽残余当 MTP 的历史，所以开着 MTP 时每块都要带出来，
    // 并把上一块最后一列留给下一块当首条的历史。
    // 投机解码：草稿由 MTP 块给出，验证按主模型分布重采样，因此采样参数不受限制。
    // 带图像时位置表按图像块推进，MTP 的历史拼接对不上，先不参与。
    const bool spec_on = mtp_active_ && media == nullptr;
    const int spec_max = spec_on ? std::min(mtp_draft_max_, kSpecMaxDraft) : 0;
    const int64_t hc_width = cfg_.n_embd_out();

    const int total = static_cast<int>(prompt.size());
    // 位置游标：纯文本时等于 token 下标；图像块按 max(宽, 高) 推进，二者不再相同。
    std::vector<int32_t> pos_all;
    int logical = 0;
    const channel::Status pst = build_positions(prompt, media, &pos_all, &logical);
    if (!pst.ok()) {
        return pst;
    }
    // 解码阶段的位置游标 = token 下标 + 这个偏移。
    const int pos_base = logical - total;

    // ---- 前缀复用：循环状态是「到该位置为止的摘要」，不能截断到更短的前缀，
    // 因此命中条件是「状态覆盖的 token 序列整体是新 prompt 的前缀」，而不是最长公共前缀。
    const bool has_media = media != nullptr;
    const bool use_cache = snapshots_.enabled() && !request.cache_key.empty() && !has_media;
    int start = 0;
    std::vector<float> resumed_logits;  // 全量命中时直接用检查点里的末位 logits
    std::vector<float> resumed_hidden;  // 全量命中时的 MTP 历史
    if (use_cache) {
        if (session_valid_ && session_key_ != request.cache_key) {
            park_snapshots();
        }
        // ① 现场 session：状态覆盖的序列整体落在 prompt 里，直接从末尾续算。
        if (session_valid_ && session_key_ == request.cache_key &&
            kv_common_prefix(session_tokens_, prompt) == session_tokens_.size()) {
            start = static_cast<int>(session_tokens_.size());
        }
        // ② 同一段 prompt 在 prefill 末尾留下的检查点。
        // 检查点是一份独立的字节副本，内容不符只代表本次用不上，不必丢弃：
        // 换成同一段 prompt 的请求（A/B/A 的回切）还能直接命中。
        if (start == 0 && prefix_valid_ && !prefix_tokens_.empty()) {
            const size_t common = kv_common_prefix(prefix_tokens_, prompt);
            if (common == prefix_tokens_.size() &&
                restore_state(prefix_state_, static_cast<int>(common), &resumed_logits,
                              &resumed_hidden)
                    .ok()) {
                start = static_cast<int>(common);
            }
        }
        // ③ 表内寄存的快照（换标识、跨卸载后仍可复用）。
        if (start == 0) {
            KvSnapshot snap;
            if (snapshots_.get(request.cache_key, &snap)) {
                const size_t common = kv_common_prefix(snap.tokens, prompt);
                if (common == snap.tokens.size() && common > 0 &&
                    restore_state(snap.state, static_cast<int>(common), &resumed_logits,
                                  &resumed_hidden)
                        .ok()) {
                    start = static_cast<int>(common);
                    prefix_state_ = std::move(snap.state);
                    prefix_tokens_ = snap.tokens;
                    prefix_valid_ = true;
                } else if (common < snap.tokens.size()) {
                    // 前缀覆盖不全：放回表里，后续请求可能完整覆盖同一段。
                    snapshots_.put(request.cache_key, std::move(snap));
                }
            }
        }
        // 全量命中但没有可用的末位 logits：退回整段重算（状态已经搬到位，先清零）。
        if (start == total && resumed_logits.size() != static_cast<size_t>(cfg_.n_vocab)) {
            reset_recurrent_state();
            start = 0;
            resumed_hidden.clear();
        }
        // 现场会被本轮推进，成功后再重新登记。
        session_valid_ = false;
    } else if (session_valid_) {
        park_snapshots();
    }

    out->cached_tokens = start;

    // 诊断：QWEN4_STATE_CHECK=1 时把命中状态与「同一前缀冷算」的逐张量字节比对。
    if (start > 0 && std::getenv("QWEN4_STATE_CHECK") != nullptr) {
        std::vector<uint8_t> hit;
        const std::vector<float> no_logits;
        if (capture_state(&hit, start, no_logits, nullptr).ok()) {
            reset_recurrent_state();
            std::vector<float> hh(static_cast<size_t>(hc_width), 0.0f);
            bool ok = true;
            for (int off2 = 0; off2 < start && ok;) {
                const int n2 = std::min(prefill_chunk(), start - off2);
                const bool last2 = off2 + n2 == start;
                std::vector<int32_t> chunk2(prompt.begin() + off2, prompt.begin() + off2 + n2);
                std::vector<int32_t> pos2(static_cast<size_t>(n2) * 4, 0);
                for (int s = 0; s < 4; ++s) {
                    std::memcpy(pos2.data() + static_cast<size_t>(s) * n2,
                                pos_all.data() + static_cast<size_t>(s) * total + off2,
                                sizeof(int32_t) * static_cast<size_t>(n2));
                }
                std::vector<float> lg2;
                const channel::Status s2 =
                    run(chunk2, off2, pos2.data(), last2,
                        last2 ? &lg2 : nullptr, nullptr, nullptr,
                        spec_max > 0 ? &hh : nullptr, nullptr, nullptr,
                        spec_max > 0 ? hh.data() : nullptr);
                ok = s2.ok();
                off2 += n2;
            }
            std::vector<uint8_t> truth;
            if (ok && capture_state(&truth, start, no_logits, nullptr).ok() &&
                hit.size() == truth.size()) {
                (void)0;
                const size_t head = 4 * sizeof(uint32_t) + sizeof(uint64_t) * 2;
                const std::vector<std::pair<Tensor*, size_t>> parts = state_parts(start);
                size_t at = head;
                size_t idx = 0;
                size_t bad_parts = 0;
                for (const auto& part : parts) {
                    const bool f32 = part.first->type() == to_kernel_type(DType::F32);
                    const size_t step = f32 ? 4 : 2;
                    size_t diff = 0;
                    float max_delta = 0.0f;
                    for (size_t b = 0; b + step <= part.second; b += step) {
                        bool same = true;
                        for (size_t k = 0; k < step; ++k) {
                            if (hit[at + b + k] != truth[at + b + k]) {
                                same = false;
                                break;
                            }
                        }
                        if (same) {
                            continue;
                        }
                        ++diff;
                        if (f32) {
                            float x = 0.0f;
                            float y = 0.0f;
                            std::memcpy(&x, hit.data() + at + b, 4);
                            std::memcpy(&y, truth.data() + at + b, 4);
                            const float d = std::fabs(x - y);
                            if (!(d < 1e30f)) {
                                max_delta = 1e30f;
                            } else if (d > max_delta) {
                                max_delta = d;
                            }
                        }
                    }
                    if (diff > 0) {
                        ++bad_parts;
                        if (bad_parts <= 8) {
                            std::fprintf(stderr,
                                         "[STATE-CHECK] 分量 #%zu %s(%s) 差异 %zu/%zu，最大 |Δ|=%.6g\n",
                                         idx, part.first->name(), f32 ? "F32" : "16bit", diff,
                                         part.second / step, static_cast<double>(max_delta));
                        }
                    }
                    at += part.second;
                    ++idx;
                }
                std::fprintf(stderr, "[STATE-CHECK] 分量总数 %zu，有差异 %zu，冷算 ok=%d\n",
                             parts.size(), bad_parts, ok ? 1 : 0);
                {
                    size_t diff = 0;
                    for (size_t i = 0; i < static_cast<size_t>(start) * sizeof(int32_t); ++i) {
                        if (hit[at + i] != truth[at + i]) {
                            ++diff;
                        }
                    }
                    std::fprintf(stderr, "[STATE-CHECK] ple_hist 差异字节 %zu\n", diff);
                }
            } else {
                std::fprintf(stderr, "[STATE-CHECK] 冷算或捕获失败\n");
            }
            restore_state(hit, start, nullptr, nullptr);
        }
    }

    const auto prefill_begin = clock::now();
    if (start == 0) {
        reset_recurrent_state();
    }
    std::vector<float> logits = start == total ? resumed_logits : std::vector<float>();
    std::vector<float> hidden(static_cast<size_t>(hc_width), 0.0f);
    if (resumed_hidden.size() == static_cast<size_t>(hc_width)) {
        hidden = std::move(resumed_hidden);
    }
    const int chunk_limit = prefill_chunk();
    int off = start;
    while (off < total) {
        if (request.cancel != nullptr &&
            request.cancel->load(std::memory_order_acquire)) {
            return error(channel::StatusCode::Canceled, "请求已取消");
        }
        const int n = std::min(chunk_limit, total - off);
        const bool last = off + n == total;
        std::vector<int32_t> chunk(prompt.begin() + off, prompt.begin() + off + n);
        // 位置表是分量优先的 [4, total]；本块要交出去的是「每分量各 n 个」，按分量搬。
        std::vector<int32_t> chunk_pos(static_cast<size_t>(n) * 4, 0);
        for (int s = 0; s < 4; ++s) {
            std::memcpy(chunk_pos.data() + static_cast<size_t>(s) * n,
                        pos_all.data() + static_cast<size_t>(s) * total + off,
                        sizeof(int32_t) * static_cast<size_t>(n));
        }
        const std::vector<MediaRows> rows = slice_media(media, off, n);
        std::vector<MediaUpload> uploads;
        std::vector<float> chunk_hidden;
        const channel::Status st = run(
            chunk, off, chunk_pos.data(), last,
            last ? &logits : nullptr, rows.empty() ? nullptr : &rows, &uploads,
            spec_max > 0 ? &chunk_hidden : nullptr, nullptr, nullptr,
            spec_max > 0 ? hidden.data() : nullptr);
        if (!st.ok()) {
            return st;
        }
        if (spec_max > 0 && !chunk_hidden.empty()) {
            std::memcpy(hidden.data(),
                        chunk_hidden.data() + static_cast<size_t>(n - 1) * static_cast<size_t>(hc_width),
                        sizeof(float) * static_cast<size_t>(hc_width));
        }
        off += n;
    }
    out->prefill_ms = ms_since(prefill_begin);

    // prefill 末尾的检查点：循环状态正好对齐到 prompt 长度，是可复用的位置。
    // 只有要求保留上下文的调用（优先级 >= 1）才值得为此搬一份状态；全量命中时
    // 状态本来就在 prompt 末尾，检查点直接沿用（不重抓）。
    if (std::getenv("QWEN4_STATE_HASH") != nullptr) {
        std::vector<uint8_t> blob;
        const std::vector<float> no_logits;
        if (capture_state(&blob, total, no_logits, nullptr).ok()) {
            uint64_t h = 1469598103934665603ull;
            for (uint8_t b : blob) {
                h ^= b;
                h *= 1099511628211ull;
            }
            std::fprintf(stderr, "[STATE-HASH] start=%d total=%d bytes=%zu hash=%016llx\n", start,
                         total, blob.size(), static_cast<unsigned long long>(h));
        }
    }
    if (use_cache && request.cache_priority >= 1 && start < total) {
        std::vector<uint8_t> blob;
        if (capture_state(&blob, total, logits, spec_max > 0 ? &hidden : nullptr).ok()) {
            prefix_state_ = std::move(blob);
            prefix_tokens_ = prompt;
            prefix_valid_ = true;
        }
    }

    // ---- 解码：贪心时用 MTP 做草稿、按批验证；其余采样参数走逐 token ----
    const auto gen_begin = clock::now();
    int p0 = total;
    int budget = static_cast<int>(cfg_.n_ctx) - p0;
    if (request.max_tokens > 0) {
        budget = std::min(budget, request.max_tokens);
    }
    bool first_emitted = false;
    int produced = 0;
    const bool has_hidden = static_cast<int64_t>(hidden.size()) == hc_width;
    // 验证阶段被拒时，主模型已经采出「正确的下一枚」，下一轮直接用它，避免重复抽签。
    bool have_pending = false;
    int32_t pending_token = -1;
    std::vector<float> verify_row;

    while (produced < budget) {
        if (request.cancel != nullptr && request.cancel->load(std::memory_order_acquire)) {
            out->gen_ms = ms_since(gen_begin);
            return error(channel::StatusCode::Canceled, "请求已取消");
        }
        int32_t next = -1;
        if (have_pending) {
            next = pending_token;
            have_pending = false;
        } else {
            next = sample(logits, request.sampling, out->tokens);
        }
        out->tokens.push_back(next);
        ++produced;
        if (!first_emitted) {
            out->first_token_ms = ms_since(gen_begin);
            first_emitted = true;
        }
        bool stop_now = false;
        bool cancel_now = false;
        if (next == cfg_.eos_token) {
            out->stop = "eos";
            stop_now = true;
        } else if (std::find(request.stop_tokens.begin(), request.stop_tokens.end(), next) !=
                   request.stop_tokens.end()) {
            out->stop = "stop";
            stop_now = true;
        } else if (request.on_token != nullptr && !request.on_token(next)) {
            cancel_now = true;
        }
        if (stop_now || cancel_now || produced >= budget) {
            if (cancel_now) {
                out->gen_ms = ms_since(gen_begin);
                return error(channel::StatusCode::Canceled, "流式输出被取消");
            }
            break;
        }

        // 草稿：MTP 在位置 p 上读 (h_{p-1}, token_p)，一次前向给出对 p+1 的预测。
        std::vector<int32_t> batch;
        batch.push_back(next);
        if (spec_max > 0 && has_hidden) {
            std::vector<float> h_cur = hidden;
            std::vector<float> draft_logits;
            std::vector<float> draft_hidden;
            int32_t tok = next;
            int at = p0;
            while (static_cast<int>(batch.size()) - 1 < spec_max) {
                const channel::Status dst = mtp_forward(h_cur, tok, at, &draft_logits,
                                                        &draft_hidden);
                if (!dst.ok()) {
                    break;
                }
                const int32_t draft = argmax_id(draft_logits);
                if (draft < 0) {
                    break;
                }
                batch.push_back(draft);
                ++out->draft_proposed;
                h_cur.swap(draft_hidden);
                draft_hidden.clear();
                tok = draft;
                ++at;
                if (draft == cfg_.eos_token) {
                    break;
                }
            }
        }

        const int T = static_cast<int>(batch.size());
        std::vector<float> all_logits;
        std::vector<float> span_hidden;
        SpecSnapshots snaps;
        if (T > 1) {
            snaps.ssm.resize(static_cast<size_t>(cfg_.n_layer_all));
            snaps.conv.resize(static_cast<size_t>(cfg_.n_layer_all));
            snaps.ple.resize(static_cast<size_t>(cfg_.n_layer_all));
        }
        const std::vector<int32_t> bpos = text_positions(p0 + pos_base, T);
        std::vector<float> single_logits;
        const channel::Status st = run(
            batch, p0, bpos.data(), T == 1, T == 1 ? &single_logits : nullptr, nullptr, nullptr,
            &span_hidden, T > 1 ? &all_logits : nullptr, T > 1 ? &snaps : nullptr,
            (spec_max > 0 && has_hidden) ? hidden.data() : nullptr);
        if (!st.ok()) {
            return st;
        }

        // 验证：逐位置在主模型分布上采样，与草稿相同就接受。
        // 采到的就是该位置的真实样本，因此输出分布与逐 token 解码完全一致，
        // 采样参数（温度/top-k/top-p）不必退化成贪心。
        int keep = 1;
        if (T > 1) {
            const int64_t n_vocab = cfg_.n_vocab;
            if (static_cast<int64_t>(verify_row.size()) < n_vocab) {
                verify_row.resize(static_cast<size_t>(n_vocab));
            }
            std::vector<int32_t> hist = out->tokens;
            for (int i = 1; i < T; ++i) {
                const float* row = all_logits.data() +
                    static_cast<size_t>(i - 1) * static_cast<size_t>(n_vocab);
                std::copy(row, row + n_vocab, verify_row.begin());
                const int32_t main_tok = sample(verify_row, request.sampling, hist);
                if (main_tok != batch[static_cast<size_t>(i)]) {
                    // 草稿错了：这一枚仍然是主模型的合法样本，下一轮直接用它。
                    pending_token = main_tok;
                    have_pending = true;
                    break;
                }
                hist.push_back(main_tok);
                ++keep;
            }
            commit_spec_state(snaps, T, keep);
            out->draft_accepted += keep - 1;
        }

        // 已被主模型确认的后续 token 直接发出去（可能多于一枚）。
        bool breakout = false;
        for (int i = 1; i < keep; ++i) {
            const int32_t t = batch[static_cast<size_t>(i)];
            out->tokens.push_back(t);
            ++produced;
            if (t == cfg_.eos_token) {
                out->stop = "eos";
                breakout = true;
                break;
            }
            if (std::find(request.stop_tokens.begin(), request.stop_tokens.end(), t) !=
                request.stop_tokens.end()) {
                out->stop = "stop";
                breakout = true;
                break;
            }
            if (request.on_token != nullptr && !request.on_token(t)) {
                out->gen_ms = ms_since(gen_begin);
                return error(channel::StatusCode::Canceled, "流式输出被取消");
            }
            if (produced >= budget) {
                breakout = true;
                break;
            }
        }
        if (breakout) {
            break;
        }

        // 下一轮从「最后一个被接受的 token」继续：它的 logits 与 hc 宽历史都在本批里。
        const size_t idx = static_cast<size_t>(keep - 1);
        if (T > 1) {
            const int64_t n_vocab = cfg_.n_vocab;
            logits.assign(all_logits.begin() + static_cast<int64_t>(idx) * n_vocab,
                          all_logits.begin() + static_cast<int64_t>(idx + 1) * n_vocab);
        } else {
            logits.swap(single_logits);
        }
        if (has_hidden && static_cast<int64_t>(span_hidden.size()) >=
                              static_cast<int64_t>(idx + 1) * hc_width) {
            std::memcpy(hidden.data(),
                        span_hidden.data() + idx * static_cast<size_t>(hc_width),
                        sizeof(float) * static_cast<size_t>(hc_width));
        }
        p0 += keep;
    }
    if (use_cache) {
        session_key_ = request.cache_key;
        session_tokens_ = prompt;
        session_tokens_.insert(session_tokens_.end(), out->tokens.begin(), out->tokens.end());
        session_priority_ = request.cache_priority;
        session_valid_ = true;
    }
    out->gen_ms = ms_since(gen_begin);
    return channel::Status::success();
}

channel::Status Qwen4ExpModel::compute_logits(const std::vector<int32_t>& prompt,
                                              std::vector<float>* logits) {
    if (logits == nullptr || prompt.empty()) {
        return error(channel::StatusCode::InvalidArgument, "prompt 或输出为空");
    }
    if (static_cast<int>(prompt.size()) > cfg_.n_ctx) {
        return error(channel::StatusCode::InvalidArgument, "prompt 超过上下文长度");
    }
    // 验收辅助会重算整段 prompt，现场与检查点都不再对应当前状态，一并作废。
    session_valid_ = false;
    session_tokens_.clear();
    prefix_valid_ = false;
    prefix_state_.clear();
    prefix_tokens_.clear();
    reset_recurrent_state();
    const int total = static_cast<int>(prompt.size());
    int off = 0;
    while (off < total) {
        const int n = std::min(prefill_chunk(), total - off);
        const bool last = off + n == total;
        std::vector<int32_t> chunk(prompt.begin() + off, prompt.begin() + off + n);
        const std::vector<int32_t> pos = text_positions(off, n);
        const channel::Status st =
            run(chunk, off, pos.data(), true, logits, nullptr, nullptr);
        if (!st.ok()) {
            return st;
        }
        off += n;
    }
    return channel::Status::success();
}

channel::Status Qwen4ExpModel::compute_all_logits(const std::vector<int32_t>& prompt,
                                                  std::vector<float>* logits) {
    if (logits == nullptr || prompt.empty()) {
        return error(channel::StatusCode::InvalidArgument, "prompt 或输出为空");
    }
    const int total = static_cast<int>(prompt.size());
    if (total > cfg_.n_ctx) {
        return error(channel::StatusCode::InvalidArgument, "prompt 超过上下文长度");
    }
    session_valid_ = false;
    session_tokens_.clear();
    prefix_valid_ = false;
    prefix_state_.clear();
    prefix_tokens_.clear();
    reset_recurrent_state();
    std::vector<float> all;
    const std::vector<int32_t> pos = text_positions(0, total);
    const channel::Status st = run(prompt, 0, pos.data(), false, nullptr, nullptr, nullptr, &all);
    if (!st.ok()) {
        return st;
    }
    *logits = std::move(all);
    return channel::Status::success();
}

} // namespace selenode::model




