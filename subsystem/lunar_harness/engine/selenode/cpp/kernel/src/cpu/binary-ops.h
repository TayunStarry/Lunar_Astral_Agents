#pragma once

#include "common.h"

#ifdef __cplusplus
extern "C" {
#endif

void sn_compute_forward_add_non_quantized(const struct sn_compute_params * params, struct sn_tensor * dst);
void sn_compute_forward_sub(const struct sn_compute_params * params, struct sn_tensor * dst);
void sn_compute_forward_mul(const struct sn_compute_params * params, struct sn_tensor * dst);
void sn_compute_forward_div(const struct sn_compute_params * params, struct sn_tensor * dst);

#ifdef __cplusplus
}
#endif
