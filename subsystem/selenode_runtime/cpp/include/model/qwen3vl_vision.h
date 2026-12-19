// Qwen3-VL 视觉塔（mmproj / projector_type = qwen3vl_merger）。
//
// 27 层 ViT：16x16 patch 卷积（两路时间合并权重求和）→ 学习位置（双线性
// ALIGN_CORNERS 插值）→ 2x2 block-major 空间合并 → 视觉全注意力 → GELU FFN；
// 最后 post_ln 与 merger 输出主特征，8/16/24 层额外输出 deepstack 特征。
// 每个图像 token 输出 (1 + deepstack 层数) * n_embd_out 维，供文本模型直接
// 替换对应位置的嵌入（主特征在前，deepstack 依次在后）。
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

class Qwen3VLVisionEncoder {
public:
    Qwen3VLVisionEncoder();
    ~Qwen3VLVisionEncoder();

    Qwen3VLVisionEncoder(const Qwen3VLVisionEncoder&) = delete;
    Qwen3VLVisionEncoder& operator=(const Qwen3VLVisionEncoder&) = delete;

    channel::Status load(const std::string& mmproj_path, const std::string& backend, int threads);
    // 从 Priori-Routing 单文件的 vision 分区视图装载（张量与元数据已去掉分区前缀）。
    channel::Status load_from_file(const GgufFile* file, const std::string& backend, int threads);
    void unload();

    // 编码一张已完成通用归一化的图片（RGB、行主序）。按 Qwen 的 smart_resize
    // 规则缩放到 patch 网格（32 对齐、8192~4194304 像素），再走视觉塔。
    // out 为 n_tokens 行、每行 feature_dim() 个 float；grid_w/grid_h 为合并后的
    // token 网格（列、行）。
    channel::Status encode_image(const uint8_t* rgb, int width, int height,
                                 std::vector<float>* out, int* n_tokens, int* grid_w,
                                 int* grid_h);

    int feature_dim() const { return feature_dim_; }
    const std::string& backend() const { return backend_name_; }

private:
    struct Layer {
        Tensor ln1_w;
        Tensor ln1_b;
        Tensor ln2_w;
        Tensor ln2_b;
        Tensor qkv_w;
        Tensor qkv_b;
        Tensor out_w;
        Tensor out_b;
        Tensor ffn_up_w;
        Tensor ffn_up_b;
        Tensor ffn_down_w;
        Tensor ffn_down_b;
    };

    // 一路 deepstack 投影：取第 layer 层的隐藏状态，归一化后投影到文本维度。
    struct Deepstack {
        int layer = 0;
        Tensor norm_w;
        Tensor norm_b;
        Tensor fc1_w;
        Tensor fc1_b;
        Tensor fc2_w;
        Tensor fc2_b;
    };

    Tensor build_graph(Context& ctx, const Tensor& inp_raw, const Tensor& tok_order,
                       const Tensor& pos_embd, const Tensor& rope_pos, int n_patch,
                       int n_tokens);

    std::unique_ptr<Context> weights_;
    SharedBackend gpu_;
    SharedBackend cpu_;
    Buffer weights_buf_;
    std::unique_ptr<Scheduler> sched_;
    std::string backend_name_ = "cpu";
    int threads_ = 0;

    Tensor patch_w0_;
    Tensor patch_w1_;
    Tensor patch_bias_;
    std::vector<Layer> layers_;
    Tensor post_ln_w_;
    Tensor post_ln_b_;
    std::vector<Deepstack> deepstack_;
    Tensor mm0_w_;
    Tensor mm0_b_;
    Tensor mm2_w_;
    Tensor mm2_b_;

    // 学习位置表（GGUF 里的原始 F32，[n_embd, n_pos_side^2]），在主机侧做插值。
    std::vector<float> pos_table_;

    int patch_ = 16;
    int merge_ = 2;
    int n_layer_ = 0;
    int n_embd_ = 0;       // 视觉隐藏维度（1152）
    int n_ff_ = 0;         // 视觉 FFN 宽度（4304）
    int n_head_ = 0;       // 视觉注意力头数（16）
    int d_head_ = 0;       // 每头维度（72）
    int n_embd_out_ = 0;   // 文本隐藏维度（4096）
    int n_pos_side_ = 0;   // 学习位置表边长（48）
    int feature_dim_ = 0;  // 每个 token 输出维度 = n_embd_out * (1 + deepstack 数)
    float eps_ = 1e-6f;
    float image_mean_[3] = {0.5f, 0.5f, 0.5f};
    float image_std_[3] = {0.5f, 0.5f, 0.5f};
};

} // namespace selenode::model
