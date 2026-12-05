#include "media_support.h"

#include "text_overlay.h"

#include "stb/stb_image.h"
#include "stb_image_resize.h"

#include <algorithm>
#include <cmath>
#include <cstdint>
#include <cstring>
#include <string>
#include <vector>

namespace selenode::media::detail {
namespace {

// 进程内解码的像素上限（64M 像素 ≈ 256 MiB RGBA）：超过改走 FFmpeg 子进程
// 按目标边长缩放输出，本进程不出现整张原图。
constexpr size_t kMaxDecodePixels = 64ull << 20;

Status error(StatusCode code, std::string message) {
    return Status::error(code, std::move(message));
}

uint16_t read16(const uint8_t* p, bool little) {
    return little ? static_cast<uint16_t>(p[0] | (p[1] << 8))
                  : static_cast<uint16_t>((p[0] << 8) | p[1]);
}

uint32_t read32(const uint8_t* p, bool little) {
    if (little) {
        return static_cast<uint32_t>(p[0]) | (static_cast<uint32_t>(p[1]) << 8) |
               (static_cast<uint32_t>(p[2]) << 16) | (static_cast<uint32_t>(p[3]) << 24);
    }
    return (static_cast<uint32_t>(p[0]) << 24) | (static_cast<uint32_t>(p[1]) << 16) |
           (static_cast<uint32_t>(p[2]) << 8) | static_cast<uint32_t>(p[3]);
}

// 从 JPEG APP1 中读取 EXIF 方向（1~8）；不是 JPEG 或无 EXIF 时返回 1。
int jpeg_orientation(const std::vector<uint8_t>& bytes) {
    if (bytes.size() < 4 || bytes[0] != 0xFF || bytes[1] != 0xD8) {
        return 1;
    }
    size_t pos = 2;
    while (pos + 4 <= bytes.size()) {
        if (bytes[pos] != 0xFF) {
            ++pos;
            continue;
        }
        const uint8_t marker = bytes[pos + 1];
        if (marker == 0x01 || (marker >= 0xD0 && marker <= 0xD8)) {
            pos += 2;
            continue;
        }
        if (marker == 0xDA) {
            break;  // 进入压缩数据，不再有元数据段
        }
        const uint16_t seg_len = static_cast<uint16_t>((bytes[pos + 2] << 8) | bytes[pos + 3]);
        if (seg_len < 2) {
            break;
        }
        const size_t seg_end = pos + 2 + seg_len;
        if (seg_end > bytes.size()) {
            break;
        }
        const size_t body = pos + 4;
        if (marker == 0xE1 && seg_len >= 8 && body + 6 <= seg_end &&
            std::memcmp(&bytes[body], "Exif\0\0", 6) == 0) {
            const uint8_t* tiff = &bytes[body + 6];
            const size_t tiff_len = seg_end - (body + 6);
            if (tiff_len >= 8) {
                bool little = false;
                if (tiff[0] == 'I' && tiff[1] == 'I') {
                    little = true;
                } else if (tiff[0] == 'M' && tiff[1] == 'M') {
                    little = false;
                } else {
                    return 1;
                }
                if (read16(tiff + 2, little) != 42) {
                    return 1;
                }
                const uint32_t ifd = read32(tiff + 4, little);
                if (ifd + 2 > tiff_len) {
                    return 1;
                }
                const uint16_t count = read16(tiff + ifd, little);
                for (uint16_t i = 0; i < count; ++i) {
                    const size_t entry = ifd + 2 + static_cast<size_t>(i) * 12;
                    if (entry + 12 > tiff_len) {
                        break;
                    }
                    if (read16(tiff + entry, little) != 0x0112) {
                        continue;
                    }
                    if (read16(tiff + entry + 2, little) != 3) {
                        return 1;  // 类型必须是 SHORT
                    }
                    if (read32(tiff + entry + 4, little) < 1) {
                        return 1;
                    }
                    const uint16_t value = read16(tiff + entry + 8, little);
                    return value >= 1 && value <= 8 ? value : 1;
                }
                return 1;
            }
        }
        pos = seg_end;
    }
    return 1;
}

// 按 EXIF 方向重排 RGBA 像素。
void apply_orientation(Image* image, int orientation) {
    if (orientation <= 1 || orientation > 8) {
        return;
    }
    const int w = image->width;
    const int h = image->height;
    const bool swap = orientation >= 5;
    const int nw = swap ? h : w;
    const int nh = swap ? w : h;
    std::vector<uint8_t> dst(static_cast<size_t>(nw) * nh * 4);
    for (int y = 0; y < nh; ++y) {
        for (int x = 0; x < nw; ++x) {
            int sx = x;
            int sy = y;
            switch (orientation) {
                case 2: sx = w - 1 - x; break;
                case 3: sx = w - 1 - x; sy = h - 1 - y; break;
                case 4: sy = h - 1 - y; break;
                case 5: sx = y; sy = x; break;
                case 6: sx = y; sy = h - 1 - x; break;
                case 7: sx = w - 1 - y; sy = h - 1 - x; break;
                case 8: sx = w - 1 - y; sy = x; break;
                default: break;
            }
            const uint8_t* src = &image->pixels[(static_cast<size_t>(sy) * w + sx) * 4];
            uint8_t* out = &dst[(static_cast<size_t>(y) * nw + x) * 4];
            out[0] = src[0];
            out[1] = src[1];
            out[2] = src[2];
            out[3] = src[3];
        }
    }
    image->width = nw;
    image->height = nh;
    image->pixels = std::move(dst);
}

uint64_t fnv1a(uint64_t hash, const void* data, size_t size) {
    const auto* bytes = static_cast<const uint8_t*>(data);
    for (size_t i = 0; i < size; ++i) {
        hash ^= bytes[i];
        hash *= 1099511628211ull;
    }
    return hash;
}

} // namespace

Status DecodeImageBytes(const std::vector<uint8_t>& bytes, Image* out, bool* had_alpha) {
    if (out == nullptr) {
        return error(StatusCode::InvalidArgument, "输出指针为空");
    }
    if (bytes.empty()) {
        return error(StatusCode::InvalidArgument, "图片数据为空");
    }
    int width = 0;
    int height = 0;
    int components = 0;
    // 先读头部尺寸：像素过多时不在本进程解码，交由调用方走 FFmpeg 缩放路径。
    if (stbi_info_from_memory(bytes.data(), static_cast<int>(bytes.size()), &width, &height,
                              &components) != 0 &&
        width > 0 && height > 0 &&
        static_cast<size_t>(width) * static_cast<size_t>(height) > kMaxDecodePixels) {
        return error(StatusCode::Decode,
                     "图片像素过多（" + std::to_string(width) + "x" + std::to_string(height) +
                         "），不在进程内解码");
    }
    unsigned char* decoded = stbi_load_from_memory(bytes.data(), static_cast<int>(bytes.size()),
                                                   &width, &height, &components, 4);
    if (decoded == nullptr || width <= 0 || height <= 0) {
        if (decoded != nullptr) {
            stbi_image_free(decoded);
        }
        return error(StatusCode::Decode, "图片解码失败（不支持的格式或数据损坏）");
    }

    Image image;
    image.width = width;
    image.height = height;
    image.channels = 4;
    image.pixels.assign(decoded, decoded + static_cast<size_t>(width) * height * 4);
    stbi_image_free(decoded);

    bool alpha = false;
    for (size_t i = 3; i < image.pixels.size(); i += 4) {
        if (image.pixels[i] != 255) {
            alpha = true;
            break;
        }
    }
    if (had_alpha != nullptr) {
        *had_alpha = alpha;
    }

    apply_orientation(&image, jpeg_orientation(bytes));
    *out = std::move(image);
    return Status::success();
}

Status NormalizeBitmap(Image* image, int max_edge) {
    if (image == nullptr) {
        return error(StatusCode::InvalidArgument, "图像为空");
    }
    if (image->width <= 0 || image->height <= 0) {
        return error(StatusCode::InvalidArgument, "图像尺寸无效");
    }
    if (image->channels != 3 && image->channels != 4) {
        return error(StatusCode::InvalidArgument, "只支持 3/4 通道位图");
    }
    const size_t pixels = static_cast<size_t>(image->width) * image->height;
    if (image->pixels.size() != pixels * static_cast<size_t>(image->channels)) {
        return error(StatusCode::InvalidArgument, "图像数据尺寸与宽高不匹配");
    }

    if (image->channels == 4) {
        std::vector<uint8_t> rgb(pixels * 3);
        for (size_t i = 0; i < pixels; ++i) {
            const uint8_t* src = &image->pixels[i * 4];
            const uint32_t a = src[3];
            uint8_t* dst = &rgb[i * 3];
            for (int c = 0; c < 3; ++c) {
                dst[c] = static_cast<uint8_t>((src[c] * a + 255u * (255u - a)) / 255u);
            }
        }
        image->pixels = std::move(rgb);
        image->channels = 3;
    }

    if (max_edge <= 0) {
        return Status::success();
    }
    const int limit = std::clamp(max_edge, 64, kMaxImageEdge);
    const int longest = std::max(image->width, image->height);
    if (longest <= limit) {
        return Status::success();
    }
    const double scale = static_cast<double>(limit) / longest;
    const int target_w = std::max(1, static_cast<int>(std::lround(image->width * scale)));
    const int target_h = std::max(1, static_cast<int>(std::lround(image->height * scale)));
    std::vector<uint8_t> resized(static_cast<size_t>(target_w) * target_h * 3);
    if (stbir_resize_uint8(image->pixels.data(), image->width, image->height, 0, resized.data(),
                           target_w, target_h, 0, 3) == 0) {
        return error(StatusCode::Backend, "图像缩放失败");
    }
    image->pixels = std::move(resized);
    image->width = target_w;
    image->height = target_h;
    return Status::success();
}

Status StampHandle(Image* image, const std::string& handle) {
    if (handle.empty()) {
        return Status::success();
    }
    return DrawTag(image, handle);
}

uint64_t FingerprintFrames(const std::vector<Image>& frames) {
    if (frames.empty()) {
        return 0;
    }
    uint64_t hash = 1469598103934665603ull;
    const int32_t count = static_cast<int32_t>(frames.size());
    hash = fnv1a(hash, &count, sizeof(count));
    for (const Image& frame : frames) {
        const int32_t head[3] = {frame.width, frame.height, frame.channels};
        hash = fnv1a(hash, head, sizeof(head));
        hash = fnv1a(hash, frame.pixels.data(), frame.pixels.size());
    }
    return hash;
}

} // namespace selenode::media::detail
