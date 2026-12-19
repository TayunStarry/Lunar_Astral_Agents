// Qwen3-ASR 音频塔（mmproj / projector_type = qwen3a）。
//
// Whisper 式 log-mel（128 bin、n_fft 400、hop 160、16 kHz）→ 3 层 stride-2
// 卷积前端（每 100 帧一个 chunk、chunk 内 13 个位置）→ 18 层全注意力 ViT
// → MLP 投影到文本维度。每个 800 帧（8 秒）窗口独立前向，长音频按窗口拼接。
#pragma once

#include "channel/text_channel.h"
#include "foundation/backend.h"
#include "foundation/context.h"
#include "foundation/tensor.h"

#include <cstdint>
#include <memory>
#include <string>
#include <vector>

namespace selenode {
class GgufFile;
}

namespace selenode::model {

class Qwen3ASRAudioEncoder {
public:
    Qwen3ASRAudioEncoder();
    ~Qwen3ASRAudioEncoder();

    Qwen3ASRAudioEncoder(const Qwen3ASRAudioEncoder&) = delete;
    Qwen3ASRAudioEncoder& operator=(const Qwen3ASRAudioEncoder&) = delete;

    channel::Status load(const std::string& mmproj_path, const std::string& backend, int threads);
    // 从 Priori-Routing 单文件的 audio 分区视图装载。
    channel::Status load_from_file(const GgufFile* file, const std::string& backend, int threads);
    void unload();

    // 16 kHz 单声道 float PCM → n_tokens 行特征（每行 feature_dim 个 float）。
    channel::Status encode(const float* pcm, int n_samples, std::vector<float>* out, int* n_tokens);

    // WAV 字节 → 16 kHz 单声道 float PCM（PCM16 / IEEE float32）。
    static bool decode_wav(const uint8_t* data, size_t size, std::vector<float>* pcm);

    int feature_dim() const { return n_embd_out_; }
    const std::string& backend() const { return backend_name_; }

private:
    struct Layer {
        Tensor ln1_w;
        Tensor ln1_b;
        Tensor ln2_w;
        Tensor ln2_b;
        Tensor q_w;
        Tensor q_b;
        Tensor k_w;
        Tensor k_b;
        Tensor v_w;
        Tensor v_b;
        Tensor o_w;
        Tensor o_b;
        Tensor up_w;
        Tensor up_b;
        Tensor down_w;
        Tensor down_b;
    };

    // mel 为 [n_mel, n_frames]（帧快变），返回 n_tokens 行 feature_dim 特征。
    channel::Status encode_window(const std::vector<float>& mel, int n_frames, int n_out,
                                  std::vector<float>* out);
    Tensor build_stem_graph(Context& ctx, const Tensor& inp, const Tensor& pos,
                            int group_chunks);
    Tensor build_vit_graph(Context& ctx, const Tensor& tokens, int n_tokens);

    std::unique_ptr<Context> weights_;
    Backend gpu_;
    Backend cpu_;
    Buffer weights_buf_;
    std::unique_ptr<Scheduler> sched_;
    std::string backend_name_ = "cpu";
    int threads_ = 0;

    Tensor conv1_w_;
    Tensor conv1_b_;
    Tensor conv2_w_;
    Tensor conv2_b_;
    Tensor conv3_w_;
    Tensor conv3_b_;
    Tensor conv_out_w_;
    Tensor pos_table_;  // [n_embd, n_pos]
    Tensor post_ln_w_;
    Tensor post_ln_b_;
    std::vector<Layer> layers_;
    Tensor mlp1_w_;
    Tensor mlp1_b_;
    Tensor mlp2_w_;
    Tensor mlp2_b_;

    int n_mel_ = 128;
    int n_layer_ = 0;
    int n_embd_ = 0;
    int n_fft_ = 0;
    int n_head_ = 0;
    int d_head_ = 0;
    int n_embd_out_ = 0;
    int n_pos_ = 0;
    float eps_ = 1e-5f;

    // 前端固定参数（qwen3a）。
    static constexpr int kSampleRate = 16000;
    static constexpr int kFftSize = 400;
    static constexpr int kHop = 160;
    static constexpr int kChunkFrames = 100;
    static constexpr int kTokensPerChunk = 13;
    static constexpr int kWindowFrames = 800;

    std::vector<float> hann_;
    std::vector<float> dft_cache_;  // [2 * n_bins, n_fft]：窗口已折叠进 DFT 矩阵
    std::vector<float> filters_;    // [n_mel, n_fft/2+1]
};

} // namespace selenode::model
