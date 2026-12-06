#include "selenode/foundation/context.h"

#include <stdexcept>
#include <string>
#include <utility>

namespace selenode {

Context::Context(size_t mem_size, bool no_alloc) : size_(mem_size) {
    sn_init_params params = {
        /*.mem_size   =*/ mem_size,
        /*.mem_buffer =*/ nullptr,
        /*.no_alloc   =*/ no_alloc,
    };
    ctx_ = sn_init(params);
    if (ctx_ == nullptr) {
        throw std::runtime_error("sn_init 失败：内存池 " + std::to_string(mem_size) + " 字节");
    }
}

void Context::reset() {
    if (ctx_ != nullptr) {
        sn_reset(ctx_);
    }
}

Context::~Context() {
    if (ctx_ != nullptr) {
        sn_free(ctx_);
        ctx_ = nullptr;
    }
}

Context::Context(Context&& other) noexcept : ctx_(std::exchange(other.ctx_, nullptr)) {}

Context& Context::operator=(Context&& other) noexcept {
    if (this != &other) {
        if (ctx_ != nullptr) {
            sn_free(ctx_);
        }
        ctx_ = std::exchange(other.ctx_, nullptr);
    }
    return *this;
}

Tensor Context::create_1d(DType type, int64_t ne0, const char* name) {
    Tensor t(sn_new_tensor_1d(ctx_, to_kernel_type(type), ne0));
    if (name != nullptr) {
        t.set_name(name);
    }
    return t;
}

Tensor Context::create_2d(DType type, int64_t ne0, int64_t ne1, const char* name) {
    Tensor t(sn_new_tensor_2d(ctx_, to_kernel_type(type), ne0, ne1));
    if (name != nullptr) {
        t.set_name(name);
    }
    return t;
}

Tensor Context::create_3d(DType type, int64_t ne0, int64_t ne1, int64_t ne2, const char* name) {
    Tensor t(sn_new_tensor_3d(ctx_, to_kernel_type(type), ne0, ne1, ne2));
    if (name != nullptr) {
        t.set_name(name);
    }
    return t;
}

Tensor Context::create_4d(DType type, int64_t ne0, int64_t ne1, int64_t ne2, int64_t ne3,
                          const char* name) {
    Tensor t(sn_new_tensor_4d(ctx_, to_kernel_type(type), ne0, ne1, ne2, ne3));
    if (name != nullptr) {
        t.set_name(name);
    }
    return t;
}

size_t Context::used_bytes() const { return sn_used_mem(ctx_); }

Tensor Context::create_raw(sn_type type, int n_dims, const int64_t* ne, const char* name) {
    int64_t dims[SN_MAX_DIMS] = {1, 1, 1, 1};
    for (int i = 0; i < n_dims && i < SN_MAX_DIMS; ++i) {
        dims[i] = ne[i];
    }
    Tensor t(sn_new_tensor(ctx_, type, n_dims, dims));
    if (name != nullptr) {
        t.set_name(name);
    }
    return t;
}

} // namespace selenode
