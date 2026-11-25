// 原始 token 补全：绕过聊天模板与文本解码，直接返回采样到的词表 id。
//
// MIDI-LLM 的输出全是词表扩展的 special token（<|midi_token_N|>），
// 文本层会把它们解码成空串，因此乐谱生成必须走 token 级接口。
#include "selenode_internal.h"

#include "json_util.h"

#include <string>
#include <vector>

namespace ht {

int32_t completion_impl(Handle * h, const char * req_json, char ** out_json) {
    if (out_json == nullptr) {
        set_error("ht_token_completion: out_json 为空");
        return HT_ERR_ARG;
    }
    *out_json = nullptr;
    if (h == nullptr || !h->loaded.load(std::memory_order_acquire)) {
        set_error("ht_token_completion: 模型未加载");
        return HT_ERR_NOT_LOADED;
    }
    if (req_json == nullptr) {
        set_error("ht_token_completion: req_json 为空");
        return HT_ERR_ARG;
    }

    nlohmann::json req;
    try {
        req = nlohmann::json::parse(req_json);
    } catch (const std::exception & e) {
        set_error("ht_token_completion: 解析请求失败: %s", e.what());
        return HT_ERR_ARG;
    }

    std::string prompt;
    if (!htjson::get_string(req, "prompt", prompt) || prompt.empty()) {
        set_error("ht_token_completion: 缺少 prompt");
        return HT_ERR_ARG;
    }

    SamplingParams sp;
    if (!parse_sampling(req, sp)) {
        return HT_ERR_ARG;
    }

    std::unique_lock<std::mutex> lk(h->mu, std::try_to_lock);
    if (!lk.owns_lock()) {
        set_error("ht_token_completion: 句柄正在执行其它请求");
        return HT_ERR_BUSY;
    }
    h->cancel.store(false, std::memory_order_release);

    // 提示词按原文分词：<|midi_token_N|> 必须作为特殊 token 解析，不能拆成普通文本。
    std::vector<llama_token> tokens;
    if (!tokenize_text(h->vocab, prompt, true, true, tokens) || tokens.empty()) {
        set_error("ht_token_completion: 提示词分词失败");
        return HT_ERR_INTERNAL;
    }
    if (tokens.size() > static_cast<size_t>(llama_n_ctx(h->ctx))) {
        set_error("ht_token_completion: 提示词 %zu token 超过上下文 %u",
                  tokens.size(), llama_n_ctx(h->ctx));
        return HT_ERR_ARG;
    }

    llama_memory_seq_rm(llama_get_memory(h->ctx), 0, -1, -1);
    if (!decode_tokens(h->ctx, tokens)) {
        set_error("ht_token_completion: 提示词解码失败");
        return HT_ERR_BACKEND;
    }

    llama_sampler * sampler = build_sampler(h->vocab, sp);
    if (sampler == nullptr) {
        set_error("ht_token_completion: 创建采样器失败");
        return HT_ERR_INTERNAL;
    }

    llama_pos n_past = static_cast<llama_pos>(tokens.size());
    std::string text;
    std::string stop_reason;
    int32_t n_gen = 0;
    std::vector<llama_token> generated;
    const int32_t rc = generate(h->ctx, h->vocab, sampler, sp, &h->cancel,
                                n_past, nullptr, 0, nullptr, text, n_gen, stop_reason,
                                false, false, &generated);
    llama_sampler_free(sampler);
    if (rc != HT_OK) {
        return rc;
    }

    nlohmann::json out;
    out["tokens"] = generated;
    out["count"]  = n_gen;
    out["stop"]   = stop_reason;
    *out_json = dup_cstr(out.dump());
    return HT_OK;
}

} // namespace ht

extern "C" {

int32_t ht_token_completion(ht_handle * h, const char * req_json, char ** out_json) {
    return ht::completion_impl(h, req_json, out_json);
}

} // extern "C"
