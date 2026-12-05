// Unicode 基础：码点编解码、类别判定与 GPT-2 字节映射。
//
// 类别表只保留分词预切分需要的 LETTER / NUMBER / WHITESPACE 三组（见 unicode_data.cpp）。
#pragma once

#include <cstddef>
#include <cstdint>
#include <initializer_list>
#include <string>
#include <unordered_set>
#include <utility>
#include <vector>

namespace selenode {

struct CptClass {
    bool letter = false;
    bool number = false;
    bool whitespace = false;
    bool known = false;  // 是否命中任一 Unicode 类别
};

size_t utf8_len(char src);
uint32_t utf8_decode(const std::string& text, size_t& offset);
std::string utf8_encode(uint32_t cpt);
std::vector<uint32_t> utf8_codepoints(const std::string& text);

CptClass classify_cpt(uint32_t cpt);

// GPT-2 字节到 Unicode 码点的映射（0..255 -> 可打印码点）。
std::string byte_to_unicode(uint8_t byte);
// 逆映射：码点 -> 原始字节；不在映射内返回 false。
bool unicode_to_byte(const std::string& utf8_char, uint8_t* out);

namespace detail {

extern const std::initializer_list<std::pair<uint32_t, uint16_t>> kUnicodeRangesFlags;
extern const std::unordered_set<uint32_t> kUnicodeWhitespace;

} // namespace detail

} // namespace selenode
