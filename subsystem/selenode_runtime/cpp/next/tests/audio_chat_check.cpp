// 音频聚合对话 ABI 冒烟：直接把 input_audio 交给 ht_chat。
// 不经过 /agent/audio/transcriptions，也不拼接 ASR 文本。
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
        char buf[4096] = {0};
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

}  // namespace

std::string wide_to_utf8(const wchar_t* text) {
    if (text == nullptr || *text == L'\0') return {};
    const int size = WideCharToMultiByte(CP_UTF8, 0, text, -1, nullptr, 0, nullptr, nullptr);
    if (size <= 1) return {};
    std::string out(static_cast<size_t>(size - 1), '\0');
    WideCharToMultiByte(CP_UTF8, 0, text, -1, out.data(), size, nullptr, nullptr);
    return out;
}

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
    if (argc < 5) {
        std::printf("usage: audio_chat_check <dll> <model> <mmproj> <audio.wav> "
                    "[input_audio|audio_url|file_url] [max_tokens]\n");
        return 2;
    }
    const std::string mode = argc > 5 ? argv[5] : "input_audio";
    const int max_tokens = argc > 6 ? std::atoi(argv[6]) : 8;
    if (mode != "input_audio" && mode != "audio_url" && mode != "file_url" &&
        mode != "bad_base64" && mode != "bad_audio") {
        std::printf("unknown mode: %s\n", mode.c_str());
        return 2;
    }

    std::vector<uint8_t> wav;
    if (mode == "bad_audio") {
        wav.assign({'n', 'o', 't', ' ', 'a', 'n', ' ', 'a', 'u', 'd', 'i', 'o'});
    } else if (mode != "file_url" && mode != "bad_base64") {
        std::ifstream in(argv[4], std::ios::binary);
        wav.assign(std::istreambuf_iterator<char>(in), std::istreambuf_iterator<char>());
        if (wav.empty()) {
            std::printf("cannot read audio: %s\n", argv[4]);
            return 1;
        }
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
    std::printf("[stage] loaded\n");
    if (api.init("{}") != 0) {
        std::printf("ht_init: %s\n", api.error_text().c_str());
        return 1;
    }
    std::printf("[stage] initialized\n");

    json params;
    params["model_path"] = argv[2];
    params["audio_mmproj_path"] = argv[3];
    const char* vision_mmproj = std::getenv("Q35_VISION_MMPROJ");
    if (vision_mmproj != nullptr && *vision_mmproj != '\0') {
        params["mmproj_path"] = vision_mmproj;
    }
    const char* audio_adapter = std::getenv("Q35_AUDIO_ADAPTER");
    if (audio_adapter != nullptr && *audio_adapter != '\0') {
        params["audio_adapter_path"] = audio_adapter;
    }
    params["ctx"] = 4096;
    params["ngl"] = 0;
    params["backend"] = "cpu";
    params["flash_attn"] = true;
    params["kv_k"] = "f16";
    params["kv_v"] = "f16";
    params["n_batch"] = 2048;
    params["n_ubatch"] = 512;
    params["threads"] = 8;

    void* handle = nullptr;
    std::printf("[stage] loading model\n");
    if (api.load_model("audio_chat_check", params.dump().c_str(), &handle) != 0) {
        std::printf("load model: %s\n", api.error_text().c_str());
        api.shutdown();
        return 1;
    }
    std::printf("[stage] model loaded\n");

    json audio;
    if (mode == "input_audio" || mode == "bad_audio") {
        audio = json{{"type", "input_audio"},
                     {"input_audio",
                      {{"data", base64_encode(wav)}, {"format", "wav"}}}};
    } else if (mode == "bad_base64") {
        audio = json{{"type", "input_audio"},
                     {"input_audio", {{"data", "!!!not-base64!!!"}, {"format", "wav"}}}};
    } else if (mode == "audio_url") {
        audio = json{{"type", "audio_url"},
                     {"audio_url",
                      {{"url", "data:audio/wav;base64," + base64_encode(wav)}}}};
    } else {
        audio = json{{"type", "audio_url"}, {"audio_url", {{"url", argv[4]}}}};
    }
    json req;
    req["messages"] = json::array({json{
        {"role", "user"},
        {"content", json::array({json{{"type", "text"}, {"text", "请回应这段声音。"}},
                                 audio})}}});
    req["max_tokens"] = max_tokens;
    req["temperature"] = 0.0;
    req["top_k"] = 1;
    req["cache_key"] = "audio_chat_check";
    req["thinking"] = false;

    char* raw = nullptr;
    std::printf("[stage] chatting request_bytes=%zu\n", req.dump().size());
    const int rc = api.chat(handle, req.dump().c_str(), nullptr, 0, nullptr, &raw);
    std::printf("[stage] chat returned rc=%d\n", rc);
    std::string payload;
    if (raw != nullptr) {
        payload = raw;
        api.free_string(raw);
    }
    int failures = 0;
    const bool expect_error = std::getenv("AUDIO_CHAT_EXPECT_ERROR") != nullptr ||
                              mode == "bad_base64" || mode == "bad_audio";
    if (rc != 0) {
        std::printf("audio_chat %s rc=%d error=%s\n", expect_error ? "EXPECTED_ERROR" : "FAIL",
                    rc, api.error_text().c_str());
        if (!expect_error) ++failures;
    } else if (expect_error) {
        std::printf("audio_chat FAIL expected error but request succeeded\n");
        ++failures;
    } else {
        const json result = json::parse(payload, nullptr, false);
        if (result.is_discarded()) {
            std::printf("audio_chat FAIL invalid result: %s\n", payload.c_str());
            ++failures;
        } else {
            const int prompt_tokens = result.value("prompt_tokens", 0);
            const int generated = result.value("tokens", 0);
            std::printf("audio_chat mode=%s prompt_tokens=%d generated=%d text=%s\n",
                        mode.c_str(), prompt_tokens, generated,
                        result.value("text", "").c_str());
            if (prompt_tokens <= 1 || generated <= 0) ++failures;
        }
    }
    api.unload_model(handle);
    api.shutdown();
    return failures == 0 ? 0 : 1;
}
