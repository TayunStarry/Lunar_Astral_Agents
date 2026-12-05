// Qwen3.5（Ternary-Bonsai 27B）竖切验收：用 oracle 采集的 prompt token 跑贪心补全，逐 token 对照。
//
// 夹具格式（tests/baseline/qwen35_generation.txt）：
//   # prompt_tokens|expected_tokens
//   1,2,3|4,5,6
#include "selenode/model/qwen35.h"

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
        "local_data/models/primary_reasoning/Ternary-Bonsai-2.5-27B-PTQ1_0-mtp.gguf";
    const char* cases_default =
        "subsystem/lunar_harness/engine/selenode/cpp/next/tests/baseline/qwen35_generation.txt";
    const char* model_path = argc > 1 ? argv[1] : model_default;
    const char* cases_path = argc > 2 ? argv[2] : cases_default;
    const bool debug = argc > 3;

    if (!file_exists(cases_path)) {
        std::printf("找不到夹具 %s\n", cases_path);
        return 1;
    }

    std::vector<Case> cases;
    if (!load_cases(cases_path, &cases)) {
        return 1;
    }

    model::Qwen35Model m;
    const char* backend_env = std::getenv("SELENODE_BACKEND");
    channel::LoadConfig cfg;
    cfg.backend = backend_env != nullptr ? backend_env : "cuda";
    cfg.model_path = model_path;
    cfg.n_ctx = 4096;
    cfg.n_batch = 512;
    cfg.n_ubatch = 512;
    cfg.threads = 8;
    if (const char* th = std::getenv("SELENODE_THREADS")) {
        cfg.threads = std::atoi(th);
    }
    if (const char* ctx_env = std::getenv("SELENODE_CTX")) {
        cfg.n_ctx = std::atoi(ctx_env);
    }
    const char* kvk_env = std::getenv("SELENODE_KV_K");
    const char* kvv_env = std::getenv("SELENODE_KV_V");
    cfg.kv_k = kvk_env != nullptr ? kvk_env : "f16";
    cfg.kv_v = kvv_env != nullptr ? kvv_env : "f16";
    cfg.flash_attn = true;
    const char* ngl_env = std::getenv("SELENODE_NGL");
    cfg.n_gpu_layers = ngl_env != nullptr ? std::atoi(ngl_env) : 99;
    const char* spec_env = std::getenv("SELENODE_SPEC_MAX");
    cfg.spec_draft_max = spec_env != nullptr ? std::atoi(spec_env) : 0;

    std::printf("装载 %s\n", model_path);
    channel::Status st = m.load(cfg);
    if (!st.ok()) {
        std::printf("装载失败: %s\n", st.message.c_str());
        return 1;
    }
    std::printf("backend=%s\n", m.backend().c_str());
    std::printf("layers=%d embd=%d head=%d head_kv=%d head_dim=%d ctx=%d vocab=%d mtp=%d\n",
                m.config().n_layers, m.config().n_embd, m.config().n_head,
                m.config().n_head_kv, m.config().head_dim, m.config().n_ctx, m.config().n_vocab,
                m.config().has_mtp ? 1 : 0);
    std::printf("kv_k=%s kv_v=%s kv_bytes=%zu (%.2f MiB) bytes/token=%zu\n", cfg.kv_k.c_str(),
                cfg.kv_v.c_str(), m.kv_cache_bytes(),
                static_cast<double>(m.kv_cache_bytes()) / (1024.0 * 1024.0),
                m.kv_cache_bytes() / static_cast<size_t>(m.config().n_ctx));

    // 压测入口：先测 prefill（只生成 1 token），再测 decode（N token）。
    if (std::getenv("SELENODE_BENCH") != nullptr) {
        const int target = [] {
            const char* e = std::getenv("SELENODE_BENCH_TOKENS");
            return e != nullptr ? std::atoi(e) : 512;
        }();
        const int n_decode = [] {
            const char* e = std::getenv("SELENODE_BENCH_DECODE");
            return e != nullptr ? std::atoi(e) : 64;
        }();
        std::string text;
        if (const char* custom = std::getenv("SELENODE_BENCH_TEXT")) {
            text = custom;
        } else {
            for (int i = 0; i < 256; ++i) {
                text += "夜色落在城市的玻璃上，月华把今天的对话一条条回想了一遍，"
                        "又想了想明天要做的事情。";
            }
        }
        std::vector<int32_t> toks;
        const bool add_special = std::getenv("SELENODE_ADD_SPECIAL") != nullptr;
        channel::Status tst = m.tokenize_ex(text, add_special, true, &toks);
        if (!tst.ok() || toks.empty()) {
            std::printf("压测分词失败: %s\n", tst.message.c_str());
            return 1;
        }
        if (static_cast<int>(toks.size()) > target) {
            toks.resize(static_cast<size_t>(target));
        }
        channel::GenerateRequest req;
        req.prompt_tokens = toks;
        req.max_tokens = 2;
        req.sampling.temperature = 0.0f;
        req.sampling.top_k = 1;
        req.sampling.top_p = 1.0f;
        {
            channel::GenerateResult warm;
            channel::Status warm_st = m.generate(req, &warm);
            if (!warm_st.ok()) {
                std::printf("warmup 失败: %s\n", warm_st.message.c_str());
                return 1;
            }
        }
        req.max_tokens = 1;
        const auto p0 = std::chrono::steady_clock::now();
        channel::GenerateResult r1;
        channel::Status st1 = m.generate(req, &r1);
        const auto p1 = std::chrono::steady_clock::now();
        if (!st1.ok()) {
            std::printf("prefill 失败: %s\n", st1.message.c_str());
            return 1;
        }
        const double prefill_ms = std::chrono::duration<double, std::milli>(p1 - p0).count();

        req.max_tokens = n_decode;
        const auto d0 = std::chrono::steady_clock::now();
        channel::GenerateResult r2;
        channel::Status st2 = m.generate(req, &r2);
        const auto d1 = std::chrono::steady_clock::now();
        if (!st2.ok()) {
            std::printf("decode 失败: %s\n", st2.message.c_str());
            return 1;
        }
        const double total_ms = std::chrono::duration<double, std::milli>(d1 - d0).count();
        const double decode_ms = total_ms - prefill_ms;
        const int got = static_cast<int>(r2.tokens.size());
        std::printf("BENCH prompt_tokens=%zu prefill_ms=%.1f prefill_tps=%.2f "
                    "decode_tokens=%d decode_ms=%.1f decode_tps=%.2f "
                    "draft=%d/%d\n",
                    toks.size(), prefill_ms,
                    prefill_ms > 0 ? static_cast<double>(toks.size()) / (prefill_ms / 1000.0) : 0.0,
                    got, decode_ms,
                    decode_ms > 0 ? static_cast<double>(got > 0 ? got - 1 : 0) / (decode_ms / 1000.0) : 0.0,
                    r2.draft_accepted, r2.draft_proposed);
        std::printf("TOKENS:");
        for (int32_t t : r2.tokens) {
            std::printf(" %d", t);
        }
        std::printf("\nPIECES:");
        for (int32_t t : r2.tokens) {
            std::string piece;
            if (m.token_piece(t, &piece).ok()) {
                std::printf("[%s]", piece.c_str());
            }
        }
        std::printf("\n");
        return 0;
    }

    // 压测入口：用文本 prompt 覆盖夹具，避免随机 token 一上来就撞 EOS。
    if (const char* prompt_text = std::getenv("SELENODE_PROMPT_TEXT")) {
        std::vector<int32_t> toks;
        const channel::Status tst = m.tokenize_ex(prompt_text, false, true, &toks);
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
            std::printf("用例 %zu: PASS（%zu token，%.0f ms，MTP draft %d/%d）\n", i,
                        result.tokens.size(), ms, result.draft_accepted, result.draft_proposed);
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
