// separate.h —— Spleeter 2-stems（vocals / accompaniment）人声分离。
//
// 权重是单个 F16 GGUF（Spleeter 2stems 转换后由 tools/convert_spleeter 产出）：
// 输入为幅度谱 [2, 1, 512, 1024]，输出为同样形状的幅度估计；两者幅度平方做
// Wiener 比例掩码后再乘回原始复频谱，逆变换得到人声波形。
#ifndef SELENODE_ALIGNER_SEPARATE_H
#define SELENODE_ALIGNER_SEPARATE_H

#include <memory>
#include <string>
#include <vector>

#include "audio_io.h"

namespace selenode_audio {

class SpleeterSeparator {
public:
    SpleeterSeparator();
    ~SpleeterSeparator();

    SpleeterSeparator(const SpleeterSeparator &) = delete;
    SpleeterSeparator & operator=(const SpleeterSeparator &) = delete;

    // 装载 Spleeter 2stems 的 F16 GGUF（两个 stem 在同一份权重里）。
    bool load(const std::string & gguf_path, int threads, std::string * err);

    // 分离并输出 16kHz 单声道人声。
    bool separate_vocals_16k(const StereoAudio & in, std::vector<float> * out, std::string * err);

private:
    struct Impl;
    std::unique_ptr<Impl> impl_;
};

}  // namespace selenode_audio

#endif  // SELENODE_ALIGNER_SEPARATE_H
