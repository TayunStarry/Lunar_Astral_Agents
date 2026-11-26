// separate.cpp —— Spleeter 2-stems 人声分离的原生实现。
//
// 与 sherpa-onnx 的 spleeter 实现保持同一套前/后处理：
//   1. 44.1kHz 双声道，n_fft=4096 / hop=1024 / win=4096 / 周期 Hann / center=false；
//   2. 每帧取前 1024 个频点组成幅度谱，按 512 帧一组送入 vocals 与 accompaniment；
//   3. 掩码 = |v|² / (|v|² + |a|²)（带 1e-10 平滑），乘回原始复频谱后逆变换；
//   4. 只保留人声，重采样到 16kHz 单声道交给强制对齐。
//
// 分块逐段计算：每段独立做 STFT / 推理 / iSTFT，并按帧偏移做重叠相加，
// 因此内存占用与整曲时长无关。
#include "separate.h"

#include <algorithm>
#include <array>
#include <cmath>
#include <cstdint>
#include <cstring>
#include <fstream>
#include <vector>

#include "onnxruntime_cxx_api.h"

#include "windows_path.h"

#if defined(_WIN32)
#include <windows.h>
#endif

namespace selenode_audio {
namespace {

constexpr int kNfft = 4096;
constexpr int kHop = 1024;
constexpr int kBins = kNfft / 2 + 1;      // 2049
constexpr int kModelBins = 1024;          // 模型只吃前 1024 个频点
constexpr int kChunkFrames = 512;         // 模型固定的时间轴长度
constexpr int kModelRate = 44100;
constexpr int kTargetRate = 16000;
constexpr double kPi = 3.14159265358979323846;

// 迭代式 radix-2 FFT（含位反转与旋转因子表）。
class Fft {
public:
    explicit Fft(int n) : n_(n), rev_(n), cos_(n / 2), sin_(n / 2) {
        int bits = 0;
        while ((1 << bits) < n) {
            ++bits;
        }
        for (int i = 0; i < n; ++i) {
            int r = 0;
            for (int b = 0; b < bits; ++b) {
                if (i & (1 << b)) {
                    r |= 1 << (bits - 1 - b);
                }
            }
            rev_[i] = r;
        }
        for (int i = 0; i < n / 2; ++i) {
            const double a = 2.0 * kPi * i / n;
            cos_[i] = static_cast<float>(std::cos(a));
            sin_[i] = static_cast<float>(std::sin(a));
        }
    }

    void forward(std::vector<float> & re, std::vector<float> & im) const { transform(re, im, false); }

    void inverse(std::vector<float> & re, std::vector<float> & im) const { transform(re, im, true); }

private:
    void transform(std::vector<float> & re, std::vector<float> & im, bool inv) const {
        for (int i = 0; i < n_; ++i) {
            const int j = rev_[i];
            if (j > i) {
                std::swap(re[i], re[j]);
                std::swap(im[i], im[j]);
            }
        }
        for (int len = 2; len <= n_; len <<= 1) {
            const int half = len / 2;
            const int step = n_ / len;
            for (int i = 0; i < n_; i += len) {
                for (int k = 0; k < half; ++k) {
                    const int idx = k * step;
                    const float wr = cos_[idx];
                    const float wi = inv ? sin_[idx] : -sin_[idx];
                    const int a = i + k;
                    const int b = a + half;
                    const float tr = re[b] * wr - im[b] * wi;
                    const float ti = re[b] * wi + im[b] * wr;
                    re[b] = re[a] - tr;
                    im[b] = im[a] - ti;
                    re[a] += tr;
                    im[a] += ti;
                }
            }
        }
        if (inv) {
            const float scale = 1.0f / static_cast<float>(n_);
            for (int i = 0; i < n_; ++i) {
                re[i] *= scale;
                im[i] *= scale;
            }
        }
    }

    int n_;
    std::vector<int> rev_;
    std::vector<float> cos_;
    std::vector<float> sin_;
};

std::vector<float> hann_periodic(int n) {
    std::vector<float> w(n);
    for (int i = 0; i < n; ++i) {
        w[i] = static_cast<float>(0.5 - 0.5 * std::cos(2.0 * kPi * i / n));
    }
    return w;
}

void stft_frame(const std::vector<float> & sig, int offset, const std::vector<float> & win,
                const Fft & fft, std::vector<float> & re, std::vector<float> & im) {
    std::vector<float> fr(kNfft, 0.0f);
    std::vector<float> fi(kNfft, 0.0f);
    const int n = static_cast<int>(sig.size());
    for (int i = 0; i < kNfft; ++i) {
        const int p = offset + i;
        if (p >= 0 && p < n) {
            fr[i] = sig[p] * win[i];
        }
    }
    fft.forward(fr, fi);
    re.assign(fr.begin(), fr.begin() + kBins);
    im.assign(fi.begin(), fi.begin() + kBins);
}

using SessionPtr = std::unique_ptr<Ort::Session>;

// Windows 上 ONNX Runtime 只接受宽字符路径。
SessionPtr make_session(const Ort::Env & env, const std::string & path,
                        const Ort::SessionOptions & options) {
#if defined(_WIN32)
    const int wide_len = MultiByteToWideChar(CP_UTF8, 0, path.c_str(),
                                             static_cast<int>(path.size()), nullptr, 0);
    std::wstring wide(static_cast<size_t>(wide_len), L'\0');
    MultiByteToWideChar(CP_UTF8, 0, path.c_str(), static_cast<int>(path.size()),
                        wide.data(), wide_len);
    return std::make_unique<Ort::Session>(env, wide.c_str(), options);
#else
    return std::make_unique<Ort::Session>(env, path.c_str(), options);
#endif
}

std::vector<float> run_session(Ort::Session & session, const char * input_name,
                               const char * output_name, std::vector<float> & input) {
    const std::array<int64_t, 4> shape{2, 1, kChunkFrames, kModelBins};
    auto memory = Ort::MemoryInfo::CreateCpu(OrtArenaAllocator, OrtMemTypeDefault);
    Ort::Value tensor = Ort::Value::CreateTensor<float>(memory, input.data(), input.size(),
                                                        shape.data(), shape.size());
    const char * in_names[] = {input_name};
    const char * out_names[] = {output_name};
    auto outputs = session.Run(Ort::RunOptions{nullptr}, in_names, &tensor, 1, out_names, 1);
    const size_t count = outputs[0].GetTensorTypeAndShapeInfo().GetElementCount();
    std::vector<float> out(count, 0.0f);
    std::memcpy(out.data(), outputs[0].GetTensorData<float>(), count * sizeof(float));
    return out;
}

}  // namespace

struct SpleeterSeparator::Impl {
    Ort::Env env{ORT_LOGGING_LEVEL_ERROR, "selenode_aligner"};
    Ort::SessionOptions options;
    SessionPtr vocals;
    SessionPtr accompaniment;
    std::string vocals_in;
    std::string vocals_out;
    std::string accompaniment_in;
    std::string accompaniment_out;
    bool ready = false;
};

SpleeterSeparator::SpleeterSeparator() : impl_(std::make_unique<Impl>()) {}

SpleeterSeparator::~SpleeterSeparator() = default;

namespace {

bool read_session_names(Ort::Session & session, const char * tag, std::string * in_name,
                        std::string * out_name, std::string * err) {
    Ort::AllocatorWithDefaultOptions allocator;
    if (session.GetInputCount() != 1 || session.GetOutputCount() != 1) {
        *err = std::string(tag) + " 模型的输入/输出数量不是 1";
        return false;
    }
    auto in = session.GetInputNameAllocated(0, allocator);
    auto out = session.GetOutputNameAllocated(0, allocator);
    *in_name = in.get();
    *out_name = out.get();
    return true;
}

}  // namespace

bool SpleeterSeparator::load(const std::string & vocals_path,
                             const std::string & accompaniment_path, int threads,
                             std::string * err) {
    if (vocals_path.empty() || accompaniment_path.empty()) {
        *err = "缺少 vocals / accompaniment 权重路径";
        return false;
    }
    impl_->options.SetGraphOptimizationLevel(GraphOptimizationLevel::ORT_ENABLE_ALL);
    impl_->options.SetIntraOpNumThreads(threads > 0 ? threads : 4);
    impl_->options.SetInterOpNumThreads(1);
    try {
        impl_->vocals = make_session(impl_->env, vocals_path, impl_->options);
        impl_->accompaniment = make_session(impl_->env, accompaniment_path, impl_->options);
        if (!read_session_names(*impl_->vocals, "vocals", &impl_->vocals_in,
                                &impl_->vocals_out, err) ||
            !read_session_names(*impl_->accompaniment, "accompaniment",
                                &impl_->accompaniment_in, &impl_->accompaniment_out, err)) {
            return false;
        }
    } catch (const Ort::Exception & e) {
        *err = std::string("装载 ONNX 会话失败: ") + e.what();
        return false;
    }
    impl_->ready = true;
    return true;
}

bool SpleeterSeparator::separate_vocals_16k(const StereoAudio & in, std::vector<float> * out,
                                            std::string * err) {
    if (!impl_->ready) {
        *err = "人声分离模型未装载";
        return false;
    }
    std::vector<float> left = in.sample_rate == kModelRate
                                  ? in.left
                                  : resample(in.left, in.sample_rate, kModelRate);
    std::vector<float> right = in.sample_rate == kModelRate
                                   ? in.right
                                   : resample(in.right, in.sample_rate, kModelRate);
    const size_t n = std::min(left.size(), right.size());
    left.resize(n);
    right.resize(n);
    if (n == 0) {
        *err = "音频为空";
        return false;
    }

    const int n_frames = n >= kNfft ? static_cast<int>((n - kNfft) / kHop + 1) : 1;
    const int num_chunks = (n_frames + kChunkFrames - 1) / kChunkFrames;
    const size_t out_len = static_cast<size_t>(n_frames - 1) * kHop + kNfft;

    std::vector<float> acc_left(out_len, 0.0f);
    std::vector<float> acc_right(out_len, 0.0f);
    std::vector<float> win_acc(out_len, 0.0f);

    const std::vector<float> win = hann_periodic(kNfft);
    const Fft fft(kNfft);

    const int model_plane = kChunkFrames * kModelBins;
    std::vector<float> input(2 * model_plane, 0.0f);
    std::vector<float> re_left, im_left, re_right, im_right;
    std::vector<float> tmp_re(kNfft), tmp_im(kNfft);

    for (int chunk = 0; chunk < num_chunks; ++chunk) {
        const int first = chunk * kChunkFrames;
        const int frames = std::min(kChunkFrames, n_frames - first);

        re_left.resize(static_cast<size_t>(frames) * kBins);
        im_left.resize(static_cast<size_t>(frames) * kBins);
        re_right.resize(static_cast<size_t>(frames) * kBins);
        im_right.resize(static_cast<size_t>(frames) * kBins);
        std::fill(input.begin(), input.end(), 0.0f);

        for (int f = 0; f < frames; ++f) {
            const int frame_index = first + f;
            const int offset = frame_index * kHop;
            std::vector<float> fr(kBins), fi(kBins);
            stft_frame(left, offset, win, fft, fr, fi);
            std::copy(fr.begin(), fr.end(), re_left.begin() + static_cast<size_t>(f) * kBins);
            std::copy(fi.begin(), fi.end(), im_left.begin() + static_cast<size_t>(f) * kBins);
            stft_frame(right, offset, win, fft, fr, fi);
            std::copy(fr.begin(), fr.end(), re_right.begin() + static_cast<size_t>(f) * kBins);
            std::copy(fi.begin(), fi.end(), im_right.begin() + static_cast<size_t>(f) * kBins);

            for (int b = 0; b < kModelBins; ++b) {
                const size_t src = static_cast<size_t>(f) * kBins + b;
                input[static_cast<size_t>(f) * kModelBins + b] =
                    std::sqrt(re_left[src] * re_left[src] + im_left[src] * im_left[src]);
                input[model_plane + static_cast<size_t>(f) * kModelBins + b] =
                    std::sqrt(re_right[src] * re_right[src] + im_right[src] * im_right[src]);
            }
        }

        std::vector<float> vocals;
        std::vector<float> accompaniment;
        try {
            vocals = run_session(*impl_->vocals, impl_->vocals_in.c_str(),
                                 impl_->vocals_out.c_str(), input);
            accompaniment = run_session(*impl_->accompaniment,
                                        impl_->accompaniment_in.c_str(),
                                        impl_->accompaniment_out.c_str(), input);
        } catch (const Ort::Exception & e) {
            *err = std::string("人声分离推理失败: ") + e.what();
            return false;
        }

        for (int f = 0; f < frames; ++f) {
            const size_t frame_start = static_cast<size_t>(f) * kModelBins;
            const size_t offset = static_cast<size_t>(first + f) * kHop;
            for (int ch = 0; ch < 2; ++ch) {
                const size_t plane = static_cast<size_t>(ch) * model_plane;
                const std::vector<float> & src_re = ch == 0 ? re_left : re_right;
                const std::vector<float> & src_im = ch == 0 ? im_left : im_right;
                for (int b = 0; b < kModelBins; ++b) {
                    const float v = vocals[plane + frame_start + b];
                    const float a = accompaniment[plane + frame_start + b];
                    const float v2 = v * v;
                    const float denom = v2 + a * a + 1e-10f;
                    const float mask = (v2 + 5e-11f) / denom;
                    const size_t s = static_cast<size_t>(f) * kBins + b;
                    tmp_re[b] = mask * src_re[s];
                    tmp_im[b] = mask * src_im[s];
                }
                for (int b = kModelBins; b < kNfft; ++b) {
                    tmp_re[b] = 0.0f;
                    tmp_im[b] = 0.0f;
                }
                fft.inverse(tmp_re, tmp_im);
                std::vector<float> & acc = ch == 0 ? acc_left : acc_right;
                for (int i = 0; i < kNfft; ++i) {
                    const size_t p = offset + i;
                    if (p >= out_len) {
                        break;
                    }
                    acc[p] += tmp_re[i] * win[i];
                    if (ch == 0) {
                        win_acc[p] += win[i] * win[i];
                    }
                }
            }
        }
    }

    std::vector<float> mono(out_len, 0.0f);
    for (size_t i = 0; i < out_len; ++i) {
        // 首尾各有一小段只有一帧覆盖（窗函数值趋近 0），直接归一化会放大成
        // 满量程脉冲，这里按累积窗能量设下限，丢弃这段不可靠的边缘。
        const float norm = win_acc[i] >= 0.1f ? 1.0f / win_acc[i] : 0.0f;
        mono[i] = 0.5f * (acc_left[i] + acc_right[i]) * norm;
    }
    *out = resample(mono, kModelRate, kTargetRate);
    return true;
}

bool load_wav(const std::string & path, StereoAudio * out, std::string * err) {
    std::ifstream file = selenode_aligner::open_binary(path);
    if (!file.is_open()) {
        *err = "无法打开 WAV: " + path;
        return false;
    }
    file.seekg(0, std::ios::end);
    const std::streamoff size = file.tellg();
    file.seekg(0, std::ios::beg);
    if (size < 12) {
        *err = "WAV 文件过短";
        return false;
    }
    std::vector<char> raw(static_cast<size_t>(size));
    file.read(raw.data(), size);

    if (std::memcmp(raw.data(), "RIFF", 4) != 0 || std::memcmp(raw.data() + 8, "WAVE", 4) != 0) {
        *err = "不是 RIFF/WAVE 文件";
        return false;
    }

    uint16_t format = 0;
    uint16_t channels = 0;
    uint32_t sample_rate = 0;
    uint16_t bits = 0;
    const char * data = nullptr;
    size_t data_size = 0;

    size_t pos = 12;
    while (pos + 8 <= raw.size()) {
        const char * id = raw.data() + pos;
        uint32_t chunk_size = 0;
        std::memcpy(&chunk_size, raw.data() + pos + 4, 4);
        const size_t body = pos + 8;
        if (body + chunk_size > raw.size()) {
            chunk_size = static_cast<uint32_t>(raw.size() - body);
        }
        if (std::memcmp(id, "fmt ", 4) == 0 && chunk_size >= 16) {
            std::memcpy(&format, raw.data() + body, 2);
            std::memcpy(&channels, raw.data() + body + 2, 2);
            std::memcpy(&sample_rate, raw.data() + body + 4, 4);
            std::memcpy(&bits, raw.data() + body + 14, 2);
            if (format == 0xFFFE && chunk_size >= 40) {
                std::memcpy(&format, raw.data() + body + 24, 2);
            }
        } else if (std::memcmp(id, "data", 4) == 0) {
            data = raw.data() + body;
            data_size = chunk_size;
        }
        pos = body + chunk_size + (chunk_size & 1);
    }

    if (data == nullptr || channels < 1 || sample_rate == 0) {
        *err = "WAV 缺少 fmt/data 块";
        return false;
    }
    if (!((format == 1 && bits == 16) || (format == 3 && bits == 32))) {
        *err = "仅支持 16 位 PCM 或 32 位浮点 WAV";
        return false;
    }

    const size_t bytes_per_sample = bits / 8;
    const size_t frames = data_size / (bytes_per_sample * channels);
    out->sample_rate = static_cast<int>(sample_rate);
    out->left.assign(frames, 0.0f);
    out->right.assign(frames, 0.0f);

    for (size_t i = 0; i < frames; ++i) {
        float values[2] = {0.0f, 0.0f};
        for (int ch = 0; ch < 2; ++ch) {
            const int src_ch = channels == 1 ? 0 : ch;
            const size_t idx = (i * channels + src_ch) * bytes_per_sample;
            if (format == 1) {
                int16_t v = 0;
                std::memcpy(&v, data + idx, 2);
                values[ch] = static_cast<float>(v) / 32768.0f;
            } else {
                std::memcpy(&values[ch], data + idx, 4);
            }
        }
        out->left[i] = values[0];
        out->right[i] = values[1];
    }
    return true;
}

std::vector<float> resample(const std::vector<float> & in, int in_rate, int out_rate) {
    if (in.empty() || in_rate <= 0 || out_rate <= 0 || in_rate == out_rate) {
        return in;
    }
    const double ratio = static_cast<double>(out_rate) / in_rate;
    const size_t out_n = static_cast<size_t>(std::llround(in.size() * ratio));
    std::vector<float> out(out_n, 0.0f);
    const int taps = 16;
    const double cutoff = 0.5 * std::min(1.0, ratio) * 0.98;

    for (size_t i = 0; i < out_n; ++i) {
        const double t = static_cast<double>(i) / ratio;
        const long center = static_cast<long>(std::floor(t));
        double sum = 0.0;
        double weight = 0.0;
        for (int k = -taps + 1; k <= taps; ++k) {
            const long idx = center + k;
            if (idx < 0 || idx >= static_cast<long>(in.size())) {
                continue;
            }
            const double x = t - static_cast<double>(idx);
            if (std::fabs(x) >= taps) {
                continue;
            }
            const double y = 2.0 * cutoff * x;
            const double sinc = (std::fabs(y) < 1e-9) ? 1.0 : std::sin(kPi * y) / (kPi * y);
            const double window = 0.5 + 0.5 * std::cos(kPi * x / taps);
            const double h = sinc * window;
            sum += in[idx] * h;
            weight += h;
        }
        out[i] = weight != 0.0 ? static_cast<float>(sum / weight) : 0.0f;
    }
    return out;
}

}  // namespace selenode_audio
