#include "selenode/model/bpe_tokenizer.h"

#include "selenode/foundation/unicode.h"

#include <algorithm>
#include <cstring>
#include <limits>
#include <utility>

namespace selenode::model {
namespace {

constexpr uint32_t kOutOfRange = 0xFFFFFFFFu;

uint32_t ascii_tolower(uint32_t cpt) {
    return (cpt >= 'A' && cpt <= 'Z') ? cpt + ('a' - 'A') : cpt;
}

std::string pair_key(const std::string& left, const std::string& right) {
    std::string key = left;
    key.push_back('\x01');
    key += right;
    return key;
}

} // namespace

std::unique_ptr<BpeTokenizer> BpeTokenizer::load(const GgufFile& file, std::string* error) {
    auto tokenizer = std::unique_ptr<BpeTokenizer>(new BpeTokenizer());

    std::string model = file.kv_str("tokenizer.ggml.model");
    // 部分转换器（如 VoiceDesign）只落 tokens/merges，不写 model 键；
    // Qwen 系列词表按 gpt2 BPE 规则处理，pre 缺失时沿用 qwen2 切分。
    if (model.empty()) model = "gpt2";
    if (model == "gemma4") {
        tokenizer->gemma4_ = true;
    } else if (model == "gpt2") {
        const std::string pre = file.kv_str("tokenizer.ggml.pre");
        // OmniVoice 系列沿用 Qwen3 词表却不写 pre 键，按 qwen2 规则切分。
        if (!pre.empty() && pre != "qwen2" && pre != "qwen3" && pre != "qwen35" && pre != "qwen4") {
            *error = "不支持的预切分规则: " + pre;
            return nullptr;
        }
    } else {
        *error = "不支持的 BPE 词表类型: " + model;
        return nullptr;
    }

    const size_t n_tokens = file.arr_n("tokenizer.ggml.tokens");
    if (n_tokens == 0 || file.arr_type("tokenizer.ggml.tokens") != GGUF_TYPE_STRING) {
        *error = "GGUF 缺少 tokenizer.ggml.tokens";
        return nullptr;
    }
    tokenizer->id_to_token_.resize(n_tokens);
    tokenizer->id_type_.assign(n_tokens, 1);
    tokenizer->vocab_.reserve(n_tokens);
    for (size_t i = 0; i < n_tokens; ++i) {
        const char* text = file.arr_str("tokenizer.ggml.tokens", i);
        tokenizer->id_to_token_[i] = text != nullptr ? text : "";
        tokenizer->vocab_.emplace(tokenizer->id_to_token_[i], static_cast<int32_t>(i));
    }

    const size_t n_merges = file.arr_n("tokenizer.ggml.merges");
    if (n_merges > 0) {
        tokenizer->has_merges_ = true;
        tokenizer->ranks_.reserve(n_merges);
        for (size_t i = 0; i < n_merges; ++i) {
            const char* raw = file.arr_str("tokenizer.ggml.merges", i);
            if (raw == nullptr) {
                continue;
            }
            const std::string merge(raw);
            const char* begin = merge.c_str();
            const char* sep = merge.empty() ? nullptr : std::strchr(begin + 1, ' ');
            if (sep == nullptr) {
                continue;
            }
            // 从第二个字符开始找分隔空格，首字符本身可为空格。
            std::string first(begin, sep - begin);
            std::string second(sep + 1);
            tokenizer->ranks_.emplace(pair_key(first, second), static_cast<int32_t>(i));
        }
    }

    // 特殊 token：GGUF token_type 中 UNKNOWN(2) / CONTROL(3) / USER_DEFINED(4)。
    // 词表类型既可能是 UINT32，也可能是 INT32（不同转换器落盘不同）。
    const size_t n_types = file.arr_n("tokenizer.ggml.token_type");
    const gguf_type types_type = file.arr_type("tokenizer.ggml.token_type");
    if (n_types == n_tokens &&
        (types_type == GGUF_TYPE_UINT32 || types_type == GGUF_TYPE_INT32)) {
        const void* raw_types = file.arr_data("tokenizer.ggml.token_type");
        const auto* types32 = static_cast<const uint32_t*>(raw_types);
        const auto* types_signed = static_cast<const int32_t*>(raw_types);
        for (size_t i = 0; i < n_tokens; ++i) {
            const int32_t type = types_type == GGUF_TYPE_UINT32
                                     ? static_cast<int32_t>(types32[i])
                                     : types_signed[i];
            tokenizer->id_type_[i] = static_cast<int8_t>(type);
            if (type == 2 || type == 3 || type == 4) {
                tokenizer->specials_.push_back(SpecialToken{tokenizer->id_to_token_[i],
                                                            static_cast<int32_t>(i), type == 4});
            }
        }
        std::sort(tokenizer->specials_.begin(), tokenizer->specials_.end(),
                  [](const SpecialToken& a, const SpecialToken& b) {
                      return a.text.size() > b.text.size();
                  });
    }

    TokenizerConfig& cfg = tokenizer->cfg_;
    cfg.add_bos = file.kv_bool("tokenizer.ggml.add_bos_token", false);
    cfg.add_eos = file.kv_bool("tokenizer.ggml.add_eos_token", false);
    cfg.add_space_prefix = file.kv_bool("tokenizer.ggml.add_space_prefix", false);
    cfg.ignore_merges = file.kv_bool("tokenizer.ggml.ignore_merges", false);
    const int32_t n = static_cast<int32_t>(n_tokens);
    auto special_id = [&](const char* key) -> int32_t {
        if (!file.has_key(key)) {
            return -1;
        }
        const int32_t id = static_cast<int32_t>(file.kv_u32(key, static_cast<uint32_t>(n)));
        return id < n ? id : -1;
    };
    cfg.bos = special_id("tokenizer.ggml.bos_token_id");
    cfg.eos = special_id("tokenizer.ggml.eos_token_id");
    cfg.pad = special_id("tokenizer.ggml.padding_token_id");
    cfg.unk = special_id("tokenizer.ggml.unknown_token_id");
    if (file.has_key("tokenizer.chat_template")) {
        cfg.chat_template = file.kv_str("tokenizer.chat_template");
    }
    return tokenizer;
}

std::string BpeTokenizer::token_text(int32_t id) const {
    if (id < 0 || static_cast<size_t>(id) >= id_to_token_.size()) {
        return std::string();
    }
    return id_to_token_[static_cast<size_t>(id)];
}

int32_t BpeTokenizer::token_id(const std::string& token) const {
    const auto it = vocab_.find(token);
    return it == vocab_.end() ? -1 : it->second;
}

void BpeTokenizer::register_special(const std::string& text, int32_t id) {
    if (text.empty() || id < 0 || static_cast<size_t>(id) >= id_to_token_.size()) {
        return;
    }
    for (const SpecialToken& special : specials_) {
        if (special.text == text) {
            return;
        }
    }
    specials_.push_back(SpecialToken{text, id, /*user_defined=*/true});
    std::sort(specials_.begin(), specials_.end(),
              [](const SpecialToken& a, const SpecialToken& b) {
                  return a.text.size() > b.text.size();
              });
}

void BpeTokenizer::encode(const std::string& text, std::vector<int32_t>* out,
                          bool parse_special) const {
    out->clear();
    size_t pos = 0;
    while (pos < text.size()) {
        size_t best_pos = std::string::npos;
        const SpecialToken* best = nullptr;
        for (const SpecialToken& special : specials_) {
            if (special.text.empty() || (!parse_special && !special.user_defined)) {
                continue;
            }
            const size_t found = text.find(special.text, pos);
            if (found == std::string::npos) {
                continue;
            }
            if (best_pos == std::string::npos || found < best_pos ||
                (found == best_pos && special.text.size() > best->text.size())) {
                best_pos = found;
                best = &special;
            }
        }
        if (best == nullptr) {
            encode_plain(text.substr(pos), out);
            return;
        }
        if (best_pos > pos) {
            encode_plain(text.substr(pos, best_pos - pos), out);
        }
        out->push_back(best->id);
        pos = best_pos + best->text.size();
    }
}

void BpeTokenizer::tokenize(const std::string& text, bool add_special, bool parse_special,
                            std::vector<int32_t>* out) const {
    encode(text, out, parse_special);
    if (!add_special) {
        return;
    }
    if (cfg_.add_bos && cfg_.bos >= 0) {
        out->insert(out->begin(), cfg_.bos);
    }
    if (cfg_.add_eos && cfg_.eos >= 0) {
        out->push_back(cfg_.eos);
    }
}

void BpeTokenizer::encode_plain(const std::string& text, std::vector<int32_t>* out) const {
    if (text.empty()) {
        return;
    }
    if (gemma4_) {
        // SPM 风格：先把空格换成 ▁，再按换行切分，BPE 直接在原始 UTF-8 上合并。
        std::string escaped;
        escaped.reserve(text.size() + text.size() / 4);
        for (const char c : text) {
            if (c == ' ') {
                escaped += "\xE2\x96\x81";
            } else {
                escaped.push_back(c);
            }
        }
        for (const std::string& raw_word : pre_split(escaped)) {
            bpe_word(raw_word, out);
        }
        return;
    }
    for (const std::string& raw_word : pre_split(text)) {
        std::string encoded;
        encoded.reserve(raw_word.size() * 2);
        for (unsigned char byte : raw_word) {
            encoded += byte_to_unicode(byte);
        }
        bpe_word(encoded, out);
    }
}

std::vector<std::string> BpeTokenizer::pre_split(const std::string& text) const {
    if (gemma4_) {
        // GEMMA4 的预切分规则 "[^\n]+|[\n]+"。
        std::vector<std::string> words;
        size_t pos = 0;
        while (pos < text.size()) {
            const size_t start = pos;
            const bool newline = text[pos] == '\n';
            while (pos < text.size() && (text[pos] == '\n') == newline) {
                ++pos;
            }
            words.push_back(text.substr(start, pos - start));
        }
        return words;
    }
    const std::vector<uint32_t> cpts = utf8_codepoints(text);
    std::vector<CptClass> classes(cpts.size());
    for (size_t i = 0; i < cpts.size(); ++i) {
        classes[i] = classify_cpt(cpts[i]);
    }

    auto get_cpt = [&](size_t pos) -> uint32_t {
        return pos < cpts.size() ? cpts[pos] : kOutOfRange;
    };
    auto get_class = [&](size_t pos) -> CptClass {
        return pos < cpts.size() ? classes[pos] : CptClass{};
    };

    std::vector<std::string> words;
    size_t prev_end = 0;
    auto add_token = [&](size_t end) {
        if (end <= prev_end) {
            prev_end = end;
            return;
        }
        std::string word;
        for (size_t i = prev_end; i < end; ++i) {
            word += utf8_encode(cpts[i]);
        }
        words.push_back(std::move(word));
        prev_end = end;
    };

    for (size_t pos = 0; pos < cpts.size();) {
        const uint32_t cpt = cpts[pos];
        const CptClass cls = classes[pos];

        // 缩写：'s 't 'm 'd 're 've 'll（大小写不敏感）
        if (cpt == '\'' && pos + 1 < cpts.size()) {
            const uint32_t next = ascii_tolower(get_cpt(pos + 1));
            if (next == 's' || next == 't' || next == 'm' || next == 'd') {
                pos += 2;
                add_token(pos);
                continue;
            }
            if (pos + 2 < cpts.size()) {
                const uint32_t after = ascii_tolower(get_cpt(pos + 2));
                if ((next == 'r' && after == 'e') || (next == 'v' && after == 'e') ||
                    (next == 'l' && after == 'l')) {
                    pos += 3;
                    add_token(pos);
                    continue;
                }
            }
        }

        // [^\r\n\p{L}\p{N}]?\p{L}+
        if (!(cpt == '\r' || cpt == '\n' || cls.number)) {
            if (cls.letter || get_class(pos + 1).letter) {
                ++pos;
                while (get_class(pos).letter) {
                    ++pos;
                }
                add_token(pos);
                continue;
            }
        }

        // \p{N}（单个数字）
        if (cls.number) {
            ++pos;
            add_token(pos);
            continue;
        }

        //  ?[^\s\p{L}\p{N}]+[\r\n]*
        CptClass next_cls = (cpt == ' ') ? get_class(pos + 1) : cls;
        if (!(next_cls.whitespace || next_cls.letter || next_cls.number) && cls.known) {
            if (cpt == ' ') {
                ++pos;
            }
            while (!(next_cls.whitespace || next_cls.letter || next_cls.number) &&
                   next_cls.known) {
                next_cls = get_class(++pos);
            }
            uint32_t tail = get_cpt(pos);
            while (tail == '\r' || tail == '\n') {
                tail = get_cpt(++pos);
            }
            add_token(pos);
            continue;
        }

        // \s*[\r\n]+ / \s+(?!\S) / \s+
        size_t num_whitespace = 0;
        size_t last_newline_end = 0;
        while (get_class(pos + num_whitespace).whitespace) {
            const uint32_t c = get_cpt(pos + num_whitespace);
            if (c == '\r' || c == '\n') {
                last_newline_end = pos + num_whitespace + 1;
            }
            ++num_whitespace;
        }
        if (last_newline_end > 0) {
            pos = last_newline_end;
            add_token(pos);
            continue;
        }
        if (num_whitespace > 1 && get_cpt(pos + num_whitespace) != kOutOfRange) {
            pos += num_whitespace - 1;
            add_token(pos);
            continue;
        }
        if (num_whitespace > 0) {
            pos += num_whitespace;
            add_token(pos);
            continue;
        }

        add_token(++pos);
    }
    return words;
}

void BpeTokenizer::bpe_word(const std::string& word, std::vector<int32_t>* out) const {
    if (word.empty()) {
        return;
    }
    if (!has_merges_ || cfg_.ignore_merges) {
        const auto whole = vocab_.find(word);
        if (whole != vocab_.end()) {
            out->push_back(whole->second);
            return;
        }
    }

    std::vector<std::string> symbols;
    symbols.reserve(word.size());
    for (size_t offset = 0; offset < word.size();) {
        size_t len = utf8_len(word[offset]);
        if (len > word.size() - offset) {
            len = word.size() - offset;
        }
        symbols.push_back(word.substr(offset, len));
        offset += len;
    }

    while (symbols.size() > 1) {
        int32_t best_rank = std::numeric_limits<int32_t>::max();
        size_t best_index = symbols.size();
        for (size_t i = 0; i + 1 < symbols.size(); ++i) {
            const auto it = ranks_.find(pair_key(symbols[i], symbols[i + 1]));
            if (it != ranks_.end() && it->second < best_rank) {
                best_rank = it->second;
                best_index = i;
            }
        }
        if (best_index == symbols.size()) {
            break;
        }
        const std::string left = symbols[best_index];
        const std::string right = symbols[best_index + 1];

        std::vector<std::string> merged;
        merged.reserve(symbols.size());
        for (size_t i = 0; i < symbols.size();) {
            if (i + 1 < symbols.size() && symbols[i] == left && symbols[i + 1] == right) {
                merged.push_back(left + right);
                i += 2;
            } else {
                merged.push_back(std::move(symbols[i]));
                ++i;
            }
        }
        symbols = std::move(merged);
    }

    for (const std::string& symbol : symbols) {
        const auto it = vocab_.find(symbol);
        if (it != vocab_.end()) {
            out->push_back(it->second);
            continue;
        }
        // 未知符号退回单字节 token。
        // gemma4 不做 GPT-2 字节编码，回退 token 文本形如 <0xXX>。
        for (char byte : symbol) {
            if (gemma4_) {
                static const char hex[] = "0123456789ABCDEF";
                const uint8_t v = static_cast<uint8_t>(byte);
                const char buf[7] = {'<', '0', 'x', hex[v >> 4], hex[v & 15], '>', '\0'};
                const auto byte_it = vocab_.find(std::string(buf, 6));
                if (byte_it != vocab_.end()) {
                    out->push_back(byte_it->second);
                }
                continue;
            }
            const auto byte_it = vocab_.find(std::string(1, byte));
            if (byte_it != vocab_.end()) {
                out->push_back(byte_it->second);
            }
        }
    }
}

std::string BpeTokenizer::decode(const std::vector<int32_t>& tokens) const {
    std::string text;
    for (int32_t id : tokens) {
        text += decode_token(id);
    }
    return text;
}

std::string BpeTokenizer::decode_token(int32_t id) const {
    if (id < 0 || static_cast<size_t>(id) >= id_to_token_.size()) {
        return std::string();
    }
    const std::string& token = id_to_token_[static_cast<size_t>(id)];
    if (gemma4_) {
        const int8_t type = id_type_[static_cast<size_t>(id)];
        if (type == 2 || type == 3 || type == 4) {
            return token;  // 特殊 token 原样输出
        }
        // 字节回退 token：<0xXX>
        if (token.size() == 6 && token.compare(0, 3, "<0x") == 0 && token.back() == '>') {
            const auto hex_value = [](char c) -> int {
                if (c >= '0' && c <= '9') return c - '0';
                if (c >= 'A' && c <= 'F') return c - 'A' + 10;
                if (c >= 'a' && c <= 'f') return c - 'a' + 10;
                return -1;
            };
            const int hi = hex_value(token[3]);
            const int lo = hex_value(token[4]);
            if (hi >= 0 && lo >= 0) {
                return std::string(1, static_cast<char>((hi << 4) | lo));
            }
        }
        std::string text;
        text.reserve(token.size());
        for (size_t offset = 0; offset < token.size();) {
            if (token.compare(offset, 3, "\xE2\x96\x81") == 0) {
                text.push_back(' ');
                offset += 3;
                continue;
            }
            const size_t len = utf8_len(token[offset]);
            text.append(token, offset, len);
            offset += len;
        }
        return text;
    }
    std::string text;
    text.reserve(token.size());
    for (size_t offset = 0; offset < token.size();) {
        size_t len = utf8_len(token[offset]);
        if (len > token.size() - offset) {
            len = token.size() - offset;
        }
        const std::string ch = token.substr(offset, len);
        uint8_t byte = 0;
        text += unicode_to_byte(ch, &byte) ? std::string(1, static_cast<char>(byte)) : ch;
        offset += len;
    }
    return text;
}

} // namespace selenode::model
