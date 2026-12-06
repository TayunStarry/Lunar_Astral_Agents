#pragma once

#include "selenode_backend.h"

bool sn_cuda_get_tensor_n(int device,
        const sn_tensor * const * tensors, void * const * data, const size_t * offsets,
        const size_t * sizes, size_t n_tensors);

bool sn_cuda_set_tensor_n(int device,
        sn_tensor * const * tensors, const void * const * data, const size_t * offsets,
        const size_t * sizes, size_t n_tensors);
