#include "core/runner_cache.h"

#include <algorithm>
#include <iterator>
#include <unordered_set>

#include "core/graph_cut.h"
#include "core/util.h"

namespace sd {
    static std::unordered_set<const sn_tensor*> cache_graph_tensors(sn_cgraph* graph) {
        std::unordered_set<const sn_tensor*> tensors;
        for (int i = 0; i < sn_graph_n_nodes(graph); ++i) {
            tensors.insert(sn_graph_node(graph, i));
        }
        for (int i = 0; i < sn_graph_cut::leaf_count(graph); ++i) {
            tensors.insert(sn_graph_cut::leaf_tensor(graph, i));
        }
        return tensors;
    }

    CachedTensor::~CachedTensor() {
        sn_backend_buffer_free(buffer);
        sn_free(context);
    }

    std::unique_ptr<CachedTensor> CachedTensor::allocate(sn_backend_t backend, const std::string& name, sn_tensor* source) {
        auto entry     = std::make_unique<CachedTensor>();
        entry->context = sn_init({2 * sn_tensor_overhead(), nullptr, true});
        if (entry->context == nullptr) {
            return nullptr;
        }
        entry->tensor = sn_dup_tensor(entry->context, source);
        // Cut views are rebound with their original strides and offsets.
        std::copy(std::begin(source->nb), std::end(source->nb), std::begin(entry->tensor->nb));
        sn_set_name(entry->tensor, name.c_str());
        entry->buffer = sn_backend_alloc_ctx_tensors(entry->context, backend);
        if (entry->buffer == nullptr) {
            return nullptr;
        }
        return entry;
    }

    std::unique_ptr<CachedTensor> CachedTensor::copy(sn_backend_t backend,
                                                     const std::string& name,
                                                     sn_tensor* source,
                                                     sn_status& status) {
        status = SN_STATUS_FAILED;
        if (sn_graph_cut::tensor_buffer(source) == nullptr) {
            return nullptr;
        }
        status     = SN_STATUS_ALLOC_FAILED;
        auto entry = allocate(backend, name, source);
        if (entry == nullptr) {
            return nullptr;
        }
        if (source->view_src != nullptr || !sn_is_contiguous(source) || source->buffer == nullptr) {
            std::vector<uint8_t> data(sn_nbytes(source));
            sn_backend_tensor_get(source, data.data(), 0, data.size());
            sn_backend_tensor_set(entry->tensor, data.data(), 0, data.size());
        } else {
            sn_backend_tensor_copy(source, entry->tensor);
        }
        status = SN_STATUS_SUCCESS;
        return entry;
    }

    static sn_tensor* cached_tensor(const CachedTensors& tensors, const std::string& name) {
        auto entry = tensors.find(name);
        return entry == tensors.end() ? nullptr : entry->second->tensor;
    }

    static size_t resident_bytes(const CachedTensors& tensors, sn_backend_dev_t device) {
        size_t bytes = 0;
        for (const auto& entry : tensors) {
            auto buffer = entry.second->buffer;
            if (!sn_backend_buffer_is_host(buffer) &&
                sn_backend_buft_get_device(sn_backend_buffer_get_type(buffer)) == device) {
                const size_t size = sn_backend_buffer_get_size(buffer);
                bytes             = size > SIZE_MAX - bytes ? SIZE_MAX : bytes + size;
            }
        }
        return bytes;
    }

    sn_tensor* RunnerCache::get(const std::string& name) const {
        return cached_tensor(committed_, name);
    }

    void RunnerCache::stage(const std::string& name, sn_tensor* tensor) {
        if (tensor != nullptr) {
            sn_set_output(tensor);
            outputs_[name] = tensor;
        }
    }

    size_t RunnerCache::pending_bytes(sn_cgraph* graph) const {
        if (outputs_.empty()) {
            return 0;
        }
        auto tensors = cache_graph_tensors(graph);
        auto buft    = sn_backend_get_default_buffer_type(backend_);
        size_t bytes = 0;
        for (const auto& output : outputs_) {
            if (pending_.count(output.first) || !tensors.count(output.second)) {
                continue;
            }
            const size_t size = SN_PAD(sn_backend_buft_get_alloc_size(buft, output.second),
                                         sn_backend_buft_get_alignment(buft));
            bytes             = size > SIZE_MAX - bytes ? SIZE_MAX : bytes + size;
        }
        return bytes;
    }

    size_t RunnerCache::resident_bytes(sn_backend_dev_t device) const {
        const size_t committed = sd::resident_bytes(committed_, device);
        const size_t pending   = sd::resident_bytes(pending_, device);
        return pending > SIZE_MAX - committed ? SIZE_MAX : committed + pending;
    }

    sn_status RunnerCache::capture(sn_cgraph* graph) {
        if (outputs_.empty()) {
            return SN_STATUS_SUCCESS;
        }
        const auto tensors = cache_graph_tensors(graph);
        for (const auto& output : outputs_) {
            if (pending_.count(output.first) || !tensors.count(output.second)) {
                continue;
            }
            SN_ASSERT(sn_is_contiguous(output.second));
            sn_status status;
            auto entry = CachedTensor::copy(backend_, output.first, output.second, status);
            if (entry == nullptr) {
                return status;
            }
            pending_[output.first] = std::move(entry);
        }
        sn_backend_synchronize(backend_);
        return SN_STATUS_SUCCESS;
    }

    void RunnerCache::graph_end(bool success) {
        // Graph inputs can still reference the previous generation until graph end.
        if (success) {
            for (auto& entry : pending_) {
                committed_[entry.first] = std::move(entry.second);
            }
        }
        pending_.clear();
        outputs_.clear();
    }

    void RunnerCache::clear() {
        graph_end(false);
        committed_.clear();
    }

    sn_tensor* GraphCutTensorCache::get(const std::string& name) const {
        return cached_tensor(tensors_, name);
    }

    size_t GraphCutTensorCache::resident_bytes(sn_backend_dev_t device) const {
        return sd::resident_bytes(tensors_, device);
    }

    bool GraphCutTensorCache::can_bind_output(sn_backend_t backend, const sn_tensor* tensor) {
        return tensor != nullptr && tensor->view_src == nullptr && tensor->op != SN_OP_NONE &&
               sn_is_contiguous(tensor) && sn_backend_supports_op(backend, tensor);
    }

    bool GraphCutTensorCache::bind_outputs(const std::unordered_set<const sn_tensor*>& outputs) {
        for (const sn_tensor* output : outputs) {
            auto tensor = const_cast<sn_tensor*>(output);
            auto entry  = CachedTensor::allocate(backend_, tensor->name, tensor);
            if (entry == nullptr) {
                return false;
            }
            tensor->buffer         = entry->tensor->buffer;
            tensor->data           = entry->tensor->data;
            tensor->extra          = entry->tensor->extra;
            tensors_[tensor->name] = std::move(entry);
        }
        return true;
    }

    size_t GraphCutTensorCache::estimate_output_bytes(
        sn_cgraph* graph,
        const sn_graph_cut::Segment& segment) const {
        sn_backend_buffer_type_t buffer_type =
            sn_backend_get_default_buffer_type(backend_);
        if (buffer_type == nullptr) {
            return SIZE_MAX;
        }
        const size_t alignment = sn_backend_buft_get_alignment(buffer_type);
        size_t total_size      = 0;
        for (size_t output_idx = 0; output_idx < segment.output_node_indices.size(); ++output_idx) {
            sn_tensor* output = sn_graph_cut::output_tensor(graph, segment, output_idx);
            if (output == nullptr || !sn_graph_cut::is_graph_cut_tensor(output) ||
                !segment.future_cut_names.count(output->name)) {
                continue;
            }
            const sn_tensor* cached = get(output->name);
            if (cached != nullptr && output->buffer == cached->buffer && output->data == cached->data) {
                continue;
            }
            sn_tensor* source      = sn_graph_cut::cache_source_tensor(output);
            const size_t tensor_size = SN_PAD(
                sn_backend_buft_get_alloc_size(buffer_type, source), alignment);
            total_size = tensor_size > SIZE_MAX - total_size ? SIZE_MAX : total_size + tensor_size;
        }
        return total_size;
    }

    void GraphCutTensorCache::prune(const std::unordered_set<std::string>& keep_names) {
        for (auto it = tensors_.begin(); it != tensors_.end();) {
            it = keep_names.count(it->first) ? std::next(it) : tensors_.erase(it);
        }
    }

    sn_status GraphCutTensorCache::capture(sn_cgraph* graph,
                                             const sn_graph_cut::Segment& segment,
                                             const char* log_desc) {
        size_t copied_bytes = 0;
        size_t copied_count = 0;
        for (int index : segment.output_node_indices) {
            auto output = sn_graph_node(graph, index);
            if (!sn_graph_cut::is_graph_cut_tensor(output) ||
                !segment.future_cut_names.count(output->name)) {
                continue;
            }
            const sn_tensor* cached = get(output->name);
            if (cached != nullptr && output->buffer == cached->buffer && output->data == cached->data) {
                continue;
            }
            sn_status status;
            auto entry = CachedTensor::copy(backend_, output->name, sn_graph_cut::cache_source_tensor(output), status);
            if (entry == nullptr) {
                LOG_ERROR("%s failed to capture graph cut tensor: %s", log_desc, output->name);
                return status;
            }
            const size_t size = sn_backend_buffer_get_size(entry->buffer);
            copied_bytes      = size > SIZE_MAX - copied_bytes ? SIZE_MAX : copied_bytes + size;
            ++copied_count;
            tensors_[output->name] = std::move(entry);
        }
        sn_backend_synchronize(backend_);
        if (copied_count > 0) {
            LOG_DEBUG("%s graph cut cache added %6.2f MB (%zu tensors)",
                      log_desc, copied_bytes / (1024.f * 1024.f), copied_count);
        }
        return SN_STATUS_SUCCESS;
    }
}
