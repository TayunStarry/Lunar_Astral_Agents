// 字节级 BPE 分词器（Qwen2/Qwen3 与 Gemma4 两种预切分）。
//
// 词表与合并表来自 GGUF（tokenizer.ggml.tokens / tokenizer.ggml.merges）：
//   - gpt2 + qwen2/qwen3：GPT-2 字节编码 + QWEN2 预切分规则；
//   - gemma4：SPM 风格 BPE，空格先替换为 ▁，仅按换行切分，原始 UTF-8 不转字节编码。
// 输出 token id 与旧运行时逐位一致。
#pragma once

#include "selenode/foundation/gguf_file.h"

#include <cstdint>
#include <memory>
#include <string>
#include <unordered_map>
#include <vector>

namespace selenode::model {

struct TokenizerConfig {
    bool add_bos = false;
    bool add_eos = false;
    bool add_space_prefix = false;
    bool ignore_merges = false;
    int32_t bos = -1;
    int32_t eos = -1;
    int32_t pad = -1;
    int32_t unk = -1;
    // GGUF tokenizer.chat_template；为空表示模型未携带聊天模板。
    std::string chat_template;
};

class BpeTokenizer {
public:
    static std::unique_ptr<BpeTokenizer> load(const GgufFile& file, std::string* error);

    // 不加 BOS/EOS。parse_special=true 时 control / user-defined / unknown 均按原文解析；
    // false 时仅 user-defined 保持特殊，其余当普通文本（与旧运行时一致）。
    void encode(const std::string& text, std::vector<int32_t>* out,
                bool parse_special = true) const;
    void tokenize(const std::string& text, bool add_special, bool parse_special,
                  std::vector<int32_t>* out) const;
    std::string decode(const std::vector<int32_t>& tokens) const;
    std::string decode_token(int32_t id) const;

    int32_t token_id(const std::string& token) const;
    // 词表里的原始文本（特殊 token 保留 `<|...|>` 原样，不经字节解码）。
    std::string token_text(int32_t id) const;
    size_t vocab_size() const { return id_to_token_.size(); }
    const TokenizerConfig& config() const { return cfg_; }

    // 注册按原文逐字匹配的特殊 token。GGUF 的 token_type 未标注、但模型
    // 通过元数据给出 id 时（如 OmniVoice 的风格标记）用它补登记。
    void register_special(const std::string& text, int32_t id);

private:
    struct SpecialToken {
        std::string text;
        int32_t id = -1;
        bool user_defined = false;
    };

    std::vector<std::string> pre_split(const std::string& text) const;
    void encode_plain(const std::string& text, std::vector<int32_t>* out) const;
    void bpe_word(const std::string& word, std::vector<int32_t>* out) const;

    std::unordered_map<std::string, int32_t> vocab_;
    std::vector<std::string> id_to_token_;
    std::vector<int8_t> id_type_;
    std::unordered_map<std::string, int32_t> ranks_;
    std::vector<SpecialToken> specials_;
    TokenizerConfig cfg_;
    bool has_merges_ = false;
    // Gemma4：空格 → ▁、仅按换行切分、原始 UTF-8、<0xXX> 字节回退。
    bool gemma4_ = false;
};

} // namespace selenode::model
