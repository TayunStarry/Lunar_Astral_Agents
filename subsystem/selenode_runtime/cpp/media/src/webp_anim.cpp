// 动态 WebP（ANMF）解码：FFmpeg 的 webp 解码器只读静态帧，这里用 libwebp
// 的 demux 动画解码器逐帧解开，再复用与视频抽帧相同的归一化 / 叠印流程。
#include "media_support.h"

#include "webp/demux.h"

#include <algorithm>
#include <cmath>
#include <cstdint>
#include <string>
#include <vector>

namespace selenode::media::detail {
namespace {

Status error(StatusCode code, std::string message) {
    return Status::error(code, std::move(message));
}

Status finalize_frame(Image* image, int edge, const std::string& handle) {
    Status st = NormalizeBitmap(image, edge);
    if (!st.ok()) {
        return st;
    }
    if (!handle.empty()) {
        st = StampHandle(image, handle);
    }
    return st;
}

Image copy_canvas(const uint8_t* rgba, int width, int height) {
    Image image;
    image.width = width;
    image.height = height;
    image.channels = 4;
    const size_t bytes = static_cast<size_t>(width) * static_cast<size_t>(height) * 4;
    image.pixels.assign(rgba, rgba + bytes);
    return image;
}

} // namespace

Status ExtractWebpAnimation(const std::vector<uint8_t>& bytes, double start, double end,
                            const FramePlan& plan, const std::string& handle,
                            std::vector<Image>* frames) {
    if (frames == nullptr) {
        return error(StatusCode::InvalidArgument, "输出指针为空");
    }
    frames->clear();
    if (bytes.empty()) {
        return error(StatusCode::InvalidArgument, "动态 WebP 数据为空");
    }
    if (plan.count <= 0) {
        return error(StatusCode::InvalidArgument, "抽帧数量必须为正");
    }

    WebPData data{bytes.data(), bytes.size()};
    WebPAnimDecoderOptions options;
    if (!WebPAnimDecoderOptionsInit(&options)) {
        return error(StatusCode::Backend, "libwebp 动画解码器初始化失败");
    }
    options.color_mode = MODE_RGBA;
    options.use_threads = 0;

    WebPAnimDecoder* decoder = WebPAnimDecoderNew(&data, &options);
    if (decoder == nullptr) {
        return error(StatusCode::Decode, "动态 WebP 解码器无法解析该文件");
    }
    WebPAnimInfo info;
    if (!WebPAnimDecoderGetInfo(decoder, &info) || info.canvas_width == 0 ||
        info.canvas_height == 0) {
        WebPAnimDecoderDelete(decoder);
        return error(StatusCode::Decode, "动态 WebP 缺少画布信息");
    }

    const int width = static_cast<int>(info.canvas_width);
    const int height = static_cast<int>(info.canvas_height);
    const int edge = std::clamp(plan.edge > 0 ? plan.edge : 768, 64, kMaxFrameEdge);

    // 有时长（调用方给了时间窗或探测定档出 fps）时按时间挑帧；
    // 否则按帧序号等距挑帧。WebPAnimInfo 本身不提供总时长。
    const bool timed = end > start + 0.01 || plan.fps > 0.0;
    const double span = end > start + 0.01
                            ? end - start
                            : (plan.fps > 0.0 ? static_cast<double>(plan.count) / plan.fps
                                              : 1.0);
    std::vector<int64_t> time_targets;
    std::vector<size_t> index_targets;
    if (timed) {
        time_targets.reserve(static_cast<size_t>(plan.count));
        for (int i = 0; i < plan.count; ++i) {
            const double t =
                start + span * static_cast<double>(i) / static_cast<double>(plan.count);
            time_targets.push_back(static_cast<int64_t>(std::llround(t * 1000.0)));
        }
    } else {
        const size_t total = static_cast<size_t>(std::max<uint32_t>(info.frame_count, 1));
        index_targets.reserve(static_cast<size_t>(plan.count));
        for (int i = 0; i < plan.count; ++i) {
            index_targets.push_back(
                std::min(total - 1, static_cast<size_t>(i) * total /
                                        static_cast<size_t>(plan.count)));
        }
    }

    size_t next_target = 0;
    size_t frame_index = 0;
    bool have_last = false;
    Image last;
    while (WebPAnimDecoderHasMoreFrames(decoder)) {
        uint8_t* buffer = nullptr;
        int timestamp = 0;
        if (!WebPAnimDecoderGetNext(decoder, &buffer, &timestamp) || buffer == nullptr) {
            break;
        }
        Image image = copy_canvas(buffer, width, height);
        const auto matches = [&]() {
            if (timed) {
                return next_target < time_targets.size() &&
                       time_targets[next_target] <= timestamp;
            }
            return next_target < index_targets.size() &&
                   index_targets[next_target] == frame_index;
        };
        while (matches()) {
            Image emitted = image;
            const Status st = finalize_frame(&emitted, edge, handle);
            if (!st.ok()) {
                WebPAnimDecoderDelete(decoder);
                return st;
            }
            frames->push_back(std::move(emitted));
            ++next_target;
        }
        last = std::move(image);
        have_last = true;
        ++frame_index;
    }
    WebPAnimDecoderDelete(decoder);

    // 时间窗超过最后一帧（或帧数不足）时，用最后一帧补齐剩余目标帧。
    const size_t target_count = timed ? time_targets.size() : index_targets.size();
    while (next_target < target_count && have_last) {
        Image emitted = last;
        const Status st = finalize_frame(&emitted, edge, handle);
        if (!st.ok()) {
            frames->clear();
            return st;
        }
        frames->push_back(std::move(emitted));
        ++next_target;
    }

    if (frames->empty()) {
        return error(StatusCode::Decode, "动态 WebP 未解出任何帧");
    }
    return Status::success();
}

} // namespace selenode::media::detail
