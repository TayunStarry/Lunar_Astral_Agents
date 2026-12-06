#ifndef __SNI_CORE_TENSOR_KERNEL_HPP__
#define __SNI_CORE_TENSOR_KERNEL_HPP__

#include <array>
#include <cstring>
#include <filesystem>
#include <fstream>
#include <stdexcept>
#include <string>
#include <type_traits>

#include "core/tensor.hpp"
#include "selenode_backend.h"
#include "selenode_kernel.h"

namespace sd {

    template <typename T>
    struct GGMLTypeTraits;

    template <>
    struct GGMLTypeTraits<float> {
        static constexpr sn_type type = SN_TYPE_F32;
    };

    template <>
    struct GGMLTypeTraits<sn_fp16_t> {
        static constexpr sn_type type = SN_TYPE_F16;
    };

    template <>
    struct GGMLTypeTraits<int32_t> {
        static constexpr sn_type type = SN_TYPE_I32;
    };

    template <>
    struct GGMLTypeTraits<int64_t> {
        static constexpr sn_type type = SN_TYPE_I64;
    };

    inline std::vector<int64_t> shape_from_ggml(const sn_tensor* tensor) {
        std::vector<int64_t> shape;
        shape.reserve(static_cast<size_t>(sn_n_dims(tensor)));
        for (int i = 0; i < sn_n_dims(tensor); ++i) {
            shape.push_back(tensor->ne[i]);
        }
        return shape;
    }

    template <typename T>
    inline Tensor<T> make_sd_tensor_from_ggml(const sn_tensor* tensor) {
        if (tensor == nullptr) {
            return {};
        }
        if (tensor->type != GGMLTypeTraits<T>::type) {
            SN_ABORT("sn tensor type does not match sd::Tensor type");
        }
        Tensor<T> result(shape_from_ggml(tensor));
        std::vector<uint8_t> strided_data;
        void* destination = result.data();
        if (!sn_is_contiguous(tensor)) {
            strided_data.resize(sn_nbytes(tensor));
            destination = strided_data.data();
        }
        auto buffer = tensor->view_src != nullptr ? tensor->view_src->buffer : tensor->buffer;
        if (buffer != nullptr) {
            sn_backend_tensor_get(tensor, destination, 0, sn_nbytes(tensor));
        } else {
            std::memcpy(destination, tensor->data, sn_nbytes(tensor));
        }
        if (!strided_data.empty()) {
            for (int64_t i = 0; i < result.numel(); ++i) {
                int64_t index = i;
                size_t offset = 0;
                for (int d = 0; d < SN_MAX_DIMS; ++d) {
                    offset += static_cast<size_t>(index % tensor->ne[d]) * tensor->nb[d];
                    index /= tensor->ne[d];
                }
                std::memcpy(result.data() + i, strided_data.data() + offset, sizeof(T));
            }
        }
        return result;
    }

    template <typename T>
    inline sn_tensor* make_sn_tensor(sn_context* ctx, const Tensor<T>& tensor, bool copy_data = true) {
        SN_ASSERT(tensor.dim() > 0 && tensor.dim() <= 5);

        int n_dims = std::min(static_cast<int>(tensor.dim()), SN_MAX_DIMS);

        std::array<int64_t, SN_MAX_DIMS> ne = {1, 1, 1, 1};
        for (int64_t i = 0; i < n_dims; ++i) {
            ne[static_cast<size_t>(i)] = tensor.shape()[static_cast<size_t>(i)];
        }

        if (tensor.dim() == 5) {
            ne[3] *= tensor.shape()[4];
        }

        sn_tensor* result = sn_new_tensor(ctx, GGMLTypeTraits<T>::type, n_dims, ne.data());
        if (copy_data && tensor.numel() > 0) {
            std::memcpy(result->data, tensor.data(), static_cast<size_t>(sn_nbytes(result)));
        }
        return result;
    }

    template <typename T>
    inline Tensor<T> load_tensor_from_file_as_tensor(const std::string& file_path) {
        std::ifstream file(std::filesystem::u8path(file_path), std::ios::binary);
        if (!file.is_open()) {
            throw std::runtime_error("failed to open tensor file: " + file_path);
        }

        int32_t n_dims = 0;
        int32_t length = 0;
        int32_t ttype  = 0;
        file.read(reinterpret_cast<char*>(&n_dims), sizeof(n_dims));
        file.read(reinterpret_cast<char*>(&length), sizeof(length));
        file.read(reinterpret_cast<char*>(&ttype), sizeof(ttype));
        if (!file.good()) {
            throw std::runtime_error("incomplete tensor file header: " + file_path);
        }
        if (static_cast<sn_type>(ttype) != GGMLTypeTraits<T>::type) {
            throw std::invalid_argument("tensor file type does not match requested sd::Tensor type");
        }

        std::vector<int64_t> shape(n_dims, 1);
        for (int i = 0; i < n_dims; ++i) {
            int32_t dim = 1;
            file.read(reinterpret_cast<char*>(&dim), sizeof(dim));
            shape[static_cast<size_t>(i)] = dim;
        }
        std::string name(static_cast<size_t>(length), '\0');
        file.read(name.data(), length);

        shape.resize(static_cast<size_t>(n_dims));
        Tensor<T> tensor(shape);
        file.read(reinterpret_cast<char*>(tensor.data()), static_cast<std::streamsize>(tensor.numel() * sizeof(T)));
        if (!file.good()) {
            throw std::runtime_error("incomplete tensor file data: " + file_path);
        }
        return tensor;
    }

}  // namespace sd

#endif  // __SNI_CORE_TENSOR_KERNEL_HPP__
