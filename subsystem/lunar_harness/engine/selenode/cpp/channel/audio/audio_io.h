// audio_io.h —— 对齐与分离共用的 WAV 读取与重采样（channel/audio 下的单一实现）。
#ifndef SELENODE_CHANNEL_AUDIO_IO_H
#define SELENODE_CHANNEL_AUDIO_IO_H

#include <string>
#include <vector>

namespace selenode_audio {

// 双声道浮点音频（采样率由调用方约定）。
struct StereoAudio {
    int sample_rate = 0;
    std::vector<float> left;
    std::vector<float> right;

    size_t frames() const { return left.size() < right.size() ? left.size() : right.size(); }
};

// 读取 16 位 PCM / 32 位浮点 WAV，单声道会复制成双声道。
bool load_wav(const std::string & path, StereoAudio * out, std::string * err);

// 重采样到指定采样率。
std::vector<float> resample(const std::vector<float> & in, int in_rate, int out_rate);

}  // namespace selenode_audio

#endif  // SELENODE_CHANNEL_AUDIO_IO_H
