// 来源读取：data URI、http(s)、file:// 与本机路径。
//
// 这里只负责把「调用方给的原始引用」变成字节或 ffmpeg 可读取的路径，
// 不做任何类型判断（类型探测在 probe.cpp）。
#include "media_support.h"

#include "httplib/httplib.h"

#include <algorithm>
#include <atomic>
#include <cctype>
#include <cstring>
#include <filesystem>
#include <fstream>
#include <iterator>
#include <string>
#include <vector>

#ifdef _WIN32
#include <windows.h>
#include <winhttp.h>
#endif

namespace selenode::media::detail {
namespace {

constexpr size_t kMaxSourceBytes = 64ull << 20;

Status error(StatusCode code, std::string message) {
    return Status::error(code, std::move(message));
}

bool starts_with_ci(const std::string& text, const char* prefix) {
    const size_t len = std::strlen(prefix);
    if (text.size() < len) {
        return false;
    }
    for (size_t i = 0; i < len; ++i) {
        if (std::tolower(static_cast<unsigned char>(text[i])) !=
            std::tolower(static_cast<unsigned char>(prefix[i]))) {
            return false;
        }
    }
    return true;
}

int hex_value(char ch) {
    if (ch >= '0' && ch <= '9') {
        return ch - '0';
    }
    if (ch >= 'a' && ch <= 'f') {
        return ch - 'a' + 10;
    }
    if (ch >= 'A' && ch <= 'F') {
        return ch - 'A' + 10;
    }
    return -1;
}

std::string percent_decode(const std::string& text) {
    std::string out;
    out.reserve(text.size());
    for (size_t i = 0; i < text.size(); ++i) {
        if (text[i] == '%' && i + 2 < text.size()) {
            const int hi = hex_value(text[i + 1]);
            const int lo = hex_value(text[i + 2]);
            if (hi >= 0 && lo >= 0) {
                out.push_back(static_cast<char>((hi << 4) | lo));
                i += 2;
                continue;
            }
        }
        out.push_back(text[i]);
    }
    return out;
}

bool base64_decode(const std::string& text, std::vector<uint8_t>* out) {
    out->clear();
    out->reserve(text.size() / 4 * 3);
    uint32_t acc = 0;
    int bits = 0;
    for (const char ch : text) {
        int value = -1;
        if (ch >= 'A' && ch <= 'Z') {
            value = ch - 'A';
        } else if (ch >= 'a' && ch <= 'z') {
            value = ch - 'a' + 26;
        } else if (ch >= '0' && ch <= '9') {
            value = ch - '0' + 52;
        } else if (ch == '+' || ch == '-') {
            value = 62;
        } else if (ch == '/' || ch == '_') {
            value = 63;
        } else {
            continue;  // '=' 与空白字符
        }
        acc = (acc << 6) | static_cast<uint32_t>(value);
        bits += 6;
        if (bits >= 8) {
            bits -= 8;
            out->push_back(static_cast<uint8_t>((acc >> bits) & 0xFFu));
        }
    }
    return !out->empty();
}

std::string trimmed(const std::string& source) {
    size_t begin = 0;
    size_t end = source.size();
    while (begin < end && std::isspace(static_cast<unsigned char>(source[begin]))) {
        ++begin;
    }
    while (end > begin && std::isspace(static_cast<unsigned char>(source[end - 1]))) {
        --end;
    }
    return source.substr(begin, end - begin);
}

std::filesystem::path local_path(const std::string& source) {
    if (starts_with_ci(source, "file://")) {
        std::string path = source.substr(7);
        if (path.size() > 2 && path[0] == '/' && path[2] == ':') {
            path = path.substr(1);  // /D:/... -> D:/...
        }
        return std::filesystem::u8path(percent_decode(path));
    }
    return std::filesystem::u8path(percent_decode(source));
}

Status read_file(const std::filesystem::path& path, size_t limit, std::vector<uint8_t>* out,
                 int64_t* total_bytes) {
    std::error_code ec;
    if (!std::filesystem::is_regular_file(path, ec)) {
        return error(StatusCode::Io, "文件不存在: " + path.u8string());
    }
    const auto size = std::filesystem::file_size(path, ec);
    if (ec) {
        return error(StatusCode::Io, "无法读取文件大小: " + path.u8string());
    }
    if (total_bytes != nullptr) {
        *total_bytes = static_cast<int64_t>(size);
    }
    if (limit == 0 || size <= limit) {
        std::ifstream file(path, std::ios::binary);
        if (!file) {
            return error(StatusCode::Io, "无法打开文件: " + path.u8string());
        }
        out->assign(std::istreambuf_iterator<char>(file), std::istreambuf_iterator<char>());
    } else {
        std::ifstream file(path, std::ios::binary);
        if (!file) {
            return error(StatusCode::Io, "无法打开文件: " + path.u8string());
        }
        out->resize(limit);
        file.read(reinterpret_cast<char*>(out->data()), static_cast<std::streamsize>(limit));
        out->resize(static_cast<size_t>(file.gcount()));
    }
    if (out->empty()) {
        return error(StatusCode::Io, "文件为空: " + path.u8string());
    }
    return Status::success();
}

#ifdef _WIN32
// WinHTTP 是系统组件，TLS 由 SChannel 提供；这里不引入任何额外运行时 DLL。
struct WinHttpHandle {
    HINTERNET value = nullptr;
    WinHttpHandle() = default;
    explicit WinHttpHandle(HINTERNET handle) : value(handle) {}
    ~WinHttpHandle() {
        if (value != nullptr) {
            WinHttpCloseHandle(value);
        }
    }
    WinHttpHandle(const WinHttpHandle&) = delete;
    WinHttpHandle& operator=(const WinHttpHandle&) = delete;
    explicit operator bool() const { return value != nullptr; }
};

std::wstring utf8_to_wide(const std::string& text) {
    if (text.empty()) {
        return std::wstring();
    }
    const int size = MultiByteToWideChar(CP_UTF8, 0, text.data(),
                                         static_cast<int>(text.size()), nullptr, 0);
    if (size <= 0) {
        return std::wstring();
    }
    std::wstring out(static_cast<size_t>(size), L'\0');
    MultiByteToWideChar(CP_UTF8, 0, text.data(), static_cast<int>(text.size()), out.data(), size);
    return out;
}

std::string winhttp_error(const char* what) {
    return std::string(what) + " (" + std::to_string(GetLastError()) + ")";
}

Status fetch_https(const std::string& source, size_t limit, std::vector<uint8_t>* out) {
    const std::wstring wide = utf8_to_wide(source);
    if (wide.empty()) {
        return error(StatusCode::InvalidArgument, "HTTPS 地址无效");
    }
    URL_COMPONENTS parts{};
    parts.dwStructSize = sizeof(parts);
    parts.dwSchemeLength = static_cast<DWORD>(-1);
    parts.dwHostNameLength = static_cast<DWORD>(-1);
    parts.dwUrlPathLength = static_cast<DWORD>(-1);
    parts.dwExtraInfoLength = static_cast<DWORD>(-1);
    if (!WinHttpCrackUrl(wide.c_str(), 0, 0, &parts) || parts.lpszHostName == nullptr ||
        parts.dwHostNameLength == 0) {
        return error(StatusCode::InvalidArgument, "HTTPS 地址无效");
    }
    const std::wstring host(parts.lpszHostName, parts.dwHostNameLength);
    std::wstring target(parts.lpszUrlPath != nullptr ? parts.lpszUrlPath : L"",
                        parts.dwUrlPathLength);
    if (parts.lpszExtraInfo != nullptr && parts.dwExtraInfoLength > 0) {
        target.append(parts.lpszExtraInfo, parts.dwExtraInfoLength);
    }
    if (target.empty()) {
        target = L"/";
    }
    const INTERNET_PORT port = parts.nPort != 0 ? parts.nPort : INTERNET_DEFAULT_HTTPS_PORT;

    WinHttpHandle session(WinHttpOpen(L"LunarHarnessMedia/1.0",
                                      WINHTTP_ACCESS_TYPE_DEFAULT_PROXY, WINHTTP_NO_PROXY_NAME,
                                      WINHTTP_NO_PROXY_BYPASS, 0));
    if (!session) {
        return error(StatusCode::Io, winhttp_error("初始化 HTTPS 会话失败"));
    }
    WinHttpSetTimeouts(session.value, 5000, 5000, 30000, 60000);
    WinHttpHandle connection(WinHttpConnect(session.value, host.c_str(), port, 0));
    if (!connection) {
        return error(StatusCode::Io, winhttp_error("连接 HTTPS 主机失败"));
    }
    WinHttpHandle request(WinHttpOpenRequest(connection.value, L"GET", target.c_str(), nullptr,
                                             WINHTTP_NO_REFERER, WINHTTP_DEFAULT_ACCEPT_TYPES,
                                             WINHTTP_FLAG_SECURE));
    if (!request) {
        return error(StatusCode::Io, winhttp_error("创建 HTTPS 请求失败"));
    }
    DWORD redirects = WINHTTP_OPTION_REDIRECT_POLICY_ALWAYS;
    WinHttpSetOption(request.value, WINHTTP_OPTION_REDIRECT_POLICY, &redirects,
                     sizeof(redirects));
    if (limit > 0) {
        const std::wstring range = L"Range: bytes=0-" + std::to_wstring(limit - 1);
        WinHttpAddRequestHeaders(request.value, range.c_str(), static_cast<DWORD>(-1),
                                 WINHTTP_ADDREQ_FLAG_ADD | WINHTTP_ADDREQ_FLAG_REPLACE);
    }
    if (!WinHttpSendRequest(request.value, WINHTTP_NO_ADDITIONAL_HEADERS, 0,
                            WINHTTP_NO_REQUEST_DATA, 0, 0, 0)) {
        return error(StatusCode::Io, winhttp_error("发送 HTTPS 请求失败"));
    }
    if (!WinHttpReceiveResponse(request.value, nullptr)) {
        return error(StatusCode::Io, winhttp_error("接收 HTTPS 响应失败"));
    }
    DWORD status = 0;
    DWORD status_size = sizeof(status);
    if (!WinHttpQueryHeaders(request.value, WINHTTP_QUERY_STATUS_CODE | WINHTTP_QUERY_FLAG_NUMBER,
                             WINHTTP_HEADER_NAME_BY_INDEX, &status, &status_size,
                             WINHTTP_NO_HEADER_INDEX)) {
        return error(StatusCode::Io, winhttp_error("读取 HTTPS 状态码失败"));
    }
    if (status != 200 && status != 206) {
        return error(StatusCode::Io, "读取媒体失败: HTTP " + std::to_string(status));
    }

    const size_t cap = limit > 0 ? limit : kMaxSourceBytes;
    std::vector<uint8_t> data;
    data.reserve(std::min<size_t>(cap, 1ull << 20));
    std::vector<uint8_t> buffer(64 * 1024);
    while (data.size() < cap) {
        const DWORD want =
            static_cast<DWORD>(std::min<size_t>(buffer.size(), cap - data.size()));
        DWORD got = 0;
        if (!WinHttpReadData(request.value, buffer.data(), want, &got)) {
            return error(StatusCode::Io, winhttp_error("读取 HTTPS 媒体失败"));
        }
        if (got == 0) {
            break;
        }
        data.insert(data.end(), buffer.begin(), buffer.begin() + got);
    }
    if (limit == 0 && data.size() == cap) {
        uint8_t extra = 0;
        DWORD got = 0;
        if (WinHttpReadData(request.value, &extra, 1, &got) && got > 0) {
            return error(StatusCode::Io, "媒体超过 64 MB 上限");
        }
    }
    if (data.empty()) {
        return error(StatusCode::Io, "媒体响应为空");
    }
    out->assign(data.begin(), data.end());
    return Status::success();
}
#endif

Status fetch_http(const std::string& source, size_t limit, std::vector<uint8_t>* out) {
    const size_t scheme_end = source.find("://");
    if (scheme_end == std::string::npos) {
        return error(StatusCode::InvalidArgument, "媒体地址缺少协议");
    }
    const std::string scheme = source.substr(0, scheme_end);
    if (starts_with_ci(scheme, "https")) {
#ifdef _WIN32
        return fetch_https(source, limit, out);
#else
        return error(StatusCode::Unsupported, "HTTPS 来源需要 Windows WinHTTP");
#endif
    }
    if (!starts_with_ci(scheme, "http")) {
        return error(StatusCode::Unsupported, "不支持的媒体协议");
    }
    const size_t authority_start = scheme_end + 3;
    size_t path_start = source.find_first_of("/?#", authority_start);
    if (path_start == std::string::npos) {
        path_start = source.size();
    }
    const std::string authority = source.substr(authority_start, path_start - authority_start);
    const std::string path =
        path_start < source.size() && source[path_start] == '/' ? source.substr(path_start) : "/";
    if (authority.empty()) {
        return error(StatusCode::InvalidArgument, "媒体地址缺少主机");
    }

    httplib::Client client("http://" + authority);
    client.set_connection_timeout(5, 0);
    client.set_read_timeout(60, 0);
    client.set_follow_location(true);
    httplib::Headers headers;
    if (limit > 0) {
        headers.emplace("Range", "bytes=0-" + std::to_string(limit - 1));
    }
    const auto response = client.Get(path, headers);
    if (!response) {
        return error(StatusCode::Io, "读取媒体失败: " + httplib::to_string(response.error()));
    }
    if (response->status != 200 && response->status != 206) {
        return error(StatusCode::Io, "读取媒体失败: HTTP " + std::to_string(response->status));
    }
    if (response->body.size() > kMaxSourceBytes && limit == 0) {
        return error(StatusCode::Io, "媒体超过 64 MB 上限");
    }
    out->assign(response->body.begin(), response->body.end());
    if (limit > 0 && out->size() > limit) {
        out->resize(limit);
    }
    if (out->empty()) {
        return error(StatusCode::Io, "媒体响应为空");
    }
    return Status::success();
}

std::string temp_extension(const std::vector<uint8_t>& bytes) {
    if (bytes.size() >= 8 && std::memcmp(bytes.data(), "\x89PNG\r\n\x1a\n", 8) == 0) {
        return ".png";
    }
    if (bytes.size() >= 3 && bytes[0] == 0xFF && bytes[1] == 0xD8 && bytes[2] == 0xFF) {
        return ".jpg";
    }
    if (bytes.size() >= 3 && bytes[0] == 'G' && bytes[1] == 'I' && bytes[2] == 'F') {
        return ".gif";
    }
    if (bytes.size() >= 12 && std::memcmp(bytes.data(), "RIFF", 4) == 0 &&
        std::memcmp(bytes.data() + 8, "WEBP", 4) == 0) {
        return ".webp";
    }
    if (bytes.size() >= 12 && std::memcmp(bytes.data() + 4, "ftyp", 4) == 0) {
        return ".mp4";
    }
    if (bytes.size() >= 4 && bytes[0] == 0x1A && bytes[1] == 0x45 && bytes[2] == 0xDF &&
        bytes[3] == 0xA3) {
        return ".webm";
    }
    if (bytes.size() >= 4 && std::memcmp(bytes.data(), "OggS", 4) == 0) {
        return ".ogg";
    }
    if (bytes.size() >= 4 && (std::memcmp(bytes.data(), "fLaC", 4) == 0)) {
        return ".flac";
    }
    if (bytes.size() >= 12 && std::memcmp(bytes.data(), "RIFF", 4) == 0 &&
        std::memcmp(bytes.data() + 8, "WAVE", 4) == 0) {
        return ".wav";
    }
    if (bytes.size() >= 3 && std::memcmp(bytes.data(), "ID3", 3) == 0) {
        return ".mp3";
    }
    if (bytes.size() >= 2 && bytes[0] == 0xFF && (bytes[1] & 0xE0) == 0xE0) {
        return ".mp3";
    }
    return ".bin";
}

} // namespace

std::filesystem::path temp_path(const std::string& suffix) {
    static std::atomic<uint64_t> sequence{0};
    std::error_code ec;
    std::filesystem::path dir = std::filesystem::temp_directory_path(ec);
    if (ec) {
        dir = std::filesystem::path(".");
    }
#ifdef _WIN32
    const unsigned long pid = GetCurrentProcessId();
#else
    const unsigned long pid = 0;
#endif
    for (;;) {
        const std::string name = "selenode_media_" + std::to_string(pid) + "_" +
                                 std::to_string(sequence.fetch_add(1)) + suffix;
        const std::filesystem::path candidate = dir / name;
        std::error_code exists_ec;
        if (!std::filesystem::exists(candidate, exists_ec) && !exists_ec) {
            return candidate;
        }
    }
}

std::string ExtensionOf(const std::string& source) {
    const size_t query = source.find_first_of("?#");
    const std::string path = query == std::string::npos ? source : source.substr(0, query);
    const size_t slash = path.find_last_of("/\\");
    const size_t dot = path.find_last_of('.');
    if (dot == std::string::npos || (slash != std::string::npos && dot < slash)) {
        return std::string();
    }
    std::string ext = path.substr(dot);
    std::transform(ext.begin(), ext.end(), ext.begin(),
                   [](unsigned char c) { return static_cast<char>(std::tolower(c)); });
    return ext;
}

Status LoadSourceBytes(const std::string& source, std::vector<uint8_t>* out) {
    if (out == nullptr) {
        return error(StatusCode::InvalidArgument, "输出缓冲区为空");
    }
    out->clear();
    const std::string raw = trimmed(source);
    if (raw.empty()) {
        return error(StatusCode::InvalidArgument, "媒体来源为空");
    }
    if (starts_with_ci(raw, "data:")) {
        const size_t comma = raw.find(',');
        if (comma == std::string::npos) {
            return error(StatusCode::InvalidArgument, "data URI 缺少数据段");
        }
        if (raw.substr(0, comma).find(";base64") == std::string::npos) {
            return error(StatusCode::Unsupported, "仅支持 base64 data URI");
        }
        if (!base64_decode(raw.substr(comma + 1), out)) {
            return error(StatusCode::Decode, "data URI 解码失败");
        }
        if (out->size() > kMaxSourceBytes) {
            return error(StatusCode::Io, "媒体超过 64 MB 上限");
        }
        return Status::success();
    }
    if (starts_with_ci(raw, "http://") || starts_with_ci(raw, "https://")) {
        return fetch_http(raw, 0, out);
    }
    if (raw.find("://") != std::string::npos && !starts_with_ci(raw, "file://")) {
        return error(StatusCode::Unsupported, "不支持的媒体来源协议");
    }
    return read_file(local_path(raw), kMaxSourceBytes, out, nullptr);
}

Status ReadSourceHead(const std::string& source, size_t head_size, std::vector<uint8_t>* out,
                      int64_t* total_bytes) {
    if (out == nullptr) {
        return error(StatusCode::InvalidArgument, "输出缓冲区为空");
    }
    out->clear();
    if (total_bytes != nullptr) {
        *total_bytes = 0;
    }
    const std::string raw = trimmed(source);
    if (raw.empty()) {
        return error(StatusCode::InvalidArgument, "媒体来源为空");
    }
    if (starts_with_ci(raw, "data:")) {
        Status st = LoadSourceBytes(raw, out);
        if (st.ok() && total_bytes != nullptr) {
            *total_bytes = static_cast<int64_t>(out->size());
        }
        if (st.ok() && out->size() > head_size) {
            out->resize(head_size);
        }
        return st;
    }
    if (starts_with_ci(raw, "http://") || starts_with_ci(raw, "https://")) {
        Status st = fetch_http(raw, head_size, out);
        if (st.ok() && total_bytes != nullptr) {
            *total_bytes = static_cast<int64_t>(out->size());
        }
        return st;
    }
    if (raw.find("://") != std::string::npos && !starts_with_ci(raw, "file://")) {
        return error(StatusCode::Unsupported, "不支持的媒体来源协议");
    }
    return read_file(local_path(raw), head_size, out, total_bytes);
}

Status MaterializeSource(const std::string& source, std::string* path, bool* temp) {
    if (path == nullptr || temp == nullptr) {
        return error(StatusCode::InvalidArgument, "输出参数为空");
    }
    *temp = false;
    const std::string raw = trimmed(source);
    if (!starts_with_ci(raw, "data:")) {
        // FFmpeg 子进程只接受本机路径或网络 URL：file:// 必须先还原成本机路径，
        // 否则 Windows 上的 ffmpeg 会把 "file:///D:/..." 当作无效协议参数。
        *path = starts_with_ci(raw, "file://") ? local_path(raw).u8string() : raw;
        return Status::success();
    }
    std::vector<uint8_t> bytes;
    Status st = LoadSourceBytes(raw, &bytes);
    if (!st.ok()) {
        return st;
    }
    const std::filesystem::path file = temp_path(temp_extension(bytes));
    std::ofstream out(file, std::ios::binary);
    if (!out) {
        return error(StatusCode::Io, "无法创建临时媒体文件");
    }
    out.write(reinterpret_cast<const char*>(bytes.data()),
              static_cast<std::streamsize>(bytes.size()));
    if (!out) {
        return error(StatusCode::Io, "无法写入临时媒体文件");
    }
    *path = file.u8string();
    *temp = true;
    return Status::success();
}

void ReleaseTempSource(const std::string& path, bool temp) {
    if (!temp) {
        return;
    }
    std::error_code ec;
    std::filesystem::remove(std::filesystem::u8path(path), ec);
}

} // namespace selenode::media::detail
