// 开发数值参考：Qwen3-VL 视觉塔 raw RGB 输入 → 完整特征 F32。
// 每 token 布局为 [main4096, deepstack8, deepstack16, deepstack24]。
#include "model/qwen3vl_vision.h"

#include <cstdio>
#include <cstdlib>
#include <fstream>
#include <iterator>
#include <vector>

int main(int argc, char** argv) {
    if (argc != 6) {
        std::fprintf(stderr, "usage: qwen3vl_embedding_dump mmproj.gguf rgb.raw|--synthetic w h out.f32\n");
        return 2;
    }
    const int w = std::atoi(argv[3]);
    const int h = std::atoi(argv[4]);
    std::vector<uint8_t> rgb(static_cast<size_t>(w) * h * 3);
    if (std::string(argv[2]) == "--synthetic") {
        for (int y = 0; y < h; ++y) {
            for (int x = 0; x < w; ++x) {
                uint8_t* p = rgb.data() + (static_cast<size_t>(y) * w + x) * 3;
                p[0] = static_cast<uint8_t>((x * 17 + y * 3) & 255);
                p[1] = static_cast<uint8_t>((x * 5 + y * 19 + 40) & 255);
                p[2] = static_cast<uint8_t>((x * 11 + y * 7 + 90) & 255);
            }
        }
    } else {
        std::ifstream in(argv[2], std::ios::binary);
        rgb.assign(std::istreambuf_iterator<char>(in), {});
    }
    if (w <= 0 || h <= 0 || rgb.size() != static_cast<size_t>(w) * h * 3) {
        std::fprintf(stderr, "RGB size mismatch\n");
        return 2;
    }
    selenode::model::Qwen3VLVisionEncoder encoder;
    auto st = encoder.load(argv[1], "cpu", 8);
    if (!st.ok()) {
        std::fprintf(stderr, "load: %s\n", st.message.c_str());
        return 1;
    }
    std::vector<float> out;
    int tokens = 0, gw = 0, gh = 0;
    st = encoder.encode_image(rgb.data(), w, h, &out, &tokens, &gw, &gh);
    if (!st.ok()) {
        std::fprintf(stderr, "encode: %s\n", st.message.c_str());
        return 1;
    }
    FILE* f = std::fopen(argv[5], "wb");
    if (!f) return 1;
    std::fwrite(out.data(), sizeof(float), out.size(), f);
    std::fclose(f);
    std::printf("{\"tokens\":%d,\"grid_w\":%d,\"grid_h\":%d,\"feature_dim\":%d,\"floats\":%zu}\n",
                tokens, gw, gh, encoder.feature_dim(), out.size());
    return 0;
}
