// 真实类型探测：只看文件头，不信扩展名。
//
// 图片容器（png/apng/gif/webp/jpg）由本文件直接解析头信息；视频/音频容器
// 与其它格式交给 ffprobe（见 ffmpeg.cpp），两者都不做内容解码。
#include "media_support.h"

#include <algorithm>
#include <cctype>
#include <cstring>
#include <string>
#include <vector>

namespace selenode::media::detail {
namespace {

uint16_t le16(const uint8_t* p) {
    return static_cast<uint16_t>(p[0] | (p[1] << 8));
}

uint32_t le24(const uint8_t* p) {
    return static_cast<uint32_t>(p[0]) | (static_cast<uint32_t>(p[1]) << 8) |
           (static_cast<uint32_t>(p[2]) << 16);
}

uint32_t le32(const uint8_t* p) {
    return static_cast<uint32_t>(p[0]) | (static_cast<uint32_t>(p[1]) << 8) |
           (static_cast<uint32_t>(p[2]) << 16) | (static_cast<uint32_t>(p[3]) << 24);
}

uint32_t be32(const uint8_t* p) {
    return (static_cast<uint32_t>(p[0]) << 24) | (static_cast<uint32_t>(p[1]) << 16) |
           (static_cast<uint32_t>(p[2]) << 8) | static_cast<uint32_t>(p[3]);
}

bool png_signature(const std::vector<uint8_t>& head) {
    static const uint8_t sig[8] = {0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A};
    return head.size() >= 8 && std::memcmp(head.data(), sig, 8) == 0;
}

// APNG：png 容器里出现 acTL（帧数）与 fcTL（每帧延时）。
bool probe_apng(const std::vector<uint8_t>& head, ImageProbe* out) {
    out->kind = MediaKind::Image;
    out->container = "png";
    out->codec = "png";
    out->mime = "image/png";
    int frames = 0;
    int64_t duration = 0;
    size_t pos = 8;
    while (pos + 12 <= head.size()) {
        const uint32_t length = be32(&head[pos]);
        const size_t data = pos + 8;
        if (data + length > head.size()) {
            break;
        }
        const char* type = reinterpret_cast<const char*>(&head[pos + 4]);
        if (std::memcmp(type, "IHDR", 4) == 0 && length >= 8) {
            out->width = static_cast<int>(be32(&head[data]));
            out->height = static_cast<int>(be32(&head[data + 4]));
        } else if (std::memcmp(type, "acTL", 4) == 0 && length >= 8) {
            frames = static_cast<int>(be32(&head[data]));
        } else if (std::memcmp(type, "fcTL", 4) == 0 && length >= 26) {
            const uint16_t delay_num = static_cast<uint16_t>((head[data + 20] << 8) | head[data + 21]);
            const uint16_t delay_den = static_cast<uint16_t>((head[data + 22] << 8) | head[data + 23]);
            const uint32_t denominator = delay_den == 0 ? 100u : delay_den;
            duration += static_cast<int64_t>(delay_num) * 1000 / denominator;
        }
        pos = data + length + 4;  // 跳过 CRC
    }
    if (frames > 1) {
        out->kind = MediaKind::Animated;
        out->codec = "apng";
        out->mime = "image/apng";
        out->frames = frames;
        out->duration_ms = duration;
    } else {
        out->frames = 1;
    }
    return out->width > 0 && out->height > 0;
}

void skip_gif_subblocks(const std::vector<uint8_t>& head, size_t* pos) {
    while (*pos < head.size()) {
        const uint8_t size = head[*pos];
        ++*pos;
        if (size == 0) {
            return;
        }
        *pos += size;
    }
}

bool probe_gif(const std::vector<uint8_t>& head, ImageProbe* out) {
    if (head.size() < 13 || std::memcmp(head.data(), "GIF", 3) != 0) {
        return false;
    }
    out->kind = MediaKind::Image;
    out->container = "gif";
    out->codec = "gif";
    out->mime = "image/gif";
    out->frames = 1;
    out->width = le16(&head[6]);
    out->height = le16(&head[8]);
    const uint8_t packed = head[10];
    size_t pos = 13;
    if ((packed & 0x80) != 0) {
        pos += static_cast<size_t>(3) << ((packed & 0x07) + 1);
    }
    int frames = 0;
    int64_t duration = 0;
    int pending_delay_cs = 0;
    while (pos < head.size()) {
        const uint8_t block = head[pos++];
        if (block == 0x3B) {
            break;
        }
        if (block == 0x21) {
            if (pos >= head.size()) {
                break;
            }
            const uint8_t label = head[pos++];
            if (label == 0xF9 && pos + 4 < head.size()) {
                const uint8_t size = head[pos];
                if (size >= 4) {
                    pending_delay_cs = le16(&head[pos + 2]);
                }
            }
            // 所有扩展块都从「子块长度字节」开始跳过，包括图形控制扩展。
            skip_gif_subblocks(head, &pos);
            continue;
        }
        if (block == 0x2C && pos + 9 <= head.size()) {
            ++frames;
            duration += (pending_delay_cs > 0 ? pending_delay_cs : 10) * 10;
            pending_delay_cs = 0;
            const uint8_t local = head[pos + 8];
            pos += 9;
            if ((local & 0x80) != 0) {
                pos += static_cast<size_t>(3) << ((local & 0x07) + 1);
            }
            if (pos < head.size()) {
                ++pos;  // LZW 最小码长
            }
            skip_gif_subblocks(head, &pos);
            continue;
        }
        break;
    }
    if (frames > 1) {
        out->kind = MediaKind::Animated;
        out->frames = frames;
        out->duration_ms = duration;
    }
    return out->width > 0 && out->height > 0;
}

bool probe_webp(const std::vector<uint8_t>& head, ImageProbe* out) {
    if (head.size() < 16 || std::memcmp(head.data(), "RIFF", 4) != 0 ||
        std::memcmp(head.data() + 8, "WEBP", 4) != 0) {
        return false;
    }
    out->kind = MediaKind::Image;
    out->container = "webp";
    out->codec = "webp";
    out->mime = "image/webp";
    out->frames = 1;
    int frames = 0;
    int64_t duration = 0;
    size_t pos = 12;
    while (pos + 8 <= head.size()) {
        const uint32_t size = le32(&head[pos + 4]);
        const size_t data = pos + 8;
        const char* type = reinterpret_cast<const char*>(&head[pos]);
        const size_t available = std::min<size_t>(size, head.size() - data);
        if (std::memcmp(type, "VP8X", 4) == 0 && available >= 10) {
            out->width = static_cast<int>(le24(&head[data + 4])) + 1;
            out->height = static_cast<int>(le24(&head[data + 7])) + 1;
        } else if (std::memcmp(type, "VP8 ", 4) == 0 && available >= 10) {
            if (out->width <= 0 && head[data + 3] == 0x9D && head[data + 4] == 0x01 &&
                head[data + 5] == 0x2A) {
                out->width = static_cast<int>(le16(&head[data + 6]) & 0x3FFF);
                out->height = static_cast<int>(le16(&head[data + 8]) & 0x3FFF);
            }
        } else if (std::memcmp(type, "VP8L", 4) == 0 && available >= 5) {
            if (out->width <= 0 && head[data] == 0x2F) {
                const uint32_t bits = le32(&head[data + 1]);
                out->width = static_cast<int>((bits & 0x3FFF) + 1);
                out->height = static_cast<int>(((bits >> 14) & 0x3FFF) + 1);
            }
        } else if (std::memcmp(type, "ANMF", 4) == 0 && available >= 16) {
            ++frames;
            duration += static_cast<int64_t>(le24(&head[data + 12]));
            if (out->width <= 0) {
                out->width = static_cast<int>(le24(&head[data + 6])) + 1;
                out->height = static_cast<int>(le24(&head[data + 9])) + 1;
            }
        }
        pos = data + size + (size & 1);
    }
    if (frames > 1) {
        out->kind = MediaKind::Animated;
        out->frames = frames;
        out->duration_ms = duration;
    }
    return out->width > 0 && out->height > 0;
}

bool probe_jpeg(const std::vector<uint8_t>& head, ImageProbe* out) {
    if (head.size() < 4 || head[0] != 0xFF || head[1] != 0xD8) {
        return false;
    }
    out->kind = MediaKind::Image;
    out->container = "jpeg";
    out->codec = "mjpeg";
    out->mime = "image/jpeg";
    out->frames = 1;
    size_t pos = 2;
    while (pos + 9 < head.size()) {
        if (head[pos] != 0xFF) {
            ++pos;
            continue;
        }
        const uint8_t marker = head[pos + 1];
        if (marker == 0xD8 || marker == 0x01 || (marker >= 0xD0 && marker <= 0xD7)) {
            pos += 2;
            continue;
        }
        if (marker == 0xDA) {
            break;
        }
        const uint16_t len = static_cast<uint16_t>((head[pos + 2] << 8) | head[pos + 3]);
        if (len < 2) {
            break;
        }
        // SOF0..SOF3 / SOF5..SOF7 / SOF9..SOF11 / SOF13..SOF15
        if (marker >= 0xC0 && marker <= 0xCF && marker != 0xC4 && marker != 0xC8 &&
            marker != 0xCC) {
            out->height = static_cast<int>((head[pos + 5] << 8) | head[pos + 6]);
            out->width = static_cast<int>((head[pos + 7] << 8) | head[pos + 8]);
            break;
        }
        pos += 2 + len;
    }
    return out->width > 0 && out->height > 0;
}

} // namespace

bool ProbeImageHeader(const std::vector<uint8_t>& head, ImageProbe* out) {
    if (out == nullptr || head.empty()) {
        return false;
    }
    if (png_signature(head)) {
        return probe_apng(head, out);
    }
    if (head.size() >= 3 && head[0] == 'G' && head[1] == 'I' && head[2] == 'F') {
        return probe_gif(head, out);
    }
    if (probe_webp(head, out)) {
        return true;
    }
    return probe_jpeg(head, out);
}

std::string MimeFromMagic(const std::vector<uint8_t>& head) {
    if (head.size() >= 4 && std::memcmp(head.data(), "%PDF", 4) == 0) {
        return "application/pdf";
    }
    if (head.size() >= 4 && head[0] == 'P' && head[1] == 'K' && head[2] == 3 && head[3] == 4) {
        return "application/zip";
    }
    if (head.size() >= 4 && head[0] == 0xD0 && head[1] == 0xCF && head[2] == 0x11 &&
        head[3] == 0xE0) {
        return "application/x-ole-storage";
    }
    return std::string();
}

std::string MimeFromExtension(const std::string& ext) {
    if (ext == ".txt" || ext == ".log") return "text/plain";
    if (ext == ".md" || ext == ".markdown") return "text/markdown";
    if (ext == ".json") return "application/json";
    if (ext == ".csv") return "text/csv";
    if (ext == ".html" || ext == ".htm") return "text/html";
    if (ext == ".pdf") return "application/pdf";
    if (ext == ".doc") return "application/msword";
    if (ext == ".docx") return "application/vnd.openxmlformats-officedocument.wordprocessingml.document";
    if (ext == ".xls") return "application/vnd.ms-excel";
    if (ext == ".xlsx") return "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet";
    if (ext == ".ppt") return "application/vnd.ms-powerpoint";
    if (ext == ".pptx") return "application/vnd.openxmlformats-officedocument.presentationml.presentation";
    if (ext == ".zip") return "application/zip";
    if (ext == ".7z") return "application/x-7z-compressed";
    if (ext == ".rar") return "application/vnd.rar";
    if (ext == ".mp4") return "video/mp4";
    if (ext == ".webm") return "video/webm";
    if (ext == ".mp3") return "audio/mpeg";
    if (ext == ".ogg" || ext == ".oga") return "audio/ogg";
    if (ext == ".wav") return "audio/wav";
    if (ext == ".flac") return "audio/flac";
    if (ext == ".png") return "image/png";
    if (ext == ".jpg" || ext == ".jpeg") return "image/jpeg";
    if (ext == ".gif") return "image/gif";
    if (ext == ".webp") return "image/webp";
    if (ext == ".avif") return "image/avif";
    if (ext == ".heic") return "image/heic";
    if (ext == ".tiff" || ext == ".tif") return "image/tiff";
    if (ext == ".bmp") return "image/bmp";
    return "application/octet-stream";
}

} // namespace selenode::media::detail
