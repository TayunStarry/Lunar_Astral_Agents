// 媒体层离线验收：真实类型探测、统一加载入口、自动定档、句柄叠印、
// 内容指纹与 11 种格式覆盖（png/jpg/webp/gif/apng/mp4/webm/mp3/ogg/wav/flac）。
//
// 默认不依赖模型与外部网络；HTTP 用例只连本进程启动的 127.0.0.1 服务。
// HTTPS 用例为手动验收：设置 SELENODE_MEDIA_HTTPS_IMAGE / _VIDEO / _AUDIO / _ANIM 后联网。
#include "media/media.h"

#include "httplib/httplib.h"

#include <algorithm>
#include <cstdint>
#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <filesystem>
#include <fstream>
#include <iostream>
#include <iterator>
#include <string>
#include <thread>
#include <vector>

#ifdef _WIN32
#include <windows.h>
#endif

namespace {

int g_failures = 0;

void check(bool condition, const std::string& name, const std::string& detail = "") {
    if (condition) {
        std::cout << "PASS " << name << "\n";
        return;
    }
    ++g_failures;
    std::cout << "FAIL " << name;
    if (!detail.empty()) {
        std::cout << " | " << detail;
    }
    std::cout << "\n";
}

std::string base64_encode(const std::vector<uint8_t>& data) {
    static const char table[] =
        "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/";
    std::string out;
    out.reserve((data.size() + 2) / 3 * 4);
    size_t i = 0;
    while (i + 3 <= data.size()) {
        const uint32_t v = (static_cast<uint32_t>(data[i]) << 16) |
                           (static_cast<uint32_t>(data[i + 1]) << 8) | data[i + 2];
        out.push_back(table[(v >> 18) & 0x3F]);
        out.push_back(table[(v >> 12) & 0x3F]);
        out.push_back(table[(v >> 6) & 0x3F]);
        out.push_back(table[v & 0x3F]);
        i += 3;
    }
    const size_t rest = data.size() - i;
    if (rest == 1) {
        const uint32_t v = static_cast<uint32_t>(data[i]) << 16;
        out.push_back(table[(v >> 18) & 0x3F]);
        out.push_back(table[(v >> 12) & 0x3F]);
        out.append("==");
    } else if (rest == 2) {
        const uint32_t v =
            (static_cast<uint32_t>(data[i]) << 16) | (static_cast<uint32_t>(data[i + 1]) << 8);
        out.push_back(table[(v >> 18) & 0x3F]);
        out.push_back(table[(v >> 12) & 0x3F]);
        out.push_back(table[(v >> 6) & 0x3F]);
        out.push_back('=');
    }
    return out;
}

std::string shell_arg(const std::string& text) {
    if (text.find_first_of(" \t") == std::string::npos) {
        return text;
    }
    return "\"" + text + "\"";
}

std::string file_url(const std::filesystem::path& path) {
    std::string text = path.u8string();
    std::replace(text.begin(), text.end(), '\\', '/');
    if (!text.empty() && text[0] == '/') {
        return "file://" + text;
    }
    return "file:///" + text;
}

std::vector<uint8_t> read_bytes(const std::filesystem::path& path) {
    std::ifstream file(path, std::ios::binary);
    return std::vector<uint8_t>(std::istreambuf_iterator<char>(file),
                                std::istreambuf_iterator<char>());
}

bool run_ffmpeg(const std::string& command) {
    return std::system(command.c_str()) == 0;
}

std::string source_arg(const std::filesystem::path& path) {
    return shell_arg(path.u8string());
}

bool is_wav16k_mono(const std::vector<uint8_t>& wav) {
    if (wav.size() < 44 || std::memcmp(wav.data(), "RIFF", 4) != 0 ||
        std::memcmp(wav.data() + 8, "WAVE", 4) != 0) {
        return false;
    }
    const uint16_t channels =
        static_cast<uint16_t>(wav[22] | (static_cast<uint16_t>(wav[23]) << 8));
    const uint32_t rate = static_cast<uint32_t>(wav[24]) |
                          (static_cast<uint32_t>(wav[25]) << 8) |
                          (static_cast<uint32_t>(wav[26]) << 16) |
                          (static_cast<uint32_t>(wav[27]) << 24);
    return channels == 1 && rate == 16000;
}

bool same_pixels(const selenode::media::MediaFrames& a, const selenode::media::MediaFrames& b) {
    if (a.frames.size() != b.frames.size()) {
        return false;
    }
    for (size_t i = 0; i < a.frames.size(); ++i) {
        if (a.frames[i].width != b.frames[i].width ||
            a.frames[i].height != b.frames[i].height ||
            a.frames[i].pixels != b.frames[i].pixels) {
            return false;
        }
    }
    return true;
}

int longest_edge(const selenode::media::MediaFrames& frames) {
    int edge = 0;
    for (const auto& frame : frames.frames) {
        edge = std::max(edge, std::max(frame.width, frame.height));
    }
    return edge;
}

// 手动 HTTPS 验收：设置 SELENODE_MEDIA_HTTPS_IMAGE / _VIDEO / _AUDIO / _ANIM 后运行。
// 只依赖远端 URL，不使用本地测试夹具，因此可在只有随包 ffmpeg 的 PATH 下单独跑。
void check_https_sources() {
    using namespace selenode::media;
    const auto https_case = [](const char* env, bool audio) {
        const char* url = std::getenv(env);
        if (url == nullptr || *url == '\0') {
            return;
        }
        const std::string label = std::string("HTTPS 来源 ") + env;
        MediaInfo info;
        const Status probe = ProbeMedia(url, &info);
        check(probe.ok(), label + " 探测", probe.message);
        if (!probe.ok()) {
            return;
        }
        if (audio) {
            MediaAudio media_audio;
            const Status load = LoadAudio(url, &media_audio);
            check(load.ok() && !media_audio.wav.empty(), label + " 音频解码", load.message);
        } else {
            MediaRequest request;
            request.source = url;
            MediaFrames frames;
            const Status load = LoadFrames(request, &frames);
            check(load.ok() && !frames.frames.empty(), label + " 抽帧", load.message);
        }
    };
    https_case("SELENODE_MEDIA_HTTPS_IMAGE", false);
    https_case("SELENODE_MEDIA_HTTPS_VIDEO", false);
    https_case("SELENODE_MEDIA_HTTPS_AUDIO", true);
    if (const char* anim = std::getenv("SELENODE_MEDIA_HTTPS_ANIM");
        anim != nullptr && *anim != '\0') {
        MediaInfo info;
        const Status probe = ProbeMedia(anim, &info);
        MediaRequest request;
        request.source = anim;
        MediaFrames frames;
        const Status load = LoadFrames(request, &frames);
        check(probe.ok() && info.kind == MediaKind::Animated && load.ok() &&
                  frames.frames.size() > 1,
              "HTTPS 来源 动态 WebP", probe.message + load.message);
    }
}

} // namespace

int main() {
    using namespace selenode::media;

    if (std::getenv("SELENODE_MEDIA_HTTPS_ONLY") != nullptr) {
        check_https_sources();
        if (g_failures != 0) {
            std::cout << g_failures << " https failure(s)\n";
            return 1;
        }
        std::cout << "all https checks passed\n";
        return 0;
    }

    const std::filesystem::path dir =
        std::filesystem::temp_directory_path() / "selenode_media_check";
    std::error_code ec;
    std::filesystem::remove_all(dir, ec);
    std::filesystem::create_directories(dir, ec);
    if (ec) {
        std::cout << "FAIL 创建临时目录\n";
        return 1;
    }

    const auto ff = [&](const std::string& name) { return source_arg(dir / name); };

    // ---------------- 生成 11 种格式的样本 ----------------
    check(run_ffmpeg("ffmpeg -y -v error -f lavfi -i testsrc=size=2000x1000 -frames:v 1 " +
                     ff("sample.png")),
          "ffmpeg 生成 PNG");
    check(run_ffmpeg("ffmpeg -y -v error -f lavfi -i smptebars=size=2000x1000 -frames:v 1 " +
                     ff("other.png")),
          "ffmpeg 生成对照 PNG");
    check(run_ffmpeg("ffmpeg -y -v error -f lavfi -i testsrc=size=2000x1000 -frames:v 1 " +
                     ff("sample.jpg")),
          "ffmpeg 生成 JPG");
    check(run_ffmpeg("ffmpeg -y -v error -f lavfi -i testsrc=size=2000x1000 -frames:v 1 "
                     "-c:v libwebp " +
                     ff("sample.webp")),
          "ffmpeg 生成 WebP");
    check(run_ffmpeg("ffmpeg -y -v error -f lavfi -i testsrc=duration=1:size=160x120:rate=5 "
                     "-c:v libwebp_anim -loop 0 " +
                     ff("anim.webp")),
          "ffmpeg 生成动态 WebP");
    check(run_ffmpeg("ffmpeg -y -v error -f lavfi -i testsrc=duration=1:size=160x120:rate=5 " +
                     ff("sample.gif")),
          "ffmpeg 生成 GIF");
    check(run_ffmpeg("ffmpeg -y -v error -f lavfi -i testsrc=duration=1:size=160x120:rate=5 "
                     "-pix_fmt rgba -f apng " +
                     ff("sample.apng")),
          "ffmpeg 生成 APNG");
    check(run_ffmpeg("ffmpeg -y -v error -f lavfi -i testsrc=duration=1:size=320x240:rate=10 "
                     "-pix_fmt yuv420p -c:v libx264 " +
                     ff("sample.mp4")),
          "ffmpeg 生成 MP4");
    check(run_ffmpeg("ffmpeg -y -v error -f lavfi -i testsrc=duration=1:size=320x240:rate=10 "
                     "-pix_fmt yuv420p -c:v libvpx-vp9 -b:v 200k " +
                     ff("sample.webm")),
          "ffmpeg 生成 WebM");
    check(run_ffmpeg("ffmpeg -y -v error -f lavfi -i testsrc=duration=1:size=1600x1200:rate=5 "
                     "-pix_fmt yuv420p -c:v libx264 " +
                     ff("big_short.mp4")),
          "ffmpeg 生成大尺寸短视频");
    check(run_ffmpeg("ffmpeg -y -v error -f lavfi -i testsrc=duration=3:size=1600x1200:rate=5 "
                     "-pix_fmt yuv420p -c:v libx264 " +
                     ff("mid3.mp4")),
          "ffmpeg 生成 3 秒视频");
    check(run_ffmpeg("ffmpeg -y -v error -f lavfi -i testsrc=duration=10:size=1600x1200:rate=2 "
                     "-pix_fmt yuv420p -c:v libx264 " +
                     ff("mid10.mp4")),
          "ffmpeg 生成 10 秒视频");
    check(run_ffmpeg("ffmpeg -y -v error -f lavfi -i testsrc=duration=30:size=1600x1200:rate=1 "
                     "-pix_fmt yuv420p -c:v libx264 " +
                     ff("long.mp4")),
          "ffmpeg 生成 30 秒视频");
    check(run_ffmpeg("ffmpeg -y -v error -f lavfi -i testsrc=duration=100:size=800x600:rate=1 "
                     "-pix_fmt yuv420p -c:v libx264 " +
                     ff("long100.mp4")),
          "ffmpeg 生成 100 秒视频");
    check(run_ffmpeg("ffmpeg -y -v error -f lavfi -i testsrc=duration=200:size=800x600:rate=1 "
                     "-pix_fmt yuv420p -c:v libx264 " +
                     ff("long200.mp4")),
          "ffmpeg 生成 200 秒视频");
    check(run_ffmpeg("ffmpeg -y -v error -f lavfi -i sine=frequency=440:duration=1 -ac 2 "
                     "-ar 44100 -c:a libmp3lame " +
                     ff("sample.mp3")),
          "ffmpeg 生成 MP3");
    check(run_ffmpeg("ffmpeg -y -v error -f lavfi -i sine=frequency=440:duration=1 -ac 2 "
                     "-ar 44100 -c:a libvorbis " +
                     ff("sample.ogg")),
          "ffmpeg 生成 OGG");
    check(run_ffmpeg("ffmpeg -y -v error -f lavfi -i sine=frequency=440:duration=1 -ac 2 "
                     "-ar 44100 -c:a pcm_s16le " +
                     ff("sample.wav")),
          "ffmpeg 生成 WAV");
    check(run_ffmpeg("ffmpeg -y -v error -f lavfi -i sine=frequency=440:duration=1 -ac 2 "
                     "-ar 44100 -c:a flac " +
                     ff("sample.flac")),
          "ffmpeg 生成 FLAC");
    check(run_ffmpeg("ffmpeg -y -v error -f lavfi -i color=c=gray:s=9000x9000 -frames:v 1 " +
                     ff("huge.png")),
          "ffmpeg 生成超大 PNG");
    {
        std::ofstream text(dir / "note.txt");
        text << "这不是媒体文件，只登记元数据。\n";
    }

    // ---------------- 类型探测 ----------------
    MediaInfo info;
    Status st = ProbeMedia((dir / "sample.png").u8string(), &info);
    check(st.ok() && info.kind == MediaKind::Image && info.mime == "image/png" &&
              info.width == 2000 && info.height == 1000 && info.frame_count == 1,
          "探测 PNG", st.message);

    st = ProbeMedia((dir / "sample.jpg").u8string(), &info);
    check(st.ok() && info.kind == MediaKind::Image && info.mime == "image/jpeg" &&
              info.width == 2000,
          "探测 JPG", st.message);

    st = ProbeMedia((dir / "sample.webp").u8string(), &info);
    check(st.ok() && info.kind == MediaKind::Image && info.mime == "image/webp" &&
              info.width == 2000,
          "探测 WebP", st.message);

    st = ProbeMedia((dir / "anim.webp").u8string(), &info);
    check(st.ok() && info.kind == MediaKind::Animated && info.mime == "image/webp" &&
              info.frame_count == 5,
          "探测动态 WebP",
          st.message + " kind=" + std::to_string(static_cast<int>(info.kind)) + " frames=" +
              std::to_string(info.frame_count));

    st = ProbeMedia((dir / "sample.gif").u8string(), &info);
    check(st.ok() && info.kind == MediaKind::Animated && info.mime == "image/gif" &&
              info.frame_count == 5 && info.duration_ms > 0,
          "探测 GIF（动图）",
          st.message + " kind=" + std::to_string(static_cast<int>(info.kind)) + " mime=" +
              info.mime + " frames=" + std::to_string(info.frame_count) +
              " duration=" + std::to_string(info.duration_ms));

    st = ProbeMedia((dir / "sample.apng").u8string(), &info);
    check(st.ok() && info.kind == MediaKind::Animated && info.mime == "image/apng" &&
              info.frame_count == 5,
          "探测 APNG（动图）",
          st.message + " kind=" + std::to_string(static_cast<int>(info.kind)) + " mime=" +
              info.mime + " frames=" + std::to_string(info.frame_count));

    st = ProbeMedia((dir / "sample.mp4").u8string(), &info);
    check(st.ok() && info.kind == MediaKind::Video && info.mime == "video/mp4" &&
              info.width == 320 && info.height == 240 && info.duration_ms >= 900,
          "探测 MP4", st.message);

    st = ProbeMedia((dir / "sample.webm").u8string(), &info);
    check(st.ok() && info.kind == MediaKind::Video && info.mime == "video/webm" &&
              info.width == 320,
          "探测 WebM", st.message);

    st = ProbeMedia((dir / "sample.mp3").u8string(), &info);
    check(st.ok() && info.kind == MediaKind::Audio && info.mime == "audio/mpeg" &&
              info.duration_ms >= 900,
          "探测 MP3", st.message);

    st = ProbeMedia((dir / "sample.ogg").u8string(), &info);
    check(st.ok() && info.kind == MediaKind::Audio && info.mime == "audio/ogg",
          "探测 OGG", st.message);

    st = ProbeMedia((dir / "sample.wav").u8string(), &info);
    check(st.ok() && info.kind == MediaKind::Audio && info.mime == "audio/wav",
          "探测 WAV", st.message);

    st = ProbeMedia((dir / "sample.flac").u8string(), &info);
    check(st.ok() && info.kind == MediaKind::Audio && info.mime == "audio/flac",
          "探测 FLAC", st.message);

    st = ProbeMedia((dir / "note.txt").u8string(), &info);
    check(st.ok() && info.kind == MediaKind::File && info.mime == "text/plain" &&
              info.bytes > 0,
          "探测非媒体文件", st.message);

    // ---------------- 静态图：默认长边 1024 ----------------
    const auto load = [](const std::filesystem::path& path, const std::string& handle = "") {
        MediaRequest request;
        request.source = path.u8string();
        request.handle = handle;
        MediaFrames frames;
        Status status = LoadFrames(request, &frames);
        return std::make_pair(status, frames);
    };

    auto [png_status, png_frames] = load(dir / "sample.png");
    check(png_status.ok() && png_frames.frames.size() == 1 &&
              png_frames.frames[0].width == 1024 && png_frames.frames[0].height == 512,
          "静态 PNG 默认长边 1024", png_status.message);

    auto [jpg_status, jpg_frames] = load(dir / "sample.jpg");
    check(jpg_status.ok() && jpg_frames.frames.size() == 1 &&
              longest_edge(jpg_frames) == 1024,
          "静态 JPG 默认长边 1024", jpg_status.message);

    auto [webp_status, webp_frames] = load(dir / "sample.webp");
    check(webp_status.ok() && webp_frames.frames.size() == 1 &&
              longest_edge(webp_frames) == 1024,
          "静态 WebP 默认长边 1024", webp_status.message);

    // ---------------- 静态图缩略图档（detail=low）：长边 512 ----------------
    {
        MediaRequest request;
        request.source = (dir / "sample.png").u8string();
        request.detail = ImageDetail::Thumbnail;
        MediaFrames frames;
        const Status thumb_status = LoadFrames(request, &frames);
        check(thumb_status.ok() && frames.frames.size() == 1 &&
                  frames.frames[0].width == 512 && frames.frames[0].height == 256,
              "静态 PNG 缩略图档长边 512", thumb_status.message);
    }

    // ---------------- 动图：与视频同一条抽帧路径 ----------------
    auto [anim_webp_status, anim_webp_frames] = load(dir / "anim.webp");
    check(anim_webp_status.ok() && anim_webp_frames.frames.size() == 4 &&
              anim_webp_frames.info.frame_count == 4 &&
              anim_webp_frames.info.content_hash != 0,
          "动态 WebP 按帧处理（1 秒 → 4 帧）",
          anim_webp_status.message +
              " frames=" + std::to_string(anim_webp_frames.frames.size()));

    auto [gif_status, gif_frames] = load(dir / "sample.gif");
    check(gif_status.ok() && gif_frames.frames.size() == 4 && gif_frames.info.frame_count == 4,
          "GIF 按帧处理（1 秒 → 4 帧）",
          gif_status.message + " frames=" + std::to_string(gif_frames.frames.size()));

    auto [apng_status, apng_frames] = load(dir / "sample.apng");
    check(apng_status.ok() && apng_frames.frames.size() >= 2 && apng_frames.frames.size() <= 4,
          "APNG 按帧处理",
          apng_status.message + " frames=" + std::to_string(apng_frames.frames.size()));

    // ---------------- 视频：自动定档 ----------------
    auto [mp4_status, mp4_frames] = load(dir / "sample.mp4");
    check(mp4_status.ok() && mp4_frames.frames.size() == 4,
          "MP4（1 秒 → 4 帧）",
          mp4_status.message + " frames=" + std::to_string(mp4_frames.frames.size()));

    auto [webm_status, webm_frames] = load(dir / "sample.webm");
    check(webm_status.ok() && webm_frames.frames.size() == 4, "WebM（1 秒 → 4 帧）",
          webm_status.message);

    auto [big_status, big_frames] = load(dir / "big_short.mp4");
    check(big_status.ok() && big_frames.frames.size() == 4 && longest_edge(big_frames) == 1024,
          "短视频边长定档 1024",
          big_status.message + " edge=" + std::to_string(longest_edge(big_frames)));

    auto [mid3_status, mid3_frames] = load(dir / "mid3.mp4");
    check(mid3_status.ok() && mid3_frames.frames.size() == 8 &&
              longest_edge(mid3_frames) == 896,
          "3 秒视频 → 8 帧 / 896",
          mid3_status.message + " frames=" + std::to_string(mid3_frames.frames.size()) +
              " edge=" + std::to_string(longest_edge(mid3_frames)));

    auto [mid10_status, mid10_frames] = load(dir / "mid10.mp4");
    check(mid10_status.ok() && mid10_frames.frames.size() == 12 &&
              longest_edge(mid10_frames) == 768,
          "10 秒视频 → 12 帧 / 768",
          mid10_status.message + " frames=" + std::to_string(mid10_frames.frames.size()) +
              " edge=" + std::to_string(longest_edge(mid10_frames)));

    auto [long_status, long_frames] = load(dir / "long.mp4");
    check(long_status.ok() && long_frames.frames.size() == 16 &&
              longest_edge(long_frames) == 640 && long_frames.info.duration_ms >= 29000,
          "30 秒视频 → 16 帧 / 640",
          long_status.message + " frames=" + std::to_string(long_frames.frames.size()) +
              " edge=" + std::to_string(longest_edge(long_frames)));

    auto [long100_status, long100_frames] = load(dir / "long100.mp4");
    check(long100_status.ok() && long100_frames.frames.size() == 24 &&
              longest_edge(long100_frames) == 576,
          "100 秒视频 → 24 帧 / 576",
          long100_status.message + " frames=" + std::to_string(long100_frames.frames.size()) +
              " edge=" + std::to_string(longest_edge(long100_frames)));

    auto [long200_status, long200_frames] = load(dir / "long200.mp4");
    check(long200_status.ok() && long200_frames.frames.size() == 32 &&
              longest_edge(long200_frames) == 512,
          "200 秒视频 → 32 帧 / 512",
          long200_status.message + " frames=" + std::to_string(long200_frames.frames.size()) +
              " edge=" + std::to_string(longest_edge(long200_frames)));

    // ---------------- 句柄叠印与内容指纹 ----------------
    auto [plain_status, plain_frames] = load(dir / "sample.png");
    auto [tagged_status, tagged_frames] = load(dir / "sample.png", "@I.001");
    check(tagged_status.ok() && tagged_frames.info.handle == "@I.001",
          "句柄回填到元数据", tagged_status.message);
    check(tagged_status.ok() && !same_pixels(plain_frames, tagged_frames),
          "句柄叠印改变像素");

    auto [again_status, again_frames] = load(dir / "sample.png");
    check(plain_frames.info.content_hash != 0 &&
              plain_frames.info.content_hash == again_frames.info.content_hash,
          "相同内容指纹稳定");

    auto [other_status, other_frames] = load(dir / "other.png");
    check(other_frames.info.content_hash != plain_frames.info.content_hash,
          "不同内容指纹不同");

    check(tagged_frames.info.content_hash != plain_frames.info.content_hash,
          "句柄变化也改变内容指纹");

    // ---------------- 音频：统一 16k 单声道 ----------------
    const auto check_audio = [&](const std::filesystem::path& path, const std::string& label,
                                 const std::string& mime) {
        MediaInfo probe;
        Status probe_status = ProbeMedia(path.u8string(), &probe);
        MediaAudio audio;
        Status audio_status = LoadAudio(path.u8string(), &audio);
        check(probe_status.ok() && probe.mime == mime && audio_status.ok() &&
                  is_wav16k_mono(audio.wav) && audio.info.content_hash != 0,
              "LoadAudio " + label,
              probe_status.message + audio_status.message +
                  " bytes=" + std::to_string(audio.wav.size()));
    };
    check_audio(dir / "sample.mp3", "MP3", "audio/mpeg");
    check_audio(dir / "sample.ogg", "OGG", "audio/ogg");
    check_audio(dir / "sample.wav", "WAV", "audio/wav");
    check_audio(dir / "sample.flac", "FLAC", "audio/flac");

    // ---------------- 视频音轨：按时间窗拆出这一段的音频 ----------------
    // 观看视频切片时要顺带听声音，因此视频容器必须能按窗抽音轨。
    check(run_ffmpeg("ffmpeg -y -v error -f lavfi -i testsrc=duration=2:size=160x120:rate=5 "
                     "-f lavfi -i sine=frequency=440:duration=2 -ac 2 -c:v libx264 -c:a aac -shortest " +
                         (dir / "av.mp4").u8string()),
          "ffmpeg 生成带音轨视频");
    {
        MediaRequest audio_request;
        audio_request.source = (dir / "av.mp4").u8string();
        MediaAudio whole;
        const Status whole_status = LoadAudioWindow(audio_request, &whole);
        check(whole_status.ok() && is_wav16k_mono(whole.wav) && whole.info.content_hash != 0,
              "视频抽整段音轨", whole_status.message + " bytes=" + std::to_string(whole.wav.size()));

        audio_request.start = 0.5;
        audio_request.end = 1.5;
        MediaAudio window;
        const Status window_status = LoadAudioWindow(audio_request, &window);
        const size_t whole_samples = whole.wav.size() > 44 ? whole.wav.size() - 44 : 0;
        const size_t window_samples = window.wav.size() > 44 ? window.wav.size() - 44 : 0;
        // 1 秒 / 16kHz / 单声道 / 16bit = 32000 字节；解码边界允许少量偏差。
        check(window_status.ok() && is_wav16k_mono(window.wav) && window_samples > 28000 &&
                  window_samples < 36000 && window_samples < whole_samples,
              "视频按时间窗抽音轨",
              window_status.message + " window=" + std::to_string(window_samples) +
                  " whole=" + std::to_string(whole_samples));
    }

    // ---------------- 超大图：FFmpeg 先缩小 ----------------
    auto [huge_status, huge_frames] = load(dir / "huge.png");
    check(huge_status.ok() && huge_frames.frames.size() == 1 &&
              huge_frames.frames[0].width == 1024 && huge_frames.frames[0].height == 1024,
          "超大图缩到 1024", huge_status.message);

    // ---------------- 非媒体文件不做内容提取 ----------------
    MediaFrames text_frames;
    MediaRequest text_request;
    text_request.source = (dir / "note.txt").u8string();
    st = LoadFrames(text_request, &text_frames);
    check(!st.ok(), "非媒体文件不提取内容", st.message);

    // ---------------- 来源形态：file:// / data URI / HTTP ----------------
    MediaInfo file_info;
    st = ProbeMedia(file_url(dir / "sample.png"), &file_info);
    check(st.ok() && file_info.kind == MediaKind::Image, "file:// 来源", st.message);

    const std::vector<uint8_t> png_bytes = read_bytes(dir / "sample.png");
    const std::string data_uri = "data:image/png;base64," + base64_encode(png_bytes);
    MediaRequest data_request;
    data_request.source = data_uri;
    MediaFrames data_frames;
    st = LoadFrames(data_request, &data_frames);
    check(st.ok() && data_frames.frames.size() == 1 && longest_edge(data_frames) == 1024,
          "data URI 来源", st.message);

    httplib::Server server;
    server.Get("/img", [&png_bytes](const httplib::Request&, httplib::Response& res) {
        res.set_content(reinterpret_cast<const char*>(png_bytes.data()), png_bytes.size(),
                        "image/png");
    });
    const int port = server.bind_to_any_port("127.0.0.1");
    if (port <= 0) {
        check(false, "HTTP server bind", "无法绑定本机端口");
    } else {
        std::thread worker([&server]() { server.listen_after_bind(); });
        const std::string url = "http://127.0.0.1:" + std::to_string(port) + "/img";
        MediaInfo http_info;
        st = ProbeMedia(url, &http_info);
        MediaRequest http_request;
        http_request.source = url;
        MediaFrames http_frames;
        Status http_status = LoadFrames(http_request, &http_frames);
        check(st.ok() && http_info.kind == MediaKind::Image && http_status.ok() &&
                  http_frames.frames.size() == 1,
              "HTTP 来源", st.message + http_status.message);
        server.stop();
        worker.join();
    }

    // ---------------- 手动 HTTPS 验收（默认不联网） ----------------
    check_https_sources();

    // ---------------- 缺 PATH 时：有随包 ffmpeg 则回落，没有则明确报错 ----------------
#ifdef _WIN32
    {
        std::wstring saved;
        const DWORD need = GetEnvironmentVariableW(L"PATH", nullptr, 0);
        if (need > 0) {
            saved.resize(need);
            GetEnvironmentVariableW(L"PATH", saved.data(), need);
        }
        wchar_t module[MAX_PATH];
        const DWORD module_len = GetModuleFileNameW(nullptr, module, MAX_PATH);
        const std::filesystem::path exe_dir =
            module_len > 0 ? std::filesystem::path(std::wstring(module, module_len)).parent_path()
                           : std::filesystem::path(".");
        const bool bundled =
            std::filesystem::is_regular_file(exe_dir / "ffmpeg" / "ffmpeg.exe");

        SetEnvironmentVariableW(L"PATH", L"");
        MediaRequest request;
        request.source = (dir / "sample.webp").u8string();
        MediaFrames frames;
        const Status no_path = LoadFrames(request, &frames);
        if (!saved.empty()) {
            SetEnvironmentVariableW(L"PATH", saved.c_str());
        }
        if (bundled) {
            check(no_path.ok() && !frames.frames.empty(),
                  "缺 PATH 时回落到随包 ffmpeg", no_path.message);
        } else {
            const bool named = no_path.message.find("ffmpeg") != std::string::npos ||
                               no_path.message.find("FFmpeg") != std::string::npos;
            check(!no_path.ok() && named, "缺 ffmpeg 时给出明确错误", no_path.message);
        }
    }
#endif

    std::filesystem::remove_all(dir, ec);

    if (g_failures != 0) {
        std::cout << g_failures << " failure(s)\n";
        return 1;
    }
    std::cout << "all media checks passed\n";
    return 0;
}
