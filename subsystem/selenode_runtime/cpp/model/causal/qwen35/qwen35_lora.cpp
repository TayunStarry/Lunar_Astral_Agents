#include "model/qwen35_lora.h"

#include "foundation/cpu_threads.h"
#include "foundation/gguf_file.h"
#include "foundation/graph.h"
#include "operator/ops.h"

#include <algorithm>
#include <cstring>
#include <functional>
#include <unordered_set>
#include <utility>

namespace selenode::model {
namespace {

constexpr const char* kArchitecture = "qwen35_lora";
constexpr uint32_t kContractVersion = 1;

channel::Status fail(channel::StatusCode code, std::string message) {
    return channel::Status::error(code, std::move(message));
}

std::string tensor_base(const std::string& target) {
    return target.substr(0, target.size() - std::strlen(".weight"));
}

uint64_t mix_hash(uint64_t h, const void* data, size_t bytes) {
    const auto* p = static_cast<const uint8_t*>(data);
    for (size_t i = 0; i < bytes; ++i) {
        h ^= p[i];
        h *= 1099511628211ull;
    }
    return h;
}

}  // namespace

Qwen35LoraAdapter::~Qwen35LoraAdapter() { unload(); }

void Qwen35LoraAdapter::unload() {
    weights_.clear();
    weight_ctx_.reset();
    id_.clear();
    fingerprint_.clear();
    scale_ = 1.0f;
    rank_ = 0;
    activation_width_ = 0;
    loaded_ = false;
}

channel::Status Qwen35LoraAdapter::load(
    const std::string& gguf_path, const std::vector<Qwen35LoraTarget>& expected_targets,
    int threads) {
    std::string open_error;
    auto file = GgufFile::open(gguf_path, &open_error);
    if (!file) return fail(channel::StatusCode::InvalidArgument, open_error);
    return load_from_file(file.get(), expected_targets, threads);
}

channel::Status Qwen35LoraAdapter::load_from_file(
    const GgufFile* file, const std::vector<Qwen35LoraTarget>& expected_targets,
    int threads) {
    unload();
    if (expected_targets.empty()) {
        return fail(channel::StatusCode::InvalidArgument,
                    "Qwen3.5 LoRA 没有可绑定的基础投影");
    }
    if (file == nullptr) {
        return fail(channel::StatusCode::InvalidArgument, "Qwen3.5 LoRA 文件视图为空");
    }
    if (file->kv_str("general.architecture") != kArchitecture ||
        file->kv_u32("qwen35.lora_contract_version", 0) != kContractVersion) {
        return fail(channel::StatusCode::Unsupported,
                    "不是 qwen35_lora v1 adapter；拒绝旧 Qwen3 LoRA 名称和维度");
    }
    id_ = file->kv_str("qwen35.lora_id");
    scale_ = file->kv_f32("qwen35.lora_scale", 1.0f);
    if (id_.empty() || !std::isfinite(scale_) || scale_ < 0.0f) {
        return fail(channel::StatusCode::InvalidArgument,
                    "Qwen3.5 LoRA id/scale 无效");
    }

    std::map<std::string, Qwen35LoraTarget> expected;
    for (const auto& target : expected_targets) {
        if (target.layer < 0 || target.input_dim <= 0 || target.output_dim <= 0 ||
            target.name.size() <= 7 ||
            target.name.compare(target.name.size() - 7, 7, ".weight") != 0) {
            return fail(channel::StatusCode::InvalidArgument,
                        "Qwen3.5 LoRA 目标描述无效: " + target.name);
        }
        expected[target.name] = target;
    }

    uint64_t content_hash = 1469598103934665603ull;
    content_hash = mix_hash(content_hash, id_.data(), id_.size());
    content_hash = mix_hash(content_hash, &scale_, sizeof(scale_));
    std::vector<const GgufFile::TensorInfo*> used;
    for (const auto& info : file->tensors()) {
        if (info.name.find(".lora_a.weight") == std::string::npos &&
            info.name.find(".lora_b.weight") == std::string::npos) {
            return fail(channel::StatusCode::Unsupported,
                        "Qwen3.5 LoRA GGUF 含未声明张量: " + info.name);
        }
    }

    const auto declared_rank = static_cast<int>(file->kv_u32("qwen35.lora_rank", 0));
    if (declared_rank <= 0) {
        return fail(channel::StatusCode::InvalidArgument,
                    "qwen35.lora_rank 必须为正数");
    }
    rank_ = declared_rank;
    threads_ = threads > 0 ? threads : default_cpu_threads();
    size_t weight_bytes = 16ull << 20;
    for (const auto& info : file->tensors()) weight_bytes += info.size + 64;
    weight_ctx_ = std::make_unique<Context>(weight_bytes, false);

    for (const auto& target : expected_targets) {
        const std::string base = tensor_base(target.name);
        const std::string a_name = base + ".lora_a.weight";
        const std::string b_name = base + ".lora_b.weight";
        const auto* a_info = file->find_tensor(a_name);
        const auto* b_info = file->find_tensor(b_name);
        if (a_info == nullptr && b_info == nullptr) continue;
        if (a_info == nullptr || b_info == nullptr) {
            return fail(channel::StatusCode::InvalidArgument,
                         "LoRA A/B 必须成对出现: " + target.name);
        }
        if (a_info->type != SN_TYPE_F32 || b_info->type != SN_TYPE_F32 ||
            a_info->n_dims != 2 || b_info->n_dims != 2 ||
            a_info->ne[0] != target.input_dim || a_info->ne[1] != rank_ ||
            b_info->ne[0] != rank_ || b_info->ne[1] != target.output_dim) {
            return fail(channel::StatusCode::Unsupported,
                        "LoRA 张量必须为 F32，且 A=[input,rank] B=[rank,output]: " +
                            target.name);
        }

        WeightPair pair;
        pair.rank = rank_;
        const int64_t a_dims[2] = {target.input_dim, rank_};
        const int64_t b_dims[2] = {rank_, target.output_dim};
        pair.a = weight_ctx_->create_raw(SN_TYPE_F32, 2, a_dims, a_name.c_str());
        pair.b = weight_ctx_->create_raw(SN_TYPE_F32, 2, b_dims, b_name.c_str());
        if (!pair.a.valid() || !pair.b.valid()) {
            return fail(channel::StatusCode::Internal,
                        "无法分配 LoRA 权重: " + target.name);
        }
        std::memcpy(pair.a.data(), file->tensor_data(*a_info), a_info->size);
        std::memcpy(pair.b.data(), file->tensor_data(*b_info), b_info->size);
        content_hash = mix_hash(content_hash, a_info->name.data(), a_info->name.size());
        content_hash = mix_hash(content_hash, file->tensor_data(*a_info), a_info->size);
        content_hash = mix_hash(content_hash, b_info->name.data(), b_info->name.size());
        content_hash = mix_hash(content_hash, file->tensor_data(*b_info), b_info->size);
        used.push_back(a_info);
        used.push_back(b_info);
        activation_width_ += static_cast<int64_t>(rank_) + target.output_dim;
        weights_[target.name] = std::move(pair);
    }

    if (weights_.empty()) {
        return fail(channel::StatusCode::InvalidArgument,
                    "Qwen3.5 LoRA 没有匹配当前模型的目标张量");
    }
    if (used.size() != file->tensors().size()) {
        return fail(channel::StatusCode::Unsupported,
                    "LoRA 含当前 Qwen3.5 模型不存在或维度不匹配的目标");
    }
    char buf[32];
    std::snprintf(buf, sizeof(buf), "%016llx",
                  static_cast<unsigned long long>(content_hash));
    fingerprint_ = buf;
    loaded_ = true;
    return channel::Status::success();
}

int64_t Qwen35LoraAdapter::activation_width_per_token() const {
    return loaded_ ? activation_width_ : 0;
}

Tensor Qwen35LoraAdapter::apply(Context& ctx, const std::string& target, const Tensor& x,
                                Tensor base_output, int tokens) const {
    if (!loaded_ || tokens <= 0) return base_output;
    const auto it = weights_.find(target);
    if (it == weights_.end()) return base_output;
    const WeightPair& pair = it->second;
    const std::string tag = "lora_" + target;
    Tensor hidden = op::matmul(ctx, pair.a, x, (tag + "_a").c_str());
    Tensor delta = op::matmul(ctx, pair.b, hidden, (tag + "_b").c_str());
    delta = op::scale(ctx, delta, scale_, (tag + "_scale").c_str());
    return op::add(ctx, base_output, delta, (tag + "_add").c_str());
}

}  // namespace selenode::model
