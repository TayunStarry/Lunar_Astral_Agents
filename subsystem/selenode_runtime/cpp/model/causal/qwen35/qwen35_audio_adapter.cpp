#include "model/qwen35_audio_adapter.h"

#include "foundation/cpu_threads.h"
#include "foundation/gguf_file.h"
#include "foundation/graph.h"
#include "operator/ops.h"

#include <cstring>
#include <utility>

namespace selenode::model {
namespace {

channel::Status fail(channel::StatusCode code, std::string message) {
    return channel::Status::error(code, std::move(message));
}

constexpr const char* kArchitecture = "qwen35_omni_audio";
constexpr int kContractVersion = 2;

}  // namespace

Qwen35AudioAdapter::Qwen35AudioAdapter() = default;
Qwen35AudioAdapter::~Qwen35AudioAdapter() { unload(); }

void Qwen35AudioAdapter::unload() {
    weight_ = Tensor();
    bias_ = Tensor();
    weights_.reset();
    cpu_ = Backend();
    source_dim_ = 0;
    target_dim_ = 0;
    threads_ = default_cpu_threads();
    loaded_ = false;
}

channel::Status Qwen35AudioAdapter::load(const std::string& gguf_path,
                                         int expected_source_dim,
                                         int expected_target_dim, int threads) {
    std::string open_error;
    auto file = GgufFile::open(gguf_path, &open_error);
    if (!file) return fail(channel::StatusCode::InvalidArgument, open_error);
    return load_from_file(file.get(), expected_source_dim, expected_target_dim, threads);
}

channel::Status Qwen35AudioAdapter::load_from_file(const GgufFile* file,
                                                    int expected_source_dim,
                                                    int expected_target_dim, int threads) {
    unload();
    if (expected_source_dim <= 0 || expected_target_dim <= 0) {
        return fail(channel::StatusCode::InvalidArgument,
                    "Qwen3.5 audio adapter expected dimensions are invalid");
    }
    if (file == nullptr) {
        return fail(channel::StatusCode::InvalidArgument, "Qwen3.5 audio adapter view is null");
    }
    if (file->kv_str("general.architecture") != kArchitecture ||
        file->kv_u32("qwen35.audio_contract_version", 0) != kContractVersion) {
        return fail(channel::StatusCode::Unsupported,
                    "not a qwen35_omni_audio v2 linear bridge adapter");
    }
    if (file->kv_str("qwen35.audio.activation") != "linear") {
        return fail(channel::StatusCode::Unsupported,
                    "qwen35_omni_audio v2 requires qwen35.audio.activation=linear");
    }
    source_dim_ = static_cast<int>(file->kv_u32("qwen35.audio.source_dim", 0));
    target_dim_ = static_cast<int>(file->kv_u32("qwen35.audio.target_dim", 0));
    if (source_dim_ != expected_source_dim || target_dim_ != expected_target_dim) {
        return fail(channel::StatusCode::Unsupported,
                    "Qwen3.5 audio adapter dimensions do not match the ASR tower and backbone");
    }

    threads_ = threads > 0 ? threads : default_cpu_threads();
    cpu_ = Backend::cpu(threads_);
    if (!cpu_.valid()) return fail(channel::StatusCode::Backend, "CPU backend unavailable");
    weights_ = std::make_unique<Context>(64ull << 20, false);
    struct Binding {
        const char* name;
        Tensor* tensor;
        int width;
        int rows;
    };
    const Binding bindings[] = {
        // GGUF ne[0] is the contiguous input width; op::matmul computes W*x
        // with W created as [input_dim, output_dim].
        {"qwen35.audio_adapter.weight", &weight_, source_dim_, target_dim_},
        {"qwen35.audio_adapter.bias", &bias_, target_dim_, 1},
    };
    for (const Binding& binding : bindings) {
        const GgufFile::TensorInfo* info = file->find_tensor(binding.name);
        if (info == nullptr) {
            return fail(channel::StatusCode::InvalidArgument,
                        std::string("missing Qwen3.5 audio adapter tensor: ") + binding.name);
        }
        const bool one_dimensional_bias = binding.rows == 1 && info->n_dims == 1 &&
                                          info->ne[0] == binding.width;
        const bool matrix_matches = info->n_dims == 2 &&
                                     info->ne[0] == binding.width &&
                                     info->ne[1] == binding.rows;
        if (info->type != SN_TYPE_F32 || (!one_dimensional_bias && !matrix_matches)) {
            return fail(channel::StatusCode::Unsupported,
                        std::string("audio adapter tensor must be F32 [") +
                            std::to_string(binding.width) + "," +
                            std::to_string(binding.rows) + "]: " + binding.name);
        }
        const int64_t tensor_dims[2] = {binding.width, binding.rows};
        *binding.tensor = weights_->create_raw(SN_TYPE_F32, 2, tensor_dims, binding.name);
        if (!binding.tensor->valid()) {
            return fail(channel::StatusCode::Internal,
                        std::string("cannot allocate adapter tensor: ") + binding.name);
        }
        std::memcpy(binding.tensor->data(), file->tensor_data(*info), info->size);
    }
    loaded_ = true;
    return channel::Status::success();
}

channel::Status Qwen35AudioAdapter::project(const float* input, int n_tokens, int source_dim,
                                            std::vector<float>* out) const {
    if (!loaded_) return fail(channel::StatusCode::NotLoaded, "Qwen3.5 audio adapter not loaded");
    if (out == nullptr || input == nullptr || n_tokens <= 0 || source_dim != source_dim_) {
        return fail(channel::StatusCode::InvalidArgument,
                    "audio projection input/output or source_dim is invalid");
    }
    const size_t tokens = static_cast<size_t>(n_tokens);
    const size_t target = static_cast<size_t>(target_dim_);
    out->resize(tokens * target);

    const size_t work_bytes = (64ull << 20) + tokens * target * 32;
    Context ctx(work_bytes, false);
    Tensor x = ctx.create_2d(DType::F32, source_dim_, n_tokens, "audio_source");
    std::memcpy(x.data(), input, tokens * static_cast<size_t>(source_dim_) * sizeof(float));
    Tensor projected = op::add(ctx, op::matmul(ctx, weight_, x, "audio_linear"), bias_,
                               "audio_linear_bias");
    Graph graph(ctx);
    if (!graph.compute({projected}, threads_)) {
        return fail(channel::StatusCode::Backend, "Qwen3.5 audio projection graph failed");
    }
    std::memcpy(out->data(), projected.data(), out->size() * sizeof(float));
    return channel::Status::success();
}

}  // namespace selenode::model