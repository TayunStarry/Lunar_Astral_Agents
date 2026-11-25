// music_api.cpp: selenode_runtime_5 的音乐生成 ABI 实现。
//
// 上游 minimaxmusic.cpp（MiniMax Music 3 / GGML）本身只有可执行文件入口
// （mm-synth / mm-server），本文件是 Go 侧唯一桥接层：
//   - ht_load_model：按 models.yaml 登记的五件 GGUF 建立 ModelStore 与流水线，
//     装载本身是惰性的（首个 generate 才真正读权重，与上游 server 一致）；
//   - ht_music_generate：文本 + 歌词 → 整曲；每首歌输出一个 WAV 文件，
//     同时把 audio_codes 一并回传，供复现同一首曲子；
//   - ht_cancel：置位流水线轮询的取消标志（帧间、DiT 步间、VAE 窗间）。
//
// 输出不走「一条 JSON 塞整首歌」的 base64 路线：一首 3 分钟 44.1kHz 立体声
// 约 30MB 采样，base64 后近 40MB，跨越 ABI 没有意义。需要内存形态时在请求里
// 加 "return_pcm": true，才会附带 base64 的 float32 交织采样。

#include "selenode_runtime.h"

#include "json.hpp"
#include "pipeline.h"
#include "model-store.h"
#include "request.h"

#include <algorithm>
#include <atomic>
#include <cmath>
#include <cstdarg>
#include <cstdint>
#include <cstdio>
#include <cstring>
#include <filesystem>
#include <fstream>
#include <mutex>
#include <string>
#include <vector>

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

std::string base64_encode(const void * data, size_t len) {
    static const char kTable[] =
        "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/";
    const uint8_t * p = static_cast<const uint8_t *>(data);
    std::string out;
    out.reserve(((len + 2) / 3) * 4 + 4);
    size_t i = 0;
    for (; i + 2 < len; i += 3) {
        const uint32_t v = (uint32_t(p[i]) << 16) | (uint32_t(p[i + 1]) << 8) | uint32_t(p[i + 2]);
        out.push_back(kTable[(v >> 18) & 0x3F]);
        out.push_back(kTable[(v >> 12) & 0x3F]);
        out.push_back(kTable[(v >> 6) & 0x3F]);
        out.push_back(kTable[v & 0x3F]);
    }
    if (i < len) {
        const uint32_t v = uint32_t(p[i]) << 16 | (i + 1 < len ? uint32_t(p[i + 1]) << 8 : 0);
        out.push_back(kTable[(v >> 18) & 0x3F]);
        out.push_back(kTable[(v >> 12) & 0x3F]);
        out.push_back(i + 1 < len ? kTable[(v >> 6) & 0x3F] : '=');
        out.push_back('=');
    }
    return out;
}

char * dup_string(const std::string & s) {
    char * p = static_cast<char *>(std::malloc(s.size() + 1));
    if (p == nullptr) {
        return nullptr;
    }
    std::memcpy(p, s.data(), s.size());
    p[s.size()] = '\0';
    return p;
}

// 与上游 audio-io.h 的 audio_normalize 同口径：按峰值百分位归一，
// 超出部分硬裁剪。peak_clip=0 为纯峰值归一，10 为默认（裁掉 0.001%）。
void normalize_peak(float * audio, size_t n_total, int peak_clip) {
    if (n_total == 0) {
        return;
    }
    peak_clip = std::clamp(peak_clip, 0, 999);
    std::vector<float> absvals(n_total);
    for (size_t i = 0; i < n_total; ++i) {
        absvals[i] = std::fabs(audio[i]);
    }
    const double pct = 1.0 - double(peak_clip) / 1000000.0;
    const size_t idx = size_t(double(n_total - 1) * pct);
    std::nth_element(absvals.begin(), absvals.begin() + idx, absvals.end());
    const float ref = absvals[idx];
    if (ref < 1e-6f) {
        return;
    }
    const float gain = 1.0f / ref;
    for (size_t i = 0; i < n_total; ++i) {
        audio[i] = std::clamp(audio[i] * gain, -1.0f, 1.0f);
    }
}

// 16 位 PCM 立体声 RIFF。planar 输入 [L:T][R:T]，输出交织。
bool write_wav_s16(const std::filesystem::path & path, const float * planar, int frames,
                   int sample_rate, std::string * err) {
    if (frames <= 0) {
        *err = "音频帧数为 0";
        return false;
    }
    std::vector<int16_t> pcm(size_t(frames) * 2);
    for (int t = 0; t < frames; ++t) {
        const float l = std::clamp(planar[t], -1.0f, 1.0f);
        const float r = std::clamp(planar[size_t(frames) + t], -1.0f, 1.0f);
        pcm[size_t(t) * 2]     = int16_t(std::lrint(l * 32767.0f));
        pcm[size_t(t) * 2 + 1] = int16_t(std::lrint(r * 32767.0f));
    }

    const uint32_t data_bytes = uint32_t(pcm.size() * sizeof(int16_t));
    const uint32_t riff_bytes = 36 + data_bytes;

    std::ofstream out(path, std::ios::binary | std::ios::trunc);
    if (!out) {
        *err = "无法写入 " + path.u8string();
        return false;
    }
    auto u32 = [&out](uint32_t v) { out.write(reinterpret_cast<const char *>(&v), 4); };
    auto u16 = [&out](uint16_t v) { out.write(reinterpret_cast<const char *>(&v), 2); };

    out.write("RIFF", 4);
    u32(riff_bytes);
    out.write("WAVE", 4);
    out.write("fmt ", 4);
    u32(16);
    u16(1);                      // PCM
    u16(2);                      // 声道
    u32(uint32_t(sample_rate));
    u32(uint32_t(sample_rate) * 2 * 2);  // 字节率
    u16(2 * 2);                  // 块对齐
    u16(16);                     // 位深
    out.write("data", 4);
    u32(data_bytes);
    out.write(reinterpret_cast<const char *>(pcm.data()), std::streamsize(data_bytes));
    out.flush();
    if (!out.good()) {
        *err = "写入 WAV 失败: " + path.u8string();
        return false;
    }
    return true;
}

// 把 model_dir 下的相对文件名解析成绝对路径。
std::string resolve_path(const std::string & model_dir, const std::string & name) {
    if (name.empty()) {
        return {};
    }
    std::filesystem::path p(name);
    if (p.is_absolute()) {
        return p.string();
    }
    return (std::filesystem::path(model_dir) / p).string();
}

bool file_exists(const std::string & path) {
    std::error_code ec;
    return std::filesystem::is_regular_file(std::filesystem::u8path(path), ec);
}

}  // namespace

// 与 C ABI 的 typedef struct ht_handle 对应。
struct ht_handle {
    std::string id;
    std::string model_dir;

    MM3ModelPaths     paths;
    MM3PipelineParams params;

    // 生成默认值：请求里没写时沿用 models.yaml 的同名字段。
    int   default_steps    = 30;
    float duration_seconds = 300.0f;
    float lm_cfg           = 1.5f;
    int   lm_top_k         = 50;
    float dit_cfg          = 1.7f;
    int   peak_clip        = 10;

    ModelStore *  store = nullptr;
    MM3Pipeline   pipe;

    std::mutex        mu;
    std::atomic<bool> cancel{false};
    std::atomic<bool> loaded{false};
};

namespace {

// 装载参数（models.yaml 的 music 条目）。
struct LoadParams {
    std::string model_dir;
    std::string lm;       // language_model
    std::string depth;    // rvq_depth_decoder
    std::string cond;     // condition_encoder
    std::string dit;      // transformer
    std::string vae;      // vocoder

    // 生成默认值：请求里没写时沿用这里。
    int   steps     = 30;
    float duration  = 300.0f;
    float lm_cfg    = 1.5f;
    int   lm_top_k  = 50;
    float dit_cfg   = 1.7f;
    int   peak_clip = 10;

    int  max_batch   = 1;
    bool use_fa      = true;
    // 显存策略：false（默认）= EVICT_STRICT，AR 组与合成组轮流驻留；
    // true = EVICT_NEVER（--keep-loaded），两组常驻、不再重复读权重，
    // 需要「五件 GGUF 之和 + LM KV + 合成激活」放得下才安全（16GB 以上）。
    bool keep_loaded = false;
};

LoadParams parse_load_params(const nlohmann::json & j, const std::string & id, int32_t & rc) {
    LoadParams p;
    rc = HT_OK;
    if (!j.is_object()) {
        set_error("ht_load_model: params_json 必须是 JSON 对象");
        rc = HT_ERR_ARG;
        return p;
    }
    p.model_dir = j.value("model_dir", std::string());
    if (p.model_dir.empty()) {
        set_error("模型 %s: 缺少 model_dir", id.c_str());
        rc = HT_ERR_ARG;
        return p;
    }
    p.lm    = j.value("model", std::string());
    p.depth = j.value("depth", std::string());
    p.cond  = j.value("cond", std::string());
    p.dit   = j.value("dit", std::string());
    p.vae   = j.value("vocoder", std::string());
    if (p.lm.empty() || p.depth.empty() || p.cond.empty() || p.dit.empty() || p.vae.empty()) {
        set_error("模型 %s: MiniMax Music 3 需要 model(LM)/depth/cond/dit/vocoder 五个 GGUF", id.c_str());
        rc = HT_ERR_ARG;
        return p;
    }
    p.steps     = j.value("steps", p.steps);
    p.duration  = j.value("duration", p.duration);
    p.lm_cfg    = j.value("lm_cfg", p.lm_cfg);
    p.lm_top_k  = j.value("lm_top_k", p.lm_top_k);
    p.dit_cfg   = j.value("dit_cfg", p.dit_cfg);
    p.peak_clip = j.value("peak_clip", p.peak_clip);
    p.max_batch = std::max(1, j.value("max_batch", p.max_batch));
    p.use_fa    = j.value("use_fa", p.use_fa);
    p.keep_loaded = j.value("keep_loaded", p.keep_loaded);
    return p;
}

// 统一把 ht_load_model 的路径字段解析成绝对路径并校验存在性。
bool resolve_all(LoadParams & p, int32_t & rc) {
    const std::pair<const char *, std::string *> files[] = {
        {"language_model", &p.lm},
        {"rvq_depth_decoder", &p.depth},
        {"condition_encoder", &p.cond},
        {"transformer", &p.dit},
        {"vocoder", &p.vae},
    };
    for (const auto & f : files) {
        *f.second = resolve_path(p.model_dir, *f.second);
        if (!file_exists(*f.second)) {
            set_error("ht_load_model: %s 文件不存在: %s", f.first, f.second->c_str());
            rc = HT_ERR_IO;
            return false;
        }
    }
    return true;
}

int32_t emit_event(ht_stream_cb cb, uint32_t ctx_id, int32_t kind, const std::string & payload,
                   void * user) {
    if (cb == nullptr) {
        return 0;
    }
    return cb(ctx_id, kind, payload.data(), int32_t(payload.size()), 0, user);
}

// 流水线进度回调的落点：把上游给的 stage JSON 原样转成本库的 progress 事件。
struct MusicProgressSink {
    ht_stream_cb cb;
    uint32_t     ctx_id;
    void *       user;
};

void music_progress_adapter(const char * json, void * user) {
    auto * sink = static_cast<MusicProgressSink *>(user);
    if (sink == nullptr || json == nullptr) {
        return;
    }
    emit_event(sink->cb, sink->ctx_id, HT_CB_PROGRESS, json, sink->user);
}

}  // namespace

extern "C" {

HT_API int32_t ht_abi_version(void) { return HT_ABI_VERSION; }

HT_API int32_t ht_init(const char * cfg_json) {
    if (cfg_json != nullptr && cfg_json[0] != '\0') {
        try {
            const auto cfg = nlohmann::json::parse(cfg_json);
            if (!cfg.is_object()) {
                set_error("ht_init: cfg_json 必须是 JSON 对象");
                return HT_ERR_ARG;
            }
        } catch (const std::exception & e) {
            set_error("ht_init: 解析 cfg_json 失败: %s", e.what());
            return HT_ERR_ARG;
        }
    }
    return HT_OK;
}

HT_API void ht_shutdown(void) { set_error(""); }

HT_API void ht_set_log_callback(ht_stream_cb, void *) {
    // 上游直接写 stderr；日志桥接留到需要时再接，避免与 1 号库的日志回调抢流。
}

HT_API int32_t ht_load_model(const char * id, const char * params_json, ht_handle ** out) {
    if (out == nullptr) {
        set_error("ht_load_model: out 为空");
        return HT_ERR_ARG;
    }
    *out = nullptr;
    if (id == nullptr || id[0] == '\0') {
        set_error("ht_load_model: id 为空");
        return HT_ERR_ARG;
    }
    if (params_json == nullptr) {
        set_error("ht_load_model: params_json 为空");
        return HT_ERR_ARG;
    }

    nlohmann::json j;
    try {
        j = nlohmann::json::parse(params_json);
    } catch (const std::exception & e) {
        set_error("ht_load_model: 解析参数失败: %s", e.what());
        return HT_ERR_ARG;
    }

    int32_t rc = HT_OK;
    LoadParams p = parse_load_params(j, id, rc);
    if (rc != HT_OK) {
        return rc;
    }
    if (!resolve_all(p, rc)) {
        return rc;
    }

    auto * h = new ht_handle();
    h->id        = id;
    h->model_dir = p.model_dir;
    h->paths.lm    = p.lm;
    h->paths.depth = p.depth;
    h->paths.cond  = p.cond;
    h->paths.dit   = p.dit;
    h->paths.vae   = p.vae;

    // 进程生命周期常量：max_seq / max_batch 决定 KV 组数，改了会换 store 键。
    h->params.use_fa        = p.use_fa;
    h->params.use_batch_cfg = true;
    h->params.clamp_fp16    = false;
    h->params.max_seq       = 0;
    h->params.max_batch     = p.max_batch;
    h->params.dump_dir      = nullptr;

    h->default_steps    = std::clamp(p.steps, 1, 200);
    h->duration_seconds = std::clamp(p.duration, 1.0f, 360.0f);
    h->lm_cfg           = p.lm_cfg;
    h->lm_top_k         = p.lm_top_k;
    h->dit_cfg          = p.dit_cfg;
    h->peak_clip        = std::clamp(p.peak_clip, 0, 999);

    // 与上游 server 一致：装载惰性，权重在首个 generate 的 stage 边界读入。
    // 严格策略下 AR 组（LM + KV）与合成组（cond/DiT/VAE）轮流驻留，这是
    // 12GB 卡能跑完整曲的前提；keep_loaded 让两组常驻，省掉每次换组的
    // 权重重读，但总占用要能同时容下两组。
    h->store = store_create(p.keep_loaded ? EVICT_NEVER : EVICT_STRICT);
    if (h->store == nullptr) {
        set_error("ht_load_model: 创建 ModelStore 失败");
        delete h;
        return HT_ERR_INTERNAL;
    }
    fprintf(stderr, "[Music] VRAM policy: %s\n", p.keep_loaded ? "keep-loaded (EVICT_NEVER)" : "strict (EVICT_STRICT)");
    h->pipe.store = h->store;
    pipeline_configure(&h->pipe, h->paths, h->params);

    h->loaded.store(true, std::memory_order_release);
    *out = h;
    return HT_OK;
}

HT_API int32_t ht_unload_model(ht_handle * h) {
    if (h == nullptr) {
        set_error("ht_unload_model: 句柄为空");
        return HT_ERR_ARG;
    }
    if (!h->loaded.load(std::memory_order_acquire)) {
        set_error("ht_unload_model: 模型未加载");
        return HT_ERR_NOT_LOADED;
    }
    h->cancel.store(true, std::memory_order_release);
    {
        std::lock_guard<std::mutex> lk(h->mu);
        if (h->store != nullptr) {
            store_free(h->store);
            h->store = nullptr;
            h->pipe.store = nullptr;
        }
        h->loaded.store(false, std::memory_order_release);
    }
    delete h;
    return HT_OK;
}

HT_API int32_t ht_cancel(ht_handle * h) {
    if (h == nullptr) {
        set_error("ht_cancel: 句柄为空");
        return HT_ERR_ARG;
    }
    h->cancel.store(true, std::memory_order_release);
    return HT_OK;
}

HT_API int32_t ht_status(const char * id, char * buf, int32_t len) {
    if (id == nullptr || id[0] == '\0') {
        set_error("ht_status: id 为空");
        return HT_ERR_ARG;
    }
    if (buf == nullptr || len <= 0) {
        set_error("ht_status: 输出缓冲区无效");
        return HT_ERR_ARG;
    }
    // 本库不持有句柄注册表：句柄状态由 Go 侧管理，这里只回报库能力。
    nlohmann::json st;
    st["id"]           = id;
    st["engine"]       = "minimax_music3";
    st["capabilities"] = {"music"};
    st["sample_rate"]  = 44100;
    st["channels"]     = 2;
    const std::string s = st.dump();
    if (int32_t(s.size()) >= len) {
        set_error("ht_status: 缓冲区不足（需要 %d 字节）", int32_t(s.size() + 1));
        return HT_ERR_ARG;
    }
    std::memcpy(buf, s.data(), s.size());
    buf[s.size()] = '\0';
    return HT_OK;
}

HT_API int32_t ht_last_error(char * buf, int32_t len) {
    if (buf == nullptr || len <= 0) {
        return HT_ERR_ARG;
    }
    std::snprintf(buf, size_t(len), "%s", g_last_error.c_str());
    return HT_OK;
}

HT_API void ht_free_string(char * s) { std::free(s); }

HT_API int32_t ht_music_generate(ht_handle * h, const char * req_json, ht_stream_cb cb,
                                 uint32_t ctx_id, void * user, char ** out_json) {
    if (h == nullptr || !h->loaded.load(std::memory_order_acquire)) {
        set_error("ht_music_generate: 模型未加载");
        return HT_ERR_NOT_LOADED;
    }
    if (req_json == nullptr || out_json == nullptr) {
        set_error("ht_music_generate: 参数为空");
        return HT_ERR_ARG;
    }
    *out_json = nullptr;

    std::lock_guard<std::mutex> lk(h->mu);
    h->cancel.store(false, std::memory_order_release);

    try {
        nlohmann::json req;
        try {
            req = nlohmann::json::parse(req_json);
        } catch (const std::exception & e) {
            set_error("ht_music_generate: 解析请求失败: %s", e.what());
            return HT_ERR_ARG;
        }

        // 装载时登记的默认值先落盘，请求里显式给出的字段再覆盖。
        MM3Request r;
        request_init(&r);
        r.duration  = h->duration_seconds;
        r.steps     = h->default_steps;
        r.lm_cfg    = h->lm_cfg;
        r.lm_top_k  = h->lm_top_k;
        r.dit_cfg   = h->dit_cfg;
        r.peak_clip = h->peak_clip;

        if (!request_parse_json(&r, req_json)) {
            set_error("ht_music_generate: 请求不是合法 JSON 对象");
            return HT_ERR_ARG;
        }
        if (r.caption.empty()) {
            set_error("ht_music_generate: 缺少 caption（风格描述）");
            return HT_ERR_ARG;
        }
        if (r.lyrics.empty() && r.audio_codes.empty()) {
            set_error("ht_music_generate: 缺少 lyrics（歌词，含 [verse]/[chorus] 等结构标签）");
            return HT_ERR_ARG;
        }
        if (r.lm_batch_size > h->params.max_batch) {
            set_error("ht_music_generate: lm_batch_size=%d 超过装载上限 max_batch=%d",
                      r.lm_batch_size, h->params.max_batch);
            return HT_ERR_ARG;
        }
        request_resolve_seed(&r);
        request_resolve_lm_seed(&r);

        // 路径全程按 UTF-8 传递：作品文件夹常含中文，若经 path::string() 会转成
        // Windows ANSI（GBK）字节，随后被 nlohmann::json::dump 判为非法 UTF-8。
        const std::string out_dir =
            std::filesystem::absolute(
                std::filesystem::u8path(req.value("out_dir", std::string(h->model_dir))))
                .u8string();
        const std::string out_base =
            req.value("out_base", std::string(h->id.empty() ? "song" : h->id));
        std::error_code ec;
        std::filesystem::create_directories(std::filesystem::u8path(out_dir), ec);
        if (ec) {
            set_error("ht_music_generate: 无法创建输出目录 %s", out_dir.c_str());
            return HT_ERR_IO;
        }

        emit_event(cb, ctx_id, HT_CB_PROGRESS, R"({"stage":"start"})", user);

        std::vector<std::vector<float>> tracks;
        std::vector<std::string>        codes;
        MusicProgressSink sink{cb, ctx_id, user};
        h->pipe.progress      = music_progress_adapter;
        h->pipe.progress_user = &sink;
        const PipelineStatus st =
            pipeline_generate(&h->pipe, r, &h->cancel, tracks, &codes);
        h->pipe.progress      = nullptr;
        h->pipe.progress_user = nullptr;
        if (st == PIPELINE_CANCELLED) {
            set_error("ht_music_generate: 已取消");
            return HT_ERR_CANCELED;
        }
        if (st != PIPELINE_OK || tracks.empty()) {
            set_error("ht_music_generate: 生成失败（上游退出码 %d）", int(st));
            return HT_ERR_FATAL;
        }

        nlohmann::json out;
        out["sample_rate"] = 44100;
        out["channels"]    = 2;
        out["seed"]        = r.seed;
        out["lm_seed"]     = r.lm_seed;
        nlohmann::json arr_tracks = nlohmann::json::array();
        nlohmann::json arr_codes  = nlohmann::json::array();

        for (size_t i = 0; i < tracks.size(); ++i) {
            std::vector<float> & audio = tracks[i];
            const int frames = int(audio.size() / 2);
            normalize_peak(audio.data(), audio.size(), r.peak_clip);

            const std::string file = tracks.size() == 1
                ? out_base + ".wav"
                : out_base + "_" + std::to_string(i) + ".wav";
            const std::filesystem::path path =
                std::filesystem::u8path(out_dir) / std::filesystem::u8path(file);
            std::string werr;
            if (!write_wav_s16(path, audio.data(), frames, 44100, &werr)) {
                set_error("ht_music_generate: %s", werr.c_str());
                return HT_ERR_IO;
            }

            nlohmann::json t;
            t["path"]       = path.u8string();
            t["n_samples"]  = frames;
            t["sample_rate"] = 44100;
            t["channels"]   = 2;
            if (req.value("return_pcm", false)) {
                // 交织 float32（L,R,L,R...），供调用方直接进食音频管线。
                std::vector<float> interleaved(size_t(frames) * 2);
                for (int j = 0; j < frames; ++j) {
                    interleaved[size_t(j) * 2]     = audio[j];
                    interleaved[size_t(j) * 2 + 1] = audio[size_t(frames) + j];
                }
                t["samples_b64"] =
                    base64_encode(interleaved.data(), interleaved.size() * sizeof(float));
            }
            arr_tracks.push_back(std::move(t));
            arr_codes.push_back(codes.size() > i ? codes[i] : std::string());

            nlohmann::json ev{{"stage", "track"}, {"index", int(i)},
                              {"total", int(tracks.size())}};
            emit_event(cb, ctx_id, HT_CB_PROGRESS, ev.dump(), user);
        }

        out["tracks"] = std::move(arr_tracks);
        out["codes"]  = std::move(arr_codes);
        const std::string payload = out.dump();
        *out_json = dup_string(payload);
        if (*out_json == nullptr) {
            set_error("ht_music_generate: 输出字符串分配失败");
            return HT_ERR_INTERNAL;
        }
        return HT_OK;
    } catch (const std::exception & e) {
        set_error("ht_music_generate: %s", e.what());
        return HT_ERR_INTERNAL;
    }
}

}  // extern "C"
