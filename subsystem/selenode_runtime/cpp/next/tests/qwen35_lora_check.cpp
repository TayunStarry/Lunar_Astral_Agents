// Synthetic Qwen3.5 LoRA layout/math check; not a trained adapter quality test.
#include "model/qwen35_lora.h"

#include "foundation/graph.h"
#include "operator/ops.h"

#include <cmath>
#include <cstdio>
#include <cstring>
#include <vector>

using selenode::Context;
using selenode::DType;
using selenode::Graph;
using selenode::Tensor;
using selenode::model::Qwen35LoraAdapter;
using selenode::model::Qwen35LoraTarget;

int main(int argc, char** argv) {
    if (argc != 2) {
        std::fprintf(stderr, "usage: qwen35_lora_check adapter.gguf\n");
        return 2;
    }
    const std::vector<Qwen35LoraTarget> targets = {
        {0, "blk.0.attn_q.weight", 4, 3},
    };
    Qwen35LoraAdapter adapter;
    auto status = adapter.load(argv[1], targets, 2);
    if (!status.ok()) {
        std::fprintf(stderr, "load: %s\n", status.message.c_str());
        return 1;
    }
    if (adapter.applied_targets() != 1 || adapter.rank() != 2) {
        std::fprintf(stderr, "unexpected targets=%d rank=%d\n",
                     adapter.applied_targets(), adapter.rank());
        return 1;
    }

    Context ctx(16ull << 20, false);
    Tensor x = ctx.create_2d(DType::F32, 4, 2, "x");
    const std::vector<float> input = {
        1, 2, 0, -1,
        0, 1, 3, 2,
    };
    std::memcpy(x.data(), input.data(), input.size() * sizeof(float));
    Tensor w = ctx.create_2d(DType::F32, 4, 3, "w");
    const std::vector<float> base_w = {
        1, 0, 0, 0,
        0, 1, 0, 0,
        0, 0, 1, 0,
    };
    std::memcpy(w.data(), base_w.data(), base_w.size() * sizeof(float));
    Tensor base = selenode::op::matmul(ctx, w, x, "base");
    Tensor actual = adapter.apply(ctx, targets[0].name, x, base, 2);
    Graph graph(ctx);
    if (!graph.compute({actual}, 2)) {
        std::fprintf(stderr, "graph compute failed\n");
        return 1;
    }

    // A columns/rows and B are fixed in the fixture. Compute the scalar
    // reference independently from the graph: rank 2, scale 0.25.
    const std::vector<float> a = {
        // rank 0: x0 + x2; rank 1: x1 + x2 (GGUF input dimension contiguous).
        1, 0, 1, 0,
        0, 1, 1, 0,
    };
    const std::vector<float> b = {
        // output 0 = r0; output 1 = r1; output 2 = r0 + r1.
        1, 0,
        0, 1,
        1, 1,
    };
    const std::vector<float> xv(input.begin(), input.end());
    for (int t = 0; t < 2; ++t) {
        float ax[2] = {0, 0};
        for (int r = 0; r < 2; ++r) {
            for (int i = 0; i < 4; ++i) {
                ax[r] += a[static_cast<size_t>(r) * 4 + i] * xv[static_cast<size_t>(t) * 4 + i];
            }
        }
        for (int o = 0; o < 3; ++o) {
            float delta = 0;
            for (int r = 0; r < 2; ++r) {
                delta += b[static_cast<size_t>(o) * 2 + r] * ax[r];
            }
            const float expected = xv[static_cast<size_t>(t) * 4 + o] + 0.25f * delta;
            const float got = static_cast<float*>(actual.data())[static_cast<size_t>(t) * 3 + o];
            if (std::fabs(got - expected) > 2e-5f) {
                std::fprintf(stderr, "mismatch t=%d o=%d got=%g expected=%g\n",
                             t, o, got, expected);
                return 1;
            }
        }
    }
    std::printf("PASS qwen35 lora id=%s rank=%d targets=%d scale=%g fingerprint=%s\n",
                adapter.id().c_str(), adapter.rank(), adapter.applied_targets(),
                adapter.scale(), adapter.fingerprint().c_str());
    return 0;
}
