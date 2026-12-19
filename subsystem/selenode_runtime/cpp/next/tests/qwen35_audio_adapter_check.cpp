// Qwen3.5 audio connector contract check using synthetic F32 weights.
// This checks tensor layout/math only; it is not an ASR quality test.
#include "model/qwen35_audio_adapter.h"

#include <cmath>
#include <cstdio>
#include <cstdlib>
#include <string>
#include <vector>

using selenode::model::Qwen35AudioAdapter;

int main(int argc, char** argv) {
    if (argc != 2) {
        std::fprintf(stderr, "usage: qwen35_audio_adapter_check adapter.gguf\n");
        return 2;
    }
    Qwen35AudioAdapter adapter;
    auto status = adapter.load(argv[1], 4, 4, 2);
    if (!status.ok()) {
        std::fprintf(stderr, "load: %s\n", status.message.c_str());
        return 1;
    }
    const std::vector<float> input = {
        1, 0, 0, 0,
        0, 1, 0, 0,
    };
    std::vector<float> actual;
    status = adapter.project(input.data(), 2, 4, &actual);
    if (!status.ok()) {
        std::fprintf(stderr, "project: %s\n", status.message.c_str());
        return 1;
    }
    if (actual.size() != 8) {
        std::fprintf(stderr, "output size=%zu, want 8\n", actual.size());
        return 1;
    }
    // Fixture: first layer identity+bias, GELU; second layer identity and
    // zero bias. Exact expected values are computed with the same erf formula
    // only as a scalar reference, independently of graph operators.
    auto gelu = [](float x) {
        return 0.5f * x * (1.0f + std::erf(x / std::sqrt(2.0f)));
    };
    const std::vector<float> expected = {
        gelu(1.0f), gelu(0.0f), gelu(0.0f), gelu(0.0f),
        gelu(0.0f), gelu(1.0f), gelu(0.0f), gelu(0.0f),
    };
    for (size_t i = 0; i < expected.size(); ++i) {
        if (std::fabs(actual[i] - expected[i]) > 2e-5f) {
            std::fprintf(stderr, "mismatch[%zu] actual=%g expected=%g\n",
                         i, actual[i], expected[i]);
            return 1;
        }
    }
    std::printf("PASS qwen35 audio adapter dimensions=%d->%d tokens=2 values=%zu\n",
                adapter.source_dim(), adapter.target_dim(), actual.size());
    return 0;
}
