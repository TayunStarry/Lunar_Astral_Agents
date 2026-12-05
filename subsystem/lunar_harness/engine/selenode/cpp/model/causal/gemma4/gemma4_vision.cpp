#include "selenode/model/gemma4_vision.h"

#include "selenode/foundation/gguf_file.h"
#include "selenode/foundation/graph.h"
#include "selenode/operator/ops.h"
#include "selenode/model/runtime_types.h"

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

} // namespace selenode::model
