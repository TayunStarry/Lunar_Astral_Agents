#include "selenode/foundation/tensor.h"

namespace selenode {

sn_type to_kernel_type(DType type) {
    switch (type) {
        case DType::F32:   return SN_TYPE_F32;
        case DType::F16:   return SN_TYPE_F16;
        case DType::BF16:  return SN_TYPE_BF16;
        case DType::I32:   return SN_TYPE_I32;
        case DType::I64:   return SN_TYPE_I64;
        case DType::Q4_K:  return SN_TYPE_Q4_K;
        case DType::Q5_K:  return SN_TYPE_Q5_K;
        case DType::Q6_K:  return SN_TYPE_Q6_K;
        case DType::Q8_0:  return SN_TYPE_Q8_0;
        case DType::IQ4_XS: return SN_TYPE_IQ4_XS;
    }
    return SN_TYPE_COUNT;
}

const char* dtype_name(DType type) {
    switch (type) {
        case DType::F32:   return "f32";
        case DType::F16:   return "f16";
        case DType::BF16:  return "bf16";
        case DType::I32:   return "i32";
        case DType::I64:   return "i64";
        case DType::Q4_K:  return "q4_k";
        case DType::Q5_K:  return "q5_k";
        case DType::Q6_K:  return "q6_k";
        case DType::Q8_0:  return "q8_0";
        case DType::IQ4_XS: return "iq4_xs";
    }
    return "unknown";
}

const char* dtype_name(sn_type type) { return sn_type_name(type); }

size_t dtype_row_size(DType type, int64_t ne0) { return sn_row_size(to_kernel_type(type), ne0); }

sn_type Tensor::type() const { return t_ == nullptr ? SN_TYPE_COUNT : t_->type; }

int Tensor::n_dims() const { return t_ == nullptr ? 0 : sn_n_dims(t_); }

int64_t Tensor::ne(int dim) const {
    return (t_ == nullptr || dim < 0 || dim >= SN_MAX_DIMS) ? 0 : t_->ne[dim];
}

int64_t Tensor::elements() const { return t_ == nullptr ? 0 : sn_nelements(t_); }

size_t Tensor::bytes() const { return t_ == nullptr ? 0 : sn_nbytes(t_); }

size_t Tensor::nb(int dim) const {
    return (t_ == nullptr || dim < 0 || dim >= SN_MAX_DIMS) ? 0 : t_->nb[dim];
}

const char* Tensor::name() const { return t_ == nullptr ? "" : t_->name; }

Tensor& Tensor::set_name(const char* name) {
    if (t_ != nullptr) {
        sn_set_name(t_, name);
    }
    return *this;
}

bool Tensor::is_contiguous() const { return t_ != nullptr && sn_is_contiguous(t_); }

bool Tensor::is_view() const { return t_ != nullptr && t_->view_src != nullptr; }

void* Tensor::data() const { return t_ == nullptr ? nullptr : t_->data; }

void Tensor::upload(const void* src, size_t offset, size_t size) const {
    if (t_ != nullptr) {
        sn_backend_tensor_set(t_, src, offset, size);
    }
}

void Tensor::download(void* dst, size_t offset, size_t size) const {
    if (t_ != nullptr) {
        sn_backend_tensor_get(t_, dst, offset, size);
    }
}

} // namespace selenode
