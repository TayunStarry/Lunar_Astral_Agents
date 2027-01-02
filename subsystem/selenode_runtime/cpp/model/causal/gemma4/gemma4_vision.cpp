#include "model/gemma4_vision.h"

#include "foundation/gguf_file.h"
#include "foundation/graph.h"
#include "operator/ops.h"
#include "model/runtime_types.h"

#include <algorithm>
#include <cmath>
#include <cstdio>
#include <cstdlib>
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
constexpr int kMinImageTokens = 70;
constexpr int kMaxImageTokens = 1120;
constexpr int kGemma4VPatch = 16;
constexpr int kGemma4VPool = 3;
constexpr int kGemma4VMaxSoftTokens = 280;
constexpr int kGemma4VMaxPatches = kGemma4VMaxSoftTokens * kGemma4VPool * kGemma4VPool;
constexpr int kTowerGraphNodes = 4096;
constexpr double kGemma4VPi = 3.14159265358979323846;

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

// gemma4v（E4B/E2B）的分辨率规则：围绕 280 个 soft token（=2520 个 16x16 patch）等比缩放，
// 宽高向 48 像素（pooling 3 x patch 16）取整，与 HF Gemma4ImageProcessor 保持一致。
void gemma4v_target_size(int src_w, int src_h, int* out_w, int* out_h) {
    const double target_px = static_cast<double>(kGemma4VMaxPatches) *
                             static_cast<double>(kGemma4VPatch * kGemma4VPatch);
    const double total = static_cast<double>(src_w) * static_cast<double>(src_h);
    const double factor = std::sqrt(target_px / total);
    const int side_mult = kGemma4VPool * kGemma4VPatch;
    const int max_side = kGemma4VMaxSoftTokens * side_mult;
    int target_h = static_cast<int>(std::floor(factor * src_h / side_mult)) * side_mult;
    int target_w = static_cast<int>(std::floor(factor * src_w / side_mult)) * side_mult;
    // 极端长宽比下某一侧可能向下取整到 0，按 HF 规则用像素比补齐短边。
    if (target_h == 0 && target_w == 0) {
        target_h = side_mult;
        target_w = side_mult;
    } else if (target_h == 0) {
        target_h = side_mult;
        target_w = std::max(side_mult,
                            std::min(max_side,
                                     static_cast<int>(static_cast<double>(src_w) / src_h) *
                                         side_mult));
    } else if (target_w == 0) {
        target_w = side_mult;
        target_h = std::max(side_mult,
                            std::min(max_side,
                                     static_cast<int>(static_cast<double>(src_h) / src_w) *
                                         side_mult));
    }
    if (static_cast<int64_t>(target_w) * target_h > kGemma4VMaxPatches * kGemma4VPatch * kGemma4VPatch) {
        target_w = side_mult;
        target_h = side_mult;
    }
    *out_w = target_w;
    *out_h = target_h;
}

// 等比缩放到 patch 整数倍，并收敛到 70~1120 个 patch（mtmd 的 smart_resize）。
void target_size(int src_w, int src_h, int align, int min_pixels, int max_pixels, int* out_w,
                 int* out_h) {
    const auto round_by = [align](double v) {
        return static_cast<int>(std::round(v / align)) * align;
    };
    const auto ceil_by = [align](double v) {
        return static_cast<int>(std::ceil(v / align)) * align;
    };
    const auto floor_by = [align](double v) {
        return static_cast<int>(std::floor(v / align)) * align;
    };
    int w = std::max(align, round_by(src_w));
    int h = std::max(align, round_by(src_h));
    if (static_cast<int64_t>(h) * w > max_pixels) {
        const double beta = std::sqrt(static_cast<double>(src_h) * src_w / max_pixels);
        h = std::max(align, floor_by(src_h / beta));
        w = std::max(align, floor_by(src_w / beta));
    } else if (static_cast<int64_t>(h) * w < min_pixels) {
        const double beta = std::sqrt(static_cast<double>(min_pixels) /
                                      (static_cast<double>(src_h) * src_w));
        h = ceil_by(src_h * beta);
        w = ceil_by(src_w * beta);
    }
    *out_w = w;
    *out_h = h;
}

} // namespace

Gemma4VisionEncoder::Gemma4VisionEncoder() = default;

Gemma4VisionEncoder::~Gemma4VisionEncoder() { unload(); }

void Gemma4VisionEncoder::unload() {
    sched_.reset();
    patch_embd_ = Tensor();
    patch_bias_ = Tensor();
    norm1_w_ = Tensor();
    norm1_b_ = Tensor();
    norm2_w_ = Tensor();
    norm2_b_ = Tensor();
    norm3_w_ = Tensor();
    norm3_b_ = Tensor();
    pos_embd_ = Tensor();
    mm_input_proj_ = Tensor();
    tv_layers_.clear();
    is_gemma4v_ = false;
    n_embd_ = 0;
    tv_n_layer_ = 0;
    tv_n_head_ = 0;
    tv_n_ff_ = 0;
    tv_head_dim_ = 0;
    weights_buf_ = Buffer();
    weights_.reset();
    gpu_.reset();
    cpu_.reset();
    backend_name_ = "cpu";
    n_embd_in_ = 0;
    n_embd_out_ = 0;
    max_pos_ = 0;
}

channel::Status Gemma4VisionEncoder::load(const std::string& mmproj_path,
                                          const std::string& backend, int threads) {
    unload();

    std::string open_error;
    auto file = GgufFile::open(mmproj_path, &open_error);
    if (!file) {
        return error(channel::StatusCode::InvalidArgument, open_error);
    }
    if (file->kv_str("general.architecture") != "clip") {
        return error(channel::StatusCode::Unsupported, "mmproj 不是 clip 架构");
    }
    const std::string proj = file->kv_str("clip.vision.projector_type");
    if (proj == "gemma4v") {
        return load_gemma4v(*file, backend, threads);
    }
    if (proj != "gemma4uv") {
        return error(channel::StatusCode::Unsupported, "不支持的视觉投影类型: " + proj);
    }
    const int base_patch = static_cast<int>(file->kv_u32("clip.vision.patch_size", 16));
    const int scale_factor =
        static_cast<int>(file->kv_u32("clip.vision.projector.scale_factor", 3));
    patch_ = base_patch * scale_factor;  // gemma4uv：3x3 子块在卷积层直接合并
    n_embd_out_ = static_cast<int>(file->kv_u32("clip.vision.projection_dim", 0));
    eps_rms_ = file->kv_f32("clip.vision.attention.layer_norm_epsilon", 1e-6f);
    threads_ = threads;

    const auto read_rgb = [&](const char* key, float* out) {
        if (file->arr_n(key) != 3 || file->arr_type(key) != GGUF_TYPE_FLOAT32) {
            return false;
        }
        const auto* data = static_cast<const float*>(file->arr_data(key));
        for (int i = 0; i < 3; ++i) {
            out[i] = data[i];
        }
        return true;
    };
    if (!read_rgb("clip.vision.image_mean", image_mean_)) {
        image_mean_[0] = image_mean_[1] = image_mean_[2] = 0.0f;
    }
    if (!read_rgb("clip.vision.image_std", image_std_)) {
        image_std_[0] = image_std_[1] = image_std_[2] = 1.0f;
    }

    const GgufFile::TensorInfo* pe = file->find_tensor("v.patch_embd.weight");
    if (pe == nullptr) {
        return error(channel::StatusCode::Internal, "mmproj 缺少 v.patch_embd.weight");
    }
    n_embd_in_ = static_cast<int>(pe->ne[0]);
    const GgufFile::TensorInfo* pos = file->find_tensor("v.position_embd.weight");
    if (pos == nullptr) {
        return error(channel::StatusCode::Internal, "mmproj 缺少 v.position_embd.weight");
    }
    max_pos_ = static_cast<int>(pos->ne[1]);
    if (n_embd_out_ <= 0 || n_embd_in_ <= 0 || max_pos_ <= 0) {
        return error(channel::StatusCode::Internal, "mmproj 超参数不完整");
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

    patch_embd_ = bind("v.patch_embd.weight");
    patch_bias_ = bind("v.patch_embd.bias");
    norm1_w_ = bind("v.patch_norm.1.weight");
    norm1_b_ = bind("v.patch_norm.1.bias");
    norm2_w_ = bind("v.patch_norm.2.weight");
    norm2_b_ = bind("v.patch_norm.2.bias");
    norm3_w_ = bind("v.patch_norm.3.weight");
    norm3_b_ = bind("v.patch_norm.3.bias");
    pos_embd_ = bind("v.position_embd.weight");
    mm_input_proj_ = bind("mm.input_projection.weight");
    if (!bad_type.empty()) {
        return error(channel::StatusCode::Unsupported, bad_type);
    }
    if (!missing.empty()) {
        return error(channel::StatusCode::Internal, "mmproj 缺少张量: " + missing);
    }

    if (on_gpu) {
        weights_buf_ = gpu_.alloc_tensors(*weights_);
        if (!weights_buf_.valid()) {
            return error(channel::StatusCode::Backend, "视觉权重显存分配失败");
        }
        weights_buf_.set_usage(SN_BACKEND_BUFFER_USAGE_WEIGHTS);
        for (const PendingUpload& item : pending) {
            Tensor(item.tensor).upload(item.data, 0, item.size);
        }

        // 按最大 token 数（32x32=1024 patch）预留计算缓冲。
        const int side = patch_ * 32;
        const int n_patches = (side / patch_) * (side / patch_);
        Context measure(64ull << 20, true);
        Graph measure_graph(measure);
        auto inp = measure.create_3d(DType::F32, side, side, 3, "inp_raw");
        auto px = measure.create_1d(DType::I32, n_patches, "pos_x");
        auto py = measure.create_1d(DType::I32, n_patches, "pos_y");
        Tensor last = build_projector(measure, inp, px, py, n_patches);
        std::vector<Tensor> outputs{last};
        if (!measure_graph.build(outputs) || !sched_->reserve(measure_graph.raw())) {
            return error(channel::StatusCode::Backend, "视觉计算缓冲预留失败");
        }
    }
    return channel::Status::success();
}

Tensor Gemma4VisionEncoder::build_projector(Context& ctx, const Tensor& inp_raw,
                                            const Tensor& pos_x, const Tensor& pos_y,
                                            int n_patches) {
    auto kernel = ctx.create_3d(DType::F32, patch_, patch_, 3, "patch_kernel");
    Tensor cur = op::im2col(ctx, kernel, inp_raw, patch_, patch_, 0, 0, 1, 1, true, "im2col");
    cur = op::reshape_2d(ctx, cur, n_embd_in_, n_patches, "patches");

    cur = op::mul(ctx, op::norm(ctx, cur, eps_norm_), norm1_w_, "patch_norm1");
    cur = op::add(ctx, cur, norm1_b_, "patch_norm1_bias");
    cur = op::matmul(ctx, patch_embd_, cur, "patch_proj");
    cur = op::add(ctx, cur, patch_bias_, "patch_bias");
    cur = op::mul(ctx, op::norm(ctx, cur, eps_norm_), norm2_w_, "patch_norm2");
    cur = op::add(ctx, cur, norm2_b_, "patch_norm2_bias");

    const size_t nb1 = pos_embd_.nb(1);
    Tensor tbl_x = op::view_2d(ctx, pos_embd_, n_embd_out_, max_pos_, nb1, 0, "pos_table_x");
    Tensor tbl_y = op::view_2d(ctx, pos_embd_, n_embd_out_, max_pos_, nb1,
                               static_cast<size_t>(max_pos_) * nb1, "pos_table_y");
    cur = op::add(ctx, cur, op::get_rows(ctx, tbl_x, pos_x, "pos_emb_x"), "pos_add_x");
    cur = op::add(ctx, cur, op::get_rows(ctx, tbl_y, pos_y, "pos_emb_y"), "pos_add_y");
    cur = op::mul(ctx, op::norm(ctx, cur, eps_norm_), norm3_w_, "pos_norm");
    cur = op::add(ctx, cur, norm3_b_, "pos_norm_bias");

    cur = op::rms_norm(ctx, cur, eps_rms_, "mm_rms");
    return op::matmul(ctx, mm_input_proj_, cur, "mm_proj");
}

channel::Status Gemma4VisionEncoder::encode(const std::vector<float>& image_chw, int width,
                                            int height, std::vector<float>* out) {
    if (is_gemma4v_) {
        int n_tokens = 0;
        return encode_gemma4v(image_chw, width, height, out, &n_tokens);
    }
    if (out == nullptr) {
        return error(channel::StatusCode::InvalidArgument, "输出指针为空");
    }
    if (width <= 0 || height <= 0 || width % patch_ != 0 || height % patch_ != 0) {
        return error(channel::StatusCode::InvalidArgument, "图像宽高必须是 patch 的整数倍");
    }
    const size_t need = static_cast<size_t>(width) * static_cast<size_t>(height) * 3;
    if (image_chw.size() != need) {
        return error(channel::StatusCode::InvalidArgument, "图像数据尺寸与宽高不匹配");
    }
    if (!weights_) {
        return error(channel::StatusCode::NotLoaded, "视觉编码器未加载");
    }

    const int n_patches_w = width / patch_;
    const int n_patches = n_patches_w * (height / patch_);
    const bool use_gpu = backend_name_ != "cpu";

    size_t work_bytes = 64ull << 20;
    work_bytes += need * sizeof(float);
    work_bytes += static_cast<size_t>(n_embd_in_) * static_cast<size_t>(n_patches) * sizeof(float);
    work_bytes += static_cast<size_t>(n_embd_out_) * static_cast<size_t>(n_patches) * sizeof(float) * 8;
    // 投影图节点与临时张量随 patch 数增长，1120 patch 的 CPU 批次会接近上限，
    // 留 50% 余量避免 sn 上下文池耗尽。
    work_bytes += work_bytes / 2;
    if (use_gpu) {
        work_bytes = 64ull << 20;
    }
    Context ctx(work_bytes, use_gpu);
    auto inp_raw = ctx.create_3d(DType::F32, width, height, 3, "inp_raw");
    auto pos_x = ctx.create_1d(DType::I32, n_patches, "pos_x");
    auto pos_y = ctx.create_1d(DType::I32, n_patches, "pos_y");
    std::vector<int32_t> px(static_cast<size_t>(n_patches));
    std::vector<int32_t> py(static_cast<size_t>(n_patches));
    for (int i = 0; i < n_patches; ++i) {
        px[static_cast<size_t>(i)] = i % n_patches_w;
        py[static_cast<size_t>(i)] = i / n_patches_w;
    }
    if (!use_gpu) {
        std::memcpy(inp_raw.data(), image_chw.data(), sizeof(float) * need);
        std::memcpy(pos_x.data(), px.data(), sizeof(int32_t) * px.size());
        std::memcpy(pos_y.data(), py.data(), sizeof(int32_t) * py.size());
    }

    Graph graph(ctx);
    Tensor last = build_projector(ctx, inp_raw, pos_x, pos_y, n_patches);
    std::vector<Tensor> outputs{last};
    out->resize(static_cast<size_t>(n_embd_out_) * static_cast<size_t>(n_patches));

    if (!use_gpu) {
        if (!graph.compute(outputs, threads_)) {
            return error(channel::StatusCode::Backend, "视觉前向计算失败");
        }
        std::memcpy(out->data(), last.data(), sizeof(float) * out->size());
        return channel::Status::success();
    }

    if (!graph.build(outputs)) {
        return error(channel::StatusCode::Backend, "视觉图构建失败");
    }
    sched_->reset();
    if (!sched_->alloc(graph.raw())) {
        return error(channel::StatusCode::Backend, "视觉图分配失败");
    }
    inp_raw.upload(image_chw.data(), 0, sizeof(float) * need);
    pos_x.upload(px.data(), 0, sizeof(int32_t) * px.size());
    pos_y.upload(py.data(), 0, sizeof(int32_t) * py.size());
    if (!sched_->compute(graph.raw())) {
        return error(channel::StatusCode::Backend, "视觉前向计算失败");
    }
    last.download(out->data(), 0, sizeof(float) * out->size());
    return channel::Status::success();
}

channel::Status Gemma4VisionEncoder::encode_image(const uint8_t* rgb, int width, int height,
                                                  std::vector<float>* out, int* n_tokens) {
    if (is_gemma4v_) {
        return encode_image_gemma4v(rgb, width, height, out, n_tokens);
    }
    if (out == nullptr || n_tokens == nullptr) {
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

    const int patch_area = patch_ * patch_;
    int target_w = 0;
    int target_h = 0;
    target_size(src.width, src.height, patch_, kMinImageTokens * patch_area,
                kMaxImageTokens * patch_area, &target_w, &target_h);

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
            dst.pixels =
                resample_vertical(src.pixels.data(), src.width, target_h, ksize_v, bounds_v,
                                  weights_v);
        }
    }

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

    const channel::Status st = encode(chw, dst.width, dst.height, out);
    if (!st.ok()) {
        return st;
    }
    *n_tokens = static_cast<int>(n_pixels / static_cast<size_t>(patch_area));
    return channel::Status::success();
}

// ---------------------------------------------------------------------------
// gemma4v（E4B/E2B）：16 层双向视觉 Transformer + 3x3 平均池化 + 线性投影
// ---------------------------------------------------------------------------

channel::Status Gemma4VisionEncoder::load_gemma4v(const GgufFile& file, const std::string& backend,
                                                  int threads) {
    is_gemma4v_ = true;
    patch_ = kGemma4VPatch;
    n_embd_ = static_cast<int>(file.kv_u32("clip.vision.embedding_length", 0));
    tv_n_layer_ = static_cast<int>(file.kv_u32("clip.vision.block_count", 0));
    tv_n_head_ = static_cast<int>(file.kv_u32("clip.vision.attention.head_count", 0));
    tv_n_ff_ = static_cast<int>(file.kv_u32("clip.vision.feed_forward_length", 0));
    n_embd_out_ = static_cast<int>(file.kv_u32("clip.vision.projection_dim", 0));
    eps_rms_ = file.kv_f32("clip.vision.attention.layer_norm_epsilon", 1e-6f);
    threads_ = threads;
    if (n_embd_ <= 0 || tv_n_layer_ <= 0 || tv_n_head_ <= 0 || tv_n_ff_ <= 0 ||
        n_embd_out_ <= 0 || n_embd_ % tv_n_head_ != 0) {
        return error(channel::StatusCode::Internal, "gemma4v mmproj 超参数不完整");
    }
    tv_head_dim_ = n_embd_ / tv_n_head_;
    if (tv_head_dim_ % 4 != 0) {
        return error(channel::StatusCode::Internal, "gemma4v 头维度必须能被 4 整除");
    }
    n_embd_in_ = kGemma4VPatch * kGemma4VPatch * 3;

    const auto read_rgb = [&](const char* key, float* out) {
        if (file.arr_n(key) != 3 || file.arr_type(key) != GGUF_TYPE_FLOAT32) {
            return false;
        }
        const auto* data = static_cast<const float*>(file.arr_data(key));
        for (int i = 0; i < 3; ++i) {
            out[i] = data[i];
        }
        return true;
    };
    if (!read_rgb("clip.vision.image_mean", image_mean_)) {
        image_mean_[0] = image_mean_[1] = image_mean_[2] = 0.0f;
    }
    if (!read_rgb("clip.vision.image_std", image_std_)) {
        image_std_[0] = image_std_[1] = image_std_[2] = 1.0f;
    }

    const GgufFile::TensorInfo* pe = file.find_tensor("v.patch_embd.weight");
    if (pe == nullptr || pe->n_dims != 4 || static_cast<int>(pe->ne[0]) != patch_ ||
        static_cast<int>(pe->ne[1]) != patch_ || static_cast<int>(pe->ne[2]) != 3 ||
        static_cast<int>(pe->ne[3]) != n_embd_) {
        return error(channel::StatusCode::Internal, "gemma4v 的 v.patch_embd.weight 形状不匹配");
    }
    const GgufFile::TensorInfo* pos = file.find_tensor("v.position_embd.weight");
    if (pos == nullptr || pos->n_dims != 3 || static_cast<int>(pos->ne[0]) != n_embd_ ||
        static_cast<int>(pos->ne[2]) != 2) {
        return error(channel::StatusCode::Internal, "gemma4v 的 v.position_embd.weight 形状不匹配");
    }
    max_pos_ = static_cast<int>(pos->ne[1]);
    const GgufFile::TensorInfo* mmp = file.find_tensor("mm.input_projection.weight");
    if (mmp == nullptr || mmp->n_dims != 2 || static_cast<int>(mmp->ne[0]) != n_embd_ ||
        static_cast<int>(mmp->ne[1]) != n_embd_out_) {
        return error(channel::StatusCode::Internal,
                     "gemma4v 的 mm.input_projection.weight 形状不匹配");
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
    for (const auto& info : file.tensors()) {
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
        const GgufFile::TensorInfo* info = file.find_tensor(name);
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
            pending.push_back({t.raw(), file.tensor_data(*info), info->size});
        } else {
            std::memcpy(t.data(), file.tensor_data(*info), info->size);
        }
        return t;
    };

    patch_embd_ = bind("v.patch_embd.weight");
    pos_embd_ = bind("v.position_embd.weight");
    mm_input_proj_ = bind("mm.input_projection.weight");
    tv_layers_.resize(static_cast<size_t>(tv_n_layer_));
    for (int i = 0; i < tv_n_layer_ && missing.empty() && bad_type.empty(); ++i) {
        TVLayer& layer = tv_layers_[static_cast<size_t>(i)];
        char prefix[32];
        std::snprintf(prefix, sizeof(prefix), "v.blk.%d.", i);
        const auto name = [&prefix](const char* suffix) {
            return std::string(prefix) + suffix;
        };
        layer.ln1 = bind(name("ln1.weight"));
        layer.ln2 = bind(name("ln2.weight"));
        layer.attn_q = bind(name("attn_q.weight"));
        layer.attn_k = bind(name("attn_k.weight"));
        layer.attn_v = bind(name("attn_v.weight"));
        layer.attn_out = bind(name("attn_out.weight"));
        layer.attn_q_norm = bind(name("attn_q_norm.weight"));
        layer.attn_k_norm = bind(name("attn_k_norm.weight"));
        layer.attn_post_norm = bind(name("attn_post_norm.weight"));
        layer.ffn_post_norm = bind(name("ffn_post_norm.weight"));
        layer.ffn_gate = bind(name("ffn_gate.weight"));
        layer.ffn_up = bind(name("ffn_up.weight"));
        layer.ffn_down = bind(name("ffn_down.weight"));
    }
    if (!bad_type.empty()) {
        return error(channel::StatusCode::Unsupported, bad_type);
    }
    if (!missing.empty()) {
        return error(channel::StatusCode::Internal, "mmproj 缺少张量: " + missing);
    }

    if (on_gpu) {
        weights_buf_ = gpu_.alloc_tensors(*weights_);
        if (!weights_buf_.valid()) {
            return error(channel::StatusCode::Backend, "视觉权重显存分配失败");
        }
        weights_buf_.set_usage(SN_BACKEND_BUFFER_USAGE_WEIGHTS);
        for (const PendingUpload& item : pending) {
            Tensor(item.tensor).upload(item.data, 0, item.size);
        }
        // 按 280 个 soft token（60x42=2520 patch，均为 3 的倍数）预留视觉塔计算缓冲。
        const int gw = 60;
        const int gh = 42;
        const int n_patches = gw * gh;
        const int n_tokens = (gw / kGemma4VPool) * (gh / kGemma4VPool);
        Context measure(64ull << 20, true);
        Graph measure_graph(measure, kTowerGraphNodes);
        TVInputs mi = create_tv_inputs(measure, gw * patch_, gh * patch_, n_patches, n_tokens);
        Tensor last = build_gemma4v_graph(measure, mi, n_patches, n_tokens);
        std::vector<Tensor> outputs{last};
        if (!measure_graph.build(outputs) || !sched_->reserve(measure_graph.raw())) {
            return error(channel::StatusCode::Backend, "视觉计算缓冲预留失败");
        }
    }
    return channel::Status::success();
}

Gemma4VisionEncoder::TVInputs Gemma4VisionEncoder::create_tv_inputs(Context& ctx, int width,
                                                                     int height, int n_patches,
                                                                     int n_tokens) {
    TVInputs in;
    const int rope_half = tv_head_dim_ / 4;
    const int M = tv_n_head_ * n_patches;
    in.inp_raw = ctx.create_3d(DType::F32, width, height, 3, "inp_raw");
    in.pos_x = ctx.create_1d(DType::I32, n_patches, "pos_x");
    in.pos_y = ctx.create_1d(DType::I32, n_patches, "pos_y");
    in.cos_x = ctx.create_2d(DType::F32, rope_half, M, "cos_x");
    in.sin_x = ctx.create_2d(DType::F32, rope_half, M, "sin_x");
    in.cos_y = ctx.create_2d(DType::F32, rope_half, M, "cos_y");
    in.sin_y = ctx.create_2d(DType::F32, rope_half, M, "sin_y");
    in.pool_ids.reserve(static_cast<size_t>(kGemma4VPool * kGemma4VPool));
    for (int k = 0; k < kGemma4VPool * kGemma4VPool; ++k) {
        in.pool_ids.push_back(ctx.create_1d(DType::I32, n_tokens, "pool_id"));
    }
    return in;
}

Tensor Gemma4VisionEncoder::build_tv_patch(Context& ctx, const Tensor& inp_raw,
                                           const Tensor& pos_x, const Tensor& pos_y,
                                           int n_patches) {
    auto kernel = ctx.create_3d(DType::F32, patch_, patch_, 3, "patch_kernel");
    Tensor patches = op::im2col(ctx, kernel, inp_raw, patch_, patch_, 0, 0, 1, 1, true, "im2col");
    patches = op::reshape_2d(ctx, patches, n_embd_in_, n_patches, "patches");
    Tensor patch_w = op::reshape_2d(ctx, patch_embd_, n_embd_in_, n_embd_, "patch_w_mat");
    Tensor cur = op::matmul(ctx, patch_w, patches, "patch_proj");
    const size_t nb1 = pos_embd_.nb(1);
    Tensor tbl_x = op::view_2d(ctx, pos_embd_, n_embd_, max_pos_, nb1, 0, "tv_pos_x");
    Tensor tbl_y = op::view_2d(ctx, pos_embd_, n_embd_, max_pos_, nb1,
                               static_cast<size_t>(max_pos_) * nb1, "tv_pos_y");
    cur = op::add(ctx, cur, op::get_rows(ctx, tbl_x, pos_x, "pos_emb_x"), "pos_add_x");
    cur = op::add(ctx, cur, op::get_rows(ctx, tbl_y, pos_y, "pos_emb_y"), "pos_add_y");
    return cur;
}

Tensor Gemma4VisionEncoder::apply_tv_rope(Context& ctx, const Tensor& x, const Tensor& cos_x,
                                          const Tensor& sin_x, const Tensor& cos_y,
                                          const Tensor& sin_y, int n_patches) {
    const int half = tv_head_dim_ / 4;
    const int M = tv_n_head_ * n_patches;
    const size_t nb1 = x.nb(1);
    const size_t es = sizeof(float);
    Tensor x0 = op::view_2d(ctx, x, half, M, nb1, 0, "x0");
    Tensor x1 = op::view_2d(ctx, x, half, M, nb1, static_cast<size_t>(half) * es, "x1");
    Tensor x2 = op::view_2d(ctx, x, half, M, nb1, static_cast<size_t>(2 * half) * es, "x2");
    Tensor x3 = op::view_2d(ctx, x, half, M, nb1, static_cast<size_t>(3 * half) * es, "x3");
    Tensor y0 = op::add(ctx, op::mul(ctx, x0, cos_x, "x0c"),
                        op::mul(ctx, op::scale(ctx, x1, -1.0f, "nx1"), sin_x, "nx1s"), "y0");
    Tensor y1 = op::add(ctx, op::mul(ctx, x1, cos_x, "x1c"),
                        op::mul(ctx, x0, sin_x, "x0s"), "y1");
    Tensor y2 = op::add(ctx, op::mul(ctx, x2, cos_y, "x2c"),
                        op::mul(ctx, op::scale(ctx, x3, -1.0f, "nx3"), sin_y, "nx3s"), "y2");
    Tensor y3 = op::add(ctx, op::mul(ctx, x3, cos_y, "x3c"),
                        op::mul(ctx, x2, sin_y, "x2s"), "y3");
    Tensor y01 = op::concat(ctx, y0, y1, "y01");
    Tensor y23 = op::concat(ctx, y2, y3, "y23");
    Tensor y = op::concat(ctx, y01, y23, "y");
    return op::reshape_3d(ctx, y, tv_head_dim_, tv_n_head_, n_patches, "rope_out");
}

Tensor Gemma4VisionEncoder::build_tv_layer(Context& ctx, const Tensor& cur, const Tensor& cos_x,
                                           const Tensor& sin_x, const Tensor& cos_y,
                                           const Tensor& sin_y, const TVLayer& layer,
                                           int n_patches) {
    Tensor xn = op::mul(ctx, op::rms_norm(ctx, cur, eps_rms_), layer.ln1, "ln1");
    Tensor q = op::matmul(ctx, layer.attn_q, xn, "attn_q");
    Tensor k = op::matmul(ctx, layer.attn_k, xn, "attn_k");
    Tensor v = op::matmul(ctx, layer.attn_v, xn, "attn_v");

    const size_t head_row = static_cast<size_t>(tv_head_dim_) * sizeof(float);
    const size_t qkv_row = static_cast<size_t>(n_embd_) * sizeof(float);
    Tensor q3 = op::view_3d(ctx, q, tv_head_dim_, tv_n_head_, n_patches, head_row, qkv_row, 0, "q3");
    Tensor k3 = op::view_3d(ctx, k, tv_head_dim_, tv_n_head_, n_patches, head_row, qkv_row, 0, "k3");
    Tensor v3 = op::view_3d(ctx, v, tv_head_dim_, tv_n_head_, n_patches, head_row, qkv_row, 0, "v3");
    q3 = op::mul(ctx, op::rms_norm(ctx, q3, eps_rms_), layer.attn_q_norm, "q_norm");
    k3 = op::mul(ctx, op::rms_norm(ctx, k3, eps_rms_), layer.attn_k_norm, "k_norm");
    v3 = op::rms_norm(ctx, v3, eps_rms_, "v_norm");
    q3 = apply_tv_rope(ctx, q3, cos_x, sin_x, cos_y, sin_y, n_patches);
    k3 = apply_tv_rope(ctx, k3, cos_x, sin_x, cos_y, sin_y, n_patches);

    Tensor qp = op::permute(ctx, q3, 0, 2, 1, 3, "q_perm");
    Tensor kp = op::cast(ctx, op::permute(ctx, k3, 0, 2, 1, 3, "k_perm"), DType::F16, "k_f16");
    Tensor vp = op::cast(ctx, op::permute(ctx, v3, 0, 2, 1, 3, "v_perm"), DType::F16, "v_f16");
    Tensor attn = op::flash_attn_ext(ctx, qp, kp, vp, Tensor(), 1.0f, 0.0f, 0.0f, "attn");
    attn = op::reshape_2d(ctx, attn, n_embd_, n_patches, "attn2d");
    Tensor proj = op::matmul(ctx, layer.attn_out, attn, "attn_out");
    proj = op::mul(ctx, op::rms_norm(ctx, proj, eps_rms_), layer.attn_post_norm, "attn_post");
    Tensor h = op::add(ctx, cur, proj, "attn_residual");

    Tensor xf = op::mul(ctx, op::rms_norm(ctx, h, eps_rms_), layer.ln2, "ln2");
    Tensor gate = op::matmul(ctx, layer.ffn_gate, xf, "ffn_gate");
    Tensor up = op::matmul(ctx, layer.ffn_up, xf, "ffn_up");
    Tensor act_gate = op::gelu(ctx, gate);
    if (embedding_gemma2_) {
        // EmbeddingGemma 2 的视觉塔用 ggml gelu_quick：x * sigmoid(1.702 x)。
        Tensor scaled = op::scale(ctx, gate, 1.702f, "ffn_gate_quick_scale");
        Tensor sig = op::sigmoid(ctx, scaled, "ffn_gate_quick_sig");
        act_gate = op::mul(ctx, gate, sig, "ffn_gate_quick");
    }
    Tensor act = op::mul(ctx, act_gate, up, "ffn_act");
    Tensor mlp = op::matmul(ctx, layer.ffn_down, act, "ffn_down");
    mlp = op::mul(ctx, op::rms_norm(ctx, mlp, eps_rms_), layer.ffn_post_norm, "ffn_post");
    return op::add(ctx, h, mlp, "ffn_residual");
}

Tensor Gemma4VisionEncoder::build_tv_head(Context& ctx, const Tensor& cur,
                                          const std::vector<Tensor>& pool_ids, int n_patches,
                                          int n_tokens) {
    (void)n_patches;
    (void)n_tokens;
    Tensor acc;
    for (size_t k = 0; k < pool_ids.size(); ++k) {
        Tensor g = op::get_rows(ctx, cur, pool_ids[k], "pool_gather");
        if (k == 0) {
            acc = g;
        } else {
            acc = op::add(ctx, acc, g, "pool_sum");
        }
    }
    acc = op::scale(ctx, acc, 1.0f / static_cast<float>(kGemma4VPool * kGemma4VPool),
                    "pool_avg");
    acc = op::scale(ctx, acc, std::sqrt(static_cast<float>(n_embd_)), "pool_sqrt");
    acc = op::rms_norm(ctx, acc, eps_rms_, "embed_pre_norm");
    return op::matmul(ctx, mm_input_proj_, acc, "mm_proj");
}

Tensor Gemma4VisionEncoder::build_gemma4v_graph(Context& ctx, const TVInputs& in, int n_patches,
                                                int n_tokens) {
    Tensor cur = build_tv_patch(ctx, in.inp_raw, in.pos_x, in.pos_y, n_patches);
    for (const TVLayer& layer : tv_layers_) {
        cur = build_tv_layer(ctx, cur, in.cos_x, in.sin_x, in.cos_y, in.sin_y, layer, n_patches);
    }
    return build_tv_head(ctx, cur, in.pool_ids, n_patches, n_tokens);
}

channel::Status Gemma4VisionEncoder::encode_gemma4v(const std::vector<float>& image_chw,
                                                    int width, int height,
                                                    std::vector<float>* out, int* n_tokens) {
    if (out == nullptr || n_tokens == nullptr) {
        return error(channel::StatusCode::InvalidArgument, "输出指针为空");
    }
    if (!weights_) {
        return error(channel::StatusCode::NotLoaded, "视觉编码器未加载");
    }
    if (width <= 0 || height <= 0 || width % (patch_ * kGemma4VPool) != 0 ||
        height % (patch_ * kGemma4VPool) != 0) {
        return error(channel::StatusCode::InvalidArgument,
                     "gemma4v 图像宽高必须是 48 的整数倍");
    }
    const size_t need = static_cast<size_t>(width) * static_cast<size_t>(height) * 3;
    if (image_chw.size() != need) {
        return error(channel::StatusCode::InvalidArgument, "图像数据尺寸与宽高不匹配");
    }
    const int gw = width / patch_;
    const int gh = height / patch_;
    const int n_patches = gw * gh;
    if (n_patches > kGemma4VMaxPatches) {
        return error(channel::StatusCode::InvalidArgument,
                     "gemma4v 图像 patch 数超过 280 个 soft token 上限");
    }
    const int sw = gw / kGemma4VPool;
    const int sh = gh / kGemma4VPool;
    const int n_tok = sw * sh;
    if (n_tok <= 0) {
        return error(channel::StatusCode::InvalidArgument, "gemma4v 输出 token 数为 0");
    }

    const int rope_half = tv_head_dim_ / 4;
    const int spatial_dim = tv_head_dim_ / 2;
    const int M = tv_n_head_ * n_patches;
    std::vector<int32_t> px(static_cast<size_t>(n_patches));
    std::vector<int32_t> py(static_cast<size_t>(n_patches));
    std::vector<float> cos_x(static_cast<size_t>(rope_half) * M);
    std::vector<float> sin_x(static_cast<size_t>(rope_half) * M);
    std::vector<float> cos_y(static_cast<size_t>(rope_half) * M);
    std::vector<float> sin_y(static_cast<size_t>(rope_half) * M);
    std::vector<double> inv(static_cast<size_t>(rope_half));
    for (int i = 0; i < rope_half; ++i) {
        inv[static_cast<size_t>(i)] =
            std::pow(100.0, -2.0 * static_cast<double>(i) / static_cast<double>(spatial_dim));
    }
    for (int t = 0; t < n_patches; ++t) {
        const int x = t % gw;
        const int y = t / gw;
        px[static_cast<size_t>(t)] = x;
        py[static_cast<size_t>(t)] = y;
        for (int h = 0; h < tv_n_head_; ++h) {
            const size_t base = static_cast<size_t>(t * tv_n_head_ + h) * rope_half;
            for (int i = 0; i < rope_half; ++i) {
                const double tx = static_cast<double>(x) * inv[static_cast<size_t>(i)];
                const double ty = static_cast<double>(y) * inv[static_cast<size_t>(i)];
                cos_x[base + static_cast<size_t>(i)] = static_cast<float>(std::cos(tx));
                sin_x[base + static_cast<size_t>(i)] = static_cast<float>(std::sin(tx));
                cos_y[base + static_cast<size_t>(i)] = static_cast<float>(std::cos(ty));
                sin_y[base + static_cast<size_t>(i)] = static_cast<float>(std::sin(ty));
            }
        }
    }
    std::vector<std::vector<int32_t>> pool_ids(
        static_cast<size_t>(kGemma4VPool * kGemma4VPool),
        std::vector<int32_t>(static_cast<size_t>(n_tok)));
    for (int oy = 0; oy < sh; ++oy) {
        for (int ox = 0; ox < sw; ++ox) {
            const int t = oy * sw + ox;
            for (int k = 0; k < kGemma4VPool * kGemma4VPool; ++k) {
                const int dy = k / kGemma4VPool;
                const int dx = k % kGemma4VPool;
                const int patch_idx = (oy * kGemma4VPool + dy) * gw + ox * kGemma4VPool + dx;
                pool_ids[static_cast<size_t>(k)][static_cast<size_t>(t)] = patch_idx;
            }
        }
    }

    const bool use_gpu = backend_name_ != "cpu";
    out->resize(static_cast<size_t>(n_embd_out_) * static_cast<size_t>(n_tok));
    *n_tokens = n_tok;

    if (use_gpu) {
        Context ctx(64ull << 20, true);
        TVInputs in = create_tv_inputs(ctx, width, height, n_patches, n_tok);
        Graph graph(ctx, kTowerGraphNodes);
        Tensor last = build_gemma4v_graph(ctx, in, n_patches, n_tok);
        std::vector<Tensor> outputs{last};
        if (!graph.build(outputs)) {
            return error(channel::StatusCode::Backend, "视觉图构建失败");
        }
        sched_->reset();
        if (!sched_->alloc(graph.raw())) {
            return error(channel::StatusCode::Backend, "视觉图分配失败");
        }
        in.inp_raw.upload(image_chw.data(), 0, sizeof(float) * need);
        in.pos_x.upload(px.data(), 0, sizeof(int32_t) * px.size());
        in.pos_y.upload(py.data(), 0, sizeof(int32_t) * py.size());
        in.cos_x.upload(cos_x.data(), 0, sizeof(float) * cos_x.size());
        in.sin_x.upload(sin_x.data(), 0, sizeof(float) * sin_x.size());
        in.cos_y.upload(cos_y.data(), 0, sizeof(float) * cos_y.size());
        in.sin_y.upload(sin_y.data(), 0, sizeof(float) * sin_y.size());
        for (size_t k = 0; k < in.pool_ids.size(); ++k) {
            in.pool_ids[k].upload(pool_ids[k].data(), 0,
                                  sizeof(int32_t) * pool_ids[k].size());
        }
        if (!sched_->compute(graph.raw())) {
            return error(channel::StatusCode::Backend, "视觉前向计算失败");
        }
        last.download(out->data(), 0, sizeof(float) * out->size());
        return channel::Status::success();
    }

    // CPU：逐段建图并复用同一块工作池（16 层整图一起建图会把线性增长的内存池撑到数 GiB）。
    const size_t cur_elems = static_cast<size_t>(n_embd_) * static_cast<size_t>(n_patches);
    const size_t work_bytes = (128ull << 20) +
                              static_cast<size_t>(n_patches) * 256 * 1024 +
                              static_cast<size_t>(n_tok) * 64 * 1024;
    Context ctx(work_bytes, false);
    std::vector<float> cur_host(cur_elems);

    {
        auto inp_raw = ctx.create_3d(DType::F32, width, height, 3, "inp_raw");
        auto pos_x = ctx.create_1d(DType::I32, n_patches, "pos_x");
        auto pos_y = ctx.create_1d(DType::I32, n_patches, "pos_y");
        std::memcpy(inp_raw.data(), image_chw.data(), sizeof(float) * need);
        std::memcpy(pos_x.data(), px.data(), sizeof(int32_t) * px.size());
        std::memcpy(pos_y.data(), py.data(), sizeof(int32_t) * py.size());
        Graph graph(ctx);
        Tensor cur0 = build_tv_patch(ctx, inp_raw, pos_x, pos_y, n_patches);
        if (!graph.compute(cur0, threads_)) {
            return error(channel::StatusCode::Backend, "视觉前向计算失败");
        }
        std::memcpy(cur_host.data(), cur0.data(), sizeof(float) * cur_elems);
    }

    for (int il = 0; il < tv_n_layer_; ++il) {
        ctx.reset();
        auto cur_in = ctx.create_2d(DType::F32, n_embd_, n_patches, "cur_in");
        auto c_x = ctx.create_2d(DType::F32, rope_half, M, "cos_x");
        auto s_x = ctx.create_2d(DType::F32, rope_half, M, "sin_x");
        auto c_y = ctx.create_2d(DType::F32, rope_half, M, "cos_y");
        auto s_y = ctx.create_2d(DType::F32, rope_half, M, "sin_y");
        std::memcpy(cur_in.data(), cur_host.data(), sizeof(float) * cur_elems);
        std::memcpy(c_x.data(), cos_x.data(), sizeof(float) * cos_x.size());
        std::memcpy(s_x.data(), sin_x.data(), sizeof(float) * sin_x.size());
        std::memcpy(c_y.data(), cos_y.data(), sizeof(float) * cos_y.size());
        std::memcpy(s_y.data(), sin_y.data(), sizeof(float) * sin_y.size());
        Graph graph(ctx);
        Tensor next = build_tv_layer(ctx, cur_in, c_x, s_x, c_y, s_y,
                                     tv_layers_[static_cast<size_t>(il)], n_patches);
        if (!graph.compute(next, threads_)) {
            return error(channel::StatusCode::Backend, "视觉前向计算失败");
        }
        std::memcpy(cur_host.data(), next.data(), sizeof(float) * cur_elems);
    }

    ctx.reset();
    auto cur_in = ctx.create_2d(DType::F32, n_embd_, n_patches, "cur_in");
    std::memcpy(cur_in.data(), cur_host.data(), sizeof(float) * cur_elems);
    std::vector<Tensor> ids;
    ids.reserve(pool_ids.size());
    for (size_t k = 0; k < pool_ids.size(); ++k) {
        auto id = ctx.create_1d(DType::I32, n_tok, "pool_id");
        std::memcpy(id.data(), pool_ids[k].data(), sizeof(int32_t) * pool_ids[k].size());
        ids.push_back(id);
    }
    Graph graph(ctx);
    Tensor last = build_tv_head(ctx, cur_in, ids, n_patches, n_tok);
    if (!graph.compute(last, threads_)) {
        return error(channel::StatusCode::Backend, "视觉前向计算失败");
    }
    std::memcpy(out->data(), last.data(), sizeof(float) * out->size());
    return channel::Status::success();
}

channel::Status Gemma4VisionEncoder::encode_image_gemma4v(const uint8_t* rgb, int width,
                                                          int height, std::vector<float>* out,
                                                          int* n_tokens) {
    if (out == nullptr || n_tokens == nullptr) {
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
    RgbImage dst;
    if (embedding_gemma2_) {
        // mtmd smart_resize：48 对齐、70~256 个 soft token；按 min(w/W,h/H) 等比缩放，
        // 结果居中贴到黑底画布（PAD_CEIL），与 llama-server 的 gemma4v 预处理逐像素一致。
        const int align = kGemma4VPool * kGemma4VPatch;
        const int min_pixels = 70 * align * align;
        const int max_pixels = 256 * align * align;
        target_size(src.width, src.height, align, min_pixels, max_pixels, &target_w, &target_h);
        const float scale = std::min(static_cast<float>(target_w) / static_cast<float>(src.width),
                                     static_cast<float>(target_h) / static_cast<float>(src.height));
        const int rw = std::min(target_w, static_cast<int>(std::ceil(src.width * scale)));
        const int rh = std::min(target_h, static_cast<int>(std::ceil(src.height * scale)));
        RgbImage resized;
        resized.width = rw;
        resized.height = rh;
        if (rw == src.width && rh == src.height) {
            resized.pixels = src.pixels;
        } else {
            std::vector<int> bounds_h;
            std::vector<int> bounds_v;
            std::vector<int32_t> weights_h;
            std::vector<int32_t> weights_v;
            int ksize_h = 0;
            int ksize_v = 0;
            if (rw != src.width) {
                ksize_h = precompute_weights(src.width, rw, &bounds_h, &weights_h);
            }
            if (rh != src.height) {
                ksize_v = precompute_weights(src.height, rh, &bounds_v, &weights_v);
            }
            if (rw != src.width && rh != src.height) {
                const std::vector<uint8_t> tmp = resample_horizontal(
                    src.pixels.data(), src.width, src.height, rw, ksize_h, bounds_h, weights_h);
                resized.pixels = resample_vertical(tmp.data(), rw, rh, ksize_v, bounds_v,
                                                   weights_v);
            } else if (rw != src.width) {
                resized.pixels = resample_horizontal(src.pixels.data(), src.width, src.height, rw,
                                                     ksize_h, bounds_h, weights_h);
            } else {
                resized.pixels = resample_vertical(src.pixels.data(), src.width, rh, ksize_v,
                                                   bounds_v, weights_v);
            }
        }
        dst.width = target_w;
        dst.height = target_h;
        dst.pixels.assign(static_cast<size_t>(target_w) * static_cast<size_t>(target_h) * 3, 0);
        const int ox = (target_w - rw) / 2;
        const int oy = (target_h - rh) / 2;
        for (int y = 0; y < rh; ++y) {
            const uint8_t* src_row = resized.pixels.data() + static_cast<size_t>(y) * rw * 3;
            uint8_t* dst_row =
                dst.pixels.data() + (static_cast<size_t>(oy + y) * target_w + ox) * 3;
            std::memcpy(dst_row, src_row, static_cast<size_t>(rw) * 3);
        }
    } else {
        gemma4v_target_size(src.width, src.height, &target_w, &target_h);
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
                dst.pixels =
                    resample_vertical(src.pixels.data(), src.width, target_h, ksize_v, bounds_v,
                                      weights_v);
            }
        }
    }

    const size_t n_pixels = static_cast<size_t>(dst.width) * static_cast<size_t>(dst.height);
    std::vector<float> chw(n_pixels * 3);
    for (size_t p = 0; p < n_pixels; ++p) {
        for (int c = 0; c < 3; ++c) {
            const float v = (static_cast<float>(dst.pixels[p * 3 + static_cast<size_t>(c)]) /
                                 255.0f -
                             image_mean_[c]) /
                            image_std_[c];
            // Gemma4 视觉补丁不做常规归一化，而是在模型内缩放 2*(x-0.5)。
            chw[static_cast<size_t>(c) * n_pixels + p] = 2.0f * v - 1.0f;
        }
    }
    int n_tok = 0;
    const channel::Status st = encode_gemma4v(chw, dst.width, dst.height, out, &n_tok);
    if (!st.ok()) {
        return st;
    }
    *n_tokens = n_tok;
    return channel::Status::success();
}

} // namespace selenode::model
