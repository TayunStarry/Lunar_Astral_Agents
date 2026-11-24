// speech_api.cpp: unified speech ABI for holistic_thinking_3 (Qwen3-TTS).
//
// The library keeps the legacy qwen3_tts_* entry points, but the Go host now
// only talks to the ht_* surface declared in holistic_thinking.h. Keeping one
// ABI for both TTS libraries lets the scheduler own model residency without
// engine-specific loaders.

#include "holistic_thinking.h"
#include "speech_util.h"

#include "qwen3tts_c_api.h"

#include <cstdarg>
#include <cstdio>
#include <cstring>
#include <string>
#include <vector>

struct ht_handle {
    Qwen3Tts *  tts = nullptr;
    bool        voice_design = false;
    std::string engine;
};

namespace {

thread_local std::string g_last_error;

void set_error(const char * fmt, ...) {
    char buf[1024];
    va_list ap;
    va_start(ap, fmt);
    std::vsnprintf(buf, sizeof(buf), fmt, ap);
    va_end(ap);
    g_last_error = buf;
}

int32_t language_from_json(const nlohmann::json & req) {
    if (req.contains("language_id") && req["language_id"].is_number_integer()) {
        return req["language_id"].get<int32_t>();
    }
    std::string lang = req.value("lang", std::string());
    if (lang.empty() || lang == "auto" || lang == "none") {
        return 2055;
    }
    if (lang == "zh" || lang == "chinese") return 2055;
    if (lang == "en" || lang == "english") return 2050;
    if (lang == "ja" || lang == "japanese") return 2058;
    if (lang == "ko" || lang == "korean") return 2059;
    return 2055;
}

void fill_params(const nlohmann::json & req, Qwen3TtsParams & p) {
    qwen3_tts_default_params(&p);
    p.language_id = language_from_json(req);
    if (req.contains("temperature")) p.temperature = req["temperature"].get<float>();
    if (req.contains("top_p")) p.top_p = req["top_p"].get<float>();
    if (req.contains("top_k")) p.top_k = req["top_k"].get<int32_t>();
    if (req.contains("max_tokens")) p.max_audio_tokens = req["max_tokens"].get<int32_t>();
    if (req.contains("repetition_penalty")) p.repetition_penalty = req["repetition_penalty"].get<float>();
    if (req.contains("threads")) p.n_threads = req["threads"].get<int32_t>();
}

int32_t write_audio(Qwen3Tts * tts, const Qwen3TtsAudio * audio, char ** out_json) {
    if (!audio) {
        // 必须传引擎句柄：get_error(nullptr) 恒返回空串，会吞掉真实失败原因。
        set_error("合成失败: %s", qwen3_tts_get_error(tts));
        return HT_ERR_INTERNAL;
    }
    nlohmann::json out;
    out["samples_b64"] = htspeech::pcm_to_base64(audio->samples, size_t(audio->n_samples));
    out["n_samples"]   = audio->n_samples;
    out["sample_rate"] = audio->sample_rate;
    const std::string text = out.dump();
    *out_json = htspeech::dup_string(text);
    qwen3_tts_free_audio(const_cast<Qwen3TtsAudio *>(audio));
    return *out_json ? HT_OK : HT_ERR_INTERNAL;
}

} // namespace

extern "C" {

HT_API int32_t ht_abi_version(void) { return HT_ABI_VERSION; }

HT_API int32_t ht_init(const char * /*cfg_json*/) { return HT_OK; }

HT_API void ht_shutdown(void) {}

HT_API void ht_set_log_callback(ht_stream_cb /*cb*/, void * /*user*/) {}

HT_API int32_t ht_load_model(const char * id, const char * params_json, ht_handle ** out) {
    if (!params_json || !out) {
        set_error("ht_load_model: 参数为空");
        return HT_ERR_ARG;
    }
    try {
        const auto params = nlohmann::json::parse(params_json);
        const std::string model_dir = params.value("model_dir", std::string());
        const std::string model     = params.value("model", std::string());
        const int32_t threads       = params.value("threads", 8);
        const bool voice_design     = params.value("voice_design", false);
        if (model_dir.empty()) {
            set_error("ht_load_model: 缺少 model_dir");
            return HT_ERR_ARG;
        }
        Qwen3Tts * tts = qwen3_tts_create_with_model(model_dir.c_str(), threads, model.c_str());
        if (!tts) {
            set_error("ht_load_model: 引擎初始化失败（id=%s model=%s）",
                      id ? id : "", model.c_str());
            return HT_ERR_INTERNAL;
        }
        auto * h = new ht_handle{};
        h->tts          = tts;
        h->voice_design = voice_design;
        h->engine       = "qwen";
        *out            = h;
        return HT_OK;
    } catch (const std::exception & e) {
        set_error("ht_load_model: %s", e.what());
        return HT_ERR_ARG;
    }
}

HT_API int32_t ht_unload_model(ht_handle * h) {
    if (!h) {
        return HT_OK;
    }
    if (h->tts) {
        qwen3_tts_destroy(h->tts);
    }
    delete h;
    return HT_OK;
}

HT_API int32_t ht_cancel(ht_handle * /*h*/) { return HT_ERR_UNSUPPORTED; }

HT_API int32_t ht_status(const char * /*id*/, char * buf, int32_t len) {
    const std::string text = R"({"ready":true,"engine":"qwen"})";
    if (buf && len > 0) {
        std::snprintf(buf, size_t(len), "%s", text.c_str());
    }
    return HT_OK;
}

HT_API int32_t ht_last_error(char * buf, int32_t len) {
    if (!buf || len <= 0) {
        return HT_ERR_ARG;
    }
    std::snprintf(buf, size_t(len), "%s", g_last_error.c_str());
    return HT_OK;
}

HT_API void ht_free_string(char * s) { std::free(s); }

HT_API int32_t ht_speech_synthesize(ht_handle * h, const char * req_json, char ** out_json) {
    if (!h || !h->tts || !req_json || !out_json) {
        set_error("ht_speech_synthesize: 参数为空或模型未加载");
        return HT_ERR_ARG;
    }
    try {
        const auto req  = nlohmann::json::parse(req_json);
        const std::string text = req.value("text", std::string());
        if (text.empty()) {
            set_error("ht_speech_synthesize: 缺少 text");
            return HT_ERR_ARG;
        }
        const std::string instruct = req.value("instruct", std::string());
        Qwen3TtsParams params{};
        fill_params(req, params);
        const std::string instruct_copy = instruct;

        const std::string ref_wav = req.value("ref_wav_b64", std::string());
        const Qwen3TtsAudio * audio = nullptr;
        if (!ref_wav.empty()) {
            if (h->voice_design) {
                set_error("当前加载的是语音设计引擎，不支持音色克隆");
                return HT_ERR_ARG;
            }
            const std::string wav = htspeech::base64_decode(ref_wav);
            if (wav.empty()) {
                set_error("参考音频 base64 解码失败");
                return HT_ERR_ARG;
            }
            constexpr int32_t kMaxEmbed = 4096;
            std::vector<float> embed(kMaxEmbed);
            const int32_t size = qwen3_tts_extract_embedding_memory(
                h->tts, reinterpret_cast<const uint8_t *>(wav.data()),
                int32_t(wav.size()), embed.data(), kMaxEmbed);
            if (size <= 0) {
                set_error("提取 speaker embedding 失败");
                return HT_ERR_INTERNAL;
            }
            audio = qwen3_tts_synthesize_with_embedding(
                h->tts, text.c_str(), embed.data(), size, &params);
        } else {
            if (!h->voice_design) {
                set_error("音色克隆引擎需要参考音频（ref_wav_b64）");
                return HT_ERR_ARG;
            }
            if (instruct_copy.empty()) {
                set_error("语音设计需要非空 instruct");
                return HT_ERR_ARG;
            }
            params.instruct = instruct_copy.c_str();
            audio = qwen3_tts_synthesize(h->tts, text.c_str(), &params);
        }
        return write_audio(h->tts, audio, out_json);
    } catch (const std::exception & e) {
        set_error("ht_speech_synthesize: %s", e.what());
        return HT_ERR_ARG;
    }
}

HT_API int32_t ht_speech_languages(ht_handle * /*h*/, char ** out_json) {
    if (!out_json) {
        return HT_ERR_ARG;
    }
    nlohmann::json out;
    out["languages"] = nlohmann::json::array();
    *out_json = htspeech::dup_string(out.dump());
    return *out_json ? HT_OK : HT_ERR_INTERNAL;
}

HT_API int32_t ht_speech_version(ht_handle * /*h*/, char ** out_json) {
    if (!out_json) {
        return HT_ERR_ARG;
    }
    nlohmann::json out;
    out["version"] = "qwen3-tts";
    *out_json = htspeech::dup_string(out.dump());
    return *out_json ? HT_OK : HT_ERR_INTERNAL;
}

} // extern "C"
