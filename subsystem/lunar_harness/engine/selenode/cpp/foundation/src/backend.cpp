#include "selenode/foundation/backend.h"

#include <selenode_alloc.h>
#include <selenode_cpu.h>

#include <mutex>
#include <unordered_map>
#include <utility>

namespace selenode {
namespace {

const char* device_type_name(enum sn_backend_dev_type type) {
    switch (type) {
        case SN_BACKEND_DEVICE_TYPE_CPU:   return "cpu";
        case SN_BACKEND_DEVICE_TYPE_GPU:   return "gpu";
        case SN_BACKEND_DEVICE_TYPE_IGPU:  return "igpu";
        case SN_BACKEND_DEVICE_TYPE_ACCEL: return "accel";
        case SN_BACKEND_DEVICE_TYPE_META:  return "meta";
    }
    return "unknown";
}

enum sn_backend_dev_type parse_device_type(const std::string& type, bool* ok) {
    *ok = true;
    if (type == "cpu") return SN_BACKEND_DEVICE_TYPE_CPU;
    if (type == "gpu") return SN_BACKEND_DEVICE_TYPE_GPU;
    if (type == "igpu") return SN_BACKEND_DEVICE_TYPE_IGPU;
    if (type == "accel") return SN_BACKEND_DEVICE_TYPE_ACCEL;
    *ok = false;
    return SN_BACKEND_DEVICE_TYPE_CPU;
}

} // namespace

Buffer::~Buffer() {
    if (buf_ != nullptr) {
        sn_backend_buffer_free(buf_);
        buf_ = nullptr;
    }
}

Buffer::Buffer(Buffer&& other) noexcept : buf_(std::exchange(other.buf_, nullptr)) {}

Buffer& Buffer::operator=(Buffer&& other) noexcept {
    if (this != &other) {
        if (buf_ != nullptr) {
            sn_backend_buffer_free(buf_);
        }
        buf_ = std::exchange(other.buf_, nullptr);
    }
    return *this;
}

size_t Buffer::size() const { return buf_ == nullptr ? 0 : sn_backend_buffer_get_size(buf_); }

void* Buffer::base() const { return buf_ == nullptr ? nullptr : sn_backend_buffer_get_base(buf_); }

void Buffer::set_usage(sn_backend_buffer_usage usage) const {
    if (buf_ != nullptr) {
        sn_backend_buffer_set_usage(buf_, usage);
    }
}

void Buffer::clear(uint8_t value) const {
    if (buf_ != nullptr) {
        sn_backend_buffer_clear(buf_, value);
    }
}

Backend::~Backend() {
    if (backend_ != nullptr) {
        sn_backend_free(backend_);
        backend_ = nullptr;
    }
}

Backend::Backend(Backend&& other) noexcept : backend_(std::exchange(other.backend_, nullptr)) {}

Backend& Backend::operator=(Backend&& other) noexcept {
    if (this != &other) {
        if (backend_ != nullptr) {
            sn_backend_free(backend_);
        }
        backend_ = std::exchange(other.backend_, nullptr);
    }
    return *this;
}

std::vector<DeviceInfo> Backend::devices() {
    std::vector<DeviceInfo> out;
    const size_t count = sn_backend_dev_count();
    out.reserve(count);
    for (size_t i = 0; i < count; ++i) {
        sn_backend_dev_t dev = sn_backend_dev_get(i);
        if (dev == nullptr) {
            continue;
        }
        DeviceInfo info;
        info.name = sn_backend_dev_name(dev) != nullptr ? sn_backend_dev_name(dev) : "";
        info.description =
            sn_backend_dev_description(dev) != nullptr ? sn_backend_dev_description(dev) : "";
        info.type = device_type_name(sn_backend_dev_type(dev));
        sn_backend_dev_memory(dev, &info.memory_free, &info.memory_total);
        out.push_back(std::move(info));
    }
    return out;
}

bool Backend::register_cuda() {
    // 共享内核的后端注册表已在构造时注册了 CUDA 与 CPU；
    // 这里只确认 CUDA 设备是否存在，避免重复加载模块把 DLL 引用计数抬高。
    return sn_backend_dev_by_name("CUDA0") != nullptr;
}

Backend Backend::by_name(const std::string& name, const char* params) {
    sn_backend_dev_t dev = sn_backend_dev_by_name(name.c_str());
    if (dev == nullptr) {
        return Backend();
    }
    return Backend(sn_backend_dev_init(dev, params));
}

Backend Backend::by_type(const std::string& type, const char* params) {
    bool ok = false;
    const enum sn_backend_dev_type parsed = parse_device_type(type, &ok);
    if (!ok) {
        return Backend();
    }
    sn_backend_dev_t dev = sn_backend_dev_by_type(parsed);
    if (dev == nullptr) {
        return Backend();
    }
    return Backend(sn_backend_dev_init(dev, params));
}

Backend Backend::cpu(int threads) {
    sn_backend_t backend = sn_backend_cpu_init();
    if (backend == nullptr) {
        return Backend();
    }
    if (threads > 0) {
        sn_backend_cpu_set_n_threads(backend, threads);
    }
    return Backend(backend);
}

std::string Backend::name() const {
    if (backend_ == nullptr) {
        return "";
    }
    const char* n = sn_backend_name(backend_);
    return n != nullptr ? n : "";
}

Buffer Backend::alloc_tensors(Context& ctx) const {
    if (backend_ == nullptr) {
        return Buffer();
    }
    return Buffer(sn_backend_alloc_ctx_tensors(ctx.raw(), backend_));
}

bool Backend::compute(sn_cgraph* graph) const {
    return backend_ != nullptr && graph != nullptr &&
           sn_backend_graph_compute(backend_, graph) == SN_STATUS_SUCCESS;
}

bool Backend::supports_op(const sn_tensor* tensor) const {
    if (backend_ == nullptr || tensor == nullptr) {
        return false;
    }
    sn_backend_dev_t dev = sn_backend_get_device(backend_);
    return dev != nullptr && sn_backend_dev_supports_op(dev, tensor);
}

namespace {

std::mutex& registry_mutex() {
    static std::mutex mutex;
    return mutex;
}

std::unordered_map<std::string, std::weak_ptr<Backend>>& registry() {
    static std::unordered_map<std::string, std::weak_ptr<Backend>> table;
    return table;
}

} // namespace

SharedBackend SharedBackend::gpu() {
    std::lock_guard<std::mutex> lock(registry_mutex());
    auto& table = registry();
    auto it = table.find("cuda0");
    if (it != table.end()) {
        if (auto live = it->second.lock()) {
            return SharedBackend(std::move(live));
        }
    }
    if (!Backend::register_cuda()) {
        return SharedBackend();
    }
    auto backend = std::make_shared<Backend>(Backend::by_name("CUDA0"));
    if (!backend->valid()) {
        return SharedBackend();
    }
    table["cuda0"] = backend;
    return SharedBackend(std::move(backend));
}

SharedBackend SharedBackend::cpu(int threads) {
    std::lock_guard<std::mutex> lock(registry_mutex());
    auto& table = registry();
    std::shared_ptr<Backend> backend;
    auto it = table.find("cpu");
    if (it != table.end()) {
        backend = it->second.lock();
    }
    if (!backend) {
        Backend created = Backend::cpu(threads);
        if (!created.valid()) {
            return SharedBackend();
        }
        backend = std::make_shared<Backend>(std::move(created));
        table["cpu"] = backend;
    } else if (threads > 0) {
        sn_backend_cpu_set_n_threads(backend->raw(), threads);
    }
    return SharedBackend(std::move(backend));
}

Scheduler::~Scheduler() {
    if (sched_ != nullptr) {
        sn_backend_sched_free(sched_);
        sched_ = nullptr;
    }
}

bool Scheduler::init(const std::vector<sn_backend_t>& backends, size_t graph_size,
                     bool op_offload) {
    if (backends.empty()) {
        return false;
    }
    std::vector<sn_backend_t> list = backends;
    sched_ = sn_backend_sched_new(list.data(), nullptr, static_cast<int>(list.size()),
                                    graph_size, /*parallel=*/false, op_offload);
    return sched_ != nullptr;
}

bool Scheduler::reserve(sn_cgraph* graph) {
    return sched_ != nullptr && graph != nullptr && sn_backend_sched_reserve(sched_, graph);
}

void Scheduler::reset() {
    if (sched_ != nullptr) {
        sn_backend_sched_reset(sched_);
    }
}

bool Scheduler::alloc(sn_cgraph* graph) {
    return sched_ != nullptr && graph != nullptr && sn_backend_sched_alloc_graph(sched_, graph);
}

bool Scheduler::compute(sn_cgraph* graph) {
    return sched_ != nullptr && graph != nullptr &&
           sn_backend_sched_graph_compute(sched_, graph) == SN_STATUS_SUCCESS;
}

} // namespace selenode
