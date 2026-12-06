#include "selenode/foundation/graph.h"

#include <selenode_cpu.h>

namespace selenode {

Graph::Graph(Context& ctx, size_t max_nodes) : ctx_(ctx) {
    graph_ = sn_new_graph_custom(ctx_.raw(), max_nodes, /*grads=*/false);
}

bool Graph::build(Tensor output) {
    if (!output.valid() || graph_ == nullptr) {
        return false;
    }
    sn_build_forward_expand(graph_, output.raw());
    return true;
}

bool Graph::build(const std::vector<Tensor>& outputs) {
    if (graph_ == nullptr || outputs.empty()) {
        return false;
    }
    for (Tensor t : outputs) {
        if (!t.valid()) {
            return false;
        }
        sn_build_forward_expand(graph_, t.raw());
    }
    return true;
}

bool Graph::compute(Tensor output, int n_threads) {
    if (!output.valid() || graph_ == nullptr) {
        return false;
    }
    sn_build_forward_expand(graph_, output.raw());
    return sn_graph_compute_with_ctx(ctx_.raw(), graph_, n_threads) == SN_STATUS_SUCCESS;
}

bool Graph::compute(std::initializer_list<Tensor> outputs, int n_threads) {
    std::vector<Tensor> list(outputs);
    return compute(list, n_threads);
}

bool Graph::compute(const std::vector<Tensor>& outputs, int n_threads) {
    if (graph_ == nullptr || outputs.empty()) {
        return false;
    }
    for (Tensor t : outputs) {
        if (!t.valid()) {
            return false;
        }
        sn_build_forward_expand(graph_, t.raw());
    }
    return sn_graph_compute_with_ctx(ctx_.raw(), graph_, n_threads) == SN_STATUS_SUCCESS;
}

int Graph::node_count() const { return graph_ == nullptr ? 0 : sn_graph_n_nodes(graph_); }

} // namespace selenode
