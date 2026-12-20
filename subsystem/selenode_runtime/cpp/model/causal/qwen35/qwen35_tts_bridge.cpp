#include "model/qwen35_tts_bridge.h"

#include "foundation/cpu_threads.h"
#include "foundation/gguf_file.h"
#include "foundation/graph.h"
#include "operator/ops.h"

#include <cmath>
#include <cstring>

namespace selenode::model {
namespace {

channel::Status fail(channel::StatusCode code, std::string message) {
    return channel::Status::error(code, std::move(message));
}

uint64_t mix(uint64_t h, const void* data, size_t bytes) {
    const auto* p = static_cast<const uint8_t*>(data);
    for (size_t i = 0; i < bytes; ++i) {
        h ^= p[i];
        h *= 1099511628211ull;
    }
    return h;
}

}  // namespace

Qwen35TtsBridge::~Qwen35TtsBridge() { unload(); }

void Qwen35TtsBridge::unload() {
    fc1_w_ = Tensor{};
    fc1_b_ = Tensor{};
    fc2_w_ = Tensor{};
    fc2_b_ = Tensor{};
    weight_ctx_.reset();
    fingerprint_.clear();
    loaded_ = false;
}

channel::Status Qwen35TtsBridge::load(const std::string& path, int expected_input,
                                      int expected_output, int threads) {
    unload();
    std::string error;
    auto file = GgufFile::open(path, &error);
    if (!file) return fail(channel::StatusCode::InvalidArgument, error);
    if (file->kv_str("general.architecture") != "qwen35_tts_bridge" ||
        file->kv_u32("qwen35.tts_bridge_version", 0) != 1) {
        return fail(channel::StatusCode::Unsupported,
                    "不是 qwen35_tts_bridge v1；拒绝旧 Qwen3 hidden bridge");
    }
    input_dim_ = static_cast<int>(file->kv_u32("qwen35.tts.input_dim", 0));
    hidden_dim_ = static_cast<int>(file->kv_u32("qwen35.tts.hidden_dim", 0));
    output_dim_ = static_cast<int>(file->kv_u32("qwen35.tts.output_dim", 0));
    if (input_dim_ != expected_input || output_dim_ != expected_output || hidden_dim_ <= 0) {
        return fail(channel::StatusCode::Unsupported,
                    "TTS bridge 维度与 Qwen3.5 hidden/Qwen3-TTS text_embd 不一致");
    }
    const char* names[] = {
        "qwen35.tts_bridge.fc1.weight", "qwen35.tts_bridge.fc1.bias",
        "qwen35.tts_bridge.fc2.weight", "qwen35.tts_bridge.fc2.bias",
    };
    const GgufFile::TensorInfo* infos[4]{};
    for (int i = 0; i < 4; ++i) {
        infos[i] = file->find_tensor(names[i]);
        if (infos[i] == nullptr || infos[i]->type != SN_TYPE_F32 ||
            infos[i]->n_dims != (i % 2 == 0 ? 2 : 1)) {
            return fail(channel::StatusCode::Unsupported,
                        "TTS bridge 权重应为二维、bias 应为一维 F32: " + std::string(names[i]));
        }
    }
    if (infos[0]->ne[0] != input_dim_ || infos[0]->ne[1] != hidden_dim_ ||
        infos[1]->ne[0] != hidden_dim_ ||
        infos[2]->ne[0] != hidden_dim_ || infos[2]->ne[1] != output_dim_ ||
        infos[3]->ne[0] != output_dim_) {
        return fail(channel::StatusCode::Unsupported,
                    "TTS bridge 形状应为 fc1[input,hidden] fc2[hidden,output]");
    }
    if (file->tensors().size() != 4) {
        return fail(channel::StatusCode::Unsupported, "TTS bridge GGUF 含未声明张量");
    }

    size_t bytes = 16ull << 20;
    for (const auto& info : file->tensors()) bytes += info.size + 64;
    weight_ctx_ = std::make_unique<Context>(bytes, false);
    const int64_t d0[2] = {input_dim_, hidden_dim_};
    const int64_t b0[2] = {hidden_dim_, 1};
    const int64_t d1[2] = {hidden_dim_, output_dim_};
    const int64_t b1[2] = {output_dim_, 1};
    fc1_w_ = weight_ctx_->create_raw(SN_TYPE_F32, 2, d0, names[0]);
    fc1_b_ = weight_ctx_->create_raw(SN_TYPE_F32, 2, b0, names[1]);
    fc2_w_ = weight_ctx_->create_raw(SN_TYPE_F32, 2, d1, names[2]);
    fc2_b_ = weight_ctx_->create_raw(SN_TYPE_F32, 2, b1, names[3]);
    const Tensor* tensors[4] = {&fc1_w_, &fc1_b_, &fc2_w_, &fc2_b_};
    uint64_t hash = 1469598103934665603ull;
    for (int i = 0; i < 4; ++i) {
        if (!tensors[i]->valid()) return fail(channel::StatusCode::Internal, "分配 bridge 权重失败");
        std::memcpy(tensors[i]->data(), file->tensor_data(*infos[i]), infos[i]->size);
        hash = mix(hash, names[i], std::strlen(names[i]));
        hash = mix(hash, file->tensor_data(*infos[i]), infos[i]->size);
    }
    char buf[32];
    std::snprintf(buf, sizeof(buf), "%016llx", static_cast<unsigned long long>(hash));
    fingerprint_ = buf;
    threads_ = threads > 0 ? threads : default_cpu_threads();
    loaded_ = true;
    return channel::Status::success();
}

channel::Status Qwen35TtsBridge::forward(const float* hidden, int tokens,
                                         std::vector<float>* output) const {
    if (!loaded_ || hidden == nullptr || tokens <= 0 || output == nullptr) {
        return fail(channel::StatusCode::InvalidArgument, "TTS bridge forward 参数无效");
    }
    Context ctx(static_cast<size_t>(tokens) *
                        static_cast<size_t>(hidden_dim_ + output_dim_) * sizeof(float) +
                    (16ull << 20),
                false);
    const int64_t dims[2] = {input_dim_, tokens};
    Tensor x = ctx.create_raw(SN_TYPE_F32, 2, dims, "q35_tts_hidden_in");
    if (!x.valid()) return fail(channel::StatusCode::Internal, "分配 bridge 输入失败");
    std::memcpy(x.data(), hidden,
                static_cast<size_t>(tokens) * input_dim_ * sizeof(float));
    Tensor first = op::add(ctx, op::matmul(ctx, fc1_w_, x, "tts_fc1"), fc1_b_, "tts_fc1_bias");
    Tensor activated = op::silu(ctx, first, "tts_silu");
    Tensor second = op::add(ctx, op::matmul(ctx, fc2_w_, activated, "tts_fc2"), fc2_b_,
                            "tts_fc2_bias");
    Graph graph(ctx);
    if (!graph.compute({second}, threads_)) {
        return fail(channel::StatusCode::Internal, "TTS bridge 图计算失败");
    }
    output->resize(static_cast<size_t>(tokens) * output_dim_);
    std::memcpy(output->data(), second.data(), output->size() * sizeof(float));
    for (float value : *output) {
        if (!std::isfinite(value)) {
            return fail(channel::StatusCode::Internal, "TTS bridge 输出含非有限值");
        }
    }
    return channel::Status::success();
}

}  // namespace selenode::model
