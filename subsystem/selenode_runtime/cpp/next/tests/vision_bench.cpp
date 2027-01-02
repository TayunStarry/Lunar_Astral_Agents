// 视觉塔耗时基准：CPU 与 CUDA 两条路径在相同图片上的 encode_image 时间。
//
// 用法: vision_bench <mmproj.gguf> <backend: cpu|cuda> [width] [height] [repeats] [threads]
#include "model/qwen3vl_vision.h"

#include <chrono>
#include <cstdio>
#include <cstdlib>
#include <string>
#include <vector>

int main(int argc, char** argv) {
    std::setvbuf(stdout, nullptr, _IONBF, 0);
    if (argc < 3) {
        std::printf("用法: vision_bench <mmproj.gguf> <cpu|cuda> [width] [height] [repeats] [threads]\n");
        return 2;
    }
    const std::string mmproj = argv[1];
    const std::string backend = argv[2];
    const int width = argc > 3 ? std::atoi(argv[3]) : 1024;
    const int height = argc > 4 ? std::atoi(argv[4]) : 1024;
    const int repeats = argc > 5 ? std::atoi(argv[5]) : 2;
    const int threads = argc > 6 ? std::atoi(argv[6]) : 8;
    if (width <= 0 || height <= 0 || width * height <= 0) {
        std::printf("非法尺寸\n");
        return 2;
    }

    std::vector<uint8_t> rgb(static_cast<size_t>(width) * static_cast<size_t>(height) * 3);
    for (int y = 0; y < height; ++y) {
        for (int x = 0; x < width; ++x) {
            const size_t off = (static_cast<size_t>(y) * static_cast<size_t>(width) + static_cast<size_t>(x)) * 3;
            rgb[off] = static_cast<uint8_t>((x * 255) / (width > 1 ? width - 1 : 1));
            rgb[off + 1] = static_cast<uint8_t>((y * 255) / (height > 1 ? height - 1 : 1));
            rgb[off + 2] = static_cast<uint8_t>((x + y) & 0xFF);
        }
    }

    selenode::model::Qwen3VLVisionEncoder encoder;
    const auto load_start = std::chrono::steady_clock::now();
    const selenode::channel::Status st = encoder.load(mmproj, backend, threads);
    const double load_ms = std::chrono::duration<double, std::milli>(std::chrono::steady_clock::now() - load_start).count();
    if (!st.ok()) {
        std::printf("装载失败: %s\n", st.message.c_str());
        return 1;
    }
    std::printf("装载 %s（backend=%s，%dx%d，%d 线程）耗时 %.1f ms，feature_dim=%d\n",
                mmproj.c_str(), encoder.backend().c_str(), width, height, threads, load_ms,
                encoder.feature_dim());

    std::vector<float> out;
    int n_tokens = 0, grid_w = 0, grid_h = 0;
    for (int i = 0; i < repeats; ++i) {
        out.clear();
        const auto start = std::chrono::steady_clock::now();
        const selenode::channel::Status est = encoder.encode_image(rgb.data(), width, height, &out,
                                                                   &n_tokens, &grid_w, &grid_h);
        const double ms = std::chrono::duration<double, std::milli>(std::chrono::steady_clock::now() - start).count();
        if (!est.ok()) {
            std::printf("编码失败: %s\n", est.message.c_str());
            return 1;
        }
        std::printf("第 %d 次: %.1f ms（tokens=%d grid=%dx%d values=%zu）\n", i + 1, ms,
                    n_tokens, grid_w, grid_h, out.size());
    }
    encoder.unload();
    return 0;
}