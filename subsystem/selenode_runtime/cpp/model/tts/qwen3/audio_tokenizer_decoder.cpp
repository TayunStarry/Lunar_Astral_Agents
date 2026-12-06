#include "audio_tokenizer_decoder.h"
#include "backend.h"
#include "selenode_cpu.h"
#include "qwen3_tts_log.h"
#include "qwen3_tts_mask.h"
#include "selenode/foundation/gguf_file.h"

#include <cmath>
#include <cstring>
#include <algorithm>
#include <numeric>

#define QWEN3_TTS_DEC_MAX_NODES 32768

namespace qwen3_tts {

AudioTokenizerDecoder::AudioTokenizerDecoder() = default;

AudioTokenizerDecoder::~AudioTokenizerDecoder() {
    unload_model();
}

void AudioTokenizerDecoder::unload_model() {
    free_audio_decoder_model(model_);
    
    if (state_.sched) {
        sn_backend_sched_free(state_.sched);
        state_.sched = nullptr;
    }
    if (state_.backend) {
        release_preferred_backend(state_.backend);
        state_.backend = nullptr;
    }
    if (state_.backend_cpu) {
        sn_backend_free(state_.backend_cpu);
        state_.backend_cpu = nullptr;
    }

    state_.compute_meta.clear();
    codes_buf_.clear();
}

void AudioTokenizerDecoder::normalize_codebooks() {
    const float epsilon = 1e-5f;
    
    auto normalize_codebook = [epsilon](struct sn_tensor * codebook, struct sn_tensor * usage, const char *) {
        if (!codebook || !usage || !codebook->data || !usage->data) return;
        
        int64_t codebook_dim = codebook->ne[0];
        int64_t codebook_size = codebook->ne[1];
        
        sn_fp16_t * cb_data = (sn_fp16_t *)codebook->data;
        float * usage_data = (float *)usage->data;
        
        for (int64_t emb_idx = 0; emb_idx < codebook_size; ++emb_idx) {
            float u = usage_data[emb_idx];
            if (u < epsilon) u = epsilon;
            float inv_u = 1.0f / u;
            
            for (int64_t dim_idx = 0; dim_idx < codebook_dim; ++dim_idx) {
                int64_t mem_idx = dim_idx + emb_idx * codebook_dim;
                float val = sn_fp16_to_fp32(cb_data[mem_idx]);
                cb_data[mem_idx] = sn_fp32_to_fp16(val * inv_u);
            }
        }
        
    };
    
    normalize_codebook(model_.vq_first_codebook, model_.vq_first_usage, "first");
    
    for (int i = 0; i < 15; ++i) {
        char name[16];
        snprintf(name, sizeof(name), "rest%d", i);
        normalize_codebook(model_.vq_rest_codebook[i], model_.vq_rest_usage[i], name);
    }
}

bool AudioTokenizerDecoder::load_model(const std::string & model_path) {
    unload_model();

    auto gf = selenode::GgufFile::open(model_path, &error_msg_);
    if (!gf) {
        return false;
    }
    
    model_.config.sample_rate = (int32_t)gf->kv_u32("qwen3-tts.tokenizer.sample_rate", 24000);
    model_.config.n_codebooks = (int32_t)gf->kv_u32("qwen3-tts.tokenizer.num_codebooks", 16);
    model_.config.codebook_size = (int32_t)gf->kv_u32("qwen3-tts.tokenizer.codebook_size", 2048);
    
    int dec_tensor_count = 0;
    for (const auto & info : gf->tensors()) {
        if (strncmp(info.name.c_str(), "tok_dec.", 8) == 0) {
            dec_tensor_count++;
        }
    }
    
    if (dec_tensor_count == 0) {
        error_msg_ = "No decoder tensors found in model";
        return false;
    }
    
    size_t ctx_size = sn_tensor_overhead() * dec_tensor_count;
    struct sn_init_params params = {
        /*.mem_size   =*/ ctx_size,
        /*.mem_buffer =*/ nullptr,
        /*.no_alloc   =*/ true,
    };
    
    model_.ctx = sn_init(params);
    if (!model_.ctx) {
        error_msg_ = "Failed to initialize SN context";
        return false;
    }
    
    for (const auto & info : gf->tensors()) {
        const char * name = info.name.c_str();
        if (strncmp(name, "tok_dec.", 8) != 0) {
            continue;
        }

        struct sn_tensor * tensor = sn_new_tensor(model_.ctx, info.type, info.n_dims, info.ne);
        sn_set_name(tensor, name);
        
        model_.tensors[name] = tensor;
        
        std::string sname(name);
        
        if (sname == "tok_dec.vq_first.input_proj.weight") model_.vq_first_input_proj = tensor;
        else if (sname == "tok_dec.vq_first.output_proj.weight") model_.vq_first_output_proj = tensor;
        else if (sname == "tok_dec.vq_first.0.codebook") model_.vq_first_codebook = tensor;
        else if (sname == "tok_dec.vq_first.0.usage") model_.vq_first_usage = tensor;
        else if (sname == "tok_dec.vq_rest.input_proj.weight") model_.vq_rest_input_proj = tensor;
        else if (sname == "tok_dec.vq_rest.output_proj.weight") model_.vq_rest_output_proj = tensor;
        else if (sname == "tok_dec.pre_conv.weight") model_.pre_conv_w = tensor;
        else if (sname == "tok_dec.pre_conv.bias") model_.pre_conv_b = tensor;
        else if (sname == "tok_dec.pre_tfm.input_proj.weight") model_.pre_tfm_input_proj_w = tensor;
        else if (sname == "tok_dec.pre_tfm.input_proj.bias") model_.pre_tfm_input_proj_b = tensor;
        else if (sname == "tok_dec.pre_tfm.norm.weight") model_.pre_tfm_norm_w = tensor;
        else if (sname == "tok_dec.pre_tfm.output_proj.weight") model_.pre_tfm_output_proj_w = tensor;
        else if (sname == "tok_dec.pre_tfm.output_proj.bias") model_.pre_tfm_output_proj_b = tensor;
        else if (sname == "tok_dec.dec.0.conv.weight") model_.dec0_conv_w = tensor;
        else if (sname == "tok_dec.dec.0.conv.bias") model_.dec0_conv_b = tensor;
        else if (sname == "tok_dec.dec.5.snake.alpha") model_.dec5_snake_alpha = tensor;
        else if (sname == "tok_dec.dec.5.snake.beta") model_.dec5_snake_beta = tensor;
        else if (sname == "tok_dec.dec.6.conv.weight") model_.dec6_conv_w = tensor;
        else if (sname == "tok_dec.dec.6.conv.bias") model_.dec6_conv_b = tensor;
        else if (sname.find("pre_tfm.blk.") != std::string::npos) {
            int blk_idx;
            if (sscanf(name, "tok_dec.pre_tfm.blk.%d.", &blk_idx) == 1 && blk_idx >= 0 && blk_idx < 8) {
                if (sname.find(".attn_v.weight") != std::string::npos) model_.pre_tfm_layers[blk_idx].attn_v_w = tensor;
                else if (sname.find(".ffn_gate.weight") != std::string::npos) model_.pre_tfm_layers[blk_idx].ffn_gate_w = tensor;
                else if (sname.find(".attn_norm.weight") != std::string::npos) model_.pre_tfm_layers[blk_idx].attn_norm_w = tensor;
                else if (sname.find(".attn_q.weight") != std::string::npos) model_.pre_tfm_layers[blk_idx].attn_q_w = tensor;
                else if (sname.find(".attn_k.weight") != std::string::npos) model_.pre_tfm_layers[blk_idx].attn_k_w = tensor;
                else if (sname.find(".attn_output.weight") != std::string::npos) model_.pre_tfm_layers[blk_idx].attn_output_w = tensor;
                else if (sname.find(".attn_scale") != std::string::npos) model_.pre_tfm_layers[blk_idx].attn_scale = tensor;
                else if (sname.find(".ffn_norm.weight") != std::string::npos) model_.pre_tfm_layers[blk_idx].ffn_norm_w = tensor;
                else if (sname.find(".ffn_up.weight") != std::string::npos) model_.pre_tfm_layers[blk_idx].ffn_up_w = tensor;
                else if (sname.find(".ffn_down.weight") != std::string::npos) model_.pre_tfm_layers[blk_idx].ffn_down_w = tensor;
                else if (sname.find(".ffn_scale") != std::string::npos) model_.pre_tfm_layers[blk_idx].ffn_scale = tensor;
            }
        }
        else {
            int blk_idx, res_idx, cb_idx, n = 0;
            char suffix[64];
            size_t name_len = strlen(name);
            

            
            #define MATCH1(fmt, var) (sscanf(name, fmt "%n", &var, &n) == 1 && (size_t)n == name_len)
            #define MATCH2(fmt, v1, v2) (sscanf(name, fmt "%n", &v1, &v2, &n) == 2 && (size_t)n == name_len)
            #define MATCH1S(fmt, var, suf) (sscanf(name, fmt, &var, suf) == 2)
            
            if (MATCH1("tok_dec.vq_rest.%d.codebook", cb_idx)) {
                if (cb_idx >= 0 && cb_idx < 15) {
                    model_.vq_rest_codebook[cb_idx] = tensor;
                }
            }
            else if (MATCH1("tok_dec.vq_rest.%d.usage", cb_idx)) {
                if (cb_idx >= 0 && cb_idx < 15) {
                    model_.vq_rest_usage[cb_idx] = tensor;
                }
            }
            else if (MATCH1S("tok_dec.upsample.%d.conv.%63s", blk_idx, suffix)) {
                if (blk_idx >= 0 && blk_idx < 2) {
                    if (strcmp(suffix, "weight") == 0) model_.upsample[blk_idx].conv_w = tensor;
                    else if (strcmp(suffix, "bias") == 0) model_.upsample[blk_idx].conv_b = tensor;
                }
            }
            else if (MATCH1S("tok_dec.upsample.%d.dwconv.%63s", blk_idx, suffix)) {
                if (blk_idx >= 0 && blk_idx < 2) {
                    if (strcmp(suffix, "weight") == 0) model_.upsample[blk_idx].dwconv_w = tensor;
                    else if (strcmp(suffix, "bias") == 0) model_.upsample[blk_idx].dwconv_b = tensor;
                }
            }
            else if (MATCH1S("tok_dec.upsample.%d.norm.%63s", blk_idx, suffix)) {
                if (blk_idx >= 0 && blk_idx < 2) {
                    if (strcmp(suffix, "weight") == 0) model_.upsample[blk_idx].norm_w = tensor;
                    else if (strcmp(suffix, "bias") == 0) model_.upsample[blk_idx].norm_b = tensor;
                }
            }
            else if (MATCH1S("tok_dec.upsample.%d.pwconv1.%63s", blk_idx, suffix)) {
                if (blk_idx >= 0 && blk_idx < 2) {
                    if (strcmp(suffix, "weight") == 0) model_.upsample[blk_idx].pwconv1_w = tensor;
                    else if (strcmp(suffix, "bias") == 0) model_.upsample[blk_idx].pwconv1_b = tensor;
                }
            }
            else if (MATCH1S("tok_dec.upsample.%d.pwconv2.%63s", blk_idx, suffix)) {
                if (blk_idx >= 0 && blk_idx < 2) {
                    if (strcmp(suffix, "weight") == 0) model_.upsample[blk_idx].pwconv2_w = tensor;
                    else if (strcmp(suffix, "bias") == 0) model_.upsample[blk_idx].pwconv2_b = tensor;
                }
            }
            else if (MATCH1("tok_dec.upsample.%d.gamma", blk_idx)) {
                if (blk_idx >= 0 && blk_idx < 2) model_.upsample[blk_idx].gamma = tensor;
            }
            else if (MATCH1("tok_dec.pre_tfm.blk.%d.attn_norm.weight", blk_idx)) {
                if (blk_idx >= 0 && blk_idx < 8) model_.pre_tfm_layers[blk_idx].attn_norm_w = tensor;
            }
            else if (MATCH1("tok_dec.pre_tfm.blk.%d.attn_q.weight", blk_idx)) {
                if (blk_idx >= 0 && blk_idx < 8) model_.pre_tfm_layers[blk_idx].attn_q_w = tensor;
            }
            else if (MATCH1("tok_dec.pre_tfm.blk.%d.attn_k.weight", blk_idx)) {
                if (blk_idx >= 0 && blk_idx < 8) model_.pre_tfm_layers[blk_idx].attn_k_w = tensor;
            }
            else if (MATCH1("tok_dec.pre_tfm.blk.%d.attn_v.weight", blk_idx)) {
                if (blk_idx >= 0 && blk_idx < 8) model_.pre_tfm_layers[blk_idx].attn_v_w = tensor;
            }
            else if (MATCH1("tok_dec.pre_tfm.blk.%d.attn_output.weight", blk_idx)) {
                if (blk_idx >= 0 && blk_idx < 8) model_.pre_tfm_layers[blk_idx].attn_output_w = tensor;
            }
            else if (MATCH1("tok_dec.pre_tfm.blk.%d.attn_scale", blk_idx)) {
                if (blk_idx >= 0 && blk_idx < 8) model_.pre_tfm_layers[blk_idx].attn_scale = tensor;
            }
            else if (MATCH1("tok_dec.pre_tfm.blk.%d.ffn_norm.weight", blk_idx)) {
                if (blk_idx >= 0 && blk_idx < 8) model_.pre_tfm_layers[blk_idx].ffn_norm_w = tensor;
            }
            else if (MATCH1("tok_dec.pre_tfm.blk.%d.ffn_gate.weight", blk_idx)) {
                if (blk_idx >= 0 && blk_idx < 8) model_.pre_tfm_layers[blk_idx].ffn_gate_w = tensor;
            }
            else if (MATCH1("tok_dec.pre_tfm.blk.%d.ffn_up.weight", blk_idx)) {
                if (blk_idx >= 0 && blk_idx < 8) model_.pre_tfm_layers[blk_idx].ffn_up_w = tensor;
            }
            else if (MATCH1("tok_dec.pre_tfm.blk.%d.ffn_down.weight", blk_idx)) {
                if (blk_idx >= 0 && blk_idx < 8) model_.pre_tfm_layers[blk_idx].ffn_down_w = tensor;
            }
            else if (MATCH1("tok_dec.pre_tfm.blk.%d.ffn_scale", blk_idx)) {
                if (blk_idx >= 0 && blk_idx < 8) model_.pre_tfm_layers[blk_idx].ffn_scale = tensor;
            }
            else if (MATCH1("tok_dec.dec.%d.snake.alpha", blk_idx)) {
                if (blk_idx >= 1 && blk_idx <= 4) model_.dec_blocks[blk_idx-1].snake_alpha = tensor;
            }
            else if (MATCH1("tok_dec.dec.%d.snake.beta", blk_idx)) {
                if (blk_idx >= 1 && blk_idx <= 4) model_.dec_blocks[blk_idx-1].snake_beta = tensor;
            }
            else if (MATCH1("tok_dec.dec.%d.conv_t.weight", blk_idx)) {
                if (blk_idx >= 1 && blk_idx <= 4) model_.dec_blocks[blk_idx-1].conv_t_w = tensor;
            }
            else if (MATCH1("tok_dec.dec.%d.conv_t.bias", blk_idx)) {
                if (blk_idx >= 1 && blk_idx <= 4) model_.dec_blocks[blk_idx-1].conv_t_b = tensor;
            }
            else if (MATCH2("tok_dec.dec.%d.res.%d.act1.alpha", blk_idx, res_idx)) {
                if (blk_idx >= 1 && blk_idx <= 4 && res_idx >= 2 && res_idx <= 4) {
                    model_.dec_blocks[blk_idx-1].res[res_idx-2].act1_alpha = tensor;
                }
            }
            else if (MATCH2("tok_dec.dec.%d.res.%d.act1.beta", blk_idx, res_idx)) {
                if (blk_idx >= 1 && blk_idx <= 4 && res_idx >= 2 && res_idx <= 4) {
                    model_.dec_blocks[blk_idx-1].res[res_idx-2].act1_beta = tensor;
                }
            }
            else if (MATCH2("tok_dec.dec.%d.res.%d.conv1.weight", blk_idx, res_idx)) {
                if (blk_idx >= 1 && blk_idx <= 4 && res_idx >= 2 && res_idx <= 4) {
                    model_.dec_blocks[blk_idx-1].res[res_idx-2].conv1_w = tensor;
                }
            }
            else if (MATCH2("tok_dec.dec.%d.res.%d.conv1.bias", blk_idx, res_idx)) {
                if (blk_idx >= 1 && blk_idx <= 4 && res_idx >= 2 && res_idx <= 4) {
                    model_.dec_blocks[blk_idx-1].res[res_idx-2].conv1_b = tensor;
                }
            }
            else if (MATCH2("tok_dec.dec.%d.res.%d.act2.alpha", blk_idx, res_idx)) {
                if (blk_idx >= 1 && blk_idx <= 4 && res_idx >= 2 && res_idx <= 4) {
                    model_.dec_blocks[blk_idx-1].res[res_idx-2].act2_alpha = tensor;
                }
            }
            else if (MATCH2("tok_dec.dec.%d.res.%d.act2.beta", blk_idx, res_idx)) {
                if (blk_idx >= 1 && blk_idx <= 4 && res_idx >= 2 && res_idx <= 4) {
                    model_.dec_blocks[blk_idx-1].res[res_idx-2].act2_beta = tensor;
                }
            }
            else if (MATCH2("tok_dec.dec.%d.res.%d.conv2.weight", blk_idx, res_idx)) {
                if (blk_idx >= 1 && blk_idx <= 4 && res_idx >= 2 && res_idx <= 4) {
                    model_.dec_blocks[blk_idx-1].res[res_idx-2].conv2_w = tensor;
                }
            }
            else if (MATCH2("tok_dec.dec.%d.res.%d.conv2.bias", blk_idx, res_idx)) {
                if (blk_idx >= 1 && blk_idx <= 4 && res_idx >= 2 && res_idx <= 4) {
                    model_.dec_blocks[blk_idx-1].res[res_idx-2].conv2_b = tensor;
                }
            }
            #undef MATCH1
            #undef MATCH2
            #undef MATCH1S
        }
    }
    
    sn_backend_t load_backend = sn_backend_init_by_type(SN_BACKEND_DEVICE_TYPE_CPU, nullptr);
    if (!load_backend) {
        error_msg_ = "Failed to initialize CPU backend for tensor loader";
        return false;
    }
    const bool loaded = gf->load_tensor_data(model_.ctx, load_backend, &model_.buffer, &error_msg_);
    sn_backend_free(load_backend);
    if (!loaded) {
        return false;
    }
    
    for (int i = 0; i < 4; ++i) {
        model_.dec_blocks[i].res[0].dilation = 1;
        model_.dec_blocks[i].res[1].dilation = 3;
        model_.dec_blocks[i].res[2].dilation = 9;
    }
    
    normalize_codebooks();
    // Codebooks are normalized in host memory; sync once to backend tensors.
    auto upload_if_present = [](struct sn_tensor * t) {
        if (t && t->data) {
            sn_backend_tensor_set(t, t->data, 0, sn_nbytes(t));
        }
    };
    upload_if_present(model_.vq_first_codebook);
    for (int i = 0; i < 15; ++i) {
        upload_if_present(model_.vq_rest_codebook[i]);
    }
    
    state_.backend = init_preferred_backend("AudioTokenizerDecoder", &error_msg_);
    if (!state_.backend) {
        return false;
    }

    sn_backend_dev_t device = sn_backend_get_device(state_.backend);
    const char * device_name = device ? sn_backend_dev_name(device) : "Unknown";
    TTS_LOG( "  AudioTokenizerDecoder backend: %s\n", device_name);
    
    if (device && sn_backend_dev_type(device) != SN_BACKEND_DEVICE_TYPE_CPU) {
        state_.backend_cpu = sn_backend_init_by_type(SN_BACKEND_DEVICE_TYPE_CPU, nullptr);
        if (!state_.backend_cpu) {
            error_msg_ = "Failed to initialize CPU fallback backend for AudioTokenizerDecoder";
            return false;
        }
    }

    std::vector<sn_backend_t> backends;
    backends.push_back(state_.backend);
    if (state_.backend_cpu) {
        backends.push_back(state_.backend_cpu);
    }
    state_.sched = sn_backend_sched_new(backends.data(), nullptr, (int)backends.size(), QWEN3_TTS_DEC_MAX_NODES, false, true);
    if (!state_.sched) {
        error_msg_ = "Failed to create backend scheduler";
        return false;
    }
    
    state_.compute_meta.resize(sn_tensor_overhead() * QWEN3_TTS_DEC_MAX_NODES + sn_graph_overhead());
    
    return true;
}

struct sn_tensor * AudioTokenizerDecoder::apply_snake(struct sn_context * ctx,
                                                         struct sn_tensor * x,
                                                         struct sn_tensor * alpha,
                                                         struct sn_tensor * beta) {
    int64_t seq_len = x->ne[0];
    int64_t channels = x->ne[1];
    int64_t batch = x->ne[2];
    
    struct sn_tensor * alpha_exp = sn_exp(ctx, alpha);
    
    struct sn_tensor * alpha_3d = sn_reshape_3d(ctx, alpha_exp, 1, channels, 1);
    struct sn_tensor * alpha_broad = sn_repeat(ctx, alpha_3d, 
                                                    sn_new_tensor_3d(ctx, SN_TYPE_F32, seq_len, channels, batch));
    
    struct sn_tensor * ax = sn_mul(ctx, x, alpha_broad);
    struct sn_tensor * sin_ax = sn_sin(ctx, ax);
    struct sn_tensor * sin_sq = sn_sqr(ctx, sin_ax);
    
    struct sn_tensor * neg_beta = sn_scale(ctx, beta, -1.0f);
    struct sn_tensor * inv_beta_exp = sn_exp(ctx, neg_beta);
    struct sn_tensor * inv_beta_3d = sn_reshape_3d(ctx, inv_beta_exp, 1, channels, 1);
    struct sn_tensor * inv_beta = sn_repeat(ctx, inv_beta_3d, 
                                                 sn_new_tensor_3d(ctx, SN_TYPE_F32, seq_len, channels, batch));
    
    struct sn_tensor * scaled_sin = sn_mul(ctx, sin_sq, inv_beta);
    
    return sn_add(ctx, x, scaled_sin);
}

struct sn_tensor * AudioTokenizerDecoder::apply_rms_norm(struct sn_context * ctx,
                                                            struct sn_tensor * x,
                                                            struct sn_tensor * w,
                                                            float eps) {
    struct sn_tensor * normed = sn_rms_norm(ctx, x, eps);
    return sn_mul(ctx, normed, w);
}

struct sn_tensor * AudioTokenizerDecoder::apply_pre_tfm_layer(struct sn_context * ctx,
                                                                 struct sn_tensor * x,
                                                                 const pre_tfm_layer & layer,
                                                                 int32_t n_frames,
                                                                 struct sn_tensor * positions) {
    const auto & cfg = model_.config;
    const int n_heads = cfg.n_heads;
    const int qkv_dim = cfg.latent_dim;
    const int head_dim = qkv_dim / n_heads;
    
    if (!layer.attn_norm_w || !layer.attn_q_w || !layer.attn_k_w || !layer.attn_v_w ||
        !layer.attn_output_w || !layer.ffn_norm_w || !layer.ffn_gate_w || 
        !layer.ffn_up_w || !layer.ffn_down_w) {
        return x;
    }
    
    struct sn_tensor * residual = x;
    
    struct sn_tensor * normed = apply_rms_norm(ctx, x, layer.attn_norm_w, cfg.rms_norm_eps);
    
    struct sn_tensor * Qcur = sn_mul_mat(ctx, layer.attn_q_w, normed);
    struct sn_tensor * Kcur = sn_mul_mat(ctx, layer.attn_k_w, normed);
    struct sn_tensor * Vcur = sn_mul_mat(ctx, layer.attn_v_w, normed);
    
    Qcur = sn_reshape_3d(ctx, Qcur, head_dim, n_heads, n_frames);
    Kcur = sn_reshape_3d(ctx, Kcur, head_dim, n_heads, n_frames);
    Vcur = sn_reshape_3d(ctx, Vcur, head_dim, n_heads, n_frames);
    
    Qcur = sn_rope_ext(ctx, Qcur, positions, nullptr,
                         head_dim, SN_ROPE_TYPE_NEOX, 0,
                         cfg.rope_theta, 1.0f, 0.0f, 1.0f, 0.0f, 0.0f);
    
    Kcur = sn_rope_ext(ctx, Kcur, positions, nullptr,
                         head_dim, SN_ROPE_TYPE_NEOX, 0,
                         cfg.rope_theta, 1.0f, 0.0f, 1.0f, 0.0f, 0.0f);
    
    struct sn_tensor * Q = sn_permute(ctx, Qcur, 0, 2, 1, 3);
    struct sn_tensor * K = sn_permute(ctx, Kcur, 0, 2, 1, 3);
    struct sn_tensor * V = sn_permute(ctx, Vcur, 0, 2, 1, 3);
    
    struct sn_tensor * KQ = sn_mul_mat(ctx, K, Q);
    KQ = sn_scale(ctx, KQ, 1.0f / sqrtf((float)head_dim));
    // Apply causal mask (each position can only attend to itself and previous positions)
    KQ = qwen_diag_mask_inf(ctx, KQ, 0);
    KQ = sn_soft_max(ctx, KQ);
    
    V = sn_cont(ctx, sn_transpose(ctx, V));
    
    struct sn_tensor * KQV = sn_mul_mat(ctx, V, KQ);
    KQV = sn_permute(ctx, KQV, 0, 2, 1, 3);
    struct sn_tensor * attn_out = sn_cont_2d(ctx, KQV, n_heads * head_dim, n_frames);
    
    attn_out = sn_mul_mat(ctx, layer.attn_output_w, attn_out);
    
    if (layer.attn_scale) {
        attn_out = sn_mul(ctx, attn_out, layer.attn_scale);
    }
    
    x = sn_add(ctx, residual, attn_out);
    residual = x;
    
    normed = apply_rms_norm(ctx, x, layer.ffn_norm_w, cfg.rms_norm_eps);
    
    struct sn_tensor * gate = sn_mul_mat(ctx, layer.ffn_gate_w, normed);
    struct sn_tensor * up = sn_mul_mat(ctx, layer.ffn_up_w, normed);
    
    gate = sn_silu(ctx, gate);
    struct sn_tensor * ffn_out = sn_mul(ctx, gate, up);
    
    ffn_out = sn_mul_mat(ctx, layer.ffn_down_w, ffn_out);
    
    if (layer.ffn_scale) {
        ffn_out = sn_mul(ctx, ffn_out, layer.ffn_scale);
    }
    
    return sn_add(ctx, residual, ffn_out);
}

struct sn_tensor * AudioTokenizerDecoder::apply_upsample_block(struct sn_context * ctx,
                                                                   struct sn_tensor * x,
                                                                   const upsample_block & block,
                                                                   int block_idx) {
    int64_t seq_len = x->ne[0];
    int64_t channels = x->ne[1];
    
     struct sn_tensor * x_2d = sn_reshape_2d(ctx, x, seq_len, channels);
     x_2d = sn_conv_transpose_1d(ctx, block.conv_w, x_2d, 2, 0, 1);
     
     int64_t new_seq_len = x_2d->ne[0];
     x = sn_reshape_3d(ctx, x_2d, new_seq_len, channels, 1);
     
     if (block.conv_b) {
         x = sn_add(ctx, x, sn_reshape_3d(ctx, block.conv_b, 1, channels, 1));
     }
    
     struct sn_tensor * residual = x;
     
     if (block.dwconv_w) {
         // Causal padding: pad left with 6 zeros (kernel_size - 1 = 7 - 1 = 6)
         x = sn_pad_ext(ctx, x, 6, 0, 0, 0, 0, 0, 0, 0);  // left pad only
         x = sn_conv_1d_dw(ctx, block.dwconv_w, x, 1, 0, 1);  // no padding in conv
         if (block.dwconv_b) {
             x = sn_add(ctx, x, sn_reshape_3d(ctx, block.dwconv_b, 1, channels, 1));
         }
     }
    
    x = sn_permute(ctx, x, 1, 0, 2, 3);
    x = sn_cont(ctx, x);
    
     if (block.norm_w && block.norm_b) {
         x = sn_norm(ctx, x, 1e-6f);
         x = sn_mul(ctx, x, block.norm_w);
         x = sn_add(ctx, x, block.norm_b);
     }
    
     x = sn_mul_mat(ctx, block.pwconv1_w, x);
     if (block.pwconv1_b) {
         x = sn_add(ctx, x, block.pwconv1_b);
     }
    
     x = sn_gelu(ctx, x);
    
     x = sn_mul_mat(ctx, block.pwconv2_w, x);
     if (block.pwconv2_b) {
         x = sn_add(ctx, x, block.pwconv2_b);
     }
    
    x = sn_permute(ctx, x, 1, 0, 2, 3);
    x = sn_cont(ctx, x);
    
     if (block.gamma) {
         struct sn_tensor * gamma_3d = sn_reshape_3d(ctx, block.gamma, 1, channels, 1);
         x = sn_mul(ctx, x, sn_repeat(ctx, gamma_3d, 
                                           sn_new_tensor_3d(ctx, SN_TYPE_F32, new_seq_len, channels, 1)));
     }
    
    return sn_add(ctx, residual, x);
}

struct sn_tensor * AudioTokenizerDecoder::apply_residual_block(struct sn_context * ctx,
                                                                  struct sn_tensor * x,
                                                                  const residual_block & block) {
    struct sn_tensor * residual = x;
    
    if (block.act1_alpha) {
        x = apply_snake(ctx, x, block.act1_alpha, block.act1_beta);
    }
    
    int64_t out_channels = block.conv1_w->ne[2];
    int padding = 6 * block.dilation;
    x = sn_pad_ext(ctx, x, padding, 0, 0, 0, 0, 0, 0, 0);
    x = sn_conv_1d(ctx, block.conv1_w, x, 1, 0, block.dilation);
    if (block.conv1_b) {
        x = sn_add(ctx, x, sn_reshape_3d(ctx, block.conv1_b, 1, out_channels, 1));
    }
    
    if (block.act2_alpha) {
        x = apply_snake(ctx, x, block.act2_alpha, block.act2_beta);
    }
    
    out_channels = block.conv2_w->ne[2];
    x = sn_conv_1d(ctx, block.conv2_w, x, 1, 0, 1);
    if (block.conv2_b) {
        x = sn_add(ctx, x, sn_reshape_3d(ctx, block.conv2_b, 1, out_channels, 1));
    }
    
    return sn_add(ctx, residual, x);
}

struct sn_tensor * AudioTokenizerDecoder::apply_decoder_block(struct sn_context * ctx,
                                                                  struct sn_tensor * x,
                                                                  const decoder_block & block,
                                                                  int upsample_rate,
                                                                  int block_idx) {
    if (block.snake_alpha && block.snake_beta) {
        x = apply_snake(ctx, x, block.snake_alpha, block.snake_beta);
    }
    
     int64_t seq_len = x->ne[0];
     int64_t in_channels = x->ne[1];
     int64_t out_channels = block.conv_t_w->ne[1];
     int kernel_size = block.conv_t_w->ne[0];
     
     struct sn_tensor * x_2d = sn_reshape_2d(ctx, x, seq_len, in_channels);
     x_2d = sn_conv_transpose_1d(ctx, block.conv_t_w, x_2d, upsample_rate, 0, 1);
     
     int64_t new_seq_len = x_2d->ne[0];
     x = sn_reshape_3d(ctx, x_2d, new_seq_len, out_channels, 1);
     
     // Python CausalTransConvNet: left_pad = right_pad = kernel_size - stride
     int pad = kernel_size - upsample_rate;
     int left_pad = pad;
     int right_pad = pad;
     int64_t out_seq_len = new_seq_len - left_pad - right_pad;
     
     x = sn_view_3d(ctx, x, out_seq_len, out_channels, 1,
                      x->nb[1], x->nb[2], left_pad * x->nb[0]);
     x = sn_cont(ctx, x);
     
     if (block.conv_t_b) {
         x = sn_add(ctx, x, sn_reshape_3d(ctx, block.conv_t_b, 1, out_channels, 1));
     }
    
    for (int i = 0; i < 3; ++i) {
        x = apply_residual_block(ctx, x, block.res[i]);
    }
    
    return x;
}

struct sn_cgraph * AudioTokenizerDecoder::build_graph(int32_t n_frames) {
    const auto & cfg = model_.config;
    
    struct sn_init_params params = {
        /*.mem_size   =*/ state_.compute_meta.size(),
        /*.mem_buffer =*/ state_.compute_meta.data(),
        /*.no_alloc   =*/ true,
    };
    
    struct sn_context * ctx0 = sn_init(params);
    struct sn_cgraph * gf = sn_new_graph_custom(ctx0, QWEN3_TTS_DEC_MAX_NODES, false);
    
    static const char * cb_names[16] = {
        "codes_cb0", "codes_cb1", "codes_cb2", "codes_cb3",
        "codes_cb4", "codes_cb5", "codes_cb6", "codes_cb7",
        "codes_cb8", "codes_cb9", "codes_cb10", "codes_cb11",
        "codes_cb12", "codes_cb13", "codes_cb14", "codes_cb15"
    };
    
    struct sn_tensor * cb_codes_tensors[16];
    for (int cb = 0; cb < 16; ++cb) {
        cb_codes_tensors[cb] = sn_new_tensor_1d(ctx0, SN_TYPE_I32, n_frames);
        sn_set_name(cb_codes_tensors[cb], cb_names[cb]);
        sn_set_input(cb_codes_tensors[cb]);
    }
    
    struct sn_tensor * first_codes = cb_codes_tensors[0];
    
     struct sn_tensor * first_emb = sn_get_rows(ctx0, model_.vq_first_codebook, first_codes);
     sn_set_name(first_emb, "first_emb_raw");
     
     struct sn_tensor * rest_emb[15];
     for (int cb = 0; cb < 15; ++cb) {
         struct sn_tensor * cb_codes = cb_codes_tensors[cb + 1];
         rest_emb[cb] = sn_get_rows(ctx0, model_.vq_rest_codebook[cb], cb_codes);
         
         if (cb == 0) {
             sn_set_name(rest_emb[cb], "rest_cb0_emb_raw");
         }
     }
    
     struct sn_tensor * first_emb_2d = sn_reshape_2d(ctx0, first_emb, cfg.codebook_dim, n_frames);
     sn_set_name(first_emb_2d, "first_emb_2d");
     
     struct sn_tensor * first_proj_weight_2d = sn_reshape_2d(ctx0, model_.vq_first_output_proj, 
                                                                   cfg.codebook_dim, cfg.hidden_dim);
     struct sn_tensor * first_proj_2d = sn_mul_mat(ctx0, first_proj_weight_2d, first_emb_2d);
     sn_set_name(first_proj_2d, "first_proj_2d");
    
    struct sn_tensor * rest_proj_weight_2d = sn_reshape_2d(ctx0, model_.vq_rest_output_proj,
                                                                 cfg.codebook_dim, cfg.hidden_dim);
    
     struct sn_tensor * rest_proj_2d = nullptr;
     for (int cb = 0; cb < 15; ++cb) {
         struct sn_tensor * cb_emb_2d = sn_reshape_2d(ctx0, rest_emb[cb], cfg.codebook_dim, n_frames);
         
         if (cb == 0) {
             sn_set_name(cb_emb_2d, "rest_cb0_emb_2d");
         }
         
         struct sn_tensor * cb_proj_2d = sn_mul_mat(ctx0, rest_proj_weight_2d, cb_emb_2d);
         
         if (rest_proj_2d == nullptr) {
             rest_proj_2d = cb_proj_2d;
         } else {
             rest_proj_2d = sn_add(ctx0, rest_proj_2d, cb_proj_2d);
         }
     }
     sn_set_name(rest_proj_2d, "rest_proj_2d");
    
     struct sn_tensor * latent_2d = sn_add(ctx0, first_proj_2d, rest_proj_2d);
     sn_set_name(latent_2d, "latent_2d");
     
     struct sn_tensor * latent_t = sn_transpose(ctx0, latent_2d);
     sn_set_name(latent_t, "latent_t");
     
     struct sn_tensor * latent_cont = sn_cont(ctx0, latent_t);
     sn_set_name(latent_cont, "latent_cont");
     
     struct sn_tensor * latent = sn_reshape_3d(ctx0, latent_cont, n_frames, cfg.hidden_dim, 1);

     sn_set_name(latent, "vq_output");
    
    struct sn_tensor * latent_for_conv = sn_cont(ctx0, latent);
    struct sn_tensor * latent_padded = sn_pad_ext(ctx0, latent_for_conv, 2, 0, 0, 0, 0, 0, 0, 0);
     struct sn_tensor * cur = sn_conv_1d(ctx0, model_.pre_conv_w, latent_padded, 1, 0, 1);
     if (model_.pre_conv_b) {
         cur = sn_add(ctx0, cur, sn_reshape_3d(ctx0, model_.pre_conv_b, 1, cfg.latent_dim, 1));
     }
     
     sn_set_name(cur, "pre_conv_output");
     
     struct sn_tensor * cur_2d = sn_reshape_2d(ctx0, cur, n_frames, cfg.latent_dim);
     struct sn_tensor * cur_t = sn_transpose(ctx0, cur_2d);
     cur = sn_cont(ctx0, cur_t);
     
     sn_set_name(cur, "pre_conv_reshaped");
     
     cur = sn_mul_mat(ctx0, model_.pre_tfm_input_proj_w, cur);
     if (model_.pre_tfm_input_proj_b) {
         cur = sn_add(ctx0, cur, model_.pre_tfm_input_proj_b);
     }
     
     sn_set_name(cur, "pre_tfm_input");
    
    struct sn_tensor * positions = sn_new_tensor_1d(ctx0, SN_TYPE_I32, n_frames);
    sn_set_name(positions, "positions");
    sn_set_input(positions);
    
     for (int i = 0; i < cfg.n_pre_tfm_layers; ++i) {
         cur = apply_pre_tfm_layer(ctx0, cur, model_.pre_tfm_layers[i], n_frames, positions);
     }
     
     if (model_.pre_tfm_norm_w) {
         cur = apply_rms_norm(ctx0, cur, model_.pre_tfm_norm_w, cfg.rms_norm_eps);
     }
     
     cur = sn_mul_mat(ctx0, model_.pre_tfm_output_proj_w, cur);
     if (model_.pre_tfm_output_proj_b) {
         cur = sn_add(ctx0, cur, model_.pre_tfm_output_proj_b);
     }
     
     sn_set_name(cur, "pre_tfm_output");
    
    cur = sn_permute(ctx0, cur, 1, 0, 2, 3);
     cur = sn_cont(ctx0, cur);
     cur = sn_reshape_3d(ctx0, cur, n_frames, cfg.latent_dim, 1);
     
     sn_set_name(cur, "pre_tfm_reshaped");
    
     for (int i = 0; i < 2; ++i) {
         cur = apply_upsample_block(ctx0, cur, model_.upsample[i], i);
     }
     
     sn_set_name(cur, "upsample_output");
     
     // Causal padding: left pad with 6 (kernel_size - 1 = 7 - 1 = 6)
     cur = sn_pad_ext(ctx0, cur, 6, 0, 0, 0, 0, 0, 0, 0);
     cur = sn_conv_1d(ctx0, model_.dec0_conv_w, cur, 1, 0, 1);
     if (model_.dec0_conv_b) {
         cur = sn_add(ctx0, cur, sn_reshape_3d(ctx0, model_.dec0_conv_b, 1, cfg.decoder_dim, 1));
     }
     
     sn_set_name(cur, "dec0_output");
     
     int upsample_rates[4] = {8, 5, 4, 3};
     for (int i = 0; i < 4; ++i) {
         cur = apply_decoder_block(ctx0, cur, model_.dec_blocks[i], upsample_rates[i], i);
         char name[32];
         snprintf(name, sizeof(name), "dec%d_output", i + 1);
         sn_set_name(cur, name);
     }
     
     if (model_.dec5_snake_alpha) {
         cur = apply_snake(ctx0, cur, model_.dec5_snake_alpha, model_.dec5_snake_beta);
     }
     
     sn_set_name(cur, "dec5_output");
     
     // Causal padding: left pad with 6 (kernel_size - 1 = 7 - 1 = 6)
     cur = sn_pad_ext(ctx0, cur, 6, 0, 0, 0, 0, 0, 0, 0);
     cur = sn_conv_1d(ctx0, model_.dec6_conv_w, cur, 1, 0, 1);
     if (model_.dec6_conv_b) {
         cur = sn_add(ctx0, cur, sn_reshape_3d(ctx0, model_.dec6_conv_b, 1, 1, 1));
     }
     
     sn_set_name(cur, "dec6_output");
    
    cur = sn_tanh(ctx0, cur);
    
    cur = sn_reshape_1d(ctx0, cur, cur->ne[0]);
    
    sn_set_name(cur, "audio");
    sn_set_output(cur);
    
    sn_build_forward_expand(gf, cur);
    
    sn_free(ctx0);
    
    return gf;
}

bool AudioTokenizerDecoder::decode(const int32_t * codes, int32_t n_frames,
                                    std::vector<float> & samples) {
    if (!model_.ctx) {
        error_msg_ = "Model not loaded";
        return false;
    }
    
    const auto & cfg = model_.config;
    
    codes_buf_.resize(n_frames * cfg.n_codebooks);
    for (int f = 0; f < n_frames; ++f) {
        for (int cb = 0; cb < cfg.n_codebooks; ++cb) {
            codes_buf_[cb + f * cfg.n_codebooks] = codes[f * cfg.n_codebooks + cb];
        }
    }
    
    struct sn_cgraph * gf = build_graph(n_frames);
    
    if (!sn_backend_sched_alloc_graph(state_.sched, gf)) {
        error_msg_ = "Failed to allocate graph";
        return false;
    }
    
    std::vector<int32_t> cb_codes(n_frames);
    for (int cb = 0; cb < 16; ++cb) {
        char name[32];
        snprintf(name, sizeof(name), "codes_cb%d", cb);
        struct sn_tensor * cb_tensor = sn_graph_get_tensor(gf, name);
        if (!cb_tensor) {
            error_msg_ = "Failed to find codes tensor for codebook " + std::to_string(cb);
            sn_backend_sched_reset(state_.sched);
            return false;
        }
        
        for (int f = 0; f < n_frames; ++f) {
            cb_codes[f] = codes_buf_[f * cfg.n_codebooks + cb];
        }
        
        sn_backend_tensor_set(cb_tensor, cb_codes.data(), 0, n_frames * sizeof(int32_t));
    }
    

    
    struct sn_tensor * positions_tensor = sn_graph_get_tensor(gf, "positions");
    if (positions_tensor) {
        std::vector<int32_t> positions(n_frames);
        for (int i = 0; i < n_frames; ++i) {
            positions[i] = i;
        }
        sn_backend_tensor_set(positions_tensor, positions.data(), 0, 
                                n_frames * sizeof(int32_t));
    }
    

    
    if (sn_backend_sched_graph_compute(state_.sched, gf) != SN_STATUS_SUCCESS) {
        error_msg_ = "Failed to compute graph";
        sn_backend_sched_reset(state_.sched);
        return false;
    }
    
    struct sn_tensor * audio_tensor = sn_graph_get_tensor(gf, "audio");
    if (!audio_tensor) {
        error_msg_ = "Failed to find audio tensor";
        sn_backend_sched_reset(state_.sched);
        return false;
    }
    
    int64_t n_samples = audio_tensor->ne[0];
    samples.resize(n_samples);
    sn_backend_tensor_get(audio_tensor, samples.data(), 0, n_samples * sizeof(float));
    
    sn_backend_sched_reset(state_.sched);
    
    return true;
}

void free_audio_decoder_model(audio_decoder_model & model) {
    if (model.buffer) {
        sn_backend_buffer_free(model.buffer);
        model.buffer = nullptr;
    }
    if (model.ctx) {
        sn_free(model.ctx);
        model.ctx = nullptr;
    }
    model.tensors.clear();
}

} // namespace qwen3_tts
