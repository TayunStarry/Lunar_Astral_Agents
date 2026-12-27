// 媒体层：视觉与音频输入的唯一定影入口。
//
// 调用方只给「来源 + 句柄 + 可选的细节档位 / 时间窗」，其余全部由本层决定：
//   来源解析（data URI / http(s) / file:// / 本机路径）
//   → 真实类型探测（魔数 + 容器解析，不信任扩展名）
//   → 选择处理路径（静态图 / 动图 / 视频 / 音频 / 非媒体文件）
//   → 缩放、句柄叠印、抽帧、重采样
//   → 输出模型可直接消费的 RGB 像素或 16kHz 单声道 WAV，并附带内容指纹。
//
// 尺寸、帧数与帧率由本层按内容自动定档（见 media.cpp 的 FrameTier 与 ImageDetail 档位），
// 外部不得再传 max_edge / frames / fps 之类的补丁式像素参数。
#pragma once

#include <cstdint>
#include <string>
#include <vector>

namespace selenode::media {

enum class StatusCode {
    Ok = 0,
    InvalidArgument,
    Io,
    Unsupported,
    Decode,
    Backend,
};

struct Status {
    StatusCode code = StatusCode::Ok;
    std::string message;

    bool ok() const { return code == StatusCode::Ok; }

    static Status success() { return Status{}; }
    static Status error(StatusCode code, std::string message) {
        return Status{code, std::move(message)};
    }
};

// 媒体语义类型：动图与视频共用抽帧路径，只是来源容器不同。
enum class MediaKind {
    Image = 0,   // 静态图
    Animated,    // 动图（gif / apng / 动态 webp）
    Video,       // 视频容器
    Audio,       // 音频
    File,        // 非媒体文件：只登记元数据，不提取内容
    Unknown,
};

// 归一化后的位图：channels 固定为 3（RGB，行主序）。
struct Image {
    int width = 0;
    int height = 0;
    int channels = 3;
    std::vector<uint8_t> pixels;
};

struct MediaInfo {
    MediaKind kind = MediaKind::Unknown;
    // 规范 MIME（image/png、video/mp4、audio/mpeg、application/pdf 等）。
    std::string mime;
    // 容器标识（ffprobe format_name，或图片容器名，如 png / gif / webp）。
    std::string container;
    // 内部编码（ffprobe codec_name，或图片编码名）。
    std::string codec;
    int width = 0;
    int height = 0;
    int64_t duration_ms = 0;
    // 实际交给模型的帧数（静态图为 1；音频为 0）。
    int frame_count = 0;
    int64_t bytes = 0;
    // 内容指纹：模型实际看到的像素 / PCM 的 FNV-1a 64；探测阶段为 0。
    uint64_t content_hash = 0;
    // 叠印到像素上的句柄（调用方传入时原样回填）。
    std::string handle;
};

// 视觉细节档位：调用方按用途声明，实际像素仍由媒体层定档。
// Auto 为默认档（静态图长边 1024）；Thumbnail 为缩略图档（静态图长边 512），
// 对应 OpenAI image_url.detail = "low"，只用于创作参考等只需看大构图的场景。
enum class ImageDetail {
    Auto = 0,
    Thumbnail,
};

struct MediaRequest {
    // 原始来源：data URI、http(s) 地址、file:// 或本机绝对路径。
    std::string source;
    // 资源句柄（如 @I.003）；非空时叠印进每一帧并回填到 MediaInfo。
    std::string handle;
    // 视觉细节档位（仅静态图生效；视频/动图仍按 FrameTier 自动定档）。
    ImageDetail detail = ImageDetail::Auto;
    // 视频 / 动图的时间窗（秒）；end <= start 表示整段。
    double start = 0.0;
    double end = 0.0;
};

struct MediaFrames {
    MediaInfo info;
    std::vector<Image> frames;
};

struct MediaAudio {
    MediaInfo info;
    // 16kHz 单声道 PCM16 WAV 字节。
    std::vector<uint8_t> wav;
};

// 类型探测与元数据登记：只读文件头/容器信息，不解码像素、不做内容提取。
Status ProbeMedia(const std::string& source, MediaInfo* out);

// 加载模型可消费的帧：静态图 1 帧，动图/视频按自动定档抽取多帧。
// 来源是音频或非媒体文件时返回 Unsupported。
Status LoadFrames(const MediaRequest& request, MediaFrames* out);

// 加载模型可消费的音频：统一转为 16kHz 单声道 WAV。
Status LoadAudio(const std::string& source, MediaAudio* out);

// 加载一段音频：来源可以是音频文件，也可以是带音轨的视频容器；
// request.start / end 为时间窗（秒，end <= start 表示整段），用于只取某一观看片段的音轨。
Status LoadAudioWindow(const MediaRequest& request, MediaAudio* out);

} // namespace selenode::media
