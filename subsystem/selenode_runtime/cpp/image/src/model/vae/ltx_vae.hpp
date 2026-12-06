#ifndef __SD_MODEL_VAE_LTX_VAE_HPP__
#define __SD_MODEL_VAE_LTX_VAE_HPP__

#include <algorithm>
#include <fstream>
#include <memory>
#include <string>
#include <tuple>
#include <utility>
#include <vector>
#include "core/kernel_backend.h"
#include "core/tensor_utils.h"

#include "model/common/ltx.hpp"
#include "model/vae/vae.hpp"
#include "model/vae/wan_vae.hpp"
#include "model_loader.h"

namespace LTXVAE {

    static inline sn_tensor* apply_scale_shift(sn_context* ctx,
                                                 sn_tensor* x,
                                                 sn_tensor* scale,
                                                 sn_tensor* shift) {
        x = sn_add(ctx, x, sn_mul(ctx, x, scale));
        x = sn_add(ctx, x, shift);
        return x;
    }

    static inline sn_tensor* reshape_channel_broadcast(sn_context* ctx,
                                                         sn_tensor* x) {
        return sn_reshape_4d(ctx, x, 1, 1, 1, sn_nelements(x));
    }

    static inline std::pair<sn_tensor*, sn_tensor*> get_shift_scale(SNRunnerContext* runner_ctx, sn_tensor* table, sn_tensor* timestep, int64_t channels, int parts) {
        auto ctx = runner_ctx->sn_ctx;
        SN_ASSERT(timestep != nullptr);
        SN_ASSERT(sn_nelements(timestep) == channels * parts);

        auto timestep_view = sn_reshape_2d(ctx, timestep, channels, parts);
        auto values        = sn_add(ctx, table, timestep_view);
        auto chunks        = sn_ext_chunk(runner_ctx, values, parts, 1, false);
        auto shift         = reshape_channel_broadcast(ctx, sn_cont(ctx, chunks[0]));
        auto scale         = reshape_channel_broadcast(ctx, sn_cont(ctx, chunks[1]));
        return {shift, scale};
    }

    static inline sn_tensor* depth_to_space_3d(SNRunnerContext* runner_ctx,
                                                 sn_tensor* x,
                                                 int64_t c,
                                                 int factor_t,
                                                 int factor_s,
                                                 bool drop_first_temporal_frame) {
        auto ctx = runner_ctx->sn_ctx;
        // x: [B*c*p1*p2*p3, T, H, W], B == 1, p2 == p3 == factor_s, p1 == factor_t
        // return: [B*c, T*p1, H*p2, W*p2]
        // Match: rearrange(x, "b (c p1 p2 p3) d h w -> b c (d p1) (h p2) (w p3)")
        const int64_t T = x->ne[2];
        const int64_t H = x->ne[1];
        const int64_t W = x->ne[0];

        x = sn_ext_cont(runner_ctx, sn_ext_torch_permute(runner_ctx, x, 0, 1, 3, 2));  // [T, C, H, W]
        x = sn_reshape_4d(ctx, x, W, H, factor_s, factor_s * factor_t * c * T);          // [T*c*p1*p2, p3, H, W]
        x = sn_ext_cont(runner_ctx, sn_ext_torch_permute(runner_ctx, x, 2, 0, 1, 3));  // [T*c*p1*p2, H, W, p3]
        x = sn_reshape_4d(ctx, x, factor_s * W, H, factor_s, factor_t * c * T);          // [T*c*p1, p2, H, W*p3]
        x = sn_ext_cont(runner_ctx, sn_ext_torch_permute(runner_ctx, x, 0, 2, 1, 3));  // [T*c*p1, H, p2, W*p3]
        x = sn_reshape_4d(ctx, x, factor_s * W * factor_s * H, factor_t, c, T);          // [T, c, p1, H*p2*W*p3]
        x = sn_ext_cont(runner_ctx, sn_ext_torch_permute(runner_ctx, x, 0, 1, 3, 2));  // [c, T, p1, H*p2*W*p3]
        x = sn_reshape_4d(ctx, x, factor_s * W, factor_s * H, factor_t * T, c);          // [T, c, T*p1, H*p2*W*p3]

        if (drop_first_temporal_frame && factor_t > 1 && x->ne[2] > 0) {
            x = sn_ext_slice(runner_ctx, x, 2, 1, x->ne[2]);
        }

        return x;
    }

    static inline sn_tensor* patchify(SNRunnerContext* runner_ctx, sn_tensor* x, int patch_size) {
        return WAN::WanVAE::patchify(runner_ctx, x, patch_size, 1);
    }

    class CausalConv3d : public SNBlock {
    protected:
        int time_kernel_size;

    public:
        CausalConv3d(int64_t in_channels,
                     int64_t out_channels,
                     int kernel_size                  = 3,
                     std::tuple<int, int, int> stride = {1, 1, 1},
                     int dilation                     = 1,
                     bool bias                        = true,
                     bool force_prec_f32              = false) {
            time_kernel_size = kernel_size;
            blocks["conv"]   = std::shared_ptr<SNBlock>(new Conv3d(in_channels,
                                                                     out_channels,
                                                                     {kernel_size, kernel_size, kernel_size},
                                                                     stride,
                                                                     {0, kernel_size / 2, kernel_size / 2},
                                                                     {dilation, 1, 1},
                                                                     bias,
                                                                     force_prec_f32));
        }

        sn_tensor* forward(SNRunnerContext* ctx,
                             sn_tensor* x,
                             bool causal = true) {
            // x: [B*C, T, H, W], B == 1
            auto conv = std::dynamic_pointer_cast<Conv3d>(blocks["conv"]);

            if (causal) {
                auto first_frame     = sn_ext_slice(ctx, x, 2, 0, 1);
                auto first_frame_pad = first_frame;
                for (int i = 1; i < time_kernel_size - 1; i++) {
                    first_frame_pad = sn_concat(ctx->sn_ctx, first_frame_pad, first_frame, 2);
                }
                x = sn_concat(ctx->sn_ctx, first_frame_pad, x, 2);
            } else {
                auto first_frame     = sn_ext_slice(ctx, x, 2, 0, 1);
                auto first_frame_pad = first_frame;
                for (int i = 1; i < (time_kernel_size - 1) / 2; i++) {
                    first_frame_pad = sn_concat(ctx->sn_ctx, first_frame_pad, first_frame, 2);
                }

                auto last_frame     = sn_ext_slice(ctx, x, 2, x->ne[2] - 1, x->ne[2]);
                auto last_frame_pad = last_frame;
                for (int i = 1; i < (time_kernel_size - 1) / 2; i++) {
                    last_frame_pad = sn_concat(ctx->sn_ctx, last_frame_pad, last_frame, 2);
                }
                x = sn_concat(ctx->sn_ctx, first_frame_pad, x, 2);
                x = sn_concat(ctx->sn_ctx, x, last_frame_pad, 2);
            }
            return conv->forward(ctx, x);
        }

        // Chunked forward: uses feat_map to carry temporal context across frames.
        // feat_map[feat_idx] holds the last `pad` frames from the previous chunk at
        // this layer.  nullptr means first chunk → fall back to repeat-first-frame.
        // The cache entry is a contiguous copy (not a view) so that the large
        // intermediate tensor `x` can be freed by SN after this iteration ends.
        sn_tensor* forward(SNRunnerContext* ctx,
                             sn_tensor* x,
                             std::vector<sn_tensor*>& feat_map,
                             int& feat_idx,
                             int chunk_idx,
                             bool causal      = true,
                             int temporal_pad = 0) {
            auto conv     = std::dynamic_pointer_cast<Conv3d>(blocks["conv"]);
            const int pad = causal ? (time_kernel_size - 1) : (time_kernel_size - 1) / 2;

            sn_tensor* prev = (feat_idx < (int)feat_map.size()) ? feat_map[feat_idx] : nullptr;

            SN_ASSERT(x->ne[2] >= temporal_pad);

            int end_idx   = (int)x->ne[2] - temporal_pad;
            int start_idx = std::max(end_idx - pad, 0);

            // Save a contiguous copy of the last `pad` frames so the large `x`
            // tensor is not kept alive across iterations by a dangling view.
            if (feat_idx < (int)feat_map.size() && end_idx - start_idx > 0) {
                SN_ASSERT(start_idx >= 0);
                SN_ASSERT(end_idx > 0);

                auto slice         = sn_ext_slice(ctx, x, 2, start_idx, end_idx);
                feat_map[feat_idx] = sn_cont(ctx->sn_ctx, slice);
            }
            feat_idx++;

            if (pad > 0) {
                sn_tensor* left_pad;
                if (prev != nullptr) {
                    left_pad = prev;
                } else {
                    auto first_frame = sn_ext_slice(ctx, x, 2, 0, 1);
                    left_pad         = first_frame;
                    for (int i = 1; i < pad; i++) {
                        left_pad = sn_concat(ctx->sn_ctx, left_pad, first_frame, 2);
                    }
                }
                x = sn_concat(ctx->sn_ctx, left_pad, x, 2);
            }

            if (!causal && pad > 0) {
                auto last_frame = sn_ext_slice(ctx, x, 2, x->ne[2] - 1, x->ne[2]);
                auto right_pad  = last_frame;
                for (int i = 1; i < pad; i++) {
                    right_pad = sn_concat(ctx->sn_ctx, right_pad, last_frame, 2);
                }
                x = sn_concat(ctx->sn_ctx, x, right_pad, 2);
            }

            return conv->forward(ctx, x);
        }
    };

    struct PixelNorm3D : public UnaryBlock {
        float eps;

        PixelNorm3D(float eps = 1e-8f)
            : eps(eps) {}

        sn_tensor* forward(SNRunnerContext* ctx, sn_tensor* x) override {
            auto h = sn_ext_cont(ctx, sn_ext_torch_permute(ctx, x, 3, 0, 1, 2));
            h      = sn_rms_norm(ctx->sn_ctx, h, eps);
            h      = sn_ext_cont(ctx, sn_ext_torch_permute(ctx, h, 1, 2, 3, 0));
            return h;
        }
    };

    struct PixArtAlphaCombinedTimestepSizeEmbeddings : public SNBlock {
        int64_t embedding_dim;

        PixArtAlphaCombinedTimestepSizeEmbeddings(int64_t embedding_dim)
            : embedding_dim(embedding_dim) {
            blocks["timestep_embedder"] = std::make_shared<LTXV::TimestepEmbedder>(embedding_dim);
        }

        sn_tensor* forward(SNRunnerContext* ctx, sn_tensor* timestep) {
            auto timestep_embedder = std::dynamic_pointer_cast<LTXV::TimestepEmbedder>(blocks["timestep_embedder"]);
            return timestep_embedder->forward(ctx, timestep);
        }
    };

    struct ResnetBlock3D : public SNBlock {
        int64_t channels;
        bool timestep_conditioning;

    protected:
        void init_params(sn_context* ctx,
                         const String2TensorStorage& tensor_storage_map = {},
                         const std::string prefix                       = "") override {
            if (timestep_conditioning) {
                params["scale_shift_table"] = sn_new_tensor_2d(ctx, SN_TYPE_F32, channels, 4);
            }
        }

    public:
        ResnetBlock3D(int64_t channels,
                      float eps                  = 1e-6f,
                      bool timestep_conditioning = false)
            : channels(channels), timestep_conditioning(timestep_conditioning) {
            blocks["norm1"] = std::make_shared<PixelNorm3D>(eps);
            blocks["conv1"] = std::make_shared<CausalConv3d>(channels, channels, 3);
            blocks["norm2"] = std::make_shared<PixelNorm3D>(eps);
            blocks["conv2"] = std::make_shared<CausalConv3d>(channels, channels, 3);
        }

        sn_tensor* forward(SNRunnerContext* ctx,
                             sn_tensor* x,
                             sn_tensor* timestep = nullptr,
                             bool causal           = false) {
            auto norm1 = std::dynamic_pointer_cast<PixelNorm3D>(blocks["norm1"]);
            auto conv1 = std::dynamic_pointer_cast<CausalConv3d>(blocks["conv1"]);
            auto norm2 = std::dynamic_pointer_cast<PixelNorm3D>(blocks["norm2"]);
            auto conv2 = std::dynamic_pointer_cast<CausalConv3d>(blocks["conv2"]);

            sn_tensor* shift1 = nullptr;
            sn_tensor* scale1 = nullptr;
            sn_tensor* shift2 = nullptr;
            sn_tensor* scale2 = nullptr;
            if (timestep_conditioning) {
                SN_ASSERT(timestep != nullptr);
                auto values = sn_add(ctx->sn_ctx,
                                       params["scale_shift_table"],
                                       sn_reshape_2d(ctx->sn_ctx, timestep, channels, 4));
                auto chunks = sn_ext_chunk(ctx, values, 4, 1, false);
                shift1      = reshape_channel_broadcast(ctx->sn_ctx, sn_cont(ctx->sn_ctx, chunks[0]));
                scale1      = reshape_channel_broadcast(ctx->sn_ctx, sn_cont(ctx->sn_ctx, chunks[1]));
                shift2      = reshape_channel_broadcast(ctx->sn_ctx, sn_cont(ctx->sn_ctx, chunks[2]));
                scale2      = reshape_channel_broadcast(ctx->sn_ctx, sn_cont(ctx->sn_ctx, chunks[3]));
            }

            auto h = norm1->forward(ctx, x);
            if (timestep_conditioning) {
                h = apply_scale_shift(ctx->sn_ctx, h, scale1, shift1);
            }
            h = sn_silu_inplace(ctx->sn_ctx, h);
            h = conv1->forward(ctx, h, causal);

            h = norm2->forward(ctx, h);
            if (timestep_conditioning) {
                h = apply_scale_shift(ctx->sn_ctx, h, scale2, shift2);
            }
            h = sn_silu_inplace(ctx->sn_ctx, h);
            h = conv2->forward(ctx, h, causal);

            return sn_add(ctx->sn_ctx, h, x);
        }

        sn_tensor* forward(SNRunnerContext* ctx,
                             sn_tensor* x,
                             sn_tensor* timestep,
                             bool causal,
                             std::vector<sn_tensor*>& feat_map,
                             int& feat_idx,
                             int chunk_idx,
                             int temporal_pad = 0) {
            auto norm1 = std::dynamic_pointer_cast<PixelNorm3D>(blocks["norm1"]);
            auto conv1 = std::dynamic_pointer_cast<CausalConv3d>(blocks["conv1"]);
            auto norm2 = std::dynamic_pointer_cast<PixelNorm3D>(blocks["norm2"]);
            auto conv2 = std::dynamic_pointer_cast<CausalConv3d>(blocks["conv2"]);

            sn_tensor* shift1 = nullptr;
            sn_tensor* scale1 = nullptr;
            sn_tensor* shift2 = nullptr;
            sn_tensor* scale2 = nullptr;
            if (timestep_conditioning) {
                SN_ASSERT(timestep != nullptr);
                auto values = sn_add(ctx->sn_ctx,
                                       params["scale_shift_table"],
                                       sn_reshape_2d(ctx->sn_ctx, timestep, channels, 4));
                auto chunks = sn_ext_chunk(ctx, values, 4, 1, false);
                shift1      = reshape_channel_broadcast(ctx->sn_ctx, sn_cont(ctx->sn_ctx, chunks[0]));
                scale1      = reshape_channel_broadcast(ctx->sn_ctx, sn_cont(ctx->sn_ctx, chunks[1]));
                shift2      = reshape_channel_broadcast(ctx->sn_ctx, sn_cont(ctx->sn_ctx, chunks[2]));
                scale2      = reshape_channel_broadcast(ctx->sn_ctx, sn_cont(ctx->sn_ctx, chunks[3]));
            }

            auto h = norm1->forward(ctx, x);
            if (timestep_conditioning) {
                h = apply_scale_shift(ctx->sn_ctx, h, scale1, shift1);
            }
            h = sn_silu_inplace(ctx->sn_ctx, h);
            h = conv1->forward(ctx, h, feat_map, feat_idx, chunk_idx, causal, temporal_pad);

            h = norm2->forward(ctx, h);
            if (timestep_conditioning) {
                h = apply_scale_shift(ctx->sn_ctx, h, scale2, shift2);
            }
            h = sn_silu_inplace(ctx->sn_ctx, h);
            h = conv2->forward(ctx, h, feat_map, feat_idx, chunk_idx, causal, temporal_pad);

            return sn_add(ctx->sn_ctx, h, x);
        }
    };

    struct UNetMidBlock3D : public SNBlock {
        int64_t channels;
        int num_layers;
        bool timestep_conditioning;

        UNetMidBlock3D(int64_t channels,
                       int num_layers,
                       bool timestep_conditioning)
            : channels(channels),
              num_layers(num_layers),
              timestep_conditioning(timestep_conditioning) {
            if (timestep_conditioning) {
                blocks["time_embedder"] = std::make_shared<PixArtAlphaCombinedTimestepSizeEmbeddings>(channels * 4);
            }
            for (int i = 0; i < num_layers; i++) {
                blocks["res_blocks." + std::to_string(i)] = std::make_shared<ResnetBlock3D>(channels, 1e-6f, timestep_conditioning);
            }
        }

        sn_tensor* forward(SNRunnerContext* ctx,
                             sn_tensor* x,
                             sn_tensor* timestep = nullptr,
                             bool causal           = false) {
            sn_tensor* timestep_embed = nullptr;
            if (timestep_conditioning) {
                SN_ASSERT(timestep != nullptr);
                auto time_embedder = std::dynamic_pointer_cast<PixArtAlphaCombinedTimestepSizeEmbeddings>(blocks["time_embedder"]);
                timestep_embed     = time_embedder->forward(ctx, timestep);
            }

            for (int i = 0; i < num_layers; i++) {
                auto resnet = std::dynamic_pointer_cast<ResnetBlock3D>(blocks["res_blocks." + std::to_string(i)]);
                x           = resnet->forward(ctx, x, timestep_embed, causal);
            }
            return x;
        }

        sn_tensor* forward(SNRunnerContext* ctx,
                             sn_tensor* x,
                             sn_tensor* timestep,
                             bool causal,
                             std::vector<sn_tensor*>& feat_map,
                             int& feat_idx,
                             int chunk_idx,
                             int temporal_pad = 0) {
            sn_tensor* timestep_embed = nullptr;
            if (timestep_conditioning) {
                SN_ASSERT(timestep != nullptr);
                auto time_embedder = std::dynamic_pointer_cast<PixArtAlphaCombinedTimestepSizeEmbeddings>(blocks["time_embedder"]);
                timestep_embed     = time_embedder->forward(ctx, timestep);
            }
            for (int i = 0; i < num_layers; i++) {
                auto resnet = std::dynamic_pointer_cast<ResnetBlock3D>(blocks["res_blocks." + std::to_string(i)]);
                x           = resnet->forward(ctx, x, timestep_embed, causal, feat_map, feat_idx, chunk_idx, temporal_pad);
            }
            return x;
        }
    };

    struct DepthToSpaceUpsample : public SNBlock {
        int64_t in_channels;
        int factor_t;
        int factor_s;
        int out_channels_reduction_factor;
        bool residual;

        DepthToSpaceUpsample(int64_t in_channels,
                             int factor_t                      = 2,
                             int factor_s                      = 2,
                             int out_channels_reduction_factor = 2,
                             bool residual                     = true)
            : in_channels(in_channels),
              factor_t(factor_t),
              factor_s(factor_s),
              out_channels_reduction_factor(out_channels_reduction_factor),
              residual(residual) {
            const int64_t factor  = static_cast<int64_t>(factor_t) * static_cast<int64_t>(factor_s) * static_cast<int64_t>(factor_s);
            const int64_t out_dim = (factor * in_channels) / out_channels_reduction_factor;
            blocks["conv"]        = std::make_shared<CausalConv3d>(in_channels, out_dim, 3);
        }

        int64_t get_output_channels() const {
            return in_channels / out_channels_reduction_factor;
        }

        sn_tensor* forward(SNRunnerContext* ctx,
                             sn_tensor* x,
                             bool causal = false) {
            auto conv = std::dynamic_pointer_cast<CausalConv3d>(blocks["conv"]);

            sn_tensor* x_in = nullptr;
            if (residual) {
                x_in       = depth_to_space_3d(ctx, x, in_channels / (factor_t * factor_s * factor_s), factor_t, factor_s, factor_t > 1);
                int repeat = (factor_t * factor_s * factor_s) / out_channels_reduction_factor;
                auto res   = x_in;
                for (int i = 1; i < repeat; i++) {
                    res = sn_concat(ctx->sn_ctx, res, x_in, 3);
                }
                x_in = res;
            }

            x = conv->forward(ctx, x, causal);
            x = depth_to_space_3d(ctx, x, get_output_channels(), factor_t, factor_s, factor_t > 1);
            if (residual) {
                x = sn_add(ctx->sn_ctx, x, x_in);
            }
            return x;
        }

        sn_tensor* forward(SNRunnerContext* ctx,
                             sn_tensor* x,
                             bool causal,
                             std::vector<sn_tensor*>& feat_map,
                             int& feat_idx,
                             int chunk_idx,
                             int temporal_pad = 0) {
            auto conv = std::dynamic_pointer_cast<CausalConv3d>(blocks["conv"]);

            bool drop_first = (chunk_idx == 0) && (factor_t > 1);

            sn_tensor* x_in = nullptr;
            if (residual) {
                x_in       = depth_to_space_3d(ctx, x, in_channels / (factor_t * factor_s * factor_s), factor_t, factor_s, drop_first);
                int repeat = (factor_t * factor_s * factor_s) / out_channels_reduction_factor;
                auto res   = x_in;
                for (int i = 1; i < repeat; i++) {
                    res = sn_concat(ctx->sn_ctx, res, x_in, 3);
                }
                x_in = res;
            }

            x = conv->forward(ctx, x, feat_map, feat_idx, chunk_idx, causal, temporal_pad);
            x = depth_to_space_3d(ctx, x, get_output_channels(), factor_t, factor_s, drop_first);
            if (residual) {
                x = sn_add(ctx->sn_ctx, x, x_in);
            }
            return x;
        }
    };

    struct SpaceToDepthDownsample : public SNBlock {
        int64_t in_channels;
        int64_t out_channels;
        int factor_t;
        int factor_s;

        SpaceToDepthDownsample(int64_t in_channels,
                               int64_t out_channels,
                               int factor_t,
                               int factor_s,
                               bool force_conv_prec_f32 = false)
            : in_channels(in_channels),
              out_channels(out_channels),
              factor_t(factor_t),
              factor_s(factor_s) {
            const int64_t factor = static_cast<int64_t>(factor_t) * static_cast<int64_t>(factor_s) * static_cast<int64_t>(factor_s);
            SN_ASSERT(out_channels % factor == 0);

            blocks["conv"]            = std::make_shared<CausalConv3d>(in_channels,
                                                                       out_channels / factor,
                                                                       3,
                                                                       std::tuple<int, int, int>{1, 1, 1},
                                                                       1,
                                                                       true,
                                                                       force_conv_prec_f32);
            blocks["skip_downsample"] = std::make_shared<WAN::AvgDown3D>(in_channels, out_channels, factor_t, factor_s);
            blocks["conv_downsample"] = std::make_shared<WAN::AvgDown3D>(out_channels / factor, out_channels, factor_t, factor_s);
        }

        sn_tensor* forward(SNRunnerContext* ctx,
                             sn_tensor* x,
                             bool causal = true) {
            auto conv            = std::dynamic_pointer_cast<CausalConv3d>(blocks["conv"]);
            auto skip_downsample = std::dynamic_pointer_cast<WAN::AvgDown3D>(blocks["skip_downsample"]);
            auto conv_downsample = std::dynamic_pointer_cast<WAN::AvgDown3D>(blocks["conv_downsample"]);

            if (factor_t > 1 && x->ne[2] > 0) {
                auto first_frame     = sn_ext_slice(ctx, x, 2, 0, 1);
                auto first_frame_pad = first_frame;
                for (int i = 1; i < factor_t - 1; ++i) {
                    first_frame_pad = sn_concat(ctx->sn_ctx, first_frame_pad, first_frame, 2);
                }
                x = sn_concat(ctx->sn_ctx, first_frame_pad, x, 2);
            }

            auto residual = skip_downsample->forward(ctx, x);
            auto h        = conv->forward(ctx, x, causal);
            h             = conv_downsample->forward(ctx, h);
            return sn_add(ctx->sn_ctx, h, residual);
        }
    };

    struct PerChannelStatistics : public SNBlock {
    protected:
        void init_params(sn_context* ctx,
                         const String2TensorStorage& tensor_storage_map = {},
                         const std::string prefix                       = "") override {
            params["std-of-means"]  = sn_new_tensor_1d(ctx, SN_TYPE_F32, 128);
            params["mean-of-means"] = sn_new_tensor_1d(ctx, SN_TYPE_F32, 128);
        }

    public:
        sn_tensor* un_normalize(SNRunnerContext* ctx,
                                  sn_tensor* x) {
            auto std_tensor  = reshape_channel_broadcast(ctx->sn_ctx, params["std-of-means"]);
            auto mean_tensor = reshape_channel_broadcast(ctx->sn_ctx, params["mean-of-means"]);
            return sn_add(ctx->sn_ctx, sn_mul(ctx->sn_ctx, x, std_tensor), mean_tensor);
        }

        sn_tensor* normalize(SNRunnerContext* ctx,
                               sn_tensor* x) {
            auto std_tensor  = reshape_channel_broadcast(ctx->sn_ctx, params["std-of-means"]);
            auto mean_tensor = reshape_channel_broadcast(ctx->sn_ctx, params["mean-of-means"]);
            return sn_div(ctx->sn_ctx, sn_sub(ctx->sn_ctx, x, mean_tensor), std_tensor);
        }
    };

    struct DecoderConfig {
        struct Block {
            std::string type;
            int num_layers = 0;
            int multiplier = 1;
        };

        std::vector<Block> blocks;
    };

    struct EncoderConfig {
        struct Block {
            std::string type;
            int num_layers = 0;
            int multiplier = 1;
        };

        std::vector<Block> blocks;
    };

    static inline EncoderConfig get_default_encoder_config(int version);

    static inline bool has_tensor(const String2TensorStorage& tensor_storage_map,
                                  const std::string& name) {
        return tensor_storage_map.find(name) != tensor_storage_map.end();
    }

    static inline int64_t get_tensor_ne0(const String2TensorStorage& tensor_storage_map,
                                         const std::string& name,
                                         int64_t fallback = 0) {
        auto iter = tensor_storage_map.find(name);
        if (iter == tensor_storage_map.end()) {
            return fallback;
        }
        return iter->second.ne[0];
    }

    static inline DecoderConfig infer_decoder_config_from_weights(const String2TensorStorage& tensor_storage_map,
                                                                  const std::string& prefix,
                                                                  int64_t conv_in_channels) {
        DecoderConfig cfg;
        const std::string decoder_prefix = prefix + ".decoder.up_blocks.";

        int64_t current_channels = conv_in_channels;
        for (int block_idx = 0;; ++block_idx) {
            const std::string block_prefix = decoder_prefix + std::to_string(block_idx);
            const std::string res0_bias    = block_prefix + ".res_blocks.0.conv1.conv.bias";
            const std::string conv_bias    = block_prefix + ".conv.conv.bias";

            if (has_tensor(tensor_storage_map, res0_bias)) {
                int num_layers = 0;
                while (has_tensor(tensor_storage_map,
                                  block_prefix + ".res_blocks." + std::to_string(num_layers) + ".conv1.conv.bias")) {
                    num_layers++;
                }
                cfg.blocks.push_back({"res_x", num_layers, 1});
                current_channels = get_tensor_ne0(tensor_storage_map, res0_bias, current_channels);
                continue;
            }

            if (!has_tensor(tensor_storage_map, conv_bias)) {
                break;
            }

            int64_t next_channels = 0;
            for (int next_idx = block_idx + 1;; ++next_idx) {
                const std::string next_res0_bias = decoder_prefix + std::to_string(next_idx) + ".res_blocks.0.conv1.conv.bias";
                const std::string next_conv_bias = decoder_prefix + std::to_string(next_idx) + ".conv.conv.bias";
                if (has_tensor(tensor_storage_map, next_res0_bias)) {
                    next_channels = get_tensor_ne0(tensor_storage_map, next_res0_bias);
                    break;
                }
                if (!has_tensor(tensor_storage_map, next_conv_bias)) {
                    break;
                }
            }
            if (next_channels <= 0 || current_channels % next_channels != 0) {
                next_channels = std::max<int64_t>(1, current_channels / 2);
            }

            const int64_t conv_out_dim = get_tensor_ne0(tensor_storage_map, conv_bias);
            const int64_t reduction    = std::max<int64_t>(1, current_channels / next_channels);
            const int64_t factor       = next_channels > 0 ? conv_out_dim / next_channels : 0;

            if (factor == 8) {
                cfg.blocks.push_back({"compress_all", 0, static_cast<int>(reduction)});
            } else if (factor == 4) {
                cfg.blocks.push_back({"compress_space", 0, static_cast<int>(reduction)});
            } else if (factor == 2) {
                cfg.blocks.push_back({"compress_time", 0, static_cast<int>(reduction)});
            } else {
                LOG_WARN("unexpected LTX VAE upsample factor at '%s': conv_out=%lld current=%lld next=%lld, falling back to compress_all x%d",
                         block_prefix.c_str(),
                         (long long)conv_out_dim,
                         (long long)current_channels,
                         (long long)next_channels,
                         (int)reduction);
                cfg.blocks.push_back({"compress_all", 0, static_cast<int>(reduction)});
            }
            current_channels = next_channels;
        }

        return cfg;
    }

    static inline EncoderConfig infer_encoder_config_from_weights(const String2TensorStorage& tensor_storage_map,
                                                                  const std::string& prefix,
                                                                  int version) {
        EncoderConfig cfg;
        const std::string encoder_prefix = prefix + ".encoder.down_blocks.";

        int64_t current_channels = get_tensor_ne0(tensor_storage_map,
                                                  prefix + ".encoder.conv_in.conv.bias",
                                                  0);
        for (int block_idx = 0;; ++block_idx) {
            const std::string block_prefix = encoder_prefix + std::to_string(block_idx);
            const std::string res0_bias    = block_prefix + ".res_blocks.0.conv1.conv.bias";
            const std::string conv_bias    = block_prefix + ".conv.conv.bias";

            if (has_tensor(tensor_storage_map, res0_bias)) {
                int num_layers = 0;
                while (has_tensor(tensor_storage_map,
                                  block_prefix + ".res_blocks." + std::to_string(num_layers) + ".conv1.conv.bias")) {
                    num_layers++;
                }
                cfg.blocks.push_back({"res_x", num_layers, 1});
                current_channels = get_tensor_ne0(tensor_storage_map, res0_bias, current_channels);
                continue;
            }

            if (!has_tensor(tensor_storage_map, conv_bias)) {
                break;
            }

            const int64_t conv_channels = get_tensor_ne0(tensor_storage_map, conv_bias);
            int64_t next_channels       = 0;
            for (int next_idx = block_idx + 1;; ++next_idx) {
                const std::string next_res0_bias = encoder_prefix + std::to_string(next_idx) + ".res_blocks.0.conv1.conv.bias";
                const std::string next_conv_bias = encoder_prefix + std::to_string(next_idx) + ".conv.conv.bias";
                if (has_tensor(tensor_storage_map, next_res0_bias)) {
                    next_channels = get_tensor_ne0(tensor_storage_map, next_res0_bias);
                    break;
                }
                if (!has_tensor(tensor_storage_map, next_conv_bias)) {
                    break;
                }
            }

            const int64_t multiplier = current_channels > 0 && next_channels > 0 && next_channels % current_channels == 0
                                           ? std::max<int64_t>(1, next_channels / current_channels)
                                           : 1;
            const int64_t factor     = conv_channels > 0 && next_channels > 0 && next_channels % conv_channels == 0
                                           ? next_channels / conv_channels
                                           : 0;

            if (factor == 8) {
                cfg.blocks.push_back({"compress_all_res", 0, static_cast<int>(multiplier)});
            } else if (factor == 4) {
                cfg.blocks.push_back({"compress_space_res", 0, static_cast<int>(multiplier)});
            } else if (factor == 2) {
                cfg.blocks.push_back({"compress_time_res", 0, static_cast<int>(multiplier)});
            } else {
                LOG_WARN("unexpected LTX VAE encoder downsample factor at '%s': conv_out=%lld current=%lld next=%lld, falling back to compress_all_res x%d",
                         block_prefix.c_str(),
                         (long long)conv_channels,
                         (long long)current_channels,
                         (long long)next_channels,
                         (int)multiplier);
                cfg.blocks.push_back({"compress_all_res", 0, static_cast<int>(multiplier)});
            }
            if (next_channels > 0) {
                current_channels = next_channels;
            } else if (current_channels > 0) {
                current_channels *= multiplier;
            }
        }

        if (cfg.blocks.empty()) {
            return get_default_encoder_config(version);
        }
        return cfg;
    }

    static inline int detect_ltx_vae_version(const String2TensorStorage& tensor_storage_map,
                                             const std::string& prefix) {
        const std::string v2_probe = prefix + ".encoder.down_blocks.1.conv.conv.bias";
        if (tensor_storage_map.find(v2_probe) != tensor_storage_map.end()) {
            return 2;
        }
        return 1;
    }

    static inline bool detect_ltx_vae_timestep_conditioning(const String2TensorStorage& tensor_storage_map,
                                                            const std::string& prefix) {
        return tensor_storage_map.find(prefix + ".decoder.timestep_scale_multiplier") != tensor_storage_map.end();
    }

    static inline EncoderConfig get_default_encoder_config(int version) {
        EncoderConfig cfg;
        if (version < 2) {
            SN_ABORT("LTX VAE encoder is only implemented for version >= 2");
        }

        cfg.blocks = {
            {"res_x", 4, 1},
            {"compress_space_res", 0, 2},
            {"res_x", 6, 1},
            {"compress_time_res", 0, 2},
            {"res_x", 6, 1},
            {"compress_all_res", 0, 2},
            {"res_x", 2, 1},
            {"compress_all_res", 0, 2},
            {"res_x", 2, 1},
        };
        return cfg;
    }

    struct Encoder : public SNBlock {
        int version;
        int patch_size;
        int64_t in_channels;
        int64_t latent_channels;

        Encoder(int version,
                const String2TensorStorage& tensor_storage_map,
                const std::string& prefix,
                int patch_size          = 4,
                int64_t in_channels     = 3,
                int64_t latent_channels = 128)
            : version(version),
              patch_size(patch_size),
              in_channels(in_channels),
              latent_channels(latent_channels) {
            auto cfg         = infer_encoder_config_from_weights(tensor_storage_map, prefix, version);
            int64_t channels = get_tensor_ne0(tensor_storage_map,
                                              prefix + ".encoder.conv_in.conv.bias",
                                              0);
            SN_ASSERT(channels > 0);
            int64_t in_dim = in_channels * patch_size * patch_size;

            blocks["conv_in"] = std::make_shared<CausalConv3d>(in_dim, channels, 3);

            for (int block_idx = 0; block_idx < static_cast<int>(cfg.blocks.size()); ++block_idx) {
                const auto& block = cfg.blocks[block_idx];
                if (block.type == "res_x") {
                    blocks["down_blocks." + std::to_string(block_idx)] = std::make_shared<UNetMidBlock3D>(channels,
                                                                                                          block.num_layers,
                                                                                                          false);
                } else if (block.type == "compress_space_res") {
                    int64_t next_channels                              = channels * block.multiplier;
                    blocks["down_blocks." + std::to_string(block_idx)] = std::make_shared<SpaceToDepthDownsample>(channels,
                                                                                                                  next_channels,
                                                                                                                  1,
                                                                                                                  2);
                    channels                                           = next_channels;
                } else if (block.type == "compress_time_res") {
                    int64_t next_channels                              = channels * block.multiplier;
                    blocks["down_blocks." + std::to_string(block_idx)] = std::make_shared<SpaceToDepthDownsample>(channels,
                                                                                                                  next_channels,
                                                                                                                  2,
                                                                                                                  1);
                    channels                                           = next_channels;
                } else if (block.type == "compress_all_res") {
                    int64_t next_channels = channels * block.multiplier;
                    // LTX 2.3 encoder down_blocks.7.conv overflows with fp16 accumulation.
                    bool force_conv_prec_f32                           = block_idx == 7;
                    blocks["down_blocks." + std::to_string(block_idx)] = std::make_shared<SpaceToDepthDownsample>(channels,
                                                                                                                  next_channels,
                                                                                                                  2,
                                                                                                                  2,
                                                                                                                  force_conv_prec_f32);
                    channels                                           = next_channels;
                } else {
                    SN_ABORT("Unsupported LTX VAE encoder block");
                }
            }

            blocks["conv_norm_out"] = std::make_shared<PixelNorm3D>();
            blocks["conv_out"]      = std::make_shared<CausalConv3d>(channels, latent_channels + 1, 3);
        }

        sn_tensor* forward(SNRunnerContext* ctx,
                             sn_tensor* x) {
            auto conv_in       = std::dynamic_pointer_cast<CausalConv3d>(blocks["conv_in"]);
            auto conv_norm_out = std::dynamic_pointer_cast<PixelNorm3D>(blocks["conv_norm_out"]);
            auto conv_out      = std::dynamic_pointer_cast<CausalConv3d>(blocks["conv_out"]);

            x = conv_in->forward(ctx, x, true);

            int block_idx = 0;
            while (blocks.find("down_blocks." + std::to_string(block_idx)) != blocks.end()) {
                auto mid_block = std::dynamic_pointer_cast<UNetMidBlock3D>(blocks["down_blocks." + std::to_string(block_idx)]);
                if (mid_block) {
                    x = mid_block->forward(ctx, x, nullptr, true);
                } else {
                    auto downsample = std::dynamic_pointer_cast<SpaceToDepthDownsample>(blocks["down_blocks." + std::to_string(block_idx)]);
                    x               = downsample->forward(ctx, x, true);
                }
                block_idx++;
            }

            x = conv_norm_out->forward(ctx, x);
            x = sn_silu_inplace(ctx->sn_ctx, x);
            x = conv_out->forward(ctx, x, true);

            auto last_channel = sn_ext_slice(ctx, x, 3, x->ne[3] - 1, x->ne[3]);
            auto repeat_shape = sn_new_tensor_4d(ctx->sn_ctx, last_channel->type, last_channel->ne[0], last_channel->ne[1], last_channel->ne[2], latent_channels - 1);
            auto repeated     = sn_repeat(ctx->sn_ctx, last_channel, repeat_shape);
            return sn_concat(ctx->sn_ctx, x, repeated, 3);
        }
    };

    struct Decoder : public SNBlock {
        int version;
        int patch_size;
        bool causal_decoder;
        bool timestep_conditioning;
        int64_t in_channels;
        int64_t hidden_channels;

    protected:
        void init_params(sn_context* ctx,
                         const String2TensorStorage& tensor_storage_map = {},
                         const std::string prefix                       = "") override {
            if (timestep_conditioning) {
                params["timestep_scale_multiplier"] = sn_new_tensor_1d(ctx, SN_TYPE_F32, 1);
                params["last_scale_shift_table"]    = sn_new_tensor_2d(ctx, SN_TYPE_F32, hidden_channels, 2);
            }
        }

    public:
        Decoder(int version,
                const String2TensorStorage& tensor_storage_map,
                const std::string& prefix,
                int patch_size             = 4,
                bool causal_decoder        = false,
                bool timestep_conditioning = true,
                int64_t in_channels        = 128,
                int64_t hidden_channels    = 128)
            : version(version),
              patch_size(patch_size),
              causal_decoder(causal_decoder),
              timestep_conditioning(timestep_conditioning),
              in_channels(in_channels),
              hidden_channels(hidden_channels) {
            const int64_t conv_in_out_channels = get_tensor_ne0(tensor_storage_map,
                                                                prefix + ".decoder.conv_in.conv.bias",
                                                                hidden_channels);
            auto cfg                           = infer_decoder_config_from_weights(tensor_storage_map,
                                                                                   prefix,
                                                                                   conv_in_out_channels);
            int64_t channels                   = conv_in_out_channels;

            blocks["conv_in"] = std::make_shared<CausalConv3d>(in_channels, channels, 3);

            for (int block_idx = 0; block_idx < static_cast<int>(cfg.blocks.size()); ++block_idx) {
                const auto& block = cfg.blocks[block_idx];
                if (block.type == "res_x") {
                    blocks["up_blocks." + std::to_string(block_idx)] = std::make_shared<UNetMidBlock3D>(channels,
                                                                                                        block.num_layers,
                                                                                                        timestep_conditioning);
                } else if (block.type == "compress_all") {
                    blocks["up_blocks." + std::to_string(block_idx)] = std::make_shared<DepthToSpaceUpsample>(channels,
                                                                                                              2,
                                                                                                              2,
                                                                                                              block.multiplier,
                                                                                                              false);
                    channels /= block.multiplier;
                } else if (block.type == "compress_time") {
                    blocks["up_blocks." + std::to_string(block_idx)] = std::make_shared<DepthToSpaceUpsample>(channels,
                                                                                                              2,
                                                                                                              1,
                                                                                                              block.multiplier,
                                                                                                              false);
                    channels /= block.multiplier;
                } else if (block.type == "compress_space") {
                    blocks["up_blocks." + std::to_string(block_idx)] = std::make_shared<DepthToSpaceUpsample>(channels,
                                                                                                              1,
                                                                                                              2,
                                                                                                              block.multiplier,
                                                                                                              false);
                    channels /= block.multiplier;
                } else {
                    SN_ABORT("Unsupported LTX VAE decoder block");
                }
            }

            hidden_channels         = channels;
            blocks["conv_norm_out"] = std::make_shared<PixelNorm3D>();
            blocks["conv_out"]      = std::make_shared<CausalConv3d>(hidden_channels, 3 * patch_size * patch_size, 3);
            if (timestep_conditioning) {
                blocks["last_time_embedder"] = std::make_shared<PixArtAlphaCombinedTimestepSizeEmbeddings>(hidden_channels * 2);
            }
        }

        sn_tensor* forward(SNRunnerContext* ctx,
                             sn_tensor* x,
                             sn_tensor* timestep) {
            auto conv_in       = std::dynamic_pointer_cast<CausalConv3d>(blocks["conv_in"]);
            auto conv_norm_out = std::dynamic_pointer_cast<PixelNorm3D>(blocks["conv_norm_out"]);
            auto conv_out      = std::dynamic_pointer_cast<CausalConv3d>(blocks["conv_out"]);

            sn_tensor* scaled_timestep = timestep;
            if (timestep_conditioning) {
                auto multiplier = sn_ext_cast_f32(ctx, params["timestep_scale_multiplier"]);
                scaled_timestep = sn_mul(ctx->sn_ctx, timestep, multiplier);
            }

            x = conv_in->forward(ctx, x, causal_decoder);

            int block_idx = 0;
            while (blocks.find("up_blocks." + std::to_string(block_idx)) != blocks.end()) {
                auto mid_block = std::dynamic_pointer_cast<UNetMidBlock3D>(blocks["up_blocks." + std::to_string(block_idx)]);
                if (mid_block) {
                    x = mid_block->forward(ctx, x, scaled_timestep, causal_decoder);
                } else {
                    auto upsample = std::dynamic_pointer_cast<DepthToSpaceUpsample>(blocks["up_blocks." + std::to_string(block_idx)]);
                    x             = upsample->forward(ctx, x, causal_decoder);
                }
                block_idx++;
            }

            x = conv_norm_out->forward(ctx, x);
            if (timestep_conditioning) {
                auto last_time_embedder = std::dynamic_pointer_cast<PixArtAlphaCombinedTimestepSizeEmbeddings>(blocks["last_time_embedder"]);
                auto timestep_embed     = last_time_embedder->forward(ctx, scaled_timestep);
                auto [shift, scale]     = get_shift_scale(ctx,
                                                          params["last_scale_shift_table"],
                                                          timestep_embed,
                                                          hidden_channels,
                                                          2);
                x                       = apply_scale_shift(ctx->sn_ctx, x, scale, shift);
            }
            x = sn_silu_inplace(ctx->sn_ctx, x);
            x = conv_out->forward(ctx, x, causal_decoder);
            return x;
        }

        // Process a single latent frame through the complete decoder (conv_in → up_blocks
        // → final layers), using feat_map to carry per-layer causal context from the
        // previous frame.  Designed for tiled temporal decode: each iteration receives
        // 1 latent frame so that intermediate tensors can be freed between iterations.
        sn_tensor* forward_tiled_frame(SNRunnerContext* ctx,
                                         sn_tensor* x,
                                         sn_tensor* timestep,
                                         std::vector<sn_tensor*>& feat_map,
                                         int& feat_idx,
                                         int chunk_idx,
                                         int& temporal_pad) {
            auto conv_in       = std::dynamic_pointer_cast<CausalConv3d>(blocks["conv_in"]);
            auto conv_norm_out = std::dynamic_pointer_cast<PixelNorm3D>(blocks["conv_norm_out"]);
            auto conv_out      = std::dynamic_pointer_cast<CausalConv3d>(blocks["conv_out"]);

            sn_tensor* scaled_timestep = timestep;
            if (timestep_conditioning && timestep != nullptr) {
                auto multiplier = sn_ext_cast_f32(ctx, params["timestep_scale_multiplier"]);
                scaled_timestep = sn_mul(ctx->sn_ctx, timestep, multiplier);
            }

            // conv_in with feat_map for left temporal context
            x = conv_in->forward(ctx, x, feat_map, feat_idx, chunk_idx, causal_decoder, temporal_pad);

            // up_blocks
            int block_idx = 0;
            while (blocks.find("up_blocks." + std::to_string(block_idx)) != blocks.end()) {
                auto mid_block = std::dynamic_pointer_cast<UNetMidBlock3D>(blocks["up_blocks." + std::to_string(block_idx)]);
                if (mid_block) {
                    x = mid_block->forward(ctx, x, scaled_timestep, causal_decoder,
                                           feat_map, feat_idx, chunk_idx, temporal_pad);
                } else {
                    auto upsample = std::dynamic_pointer_cast<DepthToSpaceUpsample>(
                        blocks["up_blocks." + std::to_string(block_idx)]);
                    x = upsample->forward(ctx, x, causal_decoder,
                                          feat_map, feat_idx, chunk_idx, temporal_pad);
                    temporal_pad *= upsample->factor_t;
                }
                block_idx++;
            }

            x = conv_norm_out->forward(ctx, x);
            if (timestep_conditioning) {
                auto last_time_embedder = std::dynamic_pointer_cast<PixArtAlphaCombinedTimestepSizeEmbeddings>(blocks["last_time_embedder"]);
                auto timestep_embed     = last_time_embedder->forward(ctx, scaled_timestep);
                auto [shift, scale]     = get_shift_scale(ctx,
                                                          params["last_scale_shift_table"],
                                                          timestep_embed,
                                                          hidden_channels,
                                                          2);
                x                       = apply_scale_shift(ctx->sn_ctx, x, scale, shift);
            }
            x = sn_silu_inplace(ctx->sn_ctx, x);
            x = conv_out->forward(ctx, x, feat_map, feat_idx, chunk_idx, causal_decoder, temporal_pad);
            return x;
        }
    };

    struct VideoVAE : public SNBlock {
        int version;
        float decode_timestep;
        bool timestep_conditioning;
        int patch_size;
        bool decode_only;

        const bool use_normalized_latents;

        VideoVAE(int version,
                 bool decode_only,
                 bool timestep_conditioning,
                 int patch_size,
                 const String2TensorStorage& tensor_storage_map,
                 const std::string& prefix,
                 bool use_normalized_latents,
                 float decode_timestep = 0.05f)
            : version(version),
              decode_timestep(decode_timestep),
              timestep_conditioning(timestep_conditioning),
              patch_size(patch_size),
              decode_only(decode_only),
              use_normalized_latents(use_normalized_latents) {
            if (!decode_only) {
                blocks["encoder"] = std::make_shared<Encoder>(version,
                                                              tensor_storage_map,
                                                              prefix,
                                                              patch_size);
            }
            blocks["decoder"]                = std::make_shared<Decoder>(version,
                                                                         tensor_storage_map,
                                                                         prefix,
                                                                         patch_size,
                                                                         false,
                                                                         timestep_conditioning);
            blocks["per_channel_statistics"] = std::make_shared<PerChannelStatistics>();
        }

        sn_tensor* decode(SNRunnerContext* ctx,
                            sn_tensor* z,
                            sn_tensor* timestep) {
            auto decoder = std::dynamic_pointer_cast<Decoder>(blocks["decoder"]);
            auto latents = use_normalized_latents ? un_normalize_latents(ctx, z) : z;
            auto out     = decoder->forward(ctx, latents, timestep);
            out          = WAN::WanVAE::unpatchify(ctx, out, patch_size, 1);
            return out;
        }

        // Tiled temporal decode: each latent frame is processed through the COMPLETE
        // decoder individually.  Per-layer causal context is passed via feat_map
        // (contiguous copies, not views) so that each iteration's large intermediate
        // tensors can be freed by SN before the next iteration starts.
        sn_tensor* decode_tiled(SNRunnerContext* ctx,
                                  sn_tensor* z,
                                  sn_tensor* timestep,
                                  int temporal_window_size  = 1,
                                  int temporal_tile_overlap = 0) {
            auto decoder = std::dynamic_pointer_cast<Decoder>(blocks["decoder"]);
            auto latents = use_normalized_latents ? un_normalize_latents(ctx, z) : z;

            const int64_t T = z->ne[2];
            if (T <= 1) {
                auto out = decoder->forward(ctx, latents, timestep);
                return WAN::WanVAE::unpatchify(ctx, out, patch_size, 1);
            }

            // feat_map holds sn_tensor* nodes (contiguous copies at each conv layer).
            // 128 slots is generous enough for any supported decoder configuration.
            std::vector<sn_tensor*> feat_map(128, nullptr);

            // Ensure window size is at least 1
            int window  = std::max(1, temporal_window_size);
            int overlap = std::max(0, temporal_tile_overlap);

            if (overlap >= window) {
                LOG_WARN("temporal_tile_overlap (%d) is greater than or equal to temporal_tile_frames (%d), adjusting values to avoid empty decode windows",
                         overlap, window);
                overlap = window - 1;
            }
            LOG_VERBOSE("Using temporal tiling: temporal_tile_frames = %d, temporal_tile_overlap = %d, total frames = %d, resulting in %d tiles",
                        window,
                        overlap,
                        (int)T,
                        (T + window - overlap - 1) / (window - overlap));
            sn_tensor* out = nullptr;
            for (int i = 0; i < (int)T - overlap; i += (window - overlap)) {
                int feat_idx = 0;

                // Calculate the end index for the current temporal chunk
                int end_i = std::min((int)T, i + window);
                if (end_i >= (int)T) {
                    overlap = 0;  // avoid overlap issues in the last chunk
                }

                int chunk_overlap = overlap;  // modified by forward_tiled_frame temporal inflation

                auto z_chunk = sn_ext_slice(ctx, latents, 2, i, end_i);

                auto out_chunk = decoder->forward_tiled_frame(ctx, z_chunk, timestep,
                                                              feat_map, feat_idx, i, chunk_overlap);

                // discard overlap frames if it's not the final chunk
                if (overlap > 0 && end_i < (int)T) {
                    out_chunk = sn_ext_slice(ctx, out_chunk, 2, 0, out_chunk->ne[2] - chunk_overlap);
                }

                out = (out == nullptr) ? out_chunk : sn_concat(ctx->sn_ctx, out, out_chunk, 2);
            }

            return WAN::WanVAE::unpatchify(ctx, out, patch_size, 1);
        }

        sn_tensor* decode_tiled_chunk(SNRunnerContext* ctx,
                                        sn_tensor* z,
                                        sn_tensor* timestep,
                                        std::vector<sn_tensor*>& feat_map,
                                        int chunk_idx,
                                        int temporal_tile_overlap,
                                        int& feat_idx) {
            auto decoder = std::dynamic_pointer_cast<Decoder>(blocks["decoder"]);
            auto latents = use_normalized_latents ? un_normalize_latents(ctx, z) : z;

            feat_idx          = 0;
            int chunk_overlap = temporal_tile_overlap;  // modified by forward_tiled_frame temporal inflation
            auto out_chunk    = decoder->forward_tiled_frame(ctx, latents, timestep,
                                                             feat_map, feat_idx, chunk_idx, chunk_overlap);
            if (chunk_overlap > 0) {
                out_chunk = sn_ext_slice(ctx, out_chunk, 2, 0, out_chunk->ne[2] - chunk_overlap);
            }
            return WAN::WanVAE::unpatchify(ctx, out_chunk, patch_size, 1);
        }

        sn_tensor* encode(SNRunnerContext* ctx,
                            sn_tensor* x) {
            SN_ASSERT(!decode_only);
            auto encoder = std::dynamic_pointer_cast<Encoder>(blocks["encoder"]);

            x         = patchify(ctx, x, patch_size);
            auto out  = encoder->forward(ctx, x);
            auto mean = sn_ext_chunk(ctx, out, 2, 3, false)[0];
            mean      = sn_cont(ctx->sn_ctx, mean);
            return use_normalized_latents ? normalize_latents(ctx, mean) : mean;
        }

        sn_tensor* normalize_latents(SNRunnerContext* ctx,
                                       sn_tensor* x) {
            auto processor = std::dynamic_pointer_cast<PerChannelStatistics>(blocks["per_channel_statistics"]);
            return processor->normalize(ctx, x);
        }

        sn_tensor* un_normalize_latents(SNRunnerContext* ctx,
                                          sn_tensor* x) {
            auto processor = std::dynamic_pointer_cast<PerChannelStatistics>(blocks["per_channel_statistics"]);
            return processor->un_normalize(ctx, x);
        }
    };

}  // namespace LTXVAE

struct LTXVideoVAE : public VAE {
    static constexpr int DEFAULT_TEMPORAL_TILE_FRAMES  = 4;
    static constexpr int DEFAULT_TEMPORAL_TILE_OVERLAP = 1;

    bool decode_only;
    int ltx_vae_version;
    bool timestep_conditioning;
    int patch_size;
    sd::Tensor<float> decode_timestep_tensor;
    LTXVAE::VideoVAE vae;

    LTXVideoVAE(sn_backend_t backend,
                const String2TensorStorage& tensor_storage_map,
                const std::string& prefix,
                bool decode_only                                    = true,
                SDVersion version                                   = VERSION_LTXAV,
                std::shared_ptr<RunnerWeightManager> weight_manager = nullptr,
                bool use_normalized_latents                         = true)
        : decode_only(decode_only),
          ltx_vae_version(LTXVAE::detect_ltx_vae_version(tensor_storage_map, prefix)),
          timestep_conditioning(LTXVAE::detect_ltx_vae_timestep_conditioning(tensor_storage_map, prefix)),
          patch_size(4),
          decode_timestep_tensor(sd::Tensor<float>::from_vector({0.05f})),
          vae(LTXVAE::detect_ltx_vae_version(tensor_storage_map, prefix),
              decode_only,
              LTXVAE::detect_ltx_vae_timestep_conditioning(tensor_storage_map, prefix),
              patch_size,
              tensor_storage_map,
              prefix,
              use_normalized_latents),
          VAE(version, backend, prefix, weight_manager) {
        vae.init(params_ctx, tensor_storage_map, prefix);
        decode_timestep_tensor.values()[0] = vae.decode_timestep;
    }

    std::string get_desc() override {
        return "ltx_video_vae";
    }

    bool supports_temporal_tiling(VAETemporalDirection direction) const override {
        return direction == VAETemporalDirection::DECODE;
    }

    int get_default_temporal_tile_frames(VAETemporalDirection direction) const override {
        SNI_UNUSED(direction);
        return DEFAULT_TEMPORAL_TILE_FRAMES;
    }

    int get_default_temporal_tile_overlap(VAETemporalDirection direction) const override {
        SNI_UNUSED(direction);
        return DEFAULT_TEMPORAL_TILE_OVERLAP;
    }

    void get_param_tensors(std::map<std::string, sn_tensor*>& tensors) override {
        vae.get_param_tensors(tensors, weight_prefix);
    }

    std::string temporal_feat_cache_name(size_t feat_idx) const {
        return "ltx_vae_temporal_feat:" + std::to_string(feat_idx);
    }

    sn_cgraph* build_graph(const sd::Tensor<float>& z_tensor, bool decode_graph) {
        sn_cgraph* gf       = new_graph_custom(20480);
        sn_tensor* z        = make_input(z_tensor);
        sn_tensor* timestep = nullptr;
        if (timestep_conditioning) {
            timestep = make_input(decode_timestep_tensor);
        }

        auto runner_ctx = get_context();
        sn_tensor* out;
        out = decode_graph ? vae.decode(&runner_ctx, z, timestep) : vae.encode(&runner_ctx, z);
        sn_build_forward_expand(gf, out);

        return gf;
    }

    sn_cgraph* build_temporal_tile_graph(const sd::Tensor<float>& z_chunk_tensor,
                                           int chunk_idx,
                                           int chunk_overlap) {
        sn_cgraph* gf       = new_graph_custom(20480);
        sn_tensor* z        = make_input(z_chunk_tensor);
        sn_tensor* timestep = nullptr;
        if (timestep_conditioning) {
            timestep = make_input(decode_timestep_tensor);
        }

        std::vector<sn_tensor*> feat_map(128, nullptr);
        for (size_t feat_idx = 0; feat_idx < feat_map.size(); ++feat_idx) {
            feat_map[feat_idx] = get_cache_tensor_by_name(temporal_feat_cache_name(feat_idx));
        }

        auto runner_ctx  = get_context(gf);
        int feat_count   = 0;
        sn_tensor* out = vae.decode_tiled_chunk(&runner_ctx,
                                                  z,
                                                  timestep,
                                                  feat_map,
                                                  chunk_idx,
                                                  chunk_overlap,
                                                  feat_count);

        for (int feat_idx = 0; feat_idx < feat_count && feat_idx < static_cast<int>(feat_map.size()); ++feat_idx) {
            sn_tensor* feat_cache = feat_map[static_cast<size_t>(feat_idx)];
            if (feat_cache != nullptr) {
                runner_ctx.persist_cache_tensor(temporal_feat_cache_name(static_cast<size_t>(feat_idx)), feat_cache);
            }
        }

        sn_build_forward_expand(gf, out);
        return gf;
    }

    sd::Tensor<float> decode_temporal_tiled_streaming(const int n_threads,
                                                      const sd::Tensor<float>& input,
                                                      size_t expected_dim,
                                                      const VAETemporalTilingConfig& config) {
        const int64_t total_frames = input.shape()[2];
        auto plan                  = make_vae_temporal_tile_plan(total_frames, config);

        LOG_VERBOSE("Using streaming temporal tiling: temporal_tile_frames=%d, temporal_tile_overlap=%d, total latent frames=%lld, resulting in %d tiles",
                    plan.tile_frames,
                    plan.overlap,
                    (long long)total_frames,
                    (int)plan.tiles.size());

        free_cache_ctx_and_buffer();

        auto output = process_vae_temporal_tiles(input, plan, [&](const sd::Tensor<float>& z_chunk, const VAETemporalTile& tile) {
            LOG_VERBOSE("LTX VAE temporal tile %lld/%d: latent frames [%lld, %lld), overlap=%d",
                        (long long)tile.index + 1,
                        (int)plan.tiles.size(),
                        (long long)tile.start,
                        (long long)tile.end,
                        tile.overlap);

            auto get_graph = [&]() -> sn_cgraph* {
                return build_temporal_tile_graph(z_chunk,
                                                 static_cast<int>(tile.start),
                                                 tile.overlap);
            };
            return restore_trailing_singleton_dims(SNRunner::compute(get_graph, n_threads, false),
                                                   expected_dim);
        });

        free_cache_ctx_and_buffer();
        return output;
    }

    sd::Tensor<float> _compute_temporal_tiled(const int n_threads,
                                              const sd::Tensor<float>& input,
                                              VAETemporalDirection direction,
                                              const VAETemporalTilingConfig& config) override {
        SN_ASSERT(direction == VAETemporalDirection::DECODE);
        return decode_temporal_tiled_streaming(n_threads,
                                               input,
                                               static_cast<size_t>(input.dim()),
                                               config);
    }

    sn_cgraph* build_latent_statistics_graph(const sd::Tensor<float>& z_tensor, bool normalize) {
        sn_cgraph* gf = new_graph_custom(1024);
        sn_tensor* z  = make_input(z_tensor);

        auto runner_ctx  = get_context();
        sn_tensor* out = normalize ? vae.normalize_latents(&runner_ctx, z)
                                     : vae.un_normalize_latents(&runner_ctx, z);
        sn_build_forward_expand(gf, out);
        return gf;
    }

    sd::Tensor<float> _compute(const int n_threads,
                               const sd::Tensor<float>& z,
                               bool decode_graph) override {
        if (!decode_graph && decode_only) {
            LOG_ERROR("LTX video VAE encode requires encoder weights");
            return {};
        }
        sd::Tensor<float> input = z;
        size_t expected_dim     = static_cast<size_t>(z.dim());
        if (!decode_graph) {
            if (input.dim() == 4) {
                input        = input.unsqueeze(2);
                expected_dim = 5;
            } else if (input.dim() != 5) {
                LOG_ERROR("LTX video VAE encoder expects 4D image or 5D video input, got dim=%lld",
                          (long long)input.dim());
                return {};
            }

            int64_t cropped_t = std::max<int64_t>(1, 1 + ((input.shape()[2] - 1) / 8) * 8);
            if (cropped_t != input.shape()[2]) {
                input = sd::ops::slice(input, 2, 0, cropped_t);
            }
        }
        auto get_graph = [&]() -> sn_cgraph* {
            return build_graph(input, decode_graph);
        };
        auto result = restore_trailing_singleton_dims(SNRunner::compute(get_graph, n_threads, false), expected_dim);
        if (result.empty()) {
            return {};
        }
        return result;
    }

    sd::Tensor<float> apply_latent_statistics(const int n_threads,
                                              const sd::Tensor<float>& z,
                                              bool normalize) {
        auto get_graph = [&]() -> sn_cgraph* {
            return build_latent_statistics_graph(z, normalize);
        };
        return restore_trailing_singleton_dims(SNRunner::compute(get_graph, n_threads, false),
                                               static_cast<size_t>(z.dim()));
    }

    sd::Tensor<float> normalize_latents(const int n_threads,
                                        const sd::Tensor<float>& z) {
        return apply_latent_statistics(n_threads, z, true);
    }

    sd::Tensor<float> un_normalize_latents(const int n_threads,
                                           const sd::Tensor<float>& z) {
        return apply_latent_statistics(n_threads, z, false);
    }

    int get_encoder_output_channels(int input_channels) override {
        SNI_UNUSED(input_channels);
        return 256;
    }

    sd::Tensor<float> vae_output_to_latents(const sd::Tensor<float>& vae_output, std::shared_ptr<RNG> rng, VAEPosterior, bool) override {
        SNI_UNUSED(rng);
        if (vae_output.dim() >= 4 && vae_output.shape()[3] > 128) {
            return sd::ops::slice(vae_output, 3, 0, 128);
        }
        return vae_output;
    }

    sd::Tensor<float> diffusion_to_vae_latents(const sd::Tensor<float>& latents) override {
        return latents;
    }

    sd::Tensor<float> vae_to_diffusion_latents(const sd::Tensor<float>& latents) override {
        return latents;
    }

    void test(const std::string& input_path) {
        auto z = sd::load_tensor_from_file_as_tensor<float>(input_path);
        print_sd_tensor(z, false, "ltx_vae_z");

        z = diffusion_to_vae_latents(z);

        int64_t t0 = sn_time_ms();
        auto out   = _compute(8, z, true);
        int64_t t1 = sn_time_ms();

        SN_ASSERT(!out.empty());
        print_sd_tensor(out, false, "ltx_vae_out");
        LOG_VERBOSE("ltx vae test done in %lldms", t1 - t0);
    }

    static void load_from_file_and_test(const std::string& model_path,
                                        const std::string& input_path) {
        // sn_backend_t backend = sn_backend_cuda_init(0);
        sn_backend_t backend = sni_backend_cpu_init();
        LOG_INFO("loading ltx vae from '%s'", model_path.c_str());

        auto model_manager = std::make_shared<ModelManager>();
        ModelLoader model_loader;
        if (!model_loader.init_from_file_and_convert_name(model_path, "vae.")) {
            LOG_ERROR("init model loader from file failed: '%s'", model_path.c_str());
            return;
        }

        auto& tensor_storage_map         = model_loader.get_tensor_storage_map();
        std::shared_ptr<LTXVideoVAE> vae = std::make_shared<LTXVideoVAE>(backend,
                                                                         tensor_storage_map,
                                                                         "first_stage_model",
                                                                         true,
                                                                         VERSION_LTXAV,
                                                                         model_manager);

        if (!model_manager->set_loader(model_loader) ||
            !model_manager->register_runner_params(ModelComponent::VAE,
                                                   *vae,
                                                   ModelManager::ResidencyMode::ParamBackend,
                                                   backend,
                                                   backend) ||
            !model_manager->validate_registered_tensors()) {
            LOG_ERROR("register ltx vae tensors with model manager failed");
            return;
        }

        LOG_INFO("ltx vae model loaded");
        vae->test(input_path);
    }
};

#endif  // __SD_MODEL_VAE_LTX_VAE_HPP__
