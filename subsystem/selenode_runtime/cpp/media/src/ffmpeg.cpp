// FFmpeg CLI 后端：容器探测、图片兜底解码、视频/动图抽帧、音频转 16kHz 单声道。
//
// 只负责「把任意容器/编码变成像素或 PCM」，不持有业务状态，也不决定帧数与边长
// （自动定档在 media.cpp）。抽帧固定一次子进程输出全部目标帧。
#include "media_support.h"

#include "nlohmann/json.hpp"

#ifdef _WIN32
#include <windows.h>
#endif

#include <algorithm>
#include <atomic>
#include <cctype>
#include <cmath>
#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <filesystem>
#include <fstream>
#include <iterator>
#include <string>
#include <system_error>
#include <vector>

namespace selenode::media::detail {
namespace {

// 优先使用 PATH 中的 ffmpeg / ffprobe；找不到时回落到随包分发的
// <selenode_runtime.dll 所在目录>\ffmpeg\{ffmpeg,ffprobe}.exe。
constexpr char kFfmpeg[] = "ffmpeg";
constexpr char kFfprobe[] = "ffprobe";

std::atomic<uint64_t> g_sequence{0};

Status error(StatusCode code, std::string message) {
    return Status::error(code, std::move(message));
}

std::filesystem::path temp_path(const std::string& suffix) {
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
    const std::string name = "selenode_media_" + std::to_string(pid) + "_" +
                             std::to_string(g_sequence.fetch_add(1)) + suffix;
    return dir / name;
}

bool read_file_bytes(const std::filesystem::path& path, std::vector<uint8_t>* out) {
    std::ifstream file(path, std::ios::binary);
    if (!file) {
        return false;
    }
    out->assign(std::istreambuf_iterator<char>(file), std::istreambuf_iterator<char>());
    return !out->empty();
}

#ifdef _WIN32

std::string narrow(const std::wstring& text) {
    if (text.empty()) {
        return std::string();
    }
    const int need = WideCharToMultiByte(CP_UTF8, 0, text.data(), static_cast<int>(text.size()),
                                         nullptr, 0, nullptr, nullptr);
    if (need <= 0) {
        return std::string();
    }
    std::string utf8(static_cast<size_t>(need), '\0');
    WideCharToMultiByte(CP_UTF8, 0, text.data(), static_cast<int>(text.size()), utf8.data(), need,
                        nullptr, nullptr);
    return utf8;
}

std::wstring widen(const std::string& text) {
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

std::string module_directory() {
    HMODULE module = nullptr;
    if (!GetModuleHandleExW(GET_MODULE_HANDLE_EX_FLAG_FROM_ADDRESS |
                                GET_MODULE_HANDLE_EX_FLAG_UNCHANGED_REFCOUNT,
                            reinterpret_cast<LPCWSTR>(&module_directory), &module)) {
        return std::string();
    }
    wchar_t path[MAX_PATH];
    const DWORD length = GetModuleFileNameW(module, path, MAX_PATH);
    if (length == 0 || length >= MAX_PATH) {
        return std::string();
    }
    std::error_code ec;
    const std::filesystem::path dir =
        std::filesystem::path(std::wstring(path, length)).parent_path();
    return dir.u8string();
}

// PATH 优先，其次 <模块目录>\ffmpeg\<name>.exe；两者都没有时保留原名，
// 让 CreateProcess 产生与以前一致的「找不到 ffmpeg」错误。
std::string resolve_tool(const char* name) {
    const std::wstring wide_name = widen(name);
    wchar_t found[MAX_PATH];
    const DWORD length =
        SearchPathW(nullptr, wide_name.c_str(), L".exe", MAX_PATH, found, nullptr);
    if (length > 0 && length < MAX_PATH) {
        return narrow(std::wstring(found, length));
    }
    const std::string dir = module_directory();
    if (!dir.empty()) {
        const std::string candidates[] = {dir + "/ffmpeg/" + name + ".exe",
                                          dir + "/" + name + ".exe"};
        for (const std::string& path : candidates) {
            std::error_code ec;
            if (std::filesystem::is_regular_file(std::filesystem::u8path(path), ec)) {
                return path;
            }
        }
    }
    return std::string(name);
}

std::wstring quote_arg(const std::wstring& arg) {
    if (arg.empty()) {
        return L"\"\"";
    }
    if (arg.find_first_of(L" \t\n\v\"") == std::wstring::npos) {
        return arg;
    }
    std::wstring out = L"\"";
    size_t backslashes = 0;
    for (const wchar_t ch : arg) {
        if (ch == L'\\') {
            ++backslashes;
            continue;
        }
        if (ch == L'"') {
            out.append(backslashes * 2 + 1, L'\\');
            out.push_back(L'"');
            backslashes = 0;
            continue;
        }
        out.append(backslashes, L'\\');
        backslashes = 0;
        out.push_back(ch);
    }
    out.append(backslashes * 2, L'\\');
    out.push_back(L'"');
    return out;
}

// 运行一个子进程；stdout_text 非空时把 stdout+stderr 收集到临时文件。
bool run_process(const std::vector<std::string>& args, std::string* stdout_text,
                 std::string* error_out) {
    if (args.empty()) {
        if (error_out != nullptr) {
            *error_out = "空命令";
        }
        return false;
    }
    std::wstring command;
    for (size_t i = 0; i < args.size(); ++i) {
        if (i != 0) {
            command.push_back(L' ');
        }
        command += quote_arg(widen(args[i]));
    }

    HANDLE capture = INVALID_HANDLE_VALUE;
    HANDLE sink = INVALID_HANDLE_VALUE;
    std::filesystem::path capture_path;
    if (stdout_text != nullptr) {
        capture_path = temp_path(".log");
        capture = CreateFileW(capture_path.wstring().c_str(), GENERIC_READ | GENERIC_WRITE,
                              FILE_SHARE_READ, nullptr, CREATE_ALWAYS,
                              FILE_ATTRIBUTE_TEMPORARY, nullptr);
        if (capture == INVALID_HANDLE_VALUE) {
            if (error_out != nullptr) {
                *error_out = "无法创建输出捕获文件";
            }
            return false;
        }
        SetHandleInformation(capture, HANDLE_FLAG_INHERIT, HANDLE_FLAG_INHERIT);
    } else {
        sink = CreateFileW(L"NUL", GENERIC_WRITE, FILE_SHARE_READ | FILE_SHARE_WRITE, nullptr,
                           OPEN_EXISTING, 0, nullptr);
        if (sink != INVALID_HANDLE_VALUE) {
            SetHandleInformation(sink, HANDLE_FLAG_INHERIT, HANDLE_FLAG_INHERIT);
        }
    }

    STARTUPINFOW startup{};
    startup.cb = sizeof(startup);
    startup.dwFlags = STARTF_USESHOWWINDOW | STARTF_USESTDHANDLES;
    startup.wShowWindow = SW_HIDE;
    startup.hStdInput = GetStdHandle(STD_INPUT_HANDLE);
    startup.hStdOutput =
        capture != INVALID_HANDLE_VALUE
            ? capture
            : (sink != INVALID_HANDLE_VALUE ? sink : GetStdHandle(STD_OUTPUT_HANDLE));
    startup.hStdError = startup.hStdOutput;

    PROCESS_INFORMATION process{};
    std::vector<wchar_t> mutable_command(command.begin(), command.end());
    mutable_command.push_back(L'\0');
    const BOOL started = CreateProcessW(nullptr, mutable_command.data(), nullptr, nullptr, TRUE,
                                        CREATE_NO_WINDOW, nullptr, nullptr, &startup, &process);
    if (!started) {
        const DWORD failure = GetLastError();
        if (capture != INVALID_HANDLE_VALUE) {
            CloseHandle(capture);
        }
        if (sink != INVALID_HANDLE_VALUE) {
            CloseHandle(sink);
        }
        if (error_out != nullptr) {
            if (failure == ERROR_FILE_NOT_FOUND) {
                *error_out = "找不到 " + args[0] + "（PATH 与随包 ffmpeg 目录中都没有该可执行文件）";
            } else {
                *error_out = "无法启动 " + args[0] + "（错误码 " + std::to_string(failure) + "）";
            }
        }
        return false;
    }
    WaitForSingleObject(process.hProcess, INFINITE);
    DWORD code = 1;
    GetExitCodeProcess(process.hProcess, &code);
    CloseHandle(process.hThread);
    CloseHandle(process.hProcess);

    if (capture != INVALID_HANDLE_VALUE) {
        LARGE_INTEGER size{};
        GetFileSizeEx(capture, &size);
        std::string data(static_cast<size_t>(size.QuadPart), '\0');
        SetFilePointer(capture, 0, nullptr, FILE_BEGIN);
        DWORD read = 0;
        if (!data.empty()) {
            ReadFile(capture, data.data(), static_cast<DWORD>(data.size()), &read, nullptr);
        }
        data.resize(read);
        CloseHandle(capture);
        std::error_code ec;
        std::filesystem::remove(capture_path, ec);
        if (stdout_text != nullptr) {
            *stdout_text = std::move(data);
        }
    }
    if (sink != INVALID_HANDLE_VALUE) {
        CloseHandle(sink);
    }
    if (code != 0) {
        if (error_out != nullptr) {
            *error_out = "FFmpeg 退出码 " + std::to_string(code);
        }
        return false;
    }
    return true;
}

#else

bool run_process(const std::vector<std::string>&, std::string*, std::string* error_out) {
    if (error_out != nullptr) {
        *error_out = "FFmpeg 后端仅支持 Windows";
    }
    return false;
}

#endif

double parse_rate(const std::string& text) {
    const size_t slash = text.find('/');
    if (slash == std::string::npos) {
        return std::atof(text.c_str());
    }
    const double num = std::atof(text.substr(0, slash).c_str());
    const double den = std::atof(text.substr(slash + 1).c_str());
    return den > 0.0 ? num / den : 0.0;
}

// ffprobe 的数值字段可能是数字或字符串，统一取值。
double json_double(const nlohmann::json& object, const char* key) {
    const auto it = object.find(key);
    if (it == object.end()) {
        return 0.0;
    }
    if (it->is_number()) {
        return it->get<double>();
    }
    if (it->is_string()) {
        return std::atof(it->get<std::string>().c_str());
    }
    return 0.0;
}

int json_int(const nlohmann::json& object, const char* key) {
    return static_cast<int>(json_double(object, key));
}

std::string json_string(const nlohmann::json& object, const char* key) {
    const auto it = object.find(key);
    if (it == object.end()) {
        return std::string();
    }
    if (it->is_string()) {
        return it->get<std::string>();
    }
    if (it->is_number()) {
        return std::to_string(it->get<long long>());
    }
    return std::string();
}

std::string scale_filter(int edge) {
    char filter[160];
    std::snprintf(filter, sizeof(filter),
                  "scale='min(iw,%d)':'min(ih,%d)':force_original_aspect_ratio=decrease", edge,
                  edge);
    return filter;
}

// 秒 → ffmpeg 接受的时长文本（毫秒精度足够）。
std::string seconds_text(double value) {
    char buf[32];
    std::snprintf(buf, sizeof(buf), "%.3f", value < 0.0 ? 0.0 : value);
    return std::string(buf);
}

} // namespace

Status ProbeContainer(const std::string& path, ContainerProbe* out) {
    if (out == nullptr) {
        return error(StatusCode::InvalidArgument, "输出指针为空");
    }
    std::string output;
    std::string err;
    const std::vector<std::string> args = {
        resolve_tool(kFfprobe), "-v", "error",
        "-show_entries",
        "format=format_name,duration,size:stream=codec_type,codec_name,width,height,nb_frames,"
        "avg_frame_rate,duration",
        "-of", "json", path};
    if (!run_process(args, &output, &err)) {
        return error(StatusCode::Decode, "FFprobe 探测失败: " + err);
    }
    nlohmann::json doc;
    try {
        doc = nlohmann::json::parse(output);
    } catch (const std::exception& e) {
        return error(StatusCode::Decode, std::string("FFprobe 输出解析失败: ") + e.what());
    }
    const auto format = doc.find("format");
    if (format != doc.end() && format->is_object()) {
        out->format = json_string(*format, "format_name");
        out->duration_ms = static_cast<int64_t>(std::llround(json_double(*format, "duration") *
                                                             1000.0));
        out->bytes = static_cast<int64_t>(json_double(*format, "size"));
    }
    const auto streams = doc.find("streams");
    if (streams != doc.end() && streams->is_array()) {
        const nlohmann::json* chosen = nullptr;
        for (const auto& stream : *streams) {
            if (!stream.is_object()) {
                continue;
            }
            const std::string type = json_string(stream, "codec_type");
            if (type == "video") {
                chosen = &stream;
                break;
            }
            if (chosen == nullptr && type == "audio") {
                chosen = &stream;
            }
        }
        if (chosen != nullptr) {
            out->stream_type = json_string(*chosen, "codec_type");
            out->codec = json_string(*chosen, "codec_name");
            out->width = json_int(*chosen, "width");
            out->height = json_int(*chosen, "height");
            out->nb_frames = json_int(*chosen, "nb_frames");
            out->fps = parse_rate(json_string(*chosen, "avg_frame_rate"));
            if (out->duration_ms <= 0) {
                out->duration_ms = static_cast<int64_t>(
                    std::llround(json_double(*chosen, "duration") * 1000.0));
            }
        }
    }
    return Status::success();
}

Status DecodeImageWithFfmpeg(const std::string& path, int max_edge, Image* out) {
    if (out == nullptr) {
        return error(StatusCode::InvalidArgument, "输出指针为空");
    }
    const std::filesystem::path png = temp_path(".png");
    std::vector<std::string> args = {resolve_tool(kFfmpeg), "-y", "-v", "error", "-i", path};
    if (max_edge > 0) {
        args.insert(args.end(), {"-vf", scale_filter(std::min(max_edge, kMaxImageEdge))});
    }
    args.insert(args.end(), {"-frames:v", "1", "-f", "image2", "-c:v", "png", png.u8string()});
    std::string err;
    const bool ok = run_process(args, nullptr, &err);
    std::vector<uint8_t> data;
    if (ok) {
        read_file_bytes(png, &data);
    }
    std::error_code ec;
    std::filesystem::remove(png, ec);
    if (!ok || data.empty()) {
        return error(StatusCode::Decode, "FFmpeg 图片解码失败: " + err);
    }
    bool alpha = false;
    Status st = DecodeImageBytes(data, out, &alpha);
    if (!st.ok()) {
        return error(StatusCode::Decode, "FFmpeg 输出解码失败: " + st.message);
    }
    return Status::success();
}

Status ExtractFrames(const std::string& path, double start, double end, const FramePlan& plan,
                     const std::string& handle, std::vector<Image>* frames) {
    if (frames == nullptr) {
        return error(StatusCode::InvalidArgument, "输出指针为空");
    }
    frames->clear();
    if (plan.count <= 0) {
        return error(StatusCode::InvalidArgument, "抽帧数量必须为正");
    }
    const int edge = std::clamp(plan.edge > 0 ? plan.edge : 768, 64, kMaxFrameEdge);
    const std::filesystem::path dir = temp_path("_frames");
    std::error_code ec;
    std::filesystem::create_directories(dir, ec);
    if (ec) {
        return error(StatusCode::Io, "无法创建视频抽帧目录");
    }

    std::string filter;
    if (plan.fps > 0.0) {
        char part[64];
        std::snprintf(part, sizeof(part), "fps=%.6f,", plan.fps);
        filter = part;
    } else if (plan.step > 1) {
        char part[64];
        std::snprintf(part, sizeof(part), "select=not(mod(n\\,%d)),", plan.step);
        filter = part;
    }
    filter += scale_filter(edge);

    if (std::getenv("HT_DEBUG_MEDIA") != nullptr) {
        std::fprintf(stderr, "[media] frames count=%d edge=%d fps=%.3f step=%d range=[%.2f,%.2f]\n",
                     plan.count, edge, plan.fps, plan.step, start,
                     end > start ? end : 0.0);
    }
    const std::string pattern = (dir / "f_%03d.png").u8string();
    std::vector<std::string> args = {resolve_tool(kFfmpeg), "-y", "-v", "error"};
    if (start > 0.0) {
        args.push_back("-ss");
        args.push_back(std::to_string(start));
    }
    args.push_back("-i");
    args.push_back(path);
    if (end > start + 0.01) {
        args.push_back("-t");
        args.push_back(std::to_string(end - start));
    }
    args.insert(args.end(), {"-vf", filter, "-frames:v", std::to_string(plan.count),
                             "-start_number", "1", pattern});
    std::string err;
    const bool ok = run_process(args, nullptr, &err);

    for (int i = 1; i <= plan.count; ++i) {
        char name[32];
        std::snprintf(name, sizeof(name), "f_%03d.png", i);
        std::vector<uint8_t> png;
        if (!read_file_bytes(dir / name, &png)) {
            break;
        }
        Image image;
        Status st = DecodeImageBytes(png, &image, nullptr);
        if (!st.ok()) {
            continue;
        }
        st = NormalizeBitmap(&image, edge);
        if (!st.ok()) {
            continue;
        }
        if (!handle.empty()) {
            StampHandle(&image, handle);
        }
        frames->push_back(std::move(image));
    }
    std::filesystem::remove_all(dir, ec);

    if (frames->empty()) {
        return error(StatusCode::Decode, "视频抽帧失败: " + err);
    }
    return Status::success();
}

Status TranscodeAudio16k(const std::string& path, std::vector<uint8_t>* wav) {
    return TranscodeAudio16k(path, 0.0, 0.0, wav);
}

Status TranscodeAudio16k(const std::string& path, double start, double end,
                         std::vector<uint8_t>* wav) {
    if (wav == nullptr) {
        return error(StatusCode::InvalidArgument, "输出缓冲区为空");
    }
    wav->clear();
    const std::filesystem::path output = temp_path(".wav");
    std::vector<std::string> args = {resolve_tool(kFfmpeg), "-y", "-v", "error", "-i", path};
    // -ss / -t 放在 -i 之后：按解码时间精确切窗（放在 -i 之前会吸附到关键帧）。
    if (end > start) {
        args.insert(args.end(), {"-ss", seconds_text(start), "-t", seconds_text(end - start)});
    }
    args.insert(args.end(), {"-vn", "-ac", "1", "-ar", "16000", "-c:a", "pcm_s16le",
                             output.u8string()});
    std::string err;
    const bool ok = run_process(args, nullptr, &err);
    if (ok) {
        read_file_bytes(output, wav);
    }
    std::error_code ec;
    std::filesystem::remove(output, ec);
    if (!ok || wav->empty()) {
        return error(StatusCode::Decode, "音频转码失败: " + err);
    }
    return Status::success();
}

} // namespace selenode::media::detail
