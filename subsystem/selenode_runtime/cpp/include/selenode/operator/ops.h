// 算子：每个函数只把一个 sn 节点挂到上下文，不隐藏后端差异。
// 模型层（model/）通过这里组图，禁止直接出现 sn_* 调用。
#pragma once

#include "selenode/foundation/context.h"
#include "selenode/foundation/tensor.h"

#include <cstdint>

namespace selenode::op {

Tensor add(Context& ctx, Tensor a, Tensor b, const char* name = nullptr);
Tensor mul(Context& ctx, Tensor a, Tensor b, const char* name = nullptr);
Tensor scale(Context& ctx, Tensor a, float factor, const char* name = nullptr);
Tensor matmul(Context& ctx, Tensor a, Tensor b, const char* name = nullptr);
Tensor rms_norm(Context& ctx, Tensor a, float eps, const char* name = nullptr);
// 标准 LayerNorm（按 ne0 归一化，含均值），配合 mul/add 施加仿射权重。
Tensor norm(Context& ctx, Tensor a, float eps, const char* name = nullptr);
// 图像分块：kernel 只提供形状 [kw, kh, c]，a 为 [w, h, c]。
// dst 与 sn_conv_2d 一致：参考实现把卷积块量化到 F16 后再做 matmul。
Tensor im2col(Context& ctx, Tensor kernel, Tensor a, int s0, int s1, int p0, int p1, int d0,
              int d1, bool is_2d, const char* name = nullptr, DType dst = DType::F32);
Tensor softmax(Context& ctx, Tensor a, const char* name = nullptr);
// 带缩放的 softmax（注意力：softmax(q*k^T * scale)）。
Tensor softmax_scaled(Context& ctx, Tensor a, float scale, const char* name = nullptr);
Tensor silu(Context& ctx, Tensor a, const char* name = nullptr);
Tensor gelu(Context& ctx, Tensor a, const char* name = nullptr);
// 精确 erf 版 GELU（视觉塔与音频塔的参考实现口径）。
Tensor gelu_erf(Context& ctx, Tensor a, const char* name = nullptr);
// 类型转换（视觉注意力需要把 K/V 转到 F16 再走 flash attention）。
Tensor cast(Context& ctx, Tensor a, DType type, const char* name = nullptr);
Tensor tanh(Context& ctx, Tensor a, const char* name = nullptr);
Tensor sigmoid(Context& ctx, Tensor a, const char* name = nullptr);
Tensor softplus(Context& ctx, Tensor a, const char* name = nullptr);
Tensor get_rows(Context& ctx, Tensor table, Tensor ids, const char* name = nullptr);
// 沿 ne0 拼接两个二维张量（行数相同）。
Tensor concat(Context& ctx, Tensor a, Tensor b, const char* name = nullptr);
// 沿 ne1（token 轴）拼接：其余维度必须相同。
Tensor concat_tokens(Context& ctx, Tensor a, Tensor b, const char* name = nullptr);
// 逐行取前 k 个最大值的下标（MoE 路由）。
Tensor top_k(Context& ctx, Tensor a, int k, const char* name = nullptr);
// 按 ids 选择专家的矩阵乘：as [ne0, ne1, n_expert]、b [ne0, 1, T]、ids [k, T]，
// 输出 [ne1, k, T]。
Tensor mul_mat_id(Context& ctx, Tensor as, Tensor b, Tensor ids, const char* name = nullptr);
// 沿 ne1 求和（MoE 权重归一化与专家输出聚合）。
Tensor sum_rows(Context& ctx, Tensor a, const char* name = nullptr);
Tensor div(Context& ctx, Tensor a, Tensor b, const char* name = nullptr);
Tensor clamp(Context& ctx, Tensor a, float min, float max, const char* name = nullptr);
Tensor abs(Context& ctx, Tensor a, const char* name = nullptr);
Tensor sgn(Context& ctx, Tensor a, const char* name = nullptr);
Tensor sqrt(Context& ctx, Tensor a, const char* name = nullptr);
// 把 a 重复到指定三维形状（超连接的门控权重与 PLE 的逐流广播）。
Tensor repeat_to(Context& ctx, Tensor a, int64_t ne0, int64_t ne1, int64_t ne2,
                 const char* name = nullptr);

// sn rope mode：NORMAL / NEOX / MROPE / VISION / IMROPE。
enum class RopeType : int {
    Normal = 0,
    NeoX = 2,
    MRoPE = 8,
    Vision = 24,
    IMRoPE = 40,
};

struct RopeConfig {
    int n_dims = 0;          // 参与旋转的维度，必须为偶数
    RopeType type = RopeType::Normal;
    int n_ctx_orig = 4096;   // 训练上下文长度（YaRN 校正用）
    float freq_base = 10000.0f;
    float freq_scale = 1.0f;
    float ext_factor = 0.0f;
    float attn_factor = 1.0f;
    float beta_fast = 0.0f;
    float beta_slow = 0.0f;
    // 可选的逐频率缩放因子（F32，长度 n_dims/2）；使用全注意力的层需要传入。
    Tensor factors;
};

Tensor rope(Context& ctx, Tensor a, Tensor pos, const RopeConfig& cfg, const char* name = nullptr);

// 多段 RoPE（MRoPE）：sections 为各轴维度段，mode 通常取 SN_ROPE_TYPE_MROPE。
struct RopeMultiConfig {
    int n_dims = 0;
    int sections[4] = {0, 0, 0, 0};
    RopeType type = RopeType::Normal;
    int n_ctx_orig = 4096;
    float freq_base = 10000.0f;
    float freq_scale = 1.0f;
    float ext_factor = 0.0f;
    float attn_factor = 1.0f;
    float beta_fast = 0.0f;
    float beta_slow = 0.0f;
};

Tensor rope_multi(Context& ctx, Tensor a, Tensor pos, const RopeMultiConfig& cfg,
                  const char* name = nullptr);

Tensor view_1d(Context& ctx, Tensor a, int64_t ne0, size_t offset, const char* name = nullptr);
Tensor view_2d(Context& ctx, Tensor a, int64_t ne0, int64_t ne1, size_t nb1, size_t offset,
               const char* name = nullptr);
Tensor view_3d(Context& ctx, Tensor a, int64_t ne0, int64_t ne1, int64_t ne2, size_t nb1,
               size_t nb2, size_t offset, const char* name = nullptr);
Tensor view_4d(Context& ctx, Tensor a, int64_t ne0, int64_t ne1, int64_t ne2, int64_t ne3,
               size_t nb1, size_t nb2, size_t nb3, size_t offset, const char* name = nullptr);
// 把 src 写入 dst（dst 通常是 KV cache 的视图），返回 dst 视图节点。
Tensor cpy(Context& ctx, Tensor src, Tensor dst, const char* name = nullptr);
// 按行号把 src 的行写进 cache 的对应行，返回 cache 视图节点。
// cache: [row, n_rows]（KV cache 的二维视图）  src: [row, n_new]  idx: [n_new] I64
//
// 与 cpy + view 偏移的区别：写入位置由索引张量的内容表达，节点自身的形状与
// 源张量地址逐 token 不变，后端才能把整步计算回放成一张 CUDA 图。
Tensor set_rows(Context& ctx, Tensor cache, Tensor src, Tensor idx, const char* name = nullptr);
// 把 src 的 [ne0, ne1] 行块写到 a 的 offset 处，返回与 a 同形的新节点；
// 与 cpy 不同，结果保留 a 的完整形状，便于继续参与前向。
Tensor set_2d(Context& ctx, Tensor a, Tensor src, size_t nb1, size_t offset,
              const char* name = nullptr);

// q: [head_dim, n_tokens, n_head]  k/v: [head_dim, n_kv, n_kv_head]
// mask: [n_kv, n_tokens]（0 / -inf）  res: [head_dim, n_head, n_tokens]
Tensor flash_attn_ext(Context& ctx, Tensor q, Tensor k, Tensor v, Tensor mask, float scale,
                      float max_bias = 0.0f, float logit_softcap = 0.0f,
                      const char* name = nullptr);
// 同 flash_attn_ext，但 K/V 按 kv_rows（I32 行号，负值为填充）读取缓存行。
// 参考实现用该形式在 CUDA 上走 MMA 内核，数值路径与稠密形式不同。
Tensor flash_attn_ext_rows(Context& ctx, Tensor q, Tensor k, Tensor v, Tensor mask, Tensor kv_rows,
                           float scale, float max_bias = 0.0f, float logit_softcap = 0.0f,
                           const char* name = nullptr);
// 注意力节点的有限 KV 上界与 F32 累加，和参考图的设置保持一致。
void flash_attn_ext_set_n_kv_max(Tensor t, int32_t n_kv_max);
void flash_attn_ext_set_acc_f32(Tensor t);

// DSA lightning indexer：q [n_embd, n_head, n_batch, ne3]、k [n_embd, 1, n_kv, ne3]、
// weights [n_head, n_batch, 1, ne3]（已预乘缩放）、mask [n_kv, n_batch, 1, ne33]（F16），
// 结果 [n_kv, n_batch, 1, ne3]，逐头 relu(q·k) 加权求和后叠加掩码。
Tensor lightning_indexer(Context& ctx, Tensor q, Tensor k, Tensor weights, Tensor mask,
                         const char* name = nullptr);
// 稀疏注意力掩码：只在选中项（blocks 给出的成员 cell）与 extra 列出的 cell 处保留 mask 的
// 有限值，其余置 -inf；选中项的 score 为 -inf 时视为无效跳过。
Tensor top_k_mask(Context& ctx, Tensor mask, Tensor top_k, Tensor score, Tensor blocks, Tensor extra,
                  const char* name = nullptr);
Tensor reshape_2d(Context& ctx, Tensor a, int64_t ne0, int64_t ne1, const char* name = nullptr);
Tensor reshape_3d(Context& ctx, Tensor a, int64_t ne0, int64_t ne1, int64_t ne2,
                  const char* name = nullptr);
Tensor reshape_4d(Context& ctx, Tensor a, int64_t ne0, int64_t ne1, int64_t ne2, int64_t ne3,
                  const char* name = nullptr);

// Mamba/DeltaNet 短卷积：sx 为 [d_conv-1+n_tokens, channels, n_seqs]，
// c 为 [d_conv, channels]，输出 [channels, n_tokens, n_seqs]。
Tensor ssm_conv(Context& ctx, Tensor sx, Tensor c, const char* name = nullptr);
// gated delta net：q/k [S_k,H_k,T,B]、v [S_v,H_v,T,B]、g [1 或 S_v,H_v,T,B]、
// beta [1,H_v,T,B]、state [S_v,S_v,H_v,B]；K=1 时输出 scores 后接新状态。
Tensor gated_delta_net(Context& ctx, Tensor q, Tensor k, Tensor v, Tensor g, Tensor beta,
                       Tensor state, int64_t K, const char* name = nullptr);
// Qwen4 hyper-connection 的门控流均值与 identity-comb 残差回写。
Tensor dsv4_hc_pre_gated(Context& ctx, Tensor x, Tensor gate, float scale,
                         const char* name = nullptr);
Tensor dsv4_hc_post(Context& ctx, Tensor x, Tensor residual, Tensor post,
                    const char* name = nullptr);
Tensor permute(Context& ctx, Tensor a, int axis0, int axis1, int axis2, int axis3,
               const char* name = nullptr);
Tensor transpose(Context& ctx, Tensor a, const char* name = nullptr);
Tensor cont(Context& ctx, Tensor a, const char* name = nullptr);

} // namespace selenode::op
