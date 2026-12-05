#include "core/compute_workspace.h"

#include <algorithm>
#include <exception>
#include <limits>
#include <map>
#include <unordered_map>
#include <unordered_set>

#include "selenode_graph_tools.h"
#include "core/kernel_backend.h"
#include "core/util.h"

namespace sd {
    ComputeWorkspace::~ComputeWorkspace() {
        segment_end();
        release();
        sn_backend_free(cpu_backend_);
    }

    void ComputeWorkspace::set_extra_backends(const std::vector<sn_backend_t>& backends) {
        if (extra_backends_ != backends) {
            SN_ASSERT(!active_);
            release();
            extra_backends_ = backends;
        }
    }

    sn_backend_sched_t ComputeWorkspace::make_scheduler(size_t graph_size, const std::function<bool(size_t)>& ensure_host_memory) {
        // Round up sn's 30 split inputs and two tensor copies per graph node.
        const auto per_node    = 64 * sn_tensor_overhead();
        const auto graph_bytes = sn_graph_overhead_custom(graph_size, false);
        if (graph_size > (std::numeric_limits<size_t>::max() - graph_bytes) / per_node ||
            (ensure_host_memory && !ensure_host_memory(graph_size * per_node + graph_bytes)))
            return nullptr;
        std::vector<sn_backend_t> backends{backend_};
        backends.insert(backends.end(), extra_backends_.begin(), extra_backends_.end());
        if (!sni_backend_is_cpu(backend_)) {
            if (cpu_backend_ == nullptr) {
                cpu_backend_ = sni_backend_cpu_init();
            }
            if (cpu_backend_ == nullptr) {
                return nullptr;
            }
            backends.push_back(cpu_backend_);
        }
        std::vector<sn_backend_buffer_type_t> bufts;
        for (auto backend : backends) {
            auto buft = backend == cpu_backend_
                            ? sn_backend_dev_host_buffer_type(sn_backend_get_device(backend_))
                            : nullptr;
            bufts.push_back(buft != nullptr ? buft : sn_backend_get_default_buffer_type(backend));
        }
        return sn_backend_sched_new(backends.data(), bufts.data(), static_cast<int>(backends.size()),
                                      graph_size, false, false);
    }

    bool ComputeWorkspace::prepare(const Measurement& measurement) {
        SN_ASSERT(!active_);
        if (measurement.buffers.empty()) {
            return false;
        }
        SN_ASSERT(peak_scheduler_bytes_.empty() || peak_scheduler_bytes_.size() == measurement.buffers.size());
        // The reported size includes per-graph scratch, which can shrink while the scheduler is retained.
        for (size_t i = 0; i < peak_scheduler_bytes_.size(); ++i) {
            if (measurement.buffers[i].bytes > peak_scheduler_bytes_[i]) {
                return release_scheduler();
            }
        }
        return true;
    }

    bool ComputeWorkspace::release_excess(const Measurement& measurement) {
        return std::any_of(measurement.buffers.begin(), measurement.buffers.end(),
                           [&](const BackendBufferSize& size) { return bytes(size.backend) > size.bytes; }) &&
               release_scheduler();
    }

    bool ComputeWorkspace::allocate(sn_cgraph* graph, const Measurement& measurement, const AssignNodes& assign_nodes, const std::function<bool(size_t)>& ensure_host_memory) {
        SN_ASSERT(!active_);
        const size_t capacity = static_cast<size_t>(sn_graph_n_nodes(graph) + sn_graph_n_leafs(graph)) + 8;
        if (scheduler_ == nullptr || capacity > scheduler_capacity_) {
            release_scheduler();
            scheduler_          = make_scheduler(capacity, ensure_host_memory);
            scheduler_capacity_ = capacity;
        }
        if (scheduler_ == nullptr) {
            return false;
        }
        size_t host_bytes = 0;
        for (const auto& size : measurement.buffers) {
            if (sni_backend_is_cpu(size.backend)) {
                const auto pending = size.bytes - std::min(size.bytes, bytes(size.backend));
                host_bytes += std::min(pending, SIZE_MAX - host_bytes);
            }
        }
        if (ensure_host_memory && !ensure_host_memory(host_bytes))
            return false;
        sn_backend_sched_reset(scheduler_);
        assign_nodes(scheduler_, graph);
        // Scheduler allocation rewrites sources. Split the execution graph only once.
        if (!sn_backend_sched_alloc_graph(scheduler_, graph)) {
            release();
            return false;
        }
        peak_scheduler_bytes_.resize(measurement.buffers.size());
        for (size_t i = 0; i < measurement.buffers.size(); ++i) {
            peak_scheduler_bytes_[i] = std::max(peak_scheduler_bytes_[i], bytes(measurement.buffers[i].backend));
        }
        active_ = true;
        return true;
    }

    ComputeWorkspace::Measurement ComputeWorkspace::measure(
        sn_cgraph* graph,
        const std::function<sn_backend_t(const sn_tensor*)>& external_backend,
        const AssignNodes& assign_nodes,
        bool cache_measurement,
        const std::function<bool(size_t)>& ensure_host_memory) {
        std::vector<const sn_tensor*> tensors;
        std::unordered_set<const sn_tensor*> seen;
        auto visit = [&](const sn_tensor* tensor) {
            if (tensor != nullptr && seen.insert(tensor).second) {
                tensors.push_back(tensor);
            }
        };
        for (int i = 0; i < sn_graph_n_nodes(graph); ++i) {
            visit(sn_graph_node(graph, i));
        }
        for (int i = 0; i < sn_graph_n_leafs(graph); ++i) {
            visit(sn_graph_leaf(graph, i));
        }
        for (size_t i = 0; i < tensors.size(); ++i) {
            visit(tensors[i]->view_src);
            for (auto source : tensors[i]->src) {
                visit(source);
            }
        }
        std::vector<uint8_t> key;
        if (cache_measurement) {
            key.reserve(tensors.size() * sizeof(sn_tensor));
            auto append = [&](const auto& value) {
                const auto* bytes = reinterpret_cast<const uint8_t*>(&value);
                key.insert(key.end(), bytes, bytes + sizeof(value));
            };
            append(sn_graph_n_nodes(graph));
            append(sn_graph_n_leafs(graph));
            for (auto tensor : tensors) {
                append(tensor);
                append(tensor->type);
                append(tensor->ne);
                append(tensor->nb);
                append(tensor->op);
                append(tensor->op_params);
                append(tensor->flags);
                append(tensor->src);
                append(tensor->view_src);
                append(tensor->view_offs);
                append(tensor->name);
                const auto external = external_backend(tensor);
                append(external);
                if (external == nullptr || tensor->view_src != nullptr) {
                    append(tensor->buffer);
                    append(tensor->data);
                    append(tensor->extra);
                    if (tensor->buffer != nullptr) {
                        const auto usage = sn_backend_buffer_get_usage(tensor->buffer);
                        const auto type  = sn_backend_buffer_get_type(tensor->buffer);
                        append(usage);
                        append(type);
                    }
                } else {
                    append(tensor->buffer);
                    append(tensor->data);
                }
                const int32_t uses = sn_graph_use_count(graph, tensor);
                append(uses);
            }
            // Match the full allocation metadata, including topology and external placement.
            for (auto& cached : measurement_cache_) {
                if (key == cached.key) {
                    if (&cached != &measurement_cache_.front()) {
                        std::swap(cached, measurement_cache_.front());
                    }
                    return {measurement_cache_.front().buffers};
                }
            }
        }
        const size_t graph_size = tensors.size() + 8;
        auto context            = sn_init({tensors.size() * sn_tensor_overhead() + sn_graph_overhead_custom(graph_size, false), nullptr, true});
        if (context == nullptr) {
            return {};
        }
        std::unordered_map<const sn_tensor*, sn_tensor*> copies;
        std::map<std::pair<sn_backend_t, const void*>, sn_backend_buffer_t> external_buffers;
        for (auto tensor : tensors) {
            auto copy      = sn_dup_tensor(context, tensor);
            *copy          = *tensor;
            copies[tensor] = copy;
        }
        for (const auto& entry : copies) {
            auto source    = entry.first;
            auto copy      = entry.second;
            copy->view_src = source->view_src == nullptr ? nullptr : copies.at(source->view_src);
            for (int i = 0; i < SN_MAX_SRC; ++i) {
                copy->src[i] = source->src[i] == nullptr ? nullptr : copies.at(source->src[i]);
            }
            auto external = external_backend(source);
            if (external != nullptr && source->view_src == nullptr) {
                // Preserve distinct external allocations so overlap checks do not invent aliases.
                const void* storage = source->buffer ? static_cast<const void*>(source->buffer) : source;
                auto& buffer        = external_buffers[{external, storage}];
                if (buffer == nullptr) {
                    buffer = sn_backend_alloc_buffer(external, 0);
                    SN_ASSERT(buffer != nullptr);
                    sn_backend_buffer_set_usage(buffer, SN_BACKEND_BUFFER_USAGE_WEIGHTS);
                }
                copy->buffer = buffer;
                // Capability checks inspect alignment even before weights are resident.
                copy->data  = source->data ? source->data : reinterpret_cast<void*>(sn_backend_get_alignment(external));
                copy->extra = nullptr;
            }
        }
        for (const auto& entry : copies) {
            const auto* source = entry.first;
            if (source->view_src && source->buffer) {
                const auto* owner = source->view_src;
                while (owner->view_src) {
                    owner = owner->view_src;
                }
                if (external_backend(owner) != nullptr) {
                    entry.second->buffer = copies.at(owner)->buffer;
                }
            }
        }
        auto copy_graph = sn_new_graph_custom(context, graph_size, false);
        auto map_tensor = [](const sn_tensor* tensor, void* user_data) -> sn_tensor* {
            const auto& mapped = *static_cast<const std::unordered_map<const sn_tensor*, sn_tensor*>*>(user_data);
            const auto found   = mapped.find(tensor);
            return found == mapped.end() ? nullptr : found->second;
        };
        SN_ASSERT(sn_graph_cpy_mapped(graph, copy_graph, map_tensor, &copies));
        Measurement result;
        auto scheduler = make_scheduler(graph_size, ensure_host_memory);
        if (scheduler != nullptr) {
            assign_nodes(scheduler, copy_graph);
            std::vector<size_t> sizes(extra_backends_.size() + 2);
            sn_backend_sched_reserve_size(scheduler, copy_graph, sizes.data());
            result.buffers.push_back({backend_, sizes[0]});
            for (size_t i = 0; i < extra_backends_.size(); ++i) {
                result.buffers.push_back({extra_backends_[i], sizes[i + 1]});
            }
            sn_backend_sched_free(scheduler);
        }
        for (const auto& entry : external_buffers) {
            sn_backend_buffer_free(entry.second);
        }
        sn_free(context);
        if (cache_measurement && !result.buffers.empty()) {
            measurement_cache_.back()  = std::move(measurement_cache_.front());
            measurement_cache_.front() = {std::move(key), result.buffers};
        }
        return result;
    }

    void ComputeWorkspace::synchronize() const {
        if (scheduler_ != nullptr) {
            sn_backend_sched_synchronize(scheduler_);
        } else {
            sn_backend_synchronize(backend_);
        }
    }

    bool ComputeWorkspace::segment_end() noexcept {
        if (!active_) {
            return true;
        }
        // Outer cleanup guards must not retry a failed backend submission.
        active_ = false;
        try {
            synchronize();
            return true;
        } catch (const std::exception& error) {
            LOG_ERROR("%s workspace synchronization failed during segment cleanup: %s",
                      sn_backend_name(backend_), error.what());
        } catch (...) {
            LOG_ERROR("%s workspace synchronization failed during segment cleanup: unknown exception",
                      sn_backend_name(backend_));
        }
        return false;
    }

    bool ComputeWorkspace::release() {
        if (!release_scheduler()) {
            return false;
        }
        measurement_cache_ = {};
        return true;
    }

    bool ComputeWorkspace::release_scheduler() {
        if (active_) {
            return false;
        }
        if (scheduler_ != nullptr) {
            const int n_backends = sn_backend_sched_get_n_backends(scheduler_);
            for (int i = 0; i < n_backends; ++i) {
                auto backend      = sn_backend_sched_get_backend(scheduler_, i);
                const size_t size = bytes(backend);
                if (size == 0) {
                    continue;
                }
                auto buft = sn_backend_sched_get_buffer_type(scheduler_, backend);
                LOG_VERBOSE("free compute buffer: %.2f MB(%s) on %s",
                            size / (1024.0 * 1024.0),
                            sn_backend_buft_is_host(buft) ? "RAM" : "VRAM",
                            sn_backend_name(backend));
            }
            sn_backend_sched_free(scheduler_);
        }
        scheduler_          = nullptr;
        scheduler_capacity_ = 0;
        peak_scheduler_bytes_.clear();
        return true;
    }

    size_t ComputeWorkspace::bytes(sn_backend_t backend) const {
        if (scheduler_ != nullptr) {
            return sn_backend_sched_get_buffer_size(scheduler_, backend);
        }
        return 0;
    }
}
