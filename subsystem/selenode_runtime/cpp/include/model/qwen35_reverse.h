// PR08v2 嵌入向量反向理解模块（reverse type）的 C++ 推理实现。
//
// 负责：
//   1. 从 GGUF（单文件 adapter.reverse 分区或独立文件）装载反向投影器与图文对齐器权重；
//   2. 图片原始视觉嵌入先经跨模态对齐器映射到文本嵌入空间（与文本向量同口径）；
//   3. 每个向量经“位置编码 + LayerNorm + MLP + GELU”投影为 K 个 soft token，
//      随后由 ht_chat 作为输入嵌入前缀（placeholder token 覆盖）直接送入主干，
//      不经过 token 文本中转，n-gram 全程关闭。
//
// 所有计算在宿主 CPU 完成，与训练侧 WindowReverseProjectorV2 / ImageTextAligner 的
// 前向定义逐项一致（PyTorch float32 权重按 [out, in] 行主序导出到 GGUF）。
#pragma once

#include "channel/text_channel.h"

#include <string>
#include <vector>

namespace selenode {
class GgufFile;
}

namespace selenode::model {

class Qwen35ReverseProjector {
public:
    Qwen35ReverseProjector();
    ~Qwen35ReverseProjector();

    Qwen35ReverseProjector(const Qwen35ReverseProjector&) = delete;
    Qwen35ReverseProjector& operator=(const Qwen35ReverseProjector&) = delete;

    channel::Status load(const std::string& gguf_path, int expected_dim);
    channel::Status load_from_file(const GgufFile* file, int expected_dim);
    void unload();

    bool loaded() const { return loaded_; }
    int dim() const { return dim_; }
    int k() const { return k_; }
    bool has_aligner() const { return has_aligner_; }

    // 输入 n 个向量（行主序 [n, dim]），返回 [n * k, dim] 的 soft token 嵌入。
    // image=true 时先应用跨模态对齐器（若已装载）。
    channel::Status project(const float* vectors, int n_vectors, bool image,
                            std::vector<float>* soft_tokens) const;

private:
    struct Linear {
        int in = 0;
        int out = 0;
        std::vector<float> weight;  // [out, in] 行主序
        std::vector<float> bias;    // [out]
    };
    struct LayerNorm {
        int dim = 0;
        std::vector<float> weight;
        std::vector<float> bias;
    };

    bool linear_layers_valid(const Linear& l) const {
        return l.in > 0 && l.out > 0 &&
               l.weight.size() == static_cast<size_t>(l.in) * static_cast<size_t>(l.out) &&
               l.bias.size() == static_cast<size_t>(l.out);
    }
    bool norm_layers_valid(const LayerNorm& n) const {
        return n.dim > 0 && n.weight.size() == static_cast<size_t>(n.dim) &&
               n.bias.size() == static_cast<size_t>(n.dim);
    }

    int dim_ = 0;
    int k_ = 0;
    int hidden_ = 0;
    int aligner_hidden_ = 0;
    bool has_aligner_ = false;
    LayerNorm proj_ln_;
    Linear proj_fc1_;
    Linear proj_fc2_;
    LayerNorm aln_ln_;
    Linear aln_fc1_;
    Linear aln_fc2_;
    bool loaded_ = false;
};

}  // namespace selenode::model