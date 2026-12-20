// Qwen3.5 主干 hidden -> Qwen3-TTS 文本条件的新训练桥。
// 不做 token ID 一一映射，也不读取旧 Qwen3 hidden_bridge 权重。
#pragma once

#include "channel/text_channel.h"
#include "foundation/cpu_threads.h"
#include "foundation/context.h"
#include "foundation/tensor.h"

#include <cstdint>
#include <memory>
#include <string>
#include <vector>

namespace selenode::model {

class Qwen35TtsBridge {
public:
    Qwen35TtsBridge() = default;
    ~Qwen35TtsBridge();

    Qwen35TtsBridge(const Qwen35TtsBridge&) = delete;
    Qwen35TtsBridge& operator=(const Qwen35TtsBridge&) = delete;

    channel::Status load(const std::string& path, int expected_input, int expected_output,
                         int threads);
    void unload();

    bool loaded() const { return loaded_; }
    int input_dim() const { return input_dim_; }
    int hidden_dim() const { return hidden_dim_; }
    int output_dim() const { return output_dim_; }
    const std::string& fingerprint() const { return fingerprint_; }

    // hidden 为 [tokens][input_dim] 行主序；输出 [tokens][output_dim]。
    channel::Status forward(const float* hidden, int tokens, std::vector<float>* output) const;

private:
    std::unique_ptr<Context> weight_ctx_;
    Tensor fc1_w_, fc1_b_, fc2_w_, fc2_b_;
    int input_dim_ = 0;
    int hidden_dim_ = 0;
    int output_dim_ = 0;
    int threads_ = default_cpu_threads();
    std::string fingerprint_;
    bool loaded_ = false;
};

}  // namespace selenode::model
