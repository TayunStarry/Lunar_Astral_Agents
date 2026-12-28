// PR11 逐向量反向理解概念模块（reverse.concept）。
//
// 输入单个 1024 维 L2 语义向量，输出：
//   - 模态专属概念头（image_head / text_head）Sigmoid 多标签概率；
//   - 按阈值 / 泛词过滤 / 子串去重选出的语义概念列表；
//   - 同模态训练语义记忆库中余弦最相近的 top1 参考文本及其相似度。
// 语言化由上层引擎把概念与记忆参考填入固定提示词，再调用同一 main core 生成。
#pragma once

#include "channel/text_channel.h"

#include <string>
#include <unordered_set>
#include <vector>

namespace selenode {
class GgufFile;
}

namespace selenode::model {

class Qwen35ConceptReverse {
public:
    struct Result {
        std::string modality;                 // auto | image | text
        std::vector<std::string> concepts;    // 选出的语义概念（最多 max_concepts）
        std::string memory_ref;               // 同模态 top1 训练语义记忆文本
        float memory_similarity = 0.0f;       // 与 top1 记忆向量的余弦相似度
        float top_concept_prob = 0.0f;        // 最高概念概率（诊断）
    };

    Qwen35ConceptReverse();
    ~Qwen35ConceptReverse();

    Qwen35ConceptReverse(const Qwen35ConceptReverse&) = delete;
    Qwen35ConceptReverse& operator=(const Qwen35ConceptReverse&) = delete;

    channel::Status load_from_file(const GgufFile* file, int expected_dim);
    void unload();

    bool loaded() const { return loaded_; }
    int dim() const { return dim_; }
    int concept_count() const { return concept_count_; }

    // 单向量推理：vector 为 dim 维原始向量（内部 L2 归一化）；modality ∈ auto/image/text。
    channel::Status infer(const float* vector, const std::string& modality, Result* out) const;

private:
    struct ConceptHead {
        std::vector<float> ln_w, ln_b;
        std::vector<float> fc1_w, fc1_b;
        std::vector<float> fc2_w, fc2_b;
        std::vector<float> fc3_w, fc3_b;
    };

    void run_head(const ConceptHead& head, const std::vector<float>& x,
                  std::vector<float>* probs) const;
    std::vector<std::string> select_concepts(const std::vector<float>& probs) const;
    void lookup_memory(const std::vector<float>& v, const std::string& modality,
                       std::string* text, float* similarity) const;

    bool loaded_ = false;
    int dim_ = 0;
    int hidden_ = 0;
    int concept_count_ = 0;
    float threshold_ = 0.35f;
    int max_concepts_ = 6;
    int memory_chars_ = 90;
    int max_new_ = 64;
    std::vector<std::string> lexicon_;
    std::unordered_set<std::string> generic_;
    std::vector<std::string> image_texts_;
    std::vector<std::string> text_texts_;
    std::vector<float> image_vectors_;  // [count, dim]
    std::vector<float> text_vectors_;   // [count, dim]
    ConceptHead image_head_;
    ConceptHead text_head_;
};

}  // namespace selenode::model