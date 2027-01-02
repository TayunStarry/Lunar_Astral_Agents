// Gemma4 文本通道：GGUF 权重装载 + 前向（SWA / 全注意力混合、logit softcap）。
//
// 每层可能是滑动窗口注意力（head_dim 256 / 8 个 KV 头）或全注意力
// （head_dim 512 / 1 个 KV 头、可带 rope_freqs 缩放因子）；全注意力层没有
// v_proj 时直接用 k 投影归一化后作为 V。只通过 foundation/operator 组图。
#pragma once

#include "channel/text_channel.h"
#include "foundation/backend.h"
#include "foundation/context.h"
#include "foundation/tensor.h"
#include "model/bpe_tokenizer.h"
#include "model/chat_template.h"
#include "model/gemma4_vision.h"
#include "model/qwen35_concept_reverse.h"
#include "kvstore/kv_store.h"

#include <cstdint>
#include <memory>
#include <random>
#include <string>
#include <vector>

namespace selenode::model {

struct Gemma4Config {
    int n_layers = 0;
    int n_embd = 0;
    int n_ff = 0;
    int n_head = 0;
    int n_ctx = 0;        // 本次运行可用上下文（已按资源上限收敛）
    int n_ctx_train = 0;  // 模型训练上下文
    int n_batch = 2048;   // 图像非因果批次上限
    int n_vocab = 0;
    int swa_window = 0;
    int rope_dims_full = 0;
    int rope_dims_swa = 0;
    float eps = 1e-6f;
    float rope_base_full = 1e6f;
    float rope_base_swa = 1e4f;
    float final_logit_softcap = 0.0f;
    // MoE 超参数（26B-A4B 这类专家档才有；为 0 表示纯 dense）。
    int n_expert = 0;
    int n_expert_used = 0;
    int n_ff_exp = 0;
    // 端侧档（E4B/E2B）：逐层输入嵌入宽度与共享 KV 的层数。
    int n_embd_per_layer = 0;
    int n_kv_layers = 0;
    // EmbeddingGemma 2（gemma-embedding2）：最终输出投影宽度（512 -> 768）。
    int out_dim = 0;
    bool is_embedding2 = false;
    // 每层的 KV 供体层号（共享 KV 档里后段层不持有自己的 KV）。
    std::vector<int> kv_src;
    int32_t bos_token = -1;
    int32_t eos_token = -1;
    // Gemma4 的 <turn|>（tokenizer.ggml.eot_token_id）：聊天回合结束后必须停止，
    // 否则模型会继续生成下一个回合的控制标记。
    int32_t eot_token = -1;
    // 每层的注意力形状；head_dim 同时用于 K 与 V。
    std::vector<int> head_dim;
    std::vector<int> n_head_kv;
    std::vector<bool> is_swa;
};

// MTP 草稿头（gemma4-assistant）超参数：4 层、无自有 KV，注意力读取主模型
// 最后两层的 K/V（SWA 层读倒数第二层，全注意力层读最后一层）。
struct Gemma4DraftConfig {
    int n_layers = 0;
    int n_embd = 0;       // 草稿模型隐藏维度（1024）
    int n_ff = 0;
    int n_head = 0;
    int n_ctx_train = 0;
    int n_vocab = 0;
    int out_dim = 0;      // 主模型输出维度（3840），pre/post 投影的输入输出宽度
    int swa_window = 0;
    int rope_dims_full = 0;
    int rope_dims_swa = 0;
    float eps = 1e-6f;
    float rope_base_full = 1e6f;
    float rope_base_swa = 1e4f;
    std::vector<int> head_dim;
    std::vector<int> n_head_kv;
    std::vector<bool> is_swa;
};

class Gemma4Model final : public channel::TextChannel {
public:
    Gemma4Model();
    ~Gemma4Model() override;

    Gemma4Model(const Gemma4Model&) = delete;
    Gemma4Model& operator=(const Gemma4Model&) = delete;

    channel::Status load(const channel::LoadConfig& config) override;
    void unload() override;

    channel::Status tokenize(const std::string& text, std::vector<int32_t>* out) override;
    channel::Status tokenize_ex(const std::string& text, bool add_special, bool parse_special,
                                std::vector<int32_t>* out) override;
    channel::Status generate(const channel::GenerateRequest& request,
                             channel::GenerateResult* out) override;
    channel::Status embed(const std::string& text, channel::EmbeddingResult* out) override;
    channel::Status apply_chat_template(const std::string& vars_json, std::string* out) override;
    channel::Status token_piece(int32_t id, std::string* out) const override;
    int32_t bos_token() const override { return cfg_.bos_token; }
    int32_t eot_token() const override { return cfg_.eot_token; }

    // Gemma4 模板用通道标记写思考段。
    channel::ThinkingMarkers thinking_markers() const override {
        return channel::ThinkingMarkers{{"<|channel>thought"}, {"<channel|>"}};
    }

    bool supports_vision() const override { return vision_ != nullptr; }
    channel::Status encode_image(const channel::ImageInput& image,
                                 channel::MediaEmbedding* out) override;
    channel::Status media_tokens(channel::MediaTokens* out) const override;

    channel::Status generate_tokens(const std::vector<int32_t>& prompt, int max_tokens,
                                    const channel::SamplingConfig& sampling,
                                    channel::GenerateResult* out);
    // EmbeddingGemma 2：隐藏态池化 + output.weight 投影 + L2。
    channel::Status finish_embedding2(const std::vector<float>& hidden, int n_rows,
                                      channel::EmbeddingResult* out);
    channel::Status embed_tokens(const std::vector<int32_t>& tokens, channel::EmbeddingResult* out);
    bool is_embedding_model() const { return cfg_.is_embedding2; }
    int reverse_dim() const override {
        return concept_reverse_ != nullptr ? concept_reverse_->dim() : 0;
    }
    // EmbeddingGemma 2：单张图像 → [BOS][<|image>] v_1..v_T [<image|>][EOS] → 768 维向量。
    channel::Status image_embedding(const channel::ImageInput& image, std::vector<float>* out);
    // 独立反向理解概念模块（reverse.concept），与 QuadCore 共用同一概念头格式。
    channel::Status concept_reverse(const std::vector<float>& vector, const std::string& modality,
                                    Qwen35ConceptReverse::Result* out) const;

    // 验收辅助：返回整段 prompt 最后一个位置的词表 logits。
    channel::Status compute_logits(const std::vector<int32_t>& prompt, std::vector<float>* logits,
                                   const std::vector<channel::MediaEmbedding>* media = nullptr);

    // MTP 投机解码是否就绪（装载了草稿头且 spec_draft_max > 0）。
    bool mtp_enabled() const { return draft_loaded_ && spec_draft_max_ > 0; }

    const Gemma4Config& config() const { return cfg_; }
    const std::string& backend() const { return backend_name_; }
    size_t snapshot_entries() const { return kvstore::store().entries(fingerprint_); }
    // 已分配的 KV 缓存总字节数（按实际 dtype 计算，含全部层）。
    size_t kv_cache_bytes() const { return kv_bytes_; }
    // KV 能力：纯注意力可裁剪；视觉塔走 mmproj，带图请求必须比对媒体指纹。
    channel::KvCapability kv_capability() const override;

private:
    struct Layer {
        Tensor attn_norm;
        Tensor attn_q;
        Tensor attn_k;
        Tensor attn_v;  // 部分全注意力层缺失，此时 V 复用 K 投影
        Tensor attn_output;
        Tensor attn_q_norm;
        Tensor attn_k_norm;
        Tensor post_attention_norm;
        Tensor ffn_norm;
        Tensor ffn_gate;
        Tensor ffn_up;
        Tensor ffn_down;
        Tensor post_ffw_norm;
        Tensor layer_output_scale;
        bool has_v = false;
        // 专家层（26B-A4B）：dense 分支当共享专家，专家分支另有一套前后归一化。
        Tensor ffn_gate_inp;      // [n_embd, n_expert] 路由矩阵
        Tensor ffn_gate_inp_s;    // [n_embd] 路由输入缩放
        Tensor ffn_pre_norm_2;    // [n_embd] 专家分支前置归一化
        Tensor ffn_post_norm_1;   // [n_embd] dense 分支后归一化
        Tensor ffn_post_norm_2;   // [n_embd] 专家分支后归一化
        Tensor ffn_gate_up_exps;  // [n_embd, 2*n_ff_exp, n_expert] 融合 gate/up
        Tensor ffn_gate_exps;     // 非融合档：[n_embd, n_ff_exp, n_expert]
        Tensor ffn_up_exps;       // 非融合档：[n_embd, n_ff_exp, n_expert]
        Tensor ffn_down_exps;     // [n_ff_exp, n_embd, n_expert]
        // Q5_1 专家权重的逐专家外部缩放（GGUF 的 ffn_down_exps.scale，长度 = 专家数）。
        Tensor ffn_down_exps_s;
        // 展开后的缩放表 [1, n_expert, cols]：get_rows 要求表的 ne[2] 与 ids 的 ne[1] 一致。
        Tensor ffn_scale_table;
        bool has_moe = false;
        // 端侧档的逐层输入嵌入（PLE）：inp_gate → gelu → 乘逐层特征 → proj → post_norm。
        Tensor inp_gate;
        Tensor per_layer_proj;
        Tensor per_layer_post_norm;
        // 共享 KV 档里后段层没有自己的 K/V 投影，也没有 KV 写入。
        bool has_kv = true;
    };

    int prefill_chunk() const { return backend_name_ == "cpu" ? 64 : 256; }

    struct DraftLayer {
        Tensor attn_norm;
        Tensor attn_q;
        Tensor attn_output;
        Tensor attn_q_norm;
        Tensor post_attention_norm;
        Tensor ffn_norm;
        Tensor ffn_gate;
        Tensor ffn_up;
        Tensor ffn_down;
        Tensor post_ffw_norm;
        Tensor layer_output_scale;
        Tensor rope_freqs;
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

    // 取前向工作区：容量不足时重建，否则重置复用（保证图节点地址稳定）。
    Context& work_context(size_t work_bytes, bool no_alloc);

    // FFN：dense 层为单路 MLP；专家层把 dense 当共享专家，与 top-k 专家分支并行后相加。
    Tensor build_ffn(Context& ctx, const Layer& layer, const Tensor& attn_out, int T);

    // mask_full：因果掩码；mask_swa：因果 + 滑动窗口掩码（二者都是 [kv_len, T] F16）。
    // kv_idx：[T] I64，KV 写入的目标行号（p0 起），写入位置由索引内容表达。
    Tensor build_forward(Context& ctx, const Tensor& tok, const Tensor& pos,
                         const Tensor& mask_full, const Tensor& mask_swa, const Tensor& kv_idx,
                         int T, int kv_total, int p0, const std::vector<MediaRows>* media,
                         std::vector<MediaUpload>* uploads, std::vector<Tensor>* kv_writes);

    channel::Status run(const std::vector<int32_t>& tokens, int p0, bool want_logits,
                        bool want_hidden, std::vector<float>* logits, std::vector<float>* hidden,
                        const std::vector<MediaRows>* media = nullptr,
                        bool non_causal = false, bool logits_all = false,
                        bool hidden_last = false);

    // 装载 MTP 草稿头（gemma4-assistant）。
    channel::Status load_draft(const std::string& path);
    // 草稿一步：token 在绝对位置 pos，h_in 为主模型同位置的 nextn 隐状态，
    // kv_len 为共享 KV 中可用的行数（等于 pos）。输出草稿 logits 与下一步隐状态。
    channel::Status draft_step(int32_t token, const float* h_in, int pos, int kv_len,
                               std::vector<float>* logits, std::vector<float>* h_next);
    // 草稿某层共享的主模型 KV 层号：SWA 层取倒数第二层，全注意力层取最后一层。
    int draft_shared_layer(int layer) const;

    channel::Status generate_range(const std::vector<int32_t>& prompt, int start, int max_tokens,
                                   const channel::SamplingConfig& sampling,
                                   const std::vector<int32_t>& stop_tokens,
                                   const std::function<bool(int32_t)>* on_token,
                                   const std::atomic<bool>* cancel,
                                   const std::vector<channel::MediaEmbedding>* media,
                                   channel::GenerateResult* out);

    // 保存/恢复前 used 个 token 的 KV（缓存按 n_ctx 分配，不搬空行）。
    channel::Status capture_kv(std::vector<uint8_t>* out, int used);
    channel::Status restore_kv(const std::vector<uint8_t>& state, int used);

    void park_snapshots();
    // 取出与当前分片 [off, off+n) 相交的图像嵌入行。
    std::vector<MediaRows> slice_media(const std::vector<channel::MediaEmbedding>* media, int off,
                                       int n) const;
    // 当前分片是否落在图像块内（mtmd 对图像批次使用非因果注意力）。
    bool media_span_at(const std::vector<channel::MediaEmbedding>* media, int off) const;
    // 下一个分片的结束位置：文本分片不跨越图像块，图像块按 n_batch 分片。
    int next_chunk_end(const std::vector<channel::MediaEmbedding>* media, int off, int total,
                       int limit) const;
    int32_t sample(const std::vector<float>& logits, const channel::SamplingConfig& sampling,
                   const std::vector<int32_t>& generated);

    std::unique_ptr<BpeTokenizer> tokenizer_;
    std::unique_ptr<ChatTemplate> chat_template_;
    std::string chat_template_error_;
    std::unique_ptr<Gemma4VisionEncoder> vision_;
    std::unique_ptr<Context> weights_;
    std::unique_ptr<Context> kv_;
    std::unique_ptr<Qwen35ConceptReverse> concept_reverse_;
    // EmbeddingGemma 2 输出投影矩阵（512 -> 768）的解量化主机副本，用于池化后的线性映射。
    std::vector<float> embed2_proj_host_;
    // 前向工作区：每次前向重置后复用同一块内存，保证图节点地址稳定，
    // 后端才能复用已捕获的 CUDA 图（每步新建会让地址漂移、每步都要重新实例化）。
    std::unique_ptr<Context> work_;
    // 草稿前向单独一块工作区：后端按「首节点地址」区分 CUDA 图，
    // 与主前向共用会让两张图互相顶掉，各自的图永远热不起来。
    std::unique_ptr<Context> draft_work_;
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
    uint64_t session_media_ = 0;
    int session_priority_ = 0;
    bool session_valid_ = false;
    Tensor token_embd_;
    Tensor output_norm_;
    Tensor output_;
    Tensor rope_freqs_;
    // PLE 顶层参数（端侧档）：逐层 token 嵌入表、模型投影与投影归一化。
    Tensor per_layer_tok_embd_;
    Tensor per_layer_model_proj_;
    Tensor per_layer_proj_norm_;
    std::vector<Layer> layers_;
    std::vector<Tensor> k_caches_;
    std::vector<Tensor> v_caches_;
    // 专家缩放表的主机副本（GPU 下装载完成后才释放）。
    std::vector<std::vector<float>> moe_scale_host_;
    int moe_scale_cols_ = 0;

    // MTP 草稿头（独立权重，与主模型共享后端、调度器与最后两层的 KV）。
    std::unique_ptr<Context> draft_weights_;
    Buffer draft_weights_buf_;
    std::vector<DraftLayer> draft_layers_;
    Tensor draft_pre_;
    Tensor draft_post_;
    Tensor draft_norm_;
    Tensor draft_tok_embd_;
    Gemma4DraftConfig dcfg_;
    bool draft_loaded_ = false;
    int spec_draft_max_ = 0;

    Gemma4Config cfg_;
    DType kv_k_type_ = DType::F16;
    DType kv_v_type_ = DType::F16;
    size_t kv_bytes_ = 0;
    // 图像块边界 token（<|image> / <image|>）。
    int32_t media_begin_token_ = -1;
    int32_t media_end_token_ = -1;
    std::string pooling_ = "mean";
    bool normalize_ = true;
    bool embedding_ = false;
    int threads_ = 0;
    std::mt19937 rng_{0xC0FFEEu};
};

} // namespace selenode::model
