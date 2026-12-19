#include "model/qwen35_engram.h"

#include <algorithm>
#include <cmath>
#include <cstring>
#include <fstream>
#include <istream>
#include <limits>
#include <sstream>
#include <type_traits>

namespace selenode::model {
namespace {

constexpr char kMagic[8] = {'Q', '3', '5', 'E', 'N', 'G', '1', '\0'};
constexpr uint32_t kVersion = 1;
constexpr size_t kHeaderBytes = 72;

channel::Status fail(channel::StatusCode code, std::string message) {
    return channel::Status::error(code, std::move(message));
}

template <typename T>
bool read_value(std::istream& in, T* value) {
    static_assert(std::is_trivially_copyable_v<T>, "primitive only");
    return static_cast<bool>(in.read(reinterpret_cast<char*>(value), sizeof(T)));
}

}  // namespace

size_t Qwen35Engram::KeyHash::operator()(const Key& key) const noexcept {
    size_t h = static_cast<size_t>(key.order) * 1000003u;
    for (int i = 0; i < kMaxOrder; ++i) {
        const uint32_t token = key.tokens[i] >= 0 ? static_cast<uint32_t>(key.tokens[i])
                                                  : 0xFFFFFFFFu;
        h ^= static_cast<size_t>(token) + 0x9e3779b9u + (h << 6) + (h >> 2);
    }
    return h;
}

channel::Status Qwen35Engram::load(const std::string& path, int expected_vocab,
                                   int expected_hidden,
                                   uint64_t expected_token_fingerprint) {
    std::ifstream in(path, std::ios::binary);
    if (!in) return fail(channel::StatusCode::InvalidArgument, "无法打开 Engram 索引: " + path);
    return load_stream(in, expected_vocab, expected_hidden, expected_token_fingerprint);
}

channel::Status Qwen35Engram::load_bytes(const uint8_t* data, size_t size, int expected_vocab,
                                         int expected_hidden,
                                         uint64_t expected_token_fingerprint) {
    if (data == nullptr || size == 0) {
        return fail(channel::StatusCode::InvalidArgument, "Engram 字节为空");
    }
    std::string blob(reinterpret_cast<const char*>(data), size);
    std::istringstream in(blob, std::ios::binary);
    return load_stream(in, expected_vocab, expected_hidden, expected_token_fingerprint);
}

channel::Status Qwen35Engram::load_stream(std::istream& in, int expected_vocab,
                                          int expected_hidden,
                                          uint64_t expected_token_fingerprint) {
    loaded_ = false;
    table_.clear();
    gate_weights_.clear();
    record_count_ = 0;
    if (expected_vocab != 248320 || expected_hidden <= 0) {
        return fail(channel::StatusCode::Unsupported,
                    "Qwen3.5 Engram 要求 vocab=248320 和有效 hidden");
    }

    char magic[8]{};
    uint32_t version = 0, header_bytes = 0, max_order = 0, reserved = 0;
    int32_t vocab = 0, hidden = 0;
    uint64_t fingerprint = 0, records = 0;
    uint32_t gate_count = 0, reserved2 = 0;
    float bias = 0.0f;
    std::array<float, kMaxOrder> order_weights{};
    if (!in.read(magic, sizeof(magic)) || std::memcmp(magic, kMagic, sizeof(magic)) != 0 ||
        !read_value(in, &version) || !read_value(in, &header_bytes) ||
        !read_value(in, &vocab) || !read_value(in, &hidden) ||
        !read_value(in, &max_order) || !read_value(in, &reserved) ||
        !read_value(in, &fingerprint) || !read_value(in, &records) ||
        !read_value(in, &gate_count) || !read_value(in, &reserved2) ||
        !read_value(in, &bias) || !read_value(in, &order_weights[0]) ||
        !read_value(in, &order_weights[1]) || !read_value(in, &order_weights[2])) {
        return fail(channel::StatusCode::InvalidArgument, "Engram 索引头不完整");
    }
    if (version != kVersion || header_bytes != kHeaderBytes || max_order != kMaxOrder) {
        return fail(channel::StatusCode::Unsupported,
                    "Engram 版本/头长度/阶数不受支持；拒绝旧 151936 n-gram 表");
    }
    if (vocab != expected_vocab || hidden != expected_hidden ||
        fingerprint != expected_token_fingerprint) {
        return fail(channel::StatusCode::Unsupported,
                    "Engram vocab/hidden/词表指纹与当前 Qwen3.5 不一致");
    }
    if (!std::isfinite(bias) ||
        !std::all_of(order_weights.begin(), order_weights.end(),
                     [](float v) { return std::isfinite(v) && v >= 0.0f; })) {
        return fail(channel::StatusCode::InvalidArgument, "Engram 门控参数非法");
    }
    if (gate_count != static_cast<uint32_t>(hidden)) {
        return fail(channel::StatusCode::InvalidArgument,
                    "Engram 门控权重宽度必须等于 hidden");
    }
    gate_weights_.resize(gate_count);
    if (!in.read(reinterpret_cast<char*>(gate_weights_.data()),
                 static_cast<std::streamsize>(gate_weights_.size() * sizeof(float)))) {
        return fail(channel::StatusCode::InvalidArgument, "Engram 门控权重不完整");
    }
    if (!std::all_of(gate_weights_.begin(), gate_weights_.end(),
                     [](float v) { return std::isfinite(v); })) {
        return fail(channel::StatusCode::InvalidArgument, "Engram 门控权重含非有限值");
    }

    vocab_size_ = vocab;
    hidden_size_ = hidden;
    gate_bias_ = bias;
    order_weights_ = order_weights;
    record_count_ = records;
    table_.reserve(static_cast<size_t>(std::min<uint64_t>(records, 1 << 20)));
    for (uint64_t row = 0; row < records; ++row) {
        uint8_t order = 0;
        Key key;
        int32_t target = -1;
        uint64_t count = 0;
        if (!read_value(in, &order)) return fail(channel::StatusCode::InvalidArgument, "Engram 记录截断");
        for (int i = 0; i < kMaxOrder; ++i) {
            if (!read_value(in, &key.tokens[i])) {
                return fail(channel::StatusCode::InvalidArgument, "Engram 上下文截断");
            }
        }
        if (!read_value(in, &target) || !read_value(in, &count)) {
            return fail(channel::StatusCode::InvalidArgument, "Engram 目标/计数截断");
        }
        if (order < 1 || order > kMaxOrder || target < 0 || target >= vocab || count == 0) {
            return fail(channel::StatusCode::InvalidArgument, "Engram 记录 order/target/count 非法");
        }
        key.order = order;
        for (int i = 0; i < kMaxOrder; ++i) {
            const int expected = i >= kMaxOrder - order ? 0 : -1;
            if (i >= kMaxOrder - order) {
                if (key.tokens[i] < 0 || key.tokens[i] >= vocab) {
                    return fail(channel::StatusCode::InvalidArgument, "Engram 上下文 token 越界");
                }
            } else if (key.tokens[i] != -1) {
                return fail(channel::StatusCode::InvalidArgument, "Engram 未使用槽必须为 -1");
            }
            (void)expected;
        }
        auto& entries = table_[key];
        for (const auto& entry : entries) {
            if (entry.target == target) {
                return fail(channel::StatusCode::InvalidArgument, "Engram 含重复上下文/目标记录");
            }
        }
        entries.push_back({target, count});
    }
    char trailing = 0;
    if (in.read(&trailing, 1)) {
        return fail(channel::StatusCode::InvalidArgument, "Engram 索引存在未声明尾部数据");
    }
    loaded_ = true;
    return channel::Status::success();
}

void Qwen35Engram::apply(const Context& context, const float* hidden, float* logits, int vocab,
                         Stats* stats) const {
    if (!loaded_ || hidden == nullptr || logits == nullptr || vocab != vocab_size_) return;
    if (stats != nullptr) ++stats->rows;

    int base_best = 0;
    for (int v = 1; v < vocab; ++v) {
        if (logits[v] > logits[base_best]) base_best = v;
    }

    double dot = 0.0;
    for (int h = 0; h < hidden_size_; ++h) {
        dot += static_cast<double>(gate_weights_[h]) * hidden[h];
    }
    const double norm = std::sqrt(static_cast<double>(hidden_size_));
    const float gate = static_cast<float>(1.0 / (1.0 + std::exp(-(gate_bias_ + dot / norm))));
    bool matched = false;
    for (int order = kMaxOrder; order >= 1; --order) {
        Key key;
        key.order = order;
        for (int i = 0; i < kMaxOrder; ++i) {
            key.tokens[i] = i >= kMaxOrder - order ? context[i] : -1;
        }
        if (std::any_of(key.tokens.begin() + (kMaxOrder - order), key.tokens.end(),
                        [](int32_t token) { return token < 0; })) {
            continue;
        }
        const auto it = table_.find(key);
        if (it == table_.end() || it->second.empty()) continue;
        uint64_t total = 0;
        for (const auto& entry : it->second) {
            if (entry.count > std::numeric_limits<uint64_t>::max() - total) {
                total = std::numeric_limits<uint64_t>::max();
                break;
            }
            total += entry.count;
        }
        if (total == 0) continue;
        matched = true;
        if (stats != nullptr) {
            ++stats->hits;
            stats->entries += it->second.size();
            stats->gate_sum += gate;
        }
        for (const auto& entry : it->second) {
            const float prior = static_cast<float>(static_cast<double>(entry.count) /
                                                    static_cast<double>(total));
            logits[entry.target] += gate * order_weights_[order - 1] * prior;
        }
    }
    if (matched && stats != nullptr) {
        int best = 0;
        for (int v = 1; v < vocab; ++v) {
            if (logits[v] > logits[best]) best = v;
        }
        if (best != base_best) ++stats->top1_changed;
    }
}

}  // namespace selenode::model
