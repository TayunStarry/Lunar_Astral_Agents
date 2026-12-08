// spleeter.h —— Spleeter 2stems（vocals / accompaniment）的 SN 内核实现。
//
// 模型是纯卷积 U-Net，两个 stem 的权重来自一份 F16 GGUF（由 tools/convert_spleeter
// 从 ONNX 导出转换而成）：
//   enc.0..5  Conv 5x5/2    通道 2→16→32→64→128→256→512（前 5 层带 BN 仿射）
//   dec.0..5  ConvTranspose 5x5/2 + bias + BN 仿射（BN 在 ReLU 之后，不能折叠）
//             输入通道 512→512→256→128→64→32，输出 256→128→64→32→16→1
//             跳连取编码器同层「BN 之前」的卷积输出，在通道维拼接
//   out       Conv 4x4 dilation 2 pad 3（1→2）→ sigmoid → 乘回输入幅度谱
//
// 输入/输出都是 [bins=1024, frames=512, ch=2] 的幅度谱（SN 维度顺序）。
// 图只在装载时按固定 chunk 形状构建一次，之后每块复用同一份 arena。
#ifndef SELENODE_ALIGNER_SPLEETER_H
#define SELENODE_ALIGNER_SPLEETER_H

#include <memory>
#include <string>

namespace selenode_audio {

constexpr int kSpleeterFrames = 512;
constexpr int kSpleeterBins   = 1024;
constexpr int kSpleeterChunks = 2;  // 声道数

class SpleeterNet {
public:
    SpleeterNet();
    ~SpleeterNet();

    SpleeterNet(const SpleeterNet &) = delete;
    SpleeterNet & operator=(const SpleeterNet &) = delete;

    // 装载 F16 GGUF；threads 为 CPU 后端线程数。
    bool load(const std::string & gguf_path, int threads, std::string * err);

    // mag 是 [ch=2][frame=512][bin=1024] 的幅度谱（平台面连续，帧内按 bin 递增），
    // 与 SN 张量 [bins, frames, ch] 的连续布局一致；输出按同样布局写回。
    bool run(const float * mag, float * vocals, float * accompaniment, std::string * err);

private:
    struct Impl;
    std::unique_ptr<Impl> impl_;
};

}  // namespace selenode_audio

#endif  // SELENODE_ALIGNER_SPLEETER_H
