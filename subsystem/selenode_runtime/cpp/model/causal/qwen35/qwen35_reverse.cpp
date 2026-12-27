#include "model/qwen35_reverse.h"

#include "foundation/gguf_file.h"

#include <cmath>
#include <cstring>
#include <utility>

namespace selenode::model {
namespace {

channel::Status fail(channel::StatusCode code, std::string message) {
    return channel::Status::error(code, std::move(message));
}

constexpr const char* kArchitecture = "unitool_reverse";
constexpr int kContractVersion = 1;

bool read_vector_f32(const GgufFile* file, const char* name, int expected_cols,
                     int expected_rows, std::vector<float>* out, std::string* error) {
    const GgufFile::TensorInfo* info = file->find_tensor(name);
    if (info == nullptr) {
        *error = std::string("缺少反向模块张量: ") + name;
        return false;
    }
    if (info->type != SN_TYPE_F32) {
        *error = std::string("反向模块张量必须是 F32: ") + name;
        return false;
    }
    if (expected_rows <= 1) {
        if (info->n_dims != 1 && !(info->n_dims == 2 && info->ne[1] == 1)) {
            *error = std::string("反向模块偏置维度错误: ") + name;
            return false;
        }
        if (info->ne[0] != static_cast<uint64_t>(expected_cols)) {
            *error = std::string("反向模块偏置宽度不匹配: ") + name;
            return false;
        }
        const size_t n = static_cast<size_t>(expected_cols);
        out->resize(n);
        std::memcpy(out->data(), file->tensor_data(*info), n * sizeof(float));
        return true;
    }
    if (info->n_dims != 2 || info->ne[0] != static_cast<uint64_t>(expected_cols) ||
        info->ne[1] != static_cast<uint64_t>(expected_rows)) {
        *error = std::string("反向模块矩阵维度不匹配（要求 ne[0]=输入宽, ne[1]=输出宽）: ") + name;
        return false;
    }
    const size_t n = static_cast<size_t>(expected_cols) * static_cast<size_t>(expected_rows);
    out->resize(n);
    std::memcpy(out->data(), file->tensor_data(*info), n * sizeof(float));
    return true;
}

float gelu_exact(float x) {
    return 0.5f * x * (1.0f + std::erff(x * 0.70710678118654752440f));
}

void layer_norm(const float* x, int n, const std::vector<float>& w, const std::vector<float>& b,
                float* out) {
    double mean = 0.0;
    for (int i = 0; i < n; ++i) mean += x[i];
    mean /= n;
    double var = 0.0;
    for (int i = 0; i < n; ++i) {
        const double d = x[i] - mean;
        var += d * d;
    }
    var /= n;
    const float inv = 1.0f / std::sqrt(static_cast<float>(var) + 1e-5f);
    const float m = static_cast<float>(mean);
    for (int i = 0; i < n; ++i) {
        out[i] = (x[i] - m) * inv * w[i] + b[i];
    }
}

void linear_forward(const float* x, int in_dim, const std::vector<float>& w,
                    const std::vector<float>& b, int out_dim, float* out) {
    for (int o = 0; o < out_dim; ++o) {
        const float* row = w.data() + static_cast<size_t>(o) * in_dim;
        float acc = b[o];
        for (int i = 0; i < in_dim; ++i) {
            acc += row[i] * x[i];
        }
        out[o] = acc;
    }
}

}  // namespace

Qwen35ReverseProjector::Qwen35ReverseProjector() = default;
Qwen35ReverseProjector::~Qwen35ReverseProjector() { unload(); }

void Qwen35ReverseProjector::unload() {
    dim_ = k_ = hidden_ = 0;
    aligner_hidden_ = 0;
    has_aligner_ = false;
    proj_ln_ = LayerNorm{};
    proj_fc1_ = Linear{};
    proj_fc2_ = Linear{};
    aln_ln_ = LayerNorm{};
    aln_fc1_ = Linear{};
    aln_fc2_ = Linear{};
    loaded_ = false;
}

channel::Status Qwen35ReverseProjector::load(const std::string& gguf_path, int expected_dim) {
    std::string open_error;
    auto file = GgufFile::open(gguf_path, &open_error);
    if (!file) return fail(channel::StatusCode::InvalidArgument, open_error);
    return load_from_file(file.get(), expected_dim);
}

channel::Status Qwen35ReverseProjector::load_from_file(const GgufFile* file, int expected_dim) {
    unload();
    if (file == nullptr) {
        return fail(channel::StatusCode::InvalidArgument, "反向模块 GGUF 视图为空");
    }
    const std::string arch = file->kv_str("reverse.architecture");
    if (arch != kArchitecture || file->kv_u32("reverse.contract_version", 0) != kContractVersion) {
        return fail(channel::StatusCode::Unsupported,
                    "adapter.reverse 模块不是 unitool_reverse v1 权重");
    }
    dim_ = static_cast<int>(file->kv_u32("reverse.dim", 0));
    k_ = static_cast<int>(file->kv_u32("reverse.k", 0));
    hidden_ = static_cast<int>(file->kv_u32("reverse.hidden", 0));
    aligner_hidden_ = static_cast<int>(file->kv_u32("reverse.aligner.hidden", 0));
    has_aligner_ = file->kv_u32("reverse.aligner.enabled", 0) != 0;
    if (dim_ != expected_dim || dim_ <= 0 || k_ <= 0 || hidden_ <= 0) {
        return fail(channel::StatusCode::Unsupported,
                    "反向模块维度与主干 hidden 不匹配或配置非法");
    }

    std::string err;
    proj_ln_.dim = dim_;
    if (!read_vector_f32(file, "reverse.projector.ln.weight", dim_, 1, &proj_ln_.weight, &err) ||
        !read_vector_f32(file, "reverse.projector.ln.bias", dim_, 1, &proj_ln_.bias, &err)) {
        return fail(channel::StatusCode::InvalidArgument, err);
    }
    proj_fc1_.in = dim_;
    proj_fc1_.out = hidden_;
    if (!read_vector_f32(file, "reverse.projector.fc1.weight", dim_, hidden_, &proj_fc1_.weight, &err) ||
        !read_vector_f32(file, "reverse.projector.fc1.bias", hidden_, 1, &proj_fc1_.bias, &err)) {
        return fail(channel::StatusCode::InvalidArgument, err);
    }
    proj_fc2_.in = hidden_;
    proj_fc2_.out = dim_ * k_;
    if (!read_vector_f32(file, "reverse.projector.fc2.weight", hidden_, dim_ * k_,
                         &proj_fc2_.weight, &err) ||
        !read_vector_f32(file, "reverse.projector.fc2.bias", dim_ * k_, 1,
                         &proj_fc2_.bias, &err)) {
        return fail(channel::StatusCode::InvalidArgument, err);
    }
    if (!norm_layers_valid(proj_ln_) || !linear_layers_valid(proj_fc1_) ||
        !linear_layers_valid(proj_fc2_)) {
        return fail(channel::StatusCode::InvalidArgument, "反向投影器张量尺寸校验失败");
    }

    if (has_aligner_) {
        if (aligner_hidden_ <= 0) {
            return fail(channel::StatusCode::Unsupported, "adapter.reverse 对齐器 hidden 非法");
        }
        aln_ln_.dim = dim_;
        if (!read_vector_f32(file, "reverse.aligner.ln.weight", dim_, 1, &aln_ln_.weight, &err) ||
            !read_vector_f32(file, "reverse.aligner.ln.bias", dim_, 1, &aln_ln_.bias, &err)) {
            return fail(channel::StatusCode::InvalidArgument, err);
        }
        aln_fc1_.in = dim_;
        aln_fc1_.out = aligner_hidden_;
        if (!read_vector_f32(file, "reverse.aligner.fc1.weight", dim_, aligner_hidden_,
                             &aln_fc1_.weight, &err) ||
            !read_vector_f32(file, "reverse.aligner.fc1.bias", aligner_hidden_, 1,
                             &aln_fc1_.bias, &err)) {
            return fail(channel::StatusCode::InvalidArgument, err);
        }
        aln_fc2_.in = aligner_hidden_;
        aln_fc2_.out = dim_;
        if (!read_vector_f32(file, "reverse.aligner.fc2.weight", aligner_hidden_, dim_,
                             &aln_fc2_.weight, &err) ||
            !read_vector_f32(file, "reverse.aligner.fc2.bias", dim_, 1,
                             &aln_fc2_.bias, &err)) {
            return fail(channel::StatusCode::InvalidArgument, err);
        }
        if (!norm_layers_valid(aln_ln_) || !linear_layers_valid(aln_fc1_) ||
            !linear_layers_valid(aln_fc2_)) {
            return fail(channel::StatusCode::InvalidArgument, "图文对齐器张量尺寸校验失败");
        }
    }
    loaded_ = true;
    return channel::Status::success();
}

channel::Status Qwen35ReverseProjector::align_image(const float* raw, int dim,
                                                    std::vector<float>* out) const {
    if (!loaded_) {
        return fail(channel::StatusCode::Unsupported, "adapter.reverse 投影器未装载");
    }
    if (!has_aligner_) {
        return fail(channel::StatusCode::Unsupported,
                    "adapter.reverse 未携带跨模态对齐器，无法对齐图片向量");
    }
    if (raw == nullptr || dim != dim_ || out == nullptr) {
        return fail(channel::StatusCode::InvalidArgument, "图片对齐输入维度不匹配");
    }
    const size_t d = static_cast<size_t>(dim_);
    const size_t h = static_cast<size_t>(aligner_hidden_);
    std::vector<float> base(d), ln_out(d), tmp(h), aligned(d);
    double in_norm2 = 0.0;
    for (size_t j = 0; j < d; ++j) in_norm2 += static_cast<double>(raw[j]) * static_cast<double>(raw[j]);
    const float in_inv = in_norm2 > 0.0 ? static_cast<float>(1.0 / std::sqrt(in_norm2)) : 1.0f;
    for (size_t j = 0; j < d; ++j) base[j] = raw[j] * in_inv;
    layer_norm(base.data(), dim_, aln_ln_.weight, aln_ln_.bias, ln_out.data());
    linear_forward(ln_out.data(), dim_, aln_fc1_.weight, aln_fc1_.bias, aligner_hidden_, tmp.data());
    for (int j = 0; j < aligner_hidden_; ++j) tmp[j] = gelu_exact(tmp[j]);
    linear_forward(tmp.data(), aligner_hidden_, aln_fc2_.weight, aln_fc2_.bias, dim_, aligned.data());
    out->assign(d, 0.0f);
    double norm2 = 0.0;
    for (size_t j = 0; j < d; ++j) {
        const float v = base[j] + aligned[j];
        (*out)[j] = v;
        norm2 += static_cast<double>(v) * static_cast<double>(v);
    }
    const float inv = norm2 > 0.0 ? static_cast<float>(1.0 / std::sqrt(norm2)) : 1.0f;
    for (size_t j = 0; j < d; ++j) (*out)[j] *= inv;
    return channel::Status::success();
}

channel::Status Qwen35ReverseProjector::project(const float* vectors, int n_vectors,
                                                std::vector<float>* soft_tokens) const {
    if (!loaded_) {
        return fail(channel::StatusCode::Unsupported, "adapter.reverse 投影器未装载");
    }
    if (vectors == nullptr || n_vectors <= 0 || soft_tokens == nullptr) {
        return fail(channel::StatusCode::InvalidArgument, "reverse 向量输入为空");
    }
    const size_t d = static_cast<size_t>(dim_);
    const size_t h = static_cast<size_t>(hidden_);
    std::vector<float> cur(d), tmp(h), ln_out(d), positioned(d);
    soft_tokens->assign(static_cast<size_t>(n_vectors) * static_cast<size_t>(k_) * d, 0.0f);

    for (int i = 0; i < n_vectors; ++i) {
        std::memcpy(cur.data(), vectors + static_cast<size_t>(i) * d, d * sizeof(float));
        // 所有输入向量在进入 PR09 reverse 前均已完成跨模态对齐（文本嵌入或
        // adapter.reverse 对齐后的图片嵌入），投影器只做位置编码 + LN + MLP。
        // 与训练侧 with_positions 一致：按窗口序号施加 0.05 * [sin, cos] 交错位置编码。
        for (int j = 0; j < dim_ / 2; ++j) {
            const double inv_freq = std::pow(10000.0, -static_cast<double>(2 * j) / static_cast<double>(dim_));
            const double ang = static_cast<double>(i) * inv_freq;
            positioned[static_cast<size_t>(2 * j)] =
                cur[static_cast<size_t>(2 * j)] + 0.05f * static_cast<float>(std::sin(ang));
            positioned[static_cast<size_t>(2 * j + 1)] =
                cur[static_cast<size_t>(2 * j + 1)] + 0.05f * static_cast<float>(std::cos(ang));
        }
        layer_norm(positioned.data(), dim_, proj_ln_.weight, proj_ln_.bias, ln_out.data());
        linear_forward(ln_out.data(), dim_, proj_fc1_.weight, proj_fc1_.bias, hidden_, tmp.data());
        for (size_t j = 0; j < h; ++j) tmp[j] = gelu_exact(tmp[j]);
        float* dst = soft_tokens->data() + static_cast<size_t>(i) * static_cast<size_t>(k_) * d;
        linear_forward(tmp.data(), hidden_, proj_fc2_.weight, proj_fc2_.bias, dim_ * k_, dst);
    }
    return channel::Status::success();
}

}  // namespace selenode::model