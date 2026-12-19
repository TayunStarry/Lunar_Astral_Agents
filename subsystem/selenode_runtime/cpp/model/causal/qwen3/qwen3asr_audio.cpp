#include "model/qwen3asr_audio.h"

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

constexpr double kPi = 3.14159265358979323846;

// 每 100 帧一个 chunk，chunk 内 13 个 token（三次 stride-2 卷积后 100→50→25→13）。
int tokens_for_frames(int n_frames) {
    const int n_full = n_frames / 100;
    const int tail = n_frames % 100;
    const int tail_tokens = tail == 0 ? 0 : (((tail + 1) / 2 + 1) / 2 + 1) / 2;
    return n_full * 13 + tail_tokens;
}

uint16_t read_u16(const uint8_t* p) {
    return static_cast<uint16_t>(static_cast<uint16_t>(p[0]) | (static_cast<uint16_t>(p[1]) << 8));
}

uint32_t read_u32(const uint8_t* p) {
    return static_cast<uint32_t>(p[0]) | (static_cast<uint32_t>(p[1]) << 8) |
           (static_cast<uint32_t>(p[2]) << 16) | (static_cast<uint32_t>(p[3]) << 24);
}

float decode_sample(const uint8_t* p, int bits, uint16_t format) {
    if (format == 3) {
        if (bits == 32) {
            float v = 0.0f;
            std::memcpy(&v, p, sizeof(v));
            return v;
        }
        if (bits == 64) {
            double v = 0.0;
            std::memcpy(&v, p, sizeof(v));
            return static_cast<float>(v);
        }
    }
    switch (bits) {
        case 8:
            return (static_cast<int>(p[0]) - 128) / 128.0f;
        case 16:
            return static_cast<int16_t>(read_u16(p)) / 32768.0f;
        case 24: {
            int32_t v = static_cast<int32_t>(p[0]) | (static_cast<int32_t>(p[1]) << 8) |
                        (static_cast<int32_t>(p[2]) << 16);
            if ((v & 0x800000) != 0) {
                v |= ~0xFFFFFF;
            }
            return static_cast<float>(v) / 8388608.0f;
        }
        case 32:
            return static_cast<float>(static_cast<int32_t>(read_u32(p))) / 2147483648.0f;
        default:
            return 0.0f;
    }
}

void build_hann(std::vector<float>* hann, int n_fft) {
    hann->resize(static_cast<size_t>(n_fft));
    for (int i = 0; i < n_fft; ++i) {
        (*hann)[static_cast<size_t>(i)] = static_cast<float>(0.5 * (1.0 - std::cos((2.0 * kPi * i) / n_fft)));
    }
}

// Slaney 标度与面积归一化（与 librosa / mtmd 的默认口径一致）。
void build_mel_filters(std::vector<float>* filters, int n_mel, int n_fft, int sample_rate) {
    const double fmin = 0.0;
    const double fmax = 0.5 * sample_rate;
    const double min_log_hz = 1000.0;
    const double lin_slope = 3.0 / 200.0;
    const double min_log_mel = min_log_hz * lin_slope;
    const double log_step = std::log(6.4) / 27.0;
    const auto hz_to_mel = [&](double hz) {
        return hz < min_log_hz ? hz * lin_slope
                               : min_log_mel + std::log(hz / min_log_hz) / log_step;
    };
    const auto mel_to_hz = [&](double mel) {
        return mel < min_log_mel ? mel / lin_slope
                                 : min_log_hz * std::exp((mel - min_log_mel) * log_step);
    };

    const double m_lo = hz_to_mel(fmin);
    const double m_hi = hz_to_mel(fmax);
    std::vector<double> hz(static_cast<size_t>(n_mel) + 2);
    for (int i = 0; i < n_mel + 2; ++i) {
        const double mel = m_lo + (m_hi - m_lo) * (static_cast<double>(i) / (n_mel + 1));
        hz[static_cast<size_t>(i)] = mel_to_hz(mel);
    }

    const int n_bins = n_fft / 2 + 1;
    const double bin_hz = static_cast<double>(sample_rate) / n_fft;
    filters->assign(static_cast<size_t>(n_mel) * n_bins, 0.0f);
    for (int m = 0; m < n_mel; ++m) {
        const double left = hz[static_cast<size_t>(m)];
        const double center = hz[static_cast<size_t>(m) + 1];
        const double right = hz[static_cast<size_t>(m) + 2];
        const double denom_l = std::max(1e-30, center - left);
        const double denom_r = std::max(1e-30, right - center);
        const double enorm = 2.0 / std::max(1e-30, right - left);
        for (int k = 0; k < n_bins; ++k) {
            const double f = k * bin_hz;
            double w = 0.0;
            if (f >= left && f <= center) {
                w = (f - left) / denom_l;
            } else if (f > center && f <= right) {
                w = (right - f) / denom_r;
            }
            (*filters)[static_cast<size_t>(m) * n_bins + static_cast<size_t>(k)] =
                static_cast<float>(w * enorm);
        }
    }
}

// 诊断专用：仅在显式设置 QWEN3_ASR_DUMP_MEL 时写 F32 [n_mel, n_frames]。
void dump_mel_diagnostic(const char* suffix, const std::vector<float>& values) {
    const char* prefix = std::getenv("QWEN3_ASR_DUMP_MEL");
    if (prefix == nullptr || *prefix == '\0') {
        return;
    }
    const std::string path = std::string(prefix) + suffix;
    FILE* file = std::fopen(path.c_str(), "wb");
    if (file != nullptr) {
        std::fwrite(values.data(), sizeof(float), values.size(), file);
        std::fclose(file);
    }
}

// 窗口已折叠进 DFT 矩阵：前 n_bins 行是实部，后 n_bins 行是虚部。
void build_dft(std::vector<float>* dft, const std::vector<float>& hann, int n_fft, int n_bins) {
    dft->assign(static_cast<size_t>(2) * n_bins * n_fft, 0.0f);
    for (int k = 0; k < n_bins; ++k) {
        for (int j = 0; j < n_fft; ++j) {
            const double theta = (2.0 * kPi * ((j * k) % n_fft)) / n_fft;
            (*dft)[static_cast<size_t>(k) * n_fft + static_cast<size_t>(j)] =
                hann[static_cast<size_t>(j)] * static_cast<float>(std::cos(theta));
            (*dft)[static_cast<size_t>(k + n_bins) * n_fft + static_cast<size_t>(j)] =
                hann[static_cast<size_t>(j)] * static_cast<float>(std::sin(theta));
        }
    }
}

} // namespace

Qwen3ASRAudioEncoder::Qwen3ASRAudioEncoder() = default;

Qwen3ASRAudioEncoder::~Qwen3ASRAudioEncoder() { unload(); }

void Qwen3ASRAudioEncoder::unload() {
    sched_.reset();
    conv1_w_ = Tensor();
    conv1_b_ = Tensor();
    conv2_w_ = Tensor();
    conv2_b_ = Tensor();
    conv3_w_ = Tensor();
    conv3_b_ = Tensor();
    conv_out_w_ = Tensor();
    pos_table_ = Tensor();
    post_ln_w_ = Tensor();
    post_ln_b_ = Tensor();
    layers_.clear();
    mlp1_w_ = Tensor();
    mlp1_b_ = Tensor();
    mlp2_w_ = Tensor();
    mlp2_b_ = Tensor();
    weights_buf_ = Buffer();
    weights_.reset();
    gpu_ = Backend();
    cpu_ = Backend();
    backend_name_ = "cpu";
    n_layer_ = 0;
    n_embd_ = 0;
    n_fft_ = 0;
    n_head_ = 0;
    d_head_ = 0;
    n_embd_out_ = 0;
    n_pos_ = 0;
}

channel::Status Qwen3ASRAudioEncoder::load(const std::string& mmproj_path,
                                           const std::string& backend, int threads) {
    std::string open_error;
    auto file = GgufFile::open(mmproj_path, &open_error);
    if (!file) {
        return error(channel::StatusCode::InvalidArgument, open_error);
    }
    return load_from_file(file.get(), backend, threads);
}

channel::Status Qwen3ASRAudioEncoder::load_from_file(const GgufFile* file,
                                                      const std::string& backend, int threads) {
    unload();
    if (file == nullptr) {
        return error(channel::StatusCode::InvalidArgument, "音频投影文件视图为空");
    }
    if (file->kv_str("general.architecture") != "clip" ||
        !file->kv_bool("clip.has_audio_encoder", false)) {
        return error(channel::StatusCode::Unsupported, "mmproj 不是音频编码器");
    }
    if (file->kv_str("clip.audio.projector_type") != "qwen3a") {
        return error(channel::StatusCode::Unsupported,
                     "不支持的音频投影类型: " + file->kv_str("clip.audio.projector_type"));
    }

    n_mel_ = static_cast<int>(file->kv_u32("clip.audio.num_mel_bins", 128));
    n_layer_ = static_cast<int>(file->kv_u32("clip.audio.block_count", 0));
    n_embd_ = static_cast<int>(file->kv_u32("clip.audio.embedding_length", 0));
    n_head_ = static_cast<int>(file->kv_u32("clip.audio.attention.head_count", 0));
    eps_ = file->kv_f32("clip.audio.attention.layer_norm_epsilon", 1e-5f);
    n_embd_out_ = static_cast<int>(file->kv_u32("clip.audio.projection_dim", 0));
    threads_ = threads;
    if (n_mel_ != 128 || n_layer_ <= 0 || n_embd_ <= 0 || n_head_ <= 0 || n_embd_out_ <= 0 ||
        n_embd_ % n_head_ != 0) {
        return error(channel::StatusCode::Internal, "音频 mmproj 超参数不完整");
    }
    d_head_ = n_embd_ / n_head_;
    n_fft_ = kFftSize;

    backend_name_ = backend.empty() ? "cpu" : backend;
    if (backend_name_ != "cpu" && backend_name_ != "cuda" && backend_name_ != "auto") {
        return error(channel::StatusCode::Unsupported, "不支持的后端: " + backend_name_);
    }
    const bool want_gpu = backend_name_ != "cpu";
    if (want_gpu) {
        Backend::register_cuda();
        gpu_ = Backend::by_name("CUDA0");
        if (!gpu_.valid()) {
            if (backend_name_ == "cuda") {
                return error(channel::StatusCode::Backend, "CUDA 后端不可用");
            }
            backend_name_ = "cpu";
        } else {
            backend_name_ = "cuda";
            cpu_ = Backend::cpu(threads_);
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

    conv1_w_ = bind("a.conv2d.1.weight");
    conv1_b_ = bind("a.conv2d.1.bias");
    conv2_w_ = bind("a.conv2d.2.weight");
    conv2_b_ = bind("a.conv2d.2.bias");
    conv3_w_ = bind("a.conv2d.3.weight");
    conv3_b_ = bind("a.conv2d.3.bias");
    conv_out_w_ = bind("a.conv_out.weight");
    pos_table_ = bind("a.position_embd.weight");
    post_ln_w_ = bind("a.post_ln.weight");
    post_ln_b_ = bind("a.post_ln.bias");

    layers_.resize(static_cast<size_t>(n_layer_));
    for (int i = 0; i < n_layer_ && missing.empty() && bad_type.empty(); ++i) {
        Layer& layer = layers_[static_cast<size_t>(i)];
        const auto name = [i](const char* suffix) {
            char buf[96];
            std::snprintf(buf, sizeof(buf), "a.blk.%d.%s", i, suffix);
            return std::string(buf);
        };
        layer.ln1_w = bind(name("ln1.weight"));
        layer.ln1_b = bind(name("ln1.bias"));
        layer.ln2_w = bind(name("ln2.weight"));
        layer.ln2_b = bind(name("ln2.bias"));
        layer.q_w = bind(name("attn_q.weight"));
        layer.q_b = bind(name("attn_q.bias"));
        layer.k_w = bind(name("attn_k.weight"));
        layer.k_b = bind(name("attn_k.bias"));
        layer.v_w = bind(name("attn_v.weight"));
        layer.v_b = bind(name("attn_v.bias"));
        layer.o_w = bind(name("attn_out.weight"));
        layer.o_b = bind(name("attn_out.bias"));
        layer.up_w = bind(name("ffn_up.weight"));
        layer.up_b = bind(name("ffn_up.bias"));
        layer.down_w = bind(name("ffn_down.weight"));
        layer.down_b = bind(name("ffn_down.bias"));
    }
    mlp1_w_ = bind("mm.a.mlp.1.weight");
    mlp1_b_ = bind("mm.a.mlp.1.bias");
    mlp2_w_ = bind("mm.a.mlp.2.weight");
    mlp2_b_ = bind("mm.a.mlp.2.bias");
    if (!bad_type.empty()) {
        return error(channel::StatusCode::Unsupported, bad_type);
    }
    if (!missing.empty()) {
        return error(channel::StatusCode::Internal, "mmproj 缺少张量: " + missing);
    }
    n_pos_ = static_cast<int>(pos_table_.ne(1));
    if (n_pos_ < kTokensPerChunk) {
        return error(channel::StatusCode::Internal, "音频位置表长度不足");
    }

    if (on_gpu) {
        weights_buf_ = gpu_.alloc_tensors(*weights_);
        if (!weights_buf_.valid()) {
            return error(channel::StatusCode::Backend, "音频权重显存分配失败");
        }
        weights_buf_.set_usage(SN_BACKEND_BUFFER_USAGE_WEIGHTS);
        for (const PendingUpload& item : pending) {
            Tensor(item.tensor).upload(item.data, 0, item.size);
        }
    }

    build_hann(&hann_, n_fft_);
    build_dft(&dft_cache_, hann_, n_fft_, n_fft_ / 2 + 1);
    build_mel_filters(&filters_, n_mel_, n_fft_, kSampleRate);
    return channel::Status::success();
}

Tensor Qwen3ASRAudioEncoder::build_stem_graph(Context& ctx, const Tensor& inp, const Tensor& pos,
                                               int n_chunks) {
    // 输入直接是 [100, n_mel, 1, n_chunks] 的连续张量。
    Tensor cur = inp;

    const auto conv = [&](Tensor x, const Tensor& w, const Tensor& b, int cin, int cout, int nx,
                          int ny) -> Tensor {
        Tensor kernel = ctx.create_3d(DType::F32, 3, 3, cin, "conv_kernel");
        Tensor patches = op::im2col(ctx, kernel, x, 2, 2, 1, 1, 1, 1, true, "im2col",
                                    DType::F16);
        const int ow = (nx + 2 - 3) / 2 + 1;
        const int oh = (ny + 2 - 3) / 2 + 1;
        Tensor w2 = op::reshape_2d(ctx, w, 9 * cin, cout, "conv_w");
        Tensor p2 = op::reshape_2d(ctx, patches, 9 * cin, ow * oh * n_chunks, "conv_patches");
        // 与 sn_conv_2d 一致：修补块作 A、权重作 B，偏置按 [1, cout] 广播。
        Tensor y = op::matmul(ctx, p2, w2, "conv_mm");
        Tensor b2 = op::reshape_2d(ctx, b, 1, cout, "conv_bias_vec");
        y = op::add(ctx, y, b2, "conv_bias");
        y = op::gelu_erf(ctx, y, "conv_gelu");
        y = op::reshape_4d(ctx, y, ow, oh, n_chunks, cout, "conv_out4");
        y = op::permute(ctx, y, 0, 1, 3, 2, "conv_perm");
        return op::cont(ctx, y);
    };

    cur = conv(cur, conv1_w_, conv1_b_, 1, 480, kChunkFrames, n_mel_);
    cur = conv(cur, conv2_w_, conv2_b_, 480, 480, 50, 64);
    cur = conv(cur, conv3_w_, conv3_b_, 480, 480, 25, 32);

    // [13, 16, 480, n_chunks] → [16*480, 13*n_chunks]，再投影到文本维度并叠位置。
    cur = op::permute(ctx, cur, 2, 0, 1, 3, "stem_perm");
    cur = op::cont(ctx, cur, "stem_cont");
    cur = op::reshape_2d(ctx, cur, 16 * 480, 13 * n_chunks, "stem_flat");
    cur = op::matmul(ctx, conv_out_w_, cur, "stem_proj");
    return op::add(ctx, cur, pos, "stem_pos");
}

Tensor Qwen3ASRAudioEncoder::build_vit_graph(Context& ctx, const Tensor& tokens, int n_tokens) {
    Tensor cur = tokens;
    const float attn_scale = 1.0f / std::sqrt(static_cast<float>(d_head_));
    for (int il = 0; il < n_layer_; ++il) {
        const Layer& layer = layers_[static_cast<size_t>(il)];
        Tensor x = op::mul(ctx, op::norm(ctx, cur, eps_), layer.ln1_w, "ln1");
        x = op::add(ctx, x, layer.ln1_b, "ln1_bias");

        Tensor q = op::add(ctx, op::matmul(ctx, layer.q_w, x, "q"), layer.q_b, "q_bias");
        Tensor k = op::add(ctx, op::matmul(ctx, layer.k_w, x, "k"), layer.k_b, "k_bias");
        Tensor v = op::add(ctx, op::matmul(ctx, layer.v_w, x, "v"), layer.v_b, "v_bias");
        q = op::reshape_3d(ctx, q, d_head_, n_head_, n_tokens, "q3");
        k = op::reshape_3d(ctx, k, d_head_, n_head_, n_tokens, "k3");
        v = op::reshape_3d(ctx, v, d_head_, n_head_, n_tokens, "v3");

        Tensor qp = op::permute(ctx, q, 0, 2, 1, 3, "q_perm");
        Tensor kp = op::cast(ctx, op::permute(ctx, k, 0, 2, 1, 3, "k_perm"), DType::F16, "k_f16");
        Tensor vp = op::cast(ctx, op::permute(ctx, v, 0, 2, 1, 3, "v_perm"), DType::F16, "v_f16");
        Tensor attn = op::flash_attn_ext(ctx, qp, kp, vp, Tensor(), attn_scale, 0.0f, 0.0f,
                                         "attn");
        op::flash_attn_ext_set_acc_f32(attn);
        attn = op::reshape_2d(ctx, attn, n_embd_, n_tokens, "attn2d");
        Tensor proj = op::add(ctx, op::matmul(ctx, layer.o_w, attn, "attn_out"), layer.o_b,
                              "attn_out_bias");
        cur = op::add(ctx, cur, proj, "attn_residual");

        Tensor xn = op::mul(ctx, op::norm(ctx, cur, eps_), layer.ln2_w, "ln2");
        xn = op::add(ctx, xn, layer.ln2_b, "ln2_bias");
        Tensor up = op::add(ctx, op::matmul(ctx, layer.up_w, xn, "ffn_up"), layer.up_b,
                            "ffn_up_bias");
        Tensor act = op::gelu_erf(ctx, up, "ffn_gelu");
        Tensor down = op::add(ctx, op::matmul(ctx, layer.down_w, act, "ffn_down"),
                              layer.down_b, "ffn_down_bias");
        cur = op::add(ctx, cur, down, "ffn_residual");
    }

    // 参考 build_vit：18 层之后、MLP 投影之前做最后一层 LayerNorm（a.post_ln）。
    cur = op::mul(ctx, op::norm(ctx, cur, eps_), post_ln_w_, "post_ln");
    cur = op::add(ctx, cur, post_ln_b_, "post_ln_bias");
    cur = op::add(ctx, op::matmul(ctx, mlp1_w_, cur, "mlp1"), mlp1_b_, "mlp1_bias");
    cur = op::gelu_erf(ctx, cur, "mlp_gelu");
    return op::add(ctx, op::matmul(ctx, mlp2_w_, cur, "mlp2"), mlp2_b_, "mlp2_bias");
}

channel::Status Qwen3ASRAudioEncoder::encode_window(const std::vector<float>& mel, int n_frames,
                                                    int n_out, std::vector<float>* out) {
    const int n_chunks = (n_frames + kChunkFrames - 1) / kChunkFrames;
    const int n_frames_padded = n_chunks * kChunkFrames;
    if (n_chunks <= 0 || n_out <= 0 || n_out > kTokensPerChunk * n_chunks) {
        return error(channel::StatusCode::Internal, "音频窗口为空");
    }
    const bool use_gpu = backend_name_ != "cpu";

    // 位置表每个 chunk 重置为前 13 个位置。
    std::vector<float> pos_host(static_cast<size_t>(n_embd_) * 13 * n_chunks);
    {
        const float* table = nullptr;
        std::vector<float> table_host;
        if (use_gpu) {
            table_host.resize(static_cast<size_t>(n_embd_) * n_pos_);
            pos_table_.download(table_host.data(), 0,
                                    table_host.size() * sizeof(float));
            table = table_host.data();
        } else {
            table = static_cast<const float*>(pos_table_.data());
        }
        for (int c = 0; c < n_chunks; ++c) {
            std::memcpy(pos_host.data() + static_cast<size_t>(c) * 13 * n_embd_, table,
                        sizeof(float) * static_cast<size_t>(n_embd_) * 13);
        }
    }

    // 输入按 [100 帧, n_mel, 1, n_chunks] 直接落盘；最后一帧不足 100 的部分补零。
    std::vector<float> inp_host(static_cast<size_t>(n_frames_padded) * n_mel_, 0.0f);
    for (int c = 0; c < n_chunks; ++c) {
        for (int m = 0; m < n_mel_; ++m) {
            for (int t = 0; t < kChunkFrames; ++t) {
                const int frame = c * kChunkFrames + t;
                if (frame >= n_frames) {
                    break;
                }
                inp_host[static_cast<size_t>(t) +
                         static_cast<size_t>(kChunkFrames) *
                             (static_cast<size_t>(m) + static_cast<size_t>(n_mel_) * c)] =
                    mel[static_cast<size_t>(m) * n_frames + static_cast<size_t>(frame)];
            }
        }
    }

    // CPU 的图节点与 flash attention 工作区共用同一内存池：卷积 im2col 与各层
    // 激活随帧数增长（800 帧窗口实测约 600 MiB），按帧数预留。
    size_t work_bytes = 64ull << 20;
    if (use_gpu) {
        work_bytes += static_cast<size_t>(n_mel_) * n_frames_padded * sizeof(float) * 2;
    } else {
        work_bytes += static_cast<size_t>(n_frames_padded) * 768 * 1024;
    }

    Context ctx(work_bytes, use_gpu);
    auto inp = ctx.create_4d(DType::F32, kChunkFrames, n_mel_, 1, n_chunks, "inp_mel");
    auto pos = ctx.create_2d(DType::F32, n_embd_, 13 * n_chunks, "pos");
    if (!use_gpu) {
        std::memcpy(inp.data(), inp_host.data(), inp_host.size() * sizeof(float));
        std::memcpy(pos.data(), pos_host.data(), pos_host.size() * sizeof(float));
    }

    Graph graph(ctx);
    Tensor stem = build_stem_graph(ctx, inp, pos, n_chunks);
    Tensor view = op::view_2d(ctx, stem, n_embd_, n_out, stem.nb(1), 0, "stem_tokens");
    Tensor last = build_vit_graph(ctx, view, n_out);
    std::vector<Tensor> outputs{last};
    out->resize(static_cast<size_t>(n_embd_out_) * static_cast<size_t>(n_out));

    if (!use_gpu) {
        if (!graph.compute(outputs, threads_)) {
            return error(channel::StatusCode::Backend, "音频前向计算失败");
        }
        std::memcpy(out->data(), last.data(), sizeof(float) * out->size());
    } else {
        if (!graph.build(outputs)) {
            return error(channel::StatusCode::Backend, "音频图构建失败");
        }
        sched_->reset();
        if (!sched_->alloc(graph.raw())) {
            return error(channel::StatusCode::Backend, "音频图分配失败");
        }
        inp.upload(inp_host.data(), 0, inp_host.size() * sizeof(float));
        pos.upload(pos_host.data(), 0, pos_host.size() * sizeof(float));
        if (!sched_->compute(graph.raw())) {
            return error(channel::StatusCode::Backend, "音频前向计算失败");
        }
        last.download(out->data(), 0, sizeof(float) * out->size());
    }
    return channel::Status::success();
}

channel::Status Qwen3ASRAudioEncoder::encode(const float* pcm, int n_samples,
                                             std::vector<float>* out, int* n_tokens) {
    if (out == nullptr || n_tokens == nullptr) {
        return error(channel::StatusCode::InvalidArgument, "输出指针为空");
    }
    if (pcm == nullptr || n_samples <= 0) {
        return error(channel::StatusCode::InvalidArgument, "音频样本为空");
    }
    if (!weights_) {
        return error(channel::StatusCode::NotLoaded, "音频编码器未加载");
    }

    // 反射填充 n_fft/2 后再取帧；末帧丢弃（与 WhisperFeatureExtractor 一致）。
    const int pad = n_fft_ / 2;
    std::vector<float> padded(static_cast<size_t>(n_samples) + 2 * pad, 0.0f);
    for (int i = 0; i < pad; ++i) {
        const int src = pad - i;
        padded[static_cast<size_t>(i)] = src < n_samples ? pcm[src] : 0.0f;
    }
    std::memcpy(padded.data() + pad, pcm, sizeof(float) * static_cast<size_t>(n_samples));
    for (int i = 0; i < pad; ++i) {
        const int src = n_samples - 2 - i;
        padded[static_cast<size_t>(n_samples) + static_cast<size_t>(pad) + static_cast<size_t>(i)] =
            src >= 0 ? pcm[src] : 0.0f;
    }

    const int n_bins = n_fft_ / 2 + 1;
    const int n_len = (static_cast<int>(padded.size()) - n_fft_) / kHop + 1;
    if (n_len <= 0) {
        return error(channel::StatusCode::InvalidArgument, "音频过短");
    }
    std::vector<float> mel(static_cast<size_t>(n_mel_) * n_len, 0.0f);
    {
        // 用 sn 的 F32 matmul 复现参考的 DFT + mel 滤波，保持相同的累加口径。
        constexpr int kBlockFrames = 4096;
        const size_t n_fft = static_cast<size_t>(n_fft_);
        std::vector<float> dft_mat(n_fft * static_cast<size_t>(2 * n_bins));
        for (int k = 0; k < 2 * n_bins; ++k) {
            for (int j = 0; j < n_fft_; ++j) {
                dft_mat[static_cast<size_t>(j) + n_fft * static_cast<size_t>(k)] =
                    dft_cache_[static_cast<size_t>(k) * n_fft_ + static_cast<size_t>(j)];
            }
        }
        std::vector<float> filter_mat(static_cast<size_t>(n_bins) * n_mel_);
        for (int m = 0; m < n_mel_; ++m) {
            for (int k = 0; k < n_bins; ++k) {
                filter_mat[static_cast<size_t>(k) + static_cast<size_t>(n_bins) *
                                                        static_cast<size_t>(m)] =
                    filters_[static_cast<size_t>(m) * n_bins + static_cast<size_t>(k)];
            }
        }
        const size_t block_bytes =
            (n_fft * kBlockFrames + static_cast<size_t>(2 * n_bins) * n_fft +
             static_cast<size_t>(n_bins) * n_mel_ +
             static_cast<size_t>(2 * n_bins) * kBlockFrames +
             static_cast<size_t>(n_bins) * kBlockFrames + static_cast<size_t>(n_mel_) * kBlockFrames) *
                sizeof(float) +
            (16ull << 20);
        for (int off = 0; off < n_len; off += kBlockFrames) {
            const int n_cur = std::min(kBlockFrames, n_len - off);
            Context ctx(block_bytes, /*no_alloc=*/false);
            auto frames = ctx.create_2d(DType::F32, n_fft_, n_cur, "frames");
            auto dft_t = ctx.create_2d(DType::F32, n_fft_, 2 * n_bins, "dft");
            auto filt_t = ctx.create_2d(DType::F32, n_bins, n_mel_, "filters");
            std::vector<float> frames_host(n_fft * static_cast<size_t>(n_cur));
            for (int t = 0; t < n_cur; ++t) {
                const float* src = padded.data() + static_cast<size_t>(off + t) * kHop;
                for (int j = 0; j < n_fft_; ++j) {
                    // DFT 矩阵已折叠 Hann 窗，这里不能再乘一次。
                    frames_host[static_cast<size_t>(j) % n_fft +
                                n_fft * static_cast<size_t>(t)] = src[j];
                }
            }
            std::memcpy(frames.data(), frames_host.data(), frames_host.size() * sizeof(float));
            std::memcpy(dft_t.data(), dft_mat.data(), dft_mat.size() * sizeof(float));
            std::memcpy(filt_t.data(), filter_mat.data(), filter_mat.size() * sizeof(float));

            Tensor real = op::matmul(ctx, dft_t, frames, "dft_mm");
            Tensor re = op::view_2d(ctx, real, n_bins, n_cur, real.nb(1), 0, "dft_re");
            Tensor im = op::view_2d(ctx, real, n_bins, n_cur, real.nb(1),
                                    static_cast<size_t>(n_bins) * sizeof(float), "dft_im");
            Tensor power = op::add(ctx, op::mul(ctx, re, re), op::mul(ctx, im, im), "power");
            // 与参考 mtmd 的 mel 图一致：power 作 A、滤波器作 B。
            Tensor mel_t = op::matmul(ctx, power, filt_t, "mel_mm");
            Graph graph(ctx);
            if (!graph.compute(mel_t, threads_)) {
                return error(channel::StatusCode::Backend, "音频 mel 计算失败");
            }
            const float* values = static_cast<const float*>(mel_t.data());
            for (int m = 0; m < n_mel_; ++m) {
                for (int t = 0; t < n_cur; ++t) {
                    const float acc = std::max(
                        values[static_cast<size_t>(t) + static_cast<size_t>(n_cur) *
                                                           static_cast<size_t>(m)],
                        5.960464477539063e-08f);
                    mel[static_cast<size_t>(m) * n_len + static_cast<size_t>(off + t)] =
                        std::log(acc) * (1.0f / std::log(10.0f));
                }
            }
        }
    }

    dump_mel_diagnostic(".raw-log10.f32", mel);
    const int n_eff = std::max(1, std::min(n_len - 1, n_samples / kHop));
    // Whisper 式归一化：以有效帧最大值减 8 为下限，再映射到 [-1, 1]。
    float mmax = -1e20f;
    for (int m = 0; m < n_mel_; ++m) {
        for (int t = 0; t < n_eff; ++t) {
            mmax = std::max(mmax, mel[static_cast<size_t>(m) * n_len + static_cast<size_t>(t)]);
        }
    }
    mmax -= 8.0f;
    for (float& v : mel) {
        v = (std::max(v, mmax) + 4.0f) / 4.0f;
    }
    dump_mel_diagnostic(".normalized-log10.f32", mel);

    out->clear();
    // 与参考 mtmd 前处理一致：整段 mel 归一化后按 800 帧（8 秒）切窗口，
    // 每个窗口独立前向（窗口内 ViT 注意力，逐 100 帧 chunk 叠位置）。
    int total = 0;
    for (int off = 0; off < n_eff; off += kWindowFrames) {
        const int n_win = std::min(kWindowFrames, n_eff - off);
        const int win_tokens = tokens_for_frames(n_win);
        std::vector<float> win(static_cast<size_t>(n_mel_) * n_win);
        for (int m = 0; m < n_mel_; ++m) {
            std::memcpy(win.data() + static_cast<size_t>(m) * n_win,
                        mel.data() + static_cast<size_t>(m) * n_len + off,
                        sizeof(float) * static_cast<size_t>(n_win));
        }
        std::vector<float> chunk;
        const channel::Status st = encode_window(win, n_win, win_tokens, &chunk);
        if (!st.ok()) {
            return st;
        }
        out->insert(out->end(), chunk.begin(), chunk.end());
        total += win_tokens;
    }
    *n_tokens = total;
    return channel::Status::success();
}

bool Qwen3ASRAudioEncoder::decode_wav(const uint8_t* data, size_t size,
                                      std::vector<float>* pcm) {
    if (data == nullptr || pcm == nullptr || size < 44) {
        return false;
    }
    if (std::memcmp(data, "RIFF", 4) != 0 || std::memcmp(data + 8, "WAVE", 4) != 0) {
        return false;
    }
    uint16_t format = 0;
    uint16_t channels = 0;
    uint16_t bits = 0;
    uint32_t rate = 0;
    const uint8_t* samples = nullptr;
    size_t sample_bytes = 0;
    size_t off = 12;
    while (off + 8 <= size) {
        const uint32_t chunk_size = read_u32(data + off + 4);
        const size_t body = off + 8;
        if (body + chunk_size > size) {
            break;
        }
        if (std::memcmp(data + off, "fmt ", 4) == 0 && chunk_size >= 16) {
            format = read_u16(data + body);
            channels = read_u16(data + body + 2);
            rate = read_u32(data + body + 4);
            bits = read_u16(data + body + 14);
            if (format == 0xFFFE && chunk_size >= 40) {
                format = read_u16(data + body + 24);
            }
        } else if (std::memcmp(data + off, "data", 4) == 0) {
            samples = data + body;
            sample_bytes = chunk_size;
        }
        off = body + chunk_size + (chunk_size & 1u);
    }
    if (samples == nullptr || channels == 0 || rate == 0 || bits == 0 ||
        (format != 1 && format != 3)) {
        return false;
    }
    const int bytes_per_sample = bits / 8;
    const size_t frame_bytes = static_cast<size_t>(bytes_per_sample) * channels;
    if (frame_bytes == 0) {
        return false;
    }
    const size_t n_frames = sample_bytes / frame_bytes;
    if (n_frames == 0) {
        return false;
    }

    std::vector<float> mono(n_frames, 0.0f);
    for (size_t i = 0; i < n_frames; ++i) {
        float sum = 0.0f;
        for (int c = 0; c < channels; ++c) {
            sum += decode_sample(
                samples + i * frame_bytes + static_cast<size_t>(c) * bytes_per_sample, bits,
                format);
        }
        mono[i] = sum / channels;
    }

    if (rate == kSampleRate) {
        *pcm = std::move(mono);
        return true;
    }
    // 采样率不一致时线性重采样（调用方通常已提供 16 kHz）。
    const size_t n_out = static_cast<size_t>(
        static_cast<double>(n_frames) * kSampleRate / static_cast<double>(rate));
    if (n_out == 0) {
        return false;
    }
    pcm->resize(n_out);
    const double step = static_cast<double>(rate) / kSampleRate;
    for (size_t i = 0; i < n_out; ++i) {
        const double pos = i * step;
        const size_t i0 = std::min(static_cast<size_t>(pos), n_frames - 1);
        const size_t i1 = std::min(i0 + 1, n_frames - 1);
        const float frac = static_cast<float>(pos - static_cast<double>(i0));
        (*pcm)[i] = mono[i0] * (1.0f - frac) + mono[i1] * frac;
    }
    return true;
}

} // namespace selenode::model
