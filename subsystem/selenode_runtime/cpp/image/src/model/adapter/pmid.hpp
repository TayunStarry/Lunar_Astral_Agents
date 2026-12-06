#ifndef __SD_MODEL_ADAPTER_PMID_HPP__
#define __SD_MODEL_ADAPTER_PMID_HPP__

#include "core/kernel_extend.h"
#include "core/graph_runner.h"
#include "core/util.h"
#include "model/common/kernel_block.hpp"

#include "model/common/block.hpp"
#include "model/te/clip.hpp"

struct FuseBlock : public SNBlock {
    // network hparams
    int in_dim;
    int out_dim;
    int hidden_dim;
    bool use_residue;

public:
    FuseBlock(int i_d, int o_d, int h_d, bool use_residue = true)
        : in_dim(i_d), out_dim(o_d), hidden_dim(h_d), use_residue(use_residue) {
        blocks["fc1"]       = std::shared_ptr<SNBlock>(new Linear(in_dim, hidden_dim, true));
        blocks["fc2"]       = std::shared_ptr<SNBlock>(new Linear(hidden_dim, out_dim, true));
        blocks["layernorm"] = std::shared_ptr<SNBlock>(new LayerNorm(in_dim));
    }

    sn_tensor* forward(SNRunnerContext* ctx, sn_tensor* x) {
        // x: [N, channels, h, w]

        auto fc1        = std::dynamic_pointer_cast<Linear>(blocks["fc1"]);
        auto fc2        = std::dynamic_pointer_cast<Linear>(blocks["fc2"]);
        auto layer_norm = std::dynamic_pointer_cast<LayerNorm>(blocks["layernorm"]);

        sn_tensor* r = x;
        // x = sn_ext_layer_norm(ctx, x, ln_w, ln_b);
        x = layer_norm->forward(ctx, x);
        // x = sn_add(ctx, sn_mul_mat(ctx, fc1_w, x),  fc1_b);
        x = fc1->forward(ctx, x);
        x = sn_ext_gelu(ctx, x, true);
        x = fc2->forward(ctx, x);
        // x = sn_add(ctx, sn_mul_mat(ctx, fc2_w, x),  fc2_b);
        if (use_residue)
            x = sn_add(ctx->sn_ctx, x, r);
        return x;
    }
};

struct PMFeedForward : public SNBlock {
    // network hparams
    int dim;

public:
    PMFeedForward(int d, int multi = 4)
        : dim(d) {
        int inner_dim = dim * multi;
        blocks["0"]   = std::shared_ptr<SNBlock>(new LayerNorm(dim));
        blocks["1"]   = std::shared_ptr<SNBlock>(new Mlp(dim, inner_dim, dim, false));
    }

    sn_tensor* forward(SNRunnerContext* ctx,
                         sn_tensor* x) {
        auto norm = std::dynamic_pointer_cast<LayerNorm>(blocks["0"]);
        auto ff   = std::dynamic_pointer_cast<Mlp>(blocks["1"]);

        x = norm->forward(ctx, x);
        x = ff->forward(ctx, x);
        return x;
    }
};

struct PerceiverAttention : public SNBlock {
    // network hparams
    float scale;   // = dim_head**-0.5
    int dim_head;  // = dim_head
    int heads;     // = heads
public:
    PerceiverAttention(int dim, int dim_h = 64, int h = 8)
        : scale(powf(static_cast<float>(dim_h), -0.5f)), dim_head(dim_h), heads(h) {
        int inner_dim    = dim_head * heads;
        blocks["norm1"]  = std::shared_ptr<SNBlock>(new LayerNorm(dim));
        blocks["norm2"]  = std::shared_ptr<SNBlock>(new LayerNorm(dim));
        blocks["to_q"]   = std::shared_ptr<SNBlock>(new Linear(dim, inner_dim, false));
        blocks["to_kv"]  = std::shared_ptr<SNBlock>(new Linear(dim, inner_dim * 2, false));
        blocks["to_out"] = std::shared_ptr<SNBlock>(new Linear(inner_dim, dim, false));
    }

    sn_tensor* reshape_tensor(sn_context* ctx,
                                sn_tensor* x,
                                int heads) {
        int64_t ne[4];
        for (int i = 0; i < 4; ++i)
            ne[i] = x->ne[i];
        x = sn_reshape_4d(ctx, x, x->ne[0] / heads, heads, x->ne[1], x->ne[2]);
        x = sn_cont(ctx, sn_permute(ctx, x, 0, 2, 1, 3));
        return x;
    }

    std::vector<sn_tensor*> chunk_half(sn_context* ctx,
                                         sn_tensor* x) {
        auto tlo = sn_view_4d(ctx, x, x->ne[0] / 2, x->ne[1], x->ne[2], x->ne[3], x->nb[1], x->nb[2], x->nb[3], 0);
        auto tli = sn_view_4d(ctx, x, x->ne[0] / 2, x->ne[1], x->ne[2], x->ne[3], x->nb[1], x->nb[2], x->nb[3], x->nb[0] * x->ne[0] / 2);
        return {sn_cont(ctx, tlo),
                sn_cont(ctx, tli)};
    }

    sn_tensor* forward(SNRunnerContext* ctx,
                         sn_tensor* x,
                         sn_tensor* latents) {
        // x (torch.Tensor): image features
        //     shape (b, n1, D)
        // latent (torch.Tensor): latent features
        //     shape (b, n2, D)
        int64_t ne[4];
        for (int i = 0; i < 4; ++i)
            ne[i] = latents->ne[i];

        auto norm1 = std::dynamic_pointer_cast<LayerNorm>(blocks["norm1"]);
        auto norm2 = std::dynamic_pointer_cast<LayerNorm>(blocks["norm2"]);
        x          = norm1->forward(ctx, x);
        latents    = norm2->forward(ctx, latents);
        auto to_q  = std::dynamic_pointer_cast<Linear>(blocks["to_q"]);
        auto q     = to_q->forward(ctx, latents);

        auto kv_input = sn_concat(ctx->sn_ctx, x, latents, 1);
        auto to_kv    = std::dynamic_pointer_cast<Linear>(blocks["to_kv"]);
        auto kv       = to_kv->forward(ctx, kv_input);
        auto k        = sn_view_4d(ctx->sn_ctx, kv, kv->ne[0] / 2, kv->ne[1], kv->ne[2], kv->ne[3], kv->nb[1] / 2, kv->nb[2] / 2, kv->nb[3] / 2, 0);
        auto v        = sn_view_4d(ctx->sn_ctx, kv, kv->ne[0] / 2, kv->ne[1], kv->ne[2], kv->ne[3], kv->nb[1] / 2, kv->nb[2] / 2, kv->nb[3] / 2, kv->nb[0] * (kv->ne[0] / 2));
        k             = sn_cont(ctx->sn_ctx, k);
        v             = sn_cont(ctx->sn_ctx, v);
        q             = reshape_tensor(ctx->sn_ctx, q, heads);
        k             = reshape_tensor(ctx->sn_ctx, k, heads);
        v             = reshape_tensor(ctx->sn_ctx, v, heads);
        scale         = 1.f / sqrt(sqrt((float)dim_head));
        k             = sn_ext_scale(ctx, k, scale, true);
        q             = sn_ext_scale(ctx, q, scale, true);
        // auto weight = sn_mul_mat(ctx, q, k);
        auto weight = sn_mul_mat(ctx->sn_ctx, k, q);  // NOTE order of mul is opposite to pytorch

        // SN's softmax() is equivalent to pytorch's softmax(x, dim=-1)
        // in this case, dimension along which Softmax will be computed is the last dim
        // in torch and the first dim in SN, consistent with the convention that pytorch's
        // last dimension (varying most rapidly) corresponds to SN's first (varying most rapidly).
        // weight = sn_soft_max(ctx, weight);
        weight = sn_soft_max_inplace(ctx->sn_ctx, weight);
        v      = sn_cont(ctx->sn_ctx, sn_transpose(ctx->sn_ctx, v));
        // auto out = sn_mul_mat(ctx, weight, v);
        auto out    = sn_mul_mat(ctx->sn_ctx, v, weight);  // NOTE order of mul is opposite to pytorch
        out         = sn_cont(ctx->sn_ctx, sn_permute(ctx->sn_ctx, out, 0, 2, 1, 3));
        out         = sn_reshape_3d(ctx->sn_ctx, out, ne[0], ne[1], sn_nelements(out) / (ne[0] * ne[1]));
        auto to_out = std::dynamic_pointer_cast<Linear>(blocks["to_out"]);
        out         = to_out->forward(ctx, out);
        return out;
    }
};

struct FacePerceiverResampler : public SNBlock {
    // network hparams
    int depth;

public:
    FacePerceiverResampler(int dim           = 768,
                           int d             = 4,
                           int dim_head      = 64,
                           int heads         = 16,
                           int embedding_dim = 1280,
                           int output_dim    = 768,
                           int ff_mult       = 4)
        : depth(d) {
        blocks["proj_in"]  = std::shared_ptr<SNBlock>(new Linear(embedding_dim, dim, true));
        blocks["proj_out"] = std::shared_ptr<SNBlock>(new Linear(dim, output_dim, true));
        blocks["norm_out"] = std::shared_ptr<SNBlock>(new LayerNorm(output_dim));

        for (int i = 0; i < depth; i++) {
            std::string name = "layers." + std::to_string(i) + ".0";
            blocks[name]     = std::shared_ptr<SNBlock>(new PerceiverAttention(dim, dim_head, heads));
            name             = "layers." + std::to_string(i) + ".1";
            blocks[name]     = std::shared_ptr<SNBlock>(new PMFeedForward(dim, ff_mult));
        }
    }

    sn_tensor* forward(SNRunnerContext* ctx,
                         sn_tensor* latents,
                         sn_tensor* x) {
        // x: [N, channels, h, w]
        auto proj_in  = std::dynamic_pointer_cast<Linear>(blocks["proj_in"]);
        auto proj_out = std::dynamic_pointer_cast<Linear>(blocks["proj_out"]);
        auto norm_out = std::dynamic_pointer_cast<LayerNorm>(blocks["norm_out"]);

        x = proj_in->forward(ctx, x);
        for (int i = 0; i < depth; i++) {
            std::string name = "layers." + std::to_string(i) + ".0";
            auto attn        = std::dynamic_pointer_cast<PerceiverAttention>(blocks[name]);
            name             = "layers." + std::to_string(i) + ".1";
            auto ff          = std::dynamic_pointer_cast<PMFeedForward>(blocks[name]);
            auto t           = attn->forward(ctx, x, latents);
            latents          = sn_add(ctx->sn_ctx, t, latents);
            t                = ff->forward(ctx, latents);
            latents          = sn_add(ctx->sn_ctx, t, latents);
        }
        latents = proj_out->forward(ctx, latents);
        latents = norm_out->forward(ctx, latents);
        return latents;
    }
};

struct QFormerPerceiver : public SNBlock {
    // network hparams
    int num_tokens;
    int cross_attention_dim;
    bool use_residul;

public:
    QFormerPerceiver(int id_embeddings_dim, int cross_attention_d, int num_t, int embedding_dim = 1024, bool use_r = true, int ratio = 4)
        : cross_attention_dim(cross_attention_d), num_tokens(num_t), use_residul(use_r) {
        blocks["token_proj"]          = std::shared_ptr<SNBlock>(new Mlp(id_embeddings_dim,
                                                                           id_embeddings_dim * ratio,
                                                                           cross_attention_dim * num_tokens,
                                                                           true));
        blocks["token_norm"]          = std::shared_ptr<SNBlock>(new LayerNorm(cross_attention_d));
        blocks["perceiver_resampler"] = std::shared_ptr<SNBlock>(new FacePerceiverResampler(
            cross_attention_dim,
            4,
            128,
            cross_attention_dim / 128,
            embedding_dim,
            cross_attention_dim,
            4));
    }

    sn_tensor* forward(SNRunnerContext* ctx,
                         sn_tensor* x,
                         sn_tensor* last_hidden_state) {
        // x: [N, channels, h, w]
        auto token_proj          = std::dynamic_pointer_cast<Mlp>(blocks["token_proj"]);
        auto token_norm          = std::dynamic_pointer_cast<LayerNorm>(blocks["token_norm"]);
        auto perceiver_resampler = std::dynamic_pointer_cast<FacePerceiverResampler>(blocks["perceiver_resampler"]);

        x                = token_proj->forward(ctx, x);
        int64_t nel      = sn_nelements(x);
        x                = sn_reshape_3d(ctx->sn_ctx, x, cross_attention_dim, num_tokens, nel / (cross_attention_dim * num_tokens));
        x                = token_norm->forward(ctx, x);
        sn_tensor* out = perceiver_resampler->forward(ctx, x, last_hidden_state);
        if (use_residul)
            out = sn_add(ctx->sn_ctx, x, out);
        return out;
    }
};

struct FuseModule : public SNBlock {
    // network hparams
    int embed_dim;

public:
    FuseModule(int imb_d)
        : embed_dim(imb_d) {
        blocks["mlp1"]       = std::shared_ptr<SNBlock>(new FuseBlock(imb_d * 2, imb_d, imb_d, false));
        blocks["mlp2"]       = std::shared_ptr<SNBlock>(new FuseBlock(imb_d, imb_d, imb_d, true));
        blocks["layer_norm"] = std::shared_ptr<SNBlock>(new LayerNorm(embed_dim));
    }

    sn_tensor* fuse_fn(SNRunnerContext* ctx,
                         sn_tensor* prompt_embeds,
                         sn_tensor* id_embeds) {
        auto mlp1       = std::dynamic_pointer_cast<FuseBlock>(blocks["mlp1"]);
        auto mlp2       = std::dynamic_pointer_cast<FuseBlock>(blocks["mlp2"]);
        auto layer_norm = std::dynamic_pointer_cast<LayerNorm>(blocks["layer_norm"]);

        auto stacked_id_embeds = sn_concat(ctx->sn_ctx, prompt_embeds, id_embeds, 0);

        stacked_id_embeds = mlp1->forward(ctx, stacked_id_embeds);
        stacked_id_embeds = sn_add(ctx->sn_ctx, stacked_id_embeds, prompt_embeds);
        stacked_id_embeds = mlp2->forward(ctx, stacked_id_embeds);
        stacked_id_embeds = layer_norm->forward(ctx, stacked_id_embeds);

        return stacked_id_embeds;
    }

    sn_tensor* forward(SNRunnerContext* ctx,
                         sn_tensor* prompt_embeds,
                         sn_tensor* id_embeds,
                         sn_tensor* class_tokens_mask,
                         sn_tensor* class_tokens_mask_pos,
                         sn_tensor* left,
                         sn_tensor* right) {
        // x: [N, channels, h, w]

        sn_tensor* valid_id_embeds = id_embeds;
        // # slice out the image token embeddings
        sn_set_name(class_tokens_mask_pos, "class_tokens_mask_pos");
        sn_set_name(prompt_embeds, "prompt_embeds");
        sn_tensor* image_token_embeds = sn_get_rows(ctx->sn_ctx, prompt_embeds, class_tokens_mask_pos);
        sn_set_name(image_token_embeds, "image_token_embeds");
        valid_id_embeds                = sn_reshape_2d(ctx->sn_ctx, valid_id_embeds, valid_id_embeds->ne[0],
                                                         sn_nelements(valid_id_embeds) / valid_id_embeds->ne[0]);
        sn_tensor* stacked_id_embeds = fuse_fn(ctx, image_token_embeds, valid_id_embeds);

        if (left && right) {
            stacked_id_embeds = sn_concat(ctx->sn_ctx, left, stacked_id_embeds, 1);
            stacked_id_embeds = sn_concat(ctx->sn_ctx, stacked_id_embeds, right, 1);
        } else if (left) {
            stacked_id_embeds = sn_concat(ctx->sn_ctx, left, stacked_id_embeds, 1);
        } else if (right) {
            stacked_id_embeds = sn_concat(ctx->sn_ctx, stacked_id_embeds, right, 1);
        }

        class_tokens_mask                  = sn_cont(ctx->sn_ctx, sn_transpose(ctx->sn_ctx, class_tokens_mask));
        class_tokens_mask                  = sn_repeat(ctx->sn_ctx, class_tokens_mask, prompt_embeds);
        prompt_embeds                      = sn_mul(ctx->sn_ctx, prompt_embeds, class_tokens_mask);
        sn_tensor* updated_prompt_embeds = sn_add(ctx->sn_ctx, prompt_embeds, stacked_id_embeds);
        sn_set_name(updated_prompt_embeds, "updated_prompt_embeds");
        return updated_prompt_embeds;
    }
};

struct PhotoMakerIDEncoderBlock : public CLIPVisionModelProjection {
    PhotoMakerIDEncoderBlock()
        : CLIPVisionModelProjection(OPENAI_CLIP_VIT_L_14) {
        blocks["visual_projection_2"] = std::shared_ptr<SNBlock>(new Linear(1024, 1280, false));
        blocks["fuse_module"]         = std::shared_ptr<SNBlock>(new FuseModule(2048));
    }

    FuseModule& fusion() { return *std::static_pointer_cast<FuseModule>(blocks.at("fuse_module")); }

    sn_tensor* project(SNRunnerContext* ctx, sn_tensor* id_pixel_values) {
        // x: [N, channels, h, w]
        auto vision_model        = std::dynamic_pointer_cast<CLIPVisionModel>(blocks["vision_model"]);
        auto visual_projection   = std::dynamic_pointer_cast<CLIPProjection>(blocks["visual_projection"]);
        auto visual_projection_2 = std::dynamic_pointer_cast<Linear>(blocks["visual_projection_2"]);

        sn_tensor* shared_id_embeds = vision_model->forward(ctx, id_pixel_values);          // [N, hidden_size]
        sn_tensor* id_embeds        = visual_projection->forward(ctx, shared_id_embeds);    // [N, proj_dim(768)]
        sn_tensor* id_embeds_2      = visual_projection_2->forward(ctx, shared_id_embeds);  // [N, 1280]

        id_embeds   = sn_cont(ctx->sn_ctx, sn_permute(ctx->sn_ctx, id_embeds, 2, 0, 1, 3));
        id_embeds_2 = sn_cont(ctx->sn_ctx, sn_permute(ctx->sn_ctx, id_embeds_2, 2, 0, 1, 3));

        id_embeds = sn_concat(ctx->sn_ctx, id_embeds, id_embeds_2, 2);  // [batch_size, seq_length, 1, 2048] check whether concat at dim 2 is right
        id_embeds = sn_cont(ctx->sn_ctx, sn_permute(ctx->sn_ctx, id_embeds, 1, 2, 0, 3));

        return id_embeds;
    }
};

struct PhotoMakerIDEncoder_CLIPInsightfaceExtendtokenBlock : public CLIPVisionModelProjection {
    int cross_attention_dim;
    int num_tokens;

    PhotoMakerIDEncoder_CLIPInsightfaceExtendtokenBlock(int id_embeddings_dim = 512)
        : CLIPVisionModelProjection(OPENAI_CLIP_VIT_L_14),
          cross_attention_dim(2048),
          num_tokens(2) {
        blocks["visual_projection_2"] = std::shared_ptr<SNBlock>(new Linear(1024, 1280, false));
        blocks["fuse_module"]         = std::shared_ptr<SNBlock>(new FuseModule(2048));
        blocks["qformer_perceiver"]   = std::shared_ptr<SNBlock>(new QFormerPerceiver(id_embeddings_dim,
                                                                                        cross_attention_dim,
                                                                                        num_tokens));
    }

    FuseModule& fusion() { return *std::static_pointer_cast<FuseModule>(blocks.at("fuse_module")); }

    sn_tensor* project(SNRunnerContext* ctx, sn_tensor* id_pixel_values, sn_tensor* id_embeds) {
        // x: [N, channels, h, w]
        auto vision_model      = std::dynamic_pointer_cast<CLIPVisionModel>(blocks["vision_model"]);
        auto qformer_perceiver = std::dynamic_pointer_cast<QFormerPerceiver>(blocks["qformer_perceiver"]);

        // sn_tensor* last_hidden_state = vision_model->forward(ctx, id_pixel_values);          // [N, hidden_size]
        sn_tensor* last_hidden_state = vision_model->forward(ctx, id_pixel_values, false);  // [N, hidden_size]
        return qformer_perceiver->forward(ctx, id_embeds, last_hidden_state);
    }
};

struct PhotoMakerIDEncoder : public SNRunner {
public:
    SDVersion version    = VERSION_SDXL;
    PMVersion pm_version = PM_VERSION_1;
    PhotoMakerIDEncoderBlock id_encoder;
    PhotoMakerIDEncoder_CLIPInsightfaceExtendtokenBlock id_encoder2;
    float style_strength;

    std::vector<float> ctm;
    std::vector<sn_fp16_t> ctmf16;
    std::vector<int> ctmpos;

    std::vector<sn_fp16_t> zeros_left_16;
    std::vector<float> zeros_left;
    std::vector<sn_fp16_t> zeros_right_16;
    std::vector<float> zeros_right;

public:
    PhotoMakerIDEncoder(sn_backend_t backend,
                        const String2TensorStorage& tensor_storage_map,
                        const std::string prefix,
                        SDVersion version                                   = VERSION_SDXL,
                        PMVersion pm_v                                      = PM_VERSION_1,
                        float sty                                           = 20.f,
                        std::shared_ptr<RunnerWeightManager> weight_manager = nullptr)
        : SNRunner(backend, weight_manager),
          version(version),
          pm_version(pm_v),
          style_strength(sty) {
        if (pm_version == PM_VERSION_1) {
            id_encoder.init(params_ctx, tensor_storage_map, prefix);
        } else if (pm_version == PM_VERSION_2) {
            id_encoder2.init(params_ctx, tensor_storage_map, prefix);
        }
    }

    std::string get_desc() {
        return "pmid";
    }

    PMVersion get_version() const {
        return pm_version;
    }

    void get_param_tensors(std::map<std::string, sn_tensor*>& tensors, const std::string prefix = "pmid") {
        if (pm_version == PM_VERSION_1)
            id_encoder.get_param_tensors(tensors, prefix);
        else if (pm_version == PM_VERSION_2)
            id_encoder2.get_param_tensors(tensors, prefix);
    }

    sn_cgraph* build_graph(const sd::Tensor<float>& id_pixel_values_tensor,
                             const sd::Tensor<float>& prompt_embeds_tensor,
                             const std::vector<bool>& class_tokens_mask,
                             const sd::Tensor<float>& id_embeds_tensor = {}) {
        ctm.clear();
        ctmf16.clear();
        ctmpos.clear();
        zeros_left.clear();
        zeros_left_16.clear();
        zeros_right.clear();
        zeros_right_16.clear();

        auto runner_ctx = get_context();

        sn_cgraph* gf = sn_new_graph(compute_ctx);

        sn_tensor* prompt_embeds = make_input(prompt_embeds_tensor);
        sn_tensor* id_embeds     = make_optional_input(id_embeds_tensor);

        int64_t hidden_size = prompt_embeds->ne[0];
        int64_t seq_length  = prompt_embeds->ne[1];
        sn_type type      = SN_TYPE_F32;

        sn_tensor* class_tokens_mask_d = sn_new_tensor_1d(runner_ctx.sn_ctx, type, class_tokens_mask.size());

        sn_tensor* left  = nullptr;
        sn_tensor* right = nullptr;
        for (int i = 0; i < class_tokens_mask.size(); i++) {
            if (class_tokens_mask[i]) {
                // printf(" 1,");
                ctm.push_back(0.f);                        // here use 0.f instead of 1.f to make a scale mask
                ctmf16.push_back(sn_fp32_to_fp16(0.f));  // here use 0.f instead of 1.f to make a scale mask
                ctmpos.push_back(i);
            } else {
                // printf(" 0,");
                ctm.push_back(1.f);                        // here use 1.f instead of 0.f to make a scale mask
                ctmf16.push_back(sn_fp32_to_fp16(1.f));  // here use 0.f instead of 1.f to make a scale mask
            }
        }
        // printf("\n");
        if (ctmpos[0] > 0) {
            // left = sn_new_tensor_3d(runner_ctx.sn_ctx, type, hidden_size, 1, ctmpos[0]);
            left = sn_new_tensor_3d(runner_ctx.sn_ctx, type, hidden_size, ctmpos[0], 1);
        }
        if (ctmpos[ctmpos.size() - 1] < seq_length - 1) {
            // right = sn_new_tensor_3d(runner_ctx.sn_ctx, type,
            //                            hidden_size, 1, seq_length - ctmpos[ctmpos.size() - 1] - 1);
            right = sn_new_tensor_3d(runner_ctx.sn_ctx, type,
                                       hidden_size, seq_length - ctmpos[ctmpos.size() - 1] - 1, 1);
        }
        sn_tensor* class_tokens_mask_pos = sn_new_tensor_1d(runner_ctx.sn_ctx, SN_TYPE_I32, ctmpos.size());

        {
            if (type == SN_TYPE_F16)
                set_backend_tensor_data(class_tokens_mask_d, ctmf16.data());
            else
                set_backend_tensor_data(class_tokens_mask_d, ctm.data());
            set_backend_tensor_data(class_tokens_mask_pos, ctmpos.data());
            if (left) {
                if (type == SN_TYPE_F16) {
                    for (int i = 0; i < sn_nelements(left); ++i)
                        zeros_left_16.push_back(sn_fp32_to_fp16(0.f));
                    set_backend_tensor_data(left, zeros_left_16.data());
                } else {
                    for (int i = 0; i < sn_nelements(left); ++i)
                        zeros_left.push_back(0.f);
                    set_backend_tensor_data(left, zeros_left.data());
                }
            }
            if (right) {
                if (type == SN_TYPE_F16) {
                    for (int i = 0; i < sn_nelements(right); ++i)
                        zeros_right_16.push_back(sn_fp32_to_fp16(0.f));
                    set_backend_tensor_data(right, zeros_right_16.data());
                } else {
                    for (int i = 0; i < sn_nelements(right); ++i)
                        zeros_right.push_back(0.f);
                    set_backend_tensor_data(right, zeros_right.data());
                }
            }
        }
        if (!id_pixel_values_tensor.empty()) {
            id_embeds = project(runner_ctx, make_input(id_pixel_values_tensor), id_embeds);
        }
        auto& fusion                = pm_version == PM_VERSION_1 ? id_encoder.fusion() : id_encoder2.fusion();
        auto* updated_prompt_embeds = fusion.forward(&runner_ctx, prompt_embeds, id_embeds,
                                                     class_tokens_mask_d, class_tokens_mask_pos, left, right);
        sn_build_forward_expand(gf, updated_prompt_embeds);

        return gf;
    }

    sd::Tensor<float> compute(const int n_threads,
                              const sd::Tensor<float>& id_pixel_values,
                              const sd::Tensor<float>& prompt_embeds,
                              const sd::Tensor<float>& id_embeds,
                              const std::vector<bool>& class_tokens_mask) {
        auto get_graph = [&]() -> sn_cgraph* {
            return build_graph(id_pixel_values, prompt_embeds, class_tokens_mask, id_embeds);
        };

        return take_or_empty(SNRunner::compute(get_graph, n_threads, true));
    }

    sd::Tensor<float> compute_tokens(int n_threads, const sd::Tensor<float>& pixels, const sd::Tensor<float>& embedding) {
        auto get_graph = [&]() {
            auto* graph  = new_graph_custom(4096);
            auto ctx     = get_context();
            auto* tokens = project(ctx, make_input(pixels), make_optional_input(embedding));
            tokens       = sn_reshape_2d(ctx.sn_ctx, tokens, tokens->ne[0], sn_nelements(tokens) / tokens->ne[0]);
            sn_build_forward_expand(graph, tokens);
            return graph;
        };
        return take_or_empty(SNRunner::compute(get_graph, n_threads, true));
    }

private:
    sn_tensor* project(SNRunnerContext& ctx, sn_tensor* pixels, sn_tensor* embedding) {
        return pm_version == PM_VERSION_1 ? id_encoder.project(&ctx, pixels) : id_encoder2.project(&ctx, pixels, embedding);
    }
};

#endif  // __SD_MODEL_ADAPTER_PMID_HPP__
