// spleeter_check.cpp —— Spleeter 2stems 的数值回归。
//
// 用固定输入跑 SN 内核实现，与 tests/data/spleeter_golden.bin 抽样对比。golden 是
// 同一份确定性输入在 ONNX 参考实现下的输出，固化后即成为图结构与权重转换的判据，
// 运行期不依赖任何 ONNX 运行时。
#include <algorithm>
#include <cmath>
#include <cstdint>
#include <cstdio>
#include <string>
#include <vector>

#include "spleeter.h"

namespace {

constexpr int kFrames = selenode_audio::kSpleeterFrames;
constexpr int kBins  = selenode_audio::kSpleeterBins;
constexpr int kCh    = selenode_audio::kSpleeterChunks;

// 量级贴近真实 STFT 幅度谱（Hann 窗 4096 点、归一化音频，多数频点几十到几百），
// 用平方分布让少量频点占主导，避免 sigmoid 全程饱和把差异抹平。
std::vector<float> make_input() {
    std::vector<float> v((size_t) kFrames * kBins * kCh);
    uint32_t           s = 0x12345678u;
    for (size_t i = 0; i < v.size(); i++) {
        s = s * 1664525u + 1013904223u;
        const float r = (float) ((s >> 8) & 0xFFFFFF) / 16777216.0f;
        v[i]          = 400.0f * r * r;
    }
    return v;
}

}  // namespace

int main(int argc, char ** argv) {
    if (argc < 2) {
        fprintf(stderr, "用法: %s <spleeter.gguf> [golden.bin]\n", argv[0]);
        return 2;
    }
    const char * golden = argc > 2 ? argv[2] : "tests/data/spleeter_golden.bin";

    selenode_audio::SpleeterNet net;
    std::string                 err;
    if (!net.load(argv[1], 4, &err)) {
        fprintf(stderr, "[check] 装载失败: %s\n", err.c_str());
        return 1;
    }

    const std::vector<float> in = make_input();
    std::vector<float>       voc(in.size()), acc(in.size());
    if (!net.run(in.data(), voc.data(), acc.data(), &err)) {
        fprintf(stderr, "[check] 推理失败: %s\n", err.c_str());
        return 1;
    }

    size_t nan_count = 0;
    for (size_t i = 0; i < voc.size(); i++) {
        if (!std::isfinite(voc[i]) || !std::isfinite(acc[i])) {
            nan_count++;
        }
    }

    FILE * f = fopen(golden, "rb");
    if (!f) {
        fprintf(stderr, "[check] 读不到 golden: %s（已跳过数值对比）\n", golden);
        printf("{\"ok\":%s,\"nan\":%zu}\n", nan_count == 0 ? "true" : "false", nan_count);
        return nan_count == 0 ? 0 : 1;
    }
    uint32_t magic = 0, count = 0;
    if (fread(&magic, 4, 1, f) != 1 || magic != 0x53504C31u || fread(&count, 4, 1, f) != 1) {
        fclose(f);
        fprintf(stderr, "[check] golden 格式不对\n");
        return 1;
    }

    double max_rel = 0.0, sum_rel = 0.0, max_abs = 0.0;
    size_t compared = 0, over = 0;
    for (uint32_t k = 0; k < count; k++) {
        uint32_t idx;
        float    ref_v, ref_a;
        if (fread(&idx, 4, 1, f) != 1 || fread(&ref_v, 4, 1, f) != 1 || fread(&ref_a, 4, 1, f) != 1) {
            break;
        }
        if (idx >= in.size()) {
            continue;
        }
        const double dv      = std::fabs((double) voc[idx] - ref_v);
        const double da      = std::fabs((double) acc[idx] - ref_a);
        const double scale_v = std::max(1.0, (double) std::fabs(ref_v));
        const double scale_a = std::max(1.0, (double) std::fabs(ref_a));
        const double rel     = std::max(dv / scale_v, da / scale_a);
        max_abs              = std::max(max_abs, std::max(dv, da));
        max_rel              = std::max(max_rel, rel);
        sum_rel += rel;
        compared++;
        // 人声为主的频点才有意义：幅度过小的位置由 sigmoid 决定，误差没参考价值
        if (std::fabs(ref_v) >= 1.0f && rel > 0.05) {
            over++;
        }
    }
    fclose(f);

    const double mean_rel = compared ? sum_rel / (double) compared : 0.0;
    printf("{\"ok\":%s,\"compared\":%zu,\"max_rel\":%.6f,\"mean_rel\":%.6f,\"max_abs\":%.4f,"
           "\"over_5pct\":%zu,\"nan\":%zu}\n",
           (nan_count == 0 && over == 0) ? "true" : "false", compared, max_rel, mean_rel, max_abs,
           over, nan_count);
    return (nan_count == 0 && over == 0) ? 0 : 1;
}
