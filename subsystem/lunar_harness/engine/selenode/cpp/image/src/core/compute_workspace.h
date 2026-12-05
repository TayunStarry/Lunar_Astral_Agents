#ifndef __SD_CORE_COMPUTE_WORKSPACE_H__
#define __SD_CORE_COMPUTE_WORKSPACE_H__

#include <array>
#include <functional>
#include <vector>

#include "selenode_backend.h"

namespace sd {
    struct BackendBufferSize {
        sn_backend_t backend = nullptr;
        size_t bytes           = 0;
    };

    class ComputeWorkspace {
        sn_backend_t backend_;
        std::vector<sn_backend_t> extra_backends_;
        sn_backend_t cpu_backend_     = nullptr;
        sn_backend_sched_t scheduler_ = nullptr;
        size_t scheduler_capacity_      = 0;
        bool active_                    = false;
        std::vector<size_t> peak_scheduler_bytes_;
        struct CachedMeasurement {
            std::vector<uint8_t> key;
            std::vector<BackendBufferSize> buffers;
        };
        std::array<CachedMeasurement, 2> measurement_cache_;

        sn_backend_sched_t make_scheduler(size_t graph_size, const std::function<bool(size_t)>& ensure_host_memory);
        bool release_scheduler();

    public:
        struct Measurement {
            std::vector<BackendBufferSize> buffers;
        };
        using AssignNodes = std::function<void(sn_backend_sched_t, sn_cgraph*)>;

        explicit ComputeWorkspace(sn_backend_t backend)
            : backend_(backend) {}
        ~ComputeWorkspace();
        ComputeWorkspace(const ComputeWorkspace&)            = delete;
        ComputeWorkspace& operator=(const ComputeWorkspace&) = delete;

        void set_extra_backends(const std::vector<sn_backend_t>& backends);
        bool prepare(const Measurement& measurement);
        bool release_excess(const Measurement& measurement);
        bool allocate(sn_cgraph* graph, const Measurement& measurement, const AssignNodes& assign_nodes, const std::function<bool(size_t)>& ensure_host_memory = {});
        Measurement measure(
            sn_cgraph* graph,
            const std::function<sn_backend_t(const sn_tensor*)>& external_backend,
            const AssignNodes& assign_nodes,
            bool cache_measurement                                = false,
            const std::function<bool(size_t)>& ensure_host_memory = {});
        void synchronize() const;
        bool segment_end() noexcept;
        bool release();
        bool active() const { return active_; }
        sn_backend_sched_t scheduler() const { return scheduler_; }
        sn_backend_t cpu_backend() const { return cpu_backend_; }
        size_t bytes(sn_backend_t backend) const;
    };
}

#endif  // __SD_CORE_COMPUTE_WORKSPACE_H__
