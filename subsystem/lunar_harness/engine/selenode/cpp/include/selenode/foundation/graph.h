// Graph：前向图构建与 CPU 执行。算子只创建节点，由 compute 从输出反推整张图。
#pragma once

#include "selenode/foundation/backend.h"
#include "selenode/foundation/context.h"
#include "selenode/foundation/tensor.h"

#include <selenode_kernel.h>

#include <cstddef>
#include <initializer_list>
#include <vector>

namespace selenode {

class Graph {
public:
    explicit Graph(Context& ctx, size_t max_nodes = SN_DEFAULT_GRAPH_SIZE);
    ~Graph() = default;

    Graph(const Graph&) = delete;
    Graph& operator=(const Graph&) = delete;

    // 只把输出及其上游节点纳入前向图，不执行（后端调度器接管分配与执行）。
    bool build(Tensor output);
    bool build(const std::vector<Tensor>& outputs);

    // 把 output 及其全部上游节点纳入前向图并在 CPU 上执行。
    // n_threads<=0 时由 sn 取默认线程数。
    bool compute(Tensor output, int n_threads = 0);
    bool compute(std::initializer_list<Tensor> outputs, int n_threads = 0);
    // 多输出按顺序展开：先展开的节点先执行（KV cache 写入依赖这一点）。
    bool compute(const std::vector<Tensor>& outputs, int n_threads = 0);

    // 已纳入前向图的节点数（compute 之后有效）。
    int node_count() const;

    sn_cgraph* raw() const { return graph_; }
    Context& context() const { return ctx_; }

private:
    Context& ctx_;
    sn_cgraph* graph_ = nullptr;
};

} // namespace selenode
