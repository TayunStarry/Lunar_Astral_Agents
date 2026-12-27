// 统一媒体入口：探测 → 选路 → 归一化（缩放/叠印/抽帧/重采样）→ 输出 + 指纹。
#include "media_support.h"

#include <algorithm>
#include <cctype>
#include <cmath>
#include <cstdint>
#include <cstring>
#include <string>
#include <vector>

namespace selenode::media {
namespace {

using detail::ContainerProbe;
using detail::FramePlan;
using detail::ImageProbe;

constexpr size_t kHeadBytes = 64 * 1024;

Status error(StatusCode code, std::string message) {
    return Status::error(code, std::move(message));
}

uint64_t fnv1a(uint64_t hash, const void* data, size_t size) {
    const auto* bytes = static_cast<const uint8_t*>(data);
    for (size_t i = 0; i < size; ++i) {
        hash ^= bytes[i];
        hash *= 1099511628211ull;
    }
    return hash;
}

uint64_t fingerprint_bytes(const std::vector<uint8_t>& bytes) {
    if (bytes.empty()) {
        return 0;
    }
    return fnv1a(1469598103934665603ull, bytes.data(), bytes.size());
}

std::string first_token(const std::string& text) {
    const size_t comma = text.find(',');
    return comma == std::string::npos ? text : text.substr(0, comma);
}

std::string video_mime(const std::string& format) {
    const std::string name = first_token(format);
    if (name == "mov" || name == "mp4" || name == "m4a" || name == "3gp" || name == "3g2" ||
        name == "mj2") {
        return "video/mp4";
    }
    if (name == "matroska" || name == "webm") {
        return "video/webm";
    }
    return name.empty() ? "video/octet-stream" : "video/" + name;
}

std::string audio_mime(const std::string& format) {
    const std::string name = first_token(format);
    if (name == "mov" || name == "mp4" || name == "m4a") {
        return "audio/mp4";
    }
    if (name == "mp3") {
        return "audio/mpeg";
    }
    if (name == "ogg") {
        return "audio/ogg";
    }
    if (name == "wav") {
        return "audio/wav";
    }
    if (name == "flac") {
        return "audio/flac";
    }
    return name.empty() ? "audio/octet-stream" : "audio/" + name;
}

// 自动定档：时长 → 帧数 / 边长。单段像素总量随帧数上调到约 8M，换取更密的采样。
struct FrameTier {
    int frames = 8;
    int edge = 768;
};

FrameTier tier_for(double seconds) {
    if (!(seconds > 0.0)) {
        return {8, 768};
    }
    if (seconds <= 2.0) {
        return {4, 1024};
    }
    if (seconds <= 5.0) {
        return {8, 896};
    }
    if (seconds <= 15.0) {
        return {12, 768};
    }
    if (seconds <= 60.0) {
        return {16, 640};
    }
    if (seconds <= 180.0) {
        return {24, 576};
    }
    return {32, 512};
}

FramePlan make_frame_plan(const MediaInfo& info, double start, double end) {
    const bool bounded = end > start + 0.01;
    const double seconds = bounded ? end - start
                                   : static_cast<double>(info.duration_ms) / 1000.0;
    const FrameTier tier = tier_for(seconds);
    FramePlan plan;
    plan.count = tier.frames;
    plan.edge = tier.edge;
    if (seconds > 0.05) {
        plan.fps = std::clamp(static_cast<double>(plan.count) / seconds, 0.0001, 30.0);
    } else if (info.frame_count > plan.count) {
        plan.step = static_cast<int>(
            std::ceil(static_cast<double>(info.frame_count) / plan.count));
    }
    return plan;
}

Status load_static_image(const MediaRequest& request, MediaFrames* out) {
    const int edge = request.detail == ImageDetail::Thumbnail ? detail::kThumbnailImageEdge
                                                             : detail::kDefaultImageEdge;
    std::vector<uint8_t> bytes;
    Status st = detail::LoadSourceBytes(request.source, &bytes);
    Image image;
    if (st.ok()) {
        st = detail::DecodeImageBytes(bytes, &image, nullptr);
    }
    if (!st.ok()) {
        // stb 不支持的格式（webp/tiff/avif）与超大图交给 FFmpeg，在子进程里
        // 先按档位长边缩小，本进程不出现整张原图。
        std::string path;
        bool temp = false;
        st = detail::MaterializeSource(request.source, &path, &temp);
        if (st.ok()) {
            st = detail::DecodeImageWithFfmpeg(path, edge, &image);
        }
        detail::ReleaseTempSource(path, temp);
        if (!st.ok()) {
            return st;
        }
    }
    st = detail::NormalizeBitmap(&image, edge);
    if (!st.ok()) {
        return st;
    }
    if (!request.handle.empty()) {
        st = detail::StampHandle(&image, request.handle);
        if (!st.ok()) {
            return st;
        }
    }
    out->frames.clear();
    out->frames.push_back(std::move(image));
    out->info.frame_count = 1;
    out->info.width = out->frames[0].width;
    out->info.height = out->frames[0].height;
    out->info.content_hash = detail::FingerprintFrames(out->frames);
    return Status::success();
}

Status load_frames_from_container(const MediaRequest& request, MediaFrames* out) {
    std::string path;
    bool temp = false;
    Status st = detail::MaterializeSource(request.source, &path, &temp);
    if (!st.ok()) {
        return st;
    }

    const bool bounded = request.end > request.start + 0.01;
    const FramePlan plan = make_frame_plan(out->info, request.start, request.end);

    std::vector<Image> frames;
    st = detail::ExtractFrames(path, request.start, bounded ? request.end : 0.0, plan,
                               request.handle, &frames);
    detail::ReleaseTempSource(path, temp);
    if (!st.ok()) {
        return st;
    }
    out->frames = std::move(frames);
    out->info.frame_count = static_cast<int>(out->frames.size());
    out->info.width = out->frames.empty() ? 0 : out->frames.front().width;
    out->info.height = out->frames.empty() ? 0 : out->frames.front().height;
    out->info.content_hash = detail::FingerprintFrames(out->frames);
    return Status::success();
}

Status load_webp_animation(const MediaRequest& request, MediaFrames* out) {
    std::vector<uint8_t> bytes;
    Status st = detail::LoadSourceBytes(request.source, &bytes);
    if (!st.ok()) {
        return st;
    }
    const FramePlan plan = make_frame_plan(out->info, request.start, request.end);
    std::vector<Image> frames;
    st = detail::ExtractWebpAnimation(bytes, request.start, request.end, plan, request.handle,
                                      &frames);
    if (!st.ok()) {
        return st;
    }
    out->frames = std::move(frames);
    out->info.frame_count = static_cast<int>(out->frames.size());
    out->info.width = out->frames.empty() ? 0 : out->frames.front().width;
    out->info.height = out->frames.empty() ? 0 : out->frames.front().height;
    out->info.content_hash = detail::FingerprintFrames(out->frames);
    return Status::success();
}

// ffprobe 把静态图也报成 video 流；按编码名还原成图片语义。
bool image_codec_mime(const std::string& codec, std::string* mime) {
    if (codec == "png") {
        *mime = "image/png";
    } else if (codec == "mjpeg" || codec == "jpeg") {
        *mime = "image/jpeg";
    } else if (codec == "webp") {
        *mime = "image/webp";
    } else if (codec == "bmp") {
        *mime = "image/bmp";
    } else if (codec == "tiff") {
        *mime = "image/tiff";
    } else if (codec == "avif") {
        *mime = "image/avif";
    } else if (codec == "gif") {
        *mime = "image/gif";
    } else if (codec == "apng") {
        *mime = "image/apng";
    } else {
        return false;
    }
    return true;
}

// 用 ffprobe 补全容器元数据；失败时保留魔数结论。
void refine_with_ffprobe(const std::string& source, MediaInfo* info) {
    std::string path;
    bool temp = false;
    if (!detail::MaterializeSource(source, &path, &temp).ok()) {
        return;
    }
    ContainerProbe probe;
    const Status st = detail::ProbeContainer(path, &probe);
    detail::ReleaseTempSource(path, temp);
    if (!st.ok()) {
        return;
    }
    if (!probe.format.empty()) {
        info->container = probe.format;
    }
    if (probe.codec.empty()) {
        return;
    }
    info->codec = probe.codec;
    if (probe.width > 0) {
        info->width = probe.width;
    }
    if (probe.height > 0) {
        info->height = probe.height;
    }
    if (probe.duration_ms > 0) {
        info->duration_ms = probe.duration_ms;
    }
    if (probe.bytes > 0) {
        info->bytes = probe.bytes;
    }
    if (probe.stream_type == "audio") {
        info->kind = MediaKind::Audio;
        info->mime = audio_mime(probe.format);
    } else if (probe.stream_type == "video") {
        std::string image_mime;
        if (info->kind != MediaKind::Animated && image_codec_mime(probe.codec, &image_mime)) {
            info->kind = probe.nb_frames > 1 && (probe.codec == "gif" || probe.codec == "apng")
                             ? MediaKind::Animated
                             : MediaKind::Image;
            info->mime = image_mime;
            info->frame_count = probe.nb_frames > 0 ? probe.nb_frames : 1;
        } else {
            if (info->kind != MediaKind::Image && info->kind != MediaKind::Animated) {
                info->kind = MediaKind::Video;
            }
            info->mime = info->kind == MediaKind::Image || info->kind == MediaKind::Animated
                             ? info->mime
                             : video_mime(probe.format);
        }
    }
}

} // namespace

Status ProbeMedia(const std::string& source, MediaInfo* out) {
    if (out == nullptr) {
        return error(StatusCode::InvalidArgument, "输出指针为空");
    }
    *out = MediaInfo{};
    const std::string raw = [&source]() {
        size_t begin = 0;
        size_t end = source.size();
        while (begin < end && std::isspace(static_cast<unsigned char>(source[begin]))) {
            ++begin;
        }
        while (end > begin && std::isspace(static_cast<unsigned char>(source[end - 1]))) {
            --end;
        }
        return source.substr(begin, end - begin);
    }();
    if (raw.empty()) {
        return error(StatusCode::InvalidArgument, "媒体来源为空");
    }

    std::vector<uint8_t> head;
    int64_t total_bytes = 0;
    const Status head_status = detail::ReadSourceHead(raw, kHeadBytes, &head, &total_bytes);
    if (head_status.ok()) {
        out->bytes = total_bytes;
        ImageProbe image;
        if (detail::ProbeImageHeader(head, &image)) {
            out->kind = image.kind;
            out->container = image.container;
            out->codec = image.codec;
            out->mime = image.mime;
            out->width = image.width;
            out->height = image.height;
            out->duration_ms = image.duration_ms;
            out->frame_count = image.frames;
            return Status::success();
        }
        // 容器魔数：视频 / 音频 / 非媒体文件。
        if (head.size() >= 12 && std::memcmp(head.data() + 4, "ftyp", 4) == 0) {
            const std::string brand(reinterpret_cast<const char*>(head.data() + 8), 4);
            if (brand == "avif" || brand == "avis" || brand == "heic" || brand == "heix" ||
                brand == "hevc" || brand == "hevx" || brand == "mif1" || brand == "msf1") {
                out->kind = MediaKind::Image;
                out->container = "heif";
                out->mime = brand == "avif" || brand == "avis" ? "image/avif" : "image/heic";
            } else {
                out->kind = MediaKind::Video;
                out->container = "mov,mp4";
                out->mime = "video/mp4";
            }
        } else if (head.size() >= 4 && head[0] == 0x1A && head[1] == 0x45 && head[2] == 0xDF &&
                   head[3] == 0xA3) {
            out->kind = MediaKind::Video;
            out->container = "matroska,webm";
            out->mime = "video/webm";
        } else if (head.size() >= 4 && std::memcmp(head.data(), "OggS", 4) == 0) {
            out->kind = MediaKind::Audio;
            out->container = "ogg";
            out->mime = "audio/ogg";
        } else if (head.size() >= 12 && std::memcmp(head.data(), "RIFF", 4) == 0 &&
                   std::memcmp(head.data() + 8, "WAVE", 4) == 0) {
            out->kind = MediaKind::Audio;
            out->container = "wav";
            out->mime = "audio/wav";
        } else if (head.size() >= 4 && std::memcmp(head.data(), "fLaC", 4) == 0) {
            out->kind = MediaKind::Audio;
            out->container = "flac";
            out->mime = "audio/flac";
        } else if ((head.size() >= 3 && std::memcmp(head.data(), "ID3", 3) == 0) ||
                   (head.size() >= 2 && head[0] == 0xFF && (head[1] & 0xE0) == 0xE0)) {
            out->kind = MediaKind::Audio;
            out->container = "mp3";
            out->mime = "audio/mpeg";
        } else {
            const std::string magic_mime = detail::MimeFromMagic(head);
            out->kind = MediaKind::File;
            out->mime = magic_mime.empty()
                            ? detail::MimeFromExtension(detail::ExtensionOf(raw))
                            : magic_mime;
        }
    } else {
        // 本机或远端都读不到头：仍可交给 ffprobe（https 由随包 SChannel TLS 直接读 URL）。
        out->kind = MediaKind::Unknown;
    }

    refine_with_ffprobe(raw, out);
    if (out->kind == MediaKind::Unknown) {
        if (!head_status.ok()) {
            return error(head_status.code, head_status.message);
        }
        out->kind = MediaKind::File;
        out->mime = detail::MimeFromExtension(detail::ExtensionOf(raw));
    }
    return Status::success();
}

Status LoadFrames(const MediaRequest& request, MediaFrames* out) {
    if (out == nullptr) {
        return error(StatusCode::InvalidArgument, "输出指针为空");
    }
    *out = MediaFrames{};
    MediaInfo info;
    Status st = ProbeMedia(request.source, &info);
    if (!st.ok()) {
        return st;
    }
    info.handle = request.handle;
    out->info = info;

    switch (info.kind) {
        case MediaKind::Image:
            return load_static_image(request, out);
        case MediaKind::Animated:
            // FFmpeg 的 webp 解码器只读静态帧，ANMF 动画交给 libwebp。
            if (info.container == "webp") {
                return load_webp_animation(request, out);
            }
            return load_frames_from_container(request, out);
        case MediaKind::Video:
            return load_frames_from_container(request, out);
        case MediaKind::Audio:
            return error(StatusCode::Unsupported, "音频来源请使用 LoadAudio");
        case MediaKind::File:
            return error(StatusCode::Unsupported, "非媒体文件不做内容提取");
        default:
            return error(StatusCode::Unsupported, "无法识别的媒体类型");
    }
}

Status LoadAudio(const std::string& source, MediaAudio* out) {
    if (out == nullptr) {
        return error(StatusCode::InvalidArgument, "输出指针为空");
    }
    *out = MediaAudio{};
    MediaInfo info;
    Status st = ProbeMedia(source, &info);
    if (!st.ok()) {
        return st;
    }
    if (info.kind != MediaKind::Audio) {
        return error(StatusCode::Unsupported, "来源不是音频");
    }
    out->info = info;

    std::string path;
    bool temp = false;
    st = detail::MaterializeSource(source, &path, &temp);
    if (!st.ok()) {
        return st;
    }
    st = detail::TranscodeAudio16k(path, &out->wav);
    detail::ReleaseTempSource(path, temp);
    if (!st.ok()) {
        return st;
    }
    out->info.content_hash = fingerprint_bytes(out->wav);
    return Status::success();
}

// LoadAudioWindow 取一段音频：音频文件与带音轨的视频容器都可以进来，
// 时间窗用于只取观看片段（例如视频按 60 秒切片时的这一段）。
Status LoadAudioWindow(const MediaRequest& request, MediaAudio* out) {
    if (out == nullptr) {
        return error(StatusCode::InvalidArgument, "输出指针为空");
    }
    *out = MediaAudio{};
    MediaInfo info;
    Status st = ProbeMedia(request.source, &info);
    if (!st.ok()) {
        return st;
    }
    if (info.kind != MediaKind::Audio && info.kind != MediaKind::Video) {
        return error(StatusCode::Unsupported, "来源没有音轨");
    }
    out->info = info;
    out->info.handle = request.handle;

    std::string path;
    bool temp = false;
    st = detail::MaterializeSource(request.source, &path, &temp);
    if (!st.ok()) {
        return st;
    }
    st = detail::TranscodeAudio16k(path, request.start, request.end, &out->wav);
    detail::ReleaseTempSource(path, temp);
    if (!st.ok()) {
        return st;
    }
    out->info.content_hash = fingerprint_bytes(out->wav);
    return Status::success();
}

} // namespace selenode::media
