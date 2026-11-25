// speech_api.cpp: selenode_runtime_9 的统一 speech ABI 实现。
//
// 上游 GPT-SoVITS-cpp 是 ONNX Runtime 的 C++ SDK（Full 管线支持“参考音频 +
// 参考文本”创建说话人），这里把它包装成与 1/2/3/4 号库一致的 ht_* 接口：
//   - ht_load_model：按 models.yaml 的 model_dir 建立 Full 管线；
//   - ht_speech_synthesize：参考音频按内容哈希缓存说话人，之后直接推理；
//   - 输出仍是 base64 的小端 float32 PCM + 实际采样率。
//
// 上游没有 C API（其 Roadmap 中 “C API” 仍未勾选），本文件就是 Go 侧唯一的
// 桥接层；不要在 Go 里另开一套上游头文件调用。

#include "selenode_runtime.h"
#include "speech_util.h"

#include "GPTSoVITS/AudioTools.h"
#include "GPTSoVITS/GPTSoVITSCpp.h"
#include "GPTSoVITS/InferencePipeline.h"
#include "GPTSoVITS/model/sample_config.h"

#include <algorithm>
#include <chrono>
#include <cstdarg>
#include <cstdint>
#include <cstdio>
#include <cstring>
#include <filesystem>
#include <fstream>
#include <memory>
#include <mutex>
#include <string>
#include <vector>

struct ht_handle {
    std::mutex                              mu;
    std::unique_ptr<GPTSoVITS::InferencePipeline> pipe;
    std::string                             model_dir;
    std::string                             resources;
    std::string                             default_lang = "zh";
    std::string                             speaker_cache_dir;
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

uint64_t fnv1a(const void * data, size_t len, uint64_t seed = 1469598103934665603ull) {
    const uint8_t * p = static_cast<const uint8_t *>(data);
    uint64_t h = seed;
    for (size_t i = 0; i < len; ++i) {
        h ^= p[i];
        h *= 1099511628211ull;
    }
    return h;
}

// speaker_name_for 用参考音频内容 + 参考文本 + 语言生成稳定 id：
// 同一段参考音色在进程内只创建一次，重启后仍能命中同名说话人缓存目录。
std::string speaker_name_for(const std::string & wav, const std::string & ref_text,
                             const std::string & lang) {
    uint64_t h = fnv1a(wav.data(), wav.size());
    h = fnv1a(ref_text.data(), ref_text.size(), h);
    h = fnv1a(lang.data(), lang.size(), h);
    char buf[32];
    std::snprintf(buf, sizeof(buf), "gsv_%016llx", static_cast<unsigned long long>(h));
    return buf;
}

bool write_bytes(const std::filesystem::path & path, const std::string & bytes) {
    std::ofstream out(path, std::ios::binary | std::ios::trunc);
    if (!out) {
        return false;
    }
    out.write(bytes.data(), static_cast<std::streamsize>(bytes.size()));
    return out.good();
}

int32_t write_audio(const std::vector<float> & samples, int sample_rate, char ** out_json) {
    if (samples.empty()) {
        set_error("合成结果为空");
        return HT_ERR_INTERNAL;
    }
    nlohmann::json out;
    out["samples_b64"] = htspeech::pcm_to_base64(samples.data(), samples.size());
    out["n_samples"]   = static_cast<int64_t>(samples.size());
    out["sample_rate"] = sample_rate;
    const std::string text = out.dump();
    *out_json = htspeech::dup_string(text);
    return *out_json ? HT_OK : HT_ERR_INTERNAL;
}

// ensure_speaker 返回可推理的说话人名；没有参考音频时只接受已存在的 speaker。
std::string ensure_speaker(ht_handle * h, const nlohmann::json & req,
                           const std::string & target_lang) {
    const std::string explicit_name = req.value("speaker", std::string());
    if (!explicit_name.empty() && h->pipe->HasSpeaker(explicit_name)) {
        return explicit_name;
    }

    std::string wav;
    if (req.contains("ref_wav_b64") && req["ref_wav_b64"].is_string()) {
        wav = htspeech::base64_decode(req["ref_wav_b64"].get<std::string>());
    }
    if (wav.empty()) {
        set_error("缺少参考音频（ref_wav_b64）且未命中已有 speaker");
        return {};
    }

    const std::string ref_text = req.value("ref_text", std::string());
    if (ref_text.empty()) {
        set_error("GPT-SoVITS 音色克隆需要参考文本（ref_text）");
        return {};
    }
    const std::string ref_lang = req.value("ref_lang", target_lang);

    const std::string name = speaker_name_for(wav, ref_text, ref_lang);
    if (h->pipe->HasSpeaker(name)) {
        return name;
    }

    std::filesystem::path wav_path =
        std::filesystem::path(h->speaker_cache_dir) / (name + ".wav");
    if (!std::filesystem::exists(wav_path)) {
        if (!write_bytes(wav_path, wav)) {
            set_error("写入参考音频失败: %s", wav_path.string().c_str());
            return {};
        }
    }
    if (!h->pipe->CreateSpeaker(name, ref_lang, wav_path, ref_text)) {
        set_error("创建说话人失败（参考音频可能是非 WAV 或采样率不支持）");
        return {};
    }
    return name;
}

GPTSoVITS::Model::SampleConfig sample_config_from(const nlohmann::json & req) {
    GPTSoVITS::Model::SampleConfig cfg;
    if (req.contains("top_k") && req["top_k"].is_number_integer()) {
        cfg.top_k = req["top_k"].get<int32_t>();
    }
    if (req.contains("top_p") && req["top_p"].is_number()) {
        cfg.top_p = req["top_p"].get<float>();
    }
    if (req.contains("temperature") && req["temperature"].is_number()) {
        cfg.temperature = req["temperature"].get<float>();
    }
    return cfg;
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
        if (model_dir.empty()) {
            set_error("ht_load_model: 缺少 model_dir");
            return HT_ERR_ARG;
        }
        const std::string model   = params.value("model", std::string());
        const std::string resources = params.value("resources", std::string());
        const int32_t threads     = params.value("threads", 8);
        const std::string default_lang = params.value("default_lang", std::string());
        const std::string backend = params.value("backend", std::string("auto"));
        const int32_t device_id   = params.value("device_id", 0);
        const std::string speaker_cache = params.value("speaker_cache_dir", std::string());

        const GPTSoVITS::Model::DeviceType device =
            (backend == "cuda" || backend == "gpu")
                ? GPTSoVITS::Model::DeviceType::kCUDA
                : GPTSoVITS::Model::DeviceType::kCPU;

        GPTSoVITS::PipelineConfig cfg =
            GPTSoVITS::PipelineConfig::Full(model_dir, device, device_id);
        if (!model.empty()) {
            cfg.config_path = model_dir + "/" + model;
        }
        if (!resources.empty()) {
            cfg.resources_path = resources;
        } else {
            cfg.resources_path = model_dir + "/res";
        }
        if (!default_lang.empty()) {
            cfg.default_lang = default_lang;
        }
        cfg.thread_num = threads > 0 ? threads : 1;
        cfg.verbose    = false;
        // 上游各模型创建时从全局资源路径找 bert_tokenizer 等，必须在构造管线前设好。
        GPTSoVITS::SetGlobalResourcesPath(cfg.resources_path);
#ifdef WITH_ONNX
        cfg.backend = GPTSoVITS::Model::BackendType::kONNX;
#endif

        auto * h = new ht_handle{};
        h->model_dir = model_dir;
        h->resources = cfg.resources_path;
        h->default_lang = cfg.default_lang;
        h->speaker_cache_dir = speaker_cache.empty()
            ? (std::filesystem::temp_directory_path() / "selenode_runtime_9" / "speakers").string()
            : speaker_cache;
        std::filesystem::create_directories(h->speaker_cache_dir);

        h->pipe = std::make_unique<GPTSoVITS::InferencePipeline>(cfg);
        *out = h;
        return HT_OK;
    } catch (const std::exception & e) {
        set_error("ht_load_model: %s（id=%s）", e.what(), id ? id : "");
        return HT_ERR_ARG;
    }
}

HT_API int32_t ht_unload_model(ht_handle * h) {
    if (!h) {
        return HT_OK;
    }
    {
        std::lock_guard<std::mutex> lock(h->mu);
        h->pipe.reset();
    }
    delete h;
    return HT_OK;
}

HT_API int32_t ht_cancel(ht_handle * /*h*/) { return HT_ERR_UNSUPPORTED; }

HT_API int32_t ht_status(const char * /*id*/, char * buf, int32_t len) {
    if (!buf || len <= 0) {
        return HT_ERR_ARG;
    }
    std::snprintf(buf, size_t(len), R"({"ready":true,"engine":"gpt_sovits"})");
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
    if (!h || !h->pipe || !req_json || !out_json) {
        set_error("ht_speech_synthesize: 参数为空或模型未加载");
        return HT_ERR_ARG;
    }
    try {
        const auto req = nlohmann::json::parse(req_json);
        const std::string text = req.value("text", std::string());
        if (text.empty()) {
            set_error("ht_speech_synthesize: 缺少 text");
            return HT_ERR_ARG;
        }
        const std::string lang = req.value("lang", h->default_lang);

        std::lock_guard<std::mutex> lock(h->mu);
        const std::string speaker = ensure_speaker(h, req, lang);
        if (speaker.empty()) {
            return HT_ERR_ARG;
        }

        GPTSoVITS::Model::SampleConfig sample = sample_config_from(req);
        float noise_scale = req.value("noise_scale", 0.5f);
        float speed       = req.value("speed", 1.0f);
        if (speed <= 0.0f) {
            speed = 1.0f;
        }

        GPTSoVITS::Model::InferStats stats;
        auto audio = h->pipe->Infer(speaker, text, lang, sample, noise_scale, speed, &stats);
        if (!audio) {
            set_error("合成失败（说话人 %s，语言 %s）", speaker.c_str(), lang.c_str());
            return HT_ERR_INTERNAL;
        }
        const auto header = audio->GetHeader();
        const auto & samples = audio->ReadSamples();
        return write_audio(samples, header.SampleRate, out_json);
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
    nlohmann::json langs = nlohmann::json::array();
    langs.push_back({{"id", "zh"}, {"name", "中文"}});
    langs.push_back({{"id", "en"}, {"name", "English"}});
    langs.push_back({{"id", "ja"}, {"name", "日本語"}});
    out["languages"] = std::move(langs);
    *out_json = htspeech::dup_string(out.dump());
    return *out_json ? HT_OK : HT_ERR_INTERNAL;
}

HT_API int32_t ht_speech_version(ht_handle * /*h*/, char ** out_json) {
    if (!out_json) {
        return HT_ERR_ARG;
    }
    nlohmann::json out;
    out["version"] = "gpt-sovits-cpp";
    *out_json = htspeech::dup_string(out.dump());
    return *out_json ? HT_OK : HT_ERR_INTERNAL;
}

} // extern "C"
