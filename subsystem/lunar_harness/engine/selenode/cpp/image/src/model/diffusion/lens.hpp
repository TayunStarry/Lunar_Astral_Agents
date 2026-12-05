#ifndef __SD_MODEL_DIFFUSION_LENS_HPP__
#define __SD_MODEL_DIFFUSION_LENS_HPP__

#include <cinttypes>
#include <memory>
#include <vector>
#include "core/pe_cache.h"

#include "model/common/block.hpp"
#include "model/common/rope.hpp"
#include "model/diffusion/flux.hpp"
#include "model/diffusion/model.hpp"
#include "model/diffusion/qwen_image.hpp"

namespace Lens {
    constexpr int LENS_GRAPH_SIZE = 40960;

    struct LensConfig {
        int patch_size              = 2;
        int64_t in_channels         = 128;
        int64_t out_channels        = 32;
        int num_layers              = 48;
        int64_t attention_head_dim  = 64;
        int64_t num_attention_heads = 24;
        int64_t joint_attention_dim = 2880;
        int selected_layer_count    = 4;
        int theta                   = 10000;
        std::vector<int> axes_dim   = {8, 28, 28};
        int axes_dim_sum            = 64;

        static LensConfig detect_from_weights(const String2TensorStorage& tensor_storage_map, const std::string& prefix) {
            LensConfig config;
            config.num_layers = 0;
            for (const auto& [name, tensor_storage] : tensor_storage_map) {
                if (!starts_with(name, prefix)) {
                    continue;
                }
                if (ends_with(name, "img_in.weight") && tensor_storage.n_dims == 2) {
                    config.in_channels = tensor_storage.logical_ne0();
                    int64_t inner_dim  = tensor_storage.ne[1];
                    if (config.attention_head_dim > 0) {
                        config.num_attention_heads = inner_dim / config.attention_head_dim;
                    }
                } else if (ends_with(name, "txt_in.weight") && tensor_storage.n_dims == 2) {
                    config.selected_layer_count = static_cast<int>(tensor_storage.logical_ne0() / config.joint_attention_dim);
                } else if (ends_with(name, "proj_out.weight") && tensor_storage.n_dims == 2) {
                    int64_t patch_area  = config.patch_size * config.patch_size;
                    config.out_channels = tensor_storage.ne[1] / patch_area;
                } else if (ends_with(name, "transformer_blocks.0.attn.norm_q.weight") && tensor_storage.n_dims == 1) {
                    config.attention_head_dim = tensor_storage.ne[0];
                }

                size_t pos = name.find("transformer_blocks.");
                if (pos != std::string::npos) {
                    auto items = split_string(name.substr(pos), '.');
                    if (items.size() > 1) {
                        int block_index = atoi(items[1].c_str());
                        if (block_index + 1 > config.num_layers) {
                            config.num_layers = block_index + 1;
                        }
                    }
                }
            }
            if (config.num_layers == 0) {
                config.num_layers = 48;
            }
            config.axes_dim_sum = 0;
            for (int axis_dim : config.axes_dim) {
                config.axes_dim_sum += axis_dim;
            }
            LOG_VERBOSE("lens: num_layers = %d, selected_layer_count = %d, hidden_size = %" PRId64 ", num_attention_heads = %" PRId64 ", attention_head_dim = %" PRId64 ", in_channels = %" PRId64 ", out_channels = %" PRId64,
                        config.num_layers,
                        config.selected_layer_count,
                        config.num_attention_heads * config.attention_head_dim,
                        config.num_attention_heads,
                        config.attention_head_dim,
                        config.in_channels,
                        config.out_channels);
            return config;
        }
    };

    struct LensTimestepProjEmbeddings : public SNBlock {
        LensTimestepProjEmbeddings(int64_t embedding_dim) {
            blocks["timestep_embedder"] = std::make_shared<Qwen::TimestepEmbedding>(256, embedding_dim);
        }

        sn_tensor* forward(SNRunnerContext* ctx, sn_tensor* timesteps) {
            auto timestep_embedder = std::dynamic_pointer_cast<Qwen::TimestepEmbedding>(blocks["timestep_embedder"]);
            auto timesteps_proj    = sn_ext_timestep_embedding(ctx, timesteps, 256, 10000, 1000.f);
            return timestep_embedder->forward(ctx, timesteps_proj);
        }
    };

    struct LensGateMLP : public SNBlock {
        LensGateMLP(int64_t dim, int64_t hidden_dim) {
            blocks["w1"] = std::make_shared<Linear>(dim, hidden_dim, false);
            blocks["w2"] = std::make_shared<Linear>(hidden_dim, dim, false);
            blocks["w3"] = std::make_shared<Linear>(dim, hidden_dim, false);
        }

        sn_tensor* forward(SNRunnerContext* ctx, sn_tensor* x) {
            auto w1 = std::dynamic_pointer_cast<Linear>(blocks["w1"]);
            auto w2 = std::dynamic_pointer_cast<Linear>(blocks["w2"]);
            auto w3 = std::dynamic_pointer_cast<Linear>(blocks["w3"]);

            auto gate = w1->forward(ctx, x);
            auto up   = w3->forward(ctx, x);
            x         = sn_swiglu_split(ctx->sn_ctx, gate, up);
            return w2->forward(ctx, x);
        }
    };

    struct LensJointAttention : public SNBlock {
        int64_t dim_head;
        int64_t num_heads;

        LensJointAttention(int64_t query_dim,
                           int64_t dim_head,
                           int64_t num_heads,
                           float eps = 1e-5f)
            : dim_head(dim_head), num_heads(num_heads) {
            int64_t inner_dim = dim_head * num_heads;
            blocks["img_qkv"] = std::make_shared<Linear>(query_dim, inner_dim * 3, true);
            blocks["txt_qkv"] = std::make_shared<Linear>(query_dim, inner_dim * 3, true);

            blocks["norm_q"]       = std::make_shared<RMSNorm>(dim_head, eps);
            blocks["norm_k"]       = std::make_shared<RMSNorm>(dim_head, eps);
            blocks["norm_added_q"] = std::make_shared<RMSNorm>(dim_head, eps);
            blocks["norm_added_k"] = std::make_shared<RMSNorm>(dim_head, eps);

            blocks["to_out.0"]   = std::make_shared<Linear>(inner_dim, query_dim, true);
            blocks["to_add_out"] = std::make_shared<Linear>(inner_dim, query_dim, true);
        }

        std::pair<sn_tensor*, sn_tensor*> forward(SNRunnerContext* ctx,
                                                      sn_tensor* img,
                                                      sn_tensor* txt,
                                                      sn_tensor* pe,
                                                      sn_tensor* mask = nullptr) {
            auto img_qkv    = std::dynamic_pointer_cast<Linear>(blocks["img_qkv"]);
            auto txt_qkv    = std::dynamic_pointer_cast<Linear>(blocks["txt_qkv"]);
            auto norm_q     = std::dynamic_pointer_cast<RMSNorm>(blocks["norm_q"]);
            auto norm_k     = std::dynamic_pointer_cast<RMSNorm>(blocks["norm_k"]);
            auto norm_add_q = std::dynamic_pointer_cast<RMSNorm>(blocks["norm_added_q"]);
            auto norm_add_k = std::dynamic_pointer_cast<RMSNorm>(blocks["norm_added_k"]);
            auto to_out_0   = std::dynamic_pointer_cast<Linear>(blocks["to_out.0"]);
            auto to_add_out = std::dynamic_pointer_cast<Linear>(blocks["to_add_out"]);
            int64_t n_img   = img->ne[1];
            int64_t n_txt   = txt->ne[1];
            int64_t N       = img->ne[2];
            int64_t inner   = dim_head * num_heads;

            auto img_qkv_f = img_qkv->forward(ctx, img);
            auto txt_qkv_f = txt_qkv->forward(ctx, txt);
            auto split_qkv = [&](sn_tensor* qkv, int i) {
                int64_t qkv_dim = qkv->ne[0] / 3;
                return sn_view_4d(ctx->sn_ctx, qkv, dim_head, qkv_dim / dim_head, qkv->ne[1], qkv->ne[2] * qkv->ne[3],
                                    dim_head * qkv->nb[0], qkv->nb[1], qkv->nb[2], i * qkv_dim * qkv->nb[0]);
            };
            auto img_q = split_qkv(img_qkv_f, 0);
            auto img_k = split_qkv(img_qkv_f, 1);
            auto img_v = split_qkv(img_qkv_f, 2);
            img_q      = norm_q->forward(ctx, img_q);
            img_k      = norm_k->forward(ctx, img_k);

            auto txt_q = split_qkv(txt_qkv_f, 0);
            auto txt_k = split_qkv(txt_qkv_f, 1);
            auto txt_v = split_qkv(txt_qkv_f, 2);
            txt_q      = norm_add_q->forward(ctx, txt_q);
            txt_k      = norm_add_k->forward(ctx, txt_k);

            auto q = sn_concat(ctx->sn_ctx, img_q, txt_q, 2);
            auto k = sn_concat(ctx->sn_ctx, img_k, txt_k, 2);
            auto v = sn_concat(ctx->sn_ctx, img_v, txt_v, 2);

            auto attn = Rope::attention(ctx, q, k, v, pe, mask, (1.0f / 128.f));

            auto img_attn_out = sn_view_3d(ctx->sn_ctx,
                                             attn,
                                             inner,
                                             n_img,
                                             N,
                                             attn->nb[1],
                                             attn->nb[2],
                                             0);
            auto txt_attn_out = sn_view_3d(ctx->sn_ctx,
                                             attn,
                                             inner,
                                             n_txt,
                                             N,
                                             attn->nb[1],
                                             attn->nb[2],
                                             n_img * attn->nb[1]);

            img_attn_out = to_out_0->forward(ctx, sn_cont(ctx->sn_ctx, img_attn_out));
            txt_attn_out = to_add_out->forward(ctx, sn_cont(ctx->sn_ctx, txt_attn_out));
            return {img_attn_out, txt_attn_out};
        }
    };

    struct LensTransformerBlock : public SNBlock {
        LensTransformerBlock(int64_t dim,
                             int64_t num_attention_heads,
                             int64_t attention_head_dim,
                             float eps = 1e-6f) {
            int64_t mlp_hidden_dim = dim / 3 * 8;
            blocks["img_mod.1"]    = std::make_shared<Linear>(dim, 6 * dim, true);
            blocks["txt_mod.1"]    = std::make_shared<Linear>(dim, 6 * dim, true);
            blocks["img_norm1"]    = std::make_shared<RMSNorm>(dim, eps);
            blocks["img_norm2"]    = std::make_shared<RMSNorm>(dim, eps);
            blocks["txt_norm1"]    = std::make_shared<RMSNorm>(dim, eps);
            blocks["txt_norm2"]    = std::make_shared<RMSNorm>(dim, eps);
            blocks["img_mlp"]      = std::make_shared<LensGateMLP>(dim, mlp_hidden_dim);
            blocks["txt_mlp"]      = std::make_shared<LensGateMLP>(dim, mlp_hidden_dim);
            blocks["attn"]         = std::make_shared<LensJointAttention>(dim, attention_head_dim, num_attention_heads);
        }

        std::pair<sn_tensor*, sn_tensor*> forward(SNRunnerContext* ctx,
                                                      sn_tensor* img,
                                                      sn_tensor* txt,
                                                      sn_tensor* t_emb,
                                                      sn_tensor* pe) {
            auto img_mod_1 = std::dynamic_pointer_cast<Linear>(blocks["img_mod.1"]);
            auto txt_mod_1 = std::dynamic_pointer_cast<Linear>(blocks["txt_mod.1"]);
            auto img_norm1 = std::dynamic_pointer_cast<RMSNorm>(blocks["img_norm1"]);
            auto img_norm2 = std::dynamic_pointer_cast<RMSNorm>(blocks["img_norm2"]);
            auto txt_norm1 = std::dynamic_pointer_cast<RMSNorm>(blocks["txt_norm1"]);
            auto txt_norm2 = std::dynamic_pointer_cast<RMSNorm>(blocks["txt_norm2"]);
            auto img_mlp   = std::dynamic_pointer_cast<LensGateMLP>(blocks["img_mlp"]);
            auto txt_mlp   = std::dynamic_pointer_cast<LensGateMLP>(blocks["txt_mlp"]);
            auto attn      = std::dynamic_pointer_cast<LensJointAttention>(blocks["attn"]);

            auto temb = sn_silu(ctx->sn_ctx, t_emb);

            auto img_mod_params = img_mod_1->forward(ctx, temb);
            auto img_mod_vec    = sn_ext_chunk(ctx, img_mod_params, 6, 0);
            auto txt_mod_params = txt_mod_1->forward(ctx, temb);
            auto txt_mod_vec    = sn_ext_chunk(ctx, txt_mod_params, 6, 0);

            auto img_normed    = img_norm1->forward(ctx, img);
            auto img_modulated = Flux::modulate(ctx, img_normed, img_mod_vec[0], img_mod_vec[1]);
            auto txt_normed    = txt_norm1->forward(ctx, txt);
            auto txt_modulated = Flux::modulate(ctx, txt_normed, txt_mod_vec[0], txt_mod_vec[1]);

            auto [img_attn_output, txt_attn_output] = attn->forward(ctx, img_modulated, txt_modulated, pe);

            img = sn_add(ctx->sn_ctx, img, sn_mul(ctx->sn_ctx, img_attn_output, img_mod_vec[2]));
            txt = sn_add(ctx->sn_ctx, txt, sn_mul(ctx->sn_ctx, txt_attn_output, txt_mod_vec[2]));

            auto img_normed2    = img_norm2->forward(ctx, img);
            auto img_modulated2 = Flux::modulate(ctx, img_normed2, img_mod_vec[3], img_mod_vec[4]);
            auto txt_normed2    = txt_norm2->forward(ctx, txt);
            auto txt_modulated2 = Flux::modulate(ctx, txt_normed2, txt_mod_vec[3], txt_mod_vec[4]);

            img = sn_add(ctx->sn_ctx, img, sn_mul(ctx->sn_ctx, img_mlp->forward(ctx, img_modulated2), img_mod_vec[5]));
            txt = sn_add(ctx->sn_ctx, txt, sn_mul(ctx->sn_ctx, txt_mlp->forward(ctx, txt_modulated2), txt_mod_vec[5]));
            return {img, txt};
        }
    };

    struct LensAdaLayerNormContinuous : public SNBlock {
        int64_t hidden_size;
        float eps;

        LensAdaLayerNormContinuous(int64_t hidden_size, float eps = 1e-6f)
            : hidden_size(hidden_size), eps(eps) {
            blocks["linear"] = std::make_shared<Linear>(hidden_size, hidden_size * 2, true);
        }

        sn_tensor* forward(SNRunnerContext* ctx, sn_tensor* x, sn_tensor* conditioning) {
            auto linear = std::dynamic_pointer_cast<Linear>(blocks["linear"]);
            auto mods   = sn_ext_chunk(ctx, linear->forward(ctx, sn_silu(ctx->sn_ctx, conditioning)), 2, 0);
            auto scale  = mods[0];
            auto shift  = mods[1];
            x           = sn_norm(ctx->sn_ctx, x, eps);
            return Flux::modulate(ctx, x, shift, scale);
        }
    };

    class LensModel : public SNBlock {
    public:
        LensConfig config;

        LensModel() = default;
        LensModel(LensConfig config)
            : config(config) {
            int64_t inner_dim         = config.num_attention_heads * config.attention_head_dim;
            blocks["time_text_embed"] = std::make_shared<LensTimestepProjEmbeddings>(inner_dim);
            blocks["img_in"]          = std::make_shared<Linear>(config.in_channels, inner_dim, true);
            blocks["txt_in"]          = std::make_shared<Linear>(config.joint_attention_dim * config.selected_layer_count, inner_dim, true);
            for (int i = 0; i < config.selected_layer_count; ++i) {
                blocks["txt_norm." + std::to_string(i)] = std::make_shared<RMSNorm>(config.joint_attention_dim, 1e-5f);
            }
            for (int i = 0; i < config.num_layers; ++i) {
                blocks["transformer_blocks." + std::to_string(i)] = std::make_shared<LensTransformerBlock>(inner_dim,
                                                                                                           config.num_attention_heads,
                                                                                                           config.attention_head_dim);
            }
            blocks["norm_out"] = std::make_shared<LensAdaLayerNormContinuous>(inner_dim, 1e-6f);
            blocks["proj_out"] = std::make_shared<Linear>(inner_dim, config.patch_size * config.patch_size * config.out_channels, true);
        }

        sn_tensor* forward(SNRunnerContext* ctx,
                             sn_tensor* x,
                             sn_tensor* timestep,
                             sn_tensor* context,
                             sn_tensor* pe) {
            SN_ASSERT(context != nullptr);
            int64_t W = x->ne[0];
            int64_t H = x->ne[1];
            int64_t C = x->ne[2];
            int64_t N = x->ne[3];

            auto time_text_embed = std::dynamic_pointer_cast<LensTimestepProjEmbeddings>(blocks["time_text_embed"]);
            auto img_in          = std::dynamic_pointer_cast<Linear>(blocks["img_in"]);
            auto txt_in          = std::dynamic_pointer_cast<Linear>(blocks["txt_in"]);
            auto norm_out        = std::dynamic_pointer_cast<LensAdaLayerNormContinuous>(blocks["norm_out"]);
            auto proj_out        = std::dynamic_pointer_cast<Linear>(blocks["proj_out"]);

            auto t_emb = time_text_embed->forward(ctx, timestep);

            auto img = sn_reshape_3d(ctx->sn_ctx, x, W * H, C, N);
            img      = sn_cont(ctx->sn_ctx, sn_ext_torch_permute(ctx, img, 1, 0, 2, 3));
            img      = img_in->forward(ctx, img);

            std::vector<sn_tensor*> txt_chunks = sn_ext_chunk(ctx, context, config.selected_layer_count, 0);
            sn_tensor* txt                     = nullptr;
            for (int i = 0; i < config.selected_layer_count; ++i) {
                auto txt_norm = std::dynamic_pointer_cast<RMSNorm>(blocks["txt_norm." + std::to_string(i)]);
                auto chunk    = txt_norm->forward(ctx, txt_chunks[i]);
                txt           = txt == nullptr ? chunk : sn_concat(ctx->sn_ctx, txt, chunk, 0);
            }
            txt = txt_in->forward(ctx, txt);

            sd::sn_graph_cut::mark_graph_cut(img, "lens.prelude", "img");
            sd::sn_graph_cut::mark_graph_cut(txt, "lens.prelude", "txt");

            for (int i = 0; i < config.num_layers; ++i) {
                auto block = std::dynamic_pointer_cast<LensTransformerBlock>(blocks["transformer_blocks." + std::to_string(i)]);
                auto out   = block->forward(ctx, img, txt, t_emb, pe);
                img        = out.first;
                txt        = out.second;
                sd::sn_graph_cut::mark_graph_cut(img, "lens.transformer_blocks." + std::to_string(i), "img");
                sd::sn_graph_cut::mark_graph_cut(txt, "lens.transformer_blocks." + std::to_string(i), "txt");
            }

            img = norm_out->forward(ctx, img, t_emb);
            img = proj_out->forward(ctx, img);

            auto out = sn_cont(ctx->sn_ctx, sn_ext_torch_permute(ctx, img, 1, 0, 2, 3));
            out      = sn_reshape_4d(ctx->sn_ctx, out, W, H, config.patch_size * config.patch_size * config.out_channels, N);
            return out;
        }
    };

    struct LensRunner : public DiffusionModelRunner {
        sd::PECache pe_cache_;
        LensConfig config;
        LensModel lens;

        LensRunner(sn_backend_t backend,
                   const String2TensorStorage& tensor_storage_map      = {},
                   const std::string prefix                            = "",
                   std::shared_ptr<RunnerWeightManager> weight_manager = nullptr)
            : DiffusionModelRunner(backend, prefix, weight_manager),
              config(LensConfig::detect_from_weights(tensor_storage_map, prefix)) {
            lens = LensModel(config);
            lens.init(params_ctx, tensor_storage_map, prefix);
        }

        std::string get_desc() override {
            return "lens";
        }

        void get_param_tensors(std::map<std::string, sn_tensor*>& tensors, const std::string& prefix) override {
            lens.get_param_tensors(tensors, prefix);
        }

        sn_cgraph* build_graph(const sd::Tensor<float>& x_tensor,
                                 const sd::Tensor<float>& timesteps_tensor,
                                 const sd::Tensor<float>& context_tensor) {
            sn_cgraph* gf        = new_graph_custom(LENS_GRAPH_SIZE);
            sn_tensor* x         = make_input(x_tensor);
            sn_tensor* timesteps = make_input(timesteps_tensor);
            SN_ASSERT(x->ne[3] == 1);
            SN_ASSERT(!context_tensor.empty());
            sn_tensor* context = make_input(context_tensor);

            sd::PECacheKey pe_key("lens.pe");
            pe_key.add_shape(x).add_shape(context).add(config.theta).add(config.axes_dim).add(config.axes_dim_sum);
            pe_key.add(circular_x_enabled).add(circular_y_enabled);
            auto pe = make_input(pe_cache_.get_or_create(pe_key, [&]() {
                auto pe_vec = finish_rope_pe(Rope::gen_lens_pe(static_cast<int>(x->ne[1]),
                                                               static_cast<int>(x->ne[0]),
                                                               static_cast<int>(x->ne[3]),
                                                               static_cast<int>(context->ne[1]),
                                                               config.theta,
                                                               config.axes_dim));
                int pos_len = static_cast<int>(pe_vec.size() / config.axes_dim_sum / 2);
                return sd::Tensor<float>({2, 2, config.axes_dim_sum / 2, pos_len}, std::move(pe_vec));
            }));

            auto runner_ctx  = get_context();
            sn_tensor* out = lens.forward(&runner_ctx, x, timesteps, context, pe);
            sn_build_forward_expand(gf, out);
            return gf;
        }

        sd::Tensor<float> compute(int n_threads,
                                  const sd::Tensor<float>& x,
                                  const sd::Tensor<float>& timesteps,
                                  const sd::Tensor<float>& context) {
            auto get_graph = [&]() -> sn_cgraph* {
                return build_graph(x, timesteps, context);
            };
            return restore_trailing_singleton_dims(SNRunner::compute(get_graph, n_threads, false), x.dim());
        }

        sd::Tensor<float> compute(int n_threads,
                                  const DiffusionParams& diffusion_params) override {
            SN_ASSERT(diffusion_params.x != nullptr);
            SN_ASSERT(diffusion_params.timesteps != nullptr);
            return compute(n_threads,
                           *diffusion_params.x,
                           *diffusion_params.timesteps,
                           tensor_or_empty(diffusion_params.context));
        }
    };
}  // namespace Lens

#endif  // __SD_MODEL_DIFFUSION_LENS_HPP__
