#ifndef SNI_OPTIONS_H
#define SNI_OPTIONS_H

#include "api.h"
#include "config.h"
#include "json.hpp"

#include <memory>
#include <string>
#include <vector>

namespace sd::api {
    enum Operation {
        Context  = 1,
        Image    = 2,
        Video    = 4,
        Upscaler = 8,
        Upscale  = 16
    };

    sni_status_t resolve(const sni_opt_t* params, Operation operation, OptConfig& config);
    bool is_set(const sni_opt_t* params, const char* key);
    bool has_prefix(const sni_opt_t* params, const char* prefix);
    std::shared_ptr<sni_opt_t> copy_options(const sni_opt_t* params);
    std::vector<std::string> explicit_keys(const sni_opt_t* params);
    const sni_tensor_t* bound_tensor(const sni_opt_t* params, const char* key);
    std::vector<const sni_tensor_t*> bound_tensors(const sni_opt_t* params, const char* key);
    std::vector<sni_audio_t> bound_audios(const sni_opt_t* params, const char* key);
    std::vector<sni_video_t> bound_videos(const sni_opt_t* params, const char* key);
    nlohmann::json scalar_values(const sni_opt_t* params);
}

#endif  // SNI_OPTIONS_H
