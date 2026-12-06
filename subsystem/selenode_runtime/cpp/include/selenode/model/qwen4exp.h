// Qwen4exp（Hyper-Connection 混合通道）：Gated DeltaNet + 全注意力（q-gate / MRoPE）
// + 超连接残余流 + MoE（含共享专家）+ 可选 MTP 块。
//
// 与 qwen35 的结构差异集中在三处：
//   1. 残余流不是单条 [n_embd, T]，而是 hc 条并行流 [n_embd, hc, T]，
//      层归一化由「超连接混合器」取代（grouped RMSNorm + 低秩 gate + inject）；
//      最后一层之后同样用混合器做输出归一化，文件里没有 output_norm。
//   2. 全注意力层的 q 投影一次输出 q|gate（逐头交错），注意力输出按 gate 的
//      sigmoid 门控。
//   3. 线性注意力层沿用 qwen35 的 GDN 图，但 beta/alpha 与 qkv/gate 可以是
//      融合权重，卷积历史多占一行循环状态。
//
// 本阶段（第二阶段）已接入超连接前向与 PLE n-gram（Engram）：
//   残余流 [n_embd, hc, T] 由超连接混合器取代层归一化，两次混合（注意力前、MoE 前）
//   各给出 [n_embd, T] 的输入与 [hc, T] 的注入权重；输出端同样用它做归一化。
//   PLE 的哈希行在主机侧按 n-gram 计算，表按行从内存映射反量化，不进权重上下文。
// MTP 块（第四阶段）：主干在最终混合器之前给出 hc 宽残余 [n_embd, hc, T]，
// MTP 块按每流取 [enorm(e) ; hnorm(h)] 投到 [n_embd, hc, T]，再走一层 QSA 全注意力
// 与 MoE，最后用它自己的 hc 头混合器做输出归一化。投机解码以该块为草稿器，
// 验证批次用增量快照回退 DeltaNet 与 PLE 卷积历史。
#pragma once

#include "selenode/channel/text_channel.h"
#include "selenode/foundation/backend.h"
#include "selenode/foundation/context.h"
#include "selenode/foundation/gguf_file.h"
#include "selenode/foundation/tensor.h"
#include "selenode/model/bpe_tokenizer.h"
#include "selenode/model/chat_template.h"
#include "selenode/model/kv_snapshot.h"
#include "selenode/model/qwen3vl_vision.h"
#include <array>
#include <cstdint>
#include <cstdlib>
#include <memory>
#include <random>
#include <string>
#include <utility>
#include <vector>

namespace selenode::model {

struct Qwen4ExpConfig {
    int n_layers = 0;     // 主干层数（不含 MTP）
    int n_layer_all = 0;  // 含 MTP 的总层数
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
    float eps = 1e-6f;
    float rope_base = 1e7f;
    float attention_scale = 0.0f;  // 0 表示 1/sqrt(head_dim)
    int32_t eos_token = -1;

    // Gated DeltaNet（线性注意力层）
    int ssm_conv_kernel = 4;
    int ssm_state = 128;
    int ssm_inner = 4096;
    int ssm_dt_rank = 32;
    int ssm_group = 16;
    int full_attention_interval = 4;

    // 超连接：每条残余流的宽度仍为 n_embd，流数为 hc，低秩维度 hc_low_rank。
    int hc = 1;
    int hc_low_rank = 0;
    int n_embd_out() const { return hc * n_embd; }

    // DSA indexer / QSA
    int indexer_n_head = 0;
    int indexer_head_size = 0;
    int indexer_top_k = 0;
    int indexer_kpool = 0;
    std::vector<int> compress_ratios;
    // 该层是否走 QSA：全注意力层且压缩比大于 0。
    bool is_qsa(int il) const {
        if (il < 0 || static_cast<size_t>(il) >= compress_ratios.size() || is_recurrent(il)) {
            return false;
        }
        return compress_ratios[static_cast<size_t>(il)] > 0;
    }

    // PLE n-gram 哈希嵌入（第二阶段接入）
    std::vector<int> ple_layers;
    int ple_ngram_size = 0;
    int ple_heads_per_ngram = 0;
    int ple_conv_kernel = 0;
    int32_t ple_eos_token_id = -1;
    int32_t ple_image_token_id = 0;
    int n_embd_per_layer = 0;
    int ple_n_heads = 0;
    int ple_head_dim = 0;
    std::vector<uint64_t> ple_layer_multipliers;
    std::vector<uint32_t> ple_head_offsets;
    std::vector<uint32_t> ple_head_vocab_sizes;

    // MoE
    int n_expert = 0;
    int n_expert_used = 0;
    int n_ff_exp = 0;
    int n_ff_shexp = 0;

    bool has_mtp = false;
    // 每层是否为线性注意力（true）或全注意力（false）。
    std::vector<bool> recurrent;
    bool is_recurrent(int il) const {
        return il >= 0 && static_cast<size_t>(il) < recurrent.size() &&
               recurrent[static_cast<size_t>(il)];
    }
    bool is_ple(int il) const {
        for (int layer : ple_layers) {
            if (layer == il) {
                return true;
            }
        }
        return false;
    }
};

class Qwen4ExpModel final : public channel::TextChannel {
public:
    Qwen4ExpModel();
    ~Qwen4ExpModel() override;

    Qwen4ExpModel(const Qwen4ExpModel&) = delete;
    Qwen4ExpModel& operator=(const Qwen4ExpModel&) = delete;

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
    int32_t eot_token() const override { return cfg_.eos_token; }

    bool supports_vision() const override { return vision_ != nullptr; }
    channel::Status encode_image(const channel::ImageInput& image,
                                 channel::MediaEmbedding* out) override;
    channel::Status media_tokens(channel::MediaTokens* out) const override;

    const Qwen4ExpConfig& config() const { return cfg_; }
    const std::string& backend() const { return backend_name_; }
    size_t snapshot_entries() const { return snapshots_.entries(); }
    size_t kv_cache_bytes() const { return kv_bytes_; }
    // 验收辅助：返回整段 prompt 最后一个位置的词表 logits。
    channel::Status compute_logits(const std::vector<int32_t>& prompt, std::vector<float>* logits);
    // 验收辅助：按位置返回 logits，布局为 [位置][词表]（用于定位逐位置分叉）。
    channel::Status compute_all_logits(const std::vector<int32_t>& prompt, std::vector<float>* logits);
    // 验收辅助：改写 prefill 分块大小（0 表示按后端默认）。
    void set_prefill_chunk(int chunk) { prefill_chunk_override_ = chunk; }
    // 验收辅助：改写投机草稿上限（0 关闭），用于对照「投机 vs 逐 token」的等价性。
    void set_spec_draft_max(int n) {
        mtp_draft_max_ = n;
        mtp_active_ = cfg_.has_mtp && n > 0;
    }
    bool spec_active() const { return mtp_active_; }
    // 绑定结果自检：返回缺失/多余张量的摘要（供验收程序打印）。
    std::string tensor_report() const;

private:
    struct Layer {
        bool recurrent = false;

        // 超连接混合器（每层两个：token mixer 前、MoE 前）
        Tensor hc_attn_norm;  // [n_embd, hc]
        // 同一份字节按 [n_embd, hc, 1] 单独建张量（llama 的 TENSOR_ALLOW_RESHAPE）：
        // 视图拿不到权重标记，调度器会把它当激活张量搬到显卡上。
        Tensor hc_attn_gamma;
        Tensor hc_ffn_gamma;
        Tensor hc_attn_up;    // [hc_low_rank, hc*n_embd]
        Tensor hc_attn_down;  // [hc*n_embd, hc_low_rank]（融合档缺失）
        Tensor hc_attn_inject;  // [hc*n_embd, hc]（融合档缺失）
        Tensor hc_attn_down_inject;  // [hc*n_embd, hc_low_rank + hc]
        Tensor hc_ffn_norm;
        Tensor hc_ffn_up;
        Tensor hc_ffn_down;
        Tensor hc_ffn_inject;
        Tensor hc_ffn_down_inject;

        // 全注意力
        Tensor attn_q;  // [n_embd, head_dim*n_head*2]（q | gate 逐头交错）
        Tensor attn_k;
        Tensor attn_v;
        Tensor attn_output;
        Tensor q_norm;
        Tensor k_norm;

        // DSA indexer（第三阶段）
        Tensor index_q_proj;
        Tensor index_k_proj;
        Tensor index_q_norm;
        Tensor index_k_norm;

        // 线性注意力（GDN）
        Tensor attn_qkv_z;   // 融合：qkv | z
        Tensor attn_qkv;
        Tensor attn_gate;
        Tensor ssm_conv1d;
        Tensor ssm_dt;
        Tensor ssm_a;
        Tensor ssm_beta_alpha_cat;  // 融合：beta | alpha
        Tensor ssm_beta;
        Tensor ssm_alpha;
        Tensor ssm_norm;
        Tensor ssm_out;

        // PLE（第二阶段）
        Tensor ple_key;
        Tensor ple_value;
        Tensor ple_norm_key;
        Tensor ple_norm_query;
        Tensor ple_norm_conv;
        Tensor ple_conv1d;

        // MoE + 共享专家
        Tensor ffn_gate_inp;
        Tensor ffn_gate_up_exps;  // 融合档
        Tensor ffn_gate_exps;
        Tensor ffn_up_exps;
        Tensor ffn_down_exps;
        Tensor ffn_gate_inp_shexp;
        Tensor ffn_gate_shexp;
        Tensor ffn_up_shexp;
        Tensor ffn_down_shexp;

        // MTP（第四阶段）
        Tensor nextn_eh_proj;
        Tensor nextn_enorm;
        Tensor nextn_hnorm;
        Tensor nextn_hc_head_norm;
        Tensor nextn_hc_head_down;
        Tensor nextn_hc_head_up;
    };

    channel::Status load_hparams(const GgufFile& file);
    void bind_tensors(GgufFile& file, bool use_gpu);
    // 该层是否实际走 QSA 稀疏掩码；关闭 QSA 或缺少索引器状态时仍需稠密回退掩码。
    bool qsa_enabled_for_layer(int il) const;
    // 主干（以及可选的 MTP 层）是否有任一注意力层需要稠密掩码。
    bool dense_mask_required(bool include_mtp) const;

    // 超连接混合器的两个输出：喂给 token mixer / MoE 的 [n_embd, T] 流，
    // 以及回写残余流用的 [hc, T] 注入权重（融合档取自同一次 matmul 的后 hc 行）。
    struct HcMix {
        Tensor cur;
        Tensor inject;
    };

    // QSA（DSA indexer）单批的主机侧输入：池成员、写回行号、位置、可见性掩码与尾部 cell。
    // 结构只取决于 (p0, T)，与层无关，因此每批算一次。
    struct QsaBatch {
        int n_pool = 0;      // 图里使用的池数量（含补齐与哑元，至少 1）
        int n_pool_real = 0; // 本批结束时真正完成的池数量
        int n_new = 0;       // 本批需要重算的池数量（含补齐，至少 1）
        int n_top_pool = 0;  // 每个 token 选择的池数量
        int n_sel = 0;       // 每个 token 最多保留的 cell 数量
        std::vector<int32_t> new_cells;    // [n_new * kpool]
        std::vector<int64_t> new_rep;      // [n_new]
        std::vector<int32_t> new_pos;      // [4 * n_new]
        std::vector<sn_fp16_t> pool_mask;  // [n_pool, T]
        std::vector<int32_t> pool_idxs;    // [kpool, n_pool]
        std::vector<int32_t> tail_idxs;    // [kpool - 1, T]
        std::vector<float> weights;        // [indexer_n_head, T]
        // 与上面各数组一一对应的图节点，建图时创建、计算前灌入。
        Tensor t_new_cells;
        Tensor t_new_rep;
        Tensor t_new_pos;
        Tensor t_pool_mask;
        Tensor t_pool_idxs;
        Tensor t_tail;
        Tensor t_weights;
        Tensor t_mask_base;
    };

    // 投机解码的状态快照。注意力层靠 KV 覆盖即可回退（被拒位置下一轮重写、掩码不读），
    // 池表只从原始 key 重算，因此也不需要回退；DeltaNet 的卷积/循环状态与 PLE 的
    // 膨胀卷积历史是就地推进的，必须能把「处理到第 j 个 token 时」的状态取回来。
    struct SpecSnapshots {
        std::vector<std::vector<Tensor>> ssm;   // [layer][slot]，slot s = 回退 s 个 token
        std::vector<std::vector<Tensor>> conv;  // [layer][j]，已处理 j 个 token 后的三行
        std::vector<std::vector<Tensor>> ple;   // [layer][j]，已处理 j 个 token 后的卷积历史
    };
    static constexpr int kSpecMaxDraft = 4;

    // 图像嵌入按 prompt 行号整行替换 token 嵌入；分块前向时按块切片上传。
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

    channel::Status build_positions(const std::vector<int32_t>& prompt,
                                    const std::vector<channel::MediaEmbedding>* media,
                                    std::vector<int32_t>* pos, int* next_pos) const;
    std::vector<MediaRows> slice_media(const std::vector<channel::MediaEmbedding>* media, int off,
                                       int n) const;

    int conv_dim() const { return 2 * cfg_.ssm_group * cfg_.ssm_state + cfg_.ssm_inner; }
    int prefill_chunk() const {
        if (prefill_chunk_override_ > 0) {
            return prefill_chunk_override_;
        }
        return backend_name_ == "cpu" ? 4 : 32;
    }

    // 取前向工作区：容量不足时重建，否则重置复用（保证图节点地址稳定）。
    Context& work_context(size_t work_bytes, bool no_alloc);

    HcMix build_hc_mix(Context& ctx, const Tensor& x, const Tensor& w_norm, const Tensor& w_down,
                       const Tensor& w_down_inject, const Tensor& w_up, const Tensor& w_inject,
                       int T, int il, const char* tag);
    // residual + block_out * 2*sigmoid(inject)：每条残余流各加一份带自己权重的块输出。
    // il < 0 的输出 head 按上游保留展开图，不使用融合节点。
    Tensor build_hc_combine(Context& ctx, const Tensor& residual, const Tensor& block_out,
                            const Tensor& inject, int T, int il, const char* tag);
    Tensor build_attention_layer(Context& ctx, const Layer& layer, const Tensor& x,
                                 const Tensor& pos, const Tensor& mask, const Tensor& kv_idx,
                                 int T, int kv_total, int kv_len, int il, QsaBatch* qsa,
                                 std::vector<Tensor>* writes);
    // QSA：写原始 key、重算新池、打分并挑出 top-k 池，产出一张稀疏注意力掩码 [kv_len, T]。
    Tensor build_qsa_mask(Context& ctx, const Layer& layer, const Tensor& x, const Tensor& pos,
                          const Tensor& kv_idx, int T, int kv_len, int il, QsaBatch& qsa,
                          std::vector<Tensor>* writes);
    // 按 (p0, T) 填 QsaBatch 的主机数组（池布局、可见性、尾部 cell）。
    void build_qsa_batch(int p0, int T, QsaBatch* out);
    // 为一批前向创建 QSA 的输入节点（主机数组在 run 里灌入）。
    void create_qsa_tensors(Context& ctx, int T, int kv_len, QsaBatch* out);
    Tensor build_delta_layer(Context& ctx, const Layer& layer, const Tensor& x, int T, int il,
                             std::vector<Tensor>* writes, int snapshots = 1,
                             SpecSnapshots* spec = nullptr);
    Tensor build_moe_ffn(Context& ctx, const Layer& layer, const Tensor& x, int T);
    // Engram：n-gram 哈希 → 按行反量化的嵌入 → 门控注入残余流。
    Tensor build_ple_layer(Context& ctx, const Layer& layer, const Tensor& emb, const Tensor& res,
                           int T, int il, std::vector<Tensor>* writes, int snapshots = 1,
                           SpecSnapshots* spec = nullptr);
    // 主机侧算 n-gram 行号并按行反量化，写出 [ple_head_dim*n_heads, T] 的 F32 嵌入。
    channel::Status build_ple_embd(const int32_t* tokens, int T, int p0, float* out);

    // MTP 块：h_prev 为 hc 宽残余 [n_embd, hc, T]，输出仍是 hc 宽（h_out），
    // want_logits 时再经最终 hc 头混合器与词表投影给出草稿 logits。
    Tensor build_mtp_block(Context& ctx, const Tensor& h_prev, const Tensor& tok,
                           const Tensor& pos, const Tensor& mask, const Tensor& kv_idx, int p0,
                           int T, int kv_total, std::vector<Tensor>* writes, Tensor* h_out,
                           bool want_logits);
    // 用（h_{p-1}, token_p）走 MTP 块，给出对 p+1 的草稿 logits 与该块的 hc 宽隐藏状态。
    channel::Status mtp_forward(const std::vector<float>& h_last, int32_t token, int pos,
                                std::vector<float>* logits,
                                std::vector<float>* hidden_out = nullptr);

    Tensor build_forward(Context& ctx, const Tensor& tok, const Tensor& pos, const Tensor& mask,
                         const Tensor& kv_idx, int T, int kv_total, int kv_len, int p0,
                         const float* ple_embd, Tensor* ple_tensor,
                         const std::vector<MediaRows>* media, std::vector<MediaUpload>* uploads,
                         std::vector<Tensor>* writes,
                         Tensor* h_nextn, int snapshots = 1, SpecSnapshots* spec = nullptr);
    // hidden_out 为整批 [n_embd*hc, T] 的 hc 宽残余（MTP 的输入）；all_logits 为
    // 整批 [n_vocab, T] 的词表投影（验证批次逐位置比对草稿）。
    channel::Status run(const std::vector<int32_t>& tokens, int p0, const int32_t* pos,
                        bool want_logits, std::vector<float>* logits,
                        const std::vector<MediaRows>* media, std::vector<MediaUpload>* uploads,
                        std::vector<float>* hidden_out = nullptr,
                        std::vector<float>* all_logits = nullptr,
                        SpecSnapshots* spec = nullptr, const float* mtp_prev_h = nullptr);
    // 验证批次结束后按接受数回退状态：keep 为保留下来的 token 数（1 + 接受的草稿数）。
    void commit_spec_state(const SpecSnapshots& spec, int T, int keep);
    // 全新生成（非续算）前把线性注意力状态与 PLE 卷积历史清零。
    void reset_recurrent_state();
    // ---- 前缀复用 ----
    // 循环状态（卷积/SSM/PLE 历史/QSA 池表）是「到某位置为止的摘要」，不能截断到更短的
    // 前缀，因此只在「新 prompt 完整覆盖状态 token 序列」时复用。检查点在 prefill 末尾
    // 抓取，连同末位 logits 与 MTP 历史一起保存；全量命中时直接接着解码。
    channel::Status capture_state(std::vector<uint8_t>* out, int used,
                                  const std::vector<float>& logits,
                                  const std::vector<float>* hidden);
    channel::Status restore_state(const std::vector<uint8_t>& state, int used,
                                  std::vector<float>* logits, std::vector<float>* hidden);
    // 状态分量（顺序即快照字节序）：逐位置缓存只取前 used 个位置，其余整块定长状态。
    std::vector<std::pair<Tensor*, size_t>> state_parts(int used);
    // 把当前现场寄存为快照（换标识/卸载/一次性调用结束时调用）。
    void park_snapshots();
    int32_t sample(const std::vector<float>& logits, const channel::SamplingConfig& sampling,
                   const std::vector<int32_t>& generated);

    std::unique_ptr<BpeTokenizer> tokenizer_;
    std::unique_ptr<ChatTemplate> chat_template_;
    // 视觉投影（mmproj）：Qwen3-VL 系融合视觉塔 + qwen3vl_merger 投影。
    std::unique_ptr<Qwen3VLVisionEncoder> vision_;
    // 图像块在词表中的边界：开始标记 + n 个占位 token + 结束标记。
    int32_t media_begin_token_ = -1;
    int32_t media_end_token_ = -1;
    int32_t media_placeholder_token_ = 0;
    std::string chat_template_error_;
    // Engram 表按行从 GGUF 映射里取，映射要活到卸载（权重已复制到后端缓冲）。
    std::unique_ptr<GgufFile> gguf_;

    std::unique_ptr<Context> weights_;
    // 分层下沉：末尾 gpu_layers_ 个槽位（含 MTP/输出槽 n_layers）的权重与状态在显存，
    // 其余层整层落在主机内存；gpu_start_ 是第一个 GPU 槽位，与 llama 的 i_gpu_start 一致。
    std::unique_ptr<Context> host_weights_;
    std::unique_ptr<Context> state_ctx_;
    std::unique_ptr<Context> host_state_ctx_;
    std::unique_ptr<Context> work_;
    // MTP 草稿前向的独立工作区；复用同一实例才能让图节点地址稳定、命中 CUDA 图。
    std::unique_ptr<Context> mtp_work_;
    SharedBackend gpu_;
    SharedBackend cpu_;
    Buffer weights_buf_;
    Buffer host_weights_buf_;
    // 主机侧层的权重直接挂在内存映射上：每个张量一个只读包装缓冲，
    // 数据指针就是映射内的地址（llama 的 buffer_from_host_ptr 用法），不复制整份权重。
    std::vector<Buffer> mmap_bufs_;
    // 直挂映射时权重上下文只放元数据，ple_conv1d 的 F32 副本自己持有一块主机缓冲。
    Buffer ple_conv_buf_;
    Buffer state_buf_;
    Buffer host_state_buf_;
    std::unique_ptr<Scheduler> sched_;
    bool sched_reserved_ = false;
    int gpu_layers_ = 0;
    int gpu_start_ = 0;
    bool host_split_ = false;
    std::string backend_name_ = "cpu";

    KvSnapshotCache snapshots_;
    std::string fingerprint_;

    // 现场 session：状态覆盖的 token 序列（prompt + 已生成），同一标识的下一次请求
    // 只有「完整覆盖」才能接着算。
    bool session_valid_ = false;
    std::string session_key_;
    std::vector<int32_t> session_tokens_;
    int session_priority_ = 0;
    // prefill 末尾检查点：状态位在 prompt 长度处，tokens 即 prompt 本身。
    std::vector<uint8_t> prefix_state_;
    std::vector<int32_t> prefix_tokens_;
    bool prefix_valid_ = false;

    // 主干张量
    Tensor token_embd_;
    Tensor output_;
    Tensor hc_head_norm_;
    Tensor hc_head_down_;
    Tensor hc_head_up_;
    std::vector<Layer> layers_;

    // PLE n-gram 表（Engram）：10GB 级的行表按行取用，不进权重上下文、不常驻显存。
    // 有映射时用 ple_table_ 直接取行；无页缓存模式下没有映射，按行读文件。
    const uint8_t* ple_table_ = nullptr;
    const GgufFile::TensorInfo* ple_info_ = nullptr;
    std::vector<uint8_t> ple_row_buf_;
    // top_k_mask 只读取全 0 基底；各批复用同一份主机零数组，避免每步重新分配。
    std::vector<sn_fp16_t> qsa_mask_zeros_;
    size_t ple_row_bytes_ = 0;
    int64_t ple_rows_ = 0;
    sn_type ple_row_type_ = SN_TYPE_COUNT;
    // 卷积核按 F32 重建（文件里可能是 BF16）：[ple_conv_kernel, hc*n_embd]。
    Tensor ple_conv1d_f32_;
    // 每个 PLE 层一行卷积历史（膨胀卷积的 (kern-1)*ngram 步），属于循环状态。
    std::vector<Tensor> ple_conv_states_;
    // 已处理 token 的历史（负值为缺失，按 EOS 截断窗口）：n-gram 哈希的前驱来源。
    std::vector<int32_t> ple_hist_;
    // 本批 gather 出来的嵌入，[n_embd, T]，每批前向重建。
    std::vector<float> ple_embd_host_;

    // 持久状态：全注意力层 KV、线性注意力层卷积/循环状态
    std::vector<Tensor> k_caches_;
    std::vector<Tensor> v_caches_;
    std::vector<Tensor> conv_states_;
    std::vector<Tensor> ssm_states_;
    // QSA：索引缓存（原始 key，按 token 位置对齐）与池表（每块 pooled key 一行，
    // 末尾多留一行哑元，供补齐的池写回而不覆盖真实池）。
    std::vector<Tensor> indexer_k_;
    std::vector<Tensor> pool_table_;
    int n_pool_max_ = 0;
    QsaBatch qsa_;
    // MTP 层的位置比主干晚一个 token，池布局与尾部 cell 都不同，单独一份。
    QsaBatch qsa_mtp_;
    // 诊断：QWEN4_DUMP_SEL 生效时保存首个 QSA 层的稀疏掩码。
    std::vector<Tensor> sel_dump_;
    // 诊断：QWEN4_DUMP_RES 生效时逐层保存 hc 流均值（与参考实现的 layer_inp 对齐）。
    bool dump_res_ = false;
    std::vector<Tensor> res_dump_tensors_;
    int ple_mode_ = 1;
    // 诊断：PLE 的 key/value 投影结果。
    std::vector<Tensor> ple_key_dump_;
    std::vector<Tensor> ple_value_dump_;

    // 投机解码的持久候选槽（只在启用投机时分配）。
    std::vector<Tensor> spec_conv_;
    std::vector<Tensor> spec_ssm_;
    std::vector<Tensor> spec_ple_;

    Qwen4ExpConfig cfg_;
    std::string arch_;
    DType kv_k_type_ = DType::F16;
    DType kv_v_type_ = DType::F16;
    size_t kv_bytes_ = 0;
    int threads_ = 0;
    int prefill_chunk_override_ = 0;
    bool mtp_active_ = false;
    int mtp_draft_max_ = 0;
    std::mt19937 rng_{0xC0FFEEu};
    // 绑定过程中记下的问题（缺失张量、形状不符），load 结束前一次性汇报。
    std::vector<std::string> bind_issues_;
};

} // namespace selenode::model
