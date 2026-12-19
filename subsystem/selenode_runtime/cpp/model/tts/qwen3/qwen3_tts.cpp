#include "qwen3_tts.h"
#include "foundation/gguf_file.h"
#include "qwen3_tts_log.h"

#include <cstdio>
#include <cstring>
#include <chrono>
#include <cmath>
#include <fstream>
#include <cstdint>
#include <cstdlib>

#ifdef __APPLE__
#include <mach/mach.h>
#elif defined(_WIN32)
#include <windows.h>
#include <psapi.h>
#else
#include <sys/resource.h>
#endif

namespace qwen3_tts {

static int64_t get_time_ms() {
    return std::chrono::duration_cast<std::chrono::milliseconds>(
        std::chrono::steady_clock::now().time_since_epoch()).count();
}

struct process_memory_snapshot {
    uint64_t rss_bytes = 0;
    uint64_t phys_footprint_bytes = 0;
};

static bool get_process_memory_snapshot(process_memory_snapshot & out) {
#ifdef __APPLE__
    mach_task_basic_info_data_t basic_info = {};
    mach_msg_type_number_t basic_count = MACH_TASK_BASIC_INFO_COUNT;
    if (task_info(mach_task_self(), MACH_TASK_BASIC_INFO,
                  reinterpret_cast<task_info_t>(&basic_info), &basic_count) != KERN_SUCCESS) {
        return false;
    }
    out.rss_bytes = (uint64_t) basic_info.resident_size;

    task_vm_info_data_t vm_info = {};
    mach_msg_type_number_t vm_count = TASK_VM_INFO_COUNT;
    if (task_info(mach_task_self(), TASK_VM_INFO,
                  reinterpret_cast<task_info_t>(&vm_info), &vm_count) == KERN_SUCCESS) {
        out.phys_footprint_bytes = (uint64_t) vm_info.phys_footprint;
    } else {
        out.phys_footprint_bytes = out.rss_bytes;
    }
    return true;
#elif defined(_WIN32)
    PROCESS_MEMORY_COUNTERS pmc = {};
    pmc.cb = sizeof(pmc);
    if (!GetProcessMemoryInfo(GetCurrentProcess(), &pmc, sizeof(pmc))) {
        return false;
    }
    out.rss_bytes = (uint64_t) pmc.WorkingSetSize;
    out.phys_footprint_bytes = (uint64_t) pmc.PagefileUsage;
    return true;
#else
    struct rusage usage = {};
    if (getrusage(RUSAGE_SELF, &usage) != 0) {
        return false;
    }
    out.rss_bytes = (uint64_t) usage.ru_maxrss * 1024ULL;
    out.phys_footprint_bytes = out.rss_bytes;
    return true;
#endif
}

static std::string format_bytes(uint64_t bytes) {
    static const char * units[] = { "B", "KB", "MB", "GB", "TB" };
    double val = (double) bytes;
    int unit = 0;
    while (val >= 1024.0 && unit < 4) {
        val /= 1024.0;
        ++unit;
    }
    char buf[64];
    snprintf(buf, sizeof(buf), "%.2f %s", val, units[unit]);
    return std::string(buf);
}

static void log_memory_usage(const char * label) {
    process_memory_snapshot mem;
    if (!get_process_memory_snapshot(mem)) {
        TTS_LOG( "  [mem] %-24s unavailable\n", label);
        return;
    }
    TTS_LOG( "  [mem] %-24s rss=%s  phys=%s\n",
            label, format_bytes(mem.rss_bytes).c_str(),
            format_bytes(mem.phys_footprint_bytes).c_str());
}

static void resample_linear(const float * input, int input_len, int input_rate,
                            std::vector<float> & output, int output_rate) {
    // 采样率为 0 时 ratio=0，输出长度会算出 inf 交给 vector，直接抛异常穿过 C ABI 崩进程。
    if (input_rate <= 0 || output_rate <= 0 || input_len <= 0) {
        output.clear();
        return;
    }
    double ratio = (double)input_rate / output_rate;
    int output_len = (int)((double)input_len / ratio);
    output.resize(output_len);
    
    for (int i = 0; i < output_len; ++i) {
        double src_idx = i * ratio;
        int idx0 = (int)src_idx;
        int idx1 = idx0 + 1;
        double frac = src_idx - idx0;
        
        if (idx1 >= input_len) {
            output[i] = input[input_len - 1];
        } else {
            output[i] = (float)((1.0 - frac) * input[idx0] + frac * input[idx1]);
        }
    }
}

Qwen3TTS::Qwen3TTS() = default;

Qwen3TTS::~Qwen3TTS() = default;

bool Qwen3TTS::load_models(const std::string & model_dir, const std::string & model_file) {
    int64_t t_start = get_time_ms();
    log_memory_usage("load/start");

    transformer_.unload_model();
    audio_decoder_.unload_model();
    transformer_loaded_ = false;
    decoder_loaded_ = false;
    
    // 选择 talker 权重：
    //   显式指定 model_file（拆分引擎用）时只尝试该文件，绝不回退到其它变体——
    //   否则克隆引擎可能静默回退到不含说话人编码器的 VoiceDesign 权重。
    //   未指定时沿用默认候选顺序：0.6B（克隆）优先，VoiceDesign 仅作兜底；
    //   一个引擎实例只能加载一份 talker，两种能力无法在同一实例内共存。
    std::string tts_model_path;
    if (!model_file.empty()) {
        std::string candidate_path = model_dir + "/" + model_file;
        FILE * candidate_check = fopen(candidate_path.c_str(), "r");
        if (candidate_check) {
            fclose(candidate_check);
            tts_model_path = candidate_path;
        }
    } else {
        const char * override_file = std::getenv("QWEN3_TTS_MODEL_FILE");
        const char * model_candidates[] = {
            override_file,
            "qwen3-tts-0.6b-q8_0.gguf",
            "qwen3-tts-0.6b-f16.gguf",
            "qwen3-tts-1.7b-voicedesign-q4_k.gguf",
            "qwen3-tts-1.7b-voicedesign-q8_0.gguf",
            "qwen3-tts-1.7b-voicedesign-f16.gguf",
        };
        for (const char * candidate : model_candidates) {
            if (!candidate || candidate[0] == '\0') {
                continue;
            }
            std::string candidate_path = model_dir + "/" + candidate;
            FILE * candidate_check = fopen(candidate_path.c_str(), "r");
            if (candidate_check) {
                fclose(candidate_check);
                tts_model_path = candidate_path;
                break;
            }
        }
        if (tts_model_path.empty()) {
            tts_model_path = model_dir + "/qwen3-tts-0.6b-q8_0.gguf";
        }
    }
    // VoiceDesign 权重不含说话人编码器，音色克隆会失败；提前告警，避免无声回退。
    if (tts_model_path.find("voicedesign") != std::string::npos ||
        tts_model_path.find("voice_design") != std::string::npos) {
        TTS_LOG( "  [WARN] VoiceDesign weights selected: instruct enabled, voice cloning unavailable\n");
    }
    std::string tokenizer_model_path = model_dir + "/qwen3-tts-tokenizer-f16.gguf";
    tts_model_path_ = tts_model_path;
    decoder_model_path_ = tokenizer_model_path;
    encoder_loaded_ = false;
    transformer_loaded_ = false;
    decoder_loaded_ = false;

    const char * low_mem_env = std::getenv("QWEN3_TTS_LOW_MEM");
    low_mem_mode_ = low_mem_env && (low_mem_env[0] == '1' || low_mem_env[0] == 'y' || low_mem_env[0] == 'Y');
    if (low_mem_mode_) {
        TTS_LOG( "  [WARN] Low-memory mode enabled (lazy decoder + component unloads)\n");
    } else {
        TTS_LOG( "  Server mode: models kept resident for fast response\n");
    }
    
    // Load TTS model (contains text tokenizer + transformer for generation)
    TTS_LOG( "Loading TTS model from %s...\n", tts_model_path.c_str());
    
    // Load text tokenizer from TTS model
    int64_t t_tokenizer_start = get_time_ms();
    {
        auto gf = selenode::GgufFile::open(tts_model_path, &error_msg_);
        if (!gf) {
            return false;
        }

        std::string tokenizer_error;
        tokenizer_ = selenode::model::BpeTokenizer::load(*gf, &tokenizer_error);
        if (!tokenizer_) {
            error_msg_ = "Failed to load text tokenizer: " + tokenizer_error;
            return false;
        }

        // 特殊 token 按词表文本解析，缺 KV 标注时退回旧运行时的默认 id。
        auto resolve = [&](const char * text, int32_t config_id, int32_t fallback) {
            int32_t id = tokenizer_->token_id(text);
            if (id < 0) id = config_id;
            if (id < 0) id = fallback;
            return id;
        };
        text_bos_id_ = resolve("<|im_start|>", tokenizer_->config().bos, 151644);
        text_eos_id_ = resolve("<|im_end|>", tokenizer_->config().eos, 151645);
        // Chat 模板里的角色词是带前导空格的 "Ġassistant"（Qwen3 词表 77091）。
        // 直接查 "assistant" 会命中 17847（无空格），与模板不一致会让 TTS 丢失文本条件。
        text_assistant_id_ = tokenizer_->token_id("assistant");
        if (text_assistant_id_ < 0) text_assistant_id_ = tokenizer_->token_id(" assistant");
        if (text_assistant_id_ < 0) text_assistant_id_ = 77091;
        text_newline_id_ = tokenizer_->token_id("\xC4\x8A");  // "Ċ"
        if (text_newline_id_ < 0) text_newline_id_ = tokenizer_->token_id("\n");
        if (text_newline_id_ < 0) text_newline_id_ = 198;

        TTS_LOG( "  Text tokenizer loaded: vocab_size=%d (%lld ms)\n",
                (int)tokenizer_->vocab_size(),
                (long long)(get_time_ms() - t_tokenizer_start));

    }
    log_memory_usage("load/after-tokenizer");
    
    // Speaker encoder is loaded lazily on first voice cloning request.
    TTS_LOG( "  Speaker encoder: deferred (lazy load)\n");
    
    // Load TTS transformer from TTS model
    int64_t t_transformer_start = get_time_ms();
    if (!transformer_.load_model(tts_model_path)) {
        error_msg_ = "Failed to load TTS transformer: " + transformer_.get_error();
        return false;
    }
    transformer_loaded_ = true;
    TTS_LOG( "  TTS transformer loaded: hidden_size=%d, n_layers=%d (%lld ms)\n",
            transformer_.get_config().hidden_size, transformer_.get_config().n_layers,
            (long long)(get_time_ms() - t_transformer_start));
    log_memory_usage("load/after-transformer");
    
    if (!low_mem_mode_) {
        // Load vocoder (audio decoder) from tokenizer model
        TTS_LOG( "Loading vocoder from %s...\n", tokenizer_model_path.c_str());
        int64_t t_decoder_start = get_time_ms();
        if (!audio_decoder_.load_model(tokenizer_model_path)) {
            error_msg_ = "Failed to load vocoder: " + audio_decoder_.get_error();
            return false;
        }
        decoder_loaded_ = true;
        TTS_LOG( "  Vocoder loaded: sample_rate=%d, n_codebooks=%d (%lld ms)\n",
                audio_decoder_.get_config().sample_rate, audio_decoder_.get_config().n_codebooks,
                (long long)(get_time_ms() - t_decoder_start));
        log_memory_usage("load/after-vocoder");
    } else {
        TTS_LOG( "  Vocoder: deferred (lazy load)\n");
    }
    
    models_loaded_ = true;
    
    int64_t t_end = get_time_ms();
    TTS_LOG( "All models loaded in %lld ms\n", (long long)(t_end - t_start));
    log_memory_usage("load/end");
    
    return true;
}

std::vector<int32_t> Qwen3TTS::encode_for_tts(const std::string & text) const {
    std::vector<int32_t> tokens;
    if (!tokenizer_) {
        return tokens;
    }
    tokens.push_back(text_bos_id_);
    tokens.push_back(text_assistant_id_);
    tokens.push_back(text_newline_id_);
    // BpeTokenizer::encode 会先清空输出容器，必须先编码到临时 vector 再追加，
    // 否则前导的 <|im_start|>assistant\n 会被抹掉，文本条件整体错位。
    std::vector<int32_t> body;
    tokenizer_->encode(text, &body, true);
    tokens.insert(tokens.end(), body.begin(), body.end());
    tokens.push_back(text_eos_id_);
    tokens.push_back(text_newline_id_);
    tokens.push_back(text_bos_id_);
    tokens.push_back(text_assistant_id_);
    tokens.push_back(text_newline_id_);
    return tokens;
}

std::vector<int32_t> Qwen3TTS::encode_for_instruct(const std::string & instruct) const {
    std::vector<int32_t> tokens;
    if (!tokenizer_) {
        return tokens;
    }
    tokens.push_back(text_bos_id_);
    std::vector<int32_t> user;
    tokenizer_->encode("user", &user, true);
    tokens.insert(tokens.end(), user.begin(), user.end());
    tokens.push_back(text_newline_id_);
    std::vector<int32_t> body;
    tokenizer_->encode(instruct, &body, true);
    tokens.insert(tokens.end(), body.begin(), body.end());
    tokens.push_back(text_eos_id_);
    tokens.push_back(text_newline_id_);

    // 诊断：确认 instruct 正文确实编码出了 token（body 为空会把 instruct 段退化成纯 header，
    // 使任意 instruct 产出完全相同的音频）。
    TTS_LOG("[tts.instruct] chars=%zu body=%zu total=%zu ids:", instruct.size(), body.size(), tokens.size());
    for (size_t i = 0; i < tokens.size() && i < 12; ++i) {
        TTS_LOG(" %d", tokens[i]);
    }
    TTS_LOG("\n");
    return tokens;
}

tts_result Qwen3TTS::synthesize(const std::string & text,
                                 const tts_params & params) {
    tts_result result;
    
    if (!models_loaded_) {
        result.error_msg = "Models not loaded";
        return result;
    }
    
    // For basic synthesis without voice cloning, we use a zero speaker embedding
    // This will use the model's default voice characteristics
    std::vector<float> zero_embedding(transformer_.get_config().hidden_size, 0.0f);
    
    return synthesize_internal(text, zero_embedding.data(), params, result);
}

tts_result Qwen3TTS::synthesize_voice_design(const std::string & text,
                                              const std::string & instruct,
                                              const tts_params & params) {
    tts_result result;

    if (instruct.empty()) {
        result.error_msg = "Voice design requires a non-empty instruct";
        return result;
    }
    if (text.empty()) {
        result.error_msg = "Text is empty";
        return result;
    }
    if (!models_loaded_) {
        result.error_msg = "Models not loaded";
        return result;
    }

    // 语音设计模式没有参考音频：说话人嵌入位置留空（官方 generate_voice_design）
    return synthesize_internal(text, nullptr, params, result, instruct);
}

tts_result Qwen3TTS::synthesize_with_voice(const std::string & text,
                                            const std::string & reference_audio,
                                            const tts_params & params) {
    tts_result result;
    
    std::vector<float> ref_samples;
    int ref_sample_rate;
    if (!load_audio_file(reference_audio, ref_samples, ref_sample_rate)) {
        result.error_msg = "Failed to load reference audio: " + reference_audio;
        return result;
    }
    if (ref_samples.empty() || ref_sample_rate <= 0) {
        result.error_msg = "Invalid reference audio (empty samples or zero sample rate)";
        return result;
    }
    
    const int target_rate = 24000;
    if (ref_sample_rate != target_rate) {
        TTS_LOG( "Resampling audio from %d Hz to %d Hz...\n", ref_sample_rate, target_rate);
        std::vector<float> resampled;
        resample_linear(ref_samples.data(), (int)ref_samples.size(), ref_sample_rate, resampled, target_rate);
        ref_samples = std::move(resampled);
    }
    
    return synthesize_with_voice(text, ref_samples.data(), (int32_t)ref_samples.size(), params);
}

tts_result Qwen3TTS::synthesize_with_voice(const std::string & text,
                                            const float * ref_samples, int32_t n_ref_samples,
                                            const tts_params & params) {
    tts_result result;
    
    if (!models_loaded_) {
        result.error_msg = "Models not loaded";
        return result;
    }

    if (!encoder_loaded_) {
        if (tts_model_path_.empty()) {
            result.error_msg = "Internal error: missing TTS model path for lazy encoder load";
            return result;
        }
        int64_t t_encoder_load_start = get_time_ms();
        if (!audio_encoder_.load_model(tts_model_path_)) {
            result.error_msg = "Failed to load speaker encoder: " + audio_encoder_.get_error();
            return result;
        }
        encoder_loaded_ = true;
        if (params.print_timing) {
            TTS_LOG( "  Speaker encoder lazy-loaded in %lld ms\n",
                    (long long)(get_time_ms() - t_encoder_load_start));
            log_memory_usage("voice/after-encoder-load");
        }
    }
    
    int64_t t_encode_start = get_time_ms();
    std::vector<float> speaker_embedding;
    
    if (!audio_encoder_.encode(ref_samples, n_ref_samples, speaker_embedding)) {
        result.error_msg = "Failed to extract speaker embedding: " + audio_encoder_.get_error();
        return result;
    }
    result.t_encode_ms = get_time_ms() - t_encode_start;
    
    // talker 按 hidden_size 个 float 读取说话人向量，维度不符会越界读到别的内存。
    const int32_t hidden_size = transformer_.get_config().hidden_size;
    if ((int32_t)speaker_embedding.size() != hidden_size) {
        result.error_msg = "Speaker embedding size mismatch: encoder=" +
                           std::to_string(speaker_embedding.size()) +
                           ", talker=" + std::to_string(hidden_size);
        return result;
    }
    
    if (params.print_progress) {
        TTS_LOG( "Speaker embedding extracted: %zu floats\n", speaker_embedding.size());
    }
    
    return synthesize_internal(text, speaker_embedding.data(), params, result);
}

bool Qwen3TTS::extract_speaker_embedding(const float * ref_samples, int32_t n_ref_samples,
                                          std::vector<float> & embedding,
                                          const tts_params & params) {
    if (!models_loaded_) {
        error_msg_ = "Models not loaded";
        return false;
    }

    if (!encoder_loaded_) {
        if (tts_model_path_.empty()) {
            error_msg_ = "Internal error: missing TTS model path for lazy encoder load";
            return false;
        }
        int64_t t_encoder_load_start = get_time_ms();
        if (!audio_encoder_.load_model(tts_model_path_)) {
            error_msg_ = "Failed to load speaker encoder: " + audio_encoder_.get_error();
            return false;
        }
        encoder_loaded_ = true;
        if (params.print_timing) {
            TTS_LOG( "  Speaker encoder lazy-loaded in %lld ms\n",
                    (long long)(get_time_ms() - t_encoder_load_start));
        }
    }

    if (!audio_encoder_.encode(ref_samples, n_ref_samples, embedding)) {
        error_msg_ = "Failed to extract speaker embedding: " + audio_encoder_.get_error();
        return false;
    }

    return true;
}

tts_result Qwen3TTS::synthesize_with_embedding(const std::string & text,
                                                const float * embedding, int32_t embedding_size,
                                                const tts_params & params) {
    tts_result result;

    if (!models_loaded_) {
        result.error_msg = "Models not loaded";
        return result;
    }

    if (embedding == nullptr || embedding_size <= 0) {
        result.error_msg = "Invalid speaker embedding";
        return result;
    }

    // 外部传入（例如磁盘缓存）的向量维度必须与 talker 的 hidden_size 一致，否则 memcpy 越界。
    const int32_t hidden_size = transformer_.get_config().hidden_size;
    if (embedding_size != hidden_size) {
        result.error_msg = "Speaker embedding size mismatch: provided=" +
                           std::to_string(embedding_size) +
                           ", talker=" + std::to_string(hidden_size);
        return result;
    }

    return synthesize_internal(text, embedding, params, result);
}

tts_result Qwen3TTS::synthesize_external_text(const float* condition, int32_t n_body,
                                               const float* speaker_embedding,
                                               int32_t speaker_embedding_size,
                                               const tts_params& params) {
    tts_result result;
    if (!models_loaded_) {
        result.error_msg = "Models not loaded";
        return result;
    }
    if (condition == nullptr || n_body <= 0) {
        result.error_msg = "External text condition is empty";
        return result;
    }
    const int32_t hidden_size = transformer_.get_config().hidden_size;
    if (speaker_embedding != nullptr && speaker_embedding_size != hidden_size) {
        result.error_msg = "Speaker embedding size mismatch: provided=" +
                           std::to_string(speaker_embedding_size) +
                           ", talker=" + std::to_string(hidden_size);
        return result;
    }
    TTSTransformer::ExternalTextCondition external;
    external.values = condition;
    external.n_tokens = n_body;
    external.dim = transformer_.get_config().text_embd_dim;
    return synthesize_internal("", speaker_embedding, params, result, "", &external);
}

tts_result Qwen3TTS::synthesize_internal(const std::string & text,
                                          const float * speaker_embedding,
                                          const tts_params & params,
                                          tts_result & result,
                                          const std::string & instruct,
                                          const TTSTransformer::ExternalTextCondition* external_text) {
    int64_t t_total_start = get_time_ms();
    auto sample_memory = [&](const char * stage) {
        process_memory_snapshot mem;
        if (!get_process_memory_snapshot(mem)) {
            return;
        }
        if (result.mem_rss_start_bytes == 0) {
            result.mem_rss_start_bytes = mem.rss_bytes;
            result.mem_phys_start_bytes = mem.phys_footprint_bytes;
        }
        result.mem_rss_end_bytes = mem.rss_bytes;
        result.mem_phys_end_bytes = mem.phys_footprint_bytes;
        if (mem.rss_bytes > result.mem_rss_peak_bytes) {
            result.mem_rss_peak_bytes = mem.rss_bytes;
        }
        if (mem.phys_footprint_bytes > result.mem_phys_peak_bytes) {
            result.mem_phys_peak_bytes = mem.phys_footprint_bytes;
        }
        if (params.print_timing) {
            TTS_LOG( "  [mem] %-24s rss=%s  phys=%s\n",
                    stage,
                    format_bytes(mem.rss_bytes).c_str(),
                    format_bytes(mem.phys_footprint_bytes).c_str());
        }
    };
    sample_memory("synth/start");
    
    // Step 2: 普通文本走 TTS 自有 tokenizer；外部 hidden 只构造格式骨架，
    // 不对 Qwen3.5 回复 detokenize，也不把主干 token ID 送入 TTS 词表。
    int64_t t_tokenize_start = get_time_ms();
    std::vector<int32_t> text_tokens;
    if (external_text != nullptr) {
        const int32_t n_body = external_text->n_tokens;
        if (n_body <= 0 || external_text->values == nullptr ||
            external_text->dim != transformer_.get_config().text_embd_dim) {
            result.error_msg = "Invalid external hidden body or width";
            return result;
        }
        text_tokens.reserve(static_cast<size_t>(n_body) + 8);
        const int32_t header[3] = {text_bos_id_, text_assistant_id_, text_newline_id_};
        const int32_t tail[5] = {text_eos_id_, text_newline_id_,
                                 text_bos_id_, text_assistant_id_, text_newline_id_};
        text_tokens.insert(text_tokens.end(), header, header + 3);
        text_tokens.insert(text_tokens.end(), static_cast<size_t>(n_body), text_eos_id_);
        text_tokens.insert(text_tokens.end(), tail, tail + 5);
    } else {
        text_tokens = encode_for_tts(text);
    }
    result.t_tokenize_ms = get_time_ms() - t_tokenize_start;
    sample_memory("synth/after-tokenize");
    
    if (text_tokens.empty()) {
        result.error_msg = "Failed to tokenize text";
        return result;
    }
    
    if (params.print_progress) {
        TTS_LOG( "Text tokenized: %zu tokens\n", text_tokens.size());
        TTS_LOG( "  Tokens: ");
        for (size_t i = 0; i < std::min(text_tokens.size(), (size_t)10); ++i) {
            TTS_LOG( "%d ", text_tokens[i]);
        }
        if (text_tokens.size() > 10) TTS_LOG( "...");
        TTS_LOG( "\n");
    }
    
    // Step 3: Generate speech codes using TTS transformer
    int64_t t_generate_start = get_time_ms();
    if (!transformer_loaded_) {
        int64_t t_reload_start = get_time_ms();
        if (!transformer_.load_model(tts_model_path_)) {
            result.error_msg = "Failed to reload TTS transformer: " + transformer_.get_error();
            return result;
        }
        transformer_loaded_ = true;
        if (params.print_timing) {
            TTS_LOG( "  Transformer reloaded in %lld ms\n",
                    (long long)(get_time_ms() - t_reload_start));
            sample_memory("synth/after-transformer-reload");
        }
    }
    transformer_.clear_kv_cache();
    
    std::vector<int32_t> speech_codes;
    if (external_text != nullptr && !instruct.empty()) {
        result.error_msg = "External hidden body cannot be combined with text instruct";
        return result;
    }
    if (!instruct.empty()) {
        // 语音设计：instruct 以 user 轮次前置，说话人嵌入留空。
        // 没有参考音频可推导语速，按音节数给时长先验：
        // 一个汉字算一个音节，三个 ASCII 字母约一个音节，25 帧/秒下取 7 帧/音节。
        // 旧公式按字节数估算，英文短词（"deep。"=6 字节）会落到下限 8 帧=0.32s，
        // eos 偏置从 0.32s 就开始累加，模型说到一半就被顶出句末，听感是"话没说完"。
        auto count_syllables = [](const std::string & s) {
            int han = 0, alpha = 0;
            for (size_t i = 0; i < s.size();) {
                unsigned char c = (unsigned char)s[i];
                if (c < 0x80) {
                    if ((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')) alpha++;
                    i++;
                } else if ((c & 0xF0) == 0xE0) { han++; i += 3; }
                else if ((c & 0xF8) == 0xF0) { han++; i += 4; }
                else i++;
            }
            return han + (alpha + 2) / 3;
        };
        const int32_t n_syllables = count_syllables(text);
        // 实测这个模型在语音设计模式下的语速约 0.55 s/音节（1.26 s 说"鲸鲸～"两拍），
        // 25 帧/秒下取 14 帧/音节，并把下限抬到 20 帧（0.8 s）：低于这个长度时
        // 模型不是在"说完"后收尾，而是把短词拖长或说半截。
        const int32_t target_frames = std::max<int32_t>(20, n_syllables * 14);
        std::vector<int32_t> instruct_tokens = encode_for_instruct(instruct);
        if (instruct_tokens.empty()) {
            result.error_msg = "Failed to tokenize instruct";
            return result;
        }
        if (!transformer_.generate(text_tokens.data(), (int32_t)text_tokens.size(),
                                   nullptr, params.max_audio_tokens, speech_codes,
                                   params.language_id, params.repetition_penalty,
                                   params.temperature, params.top_k,
                                   instruct_tokens.data(), (int32_t)instruct_tokens.size(),
                                   0.0f, target_frames)) {
            result.error_msg = "Failed to generate speech codes: " + transformer_.get_error();
            return result;
        }
    } else if (!transformer_.generate(text_tokens.data(), (int32_t)text_tokens.size(),
                               speaker_embedding, params.max_audio_tokens, speech_codes,
                               params.language_id, params.repetition_penalty,
                               params.temperature, params.top_k,
                               nullptr, 0, 0.0f, 0, external_text)) {
        result.error_msg = "Failed to generate speech codes: " + transformer_.get_error();
        return result;
    }
    result.t_generate_ms = get_time_ms() - t_generate_start;
    sample_memory("synth/after-generate");
    
    int n_codebooks = transformer_.get_config().n_codebooks;
    int n_frames = (int)speech_codes.size() / n_codebooks;
    result.n_codec_frames = n_frames;
    result.stop_reason = transformer_.last_stop_reason();

    if (params.print_progress) {
        TTS_LOG( "Speech codes generated: %d frames x %d codebooks\n", n_frames, n_codebooks);
    }
    
    if (n_frames == 0) {
        result.error_msg = "No speech codes generated";
        return result;
    }

    if (low_mem_mode_) {
        transformer_.unload_model();
        transformer_loaded_ = false;
        sample_memory("synth/after-transformer-unload");
    }
    
    // Step 4: Decode speech codes to waveform using vocoder
    int64_t t_decode_start = get_time_ms();
    if (!decoder_loaded_) {
        int64_t t_decoder_load_start = get_time_ms();
        if (decoder_model_path_.empty()) {
            result.error_msg = "Internal error: missing vocoder model path";
            return result;
        }
        if (!audio_decoder_.load_model(decoder_model_path_)) {
            result.error_msg = "Failed to load vocoder: " + audio_decoder_.get_error();
            return result;
        }
        decoder_loaded_ = true;
        if (params.print_timing) {
            TTS_LOG( "  Vocoder lazy-loaded in %lld ms\n",
                    (long long)(get_time_ms() - t_decoder_load_start));
            sample_memory("synth/after-vocoder-load");
        }
    }
    
    if (!audio_decoder_.decode(speech_codes.data(), n_frames, result.audio)) {
        result.error_msg = "Failed to decode speech codes: " + audio_decoder_.get_error();
        return result;
    }
    result.t_decode_ms = get_time_ms() - t_decode_start;
    sample_memory("synth/after-decode");

    if (low_mem_mode_) {
        audio_decoder_.unload_model();
        decoder_loaded_ = false;
        sample_memory("synth/after-vocoder-unload");
    }
    
    result.sample_rate = audio_decoder_.get_config().sample_rate;
    result.success = true;
    result.t_total_ms = get_time_ms() - t_total_start;
    sample_memory("synth/end");
    
    if (params.print_timing) {
        const double audio_sec = result.sample_rate > 0
            ? (double) result.audio.size() / (double) result.sample_rate : 0.0;
        const double wall_sec = (double) result.t_total_ms / 1000.0;
        const double realtime_factor = audio_sec > 0.0 ? wall_sec / audio_sec : 0.0;
        const double x_realtime = wall_sec > 0.0 ? audio_sec / wall_sec : 0.0;
        TTS_LOG( "\nTiming:\n");
        TTS_LOG( "  Tokenization:    %lld ms\n", (long long)result.t_tokenize_ms);
        TTS_LOG( "  Speaker encode:  %lld ms\n", (long long)result.t_encode_ms);
        TTS_LOG( "  Code generation: %lld ms\n", (long long)result.t_generate_ms);
        TTS_LOG( "  Vocoder decode:  %lld ms\n", (long long)result.t_decode_ms);
        TTS_LOG( "  Total:           %lld ms\n", (long long)result.t_total_ms);
        TTS_LOG( "  Audio duration:  %.2f s\n", audio_sec);
        TTS_LOG( "  Throughput:      %.2fx realtime (RTF=%.3f)\n", x_realtime, realtime_factor);
        TTS_LOG( "\nMemory:\n");
        TTS_LOG( "  RSS start/end:   %s -> %s\n",
                format_bytes(result.mem_rss_start_bytes).c_str(),
                format_bytes(result.mem_rss_end_bytes).c_str());
        TTS_LOG( "  RSS peak:        %s\n",
                format_bytes(result.mem_rss_peak_bytes).c_str());
        TTS_LOG( "  Phys start/end:  %s -> %s\n",
                format_bytes(result.mem_phys_start_bytes).c_str(),
                format_bytes(result.mem_phys_end_bytes).c_str());
        TTS_LOG( "  Phys peak:       %s\n",
                format_bytes(result.mem_phys_peak_bytes).c_str());
    }
    
    return result;
}

void Qwen3TTS::set_progress_callback(tts_progress_callback_t callback) {
    progress_callback_ = callback;
}

bool Qwen3TTS::synthesize_streaming(const std::string & text,
                                     const std::string & reference_audio,
                                     const tts_params & params,
                                     tts_stream_callback_t callback,
                                     int32_t chunk_frames) {
    if (!models_loaded_) {
        error_msg_ = "Models not loaded";
        return false;
    }

    if (chunk_frames <= 0) {
        chunk_frames = 50;
    }

    // Load encoder lazily
    if (!encoder_loaded_) {
        if (tts_model_path_.empty()) {
            error_msg_ = "Internal error: missing TTS model path for lazy encoder load";
            return false;
        }
        if (!audio_encoder_.load_model(tts_model_path_)) {
            error_msg_ = "Failed to load speaker encoder: " + audio_encoder_.get_error();
            return false;
        }
        encoder_loaded_ = true;
    }

    // Extract speaker embedding
    std::vector<float> ref_samples;
    int ref_sample_rate;
    if (!load_audio_file(reference_audio, ref_samples, ref_sample_rate)) {
        error_msg_ = "Failed to load reference audio: " + reference_audio;
        return false;
    }

    const int target_rate = 24000;
    if (ref_sample_rate != target_rate) {
        std::vector<float> resampled;
        resample_linear(ref_samples.data(), (int)ref_samples.size(), ref_sample_rate, resampled, target_rate);
        ref_samples = std::move(resampled);
    }

    std::vector<float> speaker_embedding;
    if (!audio_encoder_.encode(ref_samples.data(), (int32_t)ref_samples.size(), speaker_embedding)) {
        error_msg_ = "Failed to extract speaker embedding: " + audio_encoder_.get_error();
        return false;
    }

    // Ensure decoder is loaded
    if (!decoder_loaded_) {
        if (decoder_model_path_.empty()) {
            error_msg_ = "Internal error: missing vocoder model path";
            return false;
        }
        if (!audio_decoder_.load_model(decoder_model_path_)) {
            error_msg_ = "Failed to load vocoder: " + audio_decoder_.get_error();
            return false;
        }
        decoder_loaded_ = true;
    }

    transformer_.clear_kv_cache();

    // Tokenize
    std::vector<int32_t> text_tokens = encode_for_tts(text);
    if (text_tokens.empty()) {
        error_msg_ = "Failed to tokenize text";
        return false;
    }

    // Streaming frame buffer
    const int n_codebooks = transformer_.get_config().n_codebooks;
    std::vector<int32_t> frame_buffer;
    frame_buffer.reserve(chunk_frames * n_codebooks);
    int32_t total_frames_decoded = 0;
    bool aborted = false;

    auto frame_cb = [&](const int32_t* codes, int32_t /*frame_idx*/) -> bool {
        for (int cb = 0; cb < n_codebooks; ++cb) {
            frame_buffer.push_back(codes[cb]);
        }

        // Check if we have enough frames to decode a chunk
        int frames_in_buf = (int)frame_buffer.size() / n_codebooks;
        if (frames_in_buf >= chunk_frames) {
            // Decode accumulated frames
            int frames_to_decode = frames_in_buf;
            std::vector<float> pcm_chunk;
            if (!audio_decoder_.decode(frame_buffer.data(), frames_to_decode, pcm_chunk)) {
                error_msg_ = "Failed to decode speech chunk: " + audio_decoder_.get_error();
                aborted = true;
                return false;
            }

            // Send PCM chunk via callback
            if (!callback(pcm_chunk.data(), (int32_t)pcm_chunk.size(),
                          audio_decoder_.get_config().sample_rate, false)) {
                aborted = true;
                return false;
            }

            total_frames_decoded += frames_to_decode;
            frame_buffer.clear();
        }
        return true;
    };

    // Run streaming generation
    bool ok = transformer_.generate_streaming(
        text_tokens.data(), (int32_t)text_tokens.size(),
        speaker_embedding.data(), params.max_audio_tokens,
        frame_cb, params.language_id, params.repetition_penalty,
        params.temperature, params.top_k);

    if (!ok && !aborted) {
        error_msg_ = "Failed to generate speech codes: " + transformer_.get_error();
        return false;
    }

    // Decode remaining frames (final chunk)
    if (!aborted && !frame_buffer.empty()) {
        int frames_remaining = (int)frame_buffer.size() / n_codebooks;
        std::vector<float> final_pcm;
        if (!audio_decoder_.decode(frame_buffer.data(), frames_remaining, final_pcm)) {
            error_msg_ = "Failed to decode final chunk: " + audio_decoder_.get_error();
            return false;
        }

        if (!callback(final_pcm.data(), (int32_t)final_pcm.size(),
                      audio_decoder_.get_config().sample_rate, true)) {
            return false;
        }
    } else if (!aborted) {
        // Signal completion even if no remaining frames
        float dummy = 0.0f;
        callback(&dummy, 0, audio_decoder_.get_config().sample_rate, true);
    }

    return !aborted;
}

bool Qwen3TTS::synthesize_streaming_with_embedding(const std::string & text,
                                                    const float * embedding,
                                                    int32_t embedding_size,
                                                    const tts_params & params,
                                                    tts_stream_callback_t callback,
                                                    int32_t chunk_frames) {
    if (!models_loaded_) {
        error_msg_ = "Models not loaded";
        return false;
    }

    if (!embedding || embedding_size <= 0) {
        error_msg_ = "Invalid speaker embedding";
        return false;
    }

    if (chunk_frames <= 0) {
        chunk_frames = 50;
    }

    // Ensure decoder is loaded
    if (!decoder_loaded_) {
        if (decoder_model_path_.empty()) {
            error_msg_ = "Internal error: missing vocoder model path";
            return false;
        }
        if (!audio_decoder_.load_model(decoder_model_path_)) {
            error_msg_ = "Failed to load vocoder: " + audio_decoder_.get_error();
            return false;
        }
        decoder_loaded_ = true;
    }

    transformer_.clear_kv_cache();

    // Tokenize
    std::vector<int32_t> text_tokens = encode_for_tts(text);
    if (text_tokens.empty()) {
        error_msg_ = "Failed to tokenize text";
        return false;
    }

    // Streaming frame buffer
    const int n_codebooks = transformer_.get_config().n_codebooks;
    std::vector<int32_t> frame_buffer;
    frame_buffer.reserve(chunk_frames * n_codebooks);
    int32_t total_frames_decoded = 0;
    bool aborted = false;

    auto frame_cb = [&](const int32_t* codes, int32_t /*frame_idx*/) -> bool {
        for (int cb = 0; cb < n_codebooks; ++cb) {
            frame_buffer.push_back(codes[cb]);
        }

        // Check if we have enough frames to decode a chunk
        int frames_in_buf = (int)frame_buffer.size() / n_codebooks;
        if (frames_in_buf >= chunk_frames) {
            // Decode accumulated frames
            int frames_to_decode = frames_in_buf;
            std::vector<float> pcm_chunk;
            if (!audio_decoder_.decode(frame_buffer.data(), frames_to_decode, pcm_chunk)) {
                error_msg_ = "Failed to decode speech chunk: " + audio_decoder_.get_error();
                aborted = true;
                return false;
            }

            // Send PCM chunk via callback
            if (!callback(pcm_chunk.data(), (int32_t)pcm_chunk.size(),
                          audio_decoder_.get_config().sample_rate, false)) {
                aborted = true;
                return false;
            }

            total_frames_decoded += frames_to_decode;
            frame_buffer.clear();
        }
        return true;
    };

    // Run streaming generation with pre-computed embedding
    bool ok = transformer_.generate_streaming(
        text_tokens.data(), (int32_t)text_tokens.size(),
        const_cast<float*>(embedding), params.max_audio_tokens,
        frame_cb, params.language_id, params.repetition_penalty,
        params.temperature, params.top_k);

    if (!ok && !aborted) {
        error_msg_ = "Failed to generate speech codes: " + transformer_.get_error();
        return false;
    }

    // Decode remaining frames (final chunk)
    if (!aborted && !frame_buffer.empty()) {
        int frames_remaining = (int)frame_buffer.size() / n_codebooks;
        std::vector<float> final_pcm;
        if (!audio_decoder_.decode(frame_buffer.data(), frames_remaining, final_pcm)) {
            error_msg_ = "Failed to decode final chunk: " + audio_decoder_.get_error();
            return false;
        }

        if (!callback(final_pcm.data(), (int32_t)final_pcm.size(),
                      audio_decoder_.get_config().sample_rate, true)) {
            return false;
        }
    } else if (!aborted) {
        // Signal completion even if no remaining frames
        float dummy = 0.0f;
        callback(&dummy, 0, audio_decoder_.get_config().sample_rate, true);
    }

    return !aborted;
}

// WAV in-memory loading (16-bit/32-bit PCM or 32-bit float)
bool load_audio_memory(const uint8_t * data, size_t size,
                       std::vector<float> & samples, int & sample_rate) {
    if (!data || size < 12) {
        TTS_LOG("ERROR: Invalid WAV buffer\n");
        return false;
    }
    if (std::memcmp(data, "RIFF", 4) != 0 || std::memcmp(data + 8, "WAVE", 4) != 0) {
        TTS_LOG("ERROR: Not a RIFF/WAVE buffer\n");
        return false;
    }

    uint16_t audio_format = 0;
    uint16_t num_channels = 0;
    uint32_t sr = 0;
    uint16_t bits_per_sample = 0;

    size_t off = 12;
    while (off + 8 <= size) {
        char chunk_id[4];
        uint32_t chunk_size = 0;
        std::memcpy(chunk_id, data + off, 4);
        std::memcpy(&chunk_size, data + off + 4, 4);
        size_t body = off + 8;
        if (body + chunk_size > size) {
            chunk_size = (uint32_t)(size - body);
        }

        if (std::memcmp(chunk_id, "fmt ", 4) == 0) {
            if (chunk_size < 16) break;
            std::memcpy(&audio_format, data + body, 2);
            std::memcpy(&num_channels, data + body + 2, 2);
            std::memcpy(&sr, data + body + 4, 4);
            std::memcpy(&bits_per_sample, data + body + 14, 2);
        } else if (std::memcmp(chunk_id, "data", 4) == 0) {
            // data 在 fmt 之前、或 fmt 里采样率为 0 时，采样率仍为 0；
            // 继续往下会让重采样除以 0，必须在入口拒绝。
            if (sr == 0) {
                TTS_LOG("ERROR: WAV sample rate unavailable (fmt chunk missing or invalid)\n");
                return false;
            }
            sample_rate = (int)sr;
            if (num_channels == 0) {
                TTS_LOG("ERROR: Invalid channel count\n");
                return false;
            }

            if (audio_format == 1 && bits_per_sample == 16) {
                int n_samples = (int)(chunk_size / (2 * num_channels));
                samples.resize(n_samples);
                std::vector<int16_t> raw((size_t)n_samples * num_channels);
                std::memcpy(raw.data(), data + body, raw.size() * sizeof(int16_t));
                for (int i = 0; i < n_samples; ++i) {
                    float sum = 0.0f;
                    for (int c = 0; c < num_channels; ++c) {
                        sum += raw[(size_t)i * num_channels + c] / 32768.0f;
                    }
                    samples[i] = sum / num_channels;
                }
            } else if (audio_format == 1 && bits_per_sample == 32) {
                int n_samples = (int)(chunk_size / (4 * num_channels));
                samples.resize(n_samples);
                std::vector<int32_t> raw((size_t)n_samples * num_channels);
                std::memcpy(raw.data(), data + body, raw.size() * sizeof(int32_t));
                for (int i = 0; i < n_samples; ++i) {
                    float sum = 0.0f;
                    for (int c = 0; c < num_channels; ++c) {
                        sum += raw[(size_t)i * num_channels + c] / 2147483648.0f;
                    }
                    samples[i] = sum / num_channels;
                }
            } else if (audio_format == 3 && bits_per_sample == 32) {
                int n_samples = (int)(chunk_size / (4 * num_channels));
                samples.resize(n_samples);
                std::vector<float> raw((size_t)n_samples * num_channels);
                std::memcpy(raw.data(), data + body, raw.size() * sizeof(float));
                for (int i = 0; i < n_samples; ++i) {
                    float sum = 0.0f;
                    for (int c = 0; c < num_channels; ++c) {
                        sum += raw[(size_t)i * num_channels + c];
                    }
                    samples[i] = sum / num_channels;
                }
            } else {
                TTS_LOG("ERROR: Unsupported audio format=%d bits=%d\n",
                        audio_format, bits_per_sample);
                return false;
            }
            return true;
        }

        off = body + chunk_size + (chunk_size & 1u);
    }

    TTS_LOG("ERROR: No data chunk found\n");
    return false;
}

// WAV file loading (reads the file into memory, then decodes without touching disk again)
bool load_audio_file(const std::string & path, std::vector<float> & samples, 
                     int & sample_rate) {
    FILE * f = fopen(path.c_str(), "rb");
    if (!f) {
        TTS_LOG( "ERROR: Cannot open WAV file: %s\n", path.c_str());
        return false;
    }
    if (fseek(f, 0, SEEK_END) != 0) {
        fclose(f);
        return false;
    }
    long file_size = ftell(f);
    if (file_size <= 0) {
        fclose(f);
        return false;
    }
    rewind(f);
    std::vector<uint8_t> buffer((size_t)file_size);
    size_t read = fread(buffer.data(), 1, buffer.size(), f);
    fclose(f);
    if (read != buffer.size()) {
        TTS_LOG( "ERROR: Failed to read WAV file: %s\n", path.c_str());
        return false;
    }
    return load_audio_memory(buffer.data(), buffer.size(), samples, sample_rate);
}

// WAV file saving (16-bit PCM at specified sample rate)
bool save_audio_file(const std::string & path, const std::vector<float> & samples,
                     int sample_rate) {
    FILE * f = fopen(path.c_str(), "wb");
    if (!f) {
        TTS_LOG( "ERROR: Cannot create WAV file: %s\n", path.c_str());
        return false;
    }
    
    // WAV header parameters
    uint16_t num_channels = 1;
    uint16_t bits_per_sample = 16;
    uint32_t byte_rate = sample_rate * num_channels * bits_per_sample / 8;
    uint16_t block_align = num_channels * bits_per_sample / 8;
    uint32_t data_size = samples.size() * block_align;
    uint32_t file_size = 36 + data_size;
    
    // Write RIFF header
    fwrite("RIFF", 1, 4, f);
    fwrite(&file_size, 4, 1, f);
    fwrite("WAVE", 1, 4, f);
    
    // Write fmt chunk
    fwrite("fmt ", 1, 4, f);
    uint32_t fmt_size = 16;
    fwrite(&fmt_size, 4, 1, f);
    uint16_t audio_format = 1;  // PCM
    fwrite(&audio_format, 2, 1, f);
    fwrite(&num_channels, 2, 1, f);
    uint32_t sr = sample_rate;
    fwrite(&sr, 4, 1, f);
    fwrite(&byte_rate, 4, 1, f);
    fwrite(&block_align, 2, 1, f);
    fwrite(&bits_per_sample, 2, 1, f);
    
    // Write data chunk
    fwrite("data", 1, 4, f);
    fwrite(&data_size, 4, 1, f);
    
    // Convert float samples to 16-bit PCM and write
    for (size_t i = 0; i < samples.size(); ++i) {
        // Clamp to [-1, 1] and convert to int16
        float sample = samples[i];
        if (sample > 1.0f) sample = 1.0f;
        if (sample < -1.0f) sample = -1.0f;
        int16_t pcm_sample = (int16_t)(sample * 32767.0f);
        fwrite(&pcm_sample, 2, 1, f);
    }
    
    fclose(f);
    return true;
}

} // namespace qwen3_tts
