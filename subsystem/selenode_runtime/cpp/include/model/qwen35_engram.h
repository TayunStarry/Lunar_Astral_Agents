// Qwen3.5 新一代 token 经验索引与生成期门控。
// 开发期使用带词表指纹的独立索引；最终 Omni GGUF 嵌入由 Task 5 统一负责。
#pragma once

#include "channel/text_channel.h"

#include <array>
#include <cstdint>
#include <istream>
#include <string>
#include <unordered_map>
#include <vector>

namespace selenode::model {

class Qwen35Engram {
public:
    static constexpr int kMaxOrder = 3;
    using Context = std::array<int32_t, kMaxOrder>;

    struct Stats {
        uint64_t hits = 0;
        uint64_t entries = 0;
        uint64_t rows = 0;
        double gate_sum = 0.0;
        uint64_t top1_changed = 0;
    };

    Qwen35Engram() = default;
    ~Qwen35Engram() = default;

    channel::Status load(const std::string& path, int expected_vocab, int expected_hidden,
                         uint64_t expected_token_fingerprint);
    // 从 Priori-Routing 单文件的 engram.engram.bytes（Q35ENG1 原始字节）装载。
    channel::Status load_bytes(const uint8_t* data, size_t size, int expected_vocab,
                               int expected_hidden, uint64_t expected_token_fingerprint);
    bool loaded() const { return loaded_; }
    int vocab_size() const { return vocab_size_; }
    int hidden_size() const { return hidden_size_; }
    uint64_t records() const { return record_count_; }

    // context 为 oldest-first；不足 order 的前缀用 -1 补齐。hidden 为 output_norm
    // 后的 [hidden] 行。只对检索到的目标加先验，不修改输入 token 或提示词。
    void apply(const Context& context, const float* hidden, float* logits, int vocab,
               Stats* stats) const;

private:
    struct Key {
        int order = 0;
        Context tokens = {-1, -1, -1};
        bool operator==(const Key& other) const {
            return order == other.order && tokens == other.tokens;
        }
    };
    struct KeyHash {
        size_t operator()(const Key& key) const noexcept;
    };
    struct Entry {
        int32_t target = -1;
        uint64_t count = 0;
    };

    channel::Status load_stream(std::istream& in, int expected_vocab, int expected_hidden,
                                uint64_t expected_token_fingerprint);

    std::unordered_map<Key, std::vector<Entry>, KeyHash> table_;
    std::vector<float> gate_weights_;
    float gate_bias_ = 0.0f;
    std::array<float, kMaxOrder> order_weights_ = {0.0f, 0.0f, 0.0f};
    int vocab_size_ = 0;
    int hidden_size_ = 0;
    uint64_t record_count_ = 0;
    bool loaded_ = false;
};

}  // namespace selenode::model
