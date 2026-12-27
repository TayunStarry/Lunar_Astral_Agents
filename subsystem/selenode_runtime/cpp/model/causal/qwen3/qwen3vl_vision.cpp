#include "model/qwen3vl_vision.h"

#include "foundation/gguf_file.h"
#include "foundation/graph.h"
#include "operator/ops.h"
#include "model/runtime_types.h"

#include <algorithm>
#include <cmath>
#include <cstring>
#include <utility>

namespace selenode::model {
namespace {

channel::Status error(channel::StatusCode code, std::string message) {
    return channel::Status::error(code, std::move(message));
}

// Pillow 兼容的双三次重采样：
// 定点 22 位权重、先水平后垂直两趟，保证与旧引擎预处理逐像素相同。
constexpr int kPrecisionBits = 32 - 8 - 2;
// Qwen3-VL 的图像像素上下限（mtmd 的 set_limit_image_tokens(8, 4096)）。
constexpr int kMinPixels = 8 * 1024;
constexpr int kMaxPixels = 4096 * 1024;

uint8_t clip8(int32_t value) {
    return value < 0 ? 0 : (value > 255 ? 255 : static_cast<uint8_t>(value));
}

double bicubic_filter(double x) {
    if (x < 0.0) {
        x = -x;
    }
    constexpr double a = -0.5;
    if (x < 1.0) {
        return ((a + 2.0) * x - (a + 3.0)) * x * x + 1.0;
    }
    if (x < 2.0) {
        return (((x - 5.0) * x + 8.0) * x - 4.0) * a;
    }
    return 0.0;
}

int precompute_weights(int in_size, int out_size, std::vector<int>* bounds,
                       std::vector<int32_t>* weights) {
    double filterscale = static_cast<double>(in_size) / out_size;
    if (filterscale < 1.0) {
        filterscale = 1.0;
    }
    const double support = 2.0 * filterscale;
    const int ksize = static_cast<int>(std::ceil(support)) * 2 + 1;
    std::vector<double> pre(static_cast<size_t>(out_size) * ksize);
    bounds->resize(static_cast<size_t>(out_size) * 2);
    const double scale = static_cast<double>(in_size) / out_size;
    for (int xx = 0; xx < out_size; ++xx) {
        const double center = (xx + 0.5) * scale;
        const double ss = 1.0 / filterscale;
        int xmin = static_cast<int>(center - support + 0.5);
        if (xmin < 0) {
            xmin = 0;
        }
        int xmax = static_cast<int>(center + support + 0.5);
        if (xmax > in_size) {
            xmax = in_size;
        }
        xmax -= xmin;
        double ww = 0.0;
        int x = 0;
        for (; x < xmax; ++x) {
            const double w = bicubic_filter((x + xmin - center + 0.5) * ss);
            pre[static_cast<size_t>(xx) * ksize + static_cast<size_t>(x)] = w;
            ww += w;
        }
        for (x = 0; x < xmax; ++x) {
            if (ww != 0.0) {
                pre[static_cast<size_t>(xx) * ksize + static_cast<size_t>(x)] /= ww;
            }
        }
        for (; x < ksize; ++x) {
            pre[static_cast<size_t>(xx) * ksize + static_cast<size_t>(x)] = 0.0;
        }
        (*bounds)[static_cast<size_t>(xx) * 2] = xmin;
        (*bounds)[static_cast<size_t>(xx) * 2 + 1] = xmax;
    }

    weights->resize(static_cast<size_t>(out_size) * ksize);
    const double fxp_scale = static_cast<double>(1 << kPrecisionBits);
    for (size_t i = 0; i < pre.size(); ++i) {
        const double rounded = pre[i] * fxp_scale + (pre[i] < 0 ? -0.5 : 0.5);
        (*weights)[i] = static_cast<int32_t>(rounded);
    }
    return ksize;
}

std::vector<uint8_t> resample_horizontal(const uint8_t* src, int in_nx, int in_ny, int out_nx,
                                         int ksize, const std::vector<int>& bounds,
                                         const std::vector<int32_t>& weights) {
    std::vector<uint8_t> out(static_cast<size_t>(out_nx) * in_ny * 3);
    for (int yy = 0; yy < in_ny; ++yy) {
        const uint8_t* src_row = src + static_cast<size_t>(yy) * in_nx * 3;
        uint8_t* dst_row = out.data() + static_cast<size_t>(yy) * out_nx * 3;
        for (int xx = 0; xx < out_nx; ++xx) {
            const int xmin = bounds[static_cast<size_t>(xx) * 2];
            const int xcnt = bounds[static_cast<size_t>(xx) * 2 + 1];
            const int32_t* k = &weights[static_cast<size_t>(xx) * ksize];
            const uint8_t* p = src_row + static_cast<size_t>(xmin) * 3;
            int32_t s0 = 1 << (kPrecisionBits - 1);
            int32_t s1 = s0;
            int32_t s2 = s0;
            for (int x = 0; x < xcnt; ++x) {
                s0 += p[0] * k[x];
                s1 += p[1] * k[x];
                s2 += p[2] * k[x];
                p += 3;
            }
            dst_row[static_cast<size_t>(xx) * 3] = clip8(s0 >> kPrecisionBits);
            dst_row[static_cast<size_t>(xx) * 3 + 1] = clip8(s1 >> kPrecisionBits);
            dst_row[static_cast<size_t>(xx) * 3 + 2] = clip8(s2 >> kPrecisionBits);
        }
    }
    return out;
}

std::vector<uint8_t> resample_vertical(const uint8_t* src, int in_nx, int out_ny, int ksize,
                                       const std::vector<int>& bounds,
                                       const std::vector<int32_t>& weights) {
    const size_t row_elems = static_cast<size_t>(in_nx) * 3;
    std::vector<uint8_t> out(row_elems * out_ny);
    std::vector<int32_t> acc(row_elems);
    for (int yy = 0; yy < out_ny; ++yy) {
        const int ymin = bounds[static_cast<size_t>(yy) * 2];
        const int ycnt = bounds[static_cast<size_t>(yy) * 2 + 1];
        const int32_t* k = &weights[static_cast<size_t>(yy) * ksize];
        std::fill(acc.begin(), acc.end(), 1 << (kPrecisionBits - 1));
        for (int y = 0; y < ycnt; ++y) {
            const uint8_t* src_row = src + static_cast<size_t>(ymin + y) * row_elems;
            const int32_t w = k[y];
            for (size_t i = 0; i < row_elems; ++i) {
                acc[i] += src_row[i] * w;
            }
        }
        uint8_t* dst_row = out.data() + static_cast<size_t>(yy) * row_elems;
        for (size_t i = 0; i < row_elems; ++i) {
            dst_row[i] = clip8(acc[i] >> kPrecisionBits);
        }
    }
    return out;
}

struct RgbImage {
    int width = 0;
    int height = 0;
    std::vector<uint8_t> pixels;  // HWC 交错
};

// Qwen 的 smart_resize：等比缩放到 align 的整数倍，并收敛到像素上下限。
// round_half_even 与 Python round() 一致（mtmd 的 calc_size_preserved_ratio）。
void target_size(int src_w, int src_h, int align, int min_pixels, int max_pixels, int* out_w,
                 int* out_h) {
    const auto round_by = [align](float x) {
        return static_cast<int>(std::nearbyint(x / static_cast<float>(align))) * align;
    };
    const auto ceil_by = [align](float x) {
        return static_cast<int>(std::ceil(x / static_cast<float>(align))) * align;
    };
    const auto floor_by = [align](float x) {
        return static_cast<int>(std::floor(x / static_cast<float>(align))) * align;
    };
    int w = std::max(align, round_by(static_cast<float>(src_w)));
    int h = std::max(align, round_by(static_cast<float>(src_h)));
    if (static_cast<int64_t>(h) * w > max_pixels) {
        const float beta = std::sqrt(static_cast<float>(src_h) * src_w / max_pixels);
        h = std::max(align, floor_by(src_h / beta));
        w = std::max(align, floor_by(src_w / beta));
    } else if (static_cast<int64_t>(h) * w < min_pixels) {
        const float beta = std::sqrt(static_cast<float>(min_pixels) /
                                     (static_cast<float>(src_h) * src_w));
        h = ceil_by(src_h * beta);
        w = ceil_by(src_w * beta);
    }
    *out_w = w;
    *out_h = h;
}

// 学习位置表按双线性 + ALIGN_CORNERS 插值到 patch 网格（x 快、y 慢）。
std::vector<float> resize_position(const std::vector<float>& src, int n_embd, int side,
                                   int width, int height) {
    std::vector<float> out(static_cast<size_t>(n_embd) * width * height);
    const float sf_x = width > 1 && side > 1
                           ? static_cast<float>(side - 1) / static_cast<float>(width - 1)
                           : static_cast<float>(side) / static_cast<float>(width);
    const float sf_y = height > 1 && side > 1
                           ? static_cast<float>(side - 1) / static_cast<float>(height - 1)
                           : static_cast<float>(side) / static_cast<float>(height);
    std::vector<float> wx(static_cast<size_t>(width));
    std::vector<int> x0(static_cast<size_t>(width));
    std::vector<int> x1(static_cast<size_t>(width));
    for (int x = 0; x < width; ++x) {
        const float v = static_cast<float>(x) * sf_x;
        int a = static_cast<int>(std::floor(v));
        a = std::max(0, std::min(a, side - 1));
        int b = std::max(0, std::min(a + 1, side - 1));
        x0[static_cast<size_t>(x)] = a;
        x1[static_cast<size_t>(x)] = b;
        wx[static_cast<size_t>(x)] = std::max(0.0f, std::min(v - static_cast<float>(a), 1.0f));
    }
    for (int y = 0; y < height; ++y) {
        const float v = static_cast<float>(y) * sf_y;
        int a = static_cast<int>(std::floor(v));
        a = std::max(0, std::min(a, side - 1));
        const int b = std::max(0, std::min(a + 1, side - 1));
        const float dy = std::max(0.0f, std::min(v - static_cast<float>(a), 1.0f));
        for (int x = 0; x < width; ++x) {
            const int xa = x0[static_cast<size_t>(x)];
            const int xb = x1[static_cast<size_t>(x)];
            const float dx = wx[static_cast<size_t>(x)];
            for (int c = 0; c < n_embd; ++c) {
                // GGUF 位置表是 [n_embd, side*side]：特征是 ne0，位置索引为 x + side*y。
                const auto at = [&](int xi, int yi) {
                    return src[static_cast<size_t>(c) +
                               static_cast<size_t>(n_embd) *
                                   (static_cast<size_t>(xi) + static_cast<size_t>(side) * yi)];
                };
                const float va = at(xa, a);
                const float vb = at(xb, a);
                const float vc = at(xa, b);
                const float vd = at(xb, b);
                out[static_cast<size_t>(c) + static_cast<size_t>(n_embd) *
                                               (static_cast<size_t>(x) + static_cast<size_t>(width) * y)] =
                    va * (1.0f - dx) * (1.0f - dy) + vb * dx * (1.0f - dy) +
                    vc * (1.0f - dx) * dy + vd * dx * dy;
            }
        }
    }
    return out;
}

bool read_rgb(const GgufFile& file, const char* key, float* out) {
    if (file.arr_n(key) != 3 || file.arr_type(key) != GGUF_TYPE_FLOAT32) {
        return false;
    }
    const auto* data = static_cast<const float*>(file.arr_data(key));
    for (int i = 0; i < 3; ++i) {
        out[i] = data[i];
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

} // namespace

Qwen3VLVisionEncoder::Qwen3VLVisionEncoder() = default;

Qwen3VLVisionEncoder::~Qwen3VLVisionEncoder() { unload(); }

void Qwen3VLVisionEncoder::unload() {
    sched_.reset();
    patch_w0_ = Tensor();
    patch_w1_ = Tensor();
    patch_bias_ = Tensor();
    layers_.clear();
    post_ln_w_ = Tensor();
    post_ln_b_ = Tensor();
    deepstack_.clear();
    mm0_w_ = Tensor();
    mm0_b_ = Tensor();
    mm2_w_ = Tensor();
    mm2_b_ = Tensor();
    pos_table_.clear();
    weights_buf_ = Buffer();
    weights_.reset();
    gpu_.reset();
    cpu_.reset();
    backend_name_ = "cpu";
    n_layer_ = 0;
    n_embd_ = 0;
    n_ff_ = 0;
    n_head_ = 0;
    d_head_ = 0;
    n_embd_out_ = 0;
    n_pos_side_ = 0;
    feature_dim_ = 0;
}

channel::Status Qwen3VLVisionEncoder::load(const std::string& mmproj_path,
                                           const std::string& backend, int threads) {
    std::string open_error;
    auto file = GgufFile::open(mmproj_path, &open_error);
    if (!file) {
        return error(channel::StatusCode::InvalidArgument, open_error);
    }
    return load_from_file(file.get(), backend, threads);
}

channel::Status Qwen3VLVisionEncoder::load_from_file(const GgufFile* file,
                                                      const std::string& backend, int threads) {
    unload();
    if (file == nullptr) {
        return error(channel::StatusCode::InvalidArgument, "视觉投影文件视图为空");
    }
    if (file->kv_str("general.architecture") != "clip") {
        return error(channel::StatusCode::Unsupported, "mmproj 不是 clip 架构");
    }
    const std::string proj = file->kv_str("clip.projector_type");
    if (proj != "qwen3vl_merger") {
        return error(channel::StatusCode::Unsupported, "不支持的视觉投影类型: " + proj);
    }

    patch_ = static_cast<int>(file->kv_u32("clip.vision.patch_size", 16));
    merge_ = static_cast<int>(file->kv_u32("clip.vision.spatial_merge_size", 2));
    n_layer_ = static_cast<int>(file->kv_u32("clip.vision.block_count", 0));
    n_embd_ = static_cast<int>(file->kv_u32("clip.vision.embedding_length", 0));
    n_ff_ = static_cast<int>(file->kv_u32("clip.vision.feed_forward_length", 0));
    n_head_ = static_cast<int>(file->kv_u32("clip.vision.attention.head_count", 0));
    eps_ = file->kv_f32("clip.vision.attention.layer_norm_epsilon", 1e-6f);
    threads_ = threads;
    if (merge_ != 2 || patch_ <= 0 || n_layer_ <= 0 || n_embd_ <= 0 || n_ff_ <= 0 ||
        n_head_ <= 0) {
        return error(channel::StatusCode::Internal, "mmproj 超参数不完整");
    }
    d_head_ = n_embd_ / n_head_;
    if (d_head_ * n_head_ != n_embd_) {
        return error(channel::StatusCode::Internal, "视觉注意力头维度不整除");
    }

    if (!read_rgb(*file, "clip.vision.image_mean", image_mean_)) {
        image_mean_[0] = image_mean_[1] = image_mean_[2] = 0.5f;
    }
    if (!read_rgb(*file, "clip.vision.image_std", image_std_)) {
        image_std_[0] = image_std_[1] = image_std_[2] = 0.5f;
    }

    const GgufFile::TensorInfo* pos = file->find_tensor("v.position_embd.weight");
    if (pos == nullptr || pos->type != SN_TYPE_F32 || pos->n_dims != 2) {
        return error(channel::StatusCode::Internal, "mmproj 缺少 F32 位置嵌入表");
    }
    const int n_pos_total = static_cast<int>(pos->ne[1]);
    n_pos_side_ = static_cast<int>(std::lround(std::sqrt(static_cast<double>(n_pos_total))));
    if (n_pos_side_ * n_pos_side_ != n_pos_total ||
        static_cast<int>(pos->ne[0]) != n_embd_) {
        return error(channel::StatusCode::Internal, "位置嵌入表形状不匹配");
    }
    {
        const auto* data = static_cast<const float*>(file->tensor_data(*pos));
        pos_table_.assign(data, data + static_cast<size_t>(n_embd_) * n_pos_total);
    }

    std::vector<bool> is_deepstack;
    read_bool_array(*file, "clip.vision.is_deepstack_layers", &is_deepstack);
    if (is_deepstack.size() != static_cast<size_t>(n_layer_)) {
        is_deepstack.assign(static_cast<size_t>(n_layer_), false);
    }

    backend_name_ = backend.empty() ? "cpu" : backend;
    if (backend_name_ != "cpu" && backend_name_ != "cuda" && backend_name_ != "auto") {
        return error(channel::StatusCode::Unsupported, "不支持的后端: " + backend_name_);
    }
    const bool want_gpu = backend_name_ != "cpu";
    if (want_gpu) {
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
            if (!sched_->init({gpu_.raw(), cpu_.raw()}, 4096, true)) {
                return error(channel::StatusCode::Backend, "图调度器初始化失败");
            }
        }
    }
    const bool on_gpu = backend_name_ != "cpu";

    size_t weight_bytes = 8ull << 20;
    for (const auto& info : file->tensors()) {
        weight_bytes += info.size + 4096;
    }
    weights_ = std::make_unique<Context>(weight_bytes, on_gpu);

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
        if (on_gpu) {
            pending.push_back({t.raw(), file->tensor_data(*info), info->size});
        } else {
            std::memcpy(t.data(), file->tensor_data(*info), info->size);
        }
        return t;
    };

    patch_w0_ = bind("v.patch_embd.weight");
    patch_w1_ = bind("v.patch_embd.weight.1");
    patch_bias_ = bind("v.patch_embd.bias");

    layers_.resize(static_cast<size_t>(n_layer_));
    for (int i = 0; i < n_layer_ && missing.empty() && bad_type.empty(); ++i) {
        Layer& layer = layers_[static_cast<size_t>(i)];
        const auto name = [i](const char* suffix) {
            char buf[96];
            std::snprintf(buf, sizeof(buf), "v.blk.%d.%s", i, suffix);
            return std::string(buf);
        };
        layer.ln1_w = bind(name("ln1.weight"));
        layer.ln1_b = bind(name("ln1.bias"));
        layer.ln2_w = bind(name("ln2.weight"));
        layer.ln2_b = bind(name("ln2.bias"));
        layer.qkv_w = bind(name("attn_qkv.weight"));
        layer.qkv_b = bind(name("attn_qkv.bias"));
        layer.out_w = bind(name("attn_out.weight"));
        layer.out_b = bind(name("attn_out.bias"));
        layer.ffn_up_w = bind(name("ffn_up.weight"));
        layer.ffn_up_b = bind(name("ffn_up.bias"));
        layer.ffn_down_w = bind(name("ffn_down.weight"));
        layer.ffn_down_b = bind(name("ffn_down.bias"));
    }
    post_ln_w_ = bind("v.post_ln.weight");
    post_ln_b_ = bind("v.post_ln.bias");
    mm0_w_ = bind("mm.0.weight");
    mm0_b_ = bind("mm.0.bias");
    mm2_w_ = bind("mm.2.weight");
    mm2_b_ = bind("mm.2.bias");

    for (int i = 0; i < n_layer_ && missing.empty() && bad_type.empty(); ++i) {
        if (!is_deepstack[static_cast<size_t>(i)]) {
            continue;
        }
        Deepstack ds;
        ds.layer = i;
        const auto name = [i](const char* suffix) {
            char buf[96];
            std::snprintf(buf, sizeof(buf), "v.deepstack.%d.%s", i, suffix);
            return std::string(buf);
        };
        ds.norm_w = bind(name("norm.weight"));
        ds.norm_b = bind(name("norm.bias"));
        ds.fc1_w = bind(name("fc1.weight"));
        ds.fc1_b = bind(name("fc1.bias"));
        ds.fc2_w = bind(name("fc2.weight"));
        ds.fc2_b = bind(name("fc2.bias"));
        deepstack_.push_back(std::move(ds));
    }
    if (!bad_type.empty()) {
        return error(channel::StatusCode::Unsupported, bad_type);
    }
    if (!missing.empty()) {
        return error(channel::StatusCode::Internal, "mmproj 缺少张量: " + missing);
    }
    n_embd_out_ = static_cast<int>(mm2_b_.ne(0));
    if (n_embd_out_ <= 0) {
        return error(channel::StatusCode::Internal, "mmproj 投影维度无效");
    }
    feature_dim_ = n_embd_out_ * (1 + static_cast<int>(deepstack_.size()));

    if (on_gpu) {
        weights_buf_ = gpu_.alloc_tensors(*weights_);
        if (!weights_buf_.valid()) {
            return error(channel::StatusCode::Backend, "视觉权重显存分配失败");
        }
        weights_buf_.set_usage(SN_BACKEND_BUFFER_USAGE_WEIGHTS);
        for (const PendingUpload& item : pending) {
            Tensor(item.tensor).upload(item.data, 0, item.size);
        }
    }
    return channel::Status::success();
}

Tensor Qwen3VLVisionEncoder::build_graph(Context& ctx, const Tensor& inp_raw,
                                         const Tensor& tok_order, const Tensor& pos_embd,
                                         const Tensor& rope_pos, int n_patch, int n_tokens) {
    const int n_embd_in = patch_ * patch_ * 3;
    auto kernel = ctx.create_3d(DType::F32, patch_, patch_, 3, "patch_kernel");
    Tensor patches = op::im2col(ctx, kernel, inp_raw, patch_, patch_, 0, 0, 1, 1, true, "im2col");
    patches = op::reshape_2d(ctx, patches, n_embd_in, n_patch, "patches");

    // 时间合并的两路卷积对单帧使用同一输入，结果相加。
    // 卷积权重的形状是 [kw, kh, c, out]，与 im2col 的展平顺序一致，先压成矩阵。
    Tensor patch_w0 = op::reshape_2d(ctx, patch_w0_, n_embd_in, n_embd_, "patch_w0_mat");
    Tensor patch_w1 = op::reshape_2d(ctx, patch_w1_, n_embd_in, n_embd_, "patch_w1_mat");
    Tensor emb = op::add(ctx, op::matmul(ctx, patch_w0, patches, "patch_proj0"),
                         op::matmul(ctx, patch_w1, patches, "patch_proj1"), "patch_proj_sum");
    emb = op::add(ctx, emb, patch_bias_, "patch_bias");
    emb = op::add(ctx, emb, pos_embd, "pos_embd_add");
    // 2x2 block-major 空间合并：按 token 顺序重排 patch。
    Tensor cur = op::get_rows(ctx, emb, tok_order, "merge_reorder");

    op::RopeMultiConfig rope;
    rope.n_dims = d_head_ / 2;
    rope.sections[0] = d_head_ / 4;
    rope.sections[1] = d_head_ / 4;
    rope.sections[2] = d_head_ / 4;
    rope.sections[3] = d_head_ / 4;
    rope.type = op::RopeType::Vision;
    rope.n_ctx_orig = 32768;
    rope.freq_base = 10000.0f;
    rope.beta_fast = 32.0f;
    rope.beta_slow = 1.0f;

    const float attn_scale = 1.0f / std::sqrt(static_cast<float>(d_head_));
    const size_t head_row = static_cast<size_t>(d_head_) * sizeof(float);
    const size_t kv_row_offset = static_cast<size_t>(n_embd_) * sizeof(float);
    std::vector<Tensor> ds_feats;

    for (int il = 0; il < n_layer_; ++il) {
        const Layer& layer = layers_[static_cast<size_t>(il)];
        Tensor x = op::mul(ctx, op::norm(ctx, cur, eps_), layer.ln1_w, "ln1");
        x = op::add(ctx, x, layer.ln1_b, "ln1_bias");

        Tensor qkv = op::add(ctx, op::matmul(ctx, layer.qkv_w, x, "qkv"), layer.qkv_b,
                             "qkv_bias");
        const size_t nb2 = qkv.nb(1);
        Tensor q = op::view_3d(ctx, qkv, d_head_, n_head_, n_patch, head_row, nb2, 0, "q3");
        Tensor k = op::view_3d(ctx, qkv, d_head_, n_head_, n_patch, head_row, nb2, kv_row_offset,
                               "k3");
        Tensor v = op::view_3d(ctx, qkv, d_head_, n_head_, n_patch, head_row, nb2,
                               2 * kv_row_offset, "v3");
        q = op::rope_multi(ctx, q, rope_pos, rope, "q_rope");
        k = op::rope_multi(ctx, k, rope_pos, rope, "k_rope");

        Tensor qp = op::permute(ctx, q, 0, 2, 1, 3, "q_perm");
        Tensor kp = op::cast(ctx, op::permute(ctx, k, 0, 2, 1, 3, "k_perm"), DType::F16, "k_f16");
        Tensor vp = op::cast(ctx, op::permute(ctx, v, 0, 2, 1, 3, "v_perm"), DType::F16, "v_f16");
        Tensor attn = op::flash_attn_ext(ctx, qp, kp, vp, Tensor(), attn_scale, 0.0f, 0.0f, "attn");
        attn = op::reshape_2d(ctx, attn, n_embd_, n_patch, "attn2d");
        Tensor proj = op::add(ctx, op::matmul(ctx, layer.out_w, attn, "attn_out"), layer.out_b,
                              "attn_out_bias");
        cur = op::add(ctx, cur, proj, "attn_residual");

        Tensor xn = op::mul(ctx, op::norm(ctx, cur, eps_), layer.ln2_w, "ln2");
        xn = op::add(ctx, xn, layer.ln2_b, "ln2_bias");
        Tensor up = op::add(ctx, op::matmul(ctx, layer.ffn_up_w, xn, "ffn_up"), layer.ffn_up_b,
                            "ffn_up_bias");
        Tensor act = op::gelu_erf(ctx, up, "ffn_gelu");
        Tensor down = op::add(ctx, op::matmul(ctx, layer.ffn_down_w, act, "ffn_down"),
                              layer.ffn_down_b, "ffn_down_bias");
        cur = op::add(ctx, cur, down, "ffn_residual");

        for (const Deepstack& ds : deepstack_) {
            if (ds.layer != il) {
                continue;
            }
            Tensor feat = op::reshape_3d(ctx, cur, n_embd_ * merge_ * merge_, n_tokens, 1,
                                         "ds_merge");
            feat = op::mul(ctx, op::norm(ctx, feat, eps_), ds.norm_w, "ds_norm");
            feat = op::add(ctx, feat, ds.norm_b, "ds_norm_bias");
            feat = op::add(ctx, op::matmul(ctx, ds.fc1_w, feat, "ds_fc1"), ds.fc1_b, "ds_fc1_bias");
            feat = op::gelu_erf(ctx, feat, "ds_gelu");
            feat = op::add(ctx, op::matmul(ctx, ds.fc2_w, feat, "ds_fc2"), ds.fc2_b, "ds_fc2_bias");
            ds_feats.push_back(feat);
        }
    }

    Tensor x = op::mul(ctx, op::norm(ctx, cur, eps_), post_ln_w_, "post_ln");
    x = op::add(ctx, x, post_ln_b_, "post_ln_bias");
    Tensor main = op::reshape_3d(ctx, x, n_embd_ * merge_ * merge_, n_tokens, 1, "merge_main");
    main = op::add(ctx, op::matmul(ctx, mm0_w_, main, "mm0"), mm0_b_, "mm0_bias");
    main = op::gelu_erf(ctx, main, "mm0_gelu");
    main = op::add(ctx, op::matmul(ctx, mm2_w_, main, "mm2"), mm2_b_, "mm2_bias");

    Tensor out = main;
    for (const Tensor& feat : ds_feats) {
        out = op::concat(ctx, out, feat, "ds_concat");
    }
    return out;
}

channel::Status Qwen3VLVisionEncoder::encode_image(const uint8_t* rgb, int width, int height,
                                                   std::vector<float>* out, int* n_tokens,
                                                   int* grid_w, int* grid_h) {
    if (out == nullptr || n_tokens == nullptr || grid_w == nullptr || grid_h == nullptr) {
        return error(channel::StatusCode::InvalidArgument, "输出指针为空");
    }
    if (rgb == nullptr || width <= 0 || height <= 0) {
        return error(channel::StatusCode::InvalidArgument, "图片像素为空");
    }
    if (!weights_) {
        return error(channel::StatusCode::NotLoaded, "视觉编码器未加载");
    }

    RgbImage src;
    src.width = width;
    src.height = height;
    src.pixels.assign(rgb, rgb + static_cast<size_t>(width) * height * 3);

    int target_w = 0;
    int target_h = 0;
    target_size(src.width, src.height, patch_ * merge_, kMinPixels, kMaxPixels, &target_w,
                &target_h);

    RgbImage dst;
    if (target_w == src.width && target_h == src.height) {
        dst = std::move(src);
    } else {
        std::vector<int> bounds_h;
        std::vector<int> bounds_v;
        std::vector<int32_t> weights_h;
        std::vector<int32_t> weights_v;
        int ksize_h = 0;
        int ksize_v = 0;
        if (target_w != src.width) {
            ksize_h = precompute_weights(src.width, target_w, &bounds_h, &weights_h);
        }
        if (target_h != src.height) {
            ksize_v = precompute_weights(src.height, target_h, &bounds_v, &weights_v);
        }
        dst.width = target_w;
        dst.height = target_h;
        if (target_w != src.width && target_h != src.height) {
            const std::vector<uint8_t> tmp = resample_horizontal(
                src.pixels.data(), src.width, src.height, target_w, ksize_h, bounds_h, weights_h);
            dst.pixels = resample_vertical(tmp.data(), target_w, target_h, ksize_v, bounds_v,
                                           weights_v);
        } else if (target_w != src.width) {
            dst.pixels = resample_horizontal(src.pixels.data(), src.width, src.height, target_w,
                                             ksize_h, bounds_h, weights_h);
        } else {
            dst.pixels = resample_vertical(src.pixels.data(), src.width, target_h, ksize_v,
                                           bounds_v, weights_v);
        }
    }

    const int patches_x = dst.width / patch_;
    const int patches_y = dst.height / patch_;
    const int n_patch = patches_x * patches_y;
    const int gw = patches_x / merge_;
    const int gh = patches_y / merge_;
    const int n_tok = gw * gh;

    const size_t n_pixels = static_cast<size_t>(dst.width) * static_cast<size_t>(dst.height);
    std::vector<float> chw(n_pixels * 3);
    for (size_t p = 0; p < n_pixels; ++p) {
        for (int c = 0; c < 3; ++c) {
            chw[static_cast<size_t>(c) * n_pixels + p] =
                (static_cast<float>(dst.pixels[p * 3 + static_cast<size_t>(c)]) / 255.0f -
                 image_mean_[c]) /
                image_std_[c];
        }
    }

    // 位置表按 patch 网格插值（patch 顺序：x 快、y 慢）。
    const std::vector<float> pos_resized =
        resize_position(pos_table_, n_embd_, n_pos_side_, patches_x, patches_y);

    // patch 顺序按 2x2 block-major 重排：每个图像 token 的 4 个 patch 连续排列，
    // 视觉塔在重排后的序列上做全注意力，最后整段 reshape 成 4*n_embd 的 token 特征。
    std::vector<int32_t> order(static_cast<size_t>(n_patch));
    std::vector<int32_t> rope_pos(static_cast<size_t>(n_patch) * 4);
    for (int i = 0; i < n_tok; ++i) {
        const int by = i / gw;
        const int bx = i % gw;
        for (int sub = 0; sub < merge_ * merge_; ++sub) {
            const int dy = sub / merge_;
            const int dx = sub % merge_;
            const int patch_x = bx * merge_ + dx;
            const int patch_y = by * merge_ + dy;
            const int dst = i * merge_ * merge_ + sub;
            order[static_cast<size_t>(dst)] =
                static_cast<int32_t>(patch_x + patches_x * patch_y);
            rope_pos[static_cast<size_t>(dst)] = static_cast<int32_t>(patch_y);
            rope_pos[static_cast<size_t>(n_patch) + static_cast<size_t>(dst)] =
                static_cast<int32_t>(patch_x);
            rope_pos[static_cast<size_t>(2) * n_patch + static_cast<size_t>(dst)] =
                static_cast<int32_t>(patch_y);
            rope_pos[static_cast<size_t>(3) * n_patch + static_cast<size_t>(dst)] =
                static_cast<int32_t>(patch_x);
        }
    }

    const bool use_gpu = backend_name_ != "cpu";
    if (!use_gpu) {
        // CPU 路径逐层建图并复用同一块工作池。
        // 视觉塔上下文是线性分配的，逐层中间张量只增不减：27 层整图一起建图时
        // 内存池按 (层数 × patch 数) 线性膨胀（1536×1024 的图约 31 GiB），宿主
        // 提交内存吃紧时 sn_init 分配失败并触发 SN_ASSERT 直接闪退。逐层执行后
        // 池子只按单层规模申请，每层算完 reset 复用同一地址。
        // 实测 Qwen4 的 27 层 mmproj 每层每 patch 约 153 KiB，这里留 15% 余量，
        // 再统一加 25% 余量覆盖 patch 段、deepstack 与 merger 输出段。
        const size_t per_patch_layer = 176 * 1024;
        size_t work_bytes = 64ull << 20;
        work_bytes += chw.size() * sizeof(float);
        work_bytes += static_cast<size_t>(n_patch) * per_patch_layer;
        work_bytes += static_cast<size_t>(n_tok) *
                      static_cast<size_t>(feature_dim_ + n_embd_out_ + 8 * n_embd_) * sizeof(float);
        work_bytes += work_bytes / 4;

        Context ctx(work_bytes, false);
        auto inp_raw = ctx.create_3d(DType::F32, dst.width, dst.height, 3, "inp_raw");
        auto tok_order = ctx.create_1d(DType::I32, n_patch, "tok_order");
        auto pos_embd = ctx.create_2d(DType::F32, n_embd_, n_patch, "pos_embd");
        std::memcpy(inp_raw.data(), chw.data(), sizeof(float) * chw.size());
        std::memcpy(tok_order.data(), order.data(), sizeof(int32_t) * order.size());
        std::memcpy(pos_embd.data(), pos_resized.data(), sizeof(float) * pos_resized.size());

        const int n_embd_in = patch_ * patch_ * 3;
        const float attn_scale = 1.0f / std::sqrt(static_cast<float>(d_head_));
        const size_t head_row = static_cast<size_t>(d_head_) * sizeof(float);
        const size_t kv_row_offset = static_cast<size_t>(n_embd_) * sizeof(float);
        op::RopeMultiConfig rope;
        rope.n_dims = d_head_ / 2;
        rope.sections[0] = d_head_ / 4;
        rope.sections[1] = d_head_ / 4;
        rope.sections[2] = d_head_ / 4;
        rope.sections[3] = d_head_ / 4;
        rope.type = op::RopeType::Vision;
        rope.n_ctx_orig = 32768;
        rope.freq_base = 10000.0f;
        rope.beta_fast = 32.0f;
        rope.beta_slow = 1.0f;

        const size_t cur_elems = static_cast<size_t>(n_embd_) * static_cast<size_t>(n_patch);
        std::vector<float> cur_host(cur_elems);
        {
            // 第 0 段：patch 卷积（两路时间合并权重求和）→ 位置表 → 2x2 block-major 重排。
            Graph graph(ctx);
            auto kernel = ctx.create_3d(DType::F32, patch_, patch_, 3, "patch_kernel");
            Tensor patches = op::im2col(ctx, kernel, inp_raw, patch_, patch_, 0, 0, 1, 1, true,
                                        "im2col");
            patches = op::reshape_2d(ctx, patches, n_embd_in, n_patch, "patches");
            Tensor patch_w0 = op::reshape_2d(ctx, patch_w0_, n_embd_in, n_embd_, "patch_w0_mat");
            Tensor patch_w1 = op::reshape_2d(ctx, patch_w1_, n_embd_in, n_embd_, "patch_w1_mat");
            Tensor emb = op::add(ctx, op::matmul(ctx, patch_w0, patches, "patch_proj0"),
                                 op::matmul(ctx, patch_w1, patches, "patch_proj1"),
                                 "patch_proj_sum");
            emb = op::add(ctx, emb, patch_bias_, "patch_bias");
            emb = op::add(ctx, emb, pos_embd, "pos_embd_add");
            Tensor cur0 = op::get_rows(ctx, emb, tok_order, "merge_reorder");
            if (!graph.compute(cur0, threads_)) {
                return error(channel::StatusCode::Backend, "视觉前向计算失败");
            }
            std::memcpy(cur_host.data(), cur0.data(), sizeof(float) * cur_elems);
        }

        // deepstack 特征按 deepstack_ 顺序（层号升序）缓存，最后与主特征拼接。
        const size_t feat_elems = static_cast<size_t>(n_tok) * static_cast<size_t>(n_embd_out_);
        std::vector<std::vector<float>> ds_host;
        ds_host.reserve(deepstack_.size());

        for (int il = 0; il < n_layer_; ++il) {
            const Layer& layer = layers_[static_cast<size_t>(il)];
            const Deepstack* ds_hit = nullptr;
            for (const Deepstack& ds : deepstack_) {
                if (ds.layer == il) {
                    ds_hit = &ds;
                    break;
                }
            }
            ctx.reset();
            auto cur = ctx.create_2d(DType::F32, n_embd_, n_patch, "cur");
            auto rope_pos_t = ctx.create_1d(DType::I32, 4LL * n_patch, "positions");
            std::memcpy(cur.data(), cur_host.data(), sizeof(float) * cur_elems);
            std::memcpy(rope_pos_t.data(), rope_pos.data(), sizeof(int32_t) * rope_pos.size());

            Graph graph(ctx);
            Tensor x = op::mul(ctx, op::norm(ctx, cur, eps_), layer.ln1_w, "ln1");
            x = op::add(ctx, x, layer.ln1_b, "ln1_bias");
            Tensor qkv = op::add(ctx, op::matmul(ctx, layer.qkv_w, x, "qkv"), layer.qkv_b,
                                 "qkv_bias");
            const size_t nb2 = qkv.nb(1);
            Tensor q = op::view_3d(ctx, qkv, d_head_, n_head_, n_patch, head_row, nb2, 0, "q3");
            Tensor k = op::view_3d(ctx, qkv, d_head_, n_head_, n_patch, head_row, nb2,
                                   kv_row_offset, "k3");
            Tensor v = op::view_3d(ctx, qkv, d_head_, n_head_, n_patch, head_row, nb2,
                                   2 * kv_row_offset, "v3");
            q = op::rope_multi(ctx, q, rope_pos_t, rope, "q_rope");
            k = op::rope_multi(ctx, k, rope_pos_t, rope, "k_rope");
            Tensor qp = op::permute(ctx, q, 0, 2, 1, 3, "q_perm");
            Tensor kp = op::cast(ctx, op::permute(ctx, k, 0, 2, 1, 3, "k_perm"), DType::F16,
                                 "k_f16");
            Tensor vp = op::cast(ctx, op::permute(ctx, v, 0, 2, 1, 3, "v_perm"), DType::F16,
                                 "v_f16");
            Tensor attn = op::flash_attn_ext(ctx, qp, kp, vp, Tensor(), attn_scale, 0.0f, 0.0f,
                                             "attn");
            attn = op::reshape_2d(ctx, attn, n_embd_, n_patch, "attn2d");
            Tensor proj = op::add(ctx, op::matmul(ctx, layer.out_w, attn, "attn_out"),
                                  layer.out_b, "attn_out_bias");
            cur = op::add(ctx, cur, proj, "attn_residual");
            Tensor xn = op::mul(ctx, op::norm(ctx, cur, eps_), layer.ln2_w, "ln2");
            xn = op::add(ctx, xn, layer.ln2_b, "ln2_bias");
            Tensor up = op::add(ctx, op::matmul(ctx, layer.ffn_up_w, xn, "ffn_up"),
                                layer.ffn_up_b, "ffn_up_bias");
            Tensor act = op::gelu_erf(ctx, up, "ffn_gelu");
            Tensor down = op::add(ctx, op::matmul(ctx, layer.ffn_down_w, act, "ffn_down"),
                                  layer.ffn_down_b, "ffn_down_bias");
            cur = op::add(ctx, cur, down, "ffn_residual");

            Tensor ds_feat;
            if (ds_hit != nullptr) {
                Tensor feat = op::reshape_3d(ctx, cur, n_embd_ * merge_ * merge_, n_tok, 1,
                                             "ds_merge");
                feat = op::mul(ctx, op::norm(ctx, feat, eps_), ds_hit->norm_w, "ds_norm");
                feat = op::add(ctx, feat, ds_hit->norm_b, "ds_norm_bias");
                feat = op::add(ctx, op::matmul(ctx, ds_hit->fc1_w, feat, "ds_fc1"),
                               ds_hit->fc1_b, "ds_fc1_bias");
                feat = op::gelu_erf(ctx, feat, "ds_gelu");
                feat = op::add(ctx, op::matmul(ctx, ds_hit->fc2_w, feat, "ds_fc2"),
                               ds_hit->fc2_b, "ds_fc2_bias");
                ds_feat = feat;
            }
            std::vector<Tensor> outputs{cur};
            if (ds_hit != nullptr) {
                outputs.push_back(ds_feat);
            }
            if (!graph.compute(outputs, threads_)) {
                return error(channel::StatusCode::Backend, "视觉前向计算失败");
            }
            std::memcpy(cur_host.data(), cur.data(), sizeof(float) * cur_elems);
            if (ds_hit != nullptr) {
                std::vector<float> feat_host(feat_elems);
                std::memcpy(feat_host.data(), ds_feat.data(), sizeof(float) * feat_elems);
                ds_host.push_back(std::move(feat_host));
            }
        }

        ctx.reset();
        auto cur = ctx.create_2d(DType::F32, n_embd_, n_patch, "cur");
        std::memcpy(cur.data(), cur_host.data(), sizeof(float) * cur_elems);
        Graph graph(ctx);
        Tensor x = op::mul(ctx, op::norm(ctx, cur, eps_), post_ln_w_, "post_ln");
        x = op::add(ctx, x, post_ln_b_, "post_ln_bias");
        Tensor main = op::reshape_3d(ctx, x, n_embd_ * merge_ * merge_, n_tok, 1, "merge_main");
        main = op::add(ctx, op::matmul(ctx, mm0_w_, main, "mm0"), mm0_b_, "mm0_bias");
        main = op::gelu_erf(ctx, main, "mm0_gelu");
        main = op::add(ctx, op::matmul(ctx, mm2_w_, main, "mm2"), mm2_b_, "mm2_bias");
        if (!graph.compute(main, threads_)) {
            return error(channel::StatusCode::Backend, "视觉前向计算失败");
        }
        out->resize(static_cast<size_t>(feature_dim_) * static_cast<size_t>(n_tok));
        if (ds_host.empty()) {
            std::memcpy(out->data(), main.data(), sizeof(float) * out->size());
        } else {
            // 与原先沿 ne0 concat 的内存布局一致：每个 token 依次 [main, ds0, ds1, ...]。
            const size_t main_elems = static_cast<size_t>(n_embd_out_);
            const float* main_ptr = main.data_as<float>();
            for (int t = 0; t < n_tok; ++t) {
                float* base = out->data() + static_cast<size_t>(t) * feature_dim_;
                std::memcpy(base, main_ptr + static_cast<size_t>(t) * main_elems,
                            main_elems * sizeof(float));
                for (size_t k = 0; k < ds_host.size(); ++k) {
                    std::memcpy(base + (1 + k) * main_elems,
                                ds_host[k].data() + static_cast<size_t>(t) * main_elems,
                                main_elems * sizeof(float));
                }
            }
        }
        *n_tokens = n_tok;
        *grid_w = gw;
        *grid_h = gh;
        return channel::Status::success();
    }

    // GPU 路径：整图建图，显存由调度器按张量生命周期分配。
    Context ctx(64ull << 20, true);
    auto inp_raw = ctx.create_3d(DType::F32, dst.width, dst.height, 3, "inp_raw");
    auto tok_order = ctx.create_1d(DType::I32, n_patch, "tok_order");
    auto pos_embd = ctx.create_2d(DType::F32, n_embd_, n_patch, "pos_embd");
    auto rope = ctx.create_1d(DType::I32, 4LL * n_patch, "positions");

    Graph graph(ctx);
    Tensor last = build_graph(ctx, inp_raw, tok_order, pos_embd, rope, n_patch, n_tok);
    std::vector<Tensor> outputs{last};
    out->resize(static_cast<size_t>(feature_dim_) * static_cast<size_t>(n_tok));

    if (!graph.build(outputs)) {
        return error(channel::StatusCode::Backend, "视觉图构建失败");
    }
    sched_->reset();
    if (!sched_->alloc(graph.raw())) {
        return error(channel::StatusCode::Backend, "视觉图分配失败");
    }
    inp_raw.upload(chw.data(), 0, sizeof(float) * chw.size());
    tok_order.upload(order.data(), 0, sizeof(int32_t) * order.size());
    pos_embd.upload(pos_resized.data(), 0, sizeof(float) * pos_resized.size());
    rope.upload(rope_pos.data(), 0, sizeof(int32_t) * rope_pos.size());
    if (!sched_->compute(graph.raw())) {
        return error(channel::StatusCode::Backend, "视觉前向计算失败");
    }
    last.download(out->data(), 0, sizeof(float) * out->size());

    *n_tokens = n_tok;
    *grid_w = gw;
    *grid_h = gh;
    return channel::Status::success();
}

} // namespace selenode::model
