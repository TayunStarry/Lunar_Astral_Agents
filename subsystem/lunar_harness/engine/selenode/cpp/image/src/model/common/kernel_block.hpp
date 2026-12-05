#ifndef __SD_MODEL_COMMON_GGML_BLOCK_HPP__
#define __SD_MODEL_COMMON_GGML_BLOCK_HPP__

#include <cmath>
#include <cstdint>
#include <map>
#include <memory>
#include <set>
#include <stdexcept>
#include <string>
#include <tuple>
#include <unordered_map>
#include <utility>
#include <vector>

#include "core/kernel_extend.h"
#include "core/kernel_backend.h"
#include "core/graph_runner.h"
#include "model.h"

class SNBlock {
protected:
    typedef std::unordered_map<std::string, sn_tensor*> ParameterMap;
    typedef std::unordered_map<std::string, std::shared_ptr<SNBlock>> SNBlockMap;
    SNBlockMap blocks;
    ParameterMap params;

    static int64_t weight_scale_elements(const TensorStorage& storage, int64_t features, const std::string& name) {
        const auto elements = storage.nelements();
        if (elements != 1 && elements != features) {
            throw std::runtime_error("unsupported weight scale for '" + name + "': [" +
                                     std::to_string(storage.ne[0]) + ", " + std::to_string(storage.ne[1]) + ", " +
                                     std::to_string(storage.ne[2]) + ", " + std::to_string(storage.ne[3]) +
                                     "], expected a scalar or " + std::to_string(features) + " output scales");
        }
        return elements;
    }

    sn_type get_type(const std::string& name, const String2TensorStorage& tensor_storage_map, sn_type default_type) {
        sn_type wtype = default_type;
        auto iter       = tensor_storage_map.find(name);
        if (iter != tensor_storage_map.end()) {
            const TensorStorage& tensor_storage = iter->second;
            if (tensor_storage.expected_type != SN_TYPE_COUNT) {
                wtype = tensor_storage.expected_type;
            } else {
                wtype = tensor_storage.type;
            }
        }
        return wtype;
    }

    void init_blocks(sn_context* ctx, const String2TensorStorage& tensor_storage_map = {}, const std::string prefix = "") {
        for (auto& pair : blocks) {
            auto& block = pair.second;
            block->init(ctx, tensor_storage_map, prefix + pair.first);
        }
    }

    virtual void init_params(sn_context* ctx, const String2TensorStorage& tensor_storage_map = {}, const std::string prefix = "") {}

    virtual enum sn_op param_usage_op(const std::string& name) const {
        (void)name;
        return SN_OP_NONE;
    }

public:
    void init(sn_context* ctx, const String2TensorStorage& tensor_storage_map = {}, std::string prefix = "") {
        if (prefix.size() > 0) {
            prefix = prefix + ".";
        }
        init_params(ctx, tensor_storage_map, prefix);
        init_blocks(ctx, tensor_storage_map, prefix);
    }

    size_t get_params_num() {
        size_t num_tensors = params.size();
        for (auto& pair : blocks) {
            auto& block = pair.second;

            num_tensors += block->get_params_num();
        }
        return num_tensors;
    };

    size_t get_params_mem_size() {
        size_t mem_size = 0;
        for (auto& pair : blocks) {
            auto& block = pair.second;

            mem_size += block->get_params_mem_size();
        }

        for (auto& pair : params) {
            mem_size += sn_nbytes(pair.second);
        }

        return mem_size;
    }

    void get_param_tensors(std::map<std::string, sn_tensor*>& tensors, std::string prefix = "") {
        if (prefix.size() > 0) {
            prefix = prefix + ".";
        }
        for (auto& pair : blocks) {
            auto& block = pair.second;
            block->get_param_tensors(tensors, prefix + pair.first);
        }

        for (auto& pair : params) {
            sn_tensor* param           = pair.second;
            tensors[prefix + pair.first] = pair.second;
            sn_set_name(param, (prefix + pair.first).c_str());
        }
    }

    void get_param_tensor_ops(std::map<sn_tensor*, enum sn_op>& tensor_ops) {
        for (auto& pair : blocks) {
            pair.second->get_param_tensor_ops(tensor_ops);
        }
        for (auto& pair : params) {
            enum sn_op op = param_usage_op(pair.first);
            if (op != SN_OP_NONE) {
                tensor_ops[pair.second] = op;
            }
        }
    }

    virtual std::string get_desc() {
        return "SNBlock";
    }

    void get_all_blocks(std::vector<SNBlock*>& result) {
        result.push_back(this);
        for (auto& block_iter : blocks) {
            if (block_iter.second) {
                block_iter.second->get_all_blocks(result);
            }
        }
    }
};

class UnaryBlock : public SNBlock {
public:
    virtual sn_tensor* forward(SNRunnerContext* ctx, sn_tensor* x) = 0;
};

class Identity : public UnaryBlock {
public:
    sn_tensor* forward(SNRunnerContext* ctx, sn_tensor* x) override {
        return x;
    }
};

class Linear : public UnaryBlock {
protected:
    int64_t in_features;
    int64_t out_features;
    bool bias;
    bool force_f32;
    bool force_prec_f32;
    uint32_t precision_flags    = 0;
    bool has_weight_scale       = false;
    int w4_convrot_kind         = 0;
    bool int8_convrot           = false;
    int int8_convrot_group_size = 0;
    float scale;
    std::string prefix;

    void init_params(sn_context* ctx, const String2TensorStorage& tensor_storage_map = {}, const std::string prefix = "") override {
        this->prefix            = prefix;
        has_weight_scale        = false;
        int8_convrot            = false;
        int8_convrot_group_size = 0;
        auto weight_storage     = tensor_storage_map.find(prefix + "weight");
        w4_convrot_kind         = weight_storage != tensor_storage_map.end() ? weight_storage->second.w4_convrot_kind : 0;
        enum sn_type wtype    = get_type(prefix + "weight", tensor_storage_map, SN_TYPE_F32);
        if (!w4_convrot_kind && (in_features % sn_blck_size(wtype) != 0 || force_f32)) {
            wtype = SN_TYPE_F32;
        }
        if (w4_convrot_kind) {
            SN_ASSERT(wtype == SN_TYPE_I8 && in_features % 2 == 0);
            SN_ASSERT(weight_storage->second.ne[0] == in_features / 2 && weight_storage->second.ne[1] == out_features);
        }
        params["weight"] = sn_new_tensor_2d(ctx, wtype, w4_convrot_kind ? in_features / 2 : in_features, out_features);
        if (bias) {
            enum sn_type wtype = SN_TYPE_F32;
            params["bias"]       = sn_new_tensor_1d(ctx, wtype, out_features);
        }
        const bool is_int8_tensorwise = weight_storage != tensor_storage_map.end() && weight_storage->second.is_int8_tensorwise;
        auto weight_scale_storage     = tensor_storage_map.find(prefix + "weight_scale");
        if (weight_scale_storage != tensor_storage_map.end()) {
            const int64_t scale_nelements = weight_scale_elements(weight_scale_storage->second, out_features, prefix + "weight_scale");
            params["weight_scale"]        = sn_new_tensor_1d(ctx, SN_TYPE_F32, scale_nelements);
            has_weight_scale              = true;
        }
        if (w4_convrot_kind == 2) {
            params["weight_codebook"]  = sn_new_tensor_1d(ctx, SN_TYPE_F32, 16);
            params["weight_s_channel"] = sn_new_tensor_1d(ctx, SN_TYPE_F32, out_features);
        }
        if (is_int8_tensorwise || w4_convrot_kind) {
            SN_ASSERT(wtype == SN_TYPE_I8);
            SN_ASSERT(w4_convrot_kind == 2 || has_weight_scale);
            int8_convrot            = weight_storage->second.int8_convrot;
            int8_convrot_group_size = weight_storage->second.int8_convrot_group_size;
        }
    }

public:
    Linear(int64_t in_features,
           int64_t out_features,
           bool bias           = true,
           bool force_f32      = false,
           bool force_prec_f32 = false,
           float scale         = 1.f)
        : in_features(in_features),
          out_features(out_features),
          bias(bias),
          force_f32(force_f32),
          force_prec_f32(force_prec_f32),
          scale(scale) {}

    void set_scale(float scale_) {
        scale = scale_;
    }

    void set_precision_flags(uint32_t flags) {
        precision_flags = flags;
    }

    void set_force_prec_f32(bool force_prec_f32_) {
        force_prec_f32 = force_prec_f32_;
    }

    bool has_quantized_weight() const {
        auto it = params.find("weight");
        return it != params.end() && it->second != nullptr && sn_is_quantized(it->second->type);
    }

    sn_tensor* forward(SNRunnerContext* ctx, sn_tensor* x) override {
        const bool force_prec_f32 = sn_ext_force_prec_f32(ctx, this->force_prec_f32, precision_flags);
        sn_tensor* w            = params["weight"];
        const float scale         = ctx->linear_scale > 0.f ? ctx->linear_scale : this->scale;
        sn_tensor* weight_scale = has_weight_scale ? params["weight_scale"] : nullptr;
        w                         = sn_ext_prepare_linear_weight(ctx, w, x, force_prec_f32);
        sn_tensor* b            = nullptr;
        if (bias) {
            b = params["bias"];
        }
        sn_tensor* linear_bias = has_weight_scale ? nullptr : b;
        sn_tensor* out         = nullptr;
        // 内核只承载 GGUF 量化与 F8 权重；INT8/W4 检查点在装载期已被拒绝。
        SN_ASSERT(w->type != SN_TYPE_I8);
        if (has_weight_scale) {
            out = sn_ext_linear(ctx, x, w, nullptr, force_prec_f32, scale);
            out = sn_mul(ctx->sn_ctx, out, weight_scale);
            if (ctx->weight_adapter) {
                WeightAdapter::ForwardParams forward_params;
                forward_params.op_type               = WeightAdapter::ForwardParams::op_type_t::OP_LINEAR;
                forward_params.linear.force_prec_f32 = force_prec_f32;
                forward_params.linear.scale          = scale;
                out                                  = ctx->weight_adapter->add_lora_to_output(ctx, x, w, out, prefix, forward_params);
                if (b != nullptr) {
                    b = ctx->weight_adapter->patch_weight(ctx, b, prefix + "bias");
                }
            }
            if (b != nullptr) {
                out = sn_add_inplace(ctx->sn_ctx, out, b);
            }
            return out;
        }
        if (ctx->weight_adapter) {
            WeightAdapter::ForwardParams forward_params;
            forward_params.op_type               = WeightAdapter::ForwardParams::op_type_t::OP_LINEAR;
            forward_params.linear.force_prec_f32 = force_prec_f32;
            forward_params.linear.scale          = scale;
            out                                  = ctx->weight_adapter->forward_with_lora(ctx, x, w, linear_bias, prefix, forward_params);
        } else {
            out = sn_ext_linear(ctx, x, w, linear_bias, force_prec_f32, scale);
        }
        return out;
    }
};

__STATIC_INLINE__ bool support_get_rows(sn_type wtype) {
    switch (wtype) {
        case SN_TYPE_F16:
        case SN_TYPE_BF16:
        case SN_TYPE_Q8_0:
        case SN_TYPE_Q5_1:
        case SN_TYPE_Q5_0:
        case SN_TYPE_Q4_1:
        case SN_TYPE_Q4_0:
        case SN_TYPE_Q2_K:
        case SN_TYPE_Q3_K:
        case SN_TYPE_Q4_K:
        case SN_TYPE_Q5_K:
        case SN_TYPE_Q6_K:
            return true;
        default:
            return false;
    }
}

class Embedding : public UnaryBlock {
protected:
    int64_t embedding_dim;
    int64_t num_embeddings;
    bool is_int8_tensorwise     = false;
    int int8_convrot_group_size = 0;

    void init_params(sn_context* ctx, const String2TensorStorage& tensor_storage_map, const std::string prefix = "") override {
        auto weight_storage     = tensor_storage_map.find(prefix + "weight");
        is_int8_tensorwise      = weight_storage != tensor_storage_map.end() && weight_storage->second.is_int8_tensorwise;
        int8_convrot_group_size = 0;
        enum sn_type wtype    = get_type(prefix + "weight", tensor_storage_map, SN_TYPE_F32);
        if (is_int8_tensorwise) {
            SN_ASSERT(wtype == SN_TYPE_I8);
            auto scale_storage = tensor_storage_map.find(prefix + "weight_scale");
            SN_ASSERT(scale_storage != tensor_storage_map.end());
            const int64_t scale_nelements = weight_scale_elements(scale_storage->second, num_embeddings, prefix + "weight_scale");
            params["weight_scale"]        = sn_new_tensor_1d(ctx, SN_TYPE_F32, scale_nelements);
            if (weight_storage->second.int8_convrot) {
                int8_convrot_group_size = weight_storage->second.int8_convrot_group_size;
                int remainder           = int8_convrot_group_size;
                while (remainder > 1 && remainder % 4 == 0) {
                    remainder /= 4;
                }
                SN_ASSERT(remainder == 1 && embedding_dim % int8_convrot_group_size == 0);
            }
        } else if (!support_get_rows(wtype)) {
            wtype = SN_TYPE_F32;
        }
        params["weight"] = sn_new_tensor_2d(ctx, wtype, embedding_dim, num_embeddings);
    }

    enum sn_op param_usage_op(const std::string& name) const override {
        if (is_int8_tensorwise) {
            return SN_OP_CUSTOM;
        }
        return name == "weight" ? SN_OP_GET_ROWS : SN_OP_NONE;
    }

public:
    Embedding(int64_t num_embeddings, int64_t embedding_dim)
        : embedding_dim(embedding_dim),
          num_embeddings(num_embeddings) {
    }

    sn_tensor* forward(SNRunnerContext* ctx, sn_tensor* input_ids) override {
        return sn_ext_embedding(ctx, params["weight"], input_ids,
                                  is_int8_tensorwise ? params["weight_scale"] : nullptr, int8_convrot_group_size);
    }
};

class Conv1d : public UnaryBlock {
protected:
    int64_t in_channels;
    int64_t out_channels;
    int64_t groups;
    int kernel_size;
    int stride;
    int padding;
    int dilation;
    bool bias;
    bool force_prec_f32;

    void init_params(sn_context* ctx, const String2TensorStorage& tensor_storage_map = {}, const std::string prefix = "") override {
        sn_type wtype  = get_type(prefix + "weight", tensor_storage_map, SN_TYPE_F16);
        params["weight"] = sn_new_tensor_3d(ctx, wtype, kernel_size, in_channels / groups, out_channels);
        if (bias) {
            params["bias"] = sn_new_tensor_1d(ctx, SN_TYPE_F32, out_channels);
        }
    }

public:
    Conv1d(int64_t in_channels,
           int64_t out_channels,
           int kernel_size,
           int stride          = 1,
           int padding         = 0,
           int dilation        = 1,
           int64_t groups      = 1,
           bool bias           = true,
           bool force_prec_f32 = false)
        : in_channels(in_channels),
          out_channels(out_channels),
          groups(groups),
          kernel_size(kernel_size),
          stride(stride),
          padding(padding),
          dilation(dilation),
          bias(bias),
          force_prec_f32(force_prec_f32) {
        SN_ASSERT(in_channels > 0 && out_channels > 0 && groups > 0);
        SN_ASSERT(in_channels % groups == 0 && out_channels % groups == 0);
        SN_ASSERT(kernel_size > 0 && stride > 0 && padding >= 0 && dilation > 0);
    }

    std::string get_desc() override {
        return "Conv1d";
    }

    sn_tensor* forward(SNRunnerContext* ctx, sn_tensor* x) override {
        SN_ASSERT(x->ne[1] == in_channels);
        return sn_ext_conv_1d(ctx, x, params["weight"], bias ? params["bias"] : nullptr,
                                stride, padding, dilation, groups, force_prec_f32);
    }
};

class Conv2d : public UnaryBlock {
protected:
    int64_t in_channels;
    int64_t out_channels;
    std::pair<int, int> kernel_size;
    std::pair<int, int> stride;
    std::pair<int, int> padding;
    std::pair<int, int> dilation;
    bool bias;
    float scale = 1.f;
    std::string prefix;

    void init_params(sn_context* ctx, const String2TensorStorage& tensor_storage_map, const std::string prefix = "") override {
        this->prefix         = prefix;
        enum sn_type wtype = SN_TYPE_F16;
        params["weight"]     = sn_new_tensor_4d(ctx, wtype, kernel_size.second, kernel_size.first, in_channels, out_channels);
        if (bias) {
            enum sn_type wtype = SN_TYPE_F32;
            params["bias"]       = sn_new_tensor_1d(ctx, wtype, out_channels);
        }
    }

public:
    Conv2d(int64_t in_channels,
           int64_t out_channels,
           std::pair<int, int> kernel_size,
           std::pair<int, int> stride   = {1, 1},
           std::pair<int, int> padding  = {0, 0},
           std::pair<int, int> dilation = {1, 1},
           bool bias                    = true)
        : in_channels(in_channels),
          out_channels(out_channels),
          kernel_size(kernel_size),
          stride(stride),
          padding(padding),
          dilation(dilation),
          bias(bias) {}

    void set_scale(float scale_value) {
        scale = scale_value;
    }

    std::string get_desc() override {
        return "Conv2d";
    }

    sn_tensor* forward(SNRunnerContext* ctx, sn_tensor* x) override {
        const float scale = ctx->conv_scale > 0.f ? ctx->conv_scale : this->scale;
        sn_tensor* w    = params["weight"];
        sn_tensor* b    = nullptr;
        if (bias) {
            b = params["bias"];
        }
        if (ctx->weight_adapter) {
            WeightAdapter::ForwardParams forward_params;
            forward_params.op_type           = WeightAdapter::ForwardParams::op_type_t::OP_CONV2D;
            forward_params.conv2d.s0         = stride.second;
            forward_params.conv2d.s1         = stride.first;
            forward_params.conv2d.p0         = padding.second;
            forward_params.conv2d.p1         = padding.first;
            forward_params.conv2d.d0         = dilation.second;
            forward_params.conv2d.d1         = dilation.first;
            forward_params.conv2d.direct     = ctx->conv2d_direct_enabled;
            forward_params.conv2d.circular_x = ctx->circular_x_enabled;
            forward_params.conv2d.circular_y = ctx->circular_y_enabled;
            forward_params.conv2d.scale      = scale;
            return ctx->weight_adapter->forward_with_lora(ctx, x, w, b, prefix, forward_params);
        }
        return sn_ext_conv_2d(ctx,
                                x,
                                w,
                                b,
                                stride.second,
                                stride.first,
                                padding.second,
                                padding.first,
                                dilation.second,
                                dilation.first,
                                ctx->conv2d_direct_enabled,
                                ctx->circular_x_enabled,
                                ctx->circular_y_enabled,
                                scale);
    }
};

class Conv2d_grouped : public UnaryBlock {
protected:
    int64_t in_channels;
    int64_t out_channels;
    int groups;
    std::pair<int, int> kernel_size;
    std::pair<int, int> stride;
    std::pair<int, int> padding;
    std::pair<int, int> dilation;
    bool bias;
    float scale = 1.f;
    std::string prefix;

    void init_params(sn_context* ctx, const String2TensorStorage& tensor_storage_map, const std::string prefix = "") override {
        this->prefix         = prefix;
        enum sn_type wtype = SN_TYPE_F16;
        params["weight"]     = sn_new_tensor_4d(ctx, wtype, kernel_size.second, kernel_size.first, in_channels / groups, out_channels);
        if (bias) {
            enum sn_type wtype = SN_TYPE_F32;
            params["bias"]       = sn_new_tensor_1d(ctx, wtype, out_channels);
        }
    }

public:
    Conv2d_grouped(int64_t in_channels,
                   int64_t out_channels,
                   int groups,
                   std::pair<int, int> kernel_size,
                   std::pair<int, int> stride   = {1, 1},
                   std::pair<int, int> padding  = {0, 0},
                   std::pair<int, int> dilation = {1, 1},
                   bool bias                    = true)
        : in_channels(in_channels),
          out_channels(out_channels),
          groups(groups),
          kernel_size(kernel_size),
          stride(stride),
          padding(padding),
          dilation(dilation),
          bias(bias) {}

    void set_scale(float scale_value) {
        scale = scale_value;
    }

    std::string get_desc() override {
        return "Conv2d_grouped";
    }

    sn_tensor* forward(SNRunnerContext* ctx, sn_tensor* x) override {
        const float scale = ctx->conv_scale > 0.f ? ctx->conv_scale : this->scale;
        sn_tensor* w    = params["weight"];
        sn_tensor* b    = nullptr;
        if (bias) {
            b = params["bias"];
        }

        if (groups == 1) {
            if (ctx->weight_adapter) {
                WeightAdapter::ForwardParams forward_params;
                forward_params.op_type           = WeightAdapter::ForwardParams::op_type_t::OP_CONV2D;
                forward_params.conv2d.s0         = stride.second;
                forward_params.conv2d.s1         = stride.first;
                forward_params.conv2d.p0         = padding.second;
                forward_params.conv2d.p1         = padding.first;
                forward_params.conv2d.d0         = dilation.second;
                forward_params.conv2d.d1         = dilation.first;
                forward_params.conv2d.direct     = ctx->conv2d_direct_enabled;
                forward_params.conv2d.circular_x = ctx->circular_x_enabled;
                forward_params.conv2d.circular_y = ctx->circular_y_enabled;
                forward_params.conv2d.scale      = scale;
                return ctx->weight_adapter->forward_with_lora(ctx, x, w, b, prefix, forward_params);
            }
            return sn_ext_conv_2d(ctx, x, w, b,
                                    stride.second, stride.first,
                                    padding.second, padding.first,
                                    dilation.second, dilation.first,
                                    ctx->conv2d_direct_enabled,
                                    ctx->circular_x_enabled,
                                    ctx->circular_y_enabled,
                                    scale);
        }

        if (!ctx->weight_adapter || (groups == in_channels && groups == out_channels)) {
            return sn_ext_conv_2d_grouped(ctx, x, w, b, groups,
                                            stride.second, stride.first,
                                            padding.second, padding.first,
                                            dilation.second, dilation.first,
                                            ctx->conv2d_direct_enabled,
                                            ctx->circular_x_enabled,
                                            ctx->circular_y_enabled,
                                            scale);
        }

        int64_t ic_g = in_channels / groups;
        int64_t oc_g = out_channels / groups;

        std::vector<sn_tensor*> out_slices(groups);

        for (int i = 0; i < groups; ++i) {
            size_t x_offset  = i * ic_g * x->nb[2];
            sn_tensor* x_i = sn_view_4d(ctx->sn_ctx, x,
                                            x->ne[0], x->ne[1], ic_g, x->ne[3],
                                            x->nb[1], x->nb[2], x->nb[3],
                                            x_offset);

            size_t w_offset  = i * oc_g * w->nb[3];
            sn_tensor* w_i = sn_view_4d(ctx->sn_ctx, w,
                                            w->ne[0], w->ne[1], w->ne[2], oc_g,
                                            w->nb[1], w->nb[2], w->nb[3],
                                            w_offset);

            sn_tensor* b_i = nullptr;
            if (b) {
                size_t b_offset = i * oc_g * b->nb[0];
                b_i             = sn_view_1d(ctx->sn_ctx, b, oc_g, b_offset);
            }

            WeightAdapter::ForwardParams forward_params;
            forward_params.op_type           = WeightAdapter::ForwardParams::op_type_t::OP_CONV2D;
            forward_params.conv2d.s0         = stride.second;
            forward_params.conv2d.s1         = stride.first;
            forward_params.conv2d.p0         = padding.second;
            forward_params.conv2d.p1         = padding.first;
            forward_params.conv2d.d0         = dilation.second;
            forward_params.conv2d.d1         = dilation.first;
            forward_params.conv2d.direct     = ctx->conv2d_direct_enabled;
            forward_params.conv2d.circular_x = ctx->circular_x_enabled;
            forward_params.conv2d.circular_y = ctx->circular_y_enabled;
            forward_params.conv2d.scale      = scale;
            out_slices[i]                    = ctx->weight_adapter->forward_with_lora(ctx, x_i, w_i, b_i, prefix, forward_params);
        }

        sn_tensor* out = sn_ext_vec_concat(ctx, out_slices, 2);

        return out;
    }
};

class Conv3d : public UnaryBlock {
protected:
    int64_t in_channels;
    int64_t out_channels;
    std::tuple<int, int, int> kernel_size;
    std::tuple<int, int, int> stride;
    std::tuple<int, int, int> padding;
    std::tuple<int, int, int> dilation;
    bool bias;
    bool force_prec_f32;
    std::string prefix;

    void init_params(sn_context* ctx, const String2TensorStorage& tensor_storage_map, const std::string prefix = "") override {
        this->prefix         = prefix;
        enum sn_type wtype = SN_TYPE_F16;
        params["weight"]     = sn_new_tensor_4d(ctx,
                                                  wtype,
                                                  std::get<2>(kernel_size),
                                                  std::get<1>(kernel_size),
                                                  std::get<0>(kernel_size),
                                                  in_channels * out_channels);
        if (bias) {
            params["bias"] = sn_new_tensor_1d(ctx, SN_TYPE_F32, out_channels);
        }
    }

public:
    Conv3d(int64_t in_channels,
           int64_t out_channels,
           std::tuple<int, int, int> kernel_size,
           std::tuple<int, int, int> stride   = {1, 1, 1},
           std::tuple<int, int, int> padding  = {0, 0, 0},
           std::tuple<int, int, int> dilation = {1, 1, 1},
           bool bias                          = true,
           bool force_prec_f32                = false)
        : in_channels(in_channels),
          out_channels(out_channels),
          kernel_size(kernel_size),
          stride(stride),
          padding(padding),
          dilation(dilation),
          bias(bias),
          force_prec_f32(force_prec_f32) {}

    sn_tensor* forward(SNRunnerContext* ctx, sn_tensor* x) override {
        sn_tensor* w = params["weight"];
        sn_tensor* b = nullptr;
        if (ctx->weight_adapter) {
            w = ctx->weight_adapter->patch_weight(ctx, w, prefix + "weight");
            if (w->type != SN_TYPE_F16) {
                w = sn_cast(ctx->sn_ctx, w, SN_TYPE_F16);
            }
        }
        if (bias) {
            b = params["bias"];
            if (ctx->weight_adapter) {
                b = ctx->weight_adapter->patch_weight(ctx, b, prefix + "bias");
            }
        }
        return sn_ext_conv_3d(ctx, x, w, b, in_channels,
                                std::get<2>(stride), std::get<1>(stride), std::get<0>(stride),
                                std::get<2>(padding), std::get<1>(padding), std::get<0>(padding),
                                std::get<2>(dilation), std::get<1>(dilation), std::get<0>(dilation),
                                force_prec_f32, ctx->conv3d_direct_enabled);
    }
};

class LayerNorm : public UnaryBlock {
protected:
    int64_t normalized_shape;
    float eps;
    bool elementwise_affine;
    bool bias;
    std::string prefix;

    void init_params(sn_context* ctx, const String2TensorStorage& tensor_storage_map = {}, const std::string prefix = "") override {
        this->prefix = prefix;
        if (elementwise_affine) {
            enum sn_type wtype = SN_TYPE_F32;
            params["weight"]     = sn_new_tensor_1d(ctx, wtype, normalized_shape);
            if (bias) {
                enum sn_type wtype = SN_TYPE_F32;
                params["bias"]       = sn_new_tensor_1d(ctx, wtype, normalized_shape);
            }
        }
    }

public:
    LayerNorm(int64_t normalized_shape,
              float eps               = 1e-05f,
              bool elementwise_affine = true,
              bool bias               = true)
        : normalized_shape(normalized_shape),
          eps(eps),
          elementwise_affine(elementwise_affine),
          bias(bias) {}

    sn_tensor* forward(SNRunnerContext* ctx, sn_tensor* x) override {
        sn_tensor* w = nullptr;
        sn_tensor* b = nullptr;

        if (elementwise_affine) {
            w = params["weight"];
            if (ctx->weight_adapter) {
                w = ctx->weight_adapter->patch_weight(ctx, w, prefix + "weight");
            }
            if (bias) {
                b = params["bias"];
                if (ctx->weight_adapter) {
                    b = ctx->weight_adapter->patch_weight(ctx, b, prefix + "bias");
                }
            }
        }
        return sn_ext_layer_norm(ctx, x, w, b, eps);
    }
};

class GroupNorm : public SNBlock {
protected:
    int num_groups;
    int64_t num_channels;
    float eps;
    bool affine;
    std::string prefix;

    void init_params(sn_context* ctx, const String2TensorStorage& tensor_storage_map = {}, const std::string prefix = "") override {
        this->prefix = prefix;
        if (affine) {
            enum sn_type wtype      = SN_TYPE_F32;
            enum sn_type bias_wtype = SN_TYPE_F32;
            params["weight"]          = sn_new_tensor_1d(ctx, wtype, num_channels);
            params["bias"]            = sn_new_tensor_1d(ctx, bias_wtype, num_channels);
        }
    }

public:
    GroupNorm(int num_groups,
              int64_t num_channels,
              float eps   = 1e-05f,
              bool affine = true)
        : num_groups(num_groups),
          num_channels(num_channels),
          eps(eps),
          affine(affine) {}

    sn_tensor* forward(SNRunnerContext* ctx, sn_tensor* x) {
        sn_tensor* w = nullptr;
        sn_tensor* b = nullptr;
        if (affine) {
            w = params["weight"];
            b = params["bias"];
            if (ctx->weight_adapter) {
                w = ctx->weight_adapter->patch_weight(ctx, w, prefix + "weight");
                b = ctx->weight_adapter->patch_weight(ctx, b, prefix + "bias");
            }
        }
        return sn_ext_group_norm(ctx, x, w, b, num_groups, eps);
    }
};

class GroupNorm32 : public GroupNorm {
public:
    GroupNorm32(int64_t num_channels)
        : GroupNorm(32, num_channels, 1e-06f) {}
};

class RMSNorm : public UnaryBlock {
protected:
    int64_t hidden_size;
    float eps;
    bool elementwise_affine;
    std::string prefix;

    void init_params(sn_context* ctx, const String2TensorStorage& tensor_storage_map = {}, std::string prefix = "") override {
        this->prefix = prefix;
        if (!elementwise_affine) {
            return;
        }
        enum sn_type wtype = SN_TYPE_F32;
        params["weight"]     = sn_new_tensor_1d(ctx, wtype, hidden_size);
    }

public:
    RMSNorm(int64_t hidden_size,
            float eps               = 1e-06f,
            bool elementwise_affine = true)
        : hidden_size(hidden_size),
          eps(eps),
          elementwise_affine(elementwise_affine) {}

    sn_tensor* forward(SNRunnerContext* ctx, sn_tensor* x) override {
        if (!elementwise_affine) {
            return sn_rms_norm(ctx->sn_ctx, x, eps);
        }
        sn_tensor* w = params["weight"];
        if (ctx->weight_adapter) {
            w = ctx->weight_adapter->patch_weight(ctx, w, prefix + "weight");
        }
        x = sn_rms_norm(ctx->sn_ctx, x, eps);
        // The affine multiply may run on a different backend after normalization falls back.
        x = sn_mul(ctx->sn_ctx, x, w);
        return x;
    }
};

class MultiheadAttention : public SNBlock {
protected:
    int64_t embed_dim;
    int64_t n_head;
    bool proj_in;
    std::string q_proj_name;
    std::string k_proj_name;
    std::string v_proj_name;
    std::string in_proj_name;
    std::string out_proj_name;

public:
    MultiheadAttention(int64_t embed_dim,
                       int64_t n_head,
                       bool qkv_proj_bias        = true,
                       bool out_proj_bias        = true,
                       bool proj_in              = false,
                       std::string q_proj_name   = "q_proj",
                       std::string k_proj_name   = "k_proj",
                       std::string v_proj_name   = "v_proj",
                       std::string in_proj_name  = "in_proj",
                       std::string out_proj_name = "out_proj")
        : embed_dim(embed_dim),
          n_head(n_head),
          proj_in(proj_in),
          q_proj_name(q_proj_name),
          k_proj_name(k_proj_name),
          v_proj_name(v_proj_name),
          in_proj_name(in_proj_name),
          out_proj_name(out_proj_name) {
        if (proj_in) {
            blocks[in_proj_name] = std::shared_ptr<SNBlock>(new Linear(embed_dim, embed_dim * 3, qkv_proj_bias));
        } else {
            blocks[q_proj_name] = std::shared_ptr<SNBlock>(new Linear(embed_dim, embed_dim, qkv_proj_bias));
            blocks[k_proj_name] = std::shared_ptr<SNBlock>(new Linear(embed_dim, embed_dim, qkv_proj_bias));
            blocks[v_proj_name] = std::shared_ptr<SNBlock>(new Linear(embed_dim, embed_dim, qkv_proj_bias));
        }
        blocks[out_proj_name] = std::shared_ptr<SNBlock>(new Linear(embed_dim, embed_dim, out_proj_bias));
    }

    // x: [N, n_token, embed_dim]
    sn_tensor* forward(SNRunnerContext* ctx,
                         sn_tensor* x,
                         sn_tensor* mask = nullptr) {
        auto out_proj = std::dynamic_pointer_cast<Linear>(blocks[out_proj_name]);

        sn_tensor* q;
        sn_tensor* k;
        sn_tensor* v;
        if (proj_in) {
            auto in_proj = std::dynamic_pointer_cast<Linear>(blocks[in_proj_name]);
            auto qkv     = in_proj->forward(ctx, x);
            auto qkv_vec = sn_ext_chunk(ctx, qkv, 3, 0);
            q            = qkv_vec[0];
            k            = qkv_vec[1];
            v            = qkv_vec[2];
        } else {
            auto q_proj = std::dynamic_pointer_cast<Linear>(blocks[q_proj_name]);
            auto k_proj = std::dynamic_pointer_cast<Linear>(blocks[k_proj_name]);
            auto v_proj = std::dynamic_pointer_cast<Linear>(blocks[v_proj_name]);

            q = q_proj->forward(ctx, x);
            k = k_proj->forward(ctx, x);
            v = v_proj->forward(ctx, x);
        }

        x = sn_ext_attention_ext(ctx, q, k, v, n_head, mask, false);  // [N, n_token, embed_dim]

        x = out_proj->forward(ctx, x);  // [N, n_token, embed_dim]
        return x;
    }
};

#endif  // __SD_MODEL_COMMON_GGML_BLOCK_HPP__
