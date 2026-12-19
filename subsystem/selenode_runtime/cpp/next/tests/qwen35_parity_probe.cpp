// Qwen3.5 rebuild Task 3 probe: official-template token parity and logits export.
#include "model/qwen35.h"
#include "nlohmann/json.hpp"

#include <algorithm>
#include <cstdio>
#include <cstdlib>
#include <fstream>
#include <string>
#include <vector>

namespace {

bool load_model(const char* path, selenode::model::Qwen35Model* model) {
    selenode::channel::LoadConfig cfg;
    cfg.backend = "cpu";
    cfg.model_path = path;
    cfg.n_ctx = 8192;
    cfg.n_batch = 512;
    cfg.n_ubatch = 512;
    cfg.threads = 8;
    if (const char* th = std::getenv("SELENODE_THREADS")) {
        cfg.threads = std::atoi(th);
    }
    cfg.flash_attn = true;
    cfg.kv_k = "f16";
    cfg.kv_v = "f16";
    cfg.n_gpu_layers = 0;
    auto st = model->load(cfg);
    if (!st.ok()) {
        std::fprintf(stderr, "load: %s\n", st.message.c_str());
        return false;
    }
    return true;
}

int run_template(const char* model_path, const char* cases_path, const char* out_path) {
    selenode::model::Qwen35Model model;
    if (!load_model(model_path, &model)) return 1;
    std::ifstream in(cases_path);
    if (!in) {
        std::fprintf(stderr, "open cases failed: %s\n", cases_path);
        return 1;
    }
    nlohmann::ordered_json results = nlohmann::ordered_json::array();
    int total = 0, passed = 0, text_matches = 0, id_matches = 0;
    std::string line;
    while (std::getline(in, line)) {
        if (line.empty()) continue;
        nlohmann::ordered_json c = nlohmann::ordered_json::parse(line);
        nlohmann::ordered_json vars;
        vars["messages"] = c.at("messages");
        vars["add_generation_prompt"] = c.value("add_generation_prompt", true);
        vars["enable_thinking"] = c.value("thinking", false);
        if (c.contains("tools")) vars["tools"] = c.at("tools");
        std::string rendered;
        auto st = model.apply_chat_template(vars.dump(), &rendered);
        bool text_ok = false, ids_ok = false;
        std::vector<int32_t> ids;
        std::string error;
        if (!st.ok()) {
            error = st.message;
        } else {
            text_ok = rendered == c.at("expected_text").get<std::string>();
            st = model.tokenize_ex(rendered, false, true, &ids);
            if (!st.ok()) {
                error = st.message;
            } else {
                const auto expected = c.at("expected_ids").get<std::vector<int32_t>>();
                ids_ok = expected == ids;
                if (!ids_ok) {
                    size_t k = 0;
                    while (k < expected.size() && k < ids.size() && expected[k] == ids[k]) ++k;
                    error = "first_id_mismatch=" + std::to_string(k) +
                            " expected=" + (k < expected.size() ? std::to_string(expected[k]) : "EOF") +
                            " actual=" + (k < ids.size() ? std::to_string(ids[k]) : "EOF");
                }
            }
        }
        const bool ok = text_ok && ids_ok;
        total++;
        if (text_ok) text_matches++;
        if (ids_ok) id_matches++;
        if (ok) passed++;
        nlohmann::ordered_json entry = {
            {"id", c.value("id", "")},
            {"ok", ok},
            {"text_match", text_ok},
            {"ids_match", ids_ok},
            {"expected_tokens", c.at("expected_ids").size()},
            {"actual_tokens", ids.size()},
            {"error", error},
        };
        if (!text_ok) entry["expected_text"] = c.at("expected_text");
        if (!text_ok) entry["rendered_text"] = rendered;
        results.push_back(entry);
        std::printf("%s %s tokens=%zu text=%d ids=%d %s\n",
                    c.value("id", "").c_str(), ok ? "PASS" : "FAIL", ids.size(),
                    text_ok ? 1 : 0, ids_ok ? 1 : 0, error.c_str());
    }
    nlohmann::ordered_json summary = {
        {"total", total}, {"passed", passed}, {"text_matches", text_matches},
        {"id_matches", id_matches}, {"cases", results},
    };
    std::ofstream out(out_path);
    if (!out) return 1;
    out << summary.dump(2) << "\n";
    std::printf("template total=%d passed=%d text=%d ids=%d\n",
                total, passed, text_matches, id_matches);
    return passed == total && total > 0 ? 0 : 1;
}

int run_logits(const char* model_path, const char* ids_path, const char* out_path) {
    std::ifstream tin(ids_path);
    if (!tin) {
        std::fprintf(stderr, "open ids failed: %s\n", ids_path);
        return 1;
    }
    std::vector<int32_t> tokens;
    long v = 0;
    while (tin >> v) tokens.push_back(static_cast<int32_t>(v));
    if (tokens.empty()) {
        std::fprintf(stderr, "empty token ids\n");
        return 1;
    }
    selenode::model::Qwen35Model model;
    if (!load_model(model_path, &model)) return 1;
    std::vector<float> logits;
    auto st = model.compute_logits(tokens, &logits);
    if (!st.ok()) {
        std::fprintf(stderr, "forward: %s\n", st.message.c_str());
        return 1;
    }
    FILE* f = std::fopen(out_path, "wb");
    if (!f) return 1;
    std::fprintf(f, "TOKENS");
    for (int32_t t : tokens) std::fprintf(f, " %d", t);
    std::fprintf(f, "\n");
    for (float x : logits) std::fprintf(f, "%.6f\n", x);
    std::fclose(f);
    const int best = static_cast<int>(std::max_element(logits.begin(), logits.end()) - logits.begin());
    std::printf("{\"tokens\":%zu,\"vocab\":%zu,\"top1\":%d,\"top1_logit\":%.9f}\n",
                tokens.size(), logits.size(), best, static_cast<double>(logits[best]));
    return 0;
}

}  // namespace

int main(int argc, char** argv) {
    if (argc < 2) {
        std::fprintf(stderr,
                     "usage:\n  qwen35_parity_probe template model.gguf cases.jsonl out.json\n"
                     "  qwen35_parity_probe logits model.gguf ids.txt out.logits.txt\n");
        return 2;
    }
    const std::string mode = argv[1];
    if (mode == "template" && argc == 5) {
        return run_template(argv[2], argv[3], argv[4]);
    }
    if (mode == "logits" && argc == 5) {
        return run_logits(argv[2], argv[3], argv[4]);
    }
    return 2;
}
