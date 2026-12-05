// 运行期按需加载动态库。
//
// 后端 DLL 与驱动侧库（如 NVML）都不进导入表：找不到时静默降级，不影响
// 其余后端初始化。这里只提供句柄生命周期与符号解析，不做任何路径推断。
#pragma once

#if defined(_WIN32)
#ifndef _WIN32_WINNT
#define _WIN32_WINNT 0x0A00
#endif
#ifndef WIN32_LEAN_AND_MEAN
#define WIN32_LEAN_AND_MEAN
#endif
#ifndef NOMINMAX
#define NOMINMAX
#endif
#include <windows.h>

#include <cstdio>
#include <filesystem>
#include <memory>
#include <string>
#include <type_traits>

namespace fs = std::filesystem;

struct dl_handle_deleter {
    void operator()(std::remove_pointer_t<HMODULE> * handle) const {
        if (handle != nullptr) {
            FreeLibrary(handle);
        }
    }
};

using dl_handle_ptr = std::unique_ptr<std::remove_pointer_t<HMODULE>, dl_handle_deleter>;

inline dl_handle_ptr dl_load_library(const fs::path & path) {
    return dl_handle_ptr { LoadLibraryW(path.wstring().c_str()) };
}

inline void * dl_get_sym(HMODULE handle, const char * name) {
    return reinterpret_cast<void *>(GetProcAddress(handle, name));
}

inline const char * dl_error() {
    static thread_local char buffer[512] = {};
    const DWORD code = GetLastError();
    buffer[0]        = '\0';
    if (code != 0) {
        FormatMessageA(FORMAT_MESSAGE_FROM_SYSTEM | FORMAT_MESSAGE_IGNORE_INSERTS,
                       nullptr, code, MAKELANGID(LANG_NEUTRAL, SUBLANG_DEFAULT), buffer,
                       static_cast<DWORD>(sizeof(buffer)), nullptr);
    }
    if (buffer[0] == '\0') {
        std::snprintf(buffer, sizeof(buffer), "error %lu", static_cast<unsigned long>(code));
    }
    return buffer;
}

#else
#include <dlfcn.h>

#include <filesystem>
#include <memory>
#include <string>

namespace fs = std::filesystem;

struct dl_handle_deleter {
    void operator()(void * handle) const {
        if (handle != nullptr) {
            dlclose(handle);
        }
    }
};

using dl_handle_ptr = std::unique_ptr<void, dl_handle_deleter>;

inline dl_handle_ptr dl_load_library(const fs::path & path) {
    return dl_handle_ptr { dlopen(path.c_str(), RTLD_NOW | RTLD_LOCAL) };
}

inline void * dl_get_sym(void * handle, const char * name) {
    return dlsym(handle, name);
}

inline const char * dl_error() {
    const char * message = dlerror();
    return message != nullptr ? message : "unknown error";
}

#endif
