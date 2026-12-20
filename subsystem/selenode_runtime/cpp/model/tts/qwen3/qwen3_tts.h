#pragma once

#include "model/bpe_tokenizer.h"
#include "foundation/cpu_threads.h"
#include "tts_transformer.h"
#include "audio_tokenizer_encoder.h"
#include "audio_tokenizer_decoder.h"

#include <string>
#include <vector>
#include <functional>
#include <cstdint>
#include <memory>

namespace qwen3_tts {

// TTS generation parameters
struct tts_params {
    // Maximum number of audio tokens to generate
    int32_t max_audio_tokens = 4096;
    
    // Temperature for sampling (0 = greedy)
    float temperature = 0.9f;
    
    // Top-p sampling
    float top_p = 1.0f;
    
    // Top-k sampling (0 = disabled)
    int32_t top_k = 50;
    
    // Number of threads
    int32_t n_threads = selenode::default_cpu_threads();
    
    // Print progress during generation
    bool print_progress = false;
    
    // Print timing information
    bool print_timing = true;
    
    // Repetition penalty for CB0 token generation (HuggingFace style)
    float repetition_penalty = 1.05f;

    // Language ID for codec (2050=en, 2069=ru, 2055=zh, 2058=ja, 2064=ko, 2053=de, 2061=fr, 2054=es)
    int32_t language_id = 2050;

};

// TTS generation result
struct tts_result {
    // Generated audio samples (24kHz, mono)
    std::vector<float> audio;
    
    // Sample rate
    int32_t sample_rate = 24000;
    
    // Success flag
    bool success = false;

    // Codec trajectory and its real termination: eos / max_tokens / length_cap.
    int32_t n_codec_frames = 0;
    std::string stop_reason;

    // Error message if failed
    std::string error_msg;
    
    // Timing info (in milliseconds)
    int64_t t_load_ms = 0;
    int64_t t_tokenize_ms = 0;
    int64_t t_encode_ms = 0;
    int64_t t_generate_ms = 0;
    int64_t t_decode_ms = 0;
    int64_t t_total_ms = 0;

    // Process memory snapshots (bytes)
    uint64_t mem_rss_start_bytes = 0;
    uint64_t mem_rss_end_bytes = 0;
    uint64_t mem_rss_peak_bytes = 0;
    uint64_t mem_phys_start_bytes = 0;
    uint64_t mem_phys_end_bytes = 0;
    uint64_t mem_phys_peak_bytes = 0;
    
};

// Progress callback type
using tts_progress_callback_t = std::function<void(int tokens_generated, int max_tokens)>;

// Streaming callback type
// samples: PCM float32 mono normalized [-1,1]
// n_samples: number of samples in this chunk
// sample_rate: always 24000
// is_final: true if this is the last chunk
// Returns true to continue, false to abort
using tts_stream_callback_t = std::function<bool(const float* samples, int32_t n_samples,
                                                  int32_t sample_rate, bool is_final)>;

// Main TTS class that orchestrates the full pipeline
class Qwen3TTS {
public:
    Qwen3TTS();
    ~Qwen3TTS();
    
    // Load all models from directory
    // model_dir should contain: transformer.gguf, tokenizer.gguf, vocoder.gguf
    // model_file: 显式指定 talker 权重文件名（相对 model_dir）。非空时只尝试该文件，
    //             用于把「克隆(0.6B)」与「语音设计(1.7B VoiceDesign)」拆成独立引擎；
    //             为空时沿用默认候选顺序（0.6B 优先）。
    bool load_models(const std::string & model_dir,
                     const std::string & model_file = std::string());
    
    // Generate speech from text
    // text: input text to synthesize
    // params: generation parameters
    tts_result synthesize(const std::string & text,
                          const tts_params & params = tts_params());
    
    // Generate speech with voice cloning
    // text: input text to synthesize
    // reference_audio: path to reference audio file (WAV, 24kHz)
    // params: generation parameters
    tts_result synthesize_with_voice(const std::string & text,
                                      const std::string & reference_audio,
                                      const tts_params & params = tts_params());
    
    // Generate speech with voice cloning from samples
    // text: input text to synthesize
    // ref_samples: reference audio samples (24kHz, mono, normalized to [-1, 1])
    // n_ref_samples: number of reference samples
    // params: generation parameters
    tts_result synthesize_with_voice(const std::string & text,
                                      const float * ref_samples, int32_t n_ref_samples,
                                      const tts_params & params = tts_params());
    
    // Extract speaker embedding from raw audio samples (for caching)
    // ref_samples: 24kHz mono float32 normalized to [-1, 1]
    // embedding: output vector (resized to hidden_size, typically 1024)
    // Returns true on success
    bool extract_speaker_embedding(const float * ref_samples, int32_t n_ref_samples,
                                   std::vector<float> & embedding,
                                   const tts_params & params = tts_params());

    // Synthesize with pre-computed speaker embedding (skips encoder)
    // embedding: speaker embedding from extract_speaker_embedding()
    // embedding_size: must match hidden_size (typically 1024)
    tts_result synthesize_with_embedding(const std::string & text,
                                          const float * embedding, int32_t embedding_size,
                                          const tts_params & params = tts_params());

    // 语音设计（风格/情感指令）合成：instruct 为自然语言描述，
    // 例如 "Speak in a cheerful, upbeat tone."。
    // 需要 VoiceDesign 权重（说话人嵌入位置留空，instruct 以 user 轮次前置）。
    tts_result synthesize_voice_design(const std::string & text,
                                        const std::string & instruct,
                                        const tts_params & params = tts_params());

    // Synthesize with streaming PCM output via callback
    // text: input text to synthesize
    // reference_audio: path to reference WAV file
    // params: generation parameters
    // callback: invoked for each decoded PCM chunk
    // chunk_frames: accumulate this many frames before callback (0=default ~50 frames ≈ 1s)
    // Returns true on success, false on failure or callback abort
    bool synthesize_streaming(const std::string & text,
                               const std::string & reference_audio,
                               const tts_params & params,
                               tts_stream_callback_t callback,
                               int32_t chunk_frames = 0);

    // Synthesize with streaming PCM output and pre-computed embedding (skips encoder)
    // text: input text to synthesize
    // embedding: speaker embedding from extract_speaker_embedding()
    // embedding_size: must match hidden_size (typically 1024)
    // params: generation parameters
    // callback: invoked for each decoded PCM chunk
    // chunk_frames: accumulate this many frames before callback (0=default ~50 frames ≈ 1s)
    // Returns true on success, false on failure or callback abort
    bool synthesize_streaming_with_embedding(const std::string & text,
                                              const float * embedding,
                                              int32_t embedding_size,
                                              const tts_params & params,
                                              tts_stream_callback_t callback,
                                              int32_t chunk_frames = 0);

    // Set progress callback
    void set_progress_callback(tts_progress_callback_t callback);
    
    // Get error message
    const std::string & get_error() const { return error_msg_; }
    
    // Check if models are loaded
    bool is_loaded() const { return models_loaded_; }

    // 使用已经投影到 text_embd_dim 的外部正文条件合成。condition 为
    // [n_body][text_embd_dim] 行主序，n_body 必须等于主干生成的正文位置数。
    // 角色头与尾部仍由 TTS 自有 tokenizer/embedding 提供。
    tts_result synthesize_external_text(const float* condition, int32_t n_body,
                                        const float* speaker_embedding,
                                        int32_t speaker_embedding_size,
                                        const tts_params& params);

    int32_t text_embedding_dim() const { return transformer_.get_config().text_embd_dim; }

private:
    tts_result synthesize_internal(const std::string & text,
                                   const float * speaker_embedding,
                                   const tts_params & params,
                                   tts_result & result,
                                   const std::string & instruct = "",
                                   const TTSTransformer::ExternalTextCondition* external_text = nullptr);
    
    // <|im_start|>assistant\n{text}<|im_end|>\n<|im_start|>assistant\n
    std::vector<int32_t> encode_for_tts(const std::string & text) const;
    // <|im_start|>user\n{instruct}<|im_end|>\n
    std::vector<int32_t> encode_for_instruct(const std::string & instruct) const;

    std::unique_ptr<selenode::model::BpeTokenizer> tokenizer_;
    int32_t text_bos_id_ = -1;
    int32_t text_eos_id_ = -1;
    int32_t text_newline_id_ = -1;
    int32_t text_assistant_id_ = -1;
    TTSTransformer transformer_;
    AudioTokenizerEncoder audio_encoder_;
    AudioTokenizerDecoder audio_decoder_;
    
    bool models_loaded_ = false;
    bool encoder_loaded_ = false;
    bool transformer_loaded_ = false;
    bool decoder_loaded_ = false;
    bool low_mem_mode_ = false;
    std::string error_msg_;
    std::string tts_model_path_;
    std::string decoder_model_path_;
    tts_progress_callback_t progress_callback_;
    tts_stream_callback_t stream_callback_;
};

// Utility: Load audio from an in-memory WAV buffer (WAV format)
bool load_audio_memory(const uint8_t * data, size_t size,
                       std::vector<float> & samples, int & sample_rate);

// Utility: Load audio file (WAV format)
bool load_audio_file(const std::string & path, std::vector<float> & samples, 
                     int & sample_rate);

// Utility: Save audio file (WAV format)
bool save_audio_file(const std::string & path, const std::vector<float> & samples,
                     int sample_rate);

} // namespace qwen3_tts
