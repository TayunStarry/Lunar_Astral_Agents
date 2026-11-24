#pragma once
// speech_util.h: JSON / base64 helpers shared by the TTS native libraries.
//
// Kept header-only so both holistic_thinking_3 (Qwen3-TTS) and
// holistic_thinking_4 (OmniVoice) can use it without a new static target.

#include <nlohmann/json.hpp>

#include <cstdint>
#include <cstdlib>
#include <cstring>
#include <string>
#include <vector>

namespace htspeech {

// dup_string 把 std::string 复制为 malloc 缓冲，交由 ht_free_string 释放。
inline char * dup_string(const std::string & s) {
    auto * out = static_cast<char *>(std::malloc(s.size() + 1));
    if (!out) {
        return nullptr;
    }
    std::memcpy(out, s.data(), s.size());
    out[s.size()] = '\0';
    return out;
}

// base64_encode 标准 base64（带填充），用于把 PCM 传给 Go 侧。
inline std::string base64_encode(const uint8_t * data, size_t len) {
    static const char table[] =
        "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/";
    std::string out;
    out.reserve((len + 2) / 3 * 4);
    size_t i = 0;
    for (; i + 2 < len; i += 3) {
        const uint32_t v = (uint32_t(data[i]) << 16) | (uint32_t(data[i + 1]) << 8) | data[i + 2];
        out.push_back(table[(v >> 18) & 0x3F]);
        out.push_back(table[(v >> 12) & 0x3F]);
        out.push_back(table[(v >> 6) & 0x3F]);
        out.push_back(table[v & 0x3F]);
    }
    if (i < len) {
        uint32_t v = uint32_t(data[i]) << 16;
        const bool two = (i + 1 < len);
        if (two) {
            v |= uint32_t(data[i + 1]) << 8;
        }
        out.push_back(table[(v >> 18) & 0x3F]);
        out.push_back(table[(v >> 12) & 0x3F]);
        out.push_back(two ? table[(v >> 6) & 0x3F] : '=');
        out.push_back('=');
    }
    return out;
}

// base64_decode 忽略空白与 data URI 前缀，非法字符返回空串。
inline std::string base64_decode(const std::string & in) {
    std::string payload = in;
    const auto comma = payload.find(',');
    if (payload.rfind("data:", 0) == 0 && comma != std::string::npos) {
        payload = payload.substr(comma + 1);
    }
    auto value = [](char c) -> int {
        if (c >= 'A' && c <= 'Z') return c - 'A';
        if (c >= 'a' && c <= 'z') return c - 'a' + 26;
        if (c >= '0' && c <= '9') return c - '0' + 52;
        if (c == '+') return 62;
        if (c == '/') return 63;
        return -1;
    };
    std::string out;
    out.reserve(payload.size() * 3 / 4);
    uint32_t buf = 0;
    int bits = 0;
    for (char c : payload) {
        if (c == '=' ) {
            break;
        }
        if (c == ' ' || c == '\n' || c == '\r' || c == '\t') {
            continue;
        }
        const int v = value(c);
        if (v < 0) {
            return {};
        }
        buf = (buf << 6) | uint32_t(v);
        bits += 6;
        if (bits >= 8) {
            bits -= 8;
            out.push_back(char((buf >> bits) & 0xFF));
        }
    }
    return out;
}

// pcm_to_base64 小端 float32 PCM -> base64。
inline std::string pcm_to_base64(const float * samples, size_t n) {
    return base64_encode(reinterpret_cast<const uint8_t *>(samples), n * sizeof(float));
}

// pcm_from_base64 base64 -> 小端 float32 PCM；长度不是 4 的倍数时返回空。
inline std::vector<float> pcm_from_base64(const std::string & b64) {
    const std::string raw = base64_decode(b64);
    if (raw.size() % sizeof(float) != 0) {
        return {};
    }
    std::vector<float> out(raw.size() / sizeof(float));
    if (!out.empty()) {
        std::memcpy(out.data(), raw.data(), raw.size());
    }
    return out;
}

} // namespace htspeech
