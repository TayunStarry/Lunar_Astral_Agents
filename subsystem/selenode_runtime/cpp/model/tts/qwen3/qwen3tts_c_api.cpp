/* qwen3tts_c_api.cpp — C API wrapper for Nim FFI.
 *
 * Wraps qwen3_tts::Qwen3TTS C++ class in a C-linkage API.
 * Synthesis calls use @autoreleasepool on macOS to drain Metal
 * Objective-C objects when called from background threads. */

#include "qwen3_tts.h"
#include "qwen3tts_c_api.h"
#include "backend.h"
#include "selenode_kernel.h"
#include "qwen3_tts_log.h"
#include "foundation/cpu_threads.h"

#ifdef __APPLE__
#include <objc/objc.h>
#include <objc/message.h>
// Minimal autorelease pool without importing Foundation
static void * new_autorelease_pool() {
    id pool = ((id(*)(id, SEL))objc_msgSend)(
        (id)objc_getClass("NSAutoreleasePool"),
        sel_registerName("new"));
    return (void *)pool;
}
static void drain_autorelease_pool(void * pool) {
    ((void(*)(id, SEL))objc_msgSend)((id)pool, sel_registerName("drain"));
}
#define AUTORELEASE_BEGIN void * _pool = new_autorelease_pool();
#define AUTORELEASE_END   drain_autorelease_pool(_pool);
#else
#define AUTORELEASE_BEGIN
#define AUTORELEASE_END
#endif

#include <cstring>
#include <cstdlib>

// Opaque handle — backs the C typedef
struct Qwen3Tts {
    qwen3_tts::Qwen3TTS engine;
    std::string last_error;
};

// Helper: convert C params to C++ params
static qwen3_tts::tts_params to_cpp_params(const Qwen3TtsParams * p) {
    qwen3_tts::tts_params params;
    if (p) {
        params.max_audio_tokens  = p->max_audio_tokens;
        params.temperature       = p->temperature;
        params.top_p             = p->top_p;
        params.top_k             = p->top_k;
        params.n_threads         = p->n_threads;
        params.repetition_penalty = p->repetition_penalty;
        params.language_id       = p->language_id;
    }
    qwen3_tts::set_cpu_threads(p ? p->n_threads : selenode::default_cpu_threads());
    return params;
}

// Helper: convert C++ result to heap-allocated C audio struct
static Qwen3TtsAudio * to_c_audio(const qwen3_tts::tts_result & result) {
    if (!result.success || result.audio.empty()) {
        return nullptr;
    }
    auto * out = new Qwen3TtsAudio;
    auto * buf = new float[result.audio.size()];
    std::memcpy(buf, result.audio.data(), result.audio.size() * sizeof(float));
    out->samples     = buf;
    out->n_samples   = (int32_t)result.audio.size();
    out->sample_rate = result.sample_rate;
    out->n_codec_frames = result.n_codec_frames;
    out->stop_reason = new char[result.stop_reason.size() + 1];
    std::memcpy(out->stop_reason, result.stop_reason.c_str(), result.stop_reason.size() + 1);
    return out;
}

// sn 自身的日志（后端初始化、设备探测等）默认直写 stderr，
// 会在宿主 TUI 屏幕上刷出非预期内容，故非诊断模式下以空回调吸收；
// 需要诊断时置 QWEN3_TTS_VERBOSE=1 即可保留 sn 默认输出。
static void quiet_log_bridge(enum sn_log_level /*level*/, const char * /*text*/, void * /*user_data*/) {
}

// ============================================================
// C API implementation
// ============================================================

extern "C" {

void qwen3_tts_default_params(Qwen3TtsParams * params) {
    if (!params) return;
    params->max_audio_tokens  = 4096;
    params->temperature       = 0.9f;
    params->top_p             = 1.0f;
    params->top_k             = 50;
    params->n_threads         = selenode::default_cpu_threads();
    params->repetition_penalty = 1.05f;
    params->language_id       = 2050; // en
    params->instruct          = nullptr;
}

Qwen3Tts * qwen3_tts_create(const char * model_dir, int32_t n_threads) {
    return qwen3_tts_create_with_model(model_dir, n_threads, nullptr);
}

Qwen3Tts * qwen3_tts_create_with_model(
        const char * model_dir, int32_t n_threads, const char * model_file) {
    if (!model_dir) return nullptr;
    if (!qwen3_tts::verbose_log()) {
        sn_log_set(quiet_log_bridge, nullptr);
    }
    auto * tts = new Qwen3Tts;
    (void)n_threads; // thread count is set per-call via params
    std::string file = model_file ? model_file : "";
    if (!tts->engine.load_models(model_dir, file)) {
        tts->last_error = tts->engine.get_error();
        delete tts;
        return nullptr;
    }
    return tts;
}

int qwen3_tts_is_loaded(const Qwen3Tts * tts) {
    return (tts && tts->engine.is_loaded()) ? 1 : 0;
}

int qwen3_tts_supports_emotion(void) {
    return 1;
}

Qwen3TtsAudio * qwen3_tts_synthesize(
        Qwen3Tts * tts, const char * text,
        const Qwen3TtsParams * params) {
    if (!tts || !text) return nullptr;
    AUTORELEASE_BEGIN
    auto cpp_params = to_cpp_params(params);
    qwen3_tts::tts_result result;
    if (params && params->instruct && params->instruct[0] != '\0') {
        // 风格/情感指令走语音设计路径
        result = tts->engine.synthesize_voice_design(text, params->instruct, cpp_params);
    } else {
        result = tts->engine.synthesize(text, cpp_params);
    }
    if (!result.success) {
        tts->last_error = result.error_msg;
    }
    auto * out = to_c_audio(result);
    AUTORELEASE_END
    return out;
}

int32_t qwen3_tts_sample_rate(const Qwen3Tts * tts) {
    (void)tts;
    return 24000;
}

void qwen3_tts_free_audio(Qwen3TtsAudio * audio) {
    if (!audio) return;
    delete[] audio->samples;
    delete[] audio->stop_reason;
    delete audio;
}

void qwen3_tts_destroy(Qwen3Tts * tts) {
    delete tts;
}

Qwen3TtsAudio * qwen3_tts_synthesize_with_voice_file(
        Qwen3Tts * tts, const char * text,
        const char * reference_audio_path,
        const Qwen3TtsParams * params) {
    if (!tts || !text || !reference_audio_path) return nullptr;
    AUTORELEASE_BEGIN
    auto cpp_params = to_cpp_params(params);
    auto result = tts->engine.synthesize_with_voice(text, reference_audio_path, cpp_params);
    if (!result.success) {
        tts->last_error = result.error_msg;
    }
    auto * out = to_c_audio(result);
    AUTORELEASE_END
    return out;
}

Qwen3TtsAudio * qwen3_tts_synthesize_with_voice_samples(
        Qwen3Tts * tts, const char * text,
        const float * ref_samples, int32_t n_ref_samples,
        const Qwen3TtsParams * params) {
    if (!tts || !text || !ref_samples || n_ref_samples <= 0) return nullptr;
    AUTORELEASE_BEGIN
    auto cpp_params = to_cpp_params(params);
    auto result = tts->engine.synthesize_with_voice(text, ref_samples, n_ref_samples, cpp_params);
    if (!result.success) {
        tts->last_error = result.error_msg;
    }
    auto * out = to_c_audio(result);
    AUTORELEASE_END
    return out;
}

// Helper: resample to 24kHz and extract speaker embedding from PCM samples.
static int32_t extract_embedding_from_pcm(
        Qwen3Tts * tts, std::vector<float> & ref_samples, int ref_sample_rate,
        float * embedding_out, int32_t max_size) {
    if (ref_samples.empty()) {
        tts->last_error = "Reference audio is empty";
        return -1;
    }
    if (ref_sample_rate <= 0) {
        tts->last_error = "Invalid reference audio sample rate";
        return -1;
    }
    if (ref_sample_rate != 24000) {
        double ratio = (double)ref_sample_rate / 24000;
        int output_len = (int)((double)ref_samples.size() / ratio);
        std::vector<float> resampled(output_len);
        for (int i = 0; i < output_len; ++i) {
            double src_idx = i * ratio;
            int idx0 = (int)src_idx;
            int idx1 = idx0 + 1;
            double frac = src_idx - idx0;
            if (idx1 >= (int)ref_samples.size()) {
                resampled[i] = ref_samples.back();
            } else {
                resampled[i] = (float)((1.0 - frac) * ref_samples[idx0] + frac * ref_samples[idx1]);
            }
        }
        ref_samples = std::move(resampled);
    }

    AUTORELEASE_BEGIN
    std::vector<float> embedding;
    if (!tts->engine.extract_speaker_embedding(ref_samples.data(), (int32_t)ref_samples.size(), embedding)) {
        tts->last_error = tts->engine.get_error();
        AUTORELEASE_END
        return -1;
    }
    AUTORELEASE_END

    int32_t emb_size = (int32_t)embedding.size();
    if (emb_size > max_size) {
        // 返回值即向量长度，调用方会按它落缓存并原样回传；截断会得到维度不符的
        // 说话人向量（合成时按 hidden_size 读取会越界），这里宁可报错。
        tts->last_error = "Speaker embedding does not fit output buffer";
        return -1;
    }
    std::memcpy(embedding_out, embedding.data(), emb_size * sizeof(float));
    return emb_size;
}

int32_t qwen3_tts_extract_embedding_file(
        Qwen3Tts * tts, const char * reference_audio_path,
        float * embedding_out, int32_t max_size) {
    if (!tts || !reference_audio_path || !embedding_out || max_size <= 0) return -1;

    std::vector<float> ref_samples;
    int ref_sample_rate = 0;
    if (!qwen3_tts::load_audio_file(reference_audio_path, ref_samples, ref_sample_rate)) {
        tts->last_error = "Failed to load reference audio: " + std::string(reference_audio_path);
        return -1;
    }
    return extract_embedding_from_pcm(tts, ref_samples, ref_sample_rate, embedding_out, max_size);
}

// Memory-based variant: the host passes WAV bytes directly (no temporary file).
int32_t qwen3_tts_extract_embedding_memory(
        Qwen3Tts * tts, const uint8_t * wav_data, int32_t wav_size,
        float * embedding_out, int32_t max_size) {
    if (!tts || !wav_data || wav_size <= 0 || !embedding_out || max_size <= 0) return -1;

    std::vector<float> ref_samples;
    int ref_sample_rate = 0;
    if (!qwen3_tts::load_audio_memory(wav_data, (size_t)wav_size, ref_samples, ref_sample_rate)) {
        tts->last_error = "Failed to decode in-memory reference audio";
        return -1;
    }
    return extract_embedding_from_pcm(tts, ref_samples, ref_sample_rate, embedding_out, max_size);
}

Qwen3TtsAudio * qwen3_tts_synthesize_with_embedding(
        Qwen3Tts * tts, const char * text,
        const float * embedding, int32_t embedding_size,
        const Qwen3TtsParams * params) {
    if (!tts || !text || !embedding || embedding_size <= 0) return nullptr;
    AUTORELEASE_BEGIN
    auto cpp_params = to_cpp_params(params);
    auto result = tts->engine.synthesize_with_embedding(text, embedding, embedding_size, cpp_params);
    if (!result.success) {
        tts->last_error = result.error_msg;
    }
    auto * out = to_c_audio(result);
    AUTORELEASE_END
    return out;
}

Qwen3TtsAudio * qwen3_tts_synthesize_external_text(
        Qwen3Tts * tts, const float * condition, int32_t n_body,
        const float * speaker_embedding, int32_t speaker_embedding_size,
        const Qwen3TtsParams * params) {
    if (!tts || !condition || n_body <= 0) return nullptr;
    AUTORELEASE_BEGIN
    auto cpp_params = to_cpp_params(params);
    auto result = tts->engine.synthesize_external_text(
        condition, n_body, speaker_embedding, speaker_embedding_size, cpp_params);
    if (!result.success) tts->last_error = result.error_msg;
    auto * out = to_c_audio(result);
    AUTORELEASE_END
    return out;
}

int32_t qwen3_tts_text_embedding_dim(const Qwen3Tts * tts) {
    return tts ? tts->engine.text_embedding_dim() : 0;
}

const char * qwen3_tts_get_error(const Qwen3Tts * tts) {
    if (!tts) return "";
    return tts->last_error.c_str();
}

struct streaming_ctx {
    qwen3_tts_stream_callback callback;
    void * user_data;
    bool aborted;
};

static bool c_stream_wrapper(const float * samples, int32_t n_samples,
                              int32_t sample_rate, bool is_final,
                              streaming_ctx * ctx) {
    if (ctx->aborted) return false;
    int ret = ctx->callback(samples, n_samples, sample_rate, is_final, ctx->user_data);
    if (ret != 0) {
        ctx->aborted = true;
        return false;
    }
    return true;
}

int qwen3_tts_synthesize_streaming(
        Qwen3Tts * tts, const char * text,
        const char * reference_audio_path,
        const Qwen3TtsParams * params,
        qwen3_tts_stream_callback callback,
        void * user_data,
        int32_t chunk_frames) {
    if (!tts || !text || !reference_audio_path || !callback) return 1;
    AUTORELEASE_BEGIN
    auto cpp_params = to_cpp_params(params);

    streaming_ctx ctx;
    ctx.callback = callback;
    ctx.user_data = user_data;
    ctx.aborted = false;

    auto cpp_callback = [&](const float * samples, int32_t n_samples,
                            int32_t sample_rate, bool is_final) -> bool {
        return c_stream_wrapper(samples, n_samples, sample_rate, is_final, &ctx);
    };

    bool ok = tts->engine.synthesize_streaming(
        text, reference_audio_path, cpp_params, cpp_callback, chunk_frames);
    if (!ok) {
        tts->last_error = tts->engine.get_error();
    }
    AUTORELEASE_END
    return ok ? 0 : 1;
}

int qwen3_tts_synthesize_streaming_with_embedding(
        Qwen3Tts * tts, const char * text,
        const float * embedding, int32_t embedding_size,
        const Qwen3TtsParams * params,
        qwen3_tts_stream_callback callback,
        void * user_data,
        int32_t chunk_frames) {
    if (!tts || !text || !embedding || embedding_size <= 0 || !callback) return 1;
    AUTORELEASE_BEGIN
    auto cpp_params = to_cpp_params(params);

    streaming_ctx ctx;
    ctx.callback = callback;
    ctx.user_data = user_data;
    ctx.aborted = false;

    auto cpp_callback = [&](const float * samples, int32_t n_samples,
                            int32_t sample_rate, bool is_final) -> bool {
        return c_stream_wrapper(samples, n_samples, sample_rate, is_final, &ctx);
    };

    bool ok = tts->engine.synthesize_streaming_with_embedding(
        text, embedding, embedding_size, cpp_params, cpp_callback, chunk_frames);
    if (!ok) {
        tts->last_error = tts->engine.get_error();
    }
    AUTORELEASE_END
    return ok ? 0 : 1;
}

} // extern "C"
