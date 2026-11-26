// align_api.cpp —— selenode_runtime_6 的 C ABI：歌词强制对齐与人声分离。
//
// 与其它原生库共用 ht_load_model / ht_free_string 等基础导出；
// 本库额外提供：
//   ht_align     输入 16kHz 单声道 float32（或 WAV 路径 + 时间窗）与逐字文本，
//                返回词级起止时间；
//   ht_separate  输入整曲 WAV 路径，返回 16kHz 单声道 float32 人声音轨。
//
// 所有音频都按小端 float32 传输，base64 编码；文本为 UTF-8。
#include "selenode_runtime.h"

#include <cmath>
#include <cstdlib>
#include <cstring>
#include <memory>
#include <string>
#include <vector>

#include <nlohmann/json.hpp>

#include "forced_aligner.h"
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

int32_t fail(int32_t code) {
    return code;
}

// ---------------------------------------------------------------- base64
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

int decode_char(char c) {
    if (c >= 'A' && c <= 'Z') return c - 'A';
    if (c >= 'a' && c <= 'z') return c - 'a' + 26;
    if (c >= '0' && c <= '9') return c - '0' + 52;
    if (c == '+') return 62;
    if (c == '/') return 63;
    return -1;
}

bool base64_decode(const std::string & text, std::vector<uint8_t> * out, std::string * err) {
    out->clear();
    out->reserve(text.size() / 4 * 3);
    uint32_t buffer = 0;
    int bits = 0;
    for (char c : text) {
        if (c == '=' || c == '\n' || c == '\r' || c == ' ') {
            continue;
        }
        const int v = decode_char(c);
        if (v < 0) {
            *err = "base64 含有非法字符";
            return false;
        }
        buffer = (buffer << 6) | static_cast<uint32_t>(v);
        bits += 6;
        if (bits >= 8) {
            bits -= 8;
            out->push_back(static_cast<uint8_t>((buffer >> bits) & 0xFF));
        }
    }
    return true;
}

std::vector<float> decode_float32(const std::string & b64, std::string * err) {
    std::vector<uint8_t> raw;
    if (!base64_decode(b64, &raw, err)) {
        return {};
    }
    if (raw.size() % 4 != 0) {
        *err = "float32 音频字节数不是 4 的倍数";
        return {};
    }
    std::vector<float> out(raw.size() / 4);
    std::memcpy(out.data(), raw.data(), raw.size());
    return out;
}

}  // namespace

// ---------------------------------------------------------------- handle
struct ht_handle {
    std::string id;
    std::string kind;
    std::unique_ptr<qwen3_asr::ForcedAligner> aligner;
    std::unique_ptr<selenode_audio::SpleeterSeparator> separator;
};

namespace {

// 把整曲 WAV 读成 16kHz 单声道 float32，并按时间窗切片。
bool load_window_16k(const std::string & path, double start_sec, double duration_sec,
                     std::vector<float> * out, std::string * err) {
    selenode_audio::StereoAudio audio;
    if (!selenode_audio::load_wav(path, &audio, err)) {
        return false;
    }
    std::vector<float> mono(audio.frames(), 0.0f);
    for (size_t i = 0; i < mono.size(); ++i) {
        mono[i] = 0.5f * (audio.left[i] + audio.right[i]);
    }
    if (audio.sample_rate != 16000) {
        mono = selenode_audio::resample(mono, audio.sample_rate, 16000);
    }
    size_t begin = 0;
    if (start_sec > 0) {
        begin = static_cast<size_t>(start_sec * 16000.0);
        if (begin > mono.size()) {
            begin = mono.size();
        }
    }
    size_t end = mono.size();
    if (duration_sec > 0) {
        const size_t count = static_cast<size_t>(duration_sec * 16000.0);
        if (begin + count < end) {
            end = begin + count;
        }
    }
    if (end <= begin) {
        *err = "音频窗口为空";
        return false;
    }
    out->assign(mono.begin() + begin, mono.begin() + end);
    // 切片边缘做 30ms 淡入淡出：硬切会在窗口起点形成脉冲，
    // 模型会把它当成第一句歌词的起唱点。
    const size_t fade = std::min<size_t>(480, out->size() / 2);
    for (size_t i = 0; i < fade; ++i) {
        const float gain = static_cast<float>(i) / static_cast<float>(fade);
        (*out)[i] *= gain;
        (*out)[out->size() - 1 - i] *= gain;
    }
    return true;
}

}  // namespace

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
    handle->kind = params.value("kind", std::string());

    if (handle->kind == "align") {
        const std::string model_path = params.value("model_path", std::string());
        if (model_path.empty()) {
            set_error("对齐模型缺少 model_path");
            return HT_ERR_ARG;
        }
        handle->aligner = std::make_unique<qwen3_asr::ForcedAligner>();
        if (!handle->aligner->load_model(model_path)) {
            set_error("装载强制对齐模型失败: " + handle->aligner->get_error());
            return HT_ERR_BACKEND;
        }
        log_line("强制对齐模型已装载: " + model_path);
    } else if (handle->kind == "separate") {
        const std::string vocals = params.value("vocals", std::string());
        const std::string accompaniment = params.value("accompaniment", std::string());
        const int threads = params.value("threads", 4);
        handle->separator = std::make_unique<selenode_audio::SpleeterSeparator>();
        std::string err;
        if (!handle->separator->load(vocals, accompaniment, threads, &err)) {
            set_error(err);
            return HT_ERR_BACKEND;
        }
        log_line("人声分离模型已装载: " + vocals);
    } else {
        set_error("未知模型类型: " + handle->kind);
        return HT_ERR_ARG;
    }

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

// 强制对齐：audio_b64（16kHz 单声道 float32）或 audio_path + start_sec/duration_sec。
int32_t ht_align(ht_handle * h, const char * req_json, char ** out_json) {
    if (h == nullptr || h->aligner == nullptr) {
        set_error("对齐模型未装载");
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
        set_error(std::string("解析对齐请求失败: ") + e.what());
        return HT_ERR_ARG;
    }

    const std::string text = req.value("text", std::string());
    if (text.empty()) {
        set_error("对齐文本为空");
        return HT_ERR_ARG;
    }

    std::vector<float> samples;
    std::string err;
    const std::string audio_b64 = req.value("audio_b64", std::string());
    if (!audio_b64.empty()) {
        samples = decode_float32(audio_b64, &err);
        if (!err.empty()) {
            set_error(err);
            return HT_ERR_ARG;
        }
    } else if (req.contains("audio_path")) {
        const std::string path = req.value("audio_path", std::string());
        if (!load_window_16k(path, req.value("start_sec", 0.0),
                             req.value("duration_sec", 0.0), &samples, &err)) {
            set_error(err);
            return HT_ERR_IO;
        }
    } else {
        set_error("缺少 audio_b64 或 audio_path");
        return HT_ERR_ARG;
    }
    if (samples.empty()) {
        set_error("音频为空");
        return HT_ERR_ARG;
    }

    const auto result = h->aligner->align(samples.data(),
                                          static_cast<int>(samples.size()), text, "");
    if (!result.success) {
        set_error(result.error_msg.empty() ? "强制对齐失败" : result.error_msg);
        return HT_ERR_INTERNAL;
    }

    json words = json::array();
    for (const auto & word : result.words) {
        words.push_back(json{{"w", word.word}, {"s", word.start}, {"e", word.end}});
    }
    const json out{{"words", words}, {"total_ms", result.t_total_ms}};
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
