#ifndef __SD_CORE_SN_RUNNER_H__
#define __SD_CORE_SN_RUNNER_H__

#include <cstddef>
#include <functional>
#include <map>
#include <memory>
#include <optional>
#include <string>
#include <unordered_map>
#include <unordered_set>
#include <utility>
#include <vector>

#include "core/execution_engine.h"
#include "core/tensor_kernel.hpp"
#include "core/util.h"
#include "device_residency_manager.h"

/* SDXL with LoRA requires more space */
#define MAX_PARAMS_TENSOR_NUM 32768
#define MAX_GRAPH_SIZE 327680

struct SNRunnerContext;

struct AttentionProcessor {
    virtual ~AttentionProcessor()                                                                                                              = default;
    virtual sn_tensor* apply(SNRunnerContext& ctx, const std::string& layer, sn_tensor* query, sn_tensor* output, int64_t heads) const = 0;
};

struct WeightAdapter {
    struct ForwardParams {
        enum class op_type_t {
            OP_LINEAR,
            OP_CONV2D,
        } op_type;
        struct {
            bool force_prec_f32 = false;
            float scale         = 1.f;
        } linear;
        struct conv2d_params_t {
            int s0          = 1;
            int s1          = 1;
            int p0          = 0;
            int p1          = 0;
            int d0          = 1;
            int d1          = 1;
            bool direct     = false;
            bool circular_x = false;
            bool circular_y = false;
            float scale     = 1.f;
        } conv2d;
    };

    virtual sn_tensor* patch_weight(SNRunnerContext* runner_ctx,
                                      sn_tensor* weight,
                                      const std::string& weight_name) = 0;

    virtual sn_tensor* forward_with_lora(SNRunnerContext* runner_ctx,
                                           sn_tensor* x,
                                           sn_tensor* w,
                                           sn_tensor* b,
                                           const std::string& prefix,
                                           ForwardParams forward_params) = 0;

    virtual sn_tensor* add_lora_to_output(SNRunnerContext* runner_ctx,
                                            sn_tensor* x,
                                            sn_tensor* w,
                                            sn_tensor* output,
                                            const std::string& prefix,
                                            ForwardParams forward_params) = 0;

    virtual size_t get_extra_graph_size() = 0;
};

struct SNRunnerContext {
    sn_backend_t backend                                           = nullptr;
    sn_context* sn_ctx                                           = nullptr;
    sn_cgraph* graph                                               = nullptr;
    bool flash_attn_enabled                                          = false;
    bool sage_attn_enabled                                           = false;
    float linear_scale                                               = 0.f;
    float conv_scale                                                 = 0.f;
    float attn_scale                                                 = 0.f;
    bool conv2d_direct_enabled                                       = false;
    bool conv3d_direct_enabled                                       = false;
    bool circular_x_enabled                                          = false;
    bool circular_y_enabled                                          = false;
    sn_tensor* ip_context                                          = nullptr;
    float ip_scale                                                   = 1.0f;
    const AttentionProcessor* attn2_processor                        = nullptr;
    std::shared_ptr<WeightAdapter> weight_adapter                    = nullptr;
    std::vector<std::pair<sn_tensor*, std::string>>* debug_tensors = nullptr;
    std::function<sn_tensor*(const std::string&)> get_cache_tensor;
    std::function<void(const std::string&, sn_tensor*)> cache_tensor;
    std::function<void(sn_tensor*, const void*)> set_backend_tensor_data;

    void capture_tensor(const std::string& name, sn_tensor* tensor) {
        if (debug_tensors == nullptr || tensor == nullptr) {
            return;
        }
        sn_tensor* snapshot = sn_cont(sn_ctx, tensor);
        sn_tensor* dst      = sn_dup_tensor(sn_ctx, snapshot);
        snapshot              = sn_cpy(sn_ctx, snapshot, dst);
        sn_set_output(snapshot);
        debug_tensors->push_back({snapshot, name});
    }

    sn_tensor* load_cache_tensor(const std::string& name) const {
        if (!get_cache_tensor) {
            return nullptr;
        }
        return get_cache_tensor(name);
    }

    void expand_graph(sn_tensor* tensor) const {
        if (graph != nullptr && tensor != nullptr) {
            sn_build_forward_expand(graph, tensor);
        }
    }

    void persist_cache_tensor(const std::string& name, sn_tensor* tensor) const {
        if (!cache_tensor || tensor == nullptr) {
            return;
        }
        cache_tensor(name, tensor);
    }

    void bind_backend_tensor_data(sn_tensor* tensor, const void* data) const {
        if (!set_backend_tensor_data || tensor == nullptr || data == nullptr) {
            return;
        }
        set_backend_tensor_data(tensor, data);
    }
};

struct SNRunner {
private:
    std::shared_ptr<sd::ExecutionEngine> execution_engine_;
    sd::ExecutionSession& execution_session_;
    sn_status last_compute_status_ = SN_STATUS_SUCCESS;

protected:
    typedef std::function<sn_cgraph*()> get_graph_cb_t;

    sn_backend_t runtime_backend = nullptr;

    sn_context* params_ctx = nullptr;

    sn_context* compute_ctx = nullptr;
    std::unique_ptr<std::max_align_t[]> compute_ctx_buffer_;
    bool graph_active_ = false;

    std::shared_ptr<WeightAdapter> weight_adapter = nullptr;
    std::weak_ptr<DeviceResidencyManager> residency_manager;
    bool params_tensor_set_dirty_ = true;

    std::vector<float> one_vec = {1.f};
    sn_tensor* one_tensor    = nullptr;

    std::vector<int> zero_int_vec = {0};
    sn_tensor* zero_int_tensor  = nullptr;

    std::map<sn_tensor*, const void*> backend_tensor_data_map;
    std::vector<std::pair<sn_tensor*, std::string>> debug_tensors;
    const std::string final_result_name = "sn_runner_final_result_tensor";

    bool flash_attn_enabled    = false;
    bool sage_attn_enabled     = false;
    float linear_scale         = 0.f;
    float conv_scale           = 0.f;
    float attn_scale           = 0.f;
    bool conv2d_direct_enabled = false;
    bool conv3d_direct_enabled = false;
    bool circular_x_enabled    = false;
    bool circular_y_enabled    = false;

    std::unordered_set<const sn_tensor*> params_tensor_set_;

    template <typename T>
    static sd::Tensor<T> take_or_empty(std::optional<sd::Tensor<T>> tensor) {
        if (!tensor.has_value()) {
            return {};
        }
        return std::move(*tensor);
    }

    template <typename T>
    static sd::Tensor<T> restore_trailing_singleton_dims(std::optional<sd::Tensor<T>> tensor,
                                                         size_t expected_dim) {
        return restore_trailing_singleton_dims(take_or_empty(std::move(tensor)), expected_dim);
    }

    template <typename T>
    static sd::Tensor<T> restore_trailing_singleton_dims(sd::Tensor<T> tensor,
                                                         size_t expected_dim) {
        if (tensor.empty()) {
            return tensor;
        }
        while (static_cast<size_t>(tensor.dim()) < expected_dim) {
            tensor.unsqueeze_(tensor.dim());
        }
        return tensor;
    }

    void alloc_params_ctx();

    void free_params_ctx();

    void alloc_compute_ctx();

    void free_compute_ctx();

    void rebuild_params_tensor_set();

    sn_tensor* canonical_param_tensor(sn_tensor* tensor);

    std::vector<sn_tensor*> collect_used_param_tensors(sn_cgraph* gf);

    void prepare_build_in_tensor_before();

    void prepare_build_in_tensor_after(sn_cgraph* gf);

    sn_cgraph* new_graph_custom(size_t graph_size);

    sn_cgraph* get_compute_graph(get_graph_cb_t get_graph);

    bool prepare_compute_graph(get_graph_cb_t get_graph,
                               sn_cgraph** gf_out);

    size_t reusable_compute_buffer_bytes() const {
        return execution_session_.compute_bytes();
    }

    bool has_cache_tensors() const {
        return !execution_session_.cache().empty();
    }

public:
    bool runner_start();

    bool runner_started() const { return execution_session_.started(); }

    void runner_end();

public:
    virtual std::string get_desc() = 0;

    SNRunner(sn_backend_t backend,
               std::shared_ptr<DeviceResidencyManager> manager = nullptr);

    virtual ~SNRunner();

    // Binding a graph schedules cache outputs at registration instead of graph end.
    virtual SNRunnerContext get_context(sn_cgraph* graph = nullptr);

    void reset_compute_ctx();

public:
    void free_cache_ctx_and_buffer();

    // do copy after alloc graph
    void set_backend_tensor_data(sn_tensor* tensor, const void* data);

    template <typename T>
    sn_tensor* make_input(const sd::Tensor<T>& tensor) {
        sn_tensor* input = sd::make_sn_tensor(compute_ctx, tensor, false);
        set_backend_tensor_data(input, tensor.data());
        return input;
    }

    template <typename T>
    sn_tensor* make_optional_input(const sd::Tensor<T>& tensor) {
        if (tensor.empty()) {
            return nullptr;
        }
        return make_input(tensor);
    }

    template <typename T>
    sn_tensor* make_optional_input(const sd::Tensor<T>* tensor) {
        if (tensor == nullptr) {
            return nullptr;
        }
        return make_input(*tensor);
    }

    sn_tensor* to_backend(sn_tensor* tensor);

    void cache(const std::string name, sn_tensor* tensor, sn_cgraph* graph = nullptr);

    sn_tensor* get_cache_tensor_by_name(const std::string& name) {
        return execution_session_.cache().get(name);
    }

    std::optional<sd::Tensor<float>> compute(get_graph_cb_t get_graph,
                                             int n_threads,
                                             bool auto_runner_end                      = true,
                                             bool no_return                            = false,
                                             const std::function<bool()>& read_outputs = {});

    sn_status last_compute_status() const { return last_compute_status_; }

    void set_flash_attention_enabled(bool enabled) {
        flash_attn_enabled = enabled;
    }

    void set_sage_attention_enabled(bool enabled) {
        if (sage_attn_enabled != enabled) {
            free_cache_ctx_and_buffer();
            execution_session_.clear_plan_cache();
            sage_attn_enabled = enabled;
        }
    }

    void set_scale_overrides(float linear_scale, float attn_scale, float conv_scale = 0.f) {
        this->linear_scale = linear_scale;
        this->attn_scale   = attn_scale;
        this->conv_scale   = conv_scale;
    }

    void set_conv2d_direct_enabled(bool enabled) {
        conv2d_direct_enabled = enabled;
    }

    void set_conv3d_direct_enabled(bool enabled) {
        conv3d_direct_enabled = enabled;
    }

    void set_circular_axes(bool circular_x, bool circular_y) {
        circular_x_enabled = circular_x;
        circular_y_enabled = circular_y;
    }

    void set_weight_adapter(const std::shared_ptr<WeightAdapter>& adapter) {
        weight_adapter = adapter;
    }

    void set_max_graph_vram_bytes(size_t max_vram_bytes) {
        execution_session_.set_max_backend_bytes(max_vram_bytes);
    }

    void set_graph_cut_layer_split_enabled(bool enabled);

    void set_graph_cut_layer_split_backend_vram_limits(const std::vector<size_t>& limits);

    void set_runtime_backends(const std::vector<sn_backend_t>& backends);
};

#endif  // __SD_CORE_SN_RUNNER_H__
