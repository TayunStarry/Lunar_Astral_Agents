#ifndef SNI_RESULT_H
#define SNI_RESULT_H

#include <memory>
#include <mutex>
#include <string>
#include <vector>
#include "tensor.h"

#include "selenode_image.h"

namespace sd::dgl {
    class Value;
}

namespace sd::api {
    void append_program_image(sni_result_t& result, const dgl::Value& value, const std::string& source);
    void set_program_video(sni_result_t& result, const dgl::Value& value, const std::string& source);
}

struct sni_result {
    sni_result_kind_t kind = SNI_RESULT_INVALID;
    std::vector<sd::api::TensorRef> images;
    std::vector<std::string> generation_infos;
    sd::api::TensorRef audio_tensor;
    sni_audio_t audio{};
    int fps = 0;
    mutable std::mutex video_mutex;
    mutable sd::api::TensorRef video_tensor;
    mutable sni_video_t video{};
};

#endif  // SNI_RESULT_H
