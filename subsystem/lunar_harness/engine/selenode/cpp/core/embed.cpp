// 文本嵌入与分词。
#include "selenode_internal.h"

#include "json_util.h"

#include <cmath>
#include <cstring>
#include <string>
#include <vector>

#if defined(_MSC_VER)
#pragma warning(disable : 4996)
#endif

namespace {

bool decode_embedding_batch(ht::Handle * h, const std::vector<llama_token> & tokens) {
    const int32_t n = static_cast<int32_t>(tokens.size());
    llama_batch batch = llama_batch_init(n, 0, 1);
    batch.n_tokens = n;
    for (int32_t i = 0; i < n; ++i) {
        batch.token[i]     = tokens[static_cast<size_t>(i)];
        batch.pos[i]       = i;
        batch.n_seq_id[i]  = 1;
        batch.seq_id[i][0] = 0;
        // 每个 token 都要输出 embedding，便于手工池化。
        batch.logits[i]    = 1;
    }
    const int32_t rc = llama_decode(h->ctx, batch);
    llama_batch_free(batch);
    return rc == 0;
}

} // namespace

namespace ht {

int32_t embedding_impl(Handle * h, const char * req_json, char ** out_json) {
    if (out_json == nullptr) {
        set_error("ht_embedding: out_json 为空");
        return HT_ERR_ARG;
    }
    *out_json = nullptr;
    if (h == nullptr || !h->loaded.load(std::memory_order_acquire)) {
        set_error("ht_embedding: 模型未加载");
        return HT_ERR_NOT_LOADED;
    }
    if (req_json == nullptr) {
        set_error("ht_embedding: req_json 为空");
        return HT_ERR_ARG;
    }

    nlohmann::json req;
    try {
        req = nlohmann::json::parse(req_json);
    } catch (const std::exception & e) {
        set_error("ht_embedding: 解析请求失败: %s", e.what());
        return HT_ERR_ARG;
    }

    std::string text;
    auto it = req.find("input");
    if (it == req.end()) {
        set_error("ht_embedding: 缺少 input");
        return HT_ERR_ARG;
    }
    if (it->is_string()) {
        text = it->get<std::string>();
    } else if (it->is_array()) {
        if (it->size() != 1 || !(*it)[0].is_string()) {
            set_error("ht_embedding: 本期只支持单条字符串 input");
            return HT_ERR_UNSUPPORTED;
        }
        text = (*it)[0].get<std::string>();
    } else {
        set_error("ht_embedding: input 必须是字符串");
        return HT_ERR_ARG;
    }

    std::unique_lock<std::mutex> lk(h->mu, std::try_to_lock);
    if (!lk.owns_lock()) {
        set_error("ht_embedding: 句柄正在执行其它请求");
        return HT_ERR_BUSY;
    }
    if (!h->loaded.load(std::memory_order_acquire)) {
        set_error("ht_embedding: 模型未加载");
        return HT_ERR_NOT_LOADED;
    }

    if (!h->params.embedding) {
        set_error("ht_embedding: 该模型未以 embedding 模式加载");
        return HT_ERR_ARG;
    }

    std::vector<llama_token> tokens;
    if (!ht::tokenize_text(h->vocab, text, true, false, tokens)) {
        set_error("ht_embedding: 分词失败");
        return HT_ERR_INTERNAL;
    }
    if (tokens.empty()) {
        set_error("ht_embedding: 输入为空");
        return HT_ERR_ARG;
    }
    if (tokens.size() > static_cast<size_t>(llama_n_batch(h->ctx))) {
        set_error("ht_embedding: 输入 %zu token 超过 n_batch %u",
                  tokens.size(), llama_n_batch(h->ctx));
        return HT_ERR_ARG;
    }

    llama_memory_seq_rm(llama_get_memory(h->ctx), 0, -1, -1);
    if (!decode_embedding_batch(h, tokens)) {
        set_error("ht_embedding: 解码失败");
        return HT_ERR_BACKEND;
    }

    int32_t n_embd = llama_model_n_embd_out(h->model);
    if (n_embd <= 0) {
        n_embd = llama_model_n_embd(h->model);
    }
    if (n_embd <= 0) {
        set_error("ht_embedding: 无法确定嵌入维度");
        return HT_ERR_INTERNAL;
    }

    std::vector<float> pooled(static_cast<size_t>(n_embd), 0.0f);
    const int32_t n = static_cast<int32_t>(tokens.size());

    auto row_at = [&](int32_t i) -> const float * {
        const float * row = llama_get_embeddings_ith(h->ctx, i);
        if (row == nullptr) {
            row = llama_get_embeddings_seq(h->ctx, 0);
        }
        return row;
    };

    if (h->params.pooling == "cls") {
        const float * row = row_at(0);
        if (row == nullptr) {
            set_error("ht_embedding: 读取 cls 嵌入失败");
            return HT_ERR_INTERNAL;
        }
        std::memcpy(pooled.data(), row, sizeof(float) * static_cast<size_t>(n_embd));
    } else if (h->params.pooling == "last") {
        const float * row = row_at(n - 1);
        if (row == nullptr) {
            set_error("ht_embedding: 读取 last 嵌入失败");
            return HT_ERR_INTERNAL;
        }
        std::memcpy(pooled.data(), row, sizeof(float) * static_cast<size_t>(n_embd));
    } else {
        for (int32_t i = 0; i < n; ++i) {
            const float * row = row_at(i);
            if (row == nullptr) {
                set_error("ht_embedding: 读取 token 嵌入失败（i=%d）", i);
                return HT_ERR_INTERNAL;
            }
            for (int32_t d = 0; d < n_embd; ++d) {
                pooled[static_cast<size_t>(d)] += row[d];
            }
        }
        const float inv = 1.0f / static_cast<float>(n);
        for (auto & v : pooled) {
            v *= inv;
        }
    }

    if (h->params.normalize) {
        double norm2 = 0.0;
        for (float v : pooled) {
            norm2 += static_cast<double>(v) * v;
        }
        if (norm2 > 0.0) {
            const float inv = static_cast<float>(1.0 / std::sqrt(norm2));
            for (auto & v : pooled) {
                v *= inv;
            }
        }
    }

    nlohmann::json out;
    out["embedding"] = pooled;
    out["dim"]       = n_embd;
    *out_json = ht::dup_cstr(out.dump());
    return HT_OK;
}

int32_t tokenize_impl(Handle * h, const char * text, char ** out_json) {
    if (out_json == nullptr) {
        set_error("ht_tokenize: out_json 为空");
        return HT_ERR_ARG;
    }
    *out_json = nullptr;
    if (h == nullptr || !h->loaded.load(std::memory_order_acquire)) {
        set_error("ht_tokenize: 模型未加载");
        return HT_ERR_NOT_LOADED;
    }
    if (text == nullptr) {
        set_error("ht_tokenize: text 为空");
        return HT_ERR_ARG;
    }

    std::unique_lock<std::mutex> lk(h->mu, std::try_to_lock);
    if (!lk.owns_lock()) {
        set_error("ht_tokenize: 句柄正在执行其它请求");
        return HT_ERR_BUSY;
    }

    std::vector<llama_token> tokens;
    if (!ht::tokenize_text(h->vocab, text, false, true, tokens)) {
        set_error("ht_tokenize: 分词失败");
        return HT_ERR_INTERNAL;
    }

    nlohmann::json out;
    out["tokens"] = tokens;
    *out_json = ht::dup_cstr(out.dump());
    return HT_OK;
}

} // namespace ht

extern "C" {

int32_t ht_embedding(ht_handle * h, const char * req_json, char ** out_json) {
    return ht::embedding_impl(h, req_json, out_json);
}

int32_t ht_tokenize(ht_handle * h, const char * text, char ** out_json) {
    return ht::tokenize_impl(h, text, out_json);
}

} // extern "C"
