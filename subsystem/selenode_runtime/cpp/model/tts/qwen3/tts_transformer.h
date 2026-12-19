#pragma once

#include "selenode_kernel.h"
#include "selenode_backend.h"
#include "selenode_gguf.h"
#include "coreml_code_predictor.h"

#include <string>
#include <map>
#include <vector>
#include <memory>
#include <random>
#include <functional>
#include <unordered_set>
#ifdef QWEN3_TTS_TIMING
#include <chrono>
#endif

namespace selenode {
class GgufFile;
}

namespace qwen3_tts {

struct TTSHiddenBridgeTestAccess;

#ifdef QWEN3_TTS_TIMING
struct tts_timing {
    // Prefill phase
    double t_prefill_build_ms = 0;      // build_prefill_graph (embedding lookups, text projection)
    double t_prefill_forward_ms = 0;    // forward_prefill total
    double t_prefill_graph_build_ms = 0;  // build_prefill_forward_graph
    double t_prefill_graph_alloc_ms = 0;  // sched_alloc_graph
    double t_prefill_compute_ms = 0;      // sched_graph_compute
    double t_prefill_data_ms = 0;         // tensor_set + tensor_get + reset

    // Talker forward_step totals (accumulated across all frames)
    double t_talker_forward_ms = 0;       // total time in forward_step()
    double t_talker_graph_build_ms = 0;   // build_step_graph
    double t_talker_graph_alloc_ms = 0;   // sched_alloc_graph
    double t_talker_compute_ms = 0;       // sched_graph_compute
    double t_talker_data_ms = 0;          // tensor_set + tensor_get + reset

    // Code predictor totals (accumulated across all frames)
    double t_code_pred_ms = 0;            // total predict_codes_autoregressive
    double t_code_pred_init_ms = 0;       // init/clear KV cache + CB0 embed lookup
    double t_code_pred_prefill_ms = 0;    // code pred prefill (2-token, per frame)
    double t_code_pred_steps_ms = 0;      // code pred autoregressive steps (14 steps, per frame)
    double t_code_pred_graph_build_ms = 0;  // graph build (prefill + steps combined)
    double t_code_pred_graph_alloc_ms = 0;  // sched_alloc_graph
    double t_code_pred_compute_ms = 0;      // sched_graph_compute
    double t_code_pred_data_ms = 0;         // tensor_set + tensor_get + reset
    double t_code_pred_coreml_ms = 0;       // CoreML predictor compute + I/O

    // Embed lookups in generate() loop
    double t_embed_lookup_ms = 0;

    int32_t n_frames = 0;
    double t_generate_total_ms = 0;
};
#endif

#define QWEN3_TTS_MAX_NODES 16384

// TTS Transformer configuration (Qwen2-based Talker)
struct tts_transformer_config {
    // Text embedding
    int32_t text_vocab_size = 151936;
    int32_t text_embd_dim = 2048;
    // fc1 输出/fc2 输入宽度；由 GGUF 实际形状推断（0.6B=2048，部分新导出=1024）。
    int32_t text_proj_dim = 2048;

    // Talker transformer
    int32_t hidden_size = 1024;
    int32_t n_layers = 28;
    int32_t n_attention_heads = 16;
    int32_t n_key_value_heads = 8;
    int32_t intermediate_size = 3072;
    int32_t head_dim = 128;
    float rms_norm_eps = 1e-6f;
    float rope_theta = 1000000.0f;
    
    // M-RoPE sections [time, freq, channel] = [24, 20, 20]
    int32_t mrope_section[3] = {24, 20, 20};
    
    // Codec vocabulary
    int32_t codec_vocab_size = 3072;  // talker.codec_embd/codec_head
    int32_t n_codebooks = 16;
    
    // Code predictor
    int32_t code_pred_layers = 5;
    int32_t code_pred_vocab_size = 2048;  // Per-codebook vocab

    // Code predictor 内部宽度（1.7B 与 talker 不同，加载时按权重张量推断；0 表示沿用 talker）
    int32_t code_pred_hidden_size = 0;
    int32_t code_pred_intermediate_size = 0;
    int32_t code_pred_n_heads = 0;
    int32_t code_pred_n_kv_heads = 0;
    int32_t code_pred_head_dim = 0;
    
    // Special codec tokens
    int32_t codec_pad_id = 2148;
    int32_t codec_bos_id = 2149;
    int32_t codec_eos_id = 2150;

    int32_t tts_bos_token_id = 151672;
    int32_t tts_eos_token_id = 151673;
    int32_t tts_pad_token_id = 151671;

    int32_t codec_think_id = 2154;
    int32_t codec_nothink_id = 2155;
    int32_t codec_think_bos_id = 2156;
    int32_t codec_think_eos_id = 2157;

    int32_t english_language_id = 2050;
};

// Transformer layer weights
struct transformer_layer {
    struct sn_tensor * attn_norm = nullptr;
    
    struct sn_tensor * attn_q = nullptr;
    struct sn_tensor * attn_k = nullptr;
    struct sn_tensor * attn_v = nullptr;
    struct sn_tensor * attn_output = nullptr;
    struct sn_tensor * attn_q_norm = nullptr;
    struct sn_tensor * attn_k_norm = nullptr;
    
    struct sn_tensor * ffn_norm = nullptr;
    
    struct sn_tensor * ffn_gate = nullptr;
    struct sn_tensor * ffn_up = nullptr;
    struct sn_tensor * ffn_down = nullptr;
};

// TTS Transformer model weights
struct tts_transformer_model {
    tts_transformer_config config;
    
    // Text embedding and projection
    struct sn_tensor * text_embd = nullptr;      // [text_embd_dim, text_vocab_size]
    struct sn_tensor * text_proj_fc1 = nullptr;  // [text_embd_dim, text_proj_dim]
    struct sn_tensor * text_proj_fc1_bias = nullptr;
    struct sn_tensor * text_proj_fc2 = nullptr;  // [text_proj_dim, hidden_size]
    struct sn_tensor * text_proj_fc2_bias = nullptr;
    
    // Codec embedding (for autoregressive input)
    struct sn_tensor * codec_embd = nullptr;     // [hidden_size, codec_vocab_size]
    
    // Talker transformer layers
    std::vector<transformer_layer> layers;
    
    // Final RMSNorm
    struct sn_tensor * output_norm = nullptr;    // [hidden_size]
    
    // Codec head (for first codebook prediction)
    struct sn_tensor * codec_head = nullptr;     // [hidden_size, codec_vocab_size]
    
     // Code predictor layers
     std::vector<transformer_layer> code_pred_layers;
     
     // Code predictor output norm (final RMS norm before lm_head)
     struct sn_tensor * code_pred_output_norm = nullptr;  // [hidden_size]
     
     // Code predictor per-codebook embeddings and heads (15 codebooks, 0 uses talker output)
     std::vector<struct sn_tensor *> code_pred_embd;  // [hidden_size, code_pred_vocab_size] x 15
     std::vector<struct sn_tensor *> code_pred_head;  // [hidden_size, code_pred_vocab_size] x 15

     // 1.7B: talker 隐状态 -> code predictor 宽度的输入投影（0.6B 无此张量）
     struct sn_tensor * code_pred_proj = nullptr;       // [hidden_size, code_pred_hidden_size]
     struct sn_tensor * code_pred_proj_bias = nullptr;  // [code_pred_hidden_size]
    
    // SN context for tensor metadata
    struct sn_context * ctx = nullptr;
    
    // Backend buffer for weights
    sn_backend_buffer_t buffer = nullptr;
    
    // Tensor name to tensor mapping
    std::map<std::string, struct sn_tensor *> tensors;
};

// KV cache for autoregressive generation
struct tts_kv_cache {
    std::vector<struct sn_tensor *> k_cache;
    std::vector<struct sn_tensor *> v_cache;
    
    struct sn_context * ctx = nullptr;
    sn_backend_buffer_t buffer = nullptr;
    
    int32_t n_ctx = 0;
    int32_t n_used = 0;
    int32_t head_dim = 128;
    int32_t n_kv_heads = 8;
    int32_t n_layers = 28;
};

// TTS Transformer state
struct tts_transformer_state {
    sn_backend_t backend = nullptr;
    sn_backend_t backend_cpu = nullptr;
    sn_backend_sched_t sched = nullptr;
    
    std::vector<uint8_t> compute_meta;
    
    tts_kv_cache cache;           // Talker KV cache (28 layers)
    tts_kv_cache code_pred_cache; // Code predictor KV cache (5 layers)
};

// TTS Transformer class
class TTSTransformer {
public:
    TTSTransformer();
    ~TTSTransformer();
    
    // Load model from GGUF file
    bool load_model(const std::string & model_path);

    // Release all model/runtime resources
    void unload_model();
    
    // Initialize KV cache
    bool init_kv_cache(int32_t n_ctx);
    
    // Clear KV cache
    void clear_kv_cache();
    
    // Initialize code predictor KV cache (5 layers, max 16 context)
    bool init_code_pred_kv_cache(int32_t n_ctx);
    
    // Clear code predictor KV cache
    void clear_code_pred_kv_cache();
    
    // 外部文本条件：位于 text_embd lookup 之后、text_proj_fc1 之前。
    // values 由调用方拥有，调用期间同步使用且不保留；行主序
    // [n_tokens,text_embd_dim]，dtype 固定 float32。n_tokens 必须与原文本
    // token 数完全一致，不做截断/补齐。1024->2048 的训练桥接由调用方执行。
    //
    // 当前不加载/不随机初始化桥接权重。未来独立 GGUF 可采用（尚未冻结、
    // loader 也不读取）：talker.hidden_bridge.fc1.weight [1024,bridge_dim]、
    // fc1.bias [bridge_dim]、fc2.weight [bridge_dim,2048]、fc2.bias [2048]；
    // 输入为对话模型最终 norm 后的 [n_tokens,1024] hidden，输出送本结构。
    struct ExternalTextCondition {
        const float * values = nullptr;
        int32_t n_tokens = 0;
        int32_t dim = 0;  // 必须等于 config.text_embd_dim（当前契约 2048）
    };

    // Forward pass for text tokens (prefill phase)
    // text_tokens: input text token IDs [n_tokens]
    // speaker_embd: speaker embedding [hidden_size] (optional, can be nullptr)
    // n_past: number of tokens already in KV cache
    // output: hidden states [n_tokens, hidden_size]
    bool forward_text(const int32_t * text_tokens, int32_t n_tokens,
                      const float * speaker_embd, int32_t n_past,
                      std::vector<float> & output,
                      const ExternalTextCondition * external_text = nullptr);

    bool forward_prefill(const float * prefill_embd, int32_t n_tokens,
                         int32_t n_past, std::vector<float> & output,
                         std::vector<float> * logits_out = nullptr);
    
    // Forward pass for codec tokens (generation phase)
    // codec_token: single codec token for first codebook
    // n_past: number of tokens already in KV cache
    // output: logits for next codec token [codec_vocab_size]
    bool forward_codec(int32_t codec_token, int32_t n_past,
                       std::vector<float> & output);

    bool forward_step(const float * step_embd, int32_t n_past,
                      std::vector<float> & output,
                      std::vector<float> * hidden_out = nullptr);
    
    // Get hidden states from last forward pass (for code predictor)
    bool get_hidden_states(std::vector<float> & hidden) const;
    
    // Run code predictor to get all 16 codebook predictions
    // hidden: hidden states from talker [hidden_size]
    // prev_codes: previous codes for codebooks 1-15 (can be nullptr for first step)
    // output: logits for all 16 codebooks [16, code_pred_vocab_size]
    bool predict_codes(const float * hidden, const int32_t * prev_codes,
                       std::vector<float> & output);
    
    // Run code predictor autoregressively to generate 15 codes (codebooks 1-15)
    // hidden: hidden states from talker [hidden_size]
    // codebook_0_token: the codebook 0 token (used to create 2-token prefill input)
    // output: generated codes for codebooks 1-15 [15]
    bool predict_codes_autoregressive(const float * hidden, int32_t codebook_0_token, 
                                       std::vector<int32_t> & output,
                                       float temperature = 0.9f,
                                       int32_t top_k = 50);
    
    // Frame callback type for streaming generation
    // Called after each frame is generated with [n_codebooks] codes
    // Return true to continue, false to abort
    using frame_callback_t = std::function<bool(const int32_t* frame_codes, int32_t frame_index)>;

    // Generate speech codes autoregressively
    // text_tokens: input text token IDs [n_tokens]，仅用于特殊段/布局与默认文本查表
    // speaker_embd: speaker embedding [hidden_size]
    // max_len: maximum number of frames to generate
    // output: generated speech codes [n_frames, n_codebooks]
    bool generate(const int32_t * text_tokens, int32_t n_tokens,
                  const float * speaker_embd, int32_t max_len,
                  std::vector<int32_t> & output,
                  int32_t language_id = 2050,
                  float repetition_penalty = 1.05f,
                  float temperature = 0.9f,
                  int32_t top_k = 50,
                  const int32_t * instruct_tokens = nullptr,
                  int32_t n_instruct = 0,
                  float eos_bias = 0.0f,
                  int32_t target_frames = 0,
                  const ExternalTextCondition * external_text = nullptr);

    // Generate speech codes with per-frame callback for streaming.
    // external_text 为空时保持原文本查表路径；非空时校验并替换对应文本行。
    bool generate_streaming(const int32_t * text_tokens, int32_t n_tokens,
                            const float * speaker_embd, int32_t max_len,
                            frame_callback_t frame_cb,
                            int32_t language_id = 2050,
                            float repetition_penalty = 1.05f,
                            float temperature = 0.9f,
                            int32_t top_k = 50,
                            const ExternalTextCondition * external_text = nullptr);
    
    const tts_transformer_config & get_config() const { return model_.config; }

    // Reset at the start of code generation; "eos" means the codec emitted
    // its end token, while max_tokens/length_cap are bounded termination.
    const std::string & last_stop_reason() const { return last_stop_reason_; }

    const std::string & get_error() const { return error_msg_; }
    
    // Legacy interface for compatibility
    bool forward(const int32_t * tokens, int32_t n_tokens, int32_t n_past,
                 std::vector<float> & output);
    
    bool forward_with_audio(const int32_t * tokens, int32_t n_tokens,
                            const float * audio_embd, int32_t n_audio,
                            int32_t audio_start_pos, int32_t n_past,
                            std::vector<float> & output);
    
private:
    bool try_init_coreml_code_predictor(const std::string & model_path);
    bool predict_codes_autoregressive_coreml(const float * hidden, int32_t codebook_0_token,
                                             std::vector<int32_t> & output,
                                             float temperature,
                                             int32_t top_k);

    bool build_prefill_graph(const int32_t * text_tokens, int32_t n_tokens,
                             const float * speaker_embd, int32_t language_id,
                             std::vector<float> & prefill_embd,
                             std::vector<float> & trailing_text_hidden,
                             std::vector<float> & tts_pad_embed,
                             const int32_t * instruct_tokens = nullptr,
                             int32_t n_instruct = 0,
                             const float * external_embd = nullptr);

    struct sn_cgraph * build_prefill_forward_graph(int32_t n_tokens, int32_t n_past);

    struct sn_cgraph * build_step_graph(int32_t n_past);

    // external_embd 非空时跳过 token lookup，指向 n_tokens 行 text_embd_dim 维 f32。
    bool project_text_tokens(const int32_t * text_tokens, int32_t n_tokens,
                             std::vector<float> & output,
                             const float * external_embd = nullptr);
    bool validate_external_text(const ExternalTextCondition * external_text,
                                int32_t n_tokens);

    bool lookup_embedding_rows(struct sn_tensor * embedding, const int32_t * token_ids,
                               int32_t n_tokens, const char * input_name,
                               const char * output_name, std::vector<float> & output);
    bool lookup_single_embedding_row(struct sn_tensor * embedding, int32_t token_id,
                                     float * out_row);
    
    // Build computation graph for code predictor
    struct sn_cgraph * build_code_pred_graph(int32_t n_prev_codes);
    
    // Build computation graph for single-step autoregressive code predictor
    // n_past: number of tokens already in KV cache (0-14)
    // generation_step: which codebook we're predicting (0-14)
    struct sn_cgraph * build_code_pred_step_graph_ctx(struct sn_context * ctx0,
                                                        int32_t n_past, int32_t generation_step);

    // 复用的 code predictor 单步图：每个 generation_step 形状固定，构建/分配一次后反复 compute。
    struct cached_sched_graph {
        std::vector<uint8_t> mem;
        struct sn_context * ctx = nullptr;
        struct sn_cgraph * gf = nullptr;
        sn_backend_sched_t sched = nullptr;
    };
    bool prepare_code_pred_step_cache(int32_t generation_step);
    void free_code_pred_step_cache();
    cached_sched_graph code_pred_step_cache_[15];
    
    // Build computation graph for 2-token prefill of code predictor
    // Processes [past_hidden, codec_embd(codebook_0_token)] together
    struct sn_cgraph * build_code_pred_prefill_graph();
    
    // Parse hyperparameters from GGUF
    bool parse_config(const selenode::GgufFile & file);
    
    // Create tensor structures
    bool create_tensors(const selenode::GgufFile & file);
    
    // Load tensor data from the mapped GGUF
    bool load_tensor_data(const selenode::GgufFile & file);
    
    tts_transformer_model model_;
    tts_transformer_state state_;
    std::string error_msg_;
    std::string last_stop_reason_;
    
    // Cached hidden states from last forward pass
    std::vector<float> last_hidden_;
    std::vector<sn_fp16_t> embd_row_fp16_scratch_;
    // 码本/词表嵌入的 host 副本：避免每个 token 都做一次 GPU→CPU 同步取行。
    std::map<struct sn_tensor *, std::vector<uint8_t>> host_embed_cache_;
    std::mt19937 rng_{std::random_device{}()};
    CoreMLCodePredictor coreml_code_predictor_;
    bool use_coreml_code_predictor_ = false;
    std::string coreml_code_predictor_path_;
    bool skip_code_pred_layers_ = false;

#ifdef QWEN3_TTS_TIMING
    tts_timing * timing_ = nullptr;
#endif

    friend struct TTSHiddenBridgeTestAccess;
};

// Free model resources
void free_transformer_model(tts_transformer_model & model);

// Free KV cache resources
void free_tts_kv_cache(tts_kv_cache & cache);

} // namespace qwen3_tts
