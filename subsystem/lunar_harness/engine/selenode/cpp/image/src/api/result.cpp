#include "result.h"
#include "api.h"

#include <cstdlib>
#include <cstring>
#include <utility>

void sd::free_audio(sd::Audio* audio) {
    if (audio == nullptr) {
        return;
    }
    free(audio->data);
    audio->data = nullptr;
    free(audio);
}

void sd::free_image(sd::Image* image) {
    if (image) {
        free(image->data);
        *image = {};
    }
}

void sni_result_free(sni_result_t* result) {
    delete result;
}

sni_result_kind_t sni_result_get_kind(const sni_result_t* result) {
    sd::api::clear_error();
    if (!result) {
        sd::api::error(SNI_STATUS_INVALID_ARGUMENT, nullptr, "result is required");
        return SNI_RESULT_INVALID;
    }
    return result->kind;
}

size_t sni_result_get_image_count(const sni_result_t* result) {
    if (!sni_result_get_kind(result))
        return 0;
    return result->images.size();
}

const sni_tensor_t* sni_result_get_image(const sni_result_t* result, size_t index) {
    if (index >= sni_result_get_image_count(result)) {
        sd::api::error(result ? SNI_STATUS_OUT_OF_RANGE : SNI_STATUS_INVALID_ARGUMENT, nullptr, "invalid result or image index");
        return nullptr;
    }
    return result->images[index].get();
}

const char* sni_result_get_generation_info(const sni_result_t* result, size_t index) {
    if (!sni_result_get_image(result, index))
        return nullptr;
    return result->generation_infos[result->kind == SNI_RESULT_VIDEO ? 0 : index].c_str();
}

const sni_audio_t* sni_result_get_audio(const sni_result_t* result) {
    if (!sni_result_get_kind(result))
        return nullptr;
    return result->audio.data ? &result->audio : nullptr;
}

int sni_result_get_fps(const sni_result_t* result) {
    if (!sni_result_get_kind(result))
        return 0;
    return result->fps;
}

const sni_video_t* sni_result_get_video(const sni_result_t* result) {
    const sni_video_t* output = nullptr;
    sd::api::call([&] {
        if (!result)
            return sd::api::error(SNI_STATUS_INVALID_ARGUMENT, nullptr, "result is required");
        if (result->kind != SNI_RESULT_VIDEO)
            return sd::api::error(SNI_STATUS_TYPE_MISMATCH, nullptr, "result is not a video");
        std::lock_guard<std::mutex> lock(result->video_mutex);
        if (!result->video_tensor) {
            if (result->images.empty())
                return sd::api::error(SNI_STATUS_INVALID_ARGUMENT, nullptr, "video has no frames");
            const auto& first = *result->images.front().get();
            auto shape        = first.shape();
            shape.push_back(static_cast<int64_t>(result->images.size()));
            for (const auto& frame : result->images)
                if (frame->type != first.type || frame->shape() != first.shape())
                    return sd::api::error(SNI_STATUS_INVALID_ARGUMENT, nullptr, "video frames must have identical shapes and types");
            auto packed       = sd::api::allocate_tensor(first.type, std::move(shape));
            auto* destination = static_cast<uint8_t*>(packed.get()->mutable_data());
            for (const auto& frame : result->images) {
                memcpy(destination, frame->data(), frame->bytes);
                destination += frame->bytes;
            }
            result->video_tensor = std::move(packed);
            result->video        = {result->video_tensor.get(), result->fps, result->audio};
        }
        output = &result->video;
        return SNI_STATUS_OK;
    });
    return output;
}
