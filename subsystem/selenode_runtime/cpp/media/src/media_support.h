// 媒体层内部接口。
//
// 对外只有 selenode/media/media.h 的三个入口（ProbeMedia / LoadFrames / LoadAudio）；
// 这里的函数只服务于 media.cpp 的编排，不允许被媒体层以外的代码调用。
#pragma once

#include "media/media.h"

#include <cstdint>
#include <filesystem>
#include <string>
#include <vector>

namespace selenode::media::detail {

// 图片默认长边上限；模型看不到更大的细节，2048 是内存硬上限。
constexpr int kDefaultImageEdge = 1024;
// 缩略图档长边上限（ImageDetail::Thumbnail / image_url.detail = "low"）：
// 只影响送进视觉塔的像素，原图与扩散/放大路径不经过媒体层。
constexpr int kThumbnailImageEdge = 512;
constexpr int kMaxImageEdge = 2048;

// 视频/动图自动定档的硬上限（帧数 × 边长共同限制单次请求的像素总量）。
constexpr int kMaxFrames = 32;
constexpr int kMaxFrameEdge = 1024;

// 来源读取（source.cpp）
Status LoadSourceBytes(const std::string& source, std::vector<uint8_t>* out);
Status ReadSourceHead(const std::string& source, size_t head_size, std::vector<uint8_t>* out,
                      int64_t* total_bytes);
Status MaterializeSource(const std::string& source, std::string* path, bool* temp);
void ReleaseTempSource(const std::string& path, bool temp);
// 同一进程内所有媒体临时文件共用一个序号池，避免输入与转码输出同名。
std::filesystem::path temp_path(const std::string& suffix);
std::string ExtensionOf(const std::string& source);

// 图片解码与归一化（image.cpp）
Status DecodeImageBytes(const std::vector<uint8_t>& bytes, Image* out, bool* had_alpha);
Status DecodeImageWithFfmpeg(const std::string& path, int max_edge, Image* out);
Status NormalizeBitmap(Image* image, int max_edge);
Status StampHandle(Image* image, const std::string& handle);
uint64_t FingerprintFrames(const std::vector<Image>& frames);

// 容器探测与音视频转码（ffmpeg.cpp）
struct ContainerProbe {
    std::string format;
    std::string codec;
    std::string stream_type;  // video / audio
    int width = 0;
    int height = 0;
    int64_t duration_ms = 0;
    int64_t bytes = 0;
    int nb_frames = 0;
    double fps = 0.0;
};
Status ProbeContainer(const std::string& path, ContainerProbe* out);

// 一次子进程解码出全部目标帧（禁止每帧起一个进程）。
struct FramePlan {
    int count = 0;
    int edge = 0;
    // >0 时用 fps 均匀抽帧（视频与已知时长的动图）。
    double fps = 0.0;
    // >0 时按帧序号等距抽取（时长为 0 但知道总帧数的动图）。
    int step = 0;
};
Status ExtractFrames(const std::string& path, double start, double end, const FramePlan& plan,
                     const std::string& handle, std::vector<Image>* frames);
Status TranscodeAudio16k(const std::string& path, std::vector<uint8_t>* wav);
// 只转码 [start, end) 这一段音频（秒；end <= start 表示整段）。
Status TranscodeAudio16k(const std::string& path, double start, double end,
                         std::vector<uint8_t>* wav);

// 动态 WebP（ANMF）走 libwebp demux 解码（ffmpeg 的 webp 解码器只读静态帧）。
Status ExtractWebpAnimation(const std::vector<uint8_t>& bytes, double start, double end,
                            const FramePlan& plan, const std::string& handle,
                            std::vector<Image>* frames);

// 图片头解析（probe.cpp）
struct ImageProbe {
    MediaKind kind = MediaKind::Unknown;
    std::string container;
    std::string codec;
    std::string mime;
    int width = 0;
    int height = 0;
    int64_t duration_ms = 0;
    int frames = 0;
};
// 只依赖文件头（前 64KB）解析 png/apng/gif/webp/jpg；不支持的格式返回 false。
bool ProbeImageHeader(const std::vector<uint8_t>& head, ImageProbe* out);
// 魔数 → MIME（pdf/zip 等非媒体文件，以及未知二进制）。
std::string MimeFromMagic(const std::vector<uint8_t>& head);
std::string MimeFromExtension(const std::string& ext);

} // namespace selenode::media::detail
