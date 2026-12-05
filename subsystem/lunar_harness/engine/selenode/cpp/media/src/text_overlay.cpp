#include "text_overlay.h"

#ifdef _WIN32

#include <windows.h>

#include <algorithm>
#include <string>

namespace selenode::media::detail {
namespace {

Status error(StatusCode code, std::string message) {
    return Status::error(code, std::move(message));
}

int clamp_int(int value, int low, int high) {
    return value < low ? low : (value > high ? high : value);
}

std::wstring utf8_to_wide(const std::string& text) {
    if (text.empty()) {
        return std::wstring();
    }
    const int need = MultiByteToWideChar(CP_UTF8, 0, text.data(), static_cast<int>(text.size()),
                                         nullptr, 0);
    if (need <= 0) {
        return std::wstring();
    }
    std::wstring wide(static_cast<size_t>(need), L'\0');
    MultiByteToWideChar(CP_UTF8, 0, text.data(), static_cast<int>(text.size()), wide.data(), need);
    return wide;
}

// 半透明底衬：圆角矩形按 alpha 与原图混合。
void blend_box(Image* image, int left, int top, int right, int bottom, int radius,
               uint8_t alpha) {
    const int width = image->width;
    for (int y = top; y < bottom; ++y) {
        for (int x = left; x < right; ++x) {
            int dx = 0;
            int dy = 0;
            if (x < left + radius) {
                dx = left + radius - x;
            } else if (x >= right - radius) {
                dx = x - (right - radius - 1);
            }
            if (y < top + radius) {
                dy = top + radius - y;
            } else if (y >= bottom - radius) {
                dy = y - (bottom - radius - 1);
            }
            if (dx > 0 && dy > 0 && dx * dx + dy * dy > radius * radius) {
                continue;
            }
            uint8_t* p = &image->pixels[(static_cast<size_t>(y) * width + x) * 3];
            for (int c = 0; c < 3; ++c) {
                p[c] = static_cast<uint8_t>((p[c] * (255 - alpha)) / 255);
            }
        }
    }
}

} // namespace

Status DrawTag(Image* image, const std::string& tag) {
    if (image == nullptr) {
        return error(StatusCode::InvalidArgument, "图像为空");
    }
    if (tag.empty()) {
        return Status::success();
    }
    if (image->channels != 3 || image->width <= 0 || image->height <= 0 ||
        image->pixels.size() != static_cast<size_t>(image->width) * image->height * 3) {
        return error(StatusCode::InvalidArgument, "图像不是有效的 RGB 位图");
    }
    const std::wstring wide = utf8_to_wide(tag);
    if (wide.empty()) {
        return error(StatusCode::InvalidArgument, "句柄文本无法编码");
    }

    const int min_side = std::min(image->width, image->height);
    int font_h = clamp_int(min_side / 18, 12, 96);
    // 按可用宽度回退字号，避免长句柄把标签撑出画面。
    const int len = std::max(1, static_cast<int>(wide.size()));
    const int width_cap = (image->width - 8) * 10 / (7 * len);
    font_h = std::min(font_h, std::max(8, width_cap));

    HDC screen = GetDC(nullptr);
    if (screen == nullptr) {
        return error(StatusCode::Backend, "无法获取屏幕 DC");
    }
    HDC dc = CreateCompatibleDC(screen);
    ReleaseDC(nullptr, screen);
    if (dc == nullptr) {
        return error(StatusCode::Backend, "无法创建内存 DC");
    }

    BITMAPINFO bmi{};
    bmi.bmiHeader.biSize = sizeof(BITMAPINFOHEADER);
    bmi.bmiHeader.biWidth = image->width;
    bmi.bmiHeader.biHeight = -image->height;  // 自上而下
    bmi.bmiHeader.biPlanes = 1;
    bmi.bmiHeader.biBitCount = 32;
    bmi.bmiHeader.biCompression = BI_RGB;
    void* bits = nullptr;
    HBITMAP dib = CreateDIBSection(dc, &bmi, DIB_RGB_COLORS, &bits, nullptr, 0);
    if (dib == nullptr || bits == nullptr) {
        DeleteDC(dc);
        return error(StatusCode::Backend, "无法创建位图缓冲");
    }
    HGDIOBJ old_bitmap = SelectObject(dc, dib);
    auto* bgra = static_cast<uint8_t*>(bits);

    auto copy_to_dib = [&]() {
        for (int y = 0; y < image->height; ++y) {
            const uint8_t* src =
                &image->pixels[static_cast<size_t>(y) * image->width * 3];
            uint8_t* dst = bgra + static_cast<size_t>(y) * image->width * 4;
            for (int x = 0; x < image->width; ++x) {
                dst[0] = src[2];
                dst[1] = src[1];
                dst[2] = src[0];
                dst[3] = 255;
                src += 3;
                dst += 4;
            }
        }
    };

    HFONT font = CreateFontW(-font_h, 0, 0, 0, FW_SEMIBOLD, FALSE, FALSE, FALSE, DEFAULT_CHARSET,
                             OUT_TT_PRECIS, CLIP_DEFAULT_PRECIS, ANTIALIASED_QUALITY,
                             DEFAULT_PITCH | FF_DONTCARE, L"Consolas");
    HGDIOBJ old_font = SelectObject(dc, font);

    SIZE extent{};
    GetTextExtentPoint32W(dc, wide.c_str(), static_cast<int>(wide.size()), &extent);

    const int pad_x = std::max(3, font_h / 2);
    const int pad_y = std::max(2, font_h / 3);
    const int margin = std::max(3, font_h / 2);
    const int text_w = static_cast<int>(extent.cx);
    const int text_h = static_cast<int>(extent.cy);
    const int box_w = std::min(image->width, text_w + pad_x * 2);
    const int box_h = std::min(image->height, text_h + pad_y * 2);
    const int left = std::max(0, image->width - margin - box_w);
    const int top = margin;
    const int right = std::min(image->width, left + box_w);
    const int bottom = std::min(image->height, top + box_h);
    if (right <= left || bottom <= top) {
        SelectObject(dc, old_font);
        DeleteObject(font);
        SelectObject(dc, old_bitmap);
        DeleteObject(dib);
        DeleteDC(dc);
        return error(StatusCode::Backend, "图像过小，无法叠印句柄");
    }

    blend_box(image, left, top, right, bottom, std::max(2, font_h / 3), 150);
    copy_to_dib();

    SetBkMode(dc, TRANSPARENT);
    SetTextColor(dc, RGB(255, 255, 255));
    SetTextAlign(dc, TA_LEFT | TA_TOP);
    const int text_y = top + (bottom - top - text_h) / 2;
    TextOutW(dc, left + pad_x, text_y, wide.c_str(), static_cast<int>(wide.size()));
    GdiFlush();

    for (int y = 0; y < image->height; ++y) {
        const uint8_t* src = bgra + static_cast<size_t>(y) * image->width * 4;
        uint8_t* dst = &image->pixels[static_cast<size_t>(y) * image->width * 3];
        for (int x = 0; x < image->width; ++x) {
            dst[0] = src[2];
            dst[1] = src[1];
            dst[2] = src[0];
            src += 4;
            dst += 3;
        }
    }

    SelectObject(dc, old_font);
    DeleteObject(font);
    SelectObject(dc, old_bitmap);
    DeleteObject(dib);
    DeleteDC(dc);
    return Status::success();
}

} // namespace selenode::media::detail

#else

namespace selenode::media::detail {

Status DrawTag(Image* image, const std::string& tag) {
    (void)image;
    (void)tag;
    return Status::error(StatusCode::Unsupported, "句柄叠印仅支持 Windows");
}

} // namespace selenode::media::detail

#endif
