// 图文输入验收：动态加载 selenode_runtime DLL，发一张图 + 一句问题，打印贪心输出。
//
// 同一个可执行文件既能加载新运行时 DLL，也能加载旧引擎 DLL（ABI 一致），
// 两次运行的输出即可作为端到端 oracle 对比。
#include "nlohmann/json.hpp"

#include <windows.h>

#include <cstdint>
#include <cstdio>
#include <cstdlib>
#include <fstream>
#include <iterator>
#include <string>
#include <vector>

namespace {

using nlohmann::json;

using fn_abi_version = int32_t (*)();
using fn_init = int32_t (*)(const char*);
using fn_shutdown = void (*)();
using fn_load_model = int32_t (*)(const char*, const char*, void**);
using fn_unload_model = int32_t (*)(void*);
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
    fn_free_string free_string = nullptr;
    fn_last_error last_error = nullptr;
    fn_chat chat = nullptr;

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
    HMODULE module = LoadLibraryA(path);
    if (module == nullptr) {
        std::printf("加载 DLL 失败: %s（错误码 %lu）\n", path, GetLastError());
        return false;
    }
    return bind(module, "ht_abi_version", &api->abi_version) &&
           bind(module, "ht_init", &api->init) &&
           bind(module, "ht_shutdown", &api->shutdown) &&
           bind(module, "ht_load_model", &api->load_model) &&
           bind(module, "ht_unload_model", &api->unload_model) &&
           bind(module, "ht_free_string", &api->free_string) &&
           bind(module, "ht_last_error", &api->last_error) &&
           bind(module, "ht_chat", &api->chat);
}

std::string take_string(Api& api, char* raw) {
    if (raw == nullptr) {
        return std::string();
    }
    std::string out(raw);
    api.free_string(raw);
    return out;
}

std::string base64_encode(const std::vector<uint8_t>& data) {
    static const char* kAlphabet =
        "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/";
    std::string out;
    out.reserve((data.size() + 2) / 3 * 4);
    for (size_t i = 0; i < data.size(); i += 3) {
        const uint32_t b0 = data[i];
        const uint32_t b1 = i + 1 < data.size() ? data[i + 1] : 0;
        const uint32_t b2 = i + 2 < data.size() ? data[i + 2] : 0;
        const uint32_t triple = (b0 << 16) | (b1 << 8) | b2;
        out.push_back(kAlphabet[(triple >> 18) & 0x3F]);
        out.push_back(kAlphabet[(triple >> 12) & 0x3F]);
        out.push_back(i + 1 < data.size() ? kAlphabet[(triple >> 6) & 0x3F] : '=');
        out.push_back(i + 2 < data.size() ? kAlphabet[triple & 0x3F] : '=');
    }
    return out;
}

bool read_file(const char* path, std::vector<uint8_t>* out) {
    std::ifstream in(path, std::ios::binary);
    if (!in) {
        return false;
    }
    out->assign(std::istreambuf_iterator<char>(in), std::istreambuf_iterator<char>());
    return !out->empty();
}

} // namespace

int main(int argc, char** argv) {
    std::setvbuf(stdout, nullptr, _IONBF, 0);
    if (argc < 5) {
        std::printf("用法: vision_check <dll> <model.gguf> <mmproj.gguf> <image> [max_tokens] "
                    "[prompt]\n");
        return 2;
    }
    const int max_tokens = argc > 5 ? std::atoi(argv[5]) : 32;
    const std::string prompt = argc > 6 ? argv[6] : "用一句话描述这张图";

    std::vector<uint8_t> image;
    if (!read_file(argv[4], &image)) {
        std::printf("无法读取图片: %s\n", argv[4]);
        return 1;
    }

    Api api;
    if (!load_api(argv[1], &api)) {
        return 1;
    }
    std::printf("DLL: %s（ABI %d）\n", argv[1], api.abi_version());
    if (api.init("{}") != 0) {
        std::printf("ht_init 失败: %s\n", api.error_text().c_str());
        return 1;
    }

    const char* backend = std::getenv("SELENODE_BACKEND");
    const char* ngl_env = std::getenv("SELENODE_NGL");
    const char* ctx_env = std::getenv("SELENODE_CTX");
    json params;
    params["model_path"] = argv[2];
    params["mmproj_path"] = argv[3];
    params["ctx"] = ctx_env != nullptr ? std::atoi(ctx_env) : 4096;
    params["ngl"] = ngl_env != nullptr ? std::atoi(ngl_env) : 0;
    params["backend"] = backend != nullptr && backend[0] != '\0' ? backend : "cpu";
    params["flash_attn"] = true;
    params["kv_k"] = "f16";
    params["kv_v"] = "f16";
    params["n_batch"] = 2048;
    params["n_ubatch"] = 512;
    params["threads"] = 8;
    params["kv_prefix_cache_mb"] = 1024;

    void* handle = nullptr;
    std::printf("装载模型...\n");
    if (api.load_model("vision_check", params.dump().c_str(), &handle) != 0) {
        std::printf("装载模型失败: %s\n", api.error_text().c_str());
        api.shutdown();
        return 1;
    }
    std::printf("模型装载完成\n");

    json req;
    const bool text_only = std::getenv("VISION_CHECK_TEXT_ONLY") != nullptr;
    if (text_only) {
        req["messages"] =
            json::array({json{{"role", "user"}, {"content", prompt}}});
    } else {
        req["messages"] = json::array({json{
            {"role", "user"},
            {"content",
             json::array(
                 {json{{"type", "text"}, {"text", prompt}},
                  json{{"type", "image_url"},
                       {"image_url",
                        json{{"url",
                              "data:image/jpeg;base64," + base64_encode(image)}}}}})}}});
    }
    req["max_tokens"] = max_tokens;
    req["temperature"] = 0.0;
    req["top_p"] = 1.0;
    req["top_k"] = 1;
    req["min_p"] = 0.0;
    req["repeat_penalty"] = 1.0;
    req["seed"] = 1;
    req["cache_key"] = "vision_check";
    if (std::getenv("VISION_CHECK_THINKING") == nullptr) {
        req["thinking"] = false;
    }

    std::string streamed;
    auto on_event = [](uint32_t, int32_t kind, const void* data, int32_t len, int32_t, void* user) {
        if (kind == 0 && data != nullptr && len > 0) {
            static_cast<std::string*>(user)->append(static_cast<const char*>(data),
                                                    static_cast<size_t>(len));
        }
        return 0;
    };

    char* raw = nullptr;
    std::printf("发送图文请求...\n");
    int rc = 0;
    try {
        rc = api.chat(handle, req.dump().c_str(), on_event, 1, &streamed, &raw);
    } catch (const std::exception& e) {
        std::printf("ht_chat 抛出异常: %s\n", e.what());
        rc = -1;
    }
    int failures = 0;
    if (rc != 0) {
        std::printf("ht_chat 失败: %s\n", api.error_text().c_str());
        ++failures;
    } else {
        try {
            const json parsed = json::parse(take_string(api, raw));
            const std::string text = parsed.value("text", "");
            const int prompt_tokens = parsed.value("prompt_tokens", 0);
            const bool ok = !text.empty() && prompt_tokens > 0 &&
                            static_cast<int>(parsed.value("tokens", 0)) > 0;
            std::printf("vision: %s（prompt=%d，gen=%d，stop=%s，%.1fms）\n",
                        ok ? "PASS" : "FAIL", prompt_tokens, parsed.value("tokens", 0),
                        parsed.value("stop", "").c_str(), parsed.value("gen_ms", 0.0));
            std::printf("text: %s\n", text.c_str());
            std::printf("streamed: %s\n", streamed.c_str());
            if (!ok) {
                ++failures;
            }
        } catch (const std::exception& e) {
            std::printf("解析 ht_chat 输出失败: %s\n", e.what());
            ++failures;
        }
    }

    api.unload_model(handle);
    api.shutdown();
    return failures == 0 ? 0 : 1;
}
