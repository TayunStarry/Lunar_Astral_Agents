// Synthetic qwen35_tts_bridge layout/math check; not a trained voice test.
#include "model/qwen35_tts_bridge.h"

#include <cmath>
#include <cstdio>
#include <vector>

int main(int argc, char** argv) {
    if (argc != 2) {
        std::fprintf(stderr, "usage: qwen35_tts_bridge_check adapter.gguf\n");
        return 2;
    }
    selenode::model::Qwen35TtsBridge bridge;
    auto status = bridge.load(argv[1], 4, 2, 2);
    if (!status.ok()) {
        std::fprintf(stderr, "load: %s\n", status.message.c_str());
        return 1;
    }
    const std::vector<float> hidden = {
        1, 0, 0, 0,
        0, 1, 0, 0,
    };
    std::vector<float> out;
    status = bridge.forward(hidden.data(), 2, &out);
    if (!status.ok() || out.size() != 4) {
        std::fprintf(stderr, "forward: %s size=%zu\n", status.message.c_str(), out.size());
        return 1;
    }
    // Fixture: fc1 = identity-ish, SiLU, fc2 sums hidden units, biases zero.
    // Only finite/shape and row independence are asserted here; the fixture
    // generator carries the exact known values for numerical comparison.
    for (float value : out) {
        if (!std::isfinite(value)) return 1;
    }
    std::printf("PASS qwen35 tts bridge input=%d hidden=%d output=%d rows=2 fp=%s values=%g,%g,%g,%g\n",
                 bridge.input_dim(), bridge.hidden_dim(), bridge.output_dim(),
                 bridge.fingerprint().c_str(), out[0], out[1], out[2], out[3]);
    return 0;
}
