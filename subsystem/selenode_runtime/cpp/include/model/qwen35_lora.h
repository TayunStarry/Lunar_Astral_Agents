// Qwen3.5 每请求 LoRA 会话。
//
// 这是新主干的独立训练契约，不接受旧 Qwen3 adapter 名称或维度。A/B 作用于
// 基础线性层的原始输入与输出：y = W*x + scale*B(A*x)。Hadamard 折叠只属于
// 基础 W 分支，不能套到新训练的 A/B 上。
#pragma once

#include "foundation/cpu_threads.h"
#include "channel/text_channel.h"
#include "foundation/context.h"
#include "foundation/tensor.h"

#include <cmath>
#include <cstdint>
#include <cstdio>
#include <map>
#include <memory>
#include <string>
#include <vector>

namespace selenode {
class GgufFile;
}

namespace selenode::model {

struct Qwen35LoraTarget {
    int layer = -1;
    std::string name;  // 例如 blk.3.attn_q.weight
    int input_dim = 0;
    int output_dim = 0;
};

class Qwen35LoraAdapter {
public:
    Qwen35LoraAdapter() = default;
    ~Qwen35LoraAdapter();

    Qwen35LoraAdapter(const Qwen35LoraAdapter&) = delete;
    Qwen35LoraAdapter& operator=(const Qwen35LoraAdapter&) = delete;

    // expected_targets 由 Qwen3.5 模型在完成基础权重形状校验后提供。
    channel::Status load(const std::string& gguf_path,
                         const std::vector<Qwen35LoraTarget>& expected_targets,
                         int threads);
    // 从 Priori-Routing 单文件的 lora.* 分区视图装载。
    channel::Status load_from_file(const GgufFile* file,
                                   const std::vector<Qwen35LoraTarget>& expected_targets,
                                   int threads);
    void unload();

    bool loaded() const { return loaded_; }
    const std::string& id() const { return id_; }
    const std::string& fingerprint() const { return fingerprint_; }
    float scale() const { return scale_; }
    int applied_targets() const { return static_cast<int>(weights_.size()); }
    int rank() const { return rank_; }
    // 每个 token 在所有已挂载目标上产生的 rank/output 激活宽度之和。
    int64_t activation_width_per_token() const;

    // 在当前前向 Context 中添加 LoRA 分支；target 必须属于本 adapter。
    // x 为 [input_dim, tokens]，base_output 为 [output_dim, tokens]。
    Tensor apply(Context& ctx, const std::string& target, const Tensor& x,
                 Tensor base_output, int tokens) const;

private:
    struct WeightPair {
        Tensor a;  // [input_dim, rank]
        Tensor b;  // [rank, output_dim]
        int rank = 0;
    };

    std::unique_ptr<Context> weight_ctx_;
    std::map<std::string, WeightPair> weights_;
    std::string id_;
    std::string fingerprint_;
    float scale_ = 1.0f;
    int rank_ = 0;
    int64_t activation_width_ = 0;
    int threads_ = default_cpu_threads();
    bool loaded_ = false;
};

// 一次请求只选择一个已注册 adapter；空 ID 表示关闭 LoRA。
struct Qwen35LoraSelection {
    std::string id;
    const Qwen35LoraAdapter* adapter = nullptr;
};

}  // namespace selenode::model
