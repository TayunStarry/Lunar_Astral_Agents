#pragma once

#include "selenode_backend.h"

#ifdef __cplusplus
extern "C" {
#endif

// 逐专家分层：全局 (layer, expert) 热度顺序决定 VRAM 槽位，
// 其余专家保留在 CUDA mapped-host 权重池中，由内核通过设备指针直接寻址。
SN_BACKEND_API sn_backend_buffer_type_t sn_cuda_expert_host_buffer_type(void);

// expert_cache > 0：最多保留的专家 pair 数；-1：按 profile 槽位和 VRAM 预算自动；
// 0 不创建 tier。
SN_BACKEND_API struct sn_expert_tier * sn_expert_tier_init(int device, int expert_cache);
SN_BACKEND_API void sn_expert_tier_free(struct sn_expert_tier * tier);

// 读取 STRP v1：24 字节头，随后 n_ranked 个 uint16_t[2]（layer, expert），热者在前。
// 层数、专家数、版本、排名范围或 n_ranked > slots 不匹配时拒绝整个文件。
SN_BACKEND_API bool sn_expert_tier_load_profile(struct sn_expert_tier * tier, const char * path,
                                                int n_layers, int n_experts);

// 注册一个 ffn_gate/up/down_exps 三维张量。layer 是模型的实际层槽位（MTP 位于末尾）。
// 所有投影注册完成后调用 finalize；成功时每张量的 expert_table 指向其设备指针表。
SN_BACKEND_API bool sn_expert_tier_register(struct sn_expert_tier * tier, int layer,
                                            struct sn_tensor * tensor);
SN_BACKEND_API bool sn_expert_tier_finalize(struct sn_expert_tier * tier, size_t vram_budget);

// 用运行期统计出的新热度顺序重建热集：ranked 是 layer * n_experts + expert，热者在前，
// 未列出或越界的 pair 视为冷。预算沿用 finalize 时解析出的值，热集之外的专家仍在
// mapped-host 池里，重建只改变哪些 pair 驻留显存与设备指针表的内容。
SN_BACKEND_API bool sn_expert_tier_set_order(struct sn_expert_tier * tier, const uint32_t * ranked,
                                             int n_ranked);

SN_BACKEND_API int sn_expert_tier_vram_experts(struct sn_expert_tier * tier);
SN_BACKEND_API int sn_expert_tier_host_experts(struct sn_expert_tier * tier);
SN_BACKEND_API size_t sn_expert_tier_vram_bytes(struct sn_expert_tier * tier);
SN_BACKEND_API size_t sn_expert_tier_host_bytes(struct sn_expert_tier * tier);

// 增量重排热集：按新的热度排名只换掉必要的那几对（槽位大小相同时可用），
// 避免每次重排都整池重拷。返回 false 表示布局不支持增量，调用方退回整池重建。
SN_BACKEND_API bool sn_expert_tier_rerank(struct sn_expert_tier * tier, const uint32_t * ranked,
                                          int n_ranked, int max_swap);
// 取当前驻留显存的 pair 列表（flat = layer*n_experts + expert），返回写入条数。
SN_BACKEND_API int sn_expert_tier_hot_list(struct sn_expert_tier * tier, uint32_t * out, int cap);

#ifdef __cplusplus
}
#endif
