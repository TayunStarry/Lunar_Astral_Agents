// Gemma4 视觉投影（mmproj）。支持两种 projector_type：
//   - gemma4uv（12B）：48x48 像素块 → LayerNorm → 线性投影 → 2D 学习位置 → LayerNorm
//     → RMSNorm → 线性投影，输出直接作为文本模型的图像嵌入；
//   - gemma4v（E4B/E2B）：16x16 patch 卷积嵌入 + 2D 学习位置 + 2D RoPE 的 16 层双向
//     Transformer 视觉塔，3x3 平均池化后经 RMSNorm + 线性投影输出图像嵌入。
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

class Gemma4VisionEncoder {
public:
    Gemma4VisionEncoder();
    ~Gemma4VisionEncoder();

    Gemma4VisionEncoder(const Gemma4VisionEncoder&) = delete;
    Gemma4VisionEncoder& operator=(const Gemma4VisionEncoder&) = delete;

    channel::Status load(const std::string& mmproj_path, const std::string& backend, int threads);
    void unload();

    // EmbeddingGemma 2 的 gemma4v 变体：FFN 用 gelu_quick，图像按 mtmd smart_resize
    // 的 70~256 soft token 规则等比缩放并黑边填充（与 llama-server 默认口径一致）。
    void set_embedding_gemma2(bool enabled) { embedding_gemma2_ = enabled; }

    // image_chw：3 个平面依次排列（C 在外层）。gemma4uv 要求已归一化到 [0,1]，
    // gemma4v 要求已缩放到 [-1,1]；宽高必须是 patch 的整数倍。
    channel::Status encode(const std::vector<float>& image_chw, int width, int height,
                           std::vector<float>* out);

    // 编码一张已按通用规则归一化的图片：RGB 三通道、行主序。按各自 projector 的
    // 预处理规则缩放（gemma4uv：边长 48 对齐、70~1120 个 patch；gemma4v：边长 48 对齐、
    // 最多 280 个 soft token），再编码并投影。n_tokens 返回输出嵌入数量。
    channel::Status encode_image(const uint8_t* rgb, int width, int height,
                                 std::vector<float>* out, int* n_tokens);

    int patch_size() const { return patch_; }
    int projection_dim() const { return n_embd_out_; }
    int max_positions() const { return max_pos_; }
    const std::string& backend() const { return backend_name_; }

private:
    // 构建整张投影图并返回最终张量（[n_embd_out, n_patches]）。
    Tensor build_projector(Context& ctx, const Tensor& inp_raw, const Tensor& pos_x,
                           const Tensor& pos_y, int n_patches);

    // gemma4v 视觉塔（详见 gemma4_vision.cpp）。
    struct TVLayer {
        Tensor ln1;
        Tensor ln2;
        Tensor attn_q;
        Tensor attn_k;
        Tensor attn_v;
        Tensor attn_out;
        Tensor attn_q_norm;
        Tensor attn_k_norm;
        Tensor attn_post_norm;
        Tensor ffn_post_norm;
        Tensor ffn_gate;
        Tensor ffn_up;
        Tensor ffn_down;
    };
    struct TVInputs {
        Tensor inp_raw;
        Tensor pos_x;
        Tensor pos_y;
        Tensor cos_x;
        Tensor sin_x;
        Tensor cos_y;
        Tensor sin_y;
        std::vector<Tensor> pool_ids;  // 9 个 1D I32，各 n_tokens
    };

    channel::Status load_gemma4v(const GgufFile& file, const std::string& backend, int threads);
    TVInputs create_tv_inputs(Context& ctx, int width, int height, int n_patches, int n_tokens);
    Tensor build_tv_patch(Context& ctx, const Tensor& inp_raw, const Tensor& pos_x,
                          const Tensor& pos_y, int n_patches);
    Tensor build_tv_layer(Context& ctx, const Tensor& cur, const Tensor& cos_x,
                          const Tensor& sin_x, const Tensor& cos_y, const Tensor& sin_y,
                          const TVLayer& layer, int n_patches);
    Tensor apply_tv_rope(Context& ctx, const Tensor& x, const Tensor& cos_x,
                         const Tensor& sin_x, const Tensor& cos_y, const Tensor& sin_y,
                         int n_patches);
    Tensor build_tv_head(Context& ctx, const Tensor& cur, const std::vector<Tensor>& pool_ids,
                         int n_patches, int n_tokens);
    Tensor build_gemma4v_graph(Context& ctx, const TVInputs& in, int n_patches, int n_tokens);
    channel::Status encode_gemma4v(const std::vector<float>& image_chw, int width, int height,
                                   std::vector<float>* out, int* n_tokens);
    channel::Status encode_image_gemma4v(const uint8_t* rgb, int width, int height,
                                         std::vector<float>* out, int* n_tokens);

    std::unique_ptr<Context> weights_;
    SharedBackend gpu_;
    SharedBackend cpu_;
    Buffer weights_buf_;
    std::unique_ptr<Scheduler> sched_;
    std::string backend_name_ = "cpu";
    int threads_ = 0;

    Tensor patch_embd_;
    Tensor patch_bias_;
    Tensor norm1_w_;
    Tensor norm1_b_;
    Tensor norm2_w_;
    Tensor norm2_b_;
    Tensor norm3_w_;
    Tensor norm3_b_;
    Tensor pos_embd_;
    Tensor mm_input_proj_;

    // gemma4v 视觉塔参数与权重
    bool is_gemma4v_ = false;
    bool embedding_gemma2_ = false;
    std::vector<TVLayer> tv_layers_;
    int n_embd_ = 0;      // gemma4v 隐藏维度（768）
    int tv_n_layer_ = 0;
    int tv_n_head_ = 0;
    int tv_n_ff_ = 0;
    int tv_head_dim_ = 0;

    int patch_ = 48;
    int n_embd_in_ = 0;   // patch 展平维度（gemma4uv: 48*48*3；gemma4v: 16*16*3）
    int n_embd_out_ = 0;  // 文本嵌入维度（12B: 3840；E4B: 2560；E2B: 1536）
    int max_pos_ = 0;
    int n_pos_tables_ = 2;
    float image_mean_[3] = {0.0f, 0.0f, 0.0f};
    float image_std_[3] = {1.0f, 1.0f, 1.0f};
    float eps_norm_ = 1e-5f;  // gemma4uv 的 LayerNorm eps
    float eps_rms_ = 1e-6f;
};

} // namespace selenode::model
