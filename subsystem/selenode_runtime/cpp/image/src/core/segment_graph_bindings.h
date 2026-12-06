#ifndef __SD_CORE_SEGMENT_GRAPH_BINDINGS_H__
#define __SD_CORE_SEGMENT_GRAPH_BINDINGS_H__

#include <array>
#include <unordered_map>
#include "selenode_kernel.h"

struct sn_backend_buffer;
struct sn_cgraph;
struct sn_tensor;

namespace sd {
    class GraphCutTensorCache;

    namespace sn_graph_cut {
        struct Plan;
        struct Segment;
    }

    class SegmentGraphBindings {
    public:
        SegmentGraphBindings(GraphCutTensorCache& tensor_cache,
                             const sn_graph_cut::Plan& plan,
                             sn_cgraph* graph);

        void reset(const sn_graph_cut::Segment& segment);
        void restore();
        ~SegmentGraphBindings() { restore(); }
        bool bind_cached_inputs(const sn_graph_cut::Segment& segment,
                                const char* log_desc);

    private:
        struct ExternalBinding {
            sn_backend_buffer* buffer = nullptr;
            void* data                  = nullptr;
            void* extra                 = nullptr;
        };

        GraphCutTensorCache& tensor_cache_;
        sn_cgraph* graph_ = nullptr;
        std::unordered_map<sn_tensor*, ExternalBinding> external_bindings_;
        struct Topology {
            sn_op op;
            std::array<sn_tensor*, SN_MAX_SRC> sources;
            sn_tensor* view_source;
            int flags;
        };
        std::unordered_map<sn_tensor*, Topology> topology_;
    };
}

#endif  // __SD_CORE_SEGMENT_GRAPH_BINDINGS_H__
