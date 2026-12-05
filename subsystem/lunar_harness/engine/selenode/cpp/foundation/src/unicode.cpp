#include "selenode/foundation/unicode.h"

#include <algorithm>

namespace selenode {
namespace {

constexpr uint16_t kFlagNumber = 0x0002;
constexpr uint16_t kFlagLetter = 0x0004;
constexpr uint16_t kFlagWhitespace = 0x0100;

const std::vector<std::string>& byte_to_unicode_table() {
    static const std::vector<std::string> table = [] {
        std::vector<std::string> result(256);
        bool used[256] = {false};
        for (int b = 0x21; b <= 0x7E; ++b) {
            result[static_cast<size_t>(b)] = utf8_encode(static_cast<uint32_t>(b));
            used[b] = true;
        }
        for (int b = 0xA1; b <= 0xAC; ++b) {
            result[static_cast<size_t>(b)] = utf8_encode(static_cast<uint32_t>(b));
            used[b] = true;
        }
        for (int b = 0xAE; b <= 0xFF; ++b) {
            result[static_cast<size_t>(b)] = utf8_encode(static_cast<uint32_t>(b));
            used[b] = true;
        }
        uint32_t next = 256;
        for (int b = 0; b < 256; ++b) {
            if (!used[b]) {
                result[static_cast<size_t>(b)] = utf8_encode(next++);
            }
        }
        return result;
    }();
    return table;
}

} // namespace

size_t utf8_len(char src) {
    static const size_t lookup[16] = {1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 2, 2, 3, 4};
    return lookup[static_cast<uint8_t>(src) >> 4];
}

uint32_t utf8_decode(const std::string& text, size_t& offset) {
    const uint8_t c0 = static_cast<uint8_t>(text[offset]);
    if ((c0 & 0x80) == 0) {
        ++offset;
        return c0;
    }
    const size_t len = utf8_len(text[offset]);
    uint32_t cpt = 0;
    if (len == 2) {
        cpt = static_cast<uint32_t>(c0 & 0x1F) << 6;
        cpt |= static_cast<uint8_t>(text[offset + 1]) & 0x3F;
    } else if (len == 3) {
        cpt = static_cast<uint32_t>(c0 & 0x0F) << 12;
        cpt |= static_cast<uint32_t>(static_cast<uint8_t>(text[offset + 1]) & 0x3F) << 6;
        cpt |= static_cast<uint8_t>(text[offset + 2]) & 0x3F;
    } else if (len == 4) {
        cpt = static_cast<uint32_t>(c0 & 0x07) << 18;
        cpt |= static_cast<uint32_t>(static_cast<uint8_t>(text[offset + 1]) & 0x3F) << 12;
        cpt |= static_cast<uint32_t>(static_cast<uint8_t>(text[offset + 2]) & 0x3F) << 6;
        cpt |= static_cast<uint8_t>(text[offset + 3]) & 0x3F;
    } else {
        ++offset;
        return c0;
    }
    offset += len;
    return cpt;
}

std::string utf8_encode(uint32_t cpt) {
    std::string out;
    if (cpt < 0x80) {
        out += static_cast<char>(cpt);
    } else if (cpt < 0x800) {
        out += static_cast<char>(0xC0 | (cpt >> 6));
        out += static_cast<char>(0x80 | (cpt & 0x3F));
    } else if (cpt < 0x10000) {
        out += static_cast<char>(0xE0 | (cpt >> 12));
        out += static_cast<char>(0x80 | ((cpt >> 6) & 0x3F));
        out += static_cast<char>(0x80 | (cpt & 0x3F));
    } else {
        out += static_cast<char>(0xF0 | (cpt >> 18));
        out += static_cast<char>(0x80 | ((cpt >> 12) & 0x3F));
        out += static_cast<char>(0x80 | ((cpt >> 6) & 0x3F));
        out += static_cast<char>(0x80 | (cpt & 0x3F));
    }
    return out;
}

std::vector<uint32_t> utf8_codepoints(const std::string& text) {
    std::vector<uint32_t> cpts;
    cpts.reserve(text.size());
    size_t offset = 0;
    while (offset < text.size()) {
        cpts.push_back(utf8_decode(text, offset));
    }
    return cpts;
}

CptClass classify_cpt(uint32_t cpt) {
    CptClass cls;
    const auto& ranges = detail::kUnicodeRangesFlags;
    // 区间表每项记录起点，下一项起点即本区间终点。
    auto it = std::upper_bound(ranges.begin(), ranges.end(), cpt,
                               [](uint32_t value, const std::pair<uint32_t, uint16_t>& item) {
                                   return value < item.first;
                               });
    uint16_t flags = 0;
    if (it != ranges.begin()) {
        --it;
        flags = it->second;
    }
    cls.number = (flags & kFlagNumber) != 0;
    cls.letter = (flags & kFlagLetter) != 0;
    cls.known = flags != 0;
    cls.whitespace = detail::kUnicodeWhitespace.count(cpt) != 0 ||
                     (flags & kFlagWhitespace) != 0;
    return cls;
}

std::string byte_to_unicode(uint8_t byte) { return byte_to_unicode_table()[byte]; }

bool unicode_to_byte(const std::string& utf8_char, uint8_t* out) {
    const auto& table = byte_to_unicode_table();
    for (size_t i = 0; i < table.size(); ++i) {
        if (table[i] == utf8_char) {
            *out = static_cast<uint8_t>(i);
            return true;
        }
    }
    return false;
}

} // namespace selenode
