// Qwen3.5 原生视觉 ABI 问答入口：官方聊天模板 + mmproj + ht_chat。
// 问题从 UTF-8 文件完整读取；图片编码为 data URI，不经过 Harness 或 ASR。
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
using fn_chat = int32_t (*)(void*, const char*,
                            int32_t (*)(uint32_t, int32_t, const void*, int32_t,
                                        int32_t, void*),
                            uint32_t, void*, char**);

struct Api {
    fn_init init{};
    fn_shutdown shutdown{};
    fn_load_model load_model{};
    fn_unload_model unload_model{};
    fn_free_string free_string{};
    fn_last_error last_error{};
    fn_chat chat{};

    std::string error_text() const {
        char buf[8192] = {0};
        if (last_error != nullptr) last_error(buf, sizeof(buf));
        return buf;
    }
};

template <typename T>
bool bind(HMODULE module, const char* name, T* out) {
    *out = reinterpret_cast<T>(GetProcAddress(module, name));
    return *out != nullptr;
}

std::string base64_encode(const std::vector<uint8_t>& data) {
    static constexpr char kAlphabet[] =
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

std::string read_file(const char* path, bool binary) {
    std::ifstream in(path, binary ? std::ios::binary : std::ios::in);
    if (!in) return {};
    return std::string(std::istreambuf_iterator<char>(in), std::istreambuf_iterator<char>());
}

std::vector<uint8_t> read_bytes(const char* path) {
    std::ifstream in(path, std::ios::binary);
    if (!in) return {};
    return std::vector<uint8_t>(std::istreambuf_iterator<char>(in),
                                std::istreambuf_iterator<char>());
}

bool write_file(const char* path, const std::string& data) {
    std::ofstream out(path, std::ios::binary | std::ios::trunc);
    if (!out) return false;
    out.write(data.data(), static_cast<std::streamsize>(data.size()));
    return out.good();
}

std::string mime_for(const std::string& path) {
    auto ends_with = [&](const char* suffix) {
        const std::string value(suffix);
        return path.size() >= value.size() &&
               _stricmp(path.c_str() + path.size() - value.size(), value.c_str()) == 0;
    };
    if (ends_with(".jpg") || ends_with(".jpeg")) return "image/jpeg";
    if (ends_with(".webp")) return "image/webp";
    if (ends_with(".gif")) return "image/gif";
    if (ends_with(".bmp")) return "image/bmp";
    return "image/png";
}

std::string wide_to_utf8(const wchar_t* text) {
    if (text == nullptr || *text == L'\0') return {};
    const int size = WideCharToMultiByte(CP_UTF8, 0, text, -1, nullptr, 0, nullptr, nullptr);
    if (size <= 1) return {};
    std::string out(static_cast<size_t>(size - 1), '\0');
    WideCharToMultiByte(CP_UTF8, 0, text, -1, out.data(), size, nullptr, nullptr);
    return out;
}

}  // namespace

int wmain(int argc, wchar_t** wargv) {
    std::setvbuf(stdout, nullptr, _IONBF, 0);
    std::vector<std::string> utf8_argv;
    std::vector<char*> argv;
    utf8_argv.reserve(argc);
    argv.reserve(argc);
    for (int i = 0; i < argc; ++i) {
        utf8_argv.push_back(wide_to_utf8(wargv[i]));
        argv.push_back(utf8_argv.back().data());
    }
    if (argc < 7) {
        std::printf("usage: qwen35_vision_chat <dll> <model> <mmproj> <image> "
                    "<question_utf8_file> <response_json_out> [max_tokens=512] [threads=8]\n");
        return 2;
    }
    const int max_tokens = argc > 7 ? std::atoi(argv[7]) : 512;
    const int threads = argc > 8 ? std::atoi(argv[8]) : 8;
    if (max_tokens <= 0 || threads <= 0) {
        std::printf("max_tokens and threads must be positive\n");
        return 2;
    }

    std::string question = read_file(argv[5], false);
    while (!question.empty() && (question.back() == '\n' || question.back() == '\r')) {
        question.pop_back();
    }
    if (question.empty()) {
        std::printf("question file is empty or unreadable: %s\n", argv[5]);
        return 2;
    }
    const bool audio_mode = std::getenv("Q35_AUDIO_WAV") != nullptr;
    const std::vector<uint8_t> image = audio_mode ? std::vector<uint8_t>{} : read_bytes(argv[4]);
    if (!audio_mode && image.empty()) {
        std::printf("cannot read image: %s\n", argv[4]);
        return 2;
    }

    HMODULE module = LoadLibraryA(argv[1]);
    if (module == nullptr) {
        std::printf("LoadLibrary failed: %lu\n", GetLastError());
        return 1;
    }
    Api api;
    if (!bind(module, "ht_init", &api.init) ||
        !bind(module, "ht_shutdown", &api.shutdown) ||
        !bind(module, "ht_load_model", &api.load_model) ||
        !bind(module, "ht_unload_model", &api.unload_model) ||
        !bind(module, "ht_free_string", &api.free_string) ||
        !bind(module, "ht_last_error", &api.last_error) ||
        !bind(module, "ht_chat", &api.chat)) {
        std::printf("missing required ht_chat exports\n");
        return 1;
    }
    if (api.init("{}") != 0) {
        std::printf("ht_init: %s\n", api.error_text().c_str());
        return 1;
    }

    json params;
    params["model_path"] = argv[2];
    if (argv[3] != nullptr && *argv[3] != '\0') {
        params["mmproj_path"] = argv[3];
    }
    const char* audio_mmproj = std::getenv("Q35_AUDIO_MMPROJ");
    if (audio_mmproj != nullptr && *audio_mmproj != '\0') {
        params["audio_mmproj_path"] = audio_mmproj;
    }
    params["ctx"] = 8192;
    params["ngl"] = 0;
    params["backend"] = "cpu";
    params["flash_attn"] = true;
    params["kv_k"] = "f16";
    params["kv_v"] = "f16";
    params["n_batch"] = 2048;
    params["n_ubatch"] = 512;
    params["threads"] = threads;
    const char* audio_adapter = std::getenv("Q35_AUDIO_ADAPTER");
    const char* audio_wav = std::getenv("Q35_AUDIO_WAV");
    if (audio_adapter != nullptr && *audio_adapter != '\0') {
        params["audio_adapter_path"] = audio_adapter;
    }

    void* handle = nullptr;
    std::printf("[stage] loading Qwen3.5 model and native vision\n");
    if (api.load_model("qwen35_vision_chat", params.dump().c_str(), &handle) != 0) {
        std::printf("load model: %s\n", api.error_text().c_str());
        api.shutdown();
        return 1;
    }
    std::printf("[stage] model loaded; encoding image and asking question\n");

    json content = json::array();
    if (audio_wav != nullptr && *audio_wav != '\0') {
        const std::vector<uint8_t> wav = read_bytes(audio_wav);
        if (wav.empty()) {
            std::printf("cannot read audio: %s\n", audio_wav);
            return 2;
        }
        content.push_back({{"type", "input_audio"},
                           {"input_audio", {{"data", base64_encode(wav)}, {"format", "wav"}}}});
    } else {
        const std::string data_uri =
            "data:" + mime_for(argv[4]) + ";base64," + base64_encode(image);
        content.push_back({{"type", "image_url"}, {"image_url", {{"url", data_uri}}}});
    }
    content.push_back({{"type", "text"}, {"text", question}});
    json req;
    req["messages"] = json::array({json{{"role", "user"}, {"content", content}}});
    req["max_tokens"] = max_tokens;
    req["temperature"] = 0.0;
    req["top_k"] = 1;
    req["cache_key"] = "qwen35_vision_chat";
    req["cache_priority"] = 0;
    req["thinking"] = false;

    char* raw = nullptr;
    const int rc = api.chat(handle, req.dump().c_str(), nullptr, 1, nullptr, &raw);
    std::string payload;
    if (raw != nullptr) {
        payload = raw;
        api.free_string(raw);
    }
    if (rc != 0) {
        std::printf("vision chat rc=%d error=%s\n", rc, api.error_text().c_str());
        if (!payload.empty()) std::printf("response=%s\n", payload.c_str());
        api.unload_model(handle);
        api.shutdown();
        return 1;
    }
    if (!write_file(argv[6], payload)) {
        std::printf("cannot write response JSON: %s\n", argv[6]);
        api.unload_model(handle);
        api.shutdown();
        return 1;
    }
    const json result = json::parse(payload, nullptr, false);
    if (result.is_discarded()) {
        std::printf("invalid response JSON: %s\n", payload.c_str());
        api.unload_model(handle);
        api.shutdown();
        return 1;
    }
    std::printf("prompt_tokens=%d generated=%d stop=%s\n",
                result.value("prompt_tokens", 0), result.value("tokens", 0),
                result.value("stop", "").c_str());
    std::printf("text_begin\n%s\ntext_end\n", result.value("text", "").c_str());

    api.unload_model(handle);
    api.shutdown();
    return 0;
}
