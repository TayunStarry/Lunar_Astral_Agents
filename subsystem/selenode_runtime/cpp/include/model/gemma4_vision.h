// Gemma4 视觉投影（mmproj / projector_type = gemma4uv）。
//
// 编码器极浅：48x48 像素块 → LayerNorm → 线性投影 → 2D 学习位置 → LayerNorm
// → RMSNorm → 3840 维线性投影。输出直接作为文本模型的图像嵌入。
#pragma once

#include "selenode/channel/text_channel.h"
#include "selenode/foundation/backend.h"
#include "selenode/foundation/context.h"
#include "selenode/foundation/tensor.h"

#include <cstdint>
#include <memory>
#include <string>
#include <vector>

namespace selenode::model {

class Gemma4VisionEncoder {
public:
    Gemma4VisionEncoder();
    ~Gemma4VisionEncoder();

    Gemma4VisionEncoder(const Gemma4VisionEncoder&) = delete;
    Gemma4VisionEncoder& operator=(const Gemma4VisionEncoder&) = delete;

    channel::Status load(const std::string& mmproj_path, const std::string& backend, int threads);
    void unload();

    // image_chw：3 个平面依次排列（C 在外层），已归一化到 [0,1]；宽高必须是 patch 的整数倍。
    channel::Status encode(const std::vector<float>& image_chw, int width, int height,
                           std::vector<float>* out);

    // 编码一张已完成通用归一化的图片：RGB 三通道、行主序。先按 mtmd 的
    // gemma4uv 规则缩放到 patch 网格（边长 48 对齐、70~1120 个 patch），
    // 再归一化并投影。n_tokens 返回 patch 数。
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

    int patch_ = 48;
    int n_embd_in_ = 0;   // patch 展平维度（48*48*3）
    int n_embd_out_ = 0;  // 文本嵌入维度（3840）
    int max_pos_ = 0;
    int n_pos_tables_ = 2;
    float image_mean_[3] = {0.0f, 0.0f, 0.0f};
    float image_std_[3] = {1.0f, 1.0f, 1.0f};
    float eps_norm_ = 1e-5f;  // gemma4uv 的 LayerNorm eps
    float eps_rms_ = 1e-6f;
};

} // namespace selenode::model
