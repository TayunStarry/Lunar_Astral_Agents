// Backend：后端设备枚举与初始化。CPU 用于一致性测试，CUDA 供装载。
#pragma once

#include "selenode/foundation/context.h"
#include "selenode/foundation/tensor.h"

#include <selenode_backend.h>

#include <cstddef>
#include <memory>
#include <string>
#include <vector>

namespace selenode {

struct DeviceInfo {
    std::string name;
    std::string description;
    std::string type;  // cpu / gpu / igpu / accel / meta
    size_t memory_free = 0;
    size_t memory_total = 0;
};

// 设备张量缓冲的 RAII 句柄（sn_backend_alloc_ctx_tensors 的产物）。
class Buffer {
public:
    explicit Buffer(sn_backend_buffer_t raw = nullptr) : buf_(raw) {}
    ~Buffer();

    Buffer(const Buffer&) = delete;
    Buffer& operator=(const Buffer&) = delete;
    Buffer(Buffer&& other) noexcept;
    Buffer& operator=(Buffer&& other) noexcept;

    bool valid() const { return buf_ != nullptr; }
    sn_backend_buffer_t raw() const { return buf_; }
    size_t size() const;
    void* base() const;
    void set_usage(sn_backend_buffer_usage usage) const;
    // 用同一个字节值填充整个缓冲（KV / 状态缓冲复位）。
    void clear(uint8_t value = 0) const;

private:
    sn_backend_buffer_t buf_ = nullptr;
};

class Backend {
public:
    Backend() = default;
    ~Backend();

    Backend(const Backend&) = delete;
    Backend& operator=(const Backend&) = delete;
    Backend(Backend&& other) noexcept;
    Backend& operator=(Backend&& other) noexcept;

    // 进程内已注册的全部后端设备（CPU、CUDA）。
    static std::vector<DeviceInfo> devices();

    // 报告 CUDA 后端是否可用。
    //
    // 共享内核（selenode_kernel*.dll）的后端注册表在构造时按编译期后端列表注册
    // CUDA / CPU，这里只做可用性判定，不再自行 LoadLibrary：多一次模块引用会让 DLL
    // 在 Shutdown 后无法卸载，进程级状态（显存池、后端注册表）也就不再随生命周期复位。
    static bool register_cuda();

    // 按设备名初始化（例如 "CUDA0"、"CPU"）；失败返回无效 Backend。
    static Backend by_name(const std::string& name, const char* params = nullptr);
    // 按类型初始化（"cpu" / "gpu" / "igpu" / "accel"）。
    static Backend by_type(const std::string& type, const char* params = nullptr);
    static Backend cpu(int threads = 0);

    bool valid() const { return backend_ != nullptr; }
    sn_backend_t raw() const { return backend_; }
    std::string name() const;

    // 为 no_alloc 上下文里的全部张量分配该后端的缓冲。
    Buffer alloc_tensors(Context& ctx) const;

    bool compute(sn_cgraph* graph) const;
    // 该后端是否支持执行某个已构建的节点（按节点选择注意力路径）。
    bool supports_op(const sn_tensor* tensor) const;

private:
    explicit Backend(sn_backend_t backend) : backend_(backend) {}
    sn_backend_t backend_ = nullptr;
};

// 进程级共享后端：引用计数持有同一个 sn_backend_t，最后一个持有者释放。
//
// 同一模型族（qwen3 / qwen35 / gemma4 / qwen3vl 及其视觉编码器）在 gpu_generate
// 槽位内串行执行，共用一份 CUDA 上下文可以避免能力切换时反复初始化设备与显存池。
// TTS / ASR 有各自独立的后端与并发槽位，不进入该注册表。
class SharedBackend {
public:
    SharedBackend() = default;
    explicit SharedBackend(std::shared_ptr<Backend> backend) : backend_(std::move(backend)) {}

    // CUDA0（键 "cuda0"）与 CPU（键 "cpu"）的进程级共享后端。
    static SharedBackend gpu();
    static SharedBackend cpu(int threads);

    bool valid() const { return backend_ != nullptr && backend_->valid(); }
    sn_backend_t raw() const { return backend_ == nullptr ? nullptr : backend_->raw(); }
    std::string name() const { return backend_ == nullptr ? "" : backend_->name(); }
    Buffer alloc_tensors(Context& ctx) const {
        return backend_ == nullptr ? Buffer() : backend_->alloc_tensors(ctx);
    }
    bool compute(sn_cgraph* graph) const {
        return backend_ != nullptr && backend_->compute(graph);
    }
    bool supports_op(const sn_tensor* tensor) const {
        return backend_ != nullptr && backend_->supports_op(tensor);
    }
    // 放弃本持有者；最后一个持有者释放底层后端。
    void reset() { backend_.reset(); }

private:
    std::shared_ptr<Backend> backend_;
};

// 图调度器：把一个 sn_cgraph 按算子可执行性拆分到多个后端执行。
// 后端按传入顺序优先（GPU 在前、CPU 兜底），张量由调度器统一分配。
class Scheduler {
public:
    Scheduler() = default;
    ~Scheduler();

    Scheduler(const Scheduler&) = delete;
    Scheduler& operator=(const Scheduler&) = delete;

    // backends 的生命周期由调用方持有，必须长于 Scheduler。
    bool init(const std::vector<sn_backend_t>& backends, size_t graph_size, bool op_offload);
    bool valid() const { return sched_ != nullptr; }

    bool reserve(sn_cgraph* graph);
    void reset();
    bool alloc(sn_cgraph* graph);
    bool compute(sn_cgraph* graph);

private:
    sn_backend_sched_t sched_ = nullptr;
};

} // namespace selenode

