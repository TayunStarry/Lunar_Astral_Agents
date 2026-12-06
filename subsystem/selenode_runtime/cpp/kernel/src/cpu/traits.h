#pragma once
#include "backend_impl.h"
#include "cpu_impl.h"
#include "selenode_kernel.h"

#ifdef __cplusplus
#    include <vector>
extern "C" {
#endif

// return true if op part of extra "accelerator"
bool sn_cpu_extra_compute_forward(struct sn_compute_params * params, struct sn_tensor * op);
bool sn_cpu_extra_work_size(int n_threads, const struct sn_tensor * op, size_t * size);

#ifdef __cplusplus
}

namespace sn::cpu {
// register in tensor->extra
class tensor_traits {
  public:
    virtual ~tensor_traits();
    virtual bool work_size(int n_threads, const struct sn_tensor * op, size_t & size)        = 0;
    virtual bool compute_forward(struct sn_compute_params * params, struct sn_tensor * op) = 0;
};

class extra_buffer_type {
  public:
    virtual ~extra_buffer_type();
    virtual bool            supports_op(sn_backend_dev_t dev, const struct sn_tensor * op) = 0;
    virtual tensor_traits * get_tensor_traits(const struct sn_tensor * op)                   = 0;
};
}  // namespace sn::cpu

// implemented in sn-cpu.cpp.
std::vector<sn_backend_buffer_type_t> & sn_backend_cpu_get_extra_buffer_types();

#endif
