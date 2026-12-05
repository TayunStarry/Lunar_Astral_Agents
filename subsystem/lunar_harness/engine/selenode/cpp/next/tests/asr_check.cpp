// 语音转写验收：动态加载 selenode_runtime DLL，调用 ht_transcribe。
//
// 同一个可执行文件既能加载新运行时 DLL，也能加载旧引擎 DLL（ABI 一致），
// 两次运行的转写文本即可作为端到端 oracle 对比。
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

using fn_init = int32_t (*)(const char*);
using fn_shutdown = void (*)();
using fn_load_model = int32_t (*)(const char*, const char*, void**);
using fn_unload_model = int32_t (*)(void*);
using fn_free_string = void (*)(char*);
using fn_last_error = int32_t (*)(char*, int32_t);
using fn_transcribe = int32_t (*)(void*, const char*, char**);

struct Api {
    fn_init init = nullptr;
    fn_shutdown shutdown = nullptr;
    fn_load_model load_model = nullptr;
    fn_unload_model unload_model = nullptr;
    fn_free_string free_string = nullptr;
    fn_last_error last_error = nullptr;
    fn_transcribe transcribe = nullptr;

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
    return bind(module, "ht_init", &api->init) &&
           bind(module, "ht_shutdown", &api->shutdown) &&
           bind(module, "ht_load_model", &api->load_model) &&
           bind(module, "ht_unload_model", &api->unload_model) &&
           bind(module, "ht_free_string", &api->free_string) &&
           bind(module, "ht_last_error", &api->last_error) &&
           bind(module, "ht_transcribe", &api->transcribe);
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
        std::printf("用法: asr_check <dll> <model.gguf> <mmproj.gguf> <audio.wav>\n");
        return 2;
    }

    std::vector<uint8_t> wav;
    if (!read_file(argv[4], &wav)) {
        std::printf("无法读取音频: %s\n", argv[4]);
        return 1;
    }

    Api api;
    if (!load_api(argv[1], &api)) {
        return 1;
    }
    if (api.init("{}") != 0) {
        std::printf("ht_init 失败: %s\n", api.error_text().c_str());
        return 1;
    }

    const char* backend = std::getenv("SELENODE_BACKEND");
    json params;
    params["model_path"] = argv[2];
    params["mmproj_path"] = argv[3];
    params["ctx"] = 4096;
    params["ngl"] = 0;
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
    if (api.load_model("asr_check", params.dump().c_str(), &handle) != 0) {
        std::printf("装载模型失败: %s\n", api.error_text().c_str());
        api.shutdown();
        return 1;
    }
    std::printf("模型装载完成\n");

    json req;
    req["audio"] = base64_encode(wav);
    req["format"] = "wav";

    char* raw = nullptr;
    const int rc = api.transcribe(handle, req.dump().c_str(), &raw);
    int failures = 0;
    if (rc != 0) {
        std::printf("转写失败: %s\n", api.error_text().c_str());
        ++failures;
    } else {
        std::string payload;
        if (raw != nullptr) {
            payload.assign(raw);
            api.free_string(raw);
        }
        try {
            const json parsed = json::parse(payload);
            const std::string text = parsed.value("text", "");
            std::printf("asr: %s\n", text.empty() ? "FAIL（空文本）" : "PASS");
            std::printf("text: %s\n", text.c_str());
            if (text.empty()) {
                ++failures;
            }
        } catch (const std::exception& e) {
            std::printf("解析转写输出失败: %s（原始: %s）\n", e.what(), payload.c_str());
            ++failures;
        }
    }

    api.unload_model(handle);
    api.shutdown();
    return failures == 0 ? 0 : 1;
}
