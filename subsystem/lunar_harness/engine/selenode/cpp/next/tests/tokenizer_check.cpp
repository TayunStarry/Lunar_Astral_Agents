// 分词器与文本嵌入验收：对照 oracle 采集的 token id 与嵌入向量。
//
// 夹具格式：
//   tokenize 模式：text|tokens        （text 内 \n \t \r \\ 以转义形式保存）
//   embedding 模式：text|embedding
//
// 用法：
//   tokenizer_check tokenize  <model.gguf> <qwen3_tokenize.txt>
//   tokenizer_check embedding <model.gguf> <qwen3_embedding_text.txt>
#include "selenode/foundation/gguf_file.h"
#include "selenode/model/bpe_tokenizer.h"
#include "selenode/model/qwen3.h"

#include <cmath>
#include <cstdio>
#include <cstdlib>
#include <fstream>
#include <sstream>
#include <string>
#include <vector>

using namespace selenode;

namespace {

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

std::string unescape(const std::string& text) {
    std::string out;
    out.reserve(text.size());
    for (size_t i = 0; i < text.size(); ++i) {
        if (text[i] != '\\' || i + 1 >= text.size()) {
            out.push_back(text[i]);
            continue;
        }
        const char next = text[++i];
        switch (next) {
            case 'n': out.push_back('\n'); break;
            case 't': out.push_back('\t'); break;
            case 'r': out.push_back('\r'); break;
            case '\\': out.push_back('\\'); break;
            default:
                out.push_back('\\');
                out.push_back(next);
                break;
        }
    }
    return out;
}

bool parse_ids(const std::string& text, std::vector<int32_t>* out) {
    out->clear();
    std::stringstream ss(text);
    std::string item;
    while (std::getline(ss, item, ',')) {
        if (item.empty()) {
            continue;
        }
        char* end = nullptr;
        const long value = std::strtol(item.c_str(), &end, 10);
        if (end == nullptr || *end != '\0') {
            return false;
        }
        out->push_back(static_cast<int32_t>(value));
    }
    return true;
}

bool parse_floats(const std::string& text, std::vector<float>* out) {
    out->clear();
    std::stringstream ss(text);
    std::string item;
    while (std::getline(ss, item, ',')) {
        if (item.empty()) {
            continue;
        }
        char* end = nullptr;
        const float value = std::strtof(item.c_str(), &end);
        if (end == nullptr || *end != '\0') {
            return false;
        }
        out->push_back(value);
    }
    return !out->empty();
}

struct Case {
    std::string text;
    std::vector<int32_t> tokens;
    std::vector<float> embedding;
};

bool load_cases(const char* path, bool embedding, std::vector<Case>* cases) {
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
        c.text = unescape(line.substr(0, bar));
        const std::string rest = line.substr(bar + 1);
        if (embedding) {
            if (!parse_floats(rest, &c.embedding)) {
                continue;
            }
        } else if (!parse_ids(rest, &c.tokens)) {
            continue;
        }
        cases->push_back(std::move(c));
    }
    return !cases->empty();
}

int run_tokenize(const char* model, const char* fixture) {
    std::vector<Case> cases;
    if (!load_cases(fixture, false, &cases)) {
        return 1;
    }

    std::string open_error;
    auto file = GgufFile::open(model, &open_error);
    if (!file) {
        std::printf("打开模型失败: %s\n", open_error.c_str());
        return 1;
    }
    std::string tokenizer_error;
    auto tokenizer = model::BpeTokenizer::load(*file, &tokenizer_error);
    if (!tokenizer) {
        std::printf("加载分词器失败: %s\n", tokenizer_error.c_str());
        return 1;
    }

    int failures = 0;
    for (size_t i = 0; i < cases.size(); ++i) {
        std::vector<int32_t> got;
        tokenizer->encode(cases[i].text, &got);
        if (got == cases[i].tokens) {
            std::printf("用例 %zu: PASS（%zu token）\n", i, got.size());
            continue;
        }
        ++failures;
        size_t diff = 0;
        while (diff < got.size() && diff < cases[i].tokens.size() &&
               got[diff] == cases[i].tokens[diff]) {
            ++diff;
        }
        std::printf("用例 %zu: FAIL（got %zu / want %zu，首个差异 @%zu）\n", i, got.size(),
                    cases[i].tokens.size(), diff);
        if (diff < got.size() && diff < cases[i].tokens.size()) {
            std::printf("  got[%zu]=%d want[%zu]=%d\n", diff, got[diff], diff,
                        cases[i].tokens[diff]);
        }
    }
    std::printf("分词用例 %zu 条，失败 %d 条\n", cases.size(), failures);
    return failures == 0 ? 0 : 1;
}

int run_embedding(const char* model, const char* fixture) {
    std::vector<Case> cases;
    if (!load_cases(fixture, true, &cases)) {
        return 1;
    }

    model::Qwen3Model qwen;
    channel::LoadConfig cfg;
    cfg.model_path = model;
    cfg.n_ctx = 4096;
    cfg.n_batch = 4096;
    cfg.n_ubatch = 512;
    cfg.threads = 8;
    cfg.embedding = true;
    cfg.pooling = "mean";
    cfg.normalize = true;
    const channel::Status st = qwen.load(cfg);
    if (!st.ok()) {
        std::printf("装载失败: %s\n", st.message.c_str());
        return 1;
    }

    int failures = 0;
    for (size_t i = 0; i < cases.size(); ++i) {
        channel::EmbeddingResult result;
        const channel::Status est = qwen.embed(cases[i].text, &result);
        if (!est.ok()) {
            std::printf("用例 %zu 嵌入失败: %s\n", i, est.message.c_str());
            ++failures;
            continue;
        }
        if (result.values.size() != cases[i].embedding.size()) {
            std::printf("用例 %zu: FAIL（维度 %zu vs %zu）\n", i, result.values.size(),
                        cases[i].embedding.size());
            ++failures;
            continue;
        }
        double dot = 0.0;
        double na = 0.0;
        double nb = 0.0;
        for (size_t k = 0; k < result.values.size(); ++k) {
            dot += static_cast<double>(result.values[k]) * cases[i].embedding[k];
            na += static_cast<double>(result.values[k]) * result.values[k];
            nb += static_cast<double>(cases[i].embedding[k]) * cases[i].embedding[k];
        }
        const double cosine = dot / (std::sqrt(na) * std::sqrt(nb));
        const bool pass = cosine >= 0.99999;
        std::printf("用例 %zu: %s（cosine=%.7f）\n", i, pass ? "PASS" : "FAIL", cosine);
        if (!pass) {
            ++failures;
        }
    }
    std::printf("嵌入用例 %zu 条，失败 %d 条\n", cases.size(), failures);
    return failures == 0 ? 0 : 1;
}

} // namespace

int main(int argc, char** argv) {
    if (argc < 4) {
        std::printf("用法: tokenizer_check <tokenize|embedding> <model.gguf> <fixture>\n");
        return 2;
    }
    const std::string mode = argv[1];
    if (mode == "tokenize") {
        return run_tokenize(argv[2], argv[3]);
    }
    if (mode == "embedding") {
        return run_embedding(argv[2], argv[3]);
    }
    std::printf("未知模式: %s\n", mode.c_str());
    return 2;
}
