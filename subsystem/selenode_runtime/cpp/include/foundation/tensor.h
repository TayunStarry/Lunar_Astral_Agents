// Tensor：sn_tensor 的非拥有句柄，只暴露形状/类型/数据指针，不参与生命周期管理。
#pragma once

#include <selenode_backend.h>
#include <selenode_kernel.h>

#include <cstddef>
#include <cstdint>

namespace selenode {

// 新运行时允许的权重与计算类型（KV 只做 F16 / Q8_0，见架构约定）。
enum class DType {
    F32,
    F16,
    BF16,
    I32,  // token id / 位置等整数张量
    I64,  // 行号索引（KV cache 的 set_rows）
    Q4_K,
    Q5_K,
    Q6_K,
    Q8_0,
    IQ4_XS,
};

sn_type to_kernel_type(DType type);
const char* dtype_name(DType type);
// sn 原生类型名与行字节数（量化类型按块计算）。
const char* dtype_name(sn_type type);
size_t dtype_row_size(DType type, int64_t ne0);

class Tensor {
public:
    Tensor() = default;
    explicit Tensor(sn_tensor* raw) : t_(raw) {}

    bool valid() const { return t_ != nullptr; }
    sn_tensor* raw() const { return t_; }

    sn_type type() const;
    int n_dims() const;
    int64_t ne(int dim) const;
    int64_t elements() const;
    size_t bytes() const;
    size_t nb(int dim) const;
    const char* name() const;

    Tensor& set_name(const char* name);

    bool is_contiguous() const;
    bool is_view() const;

    void* data() const;

    // 与后端张量交换数据（静态权重上传 / 计算输出回读）。
    void upload(const void* src, size_t offset, size_t size) const;
    void download(void* dst, size_t offset, size_t size) const;

    template <typename T>
    T* data_as() const {
        return static_cast<T*>(data());
    }

private:
    sn_tensor* t_ = nullptr;
};

} // namespace selenode
