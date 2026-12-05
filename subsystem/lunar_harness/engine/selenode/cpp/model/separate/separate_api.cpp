// separate_api.cpp —— selenode_runtime_ort.dll 的 C ABI：Spleeter 人声分离。
//
// ORT 侧车只承载 ONNX Runtime 的模型（当前是 Spleeter 2stems），
// 其余 SN 能力全部在主库 selenode_runtime.dll 内。
#include "selenode_runtime.h"

#include <cstdint>
#include <cstdlib>
#include <cstring>
#include <memory>
#include <string>
#include <vector>

#include <nlohmann/json.hpp>

#include "separate.h"

namespace {

using json = nlohmann::json;

thread_local std::string g_last_error;
ht_stream_cb g_log_cb = nullptr;
void * g_log_user = nullptr;

void set_error(const std::string & message) { g_last_error = message; }

void log_line(const std::string & message) {
    if (g_log_cb == nullptr) {
        return;
    }
    g_log_cb(0, HT_CB_LOG, message.data(), static_cast<int32_t>(message.size()), 0, g_log_user);
}

const char kBase64Chars[] =
    "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/";

std::string base64_encode(const uint8_t * data, size_t size) {
    std::string out;
    out.reserve((size + 2) / 3 * 4);
    size_t i = 0;
    for (; i + 2 < size; i += 3) {
        const uint32_t v = (static_cast<uint32_t>(data[i]) << 16) |
                           (static_cast<uint32_t>(data[i + 1]) << 8) | data[i + 2];
        out.push_back(kBase64Chars[(v >> 18) & 0x3F]);
        out.push_back(kBase64Chars[(v >> 12) & 0x3F]);
        out.push_back(kBase64Chars[(v >> 6) & 0x3F]);
        out.push_back(kBase64Chars[v & 0x3F]);
    }
    if (i < size) {
        const size_t remain = size - i;
        uint32_t v = static_cast<uint32_t>(data[i]) << 16;
        if (remain == 2) {
            v |= static_cast<uint32_t>(data[i + 1]) << 8;
        }
        out.push_back(kBase64Chars[(v >> 18) & 0x3F]);
        out.push_back(kBase64Chars[(v >> 12) & 0x3F]);
        out.push_back(remain == 2 ? kBase64Chars[(v >> 6) & 0x3F] : '=');
        out.push_back('=');
    }
    return out;
}

}  // namespace

// ORT 侧车句柄：只承载分离模型。
struct ht_handle {
    std::string id;
    std::unique_ptr<selenode_audio::SpleeterSeparator> separator;
};

extern "C" {

int32_t ht_abi_version(void) { return HT_ABI_VERSION; }

int32_t ht_init(const char * cfg_json) {
    (void)cfg_json;
    return HT_OK;
}

void ht_shutdown(void) {}

void ht_set_log_callback(ht_stream_cb cb, void * user) {
    g_log_cb = cb;
    g_log_user = user;
}

int32_t ht_load_model(const char * id, const char * params_json, ht_handle ** out) {
    if (out == nullptr) {
        set_error("输出句柄为空");
        return HT_ERR_ARG;
    }
    *out = nullptr;
    if (params_json == nullptr) {
        set_error("装载参数为空");
        return HT_ERR_ARG;
    }
    json params;
    try {
        params = json::parse(params_json);
    } catch (const std::exception & e) {
        set_error(std::string("解析装载参数失败: ") + e.what());
        return HT_ERR_ARG;
    }

    auto handle = std::make_unique<ht_handle>();
    handle->id = id != nullptr ? id : "";
    const std::string kind = params.value("kind", std::string());
    if (kind != "separate") {
        set_error("ORT 侧车只支持 separate，收到: " + kind);
        return HT_ERR_ARG;
    }
    const std::string vocals = params.value("vocals", std::string());
    const std::string accompaniment = params.value("accompaniment", std::string());
    const int threads = params.value("threads", 4);
    if (vocals.empty()) {
        set_error("人声分离缺少 vocals 模型路径");
        return HT_ERR_ARG;
    }
    handle->separator = std::make_unique<selenode_audio::SpleeterSeparator>();
    std::string err;
    if (!handle->separator->load(vocals, accompaniment, threads, &err)) {
        set_error(err);
        return HT_ERR_BACKEND;
    }
    log_line("人声分离模型已装载: " + vocals);
    *out = handle.release();
    return HT_OK;
}

int32_t ht_unload_model(ht_handle * h) {
    delete h;
    return HT_OK;
}

int32_t ht_cancel(ht_handle * h) {
    (void)h;
    return HT_OK;
}

int32_t ht_status(const char * id, char * buf, int32_t len) {
    if (buf == nullptr || len <= 0) {
        return HT_ERR_ARG;
    }
    const std::string text = std::string("{\"id\":\"") + (id != nullptr ? id : "") + "\"}";
    const int32_t n = static_cast<int32_t>(text.size());
    const int32_t copy = n < len - 1 ? n : len - 1;
    std::memcpy(buf, text.data(), static_cast<size_t>(copy));
    buf[copy] = '\0';
    return HT_OK;
}

int32_t ht_last_error(char * buf, int32_t len) {
    if (buf == nullptr || len <= 0) {
        return HT_ERR_ARG;
    }
    const int32_t n = static_cast<int32_t>(g_last_error.size());
    const int32_t copy = n < len - 1 ? n : len - 1;
    std::memcpy(buf, g_last_error.data(), static_cast<size_t>(copy));
    buf[copy] = '\0';
    return HT_OK;
}

void ht_free_string(char * s) { std::free(s); }

// 人声分离：输入整曲 WAV 路径，输出 16kHz 单声道 float32。
int32_t ht_separate(ht_handle * h, const char * req_json, char ** out_json) {
    if (h == nullptr || h->separator == nullptr) {
        set_error("人声分离模型未装载");
        return HT_ERR_NOT_LOADED;
    }
    if (req_json == nullptr || out_json == nullptr) {
        set_error("请求为空");
        return HT_ERR_ARG;
    }
    json req;
    try {
        req = json::parse(req_json);
    } catch (const std::exception & e) {
        set_error(std::string("解析分离请求失败: ") + e.what());
        return HT_ERR_ARG;
    }
    const std::string path = req.value("audio_path", std::string());
    if (path.empty()) {
        set_error("缺少 audio_path");
        return HT_ERR_ARG;
    }

    selenode_audio::StereoAudio audio;
    std::string err;
    if (!selenode_audio::load_wav(path, &audio, &err)) {
        set_error(err);
        return HT_ERR_IO;
    }
    std::vector<float> vocals;
    if (!h->separator->separate_vocals_16k(audio, &vocals, &err)) {
        set_error(err);
        return HT_ERR_INTERNAL;
    }

    const std::string samples_b64 = base64_encode(
        reinterpret_cast<const uint8_t *>(vocals.data()), vocals.size() * sizeof(float));
    const json out{{"sample_rate", 16000},
                   {"n_samples", static_cast<int64_t>(vocals.size())},
                   {"samples_b64", samples_b64}};
    const std::string payload = out.dump();
    char * buffer = static_cast<char *>(std::malloc(payload.size() + 1));
    if (buffer == nullptr) {
        set_error("内存不足");
        return HT_ERR_INTERNAL;
    }
    std::memcpy(buffer, payload.c_str(), payload.size() + 1);
    *out_json = buffer;
    return HT_OK;
}

}  // extern "C"
