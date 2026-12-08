// separate.cpp —— Spleeter 2-stems 人声分离的前后端处理。
//
// 前/后处理与 sherpa-onnx 的 spleeter 实现保持一致：
//   1. 44.1kHz 双声道，n_fft=4096 / hop=1024 / win=4096 / 周期 Hann / center=false；
//   2. 每帧取前 1024 个频点组成幅度谱，按 512 帧一组送入模型；
//   3. 掩码 = |v|² / (|v|² + |a|²)（带 1e-10 平滑），乘回原始复频谱后逆变换；
//   4. 只保留人声，重采样到 16kHz 单声道交给强制对齐。
//
// 分块逐段计算：每段独立做 STFT / 推理 / iSTFT，并按帧偏移做重叠相加，
// 因此内存占用与整曲时长无关。推理本身由 SpleeterNet（SN 内核 + F16 GGUF）完成。
#include "separate.h"

#include <algorithm>
#include <cmath>
#include <cstdint>
#include <cstring>
#include <vector>

#include "spleeter.h"

namespace selenode_audio {
namespace {

constexpr int kNfft = 4096;
constexpr int kHop = 1024;
constexpr int kBins = kNfft / 2 + 1;          // 2049
constexpr int kModelBins = kSpleeterBins;     // 模型只吃前 1024 个频点
constexpr int kChunkFrames = kSpleeterFrames; // 模型固定的时间轴长度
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

}  // namespace

struct SpleeterSeparator::Impl {
    SpleeterNet net;
    bool        ready = false;
};

SpleeterSeparator::SpleeterSeparator() : impl_(std::make_unique<Impl>()) {}

SpleeterSeparator::~SpleeterSeparator() = default;

bool SpleeterSeparator::load(const std::string & gguf_path, int threads, std::string * err) {
    if (gguf_path.empty()) {
        *err = "缺少人声分离权重路径";
        return false;
    }
    if (!impl_->net.load(gguf_path, threads, err)) {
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

        std::vector<float> vocals(2 * model_plane, 0.0f);
        std::vector<float> accompaniment(2 * model_plane, 0.0f);
        if (!impl_->net.run(input.data(), vocals.data(), accompaniment.data(), err)) {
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

}  // namespace selenode_audio
