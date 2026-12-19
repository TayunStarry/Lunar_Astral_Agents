// 开发数值参考：已分词 token 序列 → 最后位置完整 F32 logits。
#include "model/qwen3.h"

#include <algorithm>
#include <cstdio>
#include <cstdlib>
#include <fstream>
#include <iterator>
#include <string>
#include <vector>

int main(int argc, char** argv) {
    if (argc != 4) {
        std::fprintf(stderr, "usage: qwen3_logits_dump model.gguf tokens.txt logits.f32\n");
        return 2;
    }
    std::vector<int32_t> tokens;
    {
        std::ifstream in(argv[2]);
        long v = 0;
        while (in >> v) tokens.push_back(static_cast<int32_t>(v));
    }
    if (tokens.empty()) {
        std::fprintf(stderr, "empty tokens\n");
        return 2;
    }
    selenode::channel::LoadConfig cfg;
    cfg.model_path = argv[1];
    const char* backend = std::getenv("SELENODE_BACKEND");
    cfg.backend = backend && *backend ? backend : "cpu";
    cfg.n_ctx = 4096;
    cfg.threads = 8;
    cfg.flash_attn = true;
    cfg.kv_k = "f16";
    cfg.kv_v = "f16";
    selenode::model::Qwen3Model model;
    auto st = model.load(cfg);
    if (!st.ok()) {
        std::fprintf(stderr, "load: %s\n", st.message.c_str());
        return 1;
    }
    std::vector<float> logits;
    st = model.compute_logits(tokens, &logits);
    if (!st.ok()) {
        std::fprintf(stderr, "forward: %s\n", st.message.c_str());
        return 1;
    }
    FILE* f = std::fopen(argv[3], "wb");
    if (!f) return 1;
    std::fwrite(logits.data(), sizeof(float), logits.size(), f);
    std::fclose(f);
    const int best = static_cast<int>(std::max_element(logits.begin(), logits.end()) - logits.begin());
    std::printf("{\"tokens\":%zu,\"vocab\":%zu,\"top1\":%d,\"top1_logit\":%.9f}\n",
                tokens.size(), logits.size(), best, logits[best]);
    return 0;
}
