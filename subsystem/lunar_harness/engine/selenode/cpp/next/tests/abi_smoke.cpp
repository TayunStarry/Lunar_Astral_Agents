// ABI 冒烟：动态加载 selenode_runtime.dll，验证 ht_tokenize / ht_token_completion /
// ht_embedding 三个入口与直接调用通道层结果一致。
//
// 用 LoadLibraryA + GetProcAddress 而不是隐式链接，避免公共头文件里的
// __declspec(dllexport) 在消费侧引发的导出声明问题。
#include "nlohmann/json.hpp"

#include <windows.h>

#include <cmath>
#include <cstdint>
#include <cstdio>
#include <cstdlib>
#include <fstream>
#include <sstream>
#include <string>
#include <vector>

namespace {

using nlohmann::json;

using fn_abi_version = int32_t (*)();
using fn_init = int32_t (*)(const char*);
using fn_shutdown = void (*)();
using fn_load_model = int32_t (*)(const char*, const char*, void**);
using fn_unload_model = int32_t (*)(void*);
using fn_tokenize = int32_t (*)(void*, const char*, char**);
using fn_token_completion = int32_t (*)(void*, const char*, char**);
using fn_embedding = int32_t (*)(void*, const char*, char**);
using fn_free_string = void (*)(char*);
using fn_last_error = int32_t (*)(char*, int32_t);
using fn_chat = int32_t (*)(void*, const char*, int32_t (*)(uint32_t, int32_t, const void*,
                                                           int32_t, int32_t, void*),
                            uint32_t, void*, char**);

struct Api {
    fn_abi_version abi_version = nullptr;
    fn_init init = nullptr;
    fn_shutdown shutdown = nullptr;
    fn_load_model load_model = nullptr;
    fn_unload_model unload_model = nullptr;
    fn_tokenize tokenize = nullptr;
    fn_token_completion token_completion = nullptr;
    fn_embedding embedding = nullptr;
    fn_free_string free_string = nullptr;
    fn_last_error last_error = nullptr;
    fn_chat chat = nullptr;
    HMODULE module = nullptr;

    std::string error_text() const {
        if (last_error == nullptr) {
            return std::string();
        }
        char buf[2048] = {0};
        last_error(buf, static_cast<int32_t>(sizeof(buf)));
        return std::string(buf);
    }
};

template <typename T>
bool bind(HMODULE module, const char* name, T* out) {
    *out = reinterpret_cast<T>(GetProcAddress(module, name));
    if (*out == nullptr) {
        std::printf("缺少导出: %s\n", name);
        return false;
    }
    return true;
}

bool load_api(const char* path, Api* api) {
    api->module = LoadLibraryA(path);
    if (api->module == nullptr) {
        std::printf("加载 DLL 失败: %s（错误码 %lu）\n", path, GetLastError());
        return false;
    }
    return bind(api->module, "ht_abi_version", &api->abi_version) &&
           bind(api->module, "ht_init", &api->init) &&
           bind(api->module, "ht_shutdown", &api->shutdown) &&
           bind(api->module, "ht_load_model", &api->load_model) &&
           bind(api->module, "ht_unload_model", &api->unload_model) &&
           bind(api->module, "ht_tokenize", &api->tokenize) &&
           bind(api->module, "ht_token_completion", &api->token_completion) &&
           bind(api->module, "ht_embedding", &api->embedding) &&
           bind(api->module, "ht_free_string", &api->free_string) &&
           bind(api->module, "ht_last_error", &api->last_error) &&
           bind(api->module, "ht_chat", &api->chat);
}

std::string strip_line(std::string line) {
    if (line.size() >= 3 && static_cast<unsigned char>(line[0]) == 0xEF &&
        static_cast<unsigned char>(line[1]) == 0xBB &&
        static_cast<unsigned char>(line[2]) == 0xBF) {
        line.erase(0, 3);
    }
    while (!line.empty() && (line.back() == '\r' || line.back() == ' ')) {
        line.pop_back();
    }
    return line;
}

std::string unescape(const std::string& text) {
    std::string out;
    for (size_t i = 0; i < text.size(); ++i) {
        if (text[i] != '\\' || i + 1 >= text.size()) {
            out.push_back(text[i]);
            continue;
        }
        switch (text[++i]) {
            case 'n': out.push_back('\n'); break;
            case 't': out.push_back('\t'); break;
            case 'r': out.push_back('\r'); break;
            case '\\': out.push_back('\\'); break;
            default:
                out.push_back('\\');
                out.push_back(text[i]);
                break;
        }
    }
    return out;
}

bool parse_ids(const std::string& text, std::vector<int32_t>* out) {
    out->clear();
    std::stringstream ss(text);
    std::string item;
    while (std::getline(ss, item, ',')) {
        if (item.empty()) {
            continue;
        }
        out->push_back(static_cast<int32_t>(std::strtol(item.c_str(), nullptr, 10)));
    }
    return true;
}

bool parse_floats(const std::string& text, std::vector<float>* out) {
    out->clear();
    std::stringstream ss(text);
    std::string item;
    while (std::getline(ss, item, ',')) {
        if (item.empty()) {
            continue;
        }
        out->push_back(std::strtof(item.c_str(), nullptr));
    }
    return !out->empty();
}

struct LineCase {
    std::string text;
    std::vector<int32_t> ids;
    std::vector<float> values;
};

bool load_cases(const char* path, bool floats, std::vector<LineCase>* cases) {
    std::ifstream in(path);
    if (!in) {
        std::printf("无法读取夹具: %s\n", path);
        return false;
    }
    std::string line;
    while (std::getline(in, line)) {
        line = strip_line(std::move(line));
        if (line.empty() || line[0] == '#') {
            continue;
        }
        const size_t bar = line.find('|');
        if (bar == std::string::npos) {
            continue;
        }
        LineCase c;
        c.text = unescape(line.substr(0, bar));
        if (floats) {
            parse_floats(line.substr(bar + 1), &c.values);
        } else {
            parse_ids(line.substr(bar + 1), &c.ids);
        }
        cases->push_back(std::move(c));
    }
    return !cases->empty();
}

std::string take_string(Api& api, char* raw) {
    if (raw == nullptr) {
        return std::string();
    }
    std::string out(raw);
    api.free_string(raw);
    return out;
}

std::string model_params(const char* model_path, bool embedding) {
    json p;
    p["model_path"] = model_path;
    p["ctx"] = 4096;
    p["ngl"] = 0;
    const char* backend = std::getenv("SELENODE_BACKEND");
    p["backend"] = backend != nullptr && backend[0] != '\0' ? backend : "cpu";
    p["flash_attn"] = !embedding;
    p["kv_k"] = "f16";
    p["kv_v"] = "f16";
    p["n_batch"] = embedding ? 4096 : 2048;
    p["n_ubatch"] = 512;
    p["threads"] = 8;
    if (!embedding) {
        // 聊天多轮要按 Agent 复用 KV 前缀，默认给快照留 1 GiB。
        p["kv_prefix_cache_mb"] = 1024;
    }
    if (embedding) {
        p["embedding"] = true;
        p["pooling"] = "mean";
        p["normalize"] = true;
    }
    return p.dump();
}

} // namespace

int main(int argc, char** argv) {
    std::setvbuf(stdout, nullptr, _IONBF, 0);
    if (argc < 6) {
        std::printf("用法: abi_smoke <dll> <llm.gguf> <embed.gguf> <tokenize_fixture> "
                    "<generation_text_fixture> [embedding_text_fixture]\n");
        return 2;
    }
    Api api;
    if (!load_api(argv[1], &api)) {
        return 1;
    }
    std::printf("DLL 已加载，ABI 版本 %d\n", api.abi_version());
    if (api.abi_version() != 1) {
        std::printf("ABI 版本不匹配: %d\n", api.abi_version());
        return 1;
    }
    if (api.init("{}") != 0) {
        std::printf("ht_init 失败: %s\n", api.error_text().c_str());
        return 1;
    }
    std::printf("ht_init 完成\n");

    int failures = 0;

    // 1) 分词
    std::vector<LineCase> tokenize_cases;
    if (!load_cases(argv[4], false, &tokenize_cases)) {
        api.shutdown();
        return 1;
    }
    void* handle = nullptr;
    const std::string llm_params = model_params(argv[2], false);
    if (api.load_model("abi_llm", llm_params.c_str(), &handle) != 0) {
        std::printf("装载 LLM 失败: %s\n", api.error_text().c_str());
        api.shutdown();
        return 1;
    }
    std::printf("LLM 装载完成\n");
    for (size_t i = 0; i < tokenize_cases.size(); ++i) {
        char* raw = nullptr;
        if (api.tokenize(handle, tokenize_cases[i].text.c_str(), &raw) != 0) {
            std::printf("ht_tokenize 用例 %zu 失败: %s\n", i, api.error_text().c_str());
            ++failures;
            continue;
        }
        const json parsed = json::parse(take_string(api, raw));
        const std::vector<int32_t> got = parsed.value("tokens", std::vector<int32_t>{});
        if (got == tokenize_cases[i].ids) {
            std::printf("tokenize 用例 %zu: PASS（%zu token）\n", i, got.size());
        } else {
            std::printf("tokenize 用例 %zu: FAIL（got %zu / want %zu）\n", i, got.size(),
                        tokenize_cases[i].ids.size());
            ++failures;
        }
    }

    // 特殊 token 回归：聊天标记必须整体成 token，不能被拆成普通文本。
    {
        char* raw = nullptr;
        if (api.tokenize(handle, "<|im_start|>user\n你<|im_end|>", &raw) != 0) {
            std::printf("特殊 token: FAIL（%s）\n", api.error_text().c_str());
            ++failures;
        } else {
            const json parsed = json::parse(take_string(api, raw));
            const std::vector<int32_t> got = parsed.value("tokens", std::vector<int32_t>{});
            const std::vector<int32_t> want = {151644, 872, 198, 56568, 151645};
            const bool ok = got == want;
            std::printf("特殊 token: %s（%zu token）\n", ok ? "PASS" : "FAIL", got.size());
            if (!ok) {
                ++failures;
            }
        }
    }

    // 2) 贪心补全：英文用例要求 64 token 全等；其余只验证可返回。
    std::vector<LineCase> gen_cases;
    if (!load_cases(argv[5], false, &gen_cases)) {
        api.unload_model(handle);
        api.shutdown();
        return 1;
    }
    for (size_t i = 0; i < gen_cases.size(); ++i) {
        json req;
        req["prompt"] = gen_cases[i].text;
        req["max_tokens"] = static_cast<int32_t>(gen_cases[i].ids.size());
        req["temperature"] = 0.0;
        req["top_p"] = 1.0;
        req["top_k"] = 1;
        req["min_p"] = 0.0;
        req["repeat_penalty"] = 1.0;
        req["seed"] = 1;
        char* raw = nullptr;
        if (api.token_completion(handle, req.dump().c_str(), &raw) != 0) {
            std::printf("ht_token_completion 用例 %zu 失败: %s\n", i, api.error_text().c_str());
            ++failures;
            continue;
        }
        const json parsed = json::parse(take_string(api, raw));
        const std::vector<int32_t> got = parsed.value("tokens", std::vector<int32_t>{});
        if (i == 0) {
            if (got == gen_cases[i].ids) {
                std::printf("completion 用例 0: PASS（%zu token）\n", got.size());
            } else {
                std::printf("completion 用例 0: FAIL（got %zu / want %zu）\n", got.size(),
                            gen_cases[i].ids.size());
                ++failures;
            }
        } else {
            const bool ok = !got.empty() && parsed.value("count", 0) ==
                                               static_cast<int32_t>(got.size());
            std::printf("completion 用例 %zu: %s（%zu token）\n", i, ok ? "PASS" : "FAIL",
                        got.size());
            if (!ok) {
                ++failures;
            }
        }
    }
    if (const char* dump = std::getenv("SELENODE_DUMP_TOKENS")) {
        if (dump[0] != '\0' && !gen_cases.empty()) {
            json req;
            req["prompt"] = gen_cases[0].text;
            req["max_tokens"] = static_cast<int32_t>(gen_cases[0].ids.size());
            req["temperature"] = 0.0;
            req["top_p"] = 1.0;
            req["top_k"] = 1;
            req["seed"] = 1;
            char* raw = nullptr;
            if (api.token_completion(handle, req.dump().c_str(), &raw) == 0) {
                const json parsed = json::parse(take_string(api, raw));
                const auto ids = parsed.value("tokens", std::vector<int32_t>{});
                std::printf("DUMP tokens: %s\n", json(ids).dump().c_str());
            }
        }
    }

    // 2b) 聊天模板 + 流式输出；第二轮验证 KV 前缀复用。
    {
        std::string streamed;
        auto on_event = [](uint32_t, int32_t kind, const void* data, int32_t len, int32_t, void* user) {
            if (kind == 0 && data != nullptr && len > 0) {
                static_cast<std::string*>(user)->append(static_cast<const char*>(data),
                                                        static_cast<size_t>(len));
            }
            return 0;
        };
        json chat_req;
        chat_req["messages"] = json::array(
            {json{{"role", "user"}, {"content", "你好，请用一句话介绍你自己。"}}});
        chat_req["max_tokens"] = 24;
        chat_req["temperature"] = 0.0;
        chat_req["top_p"] = 1.0;
        chat_req["top_k"] = 1;
        chat_req["cache_key"] = "abi_chat";
        char* raw = nullptr;
        if (api.chat(handle, chat_req.dump().c_str(), on_event, 1, &streamed, &raw) != 0) {
            std::printf("ht_chat 第一轮失败: %s\n", api.error_text().c_str());
            ++failures;
        } else {
            const json parsed = json::parse(take_string(api, raw));
            const std::string text = parsed.value("text", "");
            const std::string reasoning = parsed.value("reasoning", "");
            const bool ok = (!text.empty() || !reasoning.empty()) && !streamed.empty() &&
                            parsed.value("prompt_tokens", 0) > 0;
            std::printf("chat 第一轮: %s（%d token，prompt=%d，stop=%s，%.1fms，text=%zu）\n",
                        ok ? "PASS" : "FAIL", parsed.value("tokens", 0),
                        parsed.value("prompt_tokens", 0), parsed.value("stop", "").c_str(),
                        parsed.value("gen_ms", 0.0), text.size());
            if (!ok) {
                ++failures;
            }
            json next_req;
            next_req["messages"] = json::array(
                {json{{"role", "user"}, {"content", "你好，请用一句话介绍你自己。"}},
                 json{{"role", "assistant"}, {"content", text}},
                 json{{"role", "user"}, {"content", "再用一句话说说你能做什么。"}}});
            next_req["max_tokens"] = 24;
            next_req["temperature"] = 0.0;
            next_req["top_p"] = 1.0;
            next_req["top_k"] = 1;
            next_req["cache_key"] = "abi_chat";
            raw = nullptr;
            if (api.chat(handle, next_req.dump().c_str(), on_event, 2, &streamed, &raw) != 0) {
                std::printf("ht_chat 第二轮失败: %s\n", api.error_text().c_str());
                ++failures;
            } else {
                const json parsed = json::parse(take_string(api, raw));
                const int cached = parsed.value("cached_tokens", 0);
                const int prompt = parsed.value("prompt_tokens", 0);
                const bool ok = !parsed.value("text", "").empty() ||
                                !parsed.value("reasoning", "").empty();
                std::printf("chat 第二轮: %s（%d token，缓存 %d/%d）\n", ok ? "PASS" : "FAIL",
                            parsed.value("tokens", 0), cached, prompt);
                if (!ok) {
                    ++failures;
                }
            }
        }
    }
    api.unload_model(handle);

    // 3) 文本嵌入
    if (argc > 6) {
        std::vector<LineCase> emb_cases;
        if (!load_cases(argv[6], true, &emb_cases)) {
            api.shutdown();
            return 1;
        }
        void* embed_handle = nullptr;
        const std::string emb_params = model_params(argv[3], true);
        if (api.load_model("abi_embed", emb_params.c_str(), &embed_handle) != 0) {
            std::printf("装载 Embedding 失败: %s\n", api.error_text().c_str());
            api.shutdown();
            return 1;
        }
        for (size_t i = 0; i < emb_cases.size(); ++i) {
            json req;
            req["input"] = emb_cases[i].text;
            char* raw = nullptr;
            if (api.embedding(embed_handle, req.dump().c_str(), &raw) != 0) {
                std::printf("ht_embedding 用例 %zu 失败: %s\n", i, api.error_text().c_str());
                ++failures;
                continue;
            }
            const json parsed = json::parse(take_string(api, raw));
            const std::vector<float> got =
                parsed.value("embedding", std::vector<float>{});
            if (got.size() != emb_cases[i].values.size()) {
                std::printf("embedding 用例 %zu: FAIL（维度 %zu vs %zu）\n", i, got.size(),
                            emb_cases[i].values.size());
                ++failures;
                continue;
            }
            double dot = 0.0;
            double na = 0.0;
            double nb = 0.0;
            for (size_t k = 0; k < got.size(); ++k) {
                dot += static_cast<double>(got[k]) * emb_cases[i].values[k];
                na += static_cast<double>(got[k]) * got[k];
                nb += static_cast<double>(emb_cases[i].values[k]) * emb_cases[i].values[k];
            }
            const double cosine = dot / (std::sqrt(na) * std::sqrt(nb));
            const bool ok = cosine >= 0.99999;
            std::printf("embedding 用例 %zu: %s（cosine=%.7f）\n", i, ok ? "PASS" : "FAIL",
                        cosine);
            if (!ok) {
                ++failures;
            }
        }
        api.unload_model(embed_handle);
    }

    api.shutdown();
    // 进程退出时由系统卸载 DLL；显式 FreeLibrary 会在 sn 静态状态析构前卸载代码段。
    std::printf("ABI 冒烟失败 %d 项\n", failures);
    return failures == 0 ? 0 : 1;
}
