#ifndef __SD_MODEL_TE_PH3_IMAGE_CONNECTOR_HPP__
#define __SD_MODEL_TE_PH3_IMAGE_CONNECTOR_HPP__

#include "core/graph_runner.h"
#include "model/common/kernel_block.hpp"

struct PH3ImageTextConnector : public UnaryBlock {
    static constexpr int64_t input_dim  = 5 * 2560;
    static constexpr int64_t output_dim = 5120;

    PH3ImageTextConnector() {
        blocks["proj"] = std::make_shared<Linear>(input_dim, output_dim, false, true, true);
    }

    void init_params(sn_context* ctx,
                     const String2TensorStorage& tensor_storage_map = {},
                     const std::string prefix                       = "") override {
        for (const auto* name : {"input_mean", "input_std"}) {
            params[name] = sn_new_tensor_1d(ctx, SN_TYPE_F32, input_dim);
        }
        for (const auto* name : {"output_mean", "output_std", "sink_embedding"}) {
            params[name] = sn_new_tensor_1d(ctx, SN_TYPE_F32, output_dim);
        }
    }

    sn_tensor* forward(SNRunnerContext* ctx, sn_tensor* x) override {
        auto proj = std::dynamic_pointer_cast<Linear>(blocks["proj"]);
        x         = sn_div(ctx->sn_ctx, sn_sub(ctx->sn_ctx, x, params["input_mean"]), params["input_std"]);
        x         = proj->forward(ctx, x);
        x         = sn_add(ctx->sn_ctx, sn_mul(ctx->sn_ctx, x, params["output_std"]), params["output_mean"]);
        auto sink = sn_repeat(ctx->sn_ctx, params["sink_embedding"], sn_ext_slice(ctx, x, 1, 0, 1));
        if (x->ne[1] == 1) {
            return sink;
        }
        return sn_concat(ctx->sn_ctx, sink, sn_ext_slice(ctx, x, 1, 1, x->ne[1]), 1);
    }
};

struct PH3ImageTextConnectorRunner : public SNRunner {
    PH3ImageTextConnector model;
    static constexpr const char* prefix = "text_encoders.connector";

    PH3ImageTextConnectorRunner(sn_backend_t backend,
                                const String2TensorStorage& tensor_storage_map,
                                std::shared_ptr<RunnerWeightManager> weight_manager = nullptr)
        : SNRunner(backend, weight_manager) {
        model.init(params_ctx, tensor_storage_map, prefix);
    }

    std::string get_desc() override {
        return "ph3_image_text_connector";
    }

    void get_param_tensors(std::map<std::string, sn_tensor*>& tensors) {
        model.get_param_tensors(tensors, prefix);
    }

    sd::Tensor<float> compute(int n_threads, const sd::Tensor<float>& hidden_states) {
        auto get_graph = [&]() {
            auto gf         = sn_new_graph(compute_ctx);
            auto x          = make_input(hidden_states);
            auto runner_ctx = get_context();
            sn_build_forward_expand(gf, model.forward(&runner_ctx, x));
            return gf;
        };
        return take_or_empty(SNRunner::compute(get_graph, n_threads, false));
    }
};

#endif  // __SD_MODEL_TE_PH3_IMAGE_CONNECTOR_HPP__
