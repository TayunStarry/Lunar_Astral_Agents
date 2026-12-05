// Qwen3-VL 文本竖切验收：用 oracle 采集的 prompt token 跑贪心补全，逐 token 对照。
//
// 夹具格式（tests/baseline/qwen3vl_generation.txt）：
//   # prompt_tokens|expected_tokens
//   1,2,3|4,5,6
#include "selenode/model/qwen3vl.h"

#include <algorithm>
#include <chrono>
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

bool file_exists(const char* path) {
    std::ifstream in(path);
    return static_cast<bool>(in);
}

} // namespace

int main(int argc, char** argv) {
    const char* model_default =
        "local_data/models/image_generation/Qwen3-VL-8B-Instruct-Q4_K_M.gguf";
    const char* cases_default =
        "subsystem/lunar_harness/engine/selenode/cpp/next/tests/baseline/qwen3vl_generation.txt";
    const char* model_path = argc > 1 ? argv[1] : model_default;
    const char* cases_path = argc > 2 ? argv[2] : cases_default;
    const bool debug = argc > 3;
    const bool recompute = std::getenv("VL_RECOMPUTE") != nullptr;

    if (!file_exists(cases_path)) {
        std::printf("找不到夹具 %s\n", cases_path);
        return 1;
    }

    std::vector<Case> cases;
    if (!load_cases(cases_path, &cases)) {
        return 1;
    }

    model::Qwen3VLModel m;
    const char* backend_env = std::getenv("SELENODE_BACKEND");
    channel::LoadConfig cfg;
    cfg.backend = backend_env != nullptr ? backend_env : "cuda";
    cfg.model_path = model_path;
    cfg.n_ctx = 4096;
    cfg.n_batch = 512;
    cfg.n_ubatch = 512;
    cfg.threads = 8;
    cfg.kv_k = "f16";
    cfg.kv_v = "f16";
    cfg.flash_attn = true;

    std::printf("装载 %s\n", model_path);
    channel::Status st = m.load(cfg);
    if (!st.ok()) {
        std::printf("装载失败: %s\n", st.message.c_str());
        return 1;
    }
    std::printf("backend=%s\n", m.backend().c_str());
    std::printf("layers=%d embd=%d head=%d head_kv=%d head_dim=%d ctx=%d vocab=%d deepstack=%d\n",
                m.config().n_layers, m.config().n_embd, m.config().n_head,
                m.config().n_head_kv, m.config().head_dim, m.config().n_ctx, m.config().n_vocab,
                m.config().n_deepstack);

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

            // 再取「prompt + 前 22 个期望 token」的下一个位置，定位分叉处的 logit 间隙。
            if (cases[i].expected.size() > 22) {
                std::vector<int32_t> prefix = cases[i].prompt;
                prefix.insert(prefix.end(), cases[i].expected.begin(),
                              cases[i].expected.begin() + 22);
                std::vector<float> deep;
                if (m.compute_logits(prefix, &deep).ok()) {
                    std::vector<int32_t> ord(deep.size());
                    for (size_t k = 0; k < ord.size(); ++k) {
                        ord[k] = static_cast<int32_t>(k);
                    }
                    std::partial_sort(ord.begin(), ord.begin() + 5, ord.end(),
                                      [&](int32_t a, int32_t b) { return deep[a] > deep[b]; });
                    std::printf("  @22 top5:");
                    for (int k = 0; k < 5; ++k) {
                        std::printf(" %d(%.4f)", ord[static_cast<size_t>(k)],
                                    deep[static_cast<size_t>(ord[static_cast<size_t>(k)])]);
                    }
                    std::printf(" 期望 %d logit=%.4f\n", cases[i].expected[22],
                                deep[static_cast<size_t>(cases[i].expected[22])]);
                }
            }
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
        if (recompute) {
            // 诊断模式：每步用整段前缀重算 logits，绕开增量 KV。
            std::vector<int32_t> prefix = cases[i].prompt;
            for (int step = 0; step < req.max_tokens; ++step) {
                std::vector<float> step_logits;
                const channel::Status lst = m.compute_logits(prefix, &step_logits);
                if (!lst.ok()) {
                    break;
                }
                int32_t best = 0;
                for (size_t k = 1; k < step_logits.size(); ++k) {
                    if (step_logits[k] > step_logits[static_cast<size_t>(best)]) {
                        best = static_cast<int32_t>(k);
                    }
                }
                result.tokens.push_back(best);
                prefix.push_back(best);
                if (best == m.config().eos_token) {
                    break;
                }
            }
            st = channel::Status::success();
        } else {
            st = m.generate(req, &result);
        }
        const auto t1 = std::chrono::steady_clock::now();
        const double ms = std::chrono::duration<double, std::milli>(t1 - t0).count();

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
                    std::printf("%d%s", result.tokens[k],
                                k + 1 < result.tokens.size() ? "," : "");
                }
                std::printf("\n");
            }
        }
    }

    std::printf("\n用例 %zu，失败 %d，比对 token %d\n", cases.size(), failures, compared);
    return failures == 0 ? 0 : 1;
}
