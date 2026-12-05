// 图文前向数值验收：读取 token 序列与图像嵌入，输出最后一个位置的 top-k logits。
#include "selenode/model/gemma4.h"

#include <algorithm>
#include <cstdio>
#include <cstdlib>
#include <fstream>
#include <string>
#include <vector>

int main(int argc, char** argv) {
    if (argc < 7) {
        std::printf("usage: logits_check <model.gguf> <mmproj.gguf> <tokens.txt> <embd.bin> "
                    "<offset> <n_tokens> [topk]\n");
        return 2;
    }
    const int offset = std::atoi(argv[5]);
    const int n_tokens = std::atoi(argv[6]);
    const int topk = argc > 7 ? std::atoi(argv[7]) : 10;

    std::vector<int32_t> tokens;
    {
        std::ifstream in(argv[3]);
        long v = 0;
        while (in >> v) {
            tokens.push_back(static_cast<int32_t>(v));
        }
    }
    std::vector<float> values(static_cast<size_t>(n_tokens) * 3840);
    {
        std::ifstream in(argv[4], std::ios::binary);
        in.read(reinterpret_cast<char*>(values.data()),
                static_cast<std::streamsize>(values.size() * sizeof(float)));
        if (static_cast<size_t>(in.gcount()) != values.size() * sizeof(float)) {
            std::printf("embd 文件长度不符\n");
            return 1;
        }
    }

    selenode::channel::LoadConfig cfg;
    cfg.model_path = argv[1];
    cfg.mmproj_path = argv[2];
    const char* backend = std::getenv("SELENODE_BACKEND");
    cfg.backend = backend != nullptr && backend[0] != '\0' ? backend : "cpu";
    cfg.n_ctx = 4096;
    cfg.threads = 8;
    cfg.flash_attn = true;
    cfg.kv_k = "f16";
    cfg.kv_v = "f16";

    selenode::model::Gemma4Model model;
    const auto lst = model.load(cfg);
    if (!lst.ok()) {
        std::printf("装载失败: %s\n", lst.message.c_str());
        return 1;
    }
    std::printf("backend=%s vision=%d tokens=%zu\n", model.backend().c_str(),
                model.supports_vision() ? 1 : 0, tokens.size());

    std::vector<selenode::channel::MediaEmbedding> media;
    selenode::channel::MediaEmbedding item;
    item.token_offset = offset;
    item.n_tokens = n_tokens;
    item.values = std::move(values);
    media.push_back(std::move(item));

    std::vector<float> logits;
    const auto st = model.compute_logits(tokens, &logits, &media);
    if (!st.ok()) {
        std::printf("前向失败: %s\n", st.message.c_str());
        return 1;
    }
    std::vector<int> order(logits.size());
    for (size_t i = 0; i < logits.size(); ++i) {
        order[i] = static_cast<int>(i);
    }
    std::partial_sort(order.begin(), order.begin() + topk, order.end(),
                      [&](int a, int b) { return logits[static_cast<size_t>(a)] >
                                                   logits[static_cast<size_t>(b)]; });
    for (int k = 0; k < topk; ++k) {
        const int id = order[static_cast<size_t>(k)];
        std::printf("# top %d: %d(%.4f)\n", k, id, logits[static_cast<size_t>(id)]);
    }
    return 0;
}
