// windows_path.h —— UTF-8 文件路径在 Windows 上的宽字符打开方式。
//
// models.yaml 与接口参数都是 UTF-8；MSVC 的 fopen / std::ifstream 走 ANSI 代码页，
// 中文路径会直接失败，因此这里统一转成宽字符再打开。
#ifndef SELENODE_ALIGNER_WINDOWS_PATH_H
#define SELENODE_ALIGNER_WINDOWS_PATH_H

#include <fstream>
#include <string>

#if defined(_WIN32)
#include <windows.h>
#endif

namespace selenode_aligner {

#if defined(_WIN32)

inline std::wstring utf8_to_wide(const std::string & text) {
    if (text.empty()) {
        return {};
    }
    const int len = MultiByteToWideChar(CP_UTF8, 0, text.c_str(),
                                        static_cast<int>(text.size()), nullptr, 0);
    std::wstring wide(static_cast<size_t>(len), L'\0');
    MultiByteToWideChar(CP_UTF8, 0, text.c_str(), static_cast<int>(text.size()),
                        wide.data(), len);
    return wide;
}

inline std::ifstream open_binary(const std::string & path) {
    return std::ifstream(utf8_to_wide(path), std::ios::binary);
}

#else

inline std::ifstream open_binary(const std::string & path) {
    return std::ifstream(path, std::ios::binary);
}

#endif

}  // namespace selenode_aligner

#endif  // SELENODE_ALIGNER_WINDOWS_PATH_H
