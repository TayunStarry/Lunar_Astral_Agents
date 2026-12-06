#ifndef SELENODE_GRAPH_TOOLS_H
#define SELENODE_GRAPH_TOOLS_H

// 图内省工具：节点/叶子列表与使用计数。
// 供图像引擎的分段执行器读取图结构、复制使用计数，不对外暴露内核内部布局。

#include "selenode_kernel.h"

#ifdef __cplusplus
extern "C" {
#endif

SN_API int sn_graph_n_leafs(struct sn_cgraph * cgraph);

// i < 0 时按 leafs[n_leafs + i] 取。
SN_API struct sn_tensor * sn_graph_leaf(struct sn_cgraph * cgraph, int i);

// 只登记叶子元数据，不遍历依赖。
SN_API void sn_graph_add_leaf(struct sn_cgraph * cgraph, struct sn_tensor * tensor);

// 未被图登记的张量返回 0。
SN_API int32_t sn_graph_use_count(const struct sn_cgraph * cgraph, const struct sn_tensor * tensor);

typedef struct sn_tensor * (*sn_graph_tensor_map_fn)(const struct sn_tensor * tensor, void * user_data);

// 复制节点/叶子顺序与使用计数（含图外消费者）。映射必须单射，可以为依赖闭包中不在
// 节点/叶子列表内的张量返回 NULL。目标图不得带梯度且容量足够，源与目标必须不同。
SN_API bool sn_graph_cpy_mapped(const struct sn_cgraph * src,
                                struct sn_cgraph * dst,
                                sn_graph_tensor_map_fn map,
                                void * user_data);

// 只按目标图已有的节点/叶子复制使用计数，其它元数据不变。
SN_API bool sn_graph_cpy_use_counts(const struct sn_cgraph * src, struct sn_cgraph * dst);

#ifdef __cplusplus
}
#endif

#endif
