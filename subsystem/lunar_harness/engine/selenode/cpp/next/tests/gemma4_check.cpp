// Gemma4 竖切验收：用 oracle 采集的 prompt token 跑贪心补全，逐 token 对照。
//
// 夹具格式（tests/baseline/gemma4_generation.txt）：
//   # prompt_tokens|expected_tokens
//   1,2,3|4,5,6
#include "selenode/model/gemma4.h"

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

} // namespace

int main(int argc, char** argv) {
    const char* model_path = argc > 1
                                 ? argv[1]
                                 : "local_data/models/primary_reasoning/"
                                   "gemma-4-12B-it-qat-UD-Q4_K_XL.gguf";
    const char* cases_path =
        argc > 2 ? argv[2]
                 : "subsystem/lunar_harness/engine/selenode/cpp/next/tests/baseline/"
                   "gemma4_generation.txt";
    const bool debug = argc > 3;

    std::vector<Case> cases;
    if (!load_cases(cases_path, &cases)) {
        return 1;
    }

    model::Gemma4Model m;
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
    // SELENODE_MTP_DRAFT 指向 gemma4-assistant 草稿头时启用投机解码，
    // 贪心输出必须与不开投机时逐 token 一致。
    if (const char* draft = std::getenv("SELENODE_MTP_DRAFT")) {
        cfg.draft_path = draft;
        cfg.spec_draft_max = 4;
        if (const char* k = std::getenv("SELENODE_MTP_K")) {
            cfg.spec_draft_max = std::atoi(k);
        }
    }

    std::printf("装载 %s\n", model_path);
    channel::Status st = m.load(cfg);
    if (!st.ok()) {
        std::printf("装载失败: %s\n", st.message.c_str());
        return 1;
    }
    std::printf("backend=%s\n", m.backend().c_str());
    std::printf("n_layers=%d n_embd=%d n_head=%d n_ctx=%d vocab=%d\n", m.config().n_layers,
                m.config().n_embd, m.config().n_head, m.config().n_ctx, m.config().n_vocab);
    std::printf("kv_k=%s kv_v=%s kv_bytes=%zu (%.2f MiB) bytes/token=%zu\n", cfg.kv_k.c_str(),
                cfg.kv_v.c_str(), m.kv_cache_bytes(),
                static_cast<double>(m.kv_cache_bytes()) / (1024.0 * 1024.0),
                m.kv_cache_bytes() / static_cast<size_t>(m.config().n_ctx));
    std::printf("mtp=%s\n", m.mtp_enabled() ? "on" : "off");

    // 压测入口：用文本 prompt 覆盖夹具，避免随机 token 一上来就撞 EOS。
    if (const char* chat_text = std::getenv("SELENODE_CHAT_TEXT")) {
        std::string rendered;
        // 与 ht_chat 一致：带上 add_generation_prompt，否则模板不会收尾出
        // <|turn>model\n，模型会直接吐 EOS。
        const std::string vars = std::string("{\"messages\":[{\"role\":\"user\",\"content\":\"") +
                                 chat_text + "\"}],\"add_generation_prompt\":true}";
        channel::Status cst = m.apply_chat_template(vars, &rendered);
        if (!cst.ok()) {
            std::printf("聊天模板渲染失败: %s\n", cst.message.c_str());
            return 1;
        }
        std::vector<int32_t> toks;
        const channel::Status tst = m.tokenize_ex(rendered, false, true, &toks);
        if (!tst.ok() || toks.empty()) {
            std::printf("聊天 prompt 分词失败: %s\n", tst.message.c_str());
            return 1;
        }
        const char* max_env = std::getenv("SELENODE_MAX_TOKENS");
        const int n = max_env != nullptr ? std::atoi(max_env) : 8;
        Case c;
        c.prompt = toks;
        c.expected.assign(static_cast<size_t>(n > 0 ? n : 8), 0);
        cases.assign(1, std::move(c));
        std::printf("prompt_tokens=");
        for (int32_t t : cases[0].prompt) {
            std::printf("%d,", t);
        }
        std::printf("\n");
    } else if (const char* prompt_text = std::getenv("SELENODE_PROMPT_TEXT")) {
        std::vector<int32_t> toks;
        // Gemma 系需要 BOS 起头；不带 BOS 时同一句话会落进不同的上下文。
        const channel::Status tst = m.tokenize_ex(prompt_text, true, true, &toks);
        if (!tst.ok() || toks.empty()) {
            std::printf("文本 prompt 分词失败: %s\n", tst.message.c_str());
            return 1;
        }
        const char* max_env = std::getenv("SELENODE_MAX_TOKENS");
        const int n = max_env != nullptr ? std::atoi(max_env) : 8;
        Case c;
        c.prompt = toks;
        c.expected.assign(static_cast<size_t>(n > 0 ? n : 8), 0);
        cases.assign(1, std::move(c));
        std::printf("prompt_tokens=");
        for (int32_t t : cases[0].prompt) {
            std::printf("%d,", t);
        }
        std::printf("\n");
    }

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
            std::printf("用例 %zu: PASS（%zu token，%.0f ms，draft %d/%d）\n", i,
                        result.tokens.size(), ms, result.draft_accepted, result.draft_proposed);
        } else {
            ++failures;
            std::printf("用例 %zu: FAIL（%zu/%zu token，%.0f ms）\n", i, result.tokens.size(),
                        cases[i].expected.size(), ms);
            if (mismatch < result.tokens.size() && mismatch < cases[i].expected.size()) {
                std::printf("  首个差异 @%zu: got %d want %d\n", mismatch,
                            result.tokens[mismatch], cases[i].expected[mismatch]);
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
