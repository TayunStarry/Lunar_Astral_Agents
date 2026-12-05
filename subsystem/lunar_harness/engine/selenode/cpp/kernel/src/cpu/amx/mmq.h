#pragma once
#include "common.h"

size_t sn_backend_amx_desired_wsize(const struct sn_tensor * dst);

size_t sn_backend_amx_get_alloc_size(const struct sn_tensor * tensor);

void sn_backend_amx_convert_weight(struct sn_tensor * tensor, const void * data, size_t offset, size_t size);

void sn_backend_amx_mul_mat(const struct sn_compute_params * params, struct sn_tensor * dst);
