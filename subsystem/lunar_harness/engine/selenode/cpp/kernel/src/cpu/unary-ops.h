#pragma once

#include "common.h"

#ifdef __cplusplus
extern "C" {
#endif

void sn_compute_forward_abs(const struct sn_compute_params * params, struct sn_tensor * dst);
void sn_compute_forward_sgn(const struct sn_compute_params * params, struct sn_tensor * dst);
void sn_compute_forward_neg(const struct sn_compute_params * params, struct sn_tensor * dst);
void sn_compute_forward_step(const struct sn_compute_params * params, struct sn_tensor * dst);
void sn_compute_forward_tanh(const struct sn_compute_params * params, struct sn_tensor * dst);
void sn_compute_forward_elu(const struct sn_compute_params * params, struct sn_tensor * dst);
void sn_compute_forward_relu(const struct sn_compute_params * params, struct sn_tensor * dst);
void sn_compute_forward_sigmoid(const struct sn_compute_params * params, struct sn_tensor * dst);
void sn_compute_forward_hardsigmoid(const struct sn_compute_params * params, struct sn_tensor * dst);
void sn_compute_forward_exp(const struct sn_compute_params * params, struct sn_tensor * dst);
void sn_compute_forward_hardswish(const struct sn_compute_params * params, struct sn_tensor * dst);
void sn_compute_forward_sqr(const struct sn_compute_params * params, struct sn_tensor * dst);
void sn_compute_forward_sqrt(const struct sn_compute_params * params, struct sn_tensor * dst);
void sn_compute_forward_sin(const struct sn_compute_params * params, struct sn_tensor * dst);
void sn_compute_forward_cos(const struct sn_compute_params * params, struct sn_tensor * dst);
void sn_compute_forward_log(const struct sn_compute_params * params, struct sn_tensor * dst);
void sn_compute_forward_expm1(const struct sn_compute_params * params, struct sn_tensor * dst);
void sn_compute_forward_softplus(const struct sn_compute_params * params, struct sn_tensor * dst);
void sn_compute_forward_floor(const struct sn_compute_params * params, struct sn_tensor * dst);
void sn_compute_forward_ceil(const struct sn_compute_params * params, struct sn_tensor * dst);
void sn_compute_forward_round(const struct sn_compute_params * params, struct sn_tensor * dst);
void sn_compute_forward_trunc(const struct sn_compute_params * params, struct sn_tensor * dst);
void sn_compute_forward_xielu(const struct sn_compute_params * params, struct sn_tensor * dst);

#ifdef __cplusplus
}
#endif
