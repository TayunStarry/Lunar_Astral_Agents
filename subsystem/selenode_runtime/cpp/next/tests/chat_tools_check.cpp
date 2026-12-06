// 工具调用验收：动态加载 selenode_runtime.dll，走 ht_chat 的真实工具回合，
// 校验 tool_calls（名称/参数）、正文不含 <tool_call> 标记，且流式增量不下发标记。
//
// 用法: chat_tools_check <dll> <model.gguf>
#include "nlohmann/json.hpp"

#include <windows.h>

#include <cstdint>
#include <cstdio>
#include <cstdlib>
#include <string>
#include <vector>

namespace {

using nlohmann::json;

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
    fn_init init = nullptr;
    fn_shutdown shutdown = nullptr;
    fn_load_model load_model = nullptr;
    fn_unload_model unload_model = nullptr;
    fn_free_string free_string = nullptr;
    fn_last_error last_error = nullptr;
    fn_chat chat = nullptr;

    std::string error_text() const {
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

struct StreamState {
    std::string text;
    bool marker_seen = false;
};

int32_t on_stream(uint32_t, int32_t kind, const void* data, int32_t len, int32_t, void* user) {
    auto* state = static_cast<StreamState*>(user);
    if (kind == 0 && data != nullptr && len > 0) {  // HT_CB_TOKEN
        state->text.append(static_cast<const char*>(data), static_cast<size_t>(len));
        if (state->text.find("<tool_call>") != std::string::npos) {
            state->marker_seen = true;
        }
    }
    return 0;
}

} // namespace

int main(int argc, char** argv) {
    std::setvbuf(stdout, nullptr, _IONBF, 0);
    if (argc < 3) {
        std::printf("用法: chat_tools_check <dll> <model.gguf>\n");
        return 2;
    }
    HMODULE module = LoadLibraryA(argv[1]);
    if (module == nullptr) {
        std::printf("加载 DLL 失败: %s（错误码 %lu）\n", argv[1], GetLastError());
        return 1;
    }
    Api api;
    if (!bind(module, "ht_init", &api.init) || !bind(module, "ht_shutdown", &api.shutdown) ||
        !bind(module, "ht_load_model", &api.load_model) ||
        !bind(module, "ht_unload_model", &api.unload_model) ||
        !bind(module, "ht_free_string", &api.free_string) ||
        !bind(module, "ht_last_error", &api.last_error) || !bind(module, "ht_chat", &api.chat)) {
        return 1;
    }
    if (api.init("{}") != 0) {
        std::printf("ht_init 失败: %s\n", api.error_text().c_str());
        return 1;
    }

    const char* backend = std::getenv("SELENODE_BACKEND");
    json params;
    params["model_path"] = argv[2];
    params["ctx"] = 4096;
    params["ngl"] = 0;
    params["backend"] = backend != nullptr && backend[0] != '\0' ? backend : "cpu";
    params["flash_attn"] = true;
    params["kv_k"] = "f16";
    params["kv_v"] = "f16";
    params["n_batch"] = 2048;
    params["n_ubatch"] = 512;
    params["threads"] = 8;

    void* handle = nullptr;
    if (api.load_model("chat_tools_check", params.dump().c_str(), &handle) != 0) {
        std::printf("装载模型失败: %s\n", api.error_text().c_str());
        return 1;
    }

    const char* request = R"({
      "messages":[{"role":"user","content":"查一下北京天气"}],
      "tools":[{"type":"function","function":{"name":"get_weather","description":"查询天气",
        "parameters":{"type":"object","properties":{"city":{"type":"string"}},"required":["city"]}}}],
      "tool_choice":"auto","max_tokens":64,"temperature":0.2,"thinking":false
    })";

    StreamState stream;
    char* raw = nullptr;
    const int32_t rc = api.chat(handle, request, on_stream, 1, &stream, &raw);
    int failures = 0;
    if (rc != 0) {
        std::printf("ht_chat 失败: %s\n", api.error_text().c_str());
        ++failures;
    } else {
        std::string payload = raw != nullptr ? std::string(raw) : std::string();
        if (raw != nullptr) {
            api.free_string(raw);
        }
        try {
            const json out = json::parse(payload);
            const std::string text = out.value("text", "");
            const json& calls = out.contains("tool_calls") ? out["tool_calls"] : json::array();
            std::printf("text=%s tool_calls=%zu\n", text.c_str(), calls.size());
            if (text.find("<tool_call>") != std::string::npos ||
                text.find("</tool_call>") != std::string::npos) {
                std::printf("FAIL: 正文残留工具标记\n");
                ++failures;
            }
            if (stream.marker_seen) {
                std::printf("FAIL: 流式增量包含 <tool_call>\n");
                ++failures;
            }
            if (calls.empty() || !calls.is_array()) {
                std::printf("FAIL: 没有解析出 tool_calls\n");
                ++failures;
            } else {
                const json& call = calls[0];
                const std::string name = call["function"].value("name", "");
                const std::string args = call["function"].value("arguments", "");
                std::printf("call[0] name=%s arguments=%s\n", name.c_str(), args.c_str());
                if (name != "get_weather") {
                    std::printf("FAIL: 工具名不是 get_weather\n");
                    ++failures;
                }
                try {
                    const json parsed = json::parse(args);
                    if (!parsed.is_object() || !parsed.contains("city")) {
                        std::printf("FAIL: arguments 不是含 city 的对象\n");
                        ++failures;
                    }
                } catch (const std::exception&) {
                    std::printf("FAIL: arguments 不是合法 JSON\n");
                    ++failures;
                }
            }
        } catch (const std::exception& e) {
            std::printf("解析 ht_chat 输出失败: %s（原始: %s）\n", e.what(), payload.c_str());
            ++failures;
        }
    }

    api.unload_model(handle);
    api.shutdown();
    FreeLibrary(module);
    std::printf(failures == 0 ? "chat_tools: PASS\n" : "chat_tools: FAIL\n");
    return failures == 0 ? 0 : 1;
}
