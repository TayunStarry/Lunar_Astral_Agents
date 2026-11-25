// 原生层内部共享定义。
#ifndef HT_INTERNAL_H
#define HT_INTERNAL_H

#include "selenode_runtime.h"

#include "llama.h"
#include "ggml.h"
#include "kv_prefix_cache.h"
#include "nlohmann/json.hpp"

#include <atomic>
#include <cstdint>
#include <mutex>
#include <string>
#include <vector>

struct mtmd_context;
struct common_chat_templates;

namespace ht {

struct ModelParams {
    std::string model_path;
    std::string mmproj_path;
    std::string draft_path;

    int32_t ctx      = 4096;
    int32_t ngl      = 99;
    int32_t n_batch  = 2048;
    int32_t n_ubatch = 512;
    int32_t threads  = 0;

    std::string backend = "cuda";
    bool flash_attn     = false;
    bool mmap           = true;

    ggml_type kv_k = GGML_TYPE_F16;
    ggml_type kv_v = GGML_TYPE_F16;

    bool        embedding = false;
    std::string pooling   = "mean";
    // 嵌入向量是否做 L2 归一化（默认开，与句向量检索的口径一致）。
    bool normalize = true;

    // 采样默认值：请求未显式给出的字段回落到这里，而不是硬编码常量。
    float   temperature       = 0.7f;
    float   top_p             = 0.95f;
    int32_t top_k             = 64;
    float   min_p             = 0.0f;
    float   repeat_penalty    = 1.0f;
    float   presence_penalty  = 0.0f;
    float   frequency_penalty = 0.0f;

    int32_t spec_draft_max = 2;

    // 按 cache_key 保存完整上下文 KV 快照的内存上限（MiB），0 表示关闭。
    int32_t kv_prefix_cache_mb = 1024;

    uint32_t seed = LLAMA_DEFAULT_SEED;
};

struct SamplerKey {
    bool     fast = false;
    int32_t  top_k = 0;
    float    top_p = 0.0f;
    float    min_p = 0.0f;
    float    temperature = 0.0f;
    float    repeat_penalty = 0.0f;
    float    presence_penalty = 0.0f;
    float    frequency_penalty = 0.0f;
    uint32_t seed = 0;

    // 快路径的后端链只含 top_k，其余参数只影响请求内的 CPU 链。
    bool matches(const SamplerKey & o) const {
        if (fast || o.fast) {
            return fast == o.fast && top_k == o.top_k;
        }
        return top_k == o.top_k && top_p == o.top_p && min_p == o.min_p &&
               temperature == o.temperature && repeat_penalty == o.repeat_penalty &&
               presence_penalty == o.presence_penalty &&
               frequency_penalty == o.frequency_penalty && seed == o.seed;
    }
};

} // namespace ht

// 与 C ABI 的 typedef struct ht_handle 对应。
struct ht_handle {
    std::string       id;
    ht::ModelParams   params;

    llama_model       * model = nullptr;
    llama_context     * ctx   = nullptr;
    const llama_vocab * vocab = nullptr;
    mtmd_context      * mctx  = nullptr;
    common_chat_templates * chat_tmpls = nullptr;

    // MTP 草稿模型（draft_path 非空时启用投机解码）
    llama_model       * draft_model = nullptr;
    llama_context     * draft_ctx   = nullptr;
    const llama_vocab * draft_vocab = nullptr;
    bool                draft_is_mtp = false;

    // 跨请求复用的后端采样链；参数不变时不再重挂，避免每次 sched_reserve。
    llama_sampler * cached_sampler = nullptr;
    bool            cached_sampler_attached = false;
    bool            has_cached_sampler = false;
    ht::SamplerKey  cached_sampler_key;

    // 跨请求、跨模型切换的上下文快照；卸载时寄存到全局注册表。
    ht::KvPrefixCache kv_prefix_cache;
    std::string       kv_fingerprint;

    std::mutex        mu;
    std::atomic<bool> cancel{false};
    std::atomic<bool> loaded{false};
};

namespace ht {

using Handle = ::ht_handle;

// 全局错误与日志
void        set_error(const char * fmt, ...);
std::string last_error_text();

// 后端生命周期
bool ensure_backend();
void shutdown_backend();

// 句柄注册表
bool     register_handle(Handle * h);
void     unregister_handle(Handle * h);
Handle * find_handle(const std::string & id);
void     release_handle_resources(Handle * h);
void     unload_all_handles();

// 回调与字符串
int32_t emit_cb(ht_stream_cb cb, uint32_t ctx_id, int32_t kind,
                const void * data, int32_t len, int32_t flags, void * user);
char  * dup_cstr(const std::string & s);

// 采样参数（chat / transcribe 共享）
struct SamplingParams {
    // 0/负值表示不限 token 数，仅受上下文余量约束（parse_sampling 会补齐）
    int32_t max_tokens       = 0;
    float   temperature      = 0.7f;
    float   top_p            = 0.95f;
    int32_t top_k            = 64;
    float   min_p            = 0.0f;
    float   repeat_penalty   = 1.0f;
    float   presence_penalty = 0.0f;
    float   frequency_penalty = 0.0f;
    uint32_t seed            = LLAMA_DEFAULT_SEED;
    std::vector<std::string> stop;
};

// def 非空时用模型配置的采样默认值兜底，请求里显式给出的字段优先。
bool parse_sampling(const nlohmann::json & req, SamplingParams & out,
                    const ModelParams * def = nullptr);

llama_sampler * build_sampler(const llama_vocab * vocab, const SamplingParams & p,
                              const std::string & grammar = std::string(),
                              llama_sampler ** grammar_out = nullptr,
                              bool lazy_grammar = true);

bool tokenize_text(const llama_vocab * vocab, const std::string & text,
                   bool add_special, bool parse_special,
                   std::vector<llama_token> & out);

// 把 token 序列写入 KV 并只取最后一个位置的 logits。
// n_start 为写入起始位置，用于复用已有前缀。
bool decode_tokens_from(llama_context * ctx, const std::vector<llama_token> & tokens,
                        llama_pos n_start);
bool decode_tokens(llama_context * ctx, const std::vector<llama_token> & tokens);

// 自由生成循环。n_past 为已写入 KV 的位置数，成功时更新。
// stop_reason 输出 "eog" / "stop" / "length" / "cancel"。
// out_tokens 非空时按采样顺序收集词表 id（含解码为空的特殊 token）。
int32_t generate(llama_context * ctx, const llama_vocab * vocab,
                 llama_sampler * sampler, const SamplingParams & params,
                 const std::atomic<bool> * cancel, llama_pos & n_past,
                 ht_stream_cb cb, uint32_t ctx_id, void * user,
                 std::string & text, int32_t & n_generated, std::string & stop_reason,
                 bool backend_sampling, bool fast_backend,
                 std::vector<llama_token> * out_tokens = nullptr,
                 std::vector<llama_token> * kv_tokens = nullptr);

// 引擎实现
int32_t chat_impl(Handle * h, const char * req_json, ht_stream_cb cb,
                  uint32_t ctx_id, void * user, char ** out_json);
int32_t embedding_impl(Handle * h, const char * req_json, char ** out_json);
int32_t transcribe_impl(Handle * h, const char * req_json, char ** out_json);
int32_t tokenize_impl(Handle * h, const char * text, char ** out_json);
int32_t completion_impl(Handle * h, const char * req_json, char ** out_json);

} // namespace ht

#endif // HT_INTERNAL_H
