// Context：sn_context 的 RAII 封装。图节点与算子张量都在这里分配。
#pragma once

#include "selenode/foundation/tensor.h"

#include <selenode_kernel.h>

#include <cstddef>
#include <cstdint>

namespace selenode {

class Context {
public:
    // mem_size 为上下文元数据与张量数据共用的内存池（字节）。
    // no_alloc=true 时只分配元数据，张量数据留给后端缓冲（sn_backend_alloc_ctx_tensors）。
    explicit Context(size_t mem_size = 64ull * 1024 * 1024, bool no_alloc = false);
    ~Context();

    Context(const Context&) = delete;
    Context& operator=(const Context&) = delete;
    Context(Context&& other) noexcept;
    Context& operator=(Context&& other) noexcept;

    Tensor create_1d(DType type, int64_t ne0, const char* name = nullptr);
    Tensor create_2d(DType type, int64_t ne0, int64_t ne1, const char* name = nullptr);
    Tensor create_3d(DType type, int64_t ne0, int64_t ne1, int64_t ne2, const char* name = nullptr);
    Tensor create_4d(DType type, int64_t ne0, int64_t ne1, int64_t ne2, int64_t ne3,
                     const char* name = nullptr);

    // 按 GGUF 里的原始类型与维度创建（量化权重不经过 DType 白名单）。
    Tensor create_raw(sn_type type, int n_dims, const int64_t* ne, const char* name = nullptr);

    sn_context* raw() const { return ctx_; }
    // 已使用的内存池字节数（含对齐开销）。
    size_t used_bytes() const;
    // 内存池容量（字节）。
    size_t size() const { return size_; }
    // 清空分配记录、保留内存池地址：同样顺序建图会得到完全相同的张量地址，
    // 后端据此复用已捕获的 CUDA 图（每步新建上下文会让地址漂移、无法复用）。
    void reset();

private:
    sn_context* ctx_ = nullptr;
    size_t size_ = 0;
};

} // namespace selenode
