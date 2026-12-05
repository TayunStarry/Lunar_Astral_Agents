// Qwen3 竖切验收：用 oracle 采集的 prompt token 跑贪心补全，逐 token 对照。
//
// 夹具格式（tests/baseline/qwen3_generation.txt）：
//   # prompt_tokens|expected_tokens
//   1,2,3|4,5,6
#include "selenode/model/qwen3.h"

#include <algorithm>
#include <chrono>
#include <cmath>
#include <cstdio>
#include <cstdlib>
#include <fstream>
#include <sstream>
#include <string>
#include <utility>
#include <vector>

using namespace selenode;

namespace {

bool parse_ids(const std::string& text, std::vector<int32_t>* out) {
    out->clear();
    std::stringstream ss(text);
    std::string item;
    while (std::getline(ss, item, ',')) {
        if (item.empty()) {
            continue;
        }
        char* end = nullptr;
        const long v = std::strtol(item.c_str(), &end, 10);
        if (end == nullptr || *end != '\0') {
            return false;
        }
        out->push_back(static_cast<int32_t>(v));
    }
    return !out->empty();
}

struct Case {
    std::vector<int32_t> prompt;
    std::vector<int32_t> expected;
};

bool parse_floats(const std::string& text, std::vector<float>* out) {
    out->clear();
    std::stringstream ss(text);
    std::string item;
    while (std::getline(ss, item, ',')) {
        if (item.empty()) {
            continue;
        }
        char* end = nullptr;
        const float v = std::strtof(item.c_str(), &end);
        if (end == nullptr || *end != '\0') {
            return false;
        }
        out->push_back(v);
    }
    return !out->empty();
}

std::string strip_line(std::string line) {
    if (line.size() >= 3 && static_cast<unsigned char>(line[0]) == 0xEF &&
        static_cast<unsigned char>(line[1]) == 0xBB &&
        static_cast<unsigned char>(line[2]) == 0xBF) {
        line.erase(0, 3);
    }
    while (!line.empty() && (line.back() == '\r' || line.back() == ' ')) {
        line.pop_back();
    }
    return line;
}

bool load_cases(const char* path, std::vector<Case>* cases) {
    std::ifstream in(path);
    if (!in) {
        std::printf("无法读取夹具: %s\n", path);
        return false;
    }
    std::string line;
    while (std::getline(in, line)) {
        line = strip_line(std::move(line));
        if (line.empty() || line[0] == '#') {
            continue;
        }
        const size_t bar = line.find('|');
        if (bar == std::string::npos) {
            continue;
        }
        Case c;
        if (!parse_ids(line.substr(0, bar), &c.prompt) ||
            !parse_ids(line.substr(bar + 1), &c.expected)) {
            continue;
        }
        cases->push_back(std::move(c));
    }
    return !cases->empty();
}

} // namespace

int main(int argc, char** argv) {
    const char* model_path = argc > 1 ? argv[1]
                                      : "local_data/models/light_reasoning/"
                                        "Qwen3-0.6B-UD-Q4_K_XL.gguf";
    const char* cases_path =
        argc > 2 ? argv[2]
                 : "subsystem/lunar_harness/engine/selenode/cpp/next/tests/baseline/"
                   "qwen3_generation.txt";
    const bool debug = argc > 3;

    std::vector<Case> cases;
    if (!load_cases(cases_path, &cases)) {
        return 1;
    }

    model::Qwen3Model m;
    const char* backend_env = std::getenv("SELENODE_BACKEND");
    channel::LoadConfig cfg;
    cfg.backend = backend_env != nullptr ? backend_env : "cpu";
    cfg.model_path = model_path;
    cfg.n_ctx = 4096;
    cfg.n_batch = 512;
    cfg.n_ubatch = 512;
    cfg.threads = 8;
    if (const char* ctx_env = std::getenv("SELENODE_CTX")) {
        cfg.n_ctx = std::atoi(ctx_env);
    }
    const char* kvk_env = std::getenv("SELENODE_KV_K");
    const char* kvv_env = std::getenv("SELENODE_KV_V");
    cfg.kv_k = kvk_env != nullptr ? kvk_env : "f16";
    cfg.kv_v = kvv_env != nullptr ? kvv_env : "f16";
    cfg.flash_attn = true;

    std::printf("装载 %s\n", model_path);
    channel::Status st = m.load(cfg);
    if (!st.ok()) {
        std::printf("装载失败: %s\n", st.message.c_str());
        return 1;
    }
    std::printf("backend=%s\n", m.backend().c_str());
    std::printf("n_layers=%d n_embd=%d n_head=%d n_head_kv=%d head_dim=%d n_ctx=%d vocab=%d\n",
                m.config().n_layers, m.config().n_embd, m.config().n_head, m.config().n_head_kv,
                m.config().head_dim, m.config().n_ctx, m.config().n_vocab);
    std::printf("kv_k=%s kv_v=%s kv_bytes=%zu (%.2f MiB) bytes/token=%zu\n", cfg.kv_k.c_str(),
                cfg.kv_v.c_str(), m.kv_cache_bytes(),
                static_cast<double>(m.kv_cache_bytes()) / (1024.0 * 1024.0),
                m.kv_cache_bytes() / static_cast<size_t>(m.config().n_ctx));

    int failures = 0;
    int compared = 0;
    for (size_t i = 0; i < cases.size(); ++i) {
        if (debug) {
            std::vector<float> logits;
            const channel::Status dst = m.compute_logits(cases[i].prompt, &logits);
            if (!dst.ok()) {
                std::printf("用例 %zu 取 logits 失败: %s\n", i, dst.message.c_str());
                ++failures;
                continue;
            }
            std::vector<int32_t> order(logits.size());
            for (size_t k = 0; k < order.size(); ++k) {
                order[k] = static_cast<int32_t>(k);
            }
            std::partial_sort(order.begin(), order.begin() + 10, order.end(),
                              [&](int32_t a, int32_t b) { return logits[a] > logits[b]; });
            std::printf("用例 %zu top10:", i);
            for (int k = 0; k < 10; ++k) {
                std::printf(" %d(%.4f)", order[static_cast<size_t>(k)],
                            logits[static_cast<size_t>(order[static_cast<size_t>(k)])]);
            }
            const int32_t want = cases[i].expected.empty() ? -1 : cases[i].expected[0];
            int rank = -1;
            for (size_t k = 0; k < order.size(); ++k) {
                if (order[k] == want) {
                    rank = static_cast<int>(k);
                    break;
                }
            }
            std::printf("\n  期望首 token %d：rank=%d logit=%.4f\n", want, rank,
                        want >= 0 ? logits[static_cast<size_t>(want)] : 0.0f);
        }


        channel::GenerateRequest req;
        req.prompt_tokens = cases[i].prompt;
        req.max_tokens = static_cast<int>(cases[i].expected.size());
        req.sampling.temperature = 0.0f;
        req.sampling.top_k = 1;
        req.sampling.top_p = 1.0f;
        req.sampling.repeat_penalty = 1.0f;

        const auto t0 = std::chrono::steady_clock::now();
        channel::GenerateResult result;
        st = m.generate(req, &result);
        const auto t1 = std::chrono::steady_clock::now();
        const double ms =
            std::chrono::duration<double, std::milli>(t1 - t0).count();

        if (!st.ok()) {
            std::printf("用例 %zu 生成失败: %s\n", i, st.message.c_str());
            ++failures;
            continue;
        }

        size_t mismatch = result.tokens.size();
        for (size_t k = 0; k < result.tokens.size() && k < cases[i].expected.size(); ++k) {
            ++compared;
            if (result.tokens[k] != cases[i].expected[k]) {
                mismatch = k;
                break;
            }
        }
        if (mismatch == result.tokens.size() && result.tokens.size() == cases[i].expected.size()) {
            std::printf("用例 %zu: PASS（%zu token，%.0f ms）\n", i, result.tokens.size(), ms);
        } else {
            ++failures;
            std::printf("用例 %zu: FAIL（%zu/%zu token，%.0f ms）\n", i, result.tokens.size(),
                        cases[i].expected.size(), ms);
            if (mismatch < result.tokens.size() && mismatch < cases[i].expected.size()) {
                std::printf("  首个差异 @%zu: got %d want %d\n", mismatch, result.tokens[mismatch],
                            cases[i].expected[mismatch]);
                std::printf("  got : ");
                for (size_t k = 0; k < result.tokens.size(); ++k) {
                    std::printf("%d%s", result.tokens[k], k + 1 < result.tokens.size() ? "," : "");
                }
                std::printf("\n");
            }
        }
    }

    std::printf("\n用例 %zu，失败 %d，比对 token %d\n", cases.size(), failures, compared);

    if (argc > 5) {
        const char* emb_model = argv[4];
        const char* emb_cases = argv[5];
        model::Qwen3Model em;
        channel::LoadConfig ecfg = cfg;
        ecfg.model_path = emb_model;
        ecfg.embedding = true;
        ecfg.pooling = "mean";
        ecfg.normalize = true;

        std::printf("\n装载嵌入模型 %s\n", emb_model);
        const channel::Status est = em.load(ecfg);
        if (!est.ok()) {
            std::printf("嵌入模型装载失败: %s\n", est.message.c_str());
            return 1;
        }

        std::ifstream in(emb_cases);
        if (!in) {
            std::printf("无法读取嵌入夹具: %s\n", emb_cases);
            return 1;
        }
        double worst_cos = 1.0;
        int emb_checked = 0;
        int emb_failed = 0;
        std::string line;
        while (std::getline(in, line)) {
            line = strip_line(std::move(line));
            if (line.empty() || line[0] == '#') {
                continue;
            }
            const size_t bar = line.find('|');
            if (bar == std::string::npos) {
                continue;
            }
            std::vector<int32_t> tokens;
            std::vector<float> want;
            if (!parse_ids(line.substr(0, bar), &tokens) ||
                !parse_floats(line.substr(bar + 1), &want)) {
                continue;
            }
            channel::EmbeddingResult got;
            const channel::Status st = em.embed_tokens(tokens, &got);
            if (!st.ok()) {
                std::printf("嵌入失败: %s\n", st.message.c_str());
                ++emb_failed;
                continue;
            }
            if (got.values.size() != want.size()) {
                std::printf("嵌入维度不一致: got %zu want %zu\n", got.values.size(), want.size());
                ++emb_failed;
                continue;
            }
            double dot = 0.0, na = 0.0, nb = 0.0;
            for (size_t k = 0; k < want.size(); ++k) {
                dot += static_cast<double>(got.values[k]) * want[k];
                na += static_cast<double>(got.values[k]) * got.values[k];
                nb += static_cast<double>(want[k]) * want[k];
            }
            const double cosine = dot / std::sqrt(na * nb);
            worst_cos = std::min(worst_cos, cosine);
            ++emb_checked;
            const bool ok = cosine >= 0.9999;
            if (!ok) {
                ++emb_failed;
            }
            std::printf("嵌入用例 %d: cosine=%.7f %s\n", emb_checked, cosine, ok ? "PASS" : "FAIL");
        }
        std::printf("嵌入用例 %d，失败 %d，最差 cosine=%.7f\n", emb_checked, emb_failed, worst_cos);
        failures += emb_failed;
    }

    return failures == 0 ? 0 : 1;
}
