#include "model/qwen35_embed.h"

#include "foundation/gguf_file.h"

#include <algorithm>
#include <cmath>
#include <cstring>

namespace selenode::model {
namespace {

channel::Status fail(channel::StatusCode code, std::string message) {
    return channel::Status::error(code, std::move(message));
}

bool read_tensor_exact(const GgufFile* file, const char* name, int cols, int rows,
                       int n_dims_expected, std::vector<float>* out, std::string* error) {
    const GgufFile::TensorInfo* info = file->find_tensor(name);
    if (info == nullptr) {
        *error = std::string("PR11 残差模块缺少张量: ") + name;
        return false;
    }
    if (info->type != SN_TYPE_F32) {
        *error = std::string("PR11 残差模块张量必须是 F32: ") + name;
        return false;
    }
    if (rows <= 1) {
        if (info->n_dims != 1 || info->ne[0] != static_cast<uint64_t>(cols)) {
            *error = std::string("PR11 残差模块向量维度不匹配: ") + name;
            return false;
        }
        out->resize(static_cast<size_t>(cols));
        std::memcpy(out->data(), file->tensor_data(*info),
                    static_cast<size_t>(cols) * sizeof(float));
        return true;
    }
    (void)n_dims_expected;
    if (info->n_dims != 2 || info->ne[0] != static_cast<uint64_t>(cols) ||
        info->ne[1] != static_cast<uint64_t>(rows)) {
        *error = std::string("PR11 残差模块矩阵维度不匹配（要求 ne[0]=输入宽, ne[1]=输出宽）: ") + name;
        return false;
    }
    const size_t n = static_cast<size_t>(cols) * static_cast<size_t>(rows);
    out->resize(n);
    std::memcpy(out->data(), file->tensor_data(*info), n * sizeof(float));
    return true;
}

float gelu_exact(float x) {
    return 0.5f * x * (1.0f + std::erff(x * 0.70710678118654752440f));
}

void l2_normalize(const float* in, float* out, int n) {
    double sq = 0.0;
    for (int i = 0; i < n; ++i) {
        const double v = in[i];
        sq += v * v;
    }
    const float inv = sq > 1e-24 ? static_cast<float>(1.0 / std::sqrt(sq)) : 1.0f;
    for (int i = 0; i < n; ++i) out[i] = in[i] * inv;
}

}  // namespace

Qwen35ResidualProjector::Qwen35ResidualProjector() = default;
Qwen35ResidualProjector::~Qwen35ResidualProjector() = default;

void Qwen35ResidualProjector::unload() {
    loaded_ = false;
    dim_ = hidden_ = 0;
    eps_ = 1e-5f;
    normalize_input_ = normalize_output_ = true;
    ln_w_.clear(); ln_b_.clear();
    fc1_w_.clear(); fc1_b_.clear();
    fc2_w_.clear(); fc2_b_.clear();
}

channel::Status Qwen35ResidualProjector::load_from_file(const GgufFile* file, int expected_dim,
                                                        const std::string& expected_kind) {
    unload();
    if (file == nullptr) {
        return fail(channel::StatusCode::InvalidArgument, "PR11 残差模块 GGUF 视图为空");
    }
    const std::string arch = file->kv_str("general.architecture");
    if (arch != "pr11_residual_projector" ||
        file->kv_u32("pr11.residual.contract_version", 0) != 1) {
        return fail(channel::StatusCode::Unsupported,
                    "embed 模块不是 pr11_residual_projector v1 权重");
    }
    const std::string kind = file->kv_str("pr11.residual.kind");
    if (kind != expected_kind) {
        return fail(channel::StatusCode::InvalidArgument,
                    "embed 模块用途不匹配：期望 " + expected_kind + "，实际 " + kind);
    }
    dim_ = static_cast<int>(file->kv_u32("pr11.residual.dim", 0));
    hidden_ = static_cast<int>(file->kv_u32("pr11.residual.hidden", 0));
    eps_ = file->kv_f32("pr11.residual.eps", 1e-5f);
    normalize_input_ = file->kv_u32("pr11.residual.normalize_input", 1) != 0;
    normalize_output_ = file->kv_u32("pr11.residual.normalize_output", 1) != 0;
    if (dim_ != expected_dim || dim_ <= 0 || hidden_ <= 0) {
        return fail(channel::StatusCode::InvalidArgument,
                    "PR11 残差模块维度与主干 hidden 不匹配或配置非法");
    }
    std::string err;
    if (!read_tensor_exact(file, "net.0.weight", dim_, 1, 1, &ln_w_, &err) ||
        !read_tensor_exact(file, "net.0.bias", dim_, 1, 1, &ln_b_, &err) ||
        !read_tensor_exact(file, "net.1.weight", dim_, hidden_, 2, &fc1_w_, &err) ||
        !read_tensor_exact(file, "net.1.bias", hidden_, 1, 1, &fc1_b_, &err) ||
        !read_tensor_exact(file, "net.4.weight", hidden_, dim_, 2, &fc2_w_, &err) ||
        !read_tensor_exact(file, "net.4.bias", dim_, 1, 1, &fc2_b_, &err)) {
        unload();
        return fail(channel::StatusCode::InvalidArgument, err);
    }
    loaded_ = true;
    return channel::Status::success();
}

void Qwen35ResidualProjector::apply(const float* x, float* out) const {
    if (!loaded_ || x == nullptr || out == nullptr) return;
    std::vector<float> xn(static_cast<size_t>(dim_));
    if (normalize_input_) {
        l2_normalize(x, xn.data(), dim_);
    } else {
        std::memcpy(xn.data(), x, static_cast<size_t>(dim_) * sizeof(float));
    }
    // LayerNorm
    double mean = 0.0;
    for (int i = 0; i < dim_; ++i) mean += xn[static_cast<size_t>(i)];
    mean /= static_cast<double>(dim_);
    double var = 0.0;
    for (int i = 0; i < dim_; ++i) {
        const double d = xn[static_cast<size_t>(i)] - mean;
        var += d * d;
    }
    var /= static_cast<double>(dim_);
    const float inv = static_cast<float>(1.0 / std::sqrt(var + static_cast<double>(eps_)));
    const float mf = static_cast<float>(mean);
    std::vector<float> ln(static_cast<size_t>(dim_));
    for (int i = 0; i < dim_; ++i) {
        ln[static_cast<size_t>(i)] =
            (xn[static_cast<size_t>(i)] - mf) * inv * ln_w_[static_cast<size_t>(i)] +
            ln_b_[static_cast<size_t>(i)];
    }
    // fc1 + GELU
    std::vector<float> h1(static_cast<size_t>(hidden_));
    for (int o = 0; o < hidden_; ++o) {
        const float* row = fc1_w_.data() + static_cast<size_t>(o) * static_cast<size_t>(dim_);
        float acc = fc1_b_[static_cast<size_t>(o)];
        for (int i = 0; i < dim_; ++i) acc += row[i] * ln[static_cast<size_t>(i)];
        h1[static_cast<size_t>(o)] = gelu_exact(acc);
    }
    // fc2 + residual + L2 normalize
    std::vector<float> y(static_cast<size_t>(dim_));
    for (int o = 0; o < dim_; ++o) {
        const float* row = fc2_w_.data() + static_cast<size_t>(o) * static_cast<size_t>(hidden_);
        float acc = fc2_b_[static_cast<size_t>(o)];
        for (int i = 0; i < hidden_; ++i) acc += row[i] * h1[static_cast<size_t>(i)];
        y[static_cast<size_t>(o)] = xn[static_cast<size_t>(o)] + acc;
    }
    if (normalize_output_) {
        l2_normalize(y.data(), out, dim_);
    } else {
        std::memcpy(out, y.data(), static_cast<size_t>(dim_) * sizeof(float));
    }
}

}  // namespace selenode::model