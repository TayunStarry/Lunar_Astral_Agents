// 图像编解码：base64、PNG/JPEG 编码与 init_image 解码。
//
// stb_image / stb_image_write 的实现只在 media/src/stb_impl.cpp 编译一次，
// 这里仅使用其声明，避免同一进程内出现两份编解码实现。
#include "image_internal.h"

#include <cstdlib>
#include <cstring>

#include "stb_image.h"
#include "stb_image_write.h"

namespace hti {
namespace {

const char kB64Table[] =
    "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/";

int b64_value(char c) {
    if (c >= 'A' && c <= 'Z') return c - 'A';
    if (c >= 'a' && c <= 'z') return c - 'a' + 26;
    if (c >= '0' && c <= '9') return c - '0' + 52;
    if (c == '+') return 62;
    if (c == '/') return 63;
    return -1;
}

void jpeg_sink(void * context, void * data, int size) {
    auto * out = static_cast<std::string *>(context);
    out->append(static_cast<const char *>(data), static_cast<size_t>(size));
}

void png_sink(void * context, void * data, int size) {
    auto * out = static_cast<std::string *>(context);
    out->append(static_cast<const char *>(data), static_cast<size_t>(size));
}

bool encode_jpeg(const uint8_t * pixels, int width, int height, int channels,
                 std::string & out) {
    std::vector<uint8_t> rgb;
    if (channels == 4) {
        // stb 的 JPEG 写入把 4 通道当作 CMYK，这里先去掉 alpha。
        rgb.resize(static_cast<size_t>(width) * height * 3);
        for (size_t i = 0, n = static_cast<size_t>(width) * height; i < n; ++i) {
            rgb[i * 3 + 0] = pixels[i * 4 + 0];
            rgb[i * 3 + 1] = pixels[i * 4 + 1];
            rgb[i * 3 + 2] = pixels[i * 4 + 2];
        }
        pixels   = rgb.data();
        channels = 3;
    }
    if (channels < 1 || channels > 3) {
        return false;
    }
    out.clear();
    return stbi_write_jpg_to_func(jpeg_sink, &out, width, height, channels,
                                  pixels, 92) != 0;
}

} // namespace

std::string base64_encode(const void * data, size_t len) {
    const auto * bytes = static_cast<const uint8_t *>(data);
    std::string out;
    out.reserve((len + 2) / 3 * 4);
    for (size_t i = 0; i < len; i += 3) {
        const uint32_t b0 = bytes[i];
        const uint32_t b1 = (i + 1 < len) ? bytes[i + 1] : 0;
        const uint32_t b2 = (i + 2 < len) ? bytes[i + 2] : 0;
        const uint32_t v  = (b0 << 16) | (b1 << 8) | b2;
        out.push_back(kB64Table[(v >> 18) & 0x3F]);
        out.push_back(kB64Table[(v >> 12) & 0x3F]);
        out.push_back((i + 1 < len) ? kB64Table[(v >> 6) & 0x3F] : '=');
        out.push_back((i + 2 < len) ? kB64Table[v & 0x3F] : '=');
    }
    return out;
}

bool base64_decode(const std::string & in, std::vector<uint8_t> & out) {
    out.clear();
    out.reserve(in.size() / 4 * 3);
    uint32_t acc  = 0;
    int      bits = 0;
    bool     pad  = false;
    for (char c : in) {
        if (c == '\r' || c == '\n' || c == ' ' || c == '\t') {
            continue;
        }
        if (c == '=') {
            pad = true;
            continue;
        }
        if (pad) {
            return false;
        }
        const int v = b64_value(c);
        if (v < 0) {
            return false;
        }
        acc = (acc << 6) | static_cast<uint32_t>(v);
        bits += 6;
        if (bits >= 8) {
            bits -= 8;
            out.push_back(static_cast<uint8_t>((acc >> bits) & 0xFF));
        }
    }
    return true;
}

bool encode_image(const uint8_t * pixels, int width, int height, int channels,
                  const std::string & format, std::string & out) {
    if (pixels == nullptr || width <= 0 || height <= 0) {
        return false;
    }
    if (format.empty() || format == "png") {
        if (channels < 1 || channels > 4) {
            return false;
        }
        out.clear();
        if (stbi_write_png_to_func(png_sink, &out, width, height, channels, pixels,
                                   width * channels) == 0) {
            out.clear();
            return false;
        }
        return true;
    }
    if (format == "jpeg" || format == "jpg") {
        return encode_jpeg(pixels, width, height, channels, out);
    }
    return false;
}

// 解码生成/放大输入：只转换像素布局，不缩放、不叠印。
// 媒体层 LoadFrames 的自动定档与句柄叠印只服务视觉理解，不得进入这条路径。
bool decode_image(const std::vector<uint8_t> & bytes, std::vector<uint8_t> & rgb,
                  int & width, int & height) {
    if (bytes.empty()) {
        return false;
    }
    int w = 0, h = 0, channels = 0;
    unsigned char * pixels = stbi_load_from_memory(bytes.data(),
                                                   static_cast<int>(bytes.size()),
                                                   &w, &h, &channels, 3);
    if (pixels == nullptr || w <= 0 || h <= 0) {
        stbi_image_free(pixels);
        return false;
    }
    rgb.assign(pixels, pixels + static_cast<size_t>(w) * h * 3);
    stbi_image_free(pixels);
    width  = w;
    height = h;
    return true;
}

} // namespace hti
