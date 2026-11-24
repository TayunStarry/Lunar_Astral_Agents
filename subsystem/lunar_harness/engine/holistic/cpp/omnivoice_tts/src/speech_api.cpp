// speech_api.cpp: unified speech ABI for holistic_thinking_4 (OmniVoice).
//
// Wraps the existing ov_* C API so the Go host can load, synthesize and
// unload through the same ht_* surface used by Qwen3-TTS (DLL3).

#include "holistic_thinking.h"
#include "speech_util.h"

#include "omnivoice.h"

#include <cstdarg>
#include <cstdio>
#include <cstring>
#include <string>
#include <vector>

struct ht_handle {
    ov_context * ov = nullptr;
    std::string  engine;
};

namespace {

thread_local std::string g_last_error;

ht_stream_cb g_log_cb   = nullptr;
void *       g_log_user = nullptr;

void set_error(const char * fmt, ...) {
    char buf[1024];
    va_list ap;
    va_start(ap, fmt);
    std::vsnprintf(buf, sizeof(buf), fmt, ap);
    va_end(ap);
    g_last_error = buf;
}

void log_bridge(enum ov_log_level level, const char * msg, void * /*user*/) {
    if (!g_log_cb || !msg) {
        return;
    }
    // Map ov levels onto the ht log callback; all log events use HT_CB_LOG
    // with the native severity packed into flags.
    g_log_cb(0, HT_CB_LOG, msg, int32_t(std::strlen(msg)), int32_t(level), g_log_user);
}

void fill_params(const nlohmann::json & req, ov_tts_params & p,
                 const std::string & text, const std::string & lang,
                 const std::string & instruct) {
    ov_tts_default_params(&p);
    p.text     = text.c_str();
    p.lang     = lang.c_str();
    p.instruct = instruct.c_str();

    if (req.contains("t_override")) p.T_override = req["t_override"].get<int>();
    if (req.contains("chunk_duration_sec")) p.chunk_duration_sec = req["chunk_duration_sec"].get<float>();
    if (req.contains("chunk_threshold_sec")) p.chunk_threshold_sec = req["chunk_threshold_sec"].get<float>();
    if (req.contains("denoise")) p.denoise = req["denoise"].get<bool>();
    if (req.contains("preprocess_prompt")) p.preprocess_prompt = req["preprocess_prompt"].get<bool>();
    if (req.contains("num_step")) p.mg_num_step = req["num_step"].get<int>();
    if (req.contains("guidance_scale")) p.mg_guidance_scale = req["guidance_scale"].get<float>();
    if (req.contains("t_shift")) p.mg_t_shift = req["t_shift"].get<float>();
    if (req.contains("layer_penalty_factor")) p.mg_layer_penalty_factor = req["layer_penalty_factor"].get<float>();
    if (req.contains("position_temperature")) p.mg_position_temperature = req["position_temperature"].get<float>();
    if (req.contains("class_temperature")) p.mg_class_temperature = req["class_temperature"].get<float>();
    if (req.contains("seed")) p.mg_seed = req["seed"].get<uint64_t>();
    if (req.contains("postproc")) p.postproc = req["postproc"].get<bool>();
}

} // namespace

extern "C" {

HT_API int32_t ht_abi_version(void) { return HT_ABI_VERSION; }

HT_API int32_t ht_init(const char * /*cfg_json*/) { return HT_OK; }

HT_API void ht_shutdown(void) {}

HT_API void ht_set_log_callback(ht_stream_cb cb, void * user) {
    g_log_cb   = cb;
    g_log_user = user;
    ov_log_set(cb ? log_bridge : nullptr, nullptr);
}

HT_API int32_t ht_load_model(const char * id, const char * params_json, ht_handle ** out) {
    if (!params_json || !out) {
        set_error("ht_load_model: 参数为空");
        return HT_ERR_ARG;
    }
    try {
        const auto params = nlohmann::json::parse(params_json);
        const std::string model_dir = params.value("model_dir", std::string());
        const std::string model     = params.value("model", std::string());
        const std::string codec     = params.value("codec", std::string());
        if (model_dir.empty() || model.empty() || codec.empty()) {
            set_error("ht_load_model: 缺少 model_dir/model/codec");
            return HT_ERR_ARG;
        }
        ov_init_params ip{};
        ov_init_default_params(&ip);
        ip.abi_version = OV_ABI_VERSION;
        ip.use_fa      = params.value("use_fa", true);
        ip.clamp_fp16  = params.value("clamp_fp16", false);

        const std::string model_path = model_dir + "/" + model;
        const std::string codec_path = model_dir + "/" + codec;
        ip.model_path = model_path.c_str();
        ip.codec_path = codec_path.c_str();
        ov_context * ctx = ov_init(&ip);
        if (!ctx) {
            set_error("ht_load_model: 引擎初始化失败（id=%s）: %s",
                      id ? id : "", ov_last_error());
            return HT_ERR_INTERNAL;
        }
        auto * h = new ht_handle{};
        h->ov     = ctx;
        h->engine = "omnivoice";
        *out      = h;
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
    if (h->ov) {
        ov_free(h->ov);
    }
    delete h;
    return HT_OK;
}

HT_API int32_t ht_cancel(ht_handle * /*h*/) { return HT_ERR_UNSUPPORTED; }

HT_API int32_t ht_status(const char * /*id*/, char * buf, int32_t len) {
    const std::string text = R"({"ready":true,"engine":"omnivoice"})";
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
    if (!h || !h->ov || !req_json || !out_json) {
        set_error("ht_speech_synthesize: 参数为空或模型未加载");
        return HT_ERR_ARG;
    }
    try {
        const auto req = nlohmann::json::parse(req_json);
        const std::string text     = req.value("text", std::string());
        const std::string lang     = req.value("lang", std::string());
        const std::string instruct = req.value("instruct", std::string());
        if (text.empty()) {
            set_error("ht_speech_synthesize: 缺少 text");
            return HT_ERR_ARG;
        }

        const std::string ref_pcm_b64 = req.value("ref_pcm_b64", std::string());
        const std::string ref_text    = req.value("ref_text", std::string());
        std::vector<float> ref_pcm;
        if (!ref_pcm_b64.empty()) {
            ref_pcm = htspeech::pcm_from_base64(ref_pcm_b64);
            if (ref_pcm.empty()) {
                set_error("参考音频 PCM 解码失败");
                return HT_ERR_ARG;
            }
        }

        ov_tts_params params{};
        fill_params(req, params, text, lang, instruct);
        if (!ref_pcm.empty()) {
            params.ref_audio_24k = ref_pcm.data();
            params.ref_n_samples = int32_t(ref_pcm.size());
            params.ref_text      = ref_text.c_str();
        }

        ov_audio audio{};
        const ov_status rc = ov_synthesize(h->ov, &params, &audio);
        if (rc != OV_STATUS_OK) {
            set_error("合成失败 (status=%d): %s", int(rc), ov_last_error());
            ov_audio_free(&audio);
            return HT_ERR_INTERNAL;
        }
        if (!audio.samples || audio.n_samples <= 0) {
            ov_audio_free(&audio);
            set_error("合成结果为空");
            return HT_ERR_INTERNAL;
        }

        nlohmann::json out;
        out["samples_b64"] = htspeech::pcm_to_base64(audio.samples, size_t(audio.n_samples));
        out["n_samples"]   = audio.n_samples;
        out["sample_rate"] = audio.sample_rate;
        const std::string payload = out.dump();
        ov_audio_free(&audio);
        *out_json = htspeech::dup_string(payload);
        return *out_json ? HT_OK : HT_ERR_INTERNAL;
    } catch (const std::exception & e) {
        set_error("ht_speech_synthesize: %s", e.what());
        return HT_ERR_ARG;
    }
}

HT_API int32_t ht_speech_languages(ht_handle * /*h*/, char ** out_json) {
    if (!out_json) {
        return HT_ERR_ARG;
    }
    nlohmann::json list = nlohmann::json::array();
    const int n = ov_n_languages();
    for (int i = 0; i < n; i++) {
        nlohmann::json item;
        item["id"]   = ov_language_id(i);
        item["name"] = ov_language_name(i);
        list.push_back(item);
    }
    nlohmann::json out;
    out["languages"] = list;
    *out_json = htspeech::dup_string(out.dump());
    return *out_json ? HT_OK : HT_ERR_INTERNAL;
}

HT_API int32_t ht_speech_version(ht_handle * /*h*/, char ** out_json) {
    if (!out_json) {
        return HT_ERR_ARG;
    }
    nlohmann::json out;
    out["version"] = ov_version();
    *out_json = htspeech::dup_string(out.dump());
    return *out_json ? HT_OK : HT_ERR_INTERNAL;
}

} // extern "C"
