#ifndef __SD_API_TENSOR_H__
#define __SD_API_TENSOR_H__

#include <atomic>
#include <cstring>
#include <functional>
#include <memory>
#include <stdexcept>
#include <type_traits>
#include <variant>
#include <vector>
#include "core/tensor.hpp"

#include "core/media.h"
#include "selenode_image.h"

namespace sd::api {
    size_t tensor_byte_size(sni_tensor_type_t type, const std::vector<int64_t>& shape);

    template <typename T>
    constexpr sni_tensor_type_t tensor_dtype() {
        if constexpr (std::is_same_v<T, uint8_t>) {
            return SNI_TENSOR_U8;
        } else if constexpr (std::is_same_v<T, int32_t>) {
            return SNI_TENSOR_I32;
        } else if constexpr (std::is_same_v<T, int64_t>) {
            return SNI_TENSOR_I64;
        } else if constexpr (std::is_same_v<T, float>) {
            return SNI_TENSOR_F32;
        } else {
            static_assert(std::is_same_v<T, double>, "unsupported tensor type");
            return SNI_TENSOR_F64;
        }
    }
}

struct sni_tensor_t {
    using Storage = std::variant<sd::Tensor<uint8_t>, sd::Tensor<int32_t>, sd::Tensor<int64_t>, sd::Tensor<float>, sd::Tensor<double>>;

private:
    const std::vector<int64_t> shape_;

public:
    mutable std::atomic<size_t> references{1};
    const sni_tensor_type_t type;
    const size_t bytes;

private:
    Storage storage_;

public:
    sni_tensor_t(sni_tensor_type_t type, std::vector<int64_t> shape);
    sni_tensor_t(sni_tensor_type_t type, std::vector<int64_t> shape, const void* data, size_t size);

    template <typename T>
    explicit sni_tensor_t(sd::Tensor<T> tensor, bool scalar = false)
        : shape_(scalar ? std::vector<int64_t>{} : tensor.shape()),
          type(sd::api::tensor_dtype<T>()),
          bytes(sd::api::tensor_byte_size(type, shape_)),
          storage_(std::move(tensor)) {
        if (as<T>().numel() != static_cast<int64_t>(bytes / sizeof(T)))
            throw std::invalid_argument("tensor shape and storage size do not match");
    }

    const std::vector<int64_t>& shape() const { return shape_; }

    template <typename T>
    const sd::Tensor<T>& as() const {
        return std::get<sd::Tensor<T>>(storage_);
    }

    const void* data() const {
        return bytes ? std::visit([](const auto& tensor) -> const void* { return tensor.data(); }, storage_) : nullptr;
    }
    void* mutable_data() {
        return bytes ? std::visit([](auto& tensor) -> void* { return tensor.data(); }, storage_) : nullptr;
    }
};

namespace sd::api {
    class TensorRef {
        sni_tensor_t* tensor_ = nullptr;

    public:
        TensorRef() = default;
        explicit TensorRef(const sni_tensor_t* tensor)
            : tensor_(sni_tensor_retain(tensor)) {}
        static TensorRef adopt(sni_tensor_t* tensor) {
            TensorRef result;
            result.tensor_ = tensor;
            return result;
        }
        TensorRef(const TensorRef& other)
            : TensorRef(other.tensor_) {}
        TensorRef(TensorRef&& other) noexcept
            : tensor_(other.tensor_) { other.tensor_ = nullptr; }
        TensorRef& operator=(TensorRef other) noexcept {
            std::swap(tensor_, other.tensor_);
            return *this;
        }
        ~TensorRef() { sni_tensor_free(tensor_); }
        sni_tensor_t* get() const { return tensor_; }
        const sni_tensor_t* operator->() const { return tensor_; }
        explicit operator bool() const { return tensor_ != nullptr; }
    };

    TensorRef own_tensor(sni_tensor_type_t type, std::vector<int64_t> shape, void* data);
    TensorRef allocate_tensor(sni_tensor_type_t type, std::vector<int64_t> shape);
    sd::Image image_view(const sni_tensor_t& tensor);
    sd::Audio audio_view(const sni_audio_t& audio);
    std::vector<sd::Image> video_frames(const sni_tensor_t& tensor);
    void preview_images(const std::function<void(int, int, const sni_tensor_t* const*, bool, void*)>& callback, int step, int count, const sd::Image* images, bool noisy, void* data);
}

#endif  // __SD_API_TENSOR_H__
