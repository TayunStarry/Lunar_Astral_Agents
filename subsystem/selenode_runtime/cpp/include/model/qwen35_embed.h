// PR11 残差投影器 / 对齐器（文本嵌入与图像嵌入共用同一结构）。
//
// 结构：x_norm = normalize(x) -> LayerNorm -> Linear(dim→hidden) -> GELU(exact)
//       -> Linear(hidden→dim)，残差 x_norm + net(x_norm) 后再 L2 归一化。
// 与 PR10 ResidualProjector 数值等价；权重由 embed.text / embed.image 模块分区提供。
#pragma once

#include "channel/text_channel.h"

#include <string>
#include <vector>

namespace selenode {
class GgufFile;
}

namespace selenode::model {

class Qwen35ResidualProjector {
public:
    Qwen35ResidualProjector();
    ~Qwen35ResidualProjector();

    Qwen35ResidualProjector(const Qwen35ResidualProjector&) = delete;
    Qwen35ResidualProjector& operator=(const Qwen35ResidualProjector&) = delete;

    // 从已打开的分区视图装载（expected_kind: "text" / "image"）。
    channel::Status load_from_file(const GgufFile* file, int expected_dim,
                                   const std::string& expected_kind);
    void unload();

    bool loaded() const { return loaded_; }
    int dim() const { return dim_; }
    int hidden() const { return hidden_; }

    // 输入 raw 向量（dim）；按模块契约完成输入归一化 → 残差网络 → 输出归一化。
    void apply(const float* x, float* out) const;

private:
    bool loaded_ = false;
    int dim_ = 0;
    int hidden_ = 0;
    float eps_ = 1e-5f;
    bool normalize_input_ = true;
    bool normalize_output_ = true;
    std::vector<float> ln_w_, ln_b_;
    std::vector<float> fc1_w_, fc1_b_;
    std::vector<float> fc2_w_, fc2_b_;
};

}  // namespace selenode::model