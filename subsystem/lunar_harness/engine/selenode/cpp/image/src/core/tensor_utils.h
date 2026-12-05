#ifndef __SNI_CORE_TENSOR_UTILS_H__
#define __SNI_CORE_TENSOR_UTILS_H__

#include "core/media.h"

#include <cmath>
#include <cstdint>
#include <cstdio>
#include <functional>
#include <memory>
#include <string>
#include <type_traits>
#include <vector>

#include "core/tensor.hpp"
#include "core/util.h"
#include "selenode_backend.h"
#include "selenode_kernel.h"
#include "selenode_image.h"

class RNG;

__STATIC_INLINE__ int align_up_offset(int n, int multiple) {
    return (multiple - n % multiple) % multiple;
}

__STATIC_INLINE__ int align_up(int n, int multiple) {
    return n + align_up_offset(n, multiple);
}

void sn_ext_im_set_randn_f32(sn_tensor* tensor, std::shared_ptr<RNG> rng);

__STATIC_INLINE__ void sn_ext_tensor_set_f32(sn_tensor* tensor, float value, int64_t i0, int64_t i1 = 0, int64_t i2 = 0, int64_t i3 = 0) {
    SN_ASSERT(tensor->nb[0] == sizeof(float));
    *(float*)((char*)(tensor->data) + i3 * tensor->nb[3] + i2 * tensor->nb[2] + i1 * tensor->nb[1] + i0 * tensor->nb[0]) = value;
}

__STATIC_INLINE__ float sn_ext_tensor_get_f32(const sn_tensor* tensor, int64_t i0, int64_t i1 = 0, int64_t i2 = 0, int64_t i3 = 0) {
    if (tensor->buffer != nullptr) {
        float value;
        sn_backend_tensor_get(tensor, &value, i3 * tensor->nb[3] + i2 * tensor->nb[2] + i1 * tensor->nb[1] + i0 * tensor->nb[0], sizeof(float));
        return value;
    }
    SN_ASSERT(tensor->nb[0] == sizeof(float));
    return *(float*)((char*)(tensor->data) + i3 * tensor->nb[3] + i2 * tensor->nb[2] + i1 * tensor->nb[1] + i0 * tensor->nb[0]);
}

__STATIC_INLINE__ int sn_ext_tensor_get_i32(const sn_tensor* tensor, int64_t i0, int64_t i1 = 0, int64_t i2 = 0, int64_t i3 = 0) {
    if (tensor->buffer != nullptr) {
        int value;
        sn_backend_tensor_get(tensor, &value, i3 * tensor->nb[3] + i2 * tensor->nb[2] + i1 * tensor->nb[1] + i0 * tensor->nb[0], sizeof(int));
        return value;
    }
    SN_ASSERT(tensor->nb[0] == sizeof(int));
    return *(int*)((char*)(tensor->data) + i3 * tensor->nb[3] + i2 * tensor->nb[2] + i1 * tensor->nb[1] + i0 * tensor->nb[0]);
}

__STATIC_INLINE__ sn_fp16_t sn_ext_tensor_get_f16(const sn_tensor* tensor, int64_t i0, int64_t i1 = 0, int64_t i2 = 0, int64_t i3 = 0) {
    SN_ASSERT(tensor->nb[0] == sizeof(sn_fp16_t));
    return *(sn_fp16_t*)((char*)(tensor->data) + i3 * tensor->nb[3] + i2 * tensor->nb[2] + i1 * tensor->nb[1] + i0 * tensor->nb[0]);
}

__STATIC_INLINE__ float sni_image_get_f32(sd::Image image, int64_t iw, int64_t ih, int64_t ic, bool scale = true) {
    float value = *(image.data + ih * image.width * image.channel + iw * image.channel + ic);
    if (scale) {
        value /= 255.f;
    }
    return value;
}

void print_ggml_tensor(sn_tensor* tensor, bool shape_only = false, const char* mark = "");

template <typename T>
__STATIC_INLINE__ void print_sd_tensor(const sd::Tensor<T>& tensor, bool shape_only = false, const char* mark = "") {
    printf("%s: shape(", mark);
    for (size_t i = 0; i < static_cast<size_t>(tensor.dim()); ++i) {
        printf("%s%lld", i == 0 ? "" : ", ", static_cast<long long>(tensor.shape()[i]));
    }
    printf(")\n");
    fflush(stdout);
    if (shape_only) {
        return;
    }
    if (tensor.empty()) {
        return;
    }
    int range                  = 3;
    std::vector<int64_t> shape = tensor.shape();
    while (shape.size() < 4) {
        shape.push_back(1);
    }
    for (int64_t i3 = 0; i3 < shape[3]; i3++) {
        if (i3 >= range && i3 + range < shape[3]) {
            continue;
        }
        for (int64_t i2 = 0; i2 < shape[2]; i2++) {
            if (i2 >= range && i2 + range < shape[2]) {
                continue;
            }
            for (int64_t i1 = 0; i1 < shape[1]; i1++) {
                if (i1 >= range && i1 + range < shape[1]) {
                    continue;
                }
                for (int64_t i0 = 0; i0 < shape[0]; i0++) {
                    if (i0 >= range && i0 + range < shape[0]) {
                        continue;
                    }
                    size_t offset = static_cast<size_t>(i0 + shape[0] * (i1 + shape[1] * (i2 + shape[2] * i3)));
                    printf("  [%lld, %lld, %lld, %lld] = ", static_cast<long long>(i3), static_cast<long long>(i2), static_cast<long long>(i1), static_cast<long long>(i0));
                    if constexpr (std::is_same_v<T, float>) {
                        printf("%f\n", tensor[static_cast<int64_t>(offset)]);
                    } else if constexpr (std::is_same_v<T, sn_fp16_t>) {
                        printf("%f\n", sn_fp16_to_fp32(tensor[static_cast<int64_t>(offset)]));
                    } else if constexpr (std::is_same_v<T, int32_t>) {
                        printf("%d\n", tensor[static_cast<int64_t>(offset)]);
                    } else if constexpr (std::is_same_v<T, int64_t>) {
                        printf("%lld\n", static_cast<long long>(tensor[static_cast<int64_t>(offset)]));
                    }
                    fflush(stdout);
                }
            }
        }
    }
}

void sn_ext_tensor_iter(
    sn_tensor* tensor,
    const std::function<void(sn_tensor*, int64_t, int64_t, int64_t, int64_t)>& fn);

void sn_ext_tensor_iter(
    sn_tensor* tensor,
    const std::function<void(sn_tensor*, int64_t)>& fn);

void sn_ext_tensor_diff(
    sn_tensor* a,
    sn_tensor* b,
    float gap = 0.1f);

sn_tensor* load_tensor_from_file(sn_context* ctx, const std::string& file_path);

__STATIC_INLINE__ float sigmoid(float x) {
    return 1 / (1.0f + expf(-x));
}

// SPECIAL OPERATIONS WITH TENSORS

uint8_t* sn_tensor_to_sd_image(sn_tensor* input, uint8_t* image_data = nullptr);

uint8_t* sn_tensor_to_sd_image(sn_tensor* input, int idx, bool video = false);

void sni_image_to_ggml_tensor(sd::Image image,
                             sn_tensor* tensor,
                             bool scale = true);

void sn_ext_tensor_apply_mask(sn_tensor* image_data,
                                sn_tensor* mask,
                                sn_tensor* output,
                                float masked_value = 0.5f);

float sn_ext_tensor_mean(sn_tensor* src);

// a = a+b
void sn_ext_tensor_add_inplace(sn_tensor* a, sn_tensor* b);

void sn_ext_tensor_scale_inplace(sn_tensor* src, float scale);

void sn_ext_tensor_clamp_inplace(sn_tensor* src, float min, float max);

sn_tensor* sn_ext_tensor_concat(sn_context* ctx,
                                    sn_tensor* a,
                                    sn_tensor* b,
                                    int dim);

// convert values from [0, 1] to [-1, 1]
void scale_to_minus1_1(sn_tensor* src);

// convert values from [-1, 1] to [0, 1]
void scale_to_0_1(sn_tensor* src);

sn_tensor* vector_to_ggml_tensor(sn_context* ctx,
                                   const std::vector<float>& vec);

sn_tensor* vector_to_ggml_tensor_i32(sn_context* ctx,
                                       const std::vector<int>& vec);

std::vector<float> arange(float start, float end, float step = 1.f);

std::vector<float> timestep_embedding(std::vector<float> timesteps,
                                      int dim,
                                      int max_period       = 10000,
                                      bool flip_sin_to_cos = true,
                                      float scale          = 1.f);

void set_timestep_embedding(std::vector<float> timesteps,
                            sn_tensor* embedding,
                            int dim,
                            int max_period = 10000);

void set_timestep_embedding(std::vector<float> timesteps,
                            sd::Tensor<float>* embedding,
                            int dim,
                            int max_period = 10000);

sn_tensor* new_timestep_embedding(sn_context* ctx,
                                    std::vector<float> timesteps,
                                    int dim,
                                    int max_period = 10000);

size_t sn_tensor_num(sn_context* ctx);

#endif  // __SNI_CORE_TENSOR_UTILS_H__
