#pragma once
// OmniVoice 对统一分词器的薄适配：
//   - 词表加载与 BPE 合并由 selenode::model::BpeTokenizer 提供；
//   - 这里只补 OmniVoice 专有的特殊 token 登记与 add_eos 行为。

#include "ov-error.h"
#include "selenode/foundation/gguf_file.h"
#include "selenode/model/bpe_tokenizer.h"

#include <string>
#include <vector>

using BPETokenizer = selenode::model::BpeTokenizer;

// 从 GGUF 的 omnivoice.special.* 键把 id 反查成词表文本并登记为逐字匹配的特殊 token。
static bool bpe_load_omnivoice_specials(BPETokenizer * tok, const selenode::GgufFile & file) {
    const int eos = tok->token_id("<|endoftext|>");
    if (eos >= 0) {
        tok->register_special("<|endoftext|>", eos);
    }

    static const char * keys[] = {
        "omnivoice.special.denoise",        "omnivoice.special.lang_start",   "omnivoice.special.lang_end",
        "omnivoice.special.instruct_start", "omnivoice.special.instruct_end", "omnivoice.special.text_start",
        "omnivoice.special.text_end",
    };
    const int n_keys = (int) (sizeof(keys) / sizeof(keys[0]));

    int n_added = 0;
    for (int i = 0; i < n_keys; i++) {
        if (!file.has_key(keys[i])) {
            ov_log(OV_LOG_WARN, "[BPE] WARNING: missing %s in GGUF", keys[i]);
            continue;
        }
        const uint32_t raw_id = file.kv_u32(keys[i], 0);
        if (raw_id >= tok->vocab_size()) {
            ov_log(OV_LOG_WARN, "[BPE] WARNING: %s id=%u out of vocab range", keys[i], raw_id);
            continue;
        }
        const int32_t id = (int32_t) raw_id;
        const std::string text = tok->token_text(id);
        if (text.empty()) {
            ov_log(OV_LOG_WARN, "[BPE] WARNING: %s id=%d has empty vocab string", keys[i], id);
            continue;
        }
        tok->register_special(text, id);
        n_added++;
    }

    ov_log(OV_LOG_INFO, "[BPE] Registered %d OmniVoice special tokens (vocab=%zu)", n_added, tok->vocab_size());
    return true;
}

// 与旧实现一致：parse_special=true 时词表特殊 token 按原文整体产出；
// add_eos 为 true 时在末尾追加 <|endoftext|>。
static std::vector<int> bpe_encode(const BPETokenizer * tok, const std::string & text, bool add_eos = true) {
    std::vector<int32_t> ids;
    tok->encode(text, &ids, true);
    if (add_eos && tok->config().eos >= 0) {
        ids.push_back(tok->config().eos);
    }
    return std::vector<int>(ids.begin(), ids.end());
}
