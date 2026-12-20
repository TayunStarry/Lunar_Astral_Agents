// Qwen3.5 Omni 的新音频文本连接层（contract v2：单层线性桥接）。
//
// 输入是 Qwen3-ASR 音频塔（含其自带 proj1/proj2）输出的 [tokens, source_dim] 特征；
// 本模块用一个线性层将其投影到 Qwen3.5 主干 hidden。训练侧的输入标准化统计量
// 在导出时折叠进该线性层，所以运行期只需要一组权重与偏置。
#pragma once

#include "channel/text_channel.h"
#include "foundation/cpu_threads.h"
#include "foundation/backend.h"
#include "foundation/context.h"
#include "foundation/tensor.h"

#include <memory>
#include <string>
#include <vector>

namespace selenode {
class GgufFile;
}

namespace selenode::model {

class Qwen35AudioAdapter {
public:
    Qwen35AudioAdapter();
    ~Qwen35AudioAdapter();

    Qwen35AudioAdapter(const Qwen35AudioAdapter&) = delete;
    Qwen35AudioAdapter& operator=(const Qwen35AudioAdapter&) = delete;

    channel::Status load(const std::string& gguf_path, int expected_source_dim,
                         int expected_target_dim, int threads);
    // 从 Priori-Routing 单文件的 adapter 分区视图装载。
    channel::Status load_from_file(const GgufFile* file, int expected_source_dim,
                                   int expected_target_dim, int threads);
    void unload();

    // 将 n_tokens 行 source_dim 特征完整转换为 n_tokens 行 target_dim。
    channel::Status project(const float* input, int n_tokens, int source_dim,
                            std::vector<float>* out) const;

    int source_dim() const { return source_dim_; }
    int target_dim() const { return target_dim_; }
    bool loaded() const { return loaded_; }

private:
    Tensor weight_;
    Tensor bias_;
    std::unique_ptr<Context> weights_;
    Backend cpu_;
    int source_dim_ = 0;
    int target_dim_ = 0;
    int threads_ = default_cpu_threads();
    bool loaded_ = false;
};

}  // namespace selenode::model