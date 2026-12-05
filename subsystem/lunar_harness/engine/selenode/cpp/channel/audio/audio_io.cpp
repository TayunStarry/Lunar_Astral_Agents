// audio_io.cpp —— 对齐与分离共用的 WAV 读取与重采样。
//
// 只保留一份实现：主库（强制对齐）与分离侧车都链接本文件，
// 不再各自维护一份 WAV 解析与重采样。
#include "audio_io.h"

#include <algorithm>
#include <cmath>
#include <cstdint>
#include <cstring>
#include <fstream>
#include <vector>

#include "windows_path.h"

namespace selenode_audio {
namespace {

constexpr double kPi = 3.14159265358979323846;

}  // namespace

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
