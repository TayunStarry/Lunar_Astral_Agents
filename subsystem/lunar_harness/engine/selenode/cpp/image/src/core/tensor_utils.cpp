#include "core/tensor_utils.h"

#include <algorithm>
#include <cstdlib>
#include <cstring>
#include <filesystem>
#include <fstream>

#include "core/kernel_backend.h"
#include "core/rng.hpp"

void sn_ext_im_set_randn_f32(sn_tensor* tensor, std::shared_ptr<RNG> rng) {
    uint32_t n                        = (uint32_t)sn_nelements(tensor);
    std::vector<float> random_numbers = rng->randn(n);
    for (uint32_t i = 0; i < n; i++) {
        sn_ext_im_set_f32_1d(tensor, i, random_numbers[i]);
    }
}

void print_ggml_tensor(sn_tensor* tensor, bool shape_only, const char* mark) {
    printf("%s (%s): shape(%zu, %zu, %zu, %zu)\n", mark, sn_type_name(tensor->type), tensor->ne[0], tensor->ne[1], tensor->ne[2], tensor->ne[3]);
    fflush(stdout);
    if (shape_only) {
        return;
    }
    int range = 3;
    for (int i3 = 0; i3 < tensor->ne[3]; i3++) {
        if (i3 >= range && i3 + range < tensor->ne[3]) {
            continue;
        }
        for (int i2 = 0; i2 < tensor->ne[2]; i2++) {
            if (i2 >= range && i2 + range < tensor->ne[2]) {
                continue;
            }
            for (int i1 = 0; i1 < tensor->ne[1]; i1++) {
                if (i1 >= range && i1 + range < tensor->ne[1]) {
                    continue;
                }
                for (int i0 = 0; i0 < tensor->ne[0]; i0++) {
                    if (i0 >= range && i0 + range < tensor->ne[0]) {
                        continue;
                    }
                    if (tensor->type == SN_TYPE_F32) {
                        printf("  [%d, %d, %d, %d] = %f\n", i3, i2, i1, i0, sn_ext_tensor_get_f32(tensor, i0, i1, i2, i3));
                    } else if (tensor->type == SN_TYPE_F16) {
                        printf("  [%d, %d, %d, %d] = %f\n", i3, i2, i1, i0, sn_fp16_to_fp32(sn_ext_tensor_get_f16(tensor, i0, i1, i2, i3)));
                    } else if (tensor->type == SN_TYPE_I32) {
                        printf("  [%d, %d, %d, %d] = %i3\n", i3, i2, i1, i0, sn_ext_tensor_get_i32(tensor, i0, i1, i2, i3));
                    }
                    fflush(stdout);
                }
            }
        }
    }
}

void sn_ext_tensor_iter(
    sn_tensor* tensor,
    const std::function<void(sn_tensor*, int64_t, int64_t, int64_t, int64_t)>& fn) {
    int64_t n0 = tensor->ne[0];
    int64_t n1 = tensor->ne[1];
    int64_t n2 = tensor->ne[2];
    int64_t n3 = tensor->ne[3];

    for (int64_t i3 = 0; i3 < n3; i3++) {
        for (int64_t i2 = 0; i2 < n2; i2++) {
            for (int64_t i1 = 0; i1 < n1; i1++) {
                for (int64_t i0 = 0; i0 < n0; i0++) {
                    fn(tensor, i0, i1, i2, i3);
                }
            }
        }
    }
}

void sn_ext_tensor_iter(
    sn_tensor* tensor,
    const std::function<void(sn_tensor*, int64_t)>& fn) {
    int64_t n0 = tensor->ne[0];
    int64_t n1 = tensor->ne[1];
    int64_t n2 = tensor->ne[2];
    int64_t n3 = tensor->ne[3];

    for (int64_t i = 0; i < sn_nelements(tensor); i++) {
        fn(tensor, i);
    }
}

void sn_ext_tensor_diff(
    sn_tensor* a,
    sn_tensor* b,
    float gap) {
    SN_ASSERT(sn_nelements(a) == sn_nelements(b));
    sn_ext_tensor_iter(a, [&](sn_tensor* a, int64_t i0, int64_t i1, int64_t i2, int64_t i3) {
        float a_value = sn_ext_tensor_get_f32(a, i0, i1, i2, i3);
        float b_value = sn_ext_tensor_get_f32(b, i0, i1, i2, i3);
        if (abs(a_value - b_value) > gap) {
            LOG_WARN("[%ld, %ld, %ld, %ld] %f %f", i3, i2, i1, i0, a_value, b_value);
        }
    });
}

sn_tensor* load_tensor_from_file(sn_context* ctx, const std::string& file_path) {
    std::ifstream file(std::filesystem::u8path(file_path), std::ios::binary);
    if (!file.is_open()) {
        LOG_ERROR("failed to open '%s'", file_path.c_str());
        return nullptr;
    }
    int32_t n_dims;
    int32_t length;
    int32_t ttype;

    file.read(reinterpret_cast<char*>(&n_dims), sizeof(n_dims));
    file.read(reinterpret_cast<char*>(&length), sizeof(length));
    file.read(reinterpret_cast<char*>(&ttype), sizeof(ttype));

    LOG_VERBOSE("load_tensor_from_file %d %d %d", n_dims, length, ttype);

    if (file.eof()) {
        LOG_ERROR("incomplete file '%s'", file_path.c_str());
        return nullptr;
    }

    int32_t nelements = 1;
    int32_t ne[4]     = {1, 1, 1, 1};
    for (int i = 0; i < n_dims; ++i) {
        file.read(reinterpret_cast<char*>(&ne[i]), sizeof(ne[i]));
        nelements *= ne[i];
    }
    std::string name(length, 0);
    file.read(&name[0], length);
    sn_tensor* tensor = sn_new_tensor_4d(ctx, (sn_type)ttype, ne[0], ne[1], ne[2], ne[3]);
    const size_t bpe    = sn_type_size(sn_type(ttype));
    file.read(reinterpret_cast<char*>(tensor->data), sn_nbytes(tensor));
    return tensor;
}

// __STATIC_INLINE__ void save_tensor_to_file(const std::string& file_name, sn_tensor* tensor, const std::string & name) {
//     std::string file_name_ = file_name + ".tensor";
//     std::string name_ = name;
//     std::ofstream file("./" + file_name_, std::ios::binary);
//     file.write(reinterpret_cast<char*>(&tensor->n_dims), sizeof(tensor->n_dims));
//     int len = (int)name_.size();
//     file.write(reinterpret_cast<char*>(&len), sizeof(len));
//     int ttype = (int)tensor->type;
//     file.write(reinterpret_cast<char*>(&ttype), sizeof(ttype));
//     for (int i = 0; i < tensor->n_dims; ++i) {
//         int ne_ = (int) tensor->ne[i];
//         file.write(reinterpret_cast<char*>(&ne_), sizeof(ne_));
//     }
//     file.write(&name_[0], len);
//     char* data = nullptr;
//     file.write((char*)tensor->data, sn_nbytes(tensor));
//     file.close();
// }

uint8_t* sn_tensor_to_sd_image(sn_tensor* input, uint8_t* image_data) {
    int64_t width    = input->ne[0];
    int64_t height   = input->ne[1];
    int64_t channels = input->ne[2];
    SN_ASSERT(input->type == SN_TYPE_F32);
    if (image_data == nullptr) {
        image_data = (uint8_t*)malloc(width * height * channels);
    }
    for (int iy = 0; iy < height; iy++) {
        for (int ix = 0; ix < width; ix++) {
            for (int k = 0; k < channels; k++) {
                float value                                               = sn_ext_tensor_get_f32(input, ix, iy, k);
                *(image_data + iy * width * channels + ix * channels + k) = (uint8_t)(value * 255.0f);
            }
        }
    }
    return image_data;
}

uint8_t* sn_tensor_to_sd_image(sn_tensor* input, int idx, bool video) {
    int64_t width  = input->ne[0];
    int64_t height = input->ne[1];
    int64_t channels;
    if (video) {
        channels = input->ne[3];
    } else {
        channels = input->ne[2];
    }
    SN_ASSERT(channels == 3 && input->type == SN_TYPE_F32);
    uint8_t* image_data = (uint8_t*)malloc(width * height * channels);
    for (int ih = 0; ih < height; ih++) {
        for (int iw = 0; iw < width; iw++) {
            for (int ic = 0; ic < channels; ic++) {
                float value;
                if (video) {
                    value = sn_ext_tensor_get_f32(input, iw, ih, idx, ic);
                } else {
                    value = sn_ext_tensor_get_f32(input, iw, ih, ic, idx);
                }
                *(image_data + ih * width * channels + iw * channels + ic) = (uint8_t)(value * 255.0f);
            }
        }
    }
    return image_data;
}

void sni_image_to_ggml_tensor(sd::Image image,
                             sn_tensor* tensor,
                             bool scale) {
    SN_ASSERT(image.width == tensor->ne[0]);
    SN_ASSERT(image.height == tensor->ne[1]);
    SN_ASSERT(image.channel == tensor->ne[2]);
    SN_ASSERT(1 == tensor->ne[3]);
    SN_ASSERT(tensor->type == SN_TYPE_F32);
    sn_ext_tensor_iter(tensor, [&](sn_tensor* tensor, int64_t i0, int64_t i1, int64_t i2, int64_t i3) {
        float value = sni_image_get_f32(image, i0, i1, i2, scale);
        sn_ext_tensor_set_f32(tensor, value, i0, i1, i2, i3);
    });
}

void sn_ext_tensor_apply_mask(sn_tensor* image_data,
                                sn_tensor* mask,
                                sn_tensor* output,
                                float masked_value) {
    int64_t width    = output->ne[0];
    int64_t height   = output->ne[1];
    int64_t channels = output->ne[2];
    float rescale_mx = 1.f * mask->ne[0] / output->ne[0];
    float rescale_my = 1.f * mask->ne[1] / output->ne[1];
    SN_ASSERT(output->type == SN_TYPE_F32);
    for (int ix = 0; ix < width; ix++) {
        for (int iy = 0; iy < height; iy++) {
            int mx  = (int)(ix * rescale_mx);
            int my  = (int)(iy * rescale_my);
            float m = sn_ext_tensor_get_f32(mask, mx, my);
            m       = round(m);  // inpaint models need binary masks
            sn_ext_tensor_set_f32(mask, m, mx, my);
            for (int k = 0; k < channels; k++) {
                float value = sn_ext_tensor_get_f32(image_data, ix, iy, k);
                value       = (1 - m) * (value - masked_value) + masked_value;
                sn_ext_tensor_set_f32(output, value, ix, iy, k);
            }
        }
    }
}

float sn_ext_tensor_mean(sn_tensor* src) {
    float mean        = 0.0f;
    int64_t nelements = sn_nelements(src);
    float* data       = (float*)src->data;
    for (int i = 0; i < nelements; i++) {
        mean += data[i] / nelements * 1.0f;
    }
    return mean;
}

void sn_ext_tensor_add_inplace(sn_tensor* a, sn_tensor* b) {
    SN_ASSERT(sn_nelements(a) == sn_nelements(b));
    int64_t nelements = sn_nelements(a);
    float* vec_a      = (float*)a->data;
    float* vec_b      = (float*)b->data;
    for (int i = 0; i < nelements; i++) {
        vec_a[i] = vec_a[i] + vec_b[i];
    }
}

void sn_ext_tensor_scale_inplace(sn_tensor* src, float scale) {
    int64_t nelements = sn_nelements(src);
    float* data       = (float*)src->data;
    for (int i = 0; i < nelements; i++) {
        data[i] = data[i] * scale;
    }
}

void sn_ext_tensor_clamp_inplace(sn_tensor* src, float min, float max) {
    int64_t nelements = sn_nelements(src);
    float* data       = (float*)src->data;
    for (int i = 0; i < nelements; i++) {
        float val = data[i];
        data[i]   = val < min ? min : (val > max ? max : val);
    }
}

sn_tensor* sn_ext_tensor_concat(sn_context* ctx,
                                    sn_tensor* a,
                                    sn_tensor* b,
                                    int dim) {
    int64_t ne[SN_MAX_DIMS];
    for (int d = 0; d < SN_MAX_DIMS; ++d) {
        if (d == dim) {
            ne[d] = a->ne[d] + b->ne[d];
            continue;
        }
        SN_ASSERT(a->ne[d] == b->ne[d]);
        ne[d] = a->ne[d];
    }
    sn_tensor* result = sn_new_tensor(ctx, a->type, SN_MAX_DIMS, ne);
    int64_t o[4]        = {0, 0, 0, 0};
    o[dim]              = a->ne[dim];

    float v;
    for (int i3 = 0; i3 < result->ne[3]; i3++) {
        for (int i2 = 0; i2 < result->ne[2]; i2++) {
            for (int i1 = 0; i1 < result->ne[1]; i1++) {
                for (int i0 = 0; i0 < result->ne[0]; i0++) {
                    if (i0 < a->ne[0] && i1 < a->ne[1] && i2 < a->ne[2] && i3 < a->ne[3]) {
                        v = sn_ext_tensor_get_f32(a, i0, i1, i2, i3);
                    } else {
                        v = sn_ext_tensor_get_f32(b, i0 - o[0], i1 - o[1], i2 - o[2], i3 - o[3]);
                    }

                    sn_ext_tensor_set_f32(result, v, i0, i1, i2, i3);
                }
            }
        }
    }
    return result;
}

void scale_to_minus1_1(sn_tensor* src) {
    int64_t nelements = sn_nelements(src);
    float* data       = (float*)src->data;
    for (int i = 0; i < nelements; i++) {
        float val = data[i];
        data[i]   = val * 2.0f - 1.0f;
    }
}

void scale_to_0_1(sn_tensor* src) {
    int64_t nelements = sn_nelements(src);
    float* data       = (float*)src->data;
    for (int i = 0; i < nelements; i++) {
        float val = data[i];
        data[i]   = (val + 1.0f) * 0.5f;
    }
}

sn_tensor* vector_to_ggml_tensor(sn_context* ctx,
                                   const std::vector<float>& vec) {
    sn_tensor* t = sn_new_tensor_1d(ctx, SN_TYPE_F32, vec.size());
    memcpy(t->data, (const void*)vec.data(), sn_nbytes(t));
    return t;
}

sn_tensor* vector_to_ggml_tensor_i32(sn_context* ctx,
                                       const std::vector<int>& vec) {
    sn_tensor* t = sn_new_tensor_1d(ctx, SN_TYPE_I32, vec.size());
    memcpy(t->data, (const void*)vec.data(), sn_nbytes(t));
    return t;
}

std::vector<float> arange(float start, float end, float step) {
    std::vector<float> result;

    for (float value = start; value < end; value += step) {
        result.push_back(value);
    }

    return result;
}

std::vector<float> timestep_embedding(std::vector<float> timesteps,
                                      int dim,
                                      int max_period,
                                      bool flip_sin_to_cos,
                                      float scale) {
    // timesteps: [N,]
    // embedding: [N, dim]
    size_t N = timesteps.size();
    std::vector<float> embedding(N * dim, 0.f);
    int half = dim / 2;
    std::vector<float> freqs(half);
    for (int i = 0; i < half; ++i) {
        freqs[i] = (float)std::exp(-std::log(max_period) * i / half);
    }
    for (int i = 0; i < N; ++i) {
        for (int j = 0; j < half; ++j) {
            float arg = timesteps[i] * freqs[j] * scale;
            if (flip_sin_to_cos) {
                embedding[i * dim + j]        = std::cos(arg);
                embedding[i * dim + j + half] = std::sin(arg);
            } else {
                embedding[i * dim + j]        = std::sin(arg);
                embedding[i * dim + j + half] = std::cos(arg);
            }
        }
    }
    return embedding;
}

void set_timestep_embedding(std::vector<float> timesteps,
                            sn_tensor* embedding,
                            int dim,
                            int max_period) {
    std::vector<float> embedding_vec = timestep_embedding(timesteps, dim, max_period);
    memcpy(((char*)embedding->data), ((char*)embedding_vec.data()), sn_nbytes(embedding));
}

void set_timestep_embedding(std::vector<float> timesteps,
                            sd::Tensor<float>* embedding,
                            int dim,
                            int max_period) {
    SN_ASSERT(embedding != nullptr);
    std::vector<float> embedding_vec = timestep_embedding(timesteps, dim, max_period);
    if (embedding->numel() != static_cast<int64_t>(embedding_vec.size())) {
        embedding->resize({dim, static_cast<int64_t>(timesteps.size())});
    }
    std::copy(embedding_vec.begin(), embedding_vec.end(), embedding->values().begin());
}

sn_tensor* new_timestep_embedding(sn_context* ctx,
                                    std::vector<float> timesteps,
                                    int dim,
                                    int max_period) {
    // timesteps: [N,]
    // embedding: [N, dim]
    std::vector<float> embedding_vec = timestep_embedding(timesteps, dim, max_period);
    sn_tensor* embedding           = sn_new_tensor_2d(ctx, SN_TYPE_F32, dim, timesteps.size());
    if (embedding->data != nullptr) {
        memcpy(((char*)embedding->data), ((char*)embedding_vec.data()), sn_nbytes(embedding));
    } else {
        sn_backend_tensor_set(embedding, embedding_vec.data(), 0, sn_nbytes(embedding));
    }
    return embedding;
}

size_t sn_tensor_num(sn_context* ctx) {
    size_t num = 0;
    for (sn_tensor* t = sn_get_first_tensor(ctx); t != nullptr; t = sn_get_next_tensor(ctx, t)) {
        num++;
    }
    return num;
}
