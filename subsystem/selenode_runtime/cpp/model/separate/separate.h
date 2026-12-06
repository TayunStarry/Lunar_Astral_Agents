// separate.h —— Spleeter 2-stems（vocals / accompaniment）人声分离。
//
// 模型是官方 Spleeter 2stems 的 ONNX 导出（k2-fsa/sherpa-onnx 附带元数据版本），
// 输入为幅度谱 [2, num_splits, 512, 1024]，输出为同样形状的幅度估计；
// 两者幅度平方做 Wiener 比例掩码后再乘回原始复频谱，逆变换得到人声波形。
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

    // 装载 vocals / accompaniment 两个 ONNX 会话。
    bool load(const std::string & vocals_path, const std::string & accompaniment_path,
              int threads, std::string * err);

    // 分离并输出 16kHz 单声道人声。
    bool separate_vocals_16k(const StereoAudio & in, std::vector<float> * out, std::string * err);

private:
    struct Impl;
    std::unique_ptr<Impl> impl_;
};

}  // namespace selenode_audio

#endif  // SELENODE_ALIGNER_SEPARATE_H
