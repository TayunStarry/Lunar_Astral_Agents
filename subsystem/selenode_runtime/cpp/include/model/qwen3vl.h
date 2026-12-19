// Qwen3-VL 文本通道：Qwen3 dense 骨干 + 3 段 deepstack + IMROPE（交错 M-RoPE）。
//
// 纯文本位置的 4 段取值相同（t=y=x=p、z=0）；图像 token 的 t 固定为图像起始
// 位置，x/y 按 token 网格递增，图像整体消耗 max(grid_w, grid_h) 个位置。
// 图像嵌入是 (1+3) 倍隐藏宽度：主特征在前，deepstack 特征在后；层 0/1/2 的
// 残差分别加上对应的 deepstack 段。只通过 foundation/operator 组图。
#pragma once

#include "channel/text_channel.h"
#include "foundation/backend.h"
#include "foundation/context.h"
#include "foundation/tensor.h"
#include "model/bpe_tokenizer.h"
#include "model/chat_template.h"
#include "kvstore/kv_store.h"
#include "model/qwen3asr_audio.h"
#include "model/qwen3vl_vision.h"

#include <cstdint>
#include <memory>
#include <random>
#include <string>
#include <vector>

namespace selenode::model {

struct Qwen3VLHiddenBridgeTestAccess;

struct Qwen3VLConfig {
    int n_layers = 0;
    int n_embd = 0;
    int n_ff = 0;
    int n_head = 0;
    int n_head_kv = 0;
    int head_dim = 0;
    int n_ctx = 0;        // 本次运行可用上下文（已按资源上限收敛）
    int n_ctx_train = 0;  // 模型训练上下文
    int n_batch = 2048;   // 图像块批次上限
    int n_ubatch = 512;   // 文本 prefill 分片上限
    int n_vocab = 0;
    int n_deepstack = 0;
    int rope_dims = 0;
    int rope_sections[4] = {24, 20, 20, 0};
    float eps = 1e-6f;
    float rope_base = 5000000.0f;
    int32_t eos_token = -1;
};

class Qwen3VLModel final : public channel::TextChannel {
public:
    Qwen3VLModel();
    ~Qwen3VLModel() override;

    Qwen3VLModel(const Qwen3VLModel&) = delete;
    Qwen3VLModel& operator=(const Qwen3VLModel&) = delete;

    channel::Status load(const channel::LoadConfig& config) override;
    void unload() override;

    channel::Status tokenize(const std::string& text, std::vector<int32_t>* out) override;
    channel::Status tokenize_ex(const std::string& text, bool add_special, bool parse_special,
                                std::vector<int32_t>* out) override;
    channel::Status generate(const channel::GenerateRequest& request,
                             channel::GenerateResult* out) override;

    // 可选的请求级诊断/桥接参数。hidden_sink 在每个实际产生 logits 的前向位置
    // 成功后同步调用：prefill 最后位置为 0，其后每个 decode 位置递增。
    struct GenerateParams {
        struct HiddenState {
            std::string request_id;
            uint64_t sequence = 0;
            int64_t generation_index = 0;
            int64_t position = 0;  // hidden 所在输入位置的绝对下标（非 M-RoPE 逻辑位置）
            int32_t token_id = -1; // hidden 所在位置的输入 token；输出序号由 index 对应
            int32_t dim = 0;
            // 仅在回调期间有效；CPU float32 单行，行主序，不拥有/不暴露 GPU 指针。
            const float* values = nullptr;
        };

        std::string request_id;
        uint64_t sequence = 0;
        std::function<void(const HiddenState&)> hidden_sink;
    };

    channel::Status generate(const channel::GenerateRequest& request,
                             channel::GenerateResult* out, const GenerateParams& params);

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

    bool supports_vision() const override { return vision_ != nullptr; }
    channel::Status encode_image(const channel::ImageInput& image,
                                 channel::MediaEmbedding* out) override;
    channel::Status media_tokens(channel::MediaTokens* out) const override;

    bool supports_audio() const override { return audio_ != nullptr; }
    channel::Status encode_audio(const channel::AudioInput& audio,
                                 channel::MediaEmbedding* out) override;
    channel::Status audio_tokens(channel::MediaTokens* out) const override;
    channel::Status transcribe(const uint8_t* wav, size_t size, std::string* text) override;

    // 已分好词的入口（验收与上层批处理使用）。
    channel::Status generate_tokens(const std::vector<int32_t>& prompt, int max_tokens,
                                    const channel::SamplingConfig& sampling,
                                    channel::GenerateResult* out);
    channel::Status embed_tokens(const std::vector<int32_t>& tokens, channel::EmbeddingResult* out);

    // 验收辅助：返回整段 prompt 最后一个位置的词表 logits。
    channel::Status compute_logits(const std::vector<int32_t>& prompt, std::vector<float>* logits,
                                   const std::vector<channel::MediaEmbedding>* media = nullptr,
                                   std::vector<float>* hidden = nullptr);

    const Qwen3VLConfig& config() const { return cfg_; }
    const std::string& backend() const { return backend_name_; }
    size_t snapshot_entries() const { return kvstore::store().entries(fingerprint_); }
    // 已分配的 KV 缓存总字节数（按实际 dtype 计算，含全部层）。
    size_t kv_cache_bytes() const { return kv_bytes_; }
    // KV 能力：纯注意力可裁剪；带图请求必须比对媒体指纹。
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

    // 本次前向分片内的一段图像嵌入（相对分片首 token 的行偏移）。
    struct MediaRows {
        int offset = 0;
        int n = 0;
        const float* data = nullptr;
    };

    // 需要在前向图分配后写入显存的图像嵌入张量。
    struct MediaUpload {
        Tensor tensor;
        const float* data = nullptr;
        size_t bytes = 0;
    };

    int prefill_chunk() const { return backend_name_ == "cpu" ? 64 : cfg_.n_ubatch; }
    // 图像嵌入的行宽：主特征 + deepstack 各段。
    int embd_width() const { return cfg_.n_embd * (1 + cfg_.n_deepstack); }

    Tensor build_forward(Context& ctx, const Tensor& tok, const Tensor& pos, const Tensor& mask,
                         const Tensor& kv_rows, const Tensor& kv_idx, int T, int kv_total, int p0,
                         const std::vector<MediaRows>* media,
                         std::vector<MediaUpload>* uploads, std::vector<Tensor>* kv_writes);

    // 取前向工作区：容量不足时重建，否则重置复用（保证图节点地址稳定）。
    Context& work_context(size_t work_bytes, bool no_alloc);

    // pos 为 4*T 的 section-major 位置数组（每个 token 依次 t/y/x/z）。
    channel::Status run(const std::vector<int32_t>& tokens, int p0, const int32_t* pos,
                        bool want_logits, std::vector<float>* logits,
                        const std::vector<MediaRows>* media,
                        std::vector<MediaUpload>* uploads,
                        std::vector<float>* hidden = nullptr);

    channel::Status generate_range(const std::vector<int32_t>& prompt, int start, int max_tokens,
                                   const channel::SamplingConfig& sampling,
                                   const std::vector<int32_t>& stop_tokens,
                                   const std::function<bool(int32_t)>* on_token,
                                   const std::atomic<bool>* cancel,
                                   const std::vector<channel::MediaEmbedding>* media,
                                   channel::GenerateResult* out,
                                   const GenerateParams* params = nullptr);

    // 由 prompt 与图像网格生成 4*count 的 section-major 位置表，返回下一个逻辑位置。
    channel::Status build_positions(const std::vector<int32_t>& prompt,
                                    const std::vector<channel::MediaEmbedding>* media,
                                    std::vector<int32_t>* pos, int* next_pos) const;
    std::vector<MediaRows> slice_media(const std::vector<channel::MediaEmbedding>* media, int off,
                                       int n) const;
    int next_chunk_end(const std::vector<channel::MediaEmbedding>* media, int off, int total,
                       int limit) const;

    // 保存/恢复前 used 个 token 的 KV（缓存按 n_ctx 分配，不搬空行）。
    channel::Status capture_kv(std::vector<uint8_t>* out, int used);
    channel::Status restore_kv(const std::vector<uint8_t>& state, int used);
    void park_snapshots();
    int32_t sample(const std::vector<float>& logits, const channel::SamplingConfig& sampling,
                   const std::vector<int32_t>& generated);

    std::unique_ptr<BpeTokenizer> tokenizer_;
    std::unique_ptr<ChatTemplate> chat_template_;
    std::string chat_template_error_;
    std::unique_ptr<Qwen3VLVisionEncoder> vision_;
    std::unique_ptr<Qwen3ASRAudioEncoder> audio_;
    std::unique_ptr<Context> weights_;
    std::unique_ptr<Context> kv_;
    std::unique_ptr<Context> work_;
    SharedBackend gpu_;
    SharedBackend cpu_;
    Buffer weights_buf_;
    Buffer kv_buf_;
    std::unique_ptr<Scheduler> sched_;
    bool sched_reserved_ = false;
    // 后端支持时按参考实现走 kv_rows 注意力（CUDA 为 MMA 内核）。
    bool fused_kv_rows_ = false;
    std::string backend_name_ = "cpu";

    std::string fingerprint_;
    std::string session_key_;
    std::vector<int32_t> session_tokens_;
    uint64_t session_media_ = 0;
    int session_priority_ = 0;
    bool session_valid_ = false;
    Tensor token_embd_;
    Tensor output_norm_;
    Tensor output_;
    std::vector<Layer> layers_;
    std::vector<Tensor> k_caches_;
    std::vector<Tensor> v_caches_;

    Qwen3VLConfig cfg_;
    DType kv_k_type_ = DType::F16;
    DType kv_v_type_ = DType::F16;
    size_t kv_bytes_ = 0;
    int32_t media_begin_token_ = -1;
    int32_t media_end_token_ = -1;
    int32_t media_placeholder_token_ = 0;
    int32_t audio_begin_token_ = -1;
    int32_t audio_end_token_ = -1;
    int32_t audio_placeholder_token_ = 0;
    std::string pooling_ = "mean";
    bool normalize_ = true;
    bool embedding_ = false;
    int threads_ = 0;
    std::mt19937 rng_{0xC0FFEEu};

    friend struct Qwen3VLHiddenBridgeTestAccess;
};

} // namespace selenode::model
