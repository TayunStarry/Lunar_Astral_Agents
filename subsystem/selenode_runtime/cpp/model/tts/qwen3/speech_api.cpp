// speech_api.cpp: unified speech ABI for Qwen3-TTS.
//
// The library keeps the legacy qwen3_tts_* entry points, but the Go host now
// only talks to the ht_* surface declared in selenode_runtime.h. Keeping one
// ABI for both TTS libraries lets the scheduler own model residency without
// engine-specific loaders.

#include "selenode_runtime.h"
#include "speech_util.h"

#include "qwen3tts_c_api.h"
#include "model/qwen35_tts_bridge.h"

#include <chrono>
#include <cstdarg>
#include <cstdint>
#include <cstdio>
#include <cstring>
#include <deque>
#include <list>
#include <mutex>
#include <string>
#include <unordered_map>
#include <vector>

// 参考音频的 codec 编码结果（speaker embedding）按「模型 + 参考音频内容」缓存。
// 音色克隆每次合成都重跑一遍 audio encoder，4.6 s 参考音频约 6 s；同一说话人
// 反复合成时这是纯浪费。缓存放在进程级注册表而不是模型句柄：模型因空闲卸载、
// 或在 TTS 与绘图/主模型之间切换槽位后重新装载，同一说话人都不必再编码一次。
constexpr size_t kSpeakerCacheMaxBytes   = 64u * 1024 * 1024;
constexpr size_t kSpeakerCacheMaxEntries = 256;

struct qwen_handle {
    Qwen3Tts *  tts = nullptr;
    bool        voice_design = false;
    std::string engine;
    // embedding 与模型绑定（维度随模型变化），缓存键必须带上它。
    std::string model_key;
};

namespace {

// 进程级 speaker embedding 注册表：按「模型 + 参考音频」键保存编码结果，
// 模型卸载后仍保留（与 KV 快照注册表同样的生命周期口径），按字节与条数双上限 LRU。
class SpeakerCacheRegistry {
public:
    bool lookup(const std::string & key, std::vector<float> & out) {
        std::lock_guard<std::mutex> lk(mu_);
        auto it = map_.find(key);
        if (it == map_.end()) {
            return false;
        }
        out = it->second.embedding;
        order_.erase(it->second.pos);
        order_.push_back(key);
        it->second.pos = std::prev(order_.end());
        return true;
    }

    void store(const std::string & key, const std::vector<float> & embedding) {
        if (embedding.empty()) {
            return;
        }
        const size_t bytes = embedding.size() * sizeof(float);
        std::lock_guard<std::mutex> lk(mu_);
        auto it = map_.find(key);
        if (it != map_.end()) {
            bytes_ -= it->second.bytes;
            order_.erase(it->second.pos);
            map_.erase(it);
        }
        while (!order_.empty() &&
               (bytes_ + bytes > kSpeakerCacheMaxBytes ||
                map_.size() + 1 > kSpeakerCacheMaxEntries)) {
            evict_front();
        }
        order_.push_back(key);
        Entry e;
        e.embedding = embedding;
        e.bytes     = bytes;
        e.pos       = std::prev(order_.end());
        map_[key]   = std::move(e);
        bytes_ += bytes;
    }

    size_t entries() {
        std::lock_guard<std::mutex> lk(mu_);
        return map_.size();
    }

private:
    struct Entry {
        std::vector<float> embedding;
        size_t             bytes = 0;
        std::list<std::string>::iterator pos;
    };

    void evict_front() {
        auto it = map_.find(order_.front());
        if (it != map_.end()) {
            bytes_ -= it->second.bytes;
            map_.erase(it);
        }
        order_.pop_front();
    }

    std::mutex                               mu_;
    std::unordered_map<std::string, Entry>   map_;
    std::list<std::string>                   order_;
    size_t                                   bytes_ = 0;
};

SpeakerCacheRegistry & speaker_registry() {
    static SpeakerCacheRegistry registry;
    return registry;
}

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

int32_t write_audio(Qwen3Tts * tts, const Qwen3TtsAudio * audio, char ** out_json,
                    bool cache_hit = false, double embedding_ms = 0.0,
                    const std::vector<float> * embedding = nullptr) {
    if (!audio) {
        // 必须传引擎句柄：get_error(nullptr) 恒返回空串，会吞掉真实失败原因。
        set_error("合成失败: %s", qwen3_tts_get_error(tts));
        return HT_ERR_INTERNAL;
    }
    nlohmann::json out;
    out["samples_b64"] = htspeech::pcm_to_base64(audio->samples, size_t(audio->n_samples));
    out["n_samples"]   = audio->n_samples;
    out["sample_rate"] = audio->sample_rate;
    out["tts_codec_frames"] = audio->n_codec_frames;
    out["tts_stop_reason"] = audio->stop_reason != nullptr ? audio->stop_reason : "";
    out["speaker_cache_hit"] = cache_hit;
    out["embedding_ms"]      = embedding_ms;
    // 把本次使用的 speaker embedding 一并回传：Go 侧把它与解码采样写进同一个缓存文件，
    // 重启后直接下发，不必再跑一遍 audio encoder。
    if (embedding && !embedding->empty()) {
        out["speaker_embedding_b64"] =
            htspeech::pcm_to_base64(embedding->data(), embedding->size());
    }
    const std::string text = out.dump();
    *out_json = htspeech::dup_string(text);
    qwen3_tts_free_audio(const_cast<Qwen3TtsAudio *>(audio));
    return *out_json ? HT_OK : HT_ERR_INTERNAL;
}

uint64_t fnv1a64(const void * data, size_t n, uint64_t seed) {
    const uint8_t * p = static_cast<const uint8_t *>(data);
    uint64_t h = seed;
    for (size_t i = 0; i < n; ++i) {
        h ^= uint64_t(p[i]);
        h *= 1099511628211ULL;
    }
    return h;
}

// 缓存键：显式 ref_wav_key 优先；否则用参考音频字节的双 FNV-1a + 长度，
// 碰撞概率可忽略（仅影响性能路径，最坏是错过缓存）。
std::string speaker_cache_key(const std::string & wav, const std::string & explicit_key) {
    if (!explicit_key.empty()) {
        return "key:" + explicit_key;
    }
    const uint64_t a = fnv1a64(wav.data(), wav.size(), 1469598103934665603ULL);
    const uint64_t b = fnv1a64(wav.data(), wav.size(), 1099511628211ULL);
    char buf[64];
    std::snprintf(buf, sizeof(buf), "wav:%016llx:%016llx:%zu",
                  (unsigned long long)a, (unsigned long long)b, wav.size());
    return buf;
}

} // namespace

namespace qwenspeech {

int32_t ht_abi_version(void) { return HT_ABI_VERSION; }

int32_t ht_init(const char * /*cfg_json*/) { return HT_OK; }

void ht_shutdown(void) {}

void ht_set_log_callback(ht_stream_cb /*cb*/, void * /*user*/) {}

int32_t ht_load_model(const char * id, const char * params_json, qwen_handle ** out) {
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
        auto * h = new qwen_handle{};
        h->tts          = tts;
        h->voice_design = voice_design;
        h->engine       = "qwen";
        // 缓存键前缀：embedding 维度随模型变化，不同模型绝不能混用。
        h->model_key = model_dir + "|" + model;
        *out            = h;
        return HT_OK;
    } catch (const std::exception & e) {
        set_error("ht_load_model: %s", e.what());
        return HT_ERR_ARG;
    }
}

int32_t ht_unload_model(qwen_handle * h) {
    if (!h) {
        return HT_OK;
    }
    if (h->tts) {
        qwen3_tts_destroy(h->tts);
    }
    delete h;
    return HT_OK;
}

int32_t ht_cancel(qwen_handle * /*h*/) { return HT_ERR_UNSUPPORTED; }

int32_t ht_status(const char * /*id*/, char * buf, int32_t len) {
    const std::string text = R"({"ready":true,"engine":"qwen"})";
    if (buf && len > 0) {
        std::snprintf(buf, size_t(len), "%s", text.c_str());
    }
    return HT_OK;
}

int32_t ht_last_error(char * buf, int32_t len) {
    if (!buf || len <= 0) {
        return HT_ERR_ARG;
    }
    std::snprintf(buf, size_t(len), "%s", g_last_error.c_str());
    return HT_OK;
}

void ht_free_string(char * s) { std::free(s); }

int32_t ht_speech_synthesize(qwen_handle * h, const char * req_json, char ** out_json) {
    if (!h || !h->tts || !req_json || !out_json) {
        set_error("ht_speech_synthesize: 参数为空或模型未加载");
        return HT_ERR_ARG;
    }
    try {
        const auto req  = nlohmann::json::parse(req_json);
        const std::string text = req.value("text", std::string());
        const std::string hidden_b64 = req.value("token_hidden_b64", std::string());
        const bool external_hidden = !hidden_b64.empty();
        if (text.empty() && !external_hidden) {
            set_error("ht_speech_synthesize: 缺少 text 或 token_hidden_b64");
            return HT_ERR_ARG;
        }
        if (external_hidden && !text.empty()) {
            set_error("外部 hidden 合成不接受同时提供 text，避免双正文条件");
            return HT_ERR_ARG;
        }
        const std::string instruct = req.value("instruct", std::string());
        Qwen3TtsParams params{};
        fill_params(req, params);
        const std::string instruct_copy = instruct;

        const std::string ref_wav = req.value("ref_wav_b64", std::string());
        std::vector<float> external_condition;
        std::vector<float> speaker_embedding;
        const Qwen3TtsAudio * audio = nullptr;
        double embedding_ms = 0.0;
        if (external_hidden) {
            if (!instruct.empty()) {
                set_error("外部 hidden 正文不接受 instruct 文本条件");
                return HT_ERR_ARG;
            }
            const std::string bridge_path = req.value("bridge_path", std::string());
            if (bridge_path.empty()) {
                set_error("外部 hidden 合成需要新训练的 qwen35_tts_bridge GGUF");
                return HT_ERR_ARG;
            }
            const std::string hidden_bytes = htspeech::base64_decode(hidden_b64);
            if (hidden_bytes.empty() || hidden_bytes.size() % sizeof(float) != 0) {
                set_error("token_hidden_b64 不是完整 float32 数组");
                return HT_ERR_ARG;
            }
            const int32_t hidden_width = req.value("token_hidden_width", 0);
            if (hidden_width <= 0) {
                set_error("外部 hidden 合成需要正数 token_hidden_width");
                return HT_ERR_ARG;
            }
            const int32_t condition_dim = qwen3_tts_text_embedding_dim(h->tts);
            selenode::model::Qwen35TtsBridge bridge;
            auto status = bridge.load(bridge_path, hidden_width, condition_dim, params.n_threads);
            if (!status.ok()) {
                set_error("加载 Qwen3.5 TTS bridge 失败: %s", status.message.c_str());
                return HT_ERR_ARG;
            }
            const int n_floats = static_cast<int>(hidden_bytes.size() / sizeof(float));
            if (n_floats % bridge.input_dim() != 0) {
                set_error("token_hidden 行数不完整: floats=%d input=%d", n_floats,
                          bridge.input_dim());
                return HT_ERR_ARG;
            }
            const int n_body = n_floats / bridge.input_dim();
            std::vector<float> hidden(n_floats);
            std::memcpy(hidden.data(), hidden_bytes.data(), hidden_bytes.size());
            status = bridge.forward(hidden.data(), n_body, &external_condition);
            if (!status.ok()) {
                set_error("Qwen3.5 hidden bridge 前向失败: %s", status.message.c_str());
                return HT_ERR_INTERNAL;
            }
            if (!req.value("speaker_embedding_b64", std::string()).empty()) {
                speaker_embedding = htspeech::pcm_from_base64(
                    req.value("speaker_embedding_b64", std::string()));
            }
            if (!ref_wav.empty() && speaker_embedding.empty()) {
                const std::string wav = htspeech::base64_decode(ref_wav);
                constexpr int32_t kMaxEmbed = 4096;
                speaker_embedding.resize(kMaxEmbed);
                const int32_t size = qwen3_tts_extract_embedding_memory(
                    h->tts, reinterpret_cast<const uint8_t*>(wav.data()),
                    int32_t(wav.size()), speaker_embedding.data(), kMaxEmbed);
                if (size <= 0) {
                    set_error("提取 speaker embedding 失败: %s", qwen3_tts_get_error(h->tts));
                    return HT_ERR_INTERNAL;
                }
                speaker_embedding.resize(size_t(size));
            }
            audio = qwen3_tts_synthesize_external_text(
                h->tts, external_condition.data(), n_body,
                speaker_embedding.empty() ? nullptr : speaker_embedding.data(),
                int32_t(speaker_embedding.size()), &params);
            return write_audio(h->tts, audio, out_json, false, embedding_ms,
                               speaker_embedding.empty() ? nullptr : &speaker_embedding);
        }
        bool cache_hit = false;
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

            const std::string key = h->model_key + "|" +
                speaker_cache_key(wav, req.value("ref_wav_key", std::string()));
            std::vector<float> embed;
            // Go 侧带了已缓存的 embedding：直接复用，不再跑 audio encoder。
            const std::string provided = req.value("speaker_embedding_b64", std::string());
            if (!provided.empty()) {
                embed = htspeech::pcm_from_base64(provided);
                if (embed.empty()) {
                    set_error("speaker_embedding_b64 不是合法的 float32 数组");
                    return HT_ERR_ARG;
                }
                cache_hit = true;
                speaker_registry().store(key, embed);
            } else {
                cache_hit = speaker_registry().lookup(key, embed);
                if (!cache_hit) {
                    const auto t_embed_start = std::chrono::steady_clock::now();
                    constexpr int32_t kMaxEmbed = 4096;
                    embed.resize(kMaxEmbed);
                    const int32_t size = qwen3_tts_extract_embedding_memory(
                        h->tts, reinterpret_cast<const uint8_t *>(wav.data()),
                        int32_t(wav.size()), embed.data(), kMaxEmbed);
                    if (size <= 0) {
                        // 必须带上引擎里的具体原因（参考音频过短、采样率无效等），
                        // 否则前端只能看到笼统的“提取失败”。
                        set_error("提取 speaker embedding 失败: %s",
                                  qwen3_tts_get_error(h->tts));
                        return HT_ERR_INTERNAL;
                    }
                    embed.resize(size_t(size));
                    embedding_ms =
                        std::chrono::duration<double, std::milli>(std::chrono::steady_clock::now() - t_embed_start).count();
                    speaker_registry().store(key, embed);
                }
            }
            audio = qwen3_tts_synthesize_with_embedding(
                h->tts, text.c_str(), embed.data(), int32_t(embed.size()), &params);
            return write_audio(h->tts, audio, out_json, cache_hit, embedding_ms, &embed);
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
        return write_audio(h->tts, audio, out_json, cache_hit, embedding_ms);
    } catch (const std::exception & e) {
        set_error("ht_speech_synthesize: %s", e.what());
        return HT_ERR_ARG;
    }
}

int32_t ht_speech_languages(qwen_handle * /*h*/, char ** out_json) {
    if (!out_json) {
        return HT_ERR_ARG;
    }
    nlohmann::json out;
    out["languages"] = nlohmann::json::array();
    *out_json = htspeech::dup_string(out.dump());
    return *out_json ? HT_OK : HT_ERR_INTERNAL;
}

int32_t ht_speech_version(qwen_handle * /*h*/, char ** out_json) {
    if (!out_json) {
        return HT_ERR_ARG;
    }
    nlohmann::json out;
    out["version"] = "qwen3-tts";
    *out_json = htspeech::dup_string(out.dump());
    return *out_json ? HT_OK : HT_ERR_INTERNAL;
}

} // namespace qwenspeech
