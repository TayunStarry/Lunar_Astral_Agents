#include "traits.h"

#include "backend_impl.h"
#include "selenode_backend.h"

namespace sn::cpu {
tensor_traits::~tensor_traits() {}

extra_buffer_type::~extra_buffer_type() {}
}  // namespace sn::cpu

bool sn_cpu_extra_compute_forward(struct sn_compute_params * params, struct sn_tensor * op) {
    for (auto extra : sn_backend_cpu_get_extra_buffer_types()) {
        if (extra && extra->context) {
            auto buf_extra     = (sn::cpu::extra_buffer_type *) extra->context;
            auto tensor_traits = buf_extra->get_tensor_traits(op);
            if (tensor_traits && tensor_traits->compute_forward(params, op)) {
                return true;
            }
        }
    }
    return false;
}

bool sn_cpu_extra_work_size(int n_threads, const struct sn_tensor * op, size_t * size) {
    for (auto extra : sn_backend_cpu_get_extra_buffer_types()) {
        if (extra && extra->context) {
            auto buf_extra     = (sn::cpu::extra_buffer_type *) extra->context;
            auto tensor_traits = buf_extra->get_tensor_traits(op);
            if (tensor_traits && tensor_traits->work_size(n_threads, op, *size)) {
                return true;
            }
        }
    }
    return false;
}
