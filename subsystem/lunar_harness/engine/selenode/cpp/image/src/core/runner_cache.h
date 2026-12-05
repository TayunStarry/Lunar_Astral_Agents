#ifndef __SD_CORE_RUNNER_CACHE_H__
#define __SD_CORE_RUNNER_CACHE_H__

#include <map>
#include <memory>
#include <string>
#include <unordered_set>

#include "selenode_backend.h"

namespace sd::sn_graph_cut {
    struct Segment;
}

namespace sd {
    struct CachedTensor {
        sn_context* context        = nullptr;
        sn_backend_buffer_t buffer = nullptr;
        sn_tensor* tensor          = nullptr;
        ~CachedTensor();
        static std::unique_ptr<CachedTensor> allocate(sn_backend_t backend, const std::string& name, sn_tensor* source);
        static std::unique_ptr<CachedTensor> copy(sn_backend_t backend,
                                                  const std::string& name,
                                                  sn_tensor* source,
                                                  sn_status& status);
    };
    using CachedTensors = std::map<std::string, std::unique_ptr<CachedTensor>>;

    class RunnerCache {
        sn_backend_t backend_;
        CachedTensors committed_;
        CachedTensors pending_;
        std::map<std::string, sn_tensor*> outputs_;

    public:
        explicit RunnerCache(sn_backend_t backend)
            : backend_(backend) {}
        RunnerCache(const RunnerCache&)            = delete;
        RunnerCache& operator=(const RunnerCache&) = delete;

        sn_tensor* get(const std::string& name) const;
        void stage(const std::string& name, sn_tensor* tensor);
        const std::map<std::string, sn_tensor*>& outputs() const { return outputs_; }
        size_t pending_bytes(sn_cgraph* graph) const;
        size_t resident_bytes(sn_backend_dev_t device) const;
        bool empty() const { return committed_.empty(); }
        sn_status capture(sn_cgraph* graph);
        void graph_end(bool success);
        void clear();
    };

    class GraphCutTensorCache {
        sn_backend_t backend_;
        CachedTensors tensors_;

    public:
        explicit GraphCutTensorCache(sn_backend_t backend)
            : backend_(backend) {}
        sn_tensor* get(const std::string& name) const;
        size_t resident_bytes(sn_backend_dev_t device) const;
        size_t estimate_output_bytes(sn_cgraph* graph,
                                     const sn_graph_cut::Segment& segment) const;
        static bool can_bind_output(sn_backend_t backend, const sn_tensor* tensor);
        bool bind_outputs(const std::unordered_set<const sn_tensor*>& outputs);
        sn_status capture(sn_cgraph* graph, const sn_graph_cut::Segment& segment, const char* log_desc);
        void prune(const std::unordered_set<std::string>& keep_names);
        void clear() { tensors_.clear(); }
    };
}

#endif  // __SD_CORE_RUNNER_CACHE_H__
