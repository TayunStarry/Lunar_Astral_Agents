// 参数 JSON 读取的小工具。字段缺失或类型不符时返回 false，由调用方给出错误。
#ifndef HT_JSON_UTIL_H
#define HT_JSON_UTIL_H

#include "llama.h"
#include "nlohmann/json.hpp"

#include <cstdint>
#include <string>

namespace htjson {

inline bool get_object(const nlohmann::json & j, const char * key, nlohmann::json & out) {
    auto it = j.find(key);
    if (it == j.end() || !it->is_object()) {
        return false;
    }
    out = *it;
    return true;
}

inline bool get_string(const nlohmann::json & j, const char * key, std::string & out) {
    auto it = j.find(key);
    if (it == j.end() || !it->is_string()) {
        return false;
    }
    out = it->get<std::string>();
    return true;
}

inline bool get_bool(const nlohmann::json & j, const char * key, bool & out) {
    auto it = j.find(key);
    if (it == j.end() || !it->is_boolean()) {
        return false;
    }
    out = it->get<bool>();
    return true;
}

inline bool get_int(const nlohmann::json & j, const char * key, int32_t & out) {
    auto it = j.find(key);
    if (it == j.end()) {
        return false;
    }
    if (it->is_number_integer()) {
        out = it->get<int32_t>();
        return true;
    }
    if (it->is_number_unsigned()) {
        out = static_cast<int32_t>(it->get<uint64_t>());
        return true;
    }
    if (it->is_number_float()) {
        out = static_cast<int32_t>(it->get<double>());
        return true;
    }
    return false;
}

inline bool get_float(const nlohmann::json & j, const char * key, float & out) {
    auto it = j.find(key);
    if (it == j.end()) {
        return false;
    }
    if (it->is_number()) {
        out = static_cast<float>(it->get<double>());
        return true;
    }
    return false;
}

inline bool get_u32(const nlohmann::json & j, const char * key, uint32_t & out) {
    int32_t v = 0;
    if (!get_int(j, key, v)) {
        return false;
    }
    if (v < 0) {
        out = LLAMA_DEFAULT_SEED;
        return true;
    }
    out = static_cast<uint32_t>(v);
    return true;
}

} // namespace htjson

#endif // HT_JSON_UTIL_H
