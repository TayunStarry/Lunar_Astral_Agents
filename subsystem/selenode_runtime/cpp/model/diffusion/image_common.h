// 图像生成与放大共用的请求解析 / 结果编码工具。
#pragma once

#include "image_internal.h"

#include <algorithm>
#include <cctype>
#include <chrono>
#include <string>

#include "json.hpp"

using Clock = std::chrono::steady_clock;

inline std::string sni_error_text() {
    const char * e = sni_get_last_error();
    return (e != nullptr && e[0] != '\0') ? std::string(e) : std::string("未知错误");
}

inline std::string to_lower(std::string s) {
    std::transform(s.begin(), s.end(), s.begin(),
                   [](unsigned char c) { return static_cast<char>(std::tolower(c)); });
    return s;
}

inline bool set_str(sni_opt_t * opt, const char * key, const std::string & value) {
    if (sni_opt_set_string(opt, key, value.c_str()) == SNI_STATUS_OK) {
        return true;
    }
    hti::set_error("参数 %s 无效: %s", key, sni_error_text().c_str());
    return false;
}

inline bool set_int(sni_opt_t * opt, const char * key, int64_t value) {
    if (sni_opt_set_int(opt, key, value) == SNI_STATUS_OK) {
        return true;
    }
    hti::set_error("参数 %s 无效: %s", key, sni_error_text().c_str());
    return false;
}

inline bool set_float(sni_opt_t * opt, const char * key, double value) {
    if (sni_opt_set_float(opt, key, value) == SNI_STATUS_OK) {
        return true;
    }
    hti::set_error("参数 %s 无效: %s", key, sni_error_text().c_str());
    return false;
}

inline bool set_bool(sni_opt_t * opt, const char * key, bool value) {
    if (sni_opt_set_bool(opt, key, value) == SNI_STATUS_OK) {
        return true;
    }
    hti::set_error("参数 %s 无效: %s", key, sni_error_text().c_str());
    return false;
}

inline bool get_str(const nlohmann::json & j, const char * key, std::string & out) {    auto it = j.find(key);
    if (it == j.end() || !it->is_string()) {
        return false;
    }
    out = it->get<std::string>();
    return true;
}

inline bool get_int(const nlohmann::json & j, const char * key, int64_t & out) {
    auto it = j.find(key);
    if (it == j.end()) {
        return false;
    }
    if (it->is_number_integer()) {
        out = it->get<int64_t>();
        return true;
    }
    if (it->is_number_float()) {
        out = static_cast<int64_t>(it->get<double>());
        return true;
    }
    return false;
}

// 把 sd 结果里的图像编码成 base64 并填充输出 JSON。
inline bool collect_images(sni_result_t * result, const std::string & format,
                           nlohmann::json & images, int & out_w, int & out_h) {
    const size_t count = sni_result_get_image_count(result);
    for (size_t i = 0; i < count; ++i) {
        const sni_tensor_t * t = sni_result_get_image(result, i);
        if (t == nullptr) {
            continue;
        }
        const int c  = static_cast<int>(sni_tensor_dim(t, 0));
        const int w  = static_cast<int>(sni_tensor_dim(t, 1));
        const int hh = static_cast<int>(sni_tensor_dim(t, 2));
        const auto * data = static_cast<const uint8_t *>(sni_tensor_data(t));
        if (data == nullptr || w <= 0 || hh <= 0) {
            continue;
        }
        std::string encoded;
        if (!hti::encode_image(data, w, hh, c, format, encoded)) {
            hti::set_error("图像编码失败（format=%s, %dx%d, channels=%d）",
                           format.c_str(), w, hh, c);
            return false;
        }
        images.push_back(hti::base64_encode(encoded.data(), encoded.size()));
        out_w = w;
        out_h = hh;
    }
    return true;
}
