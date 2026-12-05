#include "common.cuh"
#include "selenode_kernel.h"

#include <initializer_list>

// Rows that one CUDA block handles.
#define TOPK_MOE_ROWS_PER_BLOCK 8

struct sn_cuda_topk_moe_args {
    bool sigmoid{};
    bool sqrt_softplus{};
    bool softmax{};
    bool delayed_softmax{};
    bool prob_bias{};
    bool norm{};
    bool scale{};
    int  n_groups{};     // > 0: pick experts only from the top n_group_used expert groups
    int  n_group_used{};
};

void sn_cuda_op_topk_moe(sn_backend_cuda_context &     ctx,
                           const sn_tensor *             logits,
                           sn_tensor *                   weights,
                           sn_tensor *                   ids,
                           const sn_tensor *             clamp,
                           const sn_tensor *             scale,
                           const sn_tensor *             bias,
                           const sn_cuda_topk_moe_args & args);

bool sn_cuda_should_use_topk_moe(const sn_tensor * gating_op,
                                   const sn_tensor * weights,
                                   const sn_tensor * logits,
                                   const sn_tensor * ids);
