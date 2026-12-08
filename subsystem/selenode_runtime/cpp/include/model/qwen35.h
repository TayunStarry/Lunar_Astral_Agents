// Qwen3.5 混合通道：Gated DeltaNet + 全注意力（MRoPE）+ 可选 MTP 块。
//
// 权重里的 Hadamard 折叠（prism.hadamard）在前向图里按「signs → 分块 Hadamard」
// 还原到 matmul 输入；token_embd 查表后做逆变换。文件内不出现 sn_* 调用。
#pragma once

#include "selenode/channel/text_channel.h"
#include "selenode/foundation/backend.h"
#include "selenode/foundation/context.h"
#include "selenode/foundation/tensor.h"
#include "selenode/model/bpe_tokenizer.h"
#include "selenode/model/chat_template.h"
#include "selenode/model/kv_snapshot.h"
#include "selenode/model/qwen3vl_vision.h"

#include <atomic>
#include <cstdint>
#include <functional>
#include <map>
#include <memory>
#include <random>
#include <string>
#include <unordered_set>
#include <vector>

namespace selenode::model {

struct Qwen35Config {
    int n_layers = 0;      // 主干层数（不含 MTP）
    int n_layer_all = 0;   // 含 MTP 的总层数
    int n_embd = 0;
    int n_ff = 0;
    int n_head = 0;
    int n_head_kv = 0;
    int head_dim = 0;
    int n_ctx = 0;
    int n_ctx_train = 0;
    int n_vocab = 0;
    int rope_dims = 0;
    int rope_sections[4] = {0, 0, 0, 0};
    int rope_mode = 0;
    float eps = 1e-6f;
    float rope_base = 1e7f;
    int32_t eos_token = -1;
    // Gated DeltaNet
    int ssm_conv_kernel = 4;
    int ssm_state = 128;
    int ssm_inner = 6144;
    int ssm_dt_rank = 48;
    int ssm_group = 16;
    int full_attention_interval = 4;
    bool has_mtp = false;
    // MoE（qwen35moe）
    bool has_moe = false;
    int n_expert = 0;
    int n_expert_used = 0;
    int n_ff_exp = 0;
    int n_ff_shexp = 0;
    // Hadamard 折叠
    bool hdmd_enabled = false;
    int hdmd_block = 0;
    bool hdmd_gdn_v_grouped = false;
};

class Qwen35Model final : public channel::TextChannel {
public:
    Qwen35Model();
    ~Qwen35Model() override;

    Qwen35Model(const Qwen35Model&) = delete;
    Qwen35Model& operator=(const Qwen35Model&) = delete;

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
    int32_t bos_token() const override { return tokenizer_ ? tokenizer_->config().bos : -1; }

    bool supports_vision() const override { return vision_ != nullptr; }
    channel::Status encode_image(const channel::ImageInput& image,
                                 channel::MediaEmbedding* out) override;
    channel::Status media_tokens(channel::MediaTokens* out) const override;

    channel::Status generate_tokens(const std::vector<int32_t>& prompt, int max_tokens,
                                    const channel::SamplingConfig& sampling,
                                    channel::GenerateResult* out);
    // 验收辅助：返回整段 prompt 最后一个位置的词表 logits。
    channel::Status compute_logits(const std::vector<int32_t>& prompt, std::vector<float>* logits);

    const Qwen35Config& config() const { return cfg_; }
    const std::string& backend() const { return backend_name_; }
    size_t snapshot_entries() const { return snapshots_.entries(); }
    // 全注意力层与 MTP 层的 KV 缓存总字节数（按实际 dtype 计算）。
    size_t kv_cache_bytes() const { return kv_bytes_; }

private:
    struct Layer {
        bool recurrent = false;
        Tensor attn_norm;
        Tensor attn_post_norm;
        // 全注意力
        Tensor attn_q;
        Tensor attn_k;
        Tensor attn_v;
        Tensor attn_output;
        Tensor q_norm;
        Tensor k_norm;
        // Gated DeltaNet
        Tensor attn_qkv;
        Tensor attn_gate;
        Tensor ssm_conv1d;
        Tensor ssm_dt;
        Tensor ssm_a;
        Tensor ssm_alpha;
        Tensor ssm_beta;
        Tensor ssm_norm;
        Tensor ssm_out;
        // FFN
        Tensor ffn_gate;
        Tensor ffn_up;
        Tensor ffn_down;
        // MoE 路由与专家（qwen35moe）
        Tensor ffn_gate_inp;
        Tensor ffn_gate_inp_shexp;
        Tensor ffn_gate_exps;
        Tensor ffn_up_exps;
        Tensor ffn_down_exps;
        Tensor ffn_gate_shexp;
        Tensor ffn_up_shexp;
        Tensor ffn_down_shexp;
        // MTP 专属
        Tensor nextn_eh_proj;
        Tensor nextn_enorm;
        Tensor nextn_hnorm;
        Tensor nextn_shared_head_norm;
    };

    // MoE 的专家 GEMM 每块只读一次权重，Prompt 块越大利用率越高；
    // 32 时 1.3k token 的 prefill 只有约 120 tok/s。hybrid 下沉时用 128，
    // 兼顾显存与吞吐（dense 路径维持 32）。
    int prefill_chunk() const {
        if (backend_name_ == "cpu") {
            return 4;
        }
        return cfg_.has_moe ? 128 : 32;
    }
    int conv_dim() const { return 2 * cfg_.ssm_group * cfg_.ssm_state + cfg_.ssm_inner; }
    int embd_width() const { return cfg_.n_embd; }

    // 图像嵌入按 prompt 行号整行替换 token 嵌入；分块前填时按块切片上传。
    struct MediaRows {
        int offset = 0;
        int n = 0;
        const float* data = nullptr;
    };
    struct MediaUpload {
        Tensor tensor;
        const void* data = nullptr;
        size_t bytes = 0;
    };

    // 投机解码的状态快照。注意力层靠 KV 覆盖即可回退（被拒的位置下一轮重写），
    // DeltaNet 层的卷积/循环状态是就地推进的，必须能把「处理到第 j 个 token 时」
    // 的状态取回来：循环状态用 gated_delta_net 的 K 份快照输出，卷积状态用
    // 持久候选槽。
    struct SpecSnapshots {
        std::vector<std::vector<Tensor>> ssm;   // [layer][slot]，slot s = 回退 s 个 token
        std::vector<std::vector<Tensor>> conv;  // [layer][j]，已处理 j 个 token 后的三行
    };

    channel::Status build_positions(const std::vector<int32_t>& prompt,
                                    const std::vector<channel::MediaEmbedding>* media,
                                    std::vector<int32_t>* pos, int* next_pos) const;
    // 取前向工作区：容量不足时重建，否则重置复用（保证图节点地址稳定）。
    Context& work_context(size_t work_bytes, bool no_alloc);
    std::vector<MediaRows> slice_media(const std::vector<channel::MediaEmbedding>* media, int off,
                                       int n) const;

    Tensor build_forward(Context& ctx, const Tensor& tok, const Tensor& pos, const Tensor& mask,
                         const Tensor& kv_idx, int T, int kv_total, int p0,
                         const std::vector<MediaRows>* media,
                         std::vector<MediaUpload>* uploads, std::vector<Tensor>* writes,
                         int snapshots = 1, SpecSnapshots* spec = nullptr,
                         const float* mtp_prev_h = nullptr, Tensor* pre_norm_hidden = nullptr);
    Tensor build_mtp_block(Context& ctx, const Tensor& h_prev, const Tensor& tok,
                           const Tensor& pos, const Tensor& mask, const Tensor& kv_idx, int p0,
                           int T, int kv_total, std::vector<Tensor>* writes,
                           Tensor* hidden_out = nullptr, bool want_logits = true);
    // 用（h_{p-1}, token_p）走 MTP 块，产出对 p+1 的草稿 logits 与该块隐藏状态。
    channel::Status mtp_forward(const std::vector<float>& h_last, int32_t token, int pos,
                                std::vector<float>* logits,
                                std::vector<float>* hidden_out = nullptr);
    Tensor build_attention_layer(Context& ctx, const Layer& layer, const Tensor& x, const Tensor& pos,
                                 const Tensor& mask, const Tensor& kv_idx, int T, int kv_total,
                                 int p0, int il, std::vector<Tensor>* writes);
    Tensor build_delta_layer(Context& ctx, const Layer& layer, const Tensor& x, int T, int il,
                             std::vector<Tensor>* writes, int snapshots = 1,
                             SpecSnapshots* spec = nullptr);
    // MoE FFN：路由（softmax + top-k + 归一化）→ 专家 GEMM → 加权求和 → 共享专家。
    Tensor build_moe_ffn(Context& ctx, const Layer& layer, const Tensor& x, int T, int il);
    Tensor build_dense_ffn(Context& ctx, const Layer& layer, const Tensor& x, int T, int il,
                           const char* prefix);

    // 按 prism.hadamard 折叠还原：先乘 signs，再做分块 Hadamard；ssm_out 额外做头重排。
    Tensor hadamard_input(Context& ctx, Tensor x, const Tensor& w, const std::string& weight_name,
                          int T);
    Tensor hadamard_inverse_embedding(Context& ctx, Tensor x, int T);

    channel::Status run(const std::vector<int32_t>& tokens, int p0, const int32_t* pos,
                        bool want_logits, std::vector<float>* logits,
                        const std::vector<MediaRows>* media,
                        std::vector<MediaUpload>* uploads,
                        std::vector<float>* hidden_out = nullptr,
                        std::vector<float>* all_logits = nullptr, SpecSnapshots* spec = nullptr,
                        const float* mtp_prev_h = nullptr);
    // 验证批次结束后按接受数回退状态：keep 为保留下来的 token 数（1 + 接受的草稿数）。
    void commit_spec_state(const SpecSnapshots& spec, int T, int keep);
    channel::Status generate_range(const std::vector<int32_t>& prompt, int start, int max_tokens,
                                   const channel::SamplingConfig& sampling,
                                   const std::vector<int32_t>& stop_tokens,
                                   const std::function<bool(int32_t)>* on_token,
                                   const std::atomic<bool>* cancel,
                                   const std::vector<channel::MediaEmbedding>* media,
                                   channel::GenerateResult* out);

    // 保存/恢复上下文状态：卷积/SSM 状态固定大小，K/V 只取前 used 个 token。
    channel::Status capture_state(std::vector<uint8_t>* out, int used);
    channel::Status restore_state(const std::vector<uint8_t>& state, int used);
    // 全新生成（非续算）前把 DeltaNet 卷积/循环状态清零。
    void reset_recurrent_state();
    void park_snapshots();
    int32_t sample(const std::vector<float>& logits, const channel::SamplingConfig& sampling,
                   const std::vector<int32_t>& generated);

    std::unique_ptr<BpeTokenizer> tokenizer_;
    std::unique_ptr<ChatTemplate> chat_template_;
    std::string chat_template_error_;
    std::unique_ptr<Qwen3VLVisionEncoder> vision_;
    int32_t media_begin_token_ = -1;
    int32_t media_end_token_ = -1;
    int32_t media_placeholder_token_ = 0;
    std::unique_ptr<Context> weights_;
    // 显存放不下时按层下沉的专家权重（qwen35moe）：与 weights_ 分开分配，
    // 由 sn_backend_sched 的 CPU 分支执行。
    std::unique_ptr<Context> host_weights_;
    std::unique_ptr<Context> state_ctx_;
    // 整层下沉时的状态（KV / DeltaNet）主机侧上下文与缓冲。
    std::unique_ptr<Context> host_state_ctx_;
    std::unique_ptr<Context> work_;
    // MTP 草稿前向的独立工作区；复用同一实例才能让图节点地址稳定、命中 CUDA 图。
    std::unique_ptr<Context> mtp_work_;
    SharedBackend gpu_;
    SharedBackend cpu_;
    Buffer weights_buf_;
    Buffer host_weights_buf_;
    Buffer state_buf_;
    Buffer host_state_buf_;
    std::unique_ptr<Scheduler> sched_;
    bool sched_reserved_ = false;
    std::string backend_name_ = "cpu";

    std::string fingerprint_;
    KvSnapshotCache snapshots_;
    std::string session_key_;
    std::vector<int32_t> session_tokens_;
    uint64_t session_media_ = 0;
    int session_priority_ = 0;
    bool session_valid_ = false;

    Tensor token_embd_;
    Tensor output_norm_;
    Tensor output_;
    std::vector<Layer> layers_;

    // 持久状态：全注意力层 KV、DeltaNet 卷积/循环状态、MTP KV。
    std::vector<Tensor> k_caches_;
    std::vector<Tensor> v_caches_;
    std::vector<Tensor> conv_states_;
    std::vector<Tensor> ssm_states_;
    // 投机解码的卷积候选槽：每层预留（草稿上限 + 2）份「已处理 j 个 token」的三行状态
    // （验证批次最多草稿上限 + 1 个 token，j 取 0..T 共 T+1 份）。
    std::vector<Tensor> spec_conv_;
    // 投机解码的循环状态候选槽：每层（草稿上限 + 1）份 DeltaNet 状态
    // （slot s = 回退 s 个 token，s 取 0..T-1）。
    // 工作区里的 gdn 输出在整图算完后会被后续层复用，必须在图内拷进持久槽再回退。
    std::vector<Tensor> spec_ssm_;
    static constexpr int kSpecMaxDraft = 4;

    // Hadamard 旋转与 signs（F32，按 block/宽度组织）。
    Tensor hdmd_rot_;
    std::map<int, Tensor> hdmd_signs_;
    std::unordered_set<std::string> folded_weights_;
    bool token_embd_folded_ = false;

    Qwen35Config cfg_;
    // 元数据前缀：dense 为 qwen35，MoE 为 qwen35moe。
    std::string meta_prefix_ = "qwen35";
    // 显存放不下时整层下沉：前 gpu_layers_ 层留在显存，其余层连同状态放到主机内存。
    int gpu_layers_ = 0;
    DType kv_k_type_ = DType::F16;
    DType kv_v_type_ = DType::F16;
    size_t kv_bytes_ = 0;
    std::string pooling_ = "mean";
    bool normalize_ = true;
    bool embedding_ = false;
    int threads_ = 0;
    bool mtp_active_ = false;
    int mtp_draft_max_ = 0;
    std::mt19937 rng_{0xC0FFEEu};
};

} // namespace selenode::model


