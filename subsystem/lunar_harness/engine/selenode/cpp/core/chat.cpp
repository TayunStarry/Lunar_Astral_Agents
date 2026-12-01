// 文本对话与语音转写。
#include "selenode_internal.h"

#include "json_util.h"

#include "mtmd.h"
#include "mtmd-helper.h"
#include "chat.h"

#include <algorithm>
#include <cctype>
#include <chrono>
#include <cstdio>
#include <cstring>
#include <limits>
#include <memory>
#include <string>
#include <vector>

#if defined(_MSC_VER)
#pragma warning(disable : 4996) // 旧版 llama_batch API 仍在用，仅抑制弃用告警
#endif

namespace {

struct ChatMsg {
    std::string role;
    std::string content;
};

// FNV-1a：给图片内容算稳定哈希，同一份像素在任何一次请求里都得到同一组键。
uint64_t kv_hash_mix(uint64_t h, const void * data, size_t n) {
    const unsigned char * p = static_cast<const unsigned char *>(data);
    for (size_t i = 0; i < n; ++i) {
        h ^= static_cast<uint64_t>(p[i]);
        h *= 1099511628211ull;
    }
    return h;
}

// 图片键取「真实像素 + 尺寸 + 在提示词中的序号」：占位 token 对所有图片
// 都相同，只有内容参与比较才能区分两张图；n_pos 记录它占用的位置数。
ht::KvKey make_image_key(const mtmd_bitmap * bmp, llama_pos n_pos, size_t ordinal) {
    ht::KvKey key;
    key.image = true;
    key.n_pos = n_pos > 0 ? n_pos : 1;
    uint64_t h1 = 0xcbf29ce484222325ull;
    uint64_t h2 = 0x9e3779b97f4a7c15ull;
    if (bmp != nullptr) {
        const uint32_t wh[2] = {mtmd_bitmap_get_nx(bmp), mtmd_bitmap_get_ny(bmp)};
        const unsigned char * data = mtmd_bitmap_get_data(bmp);
        const size_t bytes = mtmd_bitmap_get_n_bytes(bmp);
        h1 = kv_hash_mix(h1, wh, sizeof(wh));
        h2 = kv_hash_mix(h2, wh, sizeof(wh));
        h1 = kv_hash_mix(h1, &bytes, sizeof(bytes));
        h2 = kv_hash_mix(h2, &bytes, sizeof(bytes));
        if (data != nullptr && bytes > 0) {
            h1 = kv_hash_mix(h1, data, bytes);
            h2 = kv_hash_mix(h2, data, bytes);
        }
    }
    const uint64_t ord = static_cast<uint64_t>(ordinal);
    h1 = kv_hash_mix(h1, &ord, sizeof(ord));
    h2 = kv_hash_mix(h2, &ord, sizeof(ord));
    key.value  = h1;
    key.value2 = h2;
    return key;
}

bool b64_decode(const std::string & in, std::vector<uint8_t> & out);

bool decode_image_part(ht::Handle * h, const std::string & payload,
                       mtmd_bitmap ** out, std::string & err) {
    *out = nullptr;
    if (payload.empty()) {
        err = "图片数据为空";
        return false;
    }
    if (payload.find("://") != std::string::npos &&
        payload.compare(0, 5, "data:") != 0) {
        err = "仅支持 data URI 图片";
        return false;
    }
    std::vector<uint8_t> bytes;
    if (!b64_decode(payload, bytes) || bytes.empty()) {
        err = "图片 base64 解码失败";
        return false;
    }
    auto opt = mtmd_helper_init_opt_default();
    auto wrapper = mtmd_helper_bitmap_init_from_buf(
        h->mctx, bytes.data(), bytes.size(), false, opt);
    if (wrapper.video_ctx != nullptr) {
        mtmd_helper_video_free(wrapper.video_ctx);
        err = "聊天输入不支持视频";
        return false;
    }
    if (wrapper.bitmap == nullptr) {
        err = "图片解码失败（不支持的格式或损坏）";
        return false;
    }
    if (mtmd_bitmap_is_audio(wrapper.bitmap)) {
        mtmd_bitmap_free(wrapper.bitmap);
        err = "聊天图片输入不支持音频";
        return false;
    }
    *out = wrapper.bitmap;
    return true;
}

bool content_to_text(ht::Handle * h, const nlohmann::json & content,
                     std::vector<mtmd_bitmap *> & images,
                     std::vector<std::string> & ignored,
                     std::string & out) {
    out.clear();
    if (content.is_string()) {
        out = content.get<std::string>();
        return true;
    }
    if (!content.is_array()) {
        return true;
    }

    const char * marker = h->mctx != nullptr ? mtmd_get_marker(h->mctx) : nullptr;
    if (marker == nullptr || marker[0] == '\0') {
        marker = mtmd_default_marker();
    }

    for (const auto & part : content) {
        if (!part.is_object()) {
            continue;
        }
        std::string type = "unknown";
        if (part.contains("type") && part["type"].is_string()) {
            type = part["type"].get<std::string>();
        }
        if (type == "text") {
            if (part.contains("text") && part["text"].is_string()) {
                out += part["text"].get<std::string>();
            }
            continue;
        }

        std::string payload;
        if (type == "image_url") {
            auto it = part.find("image_url");
            if (it != part.end()) {
                if (it->is_string()) {
                    payload = it->get<std::string>();
                } else if (it->is_object() && it->contains("url") && (*it)["url"].is_string()) {
                    payload = (*it)["url"].get<std::string>();
                }
            }
        } else if (type == "image") {
            if (part.contains("data") && part["data"].is_string()) {
                payload = part["data"].get<std::string>();
            }
        } else {
            ignored.push_back(type);
            continue;
        }

        if (h->mctx == nullptr || !mtmd_support_vision(h->mctx)) {
            ht::set_error("ht_chat: 模型未加载视觉 mmproj，无法处理图片");
            return false;
        }
        mtmd_bitmap * bmp = nullptr;
        std::string err;
        if (!decode_image_part(h, payload, &bmp, err)) {
            ht::set_error("ht_chat: %s", err.c_str());
            return false;
        }
        images.push_back(bmp);
        out += marker;
    }
    return true;
}

bool has_template_junk(const std::string & s) {
    static const char * const keys[] = {
        "<unused", "<tool_call|", "<tool_response|", "<channel|", "<|tool_call",
    };
    for (const char * k : keys) {
        if (s.find(k) != std::string::npos) {
            return true;
        }
    }
    return false;
}

// 清理聊天协议标记：模板解析不可用或模型回显时，标记不能落进正文。
// 只剥离标记本身与思考通道，正文原样保留。
void strip_chat_markup(std::string & s) {
    // 整块删除 <|channel>thought ... <channel|>（含无换行的空思考通道）
    size_t pos = 0;
    while ((pos = s.find("<|channel>thought", pos)) != std::string::npos) {
        const size_t end = s.find("<channel|>", pos);
        if (end == std::string::npos) {
            s.erase(pos, std::strlen("<|channel>thought"));
            continue;
        }
        s.erase(pos, end + std::strlen("<channel|>") - pos);
    }
    for (const char * marker : {"<|channel>", "<channel|>", "<|turn>model\n",
                                "<|turn>", "<turn|>"}) {
        const size_t n = std::strlen(marker);
        size_t at = 0;
        while ((at = s.find(marker, at)) != std::string::npos) {
            s.erase(at, n);
        }
    }
    const size_t begin = s.find_first_not_of(" \t\r\n");
    if (begin == std::string::npos) {
        s.clear();
    } else if (begin > 0) {
        s.erase(0, begin);
    }
}

// CPU 采样（工具语法链 / 投机）必须读全量 logits。挂着的后端采样链会让
// decode 只产出候选 logits，而且后端链只能 backend_init 一次，重挂会断言失败；
// 因此接管前摘掉并丢弃缓存链，下次需要时按新参数重建。
void drop_cached_sampler(ht::Handle * h) {
    if (h->cached_sampler == nullptr) {
        return;
    }
    if (h->cached_sampler_attached) {
        llama_set_sampler(h->ctx, 0, nullptr);
    }
    llama_sampler_free(h->cached_sampler);
    h->cached_sampler = nullptr;
    h->cached_sampler_attached = false;
    h->has_cached_sampler = false;
}

// 逐 token 的原始输出经聊天模板解析器分流：思考通道发 HT_CB_THINK，
// 正文发 HT_CB_TOKEN，模板标记（<|channel> 等）不会混进正文。
struct StreamBridge {
    ht_stream_cb          sink      = nullptr;
    uint32_t              sink_ctx  = 0;
    void *                sink_user = nullptr;
    common_chat_session * session   = nullptr;
    common_chat_msg       prev;
    std::string           raw;

    bool degraded = false;

    // 首个生成片段到达的时间，用于统计首 token 延迟。
    std::chrono::steady_clock::time_point first_emit;
    bool                                  has_first_emit = false;

    bool forward(int32_t kind, const std::string & piece) const {
        if (sink == nullptr || piece.empty()) {
            return true;
        }
        return sink(sink_ctx, kind, piece.data(),
                    static_cast<int32_t>(piece.size()), 0, sink_user) == 0;
    }
};

int32_t bridge_emit(uint32_t /*ctx_id*/, int32_t /*kind*/, const void * data,
                    int32_t len, int32_t flags, void * user) {
    auto * b = static_cast<StreamBridge *>(user);
    if (b == nullptr || data == nullptr || len <= 0) {
        return 0;
    }
    if (!b->has_first_emit) {
        b->has_first_emit = true;
        b->first_emit     = std::chrono::steady_clock::now();
    }
    const std::string piece(static_cast<const char *>(data), static_cast<size_t>(len));
    b->raw += piece;
    if (b->session == nullptr) {
        return b->forward(HT_CB_TOKEN, piece) ? 0 : 1;
    }
    try {
        common_chat_input chunk(piece);
        // flags 是本次 token 的 id；特殊标记（<|channel>/<channel|>）按 token 匹配。
        if (flags >= 0) {
            chunk.tokens[0] = static_cast<llama_token>(flags);
        }
        const common_chat_msg & cur = b->session->feed(chunk);
        auto diffs = common_chat_msg_diff::compute_diffs(b->prev, cur);
        b->prev = cur;
        for (const auto & d : diffs) {
            if (!d.reasoning_content_delta.empty() &&
                !b->forward(HT_CB_THINK, d.reasoning_content_delta)) {
                return 1;
            }
            if (!d.content_delta.empty() &&
                !b->forward(HT_CB_TOKEN, d.content_delta)) {
                return 1;
            }
        }
    } catch (const std::exception &) {
        // 解析器拒绝当前片段时不再分流，余下内容按正文转发，避免整轮失败。
        b->session = nullptr;
        b->degraded = true;
        return b->forward(HT_CB_TOKEN, piece) ? 0 : 1;
    }
    return 0;
}

bool build_prompt(ht::Handle * h, const std::vector<ChatMsg> & msgs,
                  bool thinking, std::string & out) {
    std::vector<llama_chat_message> chat;
    chat.reserve(msgs.size());
    for (const auto & m : msgs) {
        chat.push_back({m.role.c_str(), m.content.c_str()});
    }

    const char * model_tmpl = llama_model_chat_template(h->model, nullptr);

    // Gemma 4 的 GGUF 模板是 Gemma DSL（<|turn>…<turn|>），
    // llama_chat_apply_template 不支持，必须显式构造，不能退回 chatml。
    if (model_tmpl != nullptr && std::strstr(model_tmpl, "<|turn>") != nullptr) {
        out.clear();
        for (const auto & m : msgs) {
            std::string role = (m.role == "assistant") ? "model" : m.role;
            if (role.empty()) {
                role = "user";
            }
            out += "<|turn>";
            out += role;
            out += "\n";
            out += m.content;
            out += "<turn|>\n";
        }
        out += "<|turn>model\n";
        if (!thinking) {
            // Gemma 通过空 thought channel 关闭思考，而不是 /no_think。
            out += "<|channel>thought\n<channel|>";
        }
        return true;
    }

    auto apply = [&](const char * tmpl) -> int32_t {
        const int32_t need = llama_chat_apply_template(
            tmpl, chat.data(), chat.size(), true, nullptr, 0);
        if (need < 0) {
            return need;
        }
        out.assign(static_cast<size_t>(need) + 1, '\0');
        const int32_t got = llama_chat_apply_template(
            tmpl, chat.data(), chat.size(), true, out.data(),
            static_cast<int32_t>(out.size()));
        if (got < 0) {
            return got;
        }
        out.resize(static_cast<size_t>(got));
        return got;
    };

    int32_t rc = apply(model_tmpl);
    if (rc < 0 && model_tmpl != nullptr) {
        // 只有模板本身像 ChatML 时才允许用它兜底，避免把 chatml 硬套到其它模型。
        if (std::strstr(model_tmpl, "<|im_start|>") != nullptr) {
            rc = apply(nullptr);
        } else {
            ht::set_error("ht_chat: 模型的聊天模板不受支持，且不是 ChatML");
            return false;
        }
    }
    if (rc < 0) {
        ht::set_error("ht_chat: 模型聊天模板无法应用");
        return false;
    }
    return true;
}

// /no_think 软开关只适用于 Qwen 系模板；Gemma 等模型不能注入该文本。
static bool model_is_qwen(const ht::Handle * h) {
    char name[256] = {0};
    const int32_t n = llama_model_meta_val_str(h->model, "general.name", name, sizeof(name));
    std::string text = (n > 0) ? std::string(name, static_cast<size_t>(n)) : std::string();
    const char * tmpl = llama_model_chat_template(h->model, nullptr);
    if (tmpl != nullptr) {
        text += tmpl;
    }
    for (char & c : text) {
        c = static_cast<char>(std::tolower(static_cast<unsigned char>(c)));
    }
    return text.find("qwen") != std::string::npos ||
           text.find("no_think") != std::string::npos;
}

bool b64_decode(const std::string & in, std::vector<uint8_t> & out) {
    std::string s;
    s.reserve(in.size());
    for (char c : in) {
        if (c == '\r' || c == '\n' || c == ' ' || c == '\t') {
            continue;
        }
        s.push_back(c);
    }
    // 允许 data:audio/wav;base64,....
    const size_t comma = s.find(',');
    if (s.compare(0, 5, "data:") == 0 && comma != std::string::npos) {
        s = s.substr(comma + 1);
    }

    static const int8_t table[256] = {
        -1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,
        -1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,
        -1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,62,-1,-1,-1,63,
        52,53,54,55,56,57,58,59,60,61,-1,-1,-1,-1,-1,-1,
        -1, 0, 1, 2, 3, 4, 5, 6, 7, 8, 9,10,11,12,13,14,
        15,16,17,18,19,20,21,22,23,24,25,-1,-1,-1,-1,-1,
        -1,26,27,28,29,30,31,32,33,34,35,36,37,38,39,40,
        41,42,43,44,45,46,47,48,49,50,51,-1,-1,-1,-1,-1,
        -1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,
        -1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,
        -1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,
        -1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,
        -1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,
        -1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,
        -1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,
        -1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,-1,
    };

    if (s.size() % 4 != 0) {
        return false;
    }
    out.clear();
    out.reserve(s.size() / 4 * 3);

    int32_t val = 0;
    int32_t bits = -8;
    for (char c : s) {
        if (c == '=') {
            break;
        }
        const int8_t d = table[static_cast<uint8_t>(c)];
        if (d < 0) {
            return false;
        }
        val = (val << 6) | d;
        bits += 6;
        if (bits >= 0) {
            out.push_back(static_cast<uint8_t>((val >> bits) & 0xFF));
            bits -= 8;
        }
    }
    return true;
}

} // namespace

namespace ht {

bool decode_tokens_from(llama_context * ctx, const std::vector<llama_token> & tokens,
                        llama_pos n_start) {
    if (n_start < 0 || static_cast<size_t>(n_start) >= tokens.size()) {
        return true;
    }
    const size_t begin = static_cast<size_t>(n_start);
    const int32_t nb = static_cast<int32_t>(llama_n_batch(ctx));
    llama_batch batch = llama_batch_init(nb, 0, 1);
    // 前缀已在 KV 中，只解码 tokens[n_start..]，位置从 n_start 开始。
    const int32_t total = static_cast<int32_t>(tokens.size() - begin);

    bool ok = true;
    for (int32_t off = 0; off < total; off += nb) {
        const int32_t m = std::min(nb, total - off);
        batch.n_tokens = m;
        for (int32_t i = 0; i < m; ++i) {
            batch.token[i]    = tokens[begin + static_cast<size_t>(off + i)];
            batch.pos[i]      = n_start + off + i;
            batch.n_seq_id[i] = 1;
            batch.seq_id[i][0] = 0;
            batch.logits[i]   = (off + i == total - 1) ? 1 : 0;
        }
        if (llama_decode(ctx, batch) != 0) {
            ok = false;
            break;
        }
    }
    llama_batch_free(batch);
    return ok;
}

bool decode_tokens(llama_context * ctx, const std::vector<llama_token> & tokens) {
    return decode_tokens_from(ctx, tokens, 0);
}

// 图片请求的预填充：从 n_past 处继续，跳过已经在 KV 中的文本 token；
// 图片 chunk 仍交给 mtmd 编码后按 embedding 解码。
// 与 mtmd_helper_eval_chunks 的唯一差别是支持从任意位置恢复，因此不能直接复用它。
int32_t eval_mm_chunks_from(mtmd_context * mctx, llama_context * ctx,
                            const mtmd_input_chunks * chunks,
                            llama_pos n_past, llama_pos * out_n_past) {
    const size_t n_chunks = mtmd_input_chunks_size(chunks);
    if (n_chunks == 0) {
        *out_n_past = n_past;
        return HT_OK;
    }
    const int32_t nb = static_cast<int32_t>(llama_n_batch(ctx));
    llama_pos chunk_start = 0; // chunk 从位置 0 起连续排布
    llama_pos cursor      = n_past;
    for (size_t i = 0; i < n_chunks; ++i) {
        const mtmd_input_chunk * chunk = mtmd_input_chunks_get(chunks, i);
        const bool last = i + 1 == n_chunks;
        if (mtmd_input_chunk_get_type(chunk) == MTMD_INPUT_CHUNK_TYPE_TEXT) {
            size_t n = 0;
            const llama_token * tk = mtmd_input_chunk_get_tokens_text(chunk, &n);
            if (tk == nullptr) {
                return HT_ERR_INTERNAL;
            }
            const llama_pos end = chunk_start + static_cast<llama_pos>(n);
            if (end <= cursor) {
                // 整段文本已在 KV 中
                chunk_start = end;
                continue;
            }
            const size_t skip  = static_cast<size_t>(cursor - chunk_start);
            const size_t total = n - skip;
            llama_batch batch = llama_batch_init(nb, 0, 1);
            bool ok = true;
            for (size_t off = 0; off < total && ok; off += static_cast<size_t>(nb)) {
                const size_t m = std::min(static_cast<size_t>(nb), total - off);
                batch.n_tokens = static_cast<int32_t>(m);
                for (size_t j = 0; j < m; ++j) {
                    const size_t idx   = skip + off + j;
                    batch.token[j]     = tk[idx];
                    batch.pos[j]       = chunk_start + static_cast<llama_pos>(idx);
                    batch.n_seq_id[j]  = 1;
                    batch.seq_id[j][0] = 0;
                    batch.logits[j]    = (last && off + j + 1 == total) ? 1 : 0;
                }
                ok = llama_decode(ctx, batch) == 0;
            }
            llama_batch_free(batch);
            if (!ok) {
                return HT_ERR_BACKEND;
            }
            cursor      = end;
            chunk_start = end;
        } else {
            const llama_pos chunk_end =
                chunk_start + mtmd_input_chunk_get_n_pos(chunk);
            if (chunk_end <= cursor) {
                // 整张图片已在 KV 中（键完全一致），直接跳过。
                chunk_start = chunk_end;
                continue;
            }
            // 游标落在图片内部时无法从中间恢复：丢掉该图已写入的部分，
            // 从图片起点整块重解码。
            llama_pos start = cursor;
            if (start > chunk_start) {
                llama_memory_seq_rm(llama_get_memory(ctx), 0, chunk_start, -1);
                start = chunk_start;
            }
            llama_pos next = start;
            if (mtmd_helper_eval_chunk_single(mctx, ctx, chunk, start, 0, nb,
                                              last, &next) != 0) {
                return HT_ERR_BACKEND;
            }
            cursor      = next;
            chunk_start = next;
        }
    }
    *out_n_past = cursor;
    return HT_OK;
}

bool parse_sampling(const nlohmann::json & req, SamplingParams & out,
                    const ModelParams * def) {
    if (!req.is_object()) {
        set_error("请求必须是 JSON 对象");
        return false;
    }
    // 先铺模型配置的默认值，请求里显式给出的字段再覆盖。
    if (def != nullptr) {
        out.temperature       = def->temperature;
        out.top_p             = def->top_p;
        out.top_k             = def->top_k;
        out.min_p             = def->min_p;
        out.repeat_penalty    = def->repeat_penalty;
        out.presence_penalty  = def->presence_penalty;
        out.frequency_penalty = def->frequency_penalty;
        out.seed              = def->seed;
    }
    htjson::get_int(req, "max_tokens", out.max_tokens);
    if (out.max_tokens <= 0) {
        htjson::get_int(req, "n_predict", out.max_tokens);
    }
    htjson::get_float(req, "temperature", out.temperature);
    htjson::get_float(req, "top_p", out.top_p);
    htjson::get_int(req, "top_k", out.top_k);
    htjson::get_float(req, "min_p", out.min_p);
    htjson::get_float(req, "repeat_penalty", out.repeat_penalty);
    htjson::get_float(req, "presence_penalty", out.presence_penalty);
    htjson::get_float(req, "frequency_penalty", out.frequency_penalty);
    htjson::get_u32(req, "seed", out.seed);

    auto it = req.find("stop");
    if (it != req.end()) {
        if (it->is_string()) {
            out.stop.push_back(it->get<std::string>());
        } else if (it->is_array()) {
            for (const auto & s : *it) {
                if (s.is_string()) {
                    out.stop.push_back(s.get<std::string>());
                }
            }
        }
    }

    // 未显式限长时不设 token 上限，由上下文余量决定结束点；
    // 固定 512 会把带思考的回复从中间截断。
    if (out.max_tokens <= 0)        { out.max_tokens = std::numeric_limits<int32_t>::max(); }
    if (out.temperature < 0.0f)     { out.temperature = 0.7f; }
    if (out.top_p <= 0.0f || out.top_p > 1.0f) { out.top_p = 0.95f; }
    if (out.top_k < 0)              { out.top_k = 0; }
    if (out.min_p < 0.0f || out.min_p > 1.0f)  { out.min_p = 0.0f; }
    if (out.repeat_penalty <= 0.0f) { out.repeat_penalty = 1.0f; }
    return true;
}

llama_sampler * build_sampler(const llama_vocab * vocab, const SamplingParams & p,
                              const std::string & grammar, llama_sampler ** grammar_out,
                              bool lazy_grammar) {
    auto sp = llama_sampler_chain_default_params();
    llama_sampler * chain = llama_sampler_chain_init(sp);
    if (chain == nullptr) {
        return nullptr;
    }
    const int32_t n_vocab = llama_vocab_n_tokens(vocab);

    // 工具语法改为「触发后才约束」：模板语法本身是扫描式的，只有模型真的开始
    // 输出工具调用标记时才需要逐 token 计算语法；纯文本/思考阶段走普通采样，
    // 否则每个 token 都要在 25 万词表上跑一次语法，吞吐会掉到三分之一。
    llama_sampler * grmr = nullptr;
    if (!grammar.empty()) {
        std::vector<llama_token> triggers;
        if (lazy_grammar) {
            for (const char * marker : {"<|tool_call>", "<tool_call>"}) {
                std::vector<llama_token> ids;
                if (tokenize_text(vocab, marker, false, true, ids) && ids.size() == 1) {
                    triggers.push_back(ids[0]);
                }
            }
        }
        if (!triggers.empty()) {
            grmr = llama_sampler_init_grammar_lazy_patterns(
                vocab, grammar.c_str(), "root", nullptr, 0,
                triggers.data(), triggers.size());
        }
        if (grmr == nullptr) {
            grmr = llama_sampler_init_grammar(vocab, grammar.c_str(), "root");
        }
        if (grmr != nullptr) {
            llama_sampler_chain_add(chain, grmr);
        }
    }
    if (grammar_out != nullptr) {
        *grammar_out = grmr;
    }

    if (p.repeat_penalty != 1.0f || p.presence_penalty != 0.0f ||
        p.frequency_penalty != 0.0f) {
        llama_sampler_chain_add(chain, llama_sampler_init_penalties(
            n_vocab, 64, p.repeat_penalty, p.frequency_penalty, p.presence_penalty));
    }
    if (p.top_k > 0) {
        llama_sampler_chain_add(chain, llama_sampler_init_top_k(p.top_k));
    }
    if (p.top_p > 0.0f && p.top_p < 1.0f) {
        llama_sampler_chain_add(chain, llama_sampler_init_top_p(p.top_p, 1));
    }
    if (p.min_p > 0.0f) {
        llama_sampler_chain_add(chain, llama_sampler_init_min_p(p.min_p, 1));
    }
    llama_sampler_chain_add(chain, llama_sampler_init_temp(p.temperature));
    llama_sampler_chain_add(chain, llama_sampler_init_dist(p.seed));
    return chain;
}

namespace {

llama_sampler * build_topk_chain(int32_t k) {
    auto sp = llama_sampler_chain_default_params();
    llama_sampler * chain = llama_sampler_chain_init(sp);
    if (chain != nullptr) {
        llama_sampler_chain_add(chain, llama_sampler_init_top_k(k));
    }
    return chain;
}

llama_sampler * build_post_chain(const SamplingParams & p) {
    auto sp = llama_sampler_chain_default_params();
    llama_sampler * chain = llama_sampler_chain_init(sp);
    if (chain == nullptr) {
        return nullptr;
    }
    if (p.top_p > 0.0f && p.top_p < 1.0f) {
        llama_sampler_chain_add(chain, llama_sampler_init_top_p(p.top_p, 1));
    }
    if (p.min_p > 0.0f) {
        llama_sampler_chain_add(chain, llama_sampler_init_min_p(p.min_p, 1));
    }
    llama_sampler_chain_add(chain, llama_sampler_init_temp(p.temperature));
    llama_sampler_chain_add(chain, llama_sampler_init_dist(p.seed));
    return chain;
}

bool fast_sampling_eligible(const SamplingParams & p, int32_t n_vocab) {
    return p.repeat_penalty == 1.0f && p.presence_penalty == 0.0f &&
           p.frequency_penalty == 0.0f &&
           p.top_k > 0 && p.top_k < n_vocab && p.top_k <= 1024;
}

} // namespace

bool tokenize_text(const llama_vocab * vocab, const std::string & text,
                   bool add_special, bool parse_special,
                   std::vector<llama_token> & out) {
    if (text.size() > static_cast<size_t>(INT32_MAX)) {
        return false;
    }
    int32_t n = llama_tokenize(vocab, text.c_str(), static_cast<int32_t>(text.size()),
                               nullptr, 0, add_special, parse_special);
    if (n == INT32_MIN) {
        return false;
    }
    if (n < 0) {
        n = -n;
    }
    out.resize(static_cast<size_t>(n));
    n = llama_tokenize(vocab, text.c_str(), static_cast<int32_t>(text.size()),
                       out.data(), n, add_special, parse_special);
    if (n < 0) {
        return false;
    }
    out.resize(static_cast<size_t>(n));
    return true;
}

int32_t generate(llama_context * ctx, const llama_vocab * vocab,
                 llama_sampler * sampler, const SamplingParams & params,
                 const std::atomic<bool> * cancel, llama_pos & n_past,
                 ht_stream_cb cb, uint32_t ctx_id, void * user,
                 std::string & text, int32_t & n_generated, std::string & stop_reason,
                 bool backend_sampling, bool fast_backend,
                 std::vector<llama_token> * out_tokens,
                 std::vector<llama_token> * kv_tokens) {
    text.clear();
    n_generated = 0;
    stop_reason = "length";
    const int32_t n_ctx = static_cast<int32_t>(llama_n_ctx(ctx));
    const int32_t n_vocab = llama_vocab_n_tokens(vocab);

    // 快路径：后端只做 top_k，把 k 个候选取回 CPU 再做 top_p/temp/dist，
    // 避免后端 top_p 对全词表 argsort。
    llama_sampler * post_chain = fast_backend ? build_post_chain(params) : nullptr;
    llama_sampler * full_chain = fast_backend ? build_sampler(vocab, params) : nullptr;
    struct FreeS {
        llama_sampler * a;
        llama_sampler * b;
        ~FreeS() {
            if (a) llama_sampler_free(a);
            if (b) llama_sampler_free(b);
        }
    } extra_guard{post_chain, full_chain};
    if (fast_backend && post_chain == nullptr) {
        set_error("生成: 创建采样器失败");
        return HT_ERR_INTERNAL;
    }

    // 复用单 token batch 与采样缓冲，避免每步 malloc/free。
    struct BatchGuard {
        llama_batch batch;
        BatchGuard() : batch(llama_batch_init(1, 0, 1)) {}
        ~BatchGuard() { llama_batch_free(batch); }
    } batch_guard;
    llama_batch & batch = batch_guard.batch;

    char        piece_buf[512];
    std::string piece_spill;
    std::vector<llama_token_data> cpu_cur;
    uint32_t fast_candidates = 0;

    while (n_generated < params.max_tokens) {
        if (cancel != nullptr && cancel->load(std::memory_order_acquire)) {
            stop_reason = "cancel";
            return HT_ERR_CANCELED;
        }
        if (n_past >= n_ctx) {
            stop_reason = "length";
            return HT_OK;
        }

        llama_token token = LLAMA_TOKEN_NULL;
        if (fast_backend && backend_sampling) {
            const llama_token * ids = llama_get_sampled_candidates_ith(ctx, -1);
            const float * lg = llama_get_sampled_logits_ith(ctx, -1);
            // 后端 top_k 的输出条数在整次请求内固定，只在首个 token 查一次。
            if (fast_candidates == 0) {
                fast_candidates = llama_get_sampled_candidates_count_ith(ctx, -1);
            }
            const uint32_t cnt = fast_candidates;
            if (ids != nullptr && lg != nullptr && cnt > 0 && cnt <= static_cast<uint32_t>(n_vocab)) {
                cpu_cur.resize(cnt);
                for (uint32_t i = 0; i < cnt; ++i) {
                    cpu_cur[i] = llama_token_data{ids[i], lg[i], 0.0f};
                }
                llama_token_data_array arr{cpu_cur.data(), cpu_cur.size(), -1, false};
                llama_sampler_apply(post_chain, &arr);
                if (arr.selected >= 0 && arr.selected < static_cast<int64_t>(arr.size)) {
                    token = arr.data[arr.selected].id;
                }
            }
            if (token == LLAMA_TOKEN_NULL && full_chain != nullptr) {
                const float * logits = llama_get_logits_ith(ctx, -1);
                if (logits != nullptr) {
                    cpu_cur.resize(static_cast<size_t>(n_vocab));
                    for (int32_t i = 0; i < n_vocab; ++i) {
                        cpu_cur[static_cast<size_t>(i)] = llama_token_data{i, logits[i], 0.0f};
                    }
                    llama_token_data_array arr{cpu_cur.data(), cpu_cur.size(), -1, false};
                    llama_sampler_apply(full_chain, &arr);
                    if (arr.selected >= 0 && arr.selected < static_cast<int64_t>(arr.size)) {
                        token = arr.data[arr.selected].id;
                        llama_sampler_accept(full_chain, token);
                    }
                }
            }
        } else {
            // 快路径不可用（未挂上后端或参数不满足）时退回完整 CPU 采样链。
            llama_sampler * active = full_chain != nullptr ? full_chain : sampler;
            if (backend_sampling && full_chain == nullptr) {
                // 后端采样已在 decode 内完成，直接取结果。
                token = llama_get_sampled_token_ith(ctx, -1);
                if (token != LLAMA_TOKEN_NULL) {
                    llama_sampler_accept(active, token);
                }
            }
            if (token == LLAMA_TOKEN_NULL) {
                const float * logits = llama_get_logits_ith(ctx, -1);
                if (logits == nullptr) {
                    set_error("生成: 取 logits 失败");
                    return HT_ERR_INTERNAL;
                }
                cpu_cur.resize(static_cast<size_t>(n_vocab));
                for (int32_t i = 0; i < n_vocab; ++i) {
                    cpu_cur[static_cast<size_t>(i)] = llama_token_data{i, logits[i], 0.0f};
                }
                llama_token_data_array arr{cpu_cur.data(), cpu_cur.size(), -1, false};
                llama_sampler_apply(active, &arr);
                if (arr.selected < 0 || arr.selected >= static_cast<int64_t>(arr.size)) {
                    set_error("生成: 采样器未选中 token");
                    return HT_ERR_INTERNAL;
                }
                token = arr.data[arr.selected].id;
                llama_sampler_accept(active, token);
            }
        }
        if (token < 0) {
            set_error("生成: 采样失败");
            return HT_ERR_INTERNAL;
        }
        if (llama_vocab_is_eog(vocab, token)) {
            stop_reason = "eog";
            return HT_OK;
        }
        if (out_tokens != nullptr) {
            // MIDI 等特殊 token 解码为空串，token id 必须独立收集。
            out_tokens->push_back(token);
        }

        int32_t     piece_len = llama_token_to_piece(
            vocab, token, piece_buf, sizeof(piece_buf), 0, false);
        const char * piece_data = piece_buf;
        if (piece_len < 0) {
            const int32_t need = -piece_len;
            piece_spill.resize(static_cast<size_t>(need) + 1);
            piece_len = llama_token_to_piece(
                vocab, token, piece_spill.data(),
                static_cast<int32_t>(piece_spill.size()), 0, false);
            piece_data = piece_spill.data();
        }
        if (piece_len > 0) {
            text.append(piece_data, static_cast<size_t>(piece_len));
            // flags 携带 token id：模板解析器需要按 token 识别 <|channel> 等特殊标记。
            const int32_t cr = emit_cb(cb, ctx_id, HT_CB_TOKEN, piece_data,
                                       piece_len, static_cast<int32_t>(token), user);
            if (cr != 0) {
                stop_reason = "cancel";
                return HT_ERR_CANCELED;
            }
        }
        ++n_generated;

        bool hit_stop = false;
        for (const auto & s : params.stop) {
            if (!s.empty() && text.size() >= s.size() &&
                text.compare(text.size() - s.size(), s.size(), s) == 0) {
                text.resize(text.size() - s.size());
                hit_stop = true;
                break;
            }
        }
        if (hit_stop) {
            stop_reason = "stop";
            return HT_OK;
        }

        if (n_generated >= params.max_tokens) {
            break;
        }

        batch.n_tokens     = 1;
        batch.token[0]     = token;
        batch.pos[0]       = n_past;
        batch.n_seq_id[0]  = 1;
        batch.seq_id[0][0] = 0;
        batch.logits[0]    = 1;
        if (llama_decode(ctx, batch) != 0) {
            set_error("生成: 解码 token 失败");
            return HT_ERR_BACKEND;
        }
        ++n_past;
        // 只记录真正写入 KV 的 token，保证快照 token 与 KV 位置一一对应。
        if (kv_tokens != nullptr) {
            kv_tokens->push_back(token);
        }
    }
    return HT_OK;
}

static bool decode_one_token(llama_context * ctx, llama_token token, llama_pos pos) {
    llama_batch batch = llama_batch_init(1, 0, 1);
    batch.n_tokens     = 1;
    batch.token[0]     = token;
    batch.pos[0]       = pos;
    batch.n_seq_id[0]  = 1;
    batch.seq_id[0][0] = 0;
    batch.logits[0]    = 1;
    const int32_t rc = llama_decode(ctx, batch);
    llama_batch_free(batch);
    return rc == 0;
}

static llama_token sample_from_logits(llama_sampler * sampler, const llama_vocab * vocab,
                                      const float * logits,
                                      std::vector<llama_token_data> & cur) {
    if (logits == nullptr) {
        return LLAMA_TOKEN_NULL;
    }
    const int32_t n_vocab = llama_vocab_n_tokens(vocab);
    cur.resize(static_cast<size_t>(n_vocab));
    for (int32_t i = 0; i < n_vocab; ++i) {
        cur[static_cast<size_t>(i)] = llama_token_data{i, logits[i], 0.0f};
    }
    llama_token_data_array arr{cur.data(), cur.size(), -1, false};
    llama_sampler_apply(sampler, &arr);
    if (arr.selected < 0 || arr.selected >= static_cast<int64_t>(arr.size)) {
        return LLAMA_TOKEN_NULL;
    }
    const llama_token token = arr.data[arr.selected].id;
    llama_sampler_accept(sampler, token);
    return token;
}

// 最小投机解码：draft 连续采样 k 个 token，主模型一次批量验证，
// 接受最长匹配前缀并用主模型的纠正 token 回填两边的 KV。
static int32_t generate_spec(Handle * h, llama_sampler * main_sampler,
                             llama_sampler * draft_sampler,
                             const SamplingParams & params,
                             const std::atomic<bool> * cancel, llama_pos & n_past,
                             ht_stream_cb cb, uint32_t ctx_id, void * user,
                             std::string & text, int32_t & n_generated,
                             std::string & stop_reason,
                             int32_t & accepted_total, int32_t & proposed_total,
                             std::vector<llama_token> * kv_tokens) {
    text.clear();
    n_generated = 0;
    stop_reason = "length";
    accepted_total = 0;
    proposed_total = 0;

    const int32_t n_ctx = std::min(static_cast<int32_t>(llama_n_ctx(h->ctx)),
                                   static_cast<int32_t>(llama_n_ctx(h->draft_ctx)));
    const int32_t k_max = std::max(1, h->params.spec_draft_max);
    const llama_vocab * vocab = h->vocab;

    std::vector<llama_token_data> cur_main;
    std::vector<llama_token_data> cur_draft;
    std::vector<llama_token> proposed;
    proposed.reserve(static_cast<size_t>(k_max));

    char        piece_buf[512];
    std::string piece_spill;

    auto emit_token = [&](llama_token token) -> bool {
        if (llama_vocab_is_eog(vocab, token)) {
            stop_reason = "eog";
            return false;
        }
        int32_t     piece_len = llama_token_to_piece(
            vocab, token, piece_buf, sizeof(piece_buf), 0, false);
        const char * piece_data = piece_buf;
        if (piece_len < 0) {
            const int32_t need = -piece_len;
            piece_spill.resize(static_cast<size_t>(need) + 1);
            piece_len = llama_token_to_piece(
                vocab, token, piece_spill.data(),
                static_cast<int32_t>(piece_spill.size()), 0, false);
            piece_data = piece_spill.data();
        }
        if (piece_len > 0) {
            text.append(piece_data, static_cast<size_t>(piece_len));
            // flags 携带 token id，供模板解析器识别特殊标记。
            if (emit_cb(cb, ctx_id, HT_CB_TOKEN, piece_data, piece_len,
                        static_cast<int32_t>(token), user) != 0) {
                stop_reason = "cancel";
                return false;
            }
        }
        ++n_generated;
        for (const auto & s : params.stop) {
            if (!s.empty() && text.size() >= s.size() &&
                text.compare(text.size() - s.size(), s.size(), s) == 0) {
                text.resize(text.size() - s.size());
                stop_reason = "stop";
                return false;
            }
        }
        if (n_generated >= params.max_tokens) {
            stop_reason = "length";
            return false;
        }
        return true;
    };

    const float * main_logits = llama_get_logits_ith(h->ctx, -1);
    const float * draft_logits = llama_get_logits_ith(h->draft_ctx, -1);
    if (main_logits == nullptr || draft_logits == nullptr) {
        set_error("投机: 缺少 prompt logits");
        return HT_ERR_INTERNAL;
    }

    while (n_generated < params.max_tokens) {
        if (cancel != nullptr && cancel->load(std::memory_order_acquire)) {
            stop_reason = "cancel";
            return HT_ERR_CANCELED;
        }
        if (n_past >= n_ctx) {
            stop_reason = "length";
            break;
        }
        const int32_t k = std::min(k_max, n_ctx - n_past - 1);
        if (k < 1) {
            stop_reason = "length";
            break;
        }

        const llama_token main_head = sample_from_logits(
            main_sampler, vocab, main_logits, cur_main);
        if (main_head == LLAMA_TOKEN_NULL) {
            set_error("投机: 主模型采样失败");
            return HT_ERR_INTERNAL;
        }
        if (llama_vocab_is_eog(vocab, main_head)) {
            stop_reason = "eog";
            break;
        }

        proposed.clear();
        const float * dlog = draft_logits;
        llama_pos dpos = n_past;
        for (int32_t i = 0; i < k; ++i) {
            const llama_token d = sample_from_logits(
                draft_sampler, h->draft_vocab, dlog, cur_draft);
            if (d == LLAMA_TOKEN_NULL) {
                break;
            }
            proposed.push_back(d);
            const bool d_eog = llama_vocab_is_eog(h->draft_vocab, d);
            if (!decode_one_token(h->draft_ctx, d, dpos)) {
                break;
            }
            ++dpos;
            dlog = llama_get_logits_ith(h->draft_ctx, -1);
            if (d_eog || dlog == nullptr) {
                break;
            }
        }
        if (proposed.empty()) {
            set_error("投机: draft 未产生候选");
            return HT_ERR_INTERNAL;
        }
        const int32_t kk = static_cast<int32_t>(proposed.size());
        proposed_total += kk;

        llama_batch vb = llama_batch_init(kk, 0, 1);
        vb.n_tokens = kk;
        for (int32_t i = 0; i < kk; ++i) {
            vb.token[i]     = proposed[static_cast<size_t>(i)];
            vb.pos[i]       = n_past + i;
            vb.n_seq_id[i]  = 1;
            vb.seq_id[i][0] = 0;
            vb.logits[i]    = 1;
        }
        const int32_t vrc = llama_decode(h->ctx, vb);
        llama_batch_free(vb);
        if (vrc != 0) {
            set_error("投机: 主模型验证解码失败");
            return HT_ERR_BACKEND;
        }

        int32_t accepted = 0;
        llama_token correction = LLAMA_TOKEN_NULL;
        bool have_correction = false;
        llama_token predict = main_head;
        for (int32_t i = 0; i < kk; ++i) {
            if (proposed[static_cast<size_t>(i)] == predict) {
                ++accepted;
                const float * row = llama_get_logits_ith(h->ctx, i);
                predict = sample_from_logits(main_sampler, vocab, row, cur_main);
                if (predict == LLAMA_TOKEN_NULL) {
                    set_error("投机: 主模型采样失败");
                    return HT_ERR_INTERNAL;
                }
            } else {
                correction = predict;
                have_correction = true;
                break;
            }
        }
        if (accepted == kk && !have_correction) {
            // 全部接受：上一轮循环最后一次采样就是 bonus token。
            correction = predict;
            have_correction = true;
        }
        accepted_total += accepted;

        bool keep_going = true;
        for (int32_t i = 0; i < accepted && keep_going; ++i) {
            keep_going = emit_token(proposed[static_cast<size_t>(i)]);
        }
        if (keep_going && have_correction && correction != LLAMA_TOKEN_NULL &&
            !llama_vocab_is_eog(vocab, correction)) {
            keep_going = emit_token(correction);
        }
        if (!keep_going) {
            break;
        }

        const llama_pos sync_pos = n_past + accepted;
        // 回退失败说明主 / 草稿模型无法丢弃被拒绝的草稿，继续解码会污染 KV。
        if (!llama_memory_seq_rm(llama_get_memory(h->ctx), 0, sync_pos, -1) ||
            !llama_memory_seq_rm(llama_get_memory(h->draft_ctx), 0, sync_pos, -1)) {
            set_error("投机: KV 回退失败");
            return HT_ERR_BACKEND;
        }

        if (have_correction && correction != LLAMA_TOKEN_NULL &&
            !llama_vocab_is_eog(vocab, correction)) {
            if (!decode_one_token(h->ctx, correction, sync_pos) ||
                !decode_one_token(h->draft_ctx, correction, sync_pos)) {
                set_error("投机: 回填纠正 token 失败");
                return HT_ERR_BACKEND;
            }
            n_past = sync_pos + 1;
            // 被接受的草稿 + 纠正 token 已经写入主模型 KV，同步记入快照序列。
            if (kv_tokens != nullptr) {
                for (int32_t i = 0; i < accepted; ++i) {
                    kv_tokens->push_back(proposed[static_cast<size_t>(i)]);
                }
                kv_tokens->push_back(correction);
            }
            main_logits = llama_get_logits_ith(h->ctx, -1);
            draft_logits = llama_get_logits_ith(h->draft_ctx, -1);
            if (main_logits == nullptr || draft_logits == nullptr) {
                set_error("投机: 回填后缺少 logits");
                return HT_ERR_INTERNAL;
            }
        } else {
            if (have_correction && correction != LLAMA_TOKEN_NULL &&
                llama_vocab_is_eog(vocab, correction)) {
                stop_reason = "eog";
            }
            n_past = sync_pos;
            if (kv_tokens != nullptr) {
                for (int32_t i = 0; i < accepted; ++i) {
                    kv_tokens->push_back(proposed[static_cast<size_t>(i)]);
                }
            }
            break;
        }
    }
    return HT_OK;
}

// MTP 投机解码（对齐 llama.cpp draft-mtp 的 Gemma4 共享 KV 流程）：
//   1. 用主模型当前 logits 采样出 token 并立即吐出；
//   2. 以该 token + 主模型 nextn 隐状态为输入，MTP 头连续草拟 k 个 token；
//   3. 主模型一次解码 [该 token, 草稿...]，按位置逐一采样验证；
//   4. 接受前缀 + 纠正/奖励 token 直接作为下一轮输入，不再单独回填纠正 token。
static int32_t generate_spec_mtp(Handle * h, llama_sampler * main_sampler,
                                 llama_sampler * draft_sampler,
                                 const SamplingParams & params,
                                 const std::atomic<bool> * cancel, llama_pos & n_past,
                                 ht_stream_cb cb, uint32_t ctx_id, void * user,
                                 std::string & text, int32_t & n_generated,
                                 std::string & stop_reason,
                                 int32_t & accepted_total, int32_t & proposed_total,
                                 std::vector<llama_token> * kv_tokens) {
    text.clear();
    n_generated = 0;
    stop_reason = "length";
    accepted_total = 0;
    proposed_total = 0;

    const int32_t n_ctx = std::min(static_cast<int32_t>(llama_n_ctx(h->ctx)),
                                   static_cast<int32_t>(llama_n_ctx(h->draft_ctx)));
    const int32_t k_max = std::max(1, h->params.spec_draft_max);
    const int32_t n_embd = llama_model_n_embd_out(h->draft_model);
    const llama_vocab * vocab = h->vocab;
    if (n_embd <= 0) {
        set_error("投机: MTP 状态维度无效");
        return HT_ERR_INTERNAL;
    }

    std::vector<llama_token_data> cur_main;
    std::vector<llama_token_data> cur_draft;
    std::vector<llama_token> proposed;
    proposed.reserve(static_cast<size_t>(k_max));
    std::vector<float> pending_h(static_cast<size_t>(n_embd), 0.0f);

    char        piece_buf[512];
    std::string piece_spill;

    auto emit_token = [&](llama_token token) -> bool {
        if (llama_vocab_is_eog(vocab, token)) {
            stop_reason = "eog";
            return false;
        }
        int32_t     piece_len = llama_token_to_piece(
            vocab, token, piece_buf, sizeof(piece_buf), 0, false);
        const char * piece_data = piece_buf;
        if (piece_len < 0) {
            const int32_t need = -piece_len;
            piece_spill.resize(static_cast<size_t>(need) + 1);
            piece_len = llama_token_to_piece(
                vocab, token, piece_spill.data(),
                static_cast<int32_t>(piece_spill.size()), 0, false);
            piece_data = piece_spill.data();
        }
        if (piece_len > 0) {
            text.append(piece_data, static_cast<size_t>(piece_len));
            // flags 携带 token id，供模板解析器识别特殊标记。
            if (emit_cb(cb, ctx_id, HT_CB_TOKEN, piece_data, piece_len,
                        static_cast<int32_t>(token), user) != 0) {
                stop_reason = "cancel";
                return false;
            }
        }
        ++n_generated;
        for (const auto & s : params.stop) {
            if (!s.empty() && text.size() >= s.size() &&
                text.compare(text.size() - s.size(), s.size(), s) == 0) {
                text.resize(text.size() - s.size());
                stop_reason = "stop";
                return false;
            }
        }
        if (n_generated >= params.max_tokens) {
            stop_reason = "length";
            return false;
        }
        return true;
    };

    const float * main_logits = llama_get_logits_ith(h->ctx, -1);
    const float * h_last = llama_get_embeddings_nextn_ith(h->ctx, -1);
    if (main_logits == nullptr || h_last == nullptr) {
        set_error("投机: 缺少 prompt 的 logits 或 MTP 隐状态");
        return HT_ERR_INTERNAL;
    }
    std::memcpy(pending_h.data(), h_last, sizeof(float) * static_cast<size_t>(n_embd));

    llama_token sampled = sample_from_logits(main_sampler, vocab, main_logits, cur_main);
    if (sampled == LLAMA_TOKEN_NULL) {
        set_error("投机: 主模型采样失败");
        return HT_ERR_INTERNAL;
    }

    while (n_generated < params.max_tokens) {
        if (cancel != nullptr && cancel->load(std::memory_order_acquire)) {
            stop_reason = "cancel";
            return HT_ERR_CANCELED;
        }
        if (llama_vocab_is_eog(vocab, sampled)) {
            stop_reason = "eog";
            break;
        }
        if (!emit_token(sampled)) {
            break;
        }
        if (n_past >= n_ctx - 1) {
            stop_reason = "length";
            break;
        }

        const int32_t k = std::min(k_max, n_ctx - n_past - 1);

        // 草拟：Gemma4 的 MTP 头与主模型共享 KV，每个草稿 token 都用同一位置。
        proposed.clear();
        {
            llama_token id_in = sampled;
            const float * h_in = pending_h.data();
            for (int32_t i = 0; i < k; ++i) {
                llama_batch_ext * db = llama_batch_ext_init(h->draft_ctx);
                const int32_t idx = llama_batch_ext_add_token(db, 0, id_in);
                if (idx < 0) {
                    llama_batch_ext_free(db);
                    break;
                }
                llama_pos dpos = n_past;
                llama_batch_ext_set_pos(db, idx, &dpos);
                llama_batch_ext_set_output_logits(db, idx, true);
                const llama_embd state{h_in, 1, static_cast<size_t>(n_embd)};
                llama_batch_ext_set_embd_state(db, idx, state);
                const int32_t drc = llama_process(
                    h->draft_ctx, LLAMA_PROCESS_TYPE_DECODE, db);
                llama_batch_ext_free(db);
                if (drc != 0) {
                    break;
                }
                const llama_token d = sample_from_logits(
                    draft_sampler, h->draft_vocab,
                    llama_get_logits_ith(h->draft_ctx, idx), cur_draft);
                const float * h_next = llama_get_embeddings_nextn_ith(h->draft_ctx, idx);
                if (d == LLAMA_TOKEN_NULL || llama_vocab_is_eog(h->draft_vocab, d)) {
                    break;
                }
                proposed.push_back(d);
                if (h_next == nullptr) {
                    break;
                }
                id_in = d;
                h_in = h_next;
            }
        }
        const int32_t kk = static_cast<int32_t>(proposed.size());
        if (kk == 0) {
            // 没有草稿时退化为普通单 token 解码。
            if (!decode_one_token(h->ctx, sampled, n_past)) {
                set_error("投机: 单 token 解码失败");
                return HT_ERR_BACKEND;
            }
            ++n_past;
            if (kv_tokens != nullptr) {
                kv_tokens->push_back(sampled);
            }
            const float * lg = llama_get_logits_ith(h->ctx, -1);
            const float * hn = llama_get_embeddings_nextn_ith(h->ctx, -1);
            if (lg == nullptr || hn == nullptr) {
                set_error("投机: 缺少解码后的 logits 或 MTP 隐状态");
                return HT_ERR_INTERNAL;
            }
            std::memcpy(pending_h.data(), hn, sizeof(float) * static_cast<size_t>(n_embd));
            sampled = sample_from_logits(main_sampler, vocab, lg, cur_main);
            if (sampled == LLAMA_TOKEN_NULL) {
                set_error("投机: 主模型采样失败");
                return HT_ERR_INTERNAL;
            }
            continue;
        }
        proposed_total += kk;

        // 验证：一次解码 [sampled, 草稿...]，每个位置都取 logits。
        llama_batch vb = llama_batch_init(kk + 1, 0, 1);
        vb.n_tokens = kk + 1;
        vb.token[0]     = sampled;
        vb.pos[0]       = n_past;
        vb.n_seq_id[0]  = 1;
        vb.seq_id[0][0] = 0;
        vb.logits[0]    = 1;
        for (int32_t i = 0; i < kk; ++i) {
            vb.token[i + 1]     = proposed[static_cast<size_t>(i)];
            vb.pos[i + 1]       = n_past + i + 1;
            vb.n_seq_id[i + 1]  = 1;
            vb.seq_id[i + 1][0] = 0;
            vb.logits[i + 1]    = 1;
        }
        const int32_t vrc = llama_decode(h->ctx, vb);
        llama_batch_free(vb);
        if (vrc != 0) {
            set_error("投机: 主模型验证解码失败");
            return HT_ERR_BACKEND;
        }

        int32_t accepted = 0;
        llama_token next_tok = LLAMA_TOKEN_NULL;
        for (int32_t i = 0; i < kk; ++i) {
            const llama_token t = sample_from_logits(
                main_sampler, vocab, llama_get_logits_ith(h->ctx, i), cur_main);
            if (t == LLAMA_TOKEN_NULL) {
                set_error("投机: 主模型采样失败");
                return HT_ERR_INTERNAL;
            }
            if (t == proposed[static_cast<size_t>(i)]) {
                ++accepted;
                continue;
            }
            next_tok = t;
            break;
        }
        if (next_tok == LLAMA_TOKEN_NULL) {
            next_tok = sample_from_logits(
                main_sampler, vocab, llama_get_logits_ith(h->ctx, kk), cur_main);
            if (next_tok == LLAMA_TOKEN_NULL) {
                set_error("投机: 主模型采样失败");
                return HT_ERR_INTERNAL;
            }
        }
        accepted_total += accepted;

        // 下一轮草拟所需的隐状态：保留前缀最后位置（sampled + 已接受草稿）的 nextn 行。
        const float * hn = llama_get_embeddings_nextn_ith(h->ctx, accepted);
        if (hn == nullptr) {
            set_error("投机: 缺少验证后的 MTP 隐状态");
            return HT_ERR_INTERNAL;
        }
        std::memcpy(pending_h.data(), hn, sizeof(float) * static_cast<size_t>(n_embd));

        bool keep_going = true;
        for (int32_t i = 0; i < accepted && keep_going; ++i) {
            keep_going = emit_token(proposed[static_cast<size_t>(i)]);
        }
        if (!keep_going) {
            break;
        }

        // 保留 [sampled, 已接受草稿] 的 KV，丢掉被拒绝的草稿位置。
        n_past += 1 + accepted;
        if (!llama_memory_seq_rm(llama_get_memory(h->ctx), 0, n_past, -1)) {
            set_error("投机: KV 回退失败");
            return HT_ERR_BACKEND;
        }
        if (kv_tokens != nullptr) {
            kv_tokens->push_back(sampled);
            for (int32_t i = 0; i < accepted; ++i) {
                kv_tokens->push_back(proposed[static_cast<size_t>(i)]);
            }
        }

        sampled = next_tok;
    }
    return HT_OK;
}

int32_t chat_impl(Handle * h, const char * req_json, ht_stream_cb cb,
                  uint32_t ctx_id, void * user, char ** out_json) {
    if (out_json == nullptr) {
        set_error("ht_chat: out_json 为空");
        return HT_ERR_ARG;
    }
    *out_json = nullptr;
    if (h == nullptr || !h->loaded.load(std::memory_order_acquire)) {
        set_error("ht_chat: 模型未加载");
        return HT_ERR_NOT_LOADED;
    }
    if (req_json == nullptr) {
        set_error("ht_chat: req_json 为空");
        return HT_ERR_ARG;
    }

    nlohmann::json req;
    try {
        req = nlohmann::json::parse(req_json);
    } catch (const std::exception & e) {
        set_error("ht_chat: 解析请求失败: %s", e.what());
        return HT_ERR_ARG;
    }

    std::unique_lock<std::mutex> lk(h->mu, std::try_to_lock);
    if (!lk.owns_lock()) {
        set_error("ht_chat: 句柄正在执行其它请求");
        return HT_ERR_BUSY;
    }
    if (!h->loaded.load(std::memory_order_acquire)) {
        set_error("ht_chat: 模型未加载");
        return HT_ERR_NOT_LOADED;
    }
    h->cancel.store(false, std::memory_order_release);

    auto mit = req.find("messages");
    if (mit == req.end() || !mit->is_array() || mit->empty()) {
        set_error("ht_chat: messages 必须是非空数组");
        return HT_ERR_ARG;
    }

    std::vector<ChatMsg> msgs;
    std::vector<std::string> ignored;
    std::vector<mtmd_bitmap *> images;
    struct ImageGuard {
        std::vector<mtmd_bitmap *> & v;
        ~ImageGuard() {
            for (mtmd_bitmap * b : v) {
                if (b != nullptr) {
                    mtmd_bitmap_free(b);
                }
            }
        }
    } image_guard{images};

    for (const auto & m : *mit) {
        if (!m.is_object()) {
            set_error("ht_chat: messages 元素必须是对象");
            return HT_ERR_ARG;
        }
        ChatMsg msg;
        if (m.contains("role") && m["role"].is_string()) {
            msg.role = m["role"].get<std::string>();
        } else {
            msg.role = "user";
        }
        if (m.contains("content")) {
            if (!content_to_text(h, m["content"], images, ignored, msg.content)) {
                return HT_ERR_ARG;
            }
        }
        msgs.push_back(std::move(msg));
    }
    const bool has_images = !images.empty();

    bool thinking = true;
    htjson::get_bool(req, "thinking", thinking);
    // OpenAI 兼容层的关闭思考开关走 chat_template_kwargs.enable_thinking。
    if (req.contains("chat_template_kwargs") && req["chat_template_kwargs"].is_object()) {
        htjson::get_bool(req["chat_template_kwargs"], "enable_thinking", thinking);
    }
    if (!thinking && model_is_qwen(h)) {
        for (auto it = msgs.rbegin(); it != msgs.rend(); ++it) {
            if (it->role == "user") {
                it->content += " /no_think";
                break;
            }
        }
    }

    ht::SamplingParams sp;
    if (!ht::parse_sampling(req, sp, &h->params)) {
        return HT_ERR_ARG;
    }

    // 有聊天模板时统一走 common_chat：提示词由模板渲染，生成过程由解析器
    // 分流思考与正文。模板不可用时退回手工提示与原文转发。
    std::unique_ptr<common_chat_session> session;
    std::string grammar;
    bool tool_required = false;
    const bool has_tools = req.contains("tools") && req["tools"].is_array() && !req["tools"].empty();
    std::string prompt;
    if (h->chat_tmpls != nullptr) {
        try {
            common_json cj = common_json::parse(req_json);
            if (has_images) {
                // common_chat 只识别字符串 content；把已解码图片的 media marker
                // 按原顺序写回 JSON，再交给模板。其余字段（tool_calls 等）保持不变。
                auto & jmsgs = cj.at("messages");
                for (size_t i = 0; i < jmsgs.size() && i < msgs.size(); ++i) {
                    if (jmsgs[i].is_object() && jmsgs[i].contains("content") &&
                        jmsgs[i]["content"].is_array()) {
                        jmsgs[i]["content"] = msgs[i].content;
                    }
                }
            }
            common_chat_templates_inputs in;
            in.messages = common_chat_msgs_parse_oaicompat(cj.at("messages"));
            if (has_tools) {
                in.tools = common_chat_tools_parse_oaicompat(cj.at("tools"));
                if (cj.contains("tool_choice")) {
                    std::string tcs = "auto";
                    const auto & tc = cj.at("tool_choice");
                    if (tc.is_string()) {
                        tcs = tc.get<std::string>();
                    } else if (tc.is_object()) {
                        tcs = "required"; // 指定具体函数时按必须调用处理
                    }
                    in.tool_choice = common_chat_tool_choice_parse_oaicompat(tcs);
                    tool_required = in.tool_choice == COMMON_CHAT_TOOL_CHOICE_REQUIRED;
                }
            }
            in.use_jinja             = true;
            in.add_generation_prompt = true;
            in.enable_thinking       = thinking;
            in.parallel_tool_calls   = false;
            in.reasoning_format      = COMMON_REASONING_FORMAT_AUTO;
            // 模板自定义开关（如 Gemma 4 的 reasoning_strength）必须是合法 JSON 字面量：
            // common_chat 会对字符串值做 json::parse，传裸字符串会抛异常并导致模板回退。
            if (req.contains("chat_template_kwargs") && req["chat_template_kwargs"].is_object()) {
                for (auto it = req["chat_template_kwargs"].begin();
                     it != req["chat_template_kwargs"].end(); ++it) {
                    if (it.key() == "enable_thinking" || it.value().is_null()) {
                        continue;
                    }
                    in.chat_template_kwargs[it.key()] = it.value().dump();
                }
            }

            session.reset(new common_chat_session(h->chat_tmpls, h->vocab, in));
            prompt  = session->prompt().str();
            grammar = session->grammar();
            for (const auto & s : session->additional_stops()) {
                if (!s.empty()) {
                    sp.stop.push_back(s);
                }
            }
        } catch (const std::exception &) {
            // 模板不可用或消息无法解析：退回手工提示，正文不能丢。
            session.reset();
            grammar.clear();
        }
    }
    if (!session) {
        if (!build_prompt(h, msgs, thinking, prompt)) {
            return HT_ERR_ARG;
        }
    }
    const bool has_grammar = !grammar.empty();

    std::vector<llama_token> tokens;
    if (has_images) {
        const char * marker = mtmd_get_marker(h->mctx);
        if (marker == nullptr || marker[0] == '\0') {
            marker = mtmd_default_marker();
        }
        size_t count = 0;
        for (size_t pos = prompt.find(marker); pos != std::string::npos;
             pos = prompt.find(marker, pos + std::strlen(marker))) {
            ++count;
        }
        if (count != images.size()) {
            set_error("ht_chat: 模板中的图片标记数(%zu)与图片数(%zu)不一致",
                      count, images.size());
            return HT_ERR_ARG;
        }
    }

    // 图片请求先按 chunk 分词：既用于确定可复用的位置键（含图片内容哈希），
    // 也供后面的预填充直接使用。首图之后的 KV 取决于像素，token 相同不代表
    // 内容相同，因此图片以内容入键，键一致才复用。
    struct ChunksHolder {
        mtmd_input_chunks * p = nullptr;
        ~ChunksHolder() {
            if (p != nullptr) {
                mtmd_input_chunks_free(p);
            }
        }
    } img_chunks;
    if (has_images) {
        mtmd_input_text input{prompt.c_str(), prompt.size(), true, true};
        img_chunks.p = mtmd_input_chunks_init();
        std::vector<const mtmd_bitmap *> bmps(images.begin(), images.end());
        const int32_t rc = mtmd_tokenize(h->mctx, img_chunks.p, &input,
                                         bmps.data(), bmps.size());
        if (rc != 0) {
            set_error("ht_chat: 图片 tokenize 失败（code=%d）", rc);
            return HT_ERR_ARG;
        }
    }
    if (!has_images) {
        // 模板渲染的提示词自带 BOS 时不能再由分词器补一次，否则模型会立刻 EOG。
        bool add_special = true;
        if (session) {
            const llama_token bos = llama_vocab_bos(h->vocab);
            char bos_piece[64];
            const int32_t bos_len = bos == LLAMA_TOKEN_NULL
                ? -1
                : llama_token_to_piece(h->vocab, bos, bos_piece, sizeof(bos_piece), 0, false);
            if (bos_len > 0 &&
                prompt.compare(0, static_cast<size_t>(bos_len), bos_piece,
                               static_cast<size_t>(bos_len)) == 0) {
                add_special = false;
            }
        }
        if (!ht::tokenize_text(h->vocab, prompt, add_special, true, tokens) || tokens.empty()) {
            set_error("ht_chat: 提示词分词失败");
            return HT_ERR_INTERNAL;
        }
        if (tokens.size() > static_cast<size_t>(llama_n_ctx(h->ctx))) {
            set_error("ht_chat: 提示词 %zu token 超过上下文 %u",
                      tokens.size(), llama_n_ctx(h->ctx));
            return HT_ERR_ARG;
        }
    }

    // 提示词的位置键：文本 token 逐位入键，图片整块入键。跨请求复用只按
    // 键序列比较，键一致的位置数才可以从快照恢复。
    std::vector<ht::KvKey> prompt_keys;
    if (has_images) {
        size_t img_index = 0;
        for (size_t i = 0; i < mtmd_input_chunks_size(img_chunks.p); ++i) {
            const mtmd_input_chunk * chunk = mtmd_input_chunks_get(img_chunks.p, i);
            if (mtmd_input_chunk_get_type(chunk) == MTMD_INPUT_CHUNK_TYPE_TEXT) {
                size_t n = 0;
                const llama_token * tk = mtmd_input_chunk_get_tokens_text(chunk, &n);
                for (size_t k = 0; tk != nullptr && k < n; ++k) {
                    prompt_keys.push_back(ht::KvKey::from_token(tk[k]));
                }
                continue;
            }
            const mtmd_bitmap * bmp =
                img_index < images.size() ? images[img_index] : nullptr;
            prompt_keys.push_back(make_image_key(
                bmp, mtmd_input_chunk_get_n_pos(chunk), i));
            ++img_index;
        }
    } else {
        prompt_keys.reserve(tokens.size());
        for (llama_token t : tokens) {
            prompt_keys.push_back(ht::KvKey::from_token(t));
        }
    }

    // 投机与语法链都要求 CPU 全量 logits；懒语法在触发前本身不生效，
    // 因此带工具时也可以让 MTP 继续加速。图片只影响预填充，不阻碍投机。
    bool spec_active = h->draft_ctx != nullptr && h->params.spec_draft_max > 0;
    // 混合 / 循环架构的主模型靠逐 token 状态快照回退被拒绝的草稿；快照数量
    // 不足时投机验证无法回退，直接关闭投机比污染 KV 更安全。
    if (spec_active && !h->kv_can_trim_tail &&
        llama_n_rs_seq(h->ctx) < static_cast<uint32_t>(h->params.spec_draft_max)) {
        spec_active = false;
    }

    llama_sampler * sampler = nullptr;
    bool backend_sampling = false;
    bool fast_backend = false;
    bool sampler_owned = false;
    if (spec_active || has_grammar) {
        // 前一个请求缓存的后端采样链会让 decode 只输出候选 logits，
        // 导致工具模板输出变成特殊 token 串，必须摘掉。
        drop_cached_sampler(h);
        sampler = ht::build_sampler(h->vocab, sp, grammar, nullptr, !tool_required);
        if (sampler == nullptr) {
            set_error("ht_chat: 创建采样器失败");
            return HT_ERR_INTERNAL;
        }
        sampler_owned = true;
    } else {
        fast_backend = fast_sampling_eligible(sp, llama_vocab_n_tokens(h->vocab));

        ht::SamplerKey key;
        key.fast             = fast_backend;
        key.top_k            = sp.top_k;
        key.top_p            = sp.top_p;
        key.min_p            = sp.min_p;
        key.temperature      = sp.temperature;
        key.repeat_penalty   = sp.repeat_penalty;
        key.presence_penalty = sp.presence_penalty;
        key.frequency_penalty = sp.frequency_penalty;
        key.seed             = sp.seed;

        if (h->has_cached_sampler && h->cached_sampler_key.matches(key)) {
            // 参数未变：沿用已挂载的后端链，避免再次 sched_reserve。
            sampler = h->cached_sampler;
            if (h->cached_sampler_attached) {
                backend_sampling = true;
            } else {
                backend_sampling = llama_set_sampler(h->ctx, 0, sampler);
                h->cached_sampler_attached = backend_sampling;
            }
            llama_sampler_reset(sampler);
        } else {
            if (h->cached_sampler != nullptr) {
                if (h->cached_sampler_attached) {
                    llama_set_sampler(h->ctx, 0, nullptr);
                }
                llama_sampler_free(h->cached_sampler);
                h->cached_sampler = nullptr;
                h->has_cached_sampler = false;
            }
            sampler = fast_backend
                ? build_topk_chain(sp.top_k)
                : ht::build_sampler(h->vocab, sp);
            if (sampler == nullptr) {
                set_error("ht_chat: 创建采样器失败");
                return HT_ERR_INTERNAL;
            }
            // 在首次 decode（含 prompt）前挂上，避免 WARMUP 之外的重复 reserve。
            backend_sampling = llama_set_sampler(h->ctx, 0, sampler);
            h->cached_sampler = sampler;
            h->cached_sampler_attached = backend_sampling;
            h->has_cached_sampler = true;
            h->cached_sampler_key = key;
        }
    }
    struct OwnedSampler {
        llama_sampler * s;
        ~OwnedSampler() { if (s != nullptr) llama_sampler_free(s); }
    } owned_sampler{sampler_owned ? sampler : nullptr};

    const auto prefill_start = std::chrono::steady_clock::now();

    // 按 cache_key 复用提示词前缀：同一智能体的系统提示词与工具 Schema 稳定，
    // 命中时只解码后缀；未命中或缓存关闭时回退全量 prefill。
    std::string cache_key;
    htjson::get_string(req, "cache_key", cache_key);
    // 保留档位（三档）：
    //   2 = 人格智能体（琉璃 / 月华），完整上下文跨轮保留；
    //   1 = 热点子智能体（静态 kv_cache_hot_agents 或运行时热点名单列出的），保留系统提示词+工具；
    //   0 = 一次性智能体，只在同一轮连续调用里复用现场 seq，换 key 即丢。
    int32_t cache_priority = 0;
    htjson::get_int(req, "cache_priority", cache_priority);
    int32_t cache_tier = cache_priority >= 2 ? 2 : 0;
    if (cache_tier < 2 && !cache_key.empty()) {
        const auto & hot = h->params.kv_cache_hot_agents;
        if (std::find(hot.begin(), hot.end(), cache_key) != hot.end() ||
            ht::kv_is_hot_agent(cache_key)) {
            cache_tier = 1;
        }
    }
    ht::KvPrefixCache & kv_cache = h->kv_prefix_cache;
    const bool cache_on   = kv_cache.enabled() && !cache_key.empty();
    const bool cache_keep = cache_on && cache_tier >= 1;

    llama_pos n_past = 0;
    size_t cached_tokens = 0;
    bool prefix_ready = false;
    // 惰性保存：seq 0 的活动状态只在换 key 时落成快照，同一 key 的连续调用
    // （工具结果回填、多轮推理）不再每次都做一次整段 D2H 拷贝。
    if (kv_cache.active_key() != cache_key) {
        kv_cache.flush_active(h->ctx);
    }
    if (cache_on) {
        size_t common = 0;
        size_t stored = 0;   // 现有序列（现场或快照）的键数
        bool from_live = false;
        bool candidate = false;
        if (kv_cache.active_key() == cache_key) {
            stored    = kv_cache.active_keys().size();
            common    = ht::common_prefix_len(kv_cache.active_keys(), prompt_keys);
            from_live = true;
            candidate = common > 0;
        } else if (cache_keep &&
                   kv_cache.restore(h->ctx, cache_key, prompt_keys, common, &stored,
                                    /*extend_only=*/!h->kv_can_trim_tail)) {
            candidate = true;
        }
        // 混合 / 循环架构（如 qwen35 的 SSM 层）没有逐 token 的 KV，序列无法
        // 从尾部回退。此时只有新提示词完整覆盖现有序列、并且还有新增内容，
        // 才能不裁剪直接续算；其余情况必须整段重算。
        if (candidate && !h->kv_can_trim_tail &&
            (common < stored || prompt_keys.size() <= stored)) {
            candidate = false;
        }
        if (candidate) {
            size_t keep = common;
            if (h->kv_can_trim_tail) {
                // 全量命中时要重算最后一个键，否则本次请求没有可用 logits：
                // 文本退 1 位，图片退整块（从图片起点重新解码）。
                if (keep > 0 && keep == prompt_keys.size()) {
                    --keep;
                }
            } else {
                keep = stored;
            }
            llama_pos pos = 0;
            for (size_t i = 0; i < keep; ++i) {
                pos += prompt_keys[i].n_pos;
            }
            // 只有能裁剪尾部时才需要移除公共前缀之后的内容；循环架构走
            // 「完整覆盖」分支，原序列本身就是新提示词的前缀，无需裁剪。
            bool kv_ok = true;
            if (h->kv_can_trim_tail) {
                kv_ok = llama_memory_seq_rm(llama_get_memory(h->ctx), 0, pos, -1);
            }
            if (keep > 0 && kv_ok) {
                n_past        = pos;
                cached_tokens = static_cast<size_t>(pos);
                prefix_ready  = true;
                // 裁剪后 seq 0 只剩公共前缀：活动声明同步收缩，避免中途失败时
                // 声明比实际 KV 更长。
                kv_cache.set_active(
                    cache_key,
                    std::vector<ht::KvKey>(prompt_keys.begin(),
                                           prompt_keys.begin() + keep),
                    cache_tier);
                if (from_live) {
                    ht::kv_note_live_hit();
                }
            } else if (!kv_ok) {
                // 现场 seq 与当前上下文不兼容（快照/裁剪失败）：丢掉快照并整段
                // 重算，避免后续请求反复撞上同一份坏状态。
                kv_cache.drop(cache_key);
            }
        }
    }
    if (!prefix_ready) {
        kv_cache.clear_active();
        llama_memory_seq_rm(llama_get_memory(h->ctx), 0, -1, -1);
        n_past = 0;
    }
    if (spec_active && !h->draft_is_mtp) {
        llama_memory_seq_rm(llama_get_memory(h->draft_ctx), 0, -1, -1);
    }

    // 本次请求实际写入 seq 0 的完整键序列：提示词（含图片）+ 已解码的生成 token。
    // 生成中断时它仍是实际 KV 的前缀，恢复时按公共前缀裁剪即可。
    std::vector<ht::KvKey> kv_keys;
    std::vector<llama_token> gen_tokens;

    if (has_images) {
        const int32_t ev = ht::eval_mm_chunks_from(
            h->mctx, h->ctx, img_chunks.p, n_past, &n_past);
        if (ev != 0) {
            set_error("ht_chat: 多模态提示解码失败（code=%d）", ev);
            return HT_ERR_BACKEND;
        }
        kv_keys = prompt_keys;
    } else {
        if (static_cast<size_t>(n_past) < tokens.size() &&
            !decode_tokens_from(h->ctx, tokens, n_past)) {
            set_error("ht_chat: 提示词解码失败");
            return HT_ERR_BACKEND;
        }
        n_past = static_cast<llama_pos>(tokens.size());
        if (spec_active && !h->draft_is_mtp && !decode_tokens(h->draft_ctx, tokens)) {
            set_error("ht_chat: draft 提示词解码失败");
            return HT_ERR_BACKEND;
        }
        kv_keys = prompt_keys;
        if (cache_on) {
            kv_cache.set_active(cache_key, prompt_keys, cache_tier);
        }
    }
    const size_t prompt_len = static_cast<size_t>(n_past);
    const double prefill_ms = std::chrono::duration<double, std::milli>(
        std::chrono::steady_clock::now() - prefill_start).count();
    // 只统计生成阶段：预填充（尤其是长上下文）与模型装载不应算进输出速度。
    const auto gen_start = std::chrono::steady_clock::now();

    // 请求结束时只更新「活动键序列」并置脏，真正的快照拷贝推迟到换 key /
    // 卸载 / 退出（惰性保存）：同一智能体下一轮（工具结果回填）直接从生成
    // 结束处续算，不再每次都做一次整段 D2H 拷贝。
    //
    // 键序列覆盖全部历史（含图片块）与生成 token，因此含图请求也能整段复用；
    // 图片以内容哈希入键，换图后公共前缀自然停在图片起点。
    struct KvSnapshotCommit {
        ht::KvPrefixCache * cache;
        const std::string * key;
        const std::vector<ht::KvKey> * prompt;
        const std::vector<llama_token> * generated;
        int tier;
        bool armed;

        KvSnapshotCommit(ht::KvPrefixCache * c, const std::string * k,
                         const std::vector<ht::KvKey> * p,
                         const std::vector<llama_token> * g, int t, bool a)
            : cache(c), key(k), prompt(p), generated(g), tier(t), armed(a) {}

        ~KvSnapshotCommit() {
            if (!armed || cache == nullptr) {
                return;
            }
            std::vector<ht::KvKey> seq = *prompt;
            if (generated != nullptr && !generated->empty()) {
                seq.reserve(seq.size() + generated->size());
                for (llama_token t : *generated) {
                    seq.push_back(ht::KvKey::from_token(t));
                }
            }
            if (seq.empty()) {
                return;
            }
            cache->set_active(*key, seq, tier);
            cache->mark_dirty();
        }
    } kv_commit(&kv_cache, &cache_key, &kv_keys, &gen_tokens,
                cache_tier, cache_on);

    // MTP 草稿不预填 prompt：它共享主模型 KV，草拟与验证都由生成函数驱动。
    if (spec_active && h->draft_is_mtp) {
        if (llama_model_n_embd_out(h->draft_model) <= 0) {
            spec_active = false;
        }
    }

    // 生成阶段的原始 token 一律经 bridge 分流：思考走 HT_CB_THINK，正文走 HT_CB_TOKEN。
    StreamBridge bridge;
    bridge.sink      = cb;
    bridge.sink_ctx  = ctx_id;
    bridge.sink_user = user;
    bridge.session   = session.get();

    std::string text;
    std::string stop_reason;
    int32_t n_gen = 0;
    int32_t draft_accepted = 0;
    int32_t draft_proposed = 0;
    int32_t rc = HT_OK;
    if (spec_active) {
        llama_sampler * draft_sampler = nullptr;
        if (h->draft_is_mtp) {
            auto dsp = llama_sampler_chain_default_params();
            draft_sampler = llama_sampler_chain_init(dsp);
            if (draft_sampler != nullptr) {
                llama_sampler_chain_add(draft_sampler, llama_sampler_init_greedy());
            }
        } else {
            draft_sampler = ht::build_sampler(h->draft_vocab, sp);
        }
        if (draft_sampler == nullptr) {
            set_error("ht_chat: 创建 draft 采样器失败");
            return HT_ERR_INTERNAL;
        }
        // 生成 token 一律追踪：图片块的位置数已按真实 n_pos 入键，
        // 生成阶段从图片之后继续，位置与提示词首尾相接。
        std::vector<llama_token> * track = &gen_tokens;
        if (h->draft_is_mtp) {
            rc = generate_spec_mtp(h, sampler, draft_sampler, sp, &h->cancel, n_past,
                                   bridge_emit, 0, &bridge, text, n_gen, stop_reason,
                                   draft_accepted, draft_proposed, track);
        } else {
            rc = generate_spec(h, sampler, draft_sampler, sp, &h->cancel, n_past,
                               bridge_emit, 0, &bridge, text, n_gen, stop_reason,
                               draft_accepted, draft_proposed, track);
        }
        llama_sampler_free(draft_sampler);
    } else {
        rc = ht::generate(h->ctx, h->vocab, sampler, sp, &h->cancel,
                          n_past, bridge_emit, 0, &bridge, text, n_gen, stop_reason,
                          backend_sampling, fast_backend, nullptr,
                          &gen_tokens);
    }
    if (rc != HT_OK) {
        return rc;
    }

    nlohmann::json out;
    out["tokens"] = n_gen;
    out["stop"]   = stop_reason;
    out["draft_accepted"] = draft_accepted;
    out["draft_proposed"] = draft_proposed;
    // 上下文缓存观测：命中长度、预填充耗时与首 token 延迟。
    out["prompt_tokens"] = prompt_len;
    out["cached_tokens"] = cached_tokens;
    out["prefill_ms"]    = prefill_ms;
    // 缓存策略观测：保存 / 恢复 / 放弃 / 淘汰的累计计数。
    // 配合 cached_tokens 才能判断「惰性保存 + peek 阈值 + 三档保留」是否奏效。
    {
        const ht::KvStats kvs = ht::kv_stats_snapshot();
        out["kv_cache"] = {
            {"tier", cache_tier},
            {"live_hits", kvs.live_hits},
            {"saved", kvs.saved},
            {"saved_mb", static_cast<double>(kvs.saved_bytes) / (1024.0 * 1024.0)},
            {"restored", kvs.restored},
            {"restored_mb", static_cast<double>(kvs.restored_bytes) / (1024.0 * 1024.0)},
            {"skip_oversize", kvs.skip_oversize},
            {"skip_short", kvs.skip_short},
            {"skip_missing", kvs.skip_missing},
            {"dropped_bad", kvs.dropped_bad},
            {"evicted", kvs.evicted},
            {"resident_mb", static_cast<double>(kv_cache.bytes()) / (1024.0 * 1024.0)},
            {"entries", static_cast<int64_t>(kv_cache.entries())},
        };
    }
    out["gen_ms"]        = std::chrono::duration<double, std::milli>(
        std::chrono::steady_clock::now() - gen_start).count();
    out["first_token_ms"] = bridge.has_first_emit
        ? std::chrono::duration<double, std::milli>(bridge.first_emit - prefill_start).count()
        : 0.0;
    // 正文以解析器结果为准：thought 通道与模板标记必须剥离。
    // 严格解析失败（例如输出被上下文截断）时使用最后一次成功的流式解析结果，
    // 再不行才退回原始文本。
    std::string result_text;
    std::string result_reasoning;
    bool have_parsed = false;
    auto fill_tool_calls = [&](const std::vector<common_chat_tool_call> & calls_in) {
        if (calls_in.empty()) {
            return;
        }
        nlohmann::json calls = nlohmann::json::array();
        for (size_t i = 0; i < calls_in.size(); ++i) {
            const auto & tc = calls_in[i];
            nlohmann::json call;
            call["id"]   = tc.id.empty() ? ("call_" + std::to_string(i)) : tc.id;
            call["type"] = "function";
            call["function"]["name"]      = tc.name;
            call["function"]["arguments"] = tc.arguments;
            calls.push_back(std::move(call));
        }
        out["tool_calls"] = std::move(calls);
    };
    if (session && !bridge.degraded) {
        try {
            common_chat_msg parsed = session->finish();
            result_text      = parsed.content;
            result_reasoning = parsed.reasoning_content;
            have_parsed      = true;
            fill_tool_calls(parsed.tool_calls);
        } catch (const std::exception &) {
            // 交给下面的增量结果兜底。
        }
    }
    if (!have_parsed && session && !bridge.degraded &&
        (!bridge.prev.content.empty() || !bridge.prev.reasoning_content.empty())) {
        result_text      = bridge.prev.content;
        result_reasoning = bridge.prev.reasoning_content;
        have_parsed      = true;
        fill_tool_calls(bridge.prev.tool_calls);
    }
    if (!have_parsed) {
        result_text = text;
    }
    strip_chat_markup(result_text);
    if (has_template_junk(result_text)) {
        set_error("ht_chat: 输出含未解析的模板特殊 token（模板解析失败）");
        return HT_ERR_INTERNAL;
    }
    if (!result_reasoning.empty()) {
        out["reasoning"] = result_reasoning;
    }
    out["text"] = result_text;
    // 混合 / 循环架构没有逐 token 的 KV，调用方需要把历史按纯追加拼装
    // （保留思考段、不回改已生成内容），下一轮才能从快照末尾直接续算。
    out["append_only"] = !h->kv_can_trim_tail;
    if (!ignored.empty()) {
        out["ignored"] = ignored;
    }
    *out_json = ht::dup_cstr(out.dump());
    return HT_OK;
}

int32_t transcribe_impl(Handle * h, const char * req_json, char ** out_json) {
    if (out_json == nullptr) {
        set_error("ht_transcribe: out_json 为空");
        return HT_ERR_ARG;
    }
    *out_json = nullptr;
    if (h == nullptr || !h->loaded.load(std::memory_order_acquire)) {
        set_error("ht_transcribe: 模型未加载");
        return HT_ERR_NOT_LOADED;
    }
    if (req_json == nullptr) {
        set_error("ht_transcribe: req_json 为空");
        return HT_ERR_ARG;
    }

    nlohmann::json req;
    try {
        req = nlohmann::json::parse(req_json);
    } catch (const std::exception & e) {
        set_error("ht_transcribe: 解析请求失败: %s", e.what());
        return HT_ERR_ARG;
    }

    if (h->mctx == nullptr) {
        set_error("ht_transcribe: 模型未加载 mmproj，无法处理音频");
        return HT_ERR_UNSUPPORTED;
    }
    if (!mtmd_support_audio(h->mctx)) {
        set_error("ht_transcribe: 当前 mmproj 不支持音频输入");
        return HT_ERR_UNSUPPORTED;
    }

    std::string b64;
    if (!htjson::get_string(req, "audio", b64) &&
        !htjson::get_string(req, "audio_base64", b64) &&
        !htjson::get_string(req, "data", b64)) {
        set_error("ht_transcribe: 缺少 audio（base64 WAV）");
        return HT_ERR_ARG;
    }

    std::vector<uint8_t> wav;
    if (!b64_decode(b64, wav) || wav.empty()) {
        set_error("ht_transcribe: audio base64 解码失败");
        return HT_ERR_ARG;
    }

    std::unique_lock<std::mutex> lk(h->mu, std::try_to_lock);
    if (!lk.owns_lock()) {
        set_error("ht_transcribe: 句柄正在执行其它请求");
        return HT_ERR_BUSY;
    }
    h->cancel.store(false, std::memory_order_release);

    ht::SamplingParams sp;
    sp.temperature = 0.0f;
    sp.max_tokens  = 512; // 转写正文很短，保留固定上限避免异常续写
    if (!ht::parse_sampling(req, sp)) {
        return HT_ERR_ARG;
    }

    std::string content = mtmd_default_marker();
    htjson::get_string(req, "prompt", content);
    if (content.empty()) {
        content = mtmd_default_marker();
    }

    // 有聊天模板的 ASR 模型需要把媒体标记放进 user 消息再套模板，
    // 直接把裸标记喂给模型通常会立刻输出 EOG。
    std::string prompt;
    if (llama_model_chat_template(h->model, nullptr) != nullptr) {
        std::vector<ChatMsg> msgs;
        msgs.push_back({"user", content});
        if (!build_prompt(h, msgs, true, prompt)) {
            ht::set_error("");
            prompt = content;
        }
    } else {
        prompt = content;
    }

    auto opt = mtmd_helper_init_opt_default();
    auto wrapper = mtmd_helper_bitmap_init_from_buf(
        h->mctx, wav.data(), wav.size(), false, opt);
    if (wrapper.bitmap == nullptr) {
        if (wrapper.video_ctx != nullptr) {
            mtmd_helper_video_free(wrapper.video_ctx);
        }
        set_error("ht_transcribe: WAV 解码失败");
        return HT_ERR_ARG;
    }

    mtmd_input_text input{prompt.c_str(), prompt.size(), true, true};
    const mtmd_bitmap * bitmaps[1] = { wrapper.bitmap };

    mtmd_input_chunks * chunks = mtmd_input_chunks_init();
    const int32_t tk = mtmd_tokenize(h->mctx, chunks, &input, bitmaps, 1);
    if (tk != 0) {
        mtmd_input_chunks_free(chunks);
        mtmd_bitmap_free(wrapper.bitmap);
        set_error("ht_transcribe: mtmd_tokenize 失败（code=%d）", tk);
        return HT_ERR_BACKEND;
    }

    llama_memory_seq_rm(llama_get_memory(h->ctx), 0, -1, -1);

    llama_pos n_past = 0;
    const int32_t ev = mtmd_helper_eval_chunks(
        h->mctx, h->ctx, chunks, 0, 0,
        static_cast<int32_t>(llama_n_batch(h->ctx)), true, &n_past);
    mtmd_input_chunks_free(chunks);
    if (wrapper.video_ctx != nullptr) {
        mtmd_helper_video_free(wrapper.video_ctx);
    }
    mtmd_bitmap_free(wrapper.bitmap);

    if (ev != 0) {
        set_error("ht_transcribe: 多模态提示解码失败（code=%d）", ev);
        return HT_ERR_BACKEND;
    }

    llama_sampler * sampler = ht::build_sampler(h->vocab, sp);
    if (sampler == nullptr) {
        set_error("ht_transcribe: 创建采样器失败");
        return HT_ERR_INTERNAL;
    }

    std::string text;
    std::string stop_reason;
    int32_t n_gen = 0;
    const int32_t rc = ht::generate(h->ctx, h->vocab, sampler, sp, &h->cancel,
                                    n_past, nullptr, 0, nullptr, text, n_gen, stop_reason,
                                    false, false);
    llama_sampler_free(sampler);
    if (rc != HT_OK) {
        return rc;
    }

    nlohmann::json out;
    out["text"]   = text;
    out["tokens"] = n_gen;
    out["stop"]   = stop_reason;
    out["media"]  = "audio";
    *out_json = ht::dup_cstr(out.dump());
    return HT_OK;
}

} // namespace ht

extern "C" {

int32_t ht_chat(ht_handle * h, const char * req_json, ht_stream_cb cb,
                uint32_t ctx_id, void * user, char ** out_json) {
    return ht::chat_impl(h, req_json, cb, ctx_id, user, out_json);
}

int32_t ht_transcribe(ht_handle * h, const char * req_json, char ** out_json) {
    return ht::transcribe_impl(h, req_json, out_json);
}

} // extern "C"
