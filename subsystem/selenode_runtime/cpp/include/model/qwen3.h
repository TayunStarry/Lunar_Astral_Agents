// Qwen3 dense 通道：GGUF 权重装载 + CPU/CUDA 前向（F16 / Q8_0 KV）+ 贪心/温度采样。
//
// 只通过 foundation/operator 组图，文件内不出现 sn_* 调用。
#pragma once

#include "channel/text_channel.h"
#include "foundation/backend.h"
#include "foundation/context.h"
#include "foundation/tensor.h"
#include "model/bpe_tokenizer.h"
#include "model/chat_template.h"
#include "kvstore/kv_store.h"

#include <cstdint>
#include <memory>
#include <random>
#include <string>
#include <vector>

namespace selenode::model {

struct Qwen3Config {
    int n_layers = 0;
    int n_embd = 0;
    int n_ff = 0;
    int n_head = 0;
    int n_head_kv = 0;
    int head_dim = 0;
    int n_ctx = 0;        // 本次运行可用上下文（已按资源上限收敛）
    int n_ctx_train = 0;  // 模型训练上下文（RoPE/YaRN 校正用）
    int n_vocab = 0;
    int rope_dims = 0;
    float eps = 1e-6f;
    float rope_base = 10000.0f;
    int32_t eos_token = -1;
};

class Qwen3Model final : public channel::TextChannel {
public:
    Qwen3Model();
    ~Qwen3Model() override;

    Qwen3Model(const Qwen3Model&) = delete;
    Qwen3Model& operator=(const Qwen3Model&) = delete;

    channel::Status load(const channel::LoadConfig& config) override;
    void unload() override;

    channel::Status tokenize(const std::string& text, std::vector<int32_t>* out) override;
    channel::Status tokenize_ex(const std::string& text, bool add_special, bool parse_special,
                                std::vector<int32_t>* out) override;
    channel::Status generate(const channel::GenerateRequest& request,
                             channel::GenerateResult* out) override;
    channel::Status embed(const std::string& text, channel::EmbeddingResult* out) override;
    channel::Status apply_chat_template(const std::string& vars_json, std::string* out) override;
    // Qwen 系模板：思考段由模型自己写成 <think>…</think>；旧模板会把 opening
    // 标记预置在提示词里、只让模型吐收尾，所以 begin 里也带上模板的 assistant 头。
    channel::ThinkingMarkers thinking_markers() const override {
        return channel::ThinkingMarkers{
            {"<think>", "<thinking>", "<|im_start|>assistant", "assistant\n"},
            {"</think>", "</thinking>"}};
    }
    channel::Status token_piece(int32_t id, std::string* out) const override;
    int32_t bos_token() const override { return tokenizer_ ? tokenizer_->config().bos : -1; }

    // 已分好词的入口（验收与上层批处理使用）。
    channel::Status generate_tokens(const std::vector<int32_t>& prompt, int max_tokens,
                                    const channel::SamplingConfig& sampling,
                                    channel::GenerateResult* out);
    channel::Status embed_tokens(const std::vector<int32_t>& tokens, channel::EmbeddingResult* out);

    // 验收辅助：返回整段 prompt 最后一个位置的词表 logits。
    channel::Status compute_logits(const std::vector<int32_t>& prompt, std::vector<float>* logits);

    const Qwen3Config& config() const { return cfg_; }
    // 实际生效的后端（cpu / cuda）；auto 在装载时已收敛为具体值。
    const std::string& backend() const { return backend_name_; }
    size_t snapshot_entries() const { return kvstore::store().entries(fingerprint_); }
    // 已分配的 KV 缓存总字节数（按实际 dtype 计算，含全部层）。
    size_t kv_cache_bytes() const { return kv_bytes_; }
    // KV 能力：纯注意力，KV 可按任意 token 前缀裁剪还原。
    channel::KvCapability kv_capability() const override;

private:
    struct Layer {
        Tensor attn_norm;
        Tensor attn_q;
        Tensor attn_k;
        Tensor attn_v;
        Tensor attn_output;
        Tensor q_norm;
        Tensor k_norm;
        Tensor ffn_norm;
        Tensor ffn_gate;
        Tensor ffn_up;
        Tensor ffn_down;
    };

    // 一次前向的 token 分块上限：CPU 的中间张量落在主机内存池，块更小。
    int prefill_chunk() const { return backend_name_ == "cpu" ? 64 : 256; }

    // 构建一层到输出的完整前向图；kv_writes 收集 KV 写入节点（须先于注意力执行）。
    // kv_idx：[T] I64，KV 写入的目标行号（p0 起）。
    Tensor build_forward(Context& ctx, const Tensor& tok, const Tensor& pos, const Tensor& mask,
                         const Tensor& kv_idx, int T, int kv_total, int p0,
                         std::vector<Tensor>* kv_writes);

    // 取前向工作区：容量不足时重建，否则重置复用（保证图节点地址稳定）。
    Context& work_context(size_t work_bytes, bool no_alloc);

    channel::Status run(const std::vector<int32_t>& tokens, int p0, bool want_logits,
                        bool want_hidden, std::vector<float>* logits,
                        std::vector<float>* hidden);

    // 从 start 开始前向（start 之前的位置已在 KV 中），并继续解码。
    channel::Status generate_range(const std::vector<int32_t>& prompt, int start, int max_tokens,
                                   const channel::SamplingConfig& sampling,
                                   const std::vector<int32_t>& stop_tokens,
                                   const std::function<bool(int32_t)>* on_token,
                                   const std::atomic<bool>* cancel,
                                   channel::GenerateResult* out);

    // 整段 KV 的原始字节（各层 K/V 依次排列）。
    // 保存/恢复前 used 个 token 的 KV（缓存按 n_ctx 分配，不搬空行）。
    channel::Status capture_kv(std::vector<uint8_t>* out, int used);
    channel::Status restore_kv(const std::vector<uint8_t>& state, int used);

    // 卸载前把当前活动上下文落成快照并寄存到进程级注册表。
    void park_snapshots();
    int32_t sample(const std::vector<float>& logits, const channel::SamplingConfig& sampling,
                   const std::vector<int32_t>& generated);

    std::unique_ptr<BpeTokenizer> tokenizer_;
    std::unique_ptr<ChatTemplate> chat_template_;
    std::string chat_template_error_;
    std::unique_ptr<Context> weights_;
    std::unique_ptr<Context> kv_;
    std::unique_ptr<Context> work_;
    SharedBackend gpu_;
    SharedBackend cpu_;
    Buffer weights_buf_;
    Buffer kv_buf_;
    std::unique_ptr<Scheduler> sched_;
    bool sched_reserved_ = false;
    std::string backend_name_ = "cpu";

    std::string fingerprint_;
    std::string session_key_;
    std::vector<int32_t> session_tokens_;
    int session_priority_ = 0;
    bool session_valid_ = false;
    Tensor token_embd_;
    Tensor output_norm_;
    Tensor output_;
    std::vector<Layer> layers_;
    std::vector<Tensor> k_caches_;
    std::vector<Tensor> v_caches_;

    Qwen3Config cfg_;
    DType kv_k_type_ = DType::F16;
    DType kv_v_type_ = DType::F16;
    size_t kv_bytes_ = 0;
    std::string pooling_ = "mean";
    bool normalize_ = true;
    bool embedding_ = false;
    int threads_ = 0;
    std::mt19937 rng_{0xC0FFEEu};
};

} // namespace selenode::model
