// crash.cpp 原生崩溃现场落盘。
//
// 进程被 abort()/访问冲突/非法指令杀掉时，Go 侧的控制台日志只存在内存环形缓冲，
// 崩溃后什么都留不下（用户看到的就是「闪退 + 日志为空」）。这里在 ht_init 里挂一个
// 进程级 unhandled exception filter：异常发生时先把 minidump 与一行文本原因写到
// local_data/logs/，再交还系统终止进程。
//
// 只使用 Win32 API，不在处理函数里分配 C++ 对象：崩溃线程的堆状态不可信。
#include "selenode_internal.h"

#ifdef _WIN32

#include <windows.h>
#include <dbghelp.h>

#include <cstdio>
#include <cstring>

#pragma comment(lib, "dbghelp.lib")

namespace {

// 取可执行文件所在目录（安装目录），日志固定落在 <安装目录>\local_data\logs。
void executable_dir(wchar_t * out, size_t cap) {
    out[0] = L'\0';
    wchar_t path[MAX_PATH];
    if (GetModuleFileNameW(nullptr, path, MAX_PATH) == 0) {
        return;
    }
    size_t n = wcslen(path);
    while (n > 0 && path[n - 1] != L'\\' && path[n - 1] != L'/') {
        --n;
    }
    if (n >= cap) {
        n = cap - 1;
    }
    memcpy(out, path, n * sizeof(wchar_t));
    out[n] = L'\0';
}

LONG WINAPI crash_filter(EXCEPTION_POINTERS * info) {
    wchar_t base[MAX_PATH];
    executable_dir(base, MAX_PATH);
    if (base[0] == L'\0') {
        return EXCEPTION_EXECUTE_HANDLER;
    }

    wchar_t dir[MAX_PATH];
    _snwprintf_s(dir, MAX_PATH, _TRUNCATE, L"%s\\local_data\\logs", base);
    CreateDirectoryW(dir, nullptr); // local_data 已由安装包创建；失败也能继续写

    SYSTEMTIME st;
    GetLocalTime(&st);

    const DWORD code = info != nullptr && info->ExceptionRecord != nullptr
                           ? info->ExceptionRecord->ExceptionCode
                           : 0;
    const void * address = info != nullptr && info->ExceptionRecord != nullptr
                               ? info->ExceptionRecord->ExceptionAddress
                               : nullptr;

    // 1) 文本摘要：即使 minidump 写失败，也知道是哪类异常、崩在哪个地址。
    wchar_t txt[MAX_PATH];
    _snwprintf_s(txt, MAX_PATH, _TRUNCATE,
                 L"%s\\native-crash-%04d%02d%02d-%02d%02d%02d.txt",
                 dir, st.wYear, st.wMonth, st.wDay, st.wHour, st.wMinute, st.wSecond);
    HANDLE htxt = CreateFileW(txt, GENERIC_WRITE, FILE_SHARE_READ, nullptr,
                              CREATE_ALWAYS, FILE_ATTRIBUTE_NORMAL, nullptr);
    if (htxt != INVALID_HANDLE_VALUE) {
        char line[256];
        const int n = _snprintf_s(line, sizeof(line), _TRUNCATE,
                                  "exception=0x%08lx address=%p thread=%lu\r\n",
                                  static_cast<unsigned long>(code), address,
                                  static_cast<unsigned long>(GetCurrentThreadId()));
        if (n > 0) {
            DWORD written = 0;
            WriteFile(htxt, line, static_cast<DWORD>(n), &written, nullptr);
        }
        CloseHandle(htxt);
    }

    // 2) minidump：线程栈 + 模块列表，便于事后用 WinDbg / Visual Studio 打开。
    wchar_t dmp[MAX_PATH];
    _snwprintf_s(dmp, MAX_PATH, _TRUNCATE,
                 L"%s\\native-crash-%04d%02d%02d-%02d%02d%02d.dmp",
                 dir, st.wYear, st.wMonth, st.wDay, st.wHour, st.wMinute, st.wSecond);
    HANDLE h = CreateFileW(dmp, GENERIC_WRITE, 0, nullptr,
                           CREATE_ALWAYS, FILE_ATTRIBUTE_NORMAL, nullptr);
    if (h != INVALID_HANDLE_VALUE) {
        MINIDUMP_EXCEPTION_INFORMATION mei{};
        mei.ThreadId = GetCurrentThreadId();
        mei.ExceptionPointers = info;
        mei.ClientPointers = FALSE;
        MiniDumpWriteDump(GetCurrentProcess(), GetCurrentProcessId(), h,
                          static_cast<MINIDUMP_TYPE>(MiniDumpNormal | MiniDumpWithThreadInfo),
                          info != nullptr ? &mei : nullptr, nullptr, nullptr);
        CloseHandle(h);
    }

    return EXCEPTION_EXECUTE_HANDLER;
}

} // namespace

namespace ht {

void install_crash_handler() {
    static bool installed = false;
    if (installed) {
        return;
    }
    installed = true;
    SetUnhandledExceptionFilter(crash_filter);
}

} // namespace ht

#else

namespace ht {
void install_crash_handler() {}
} // namespace ht

#endif
