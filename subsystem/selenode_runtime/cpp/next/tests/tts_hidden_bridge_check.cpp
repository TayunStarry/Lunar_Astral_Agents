// T7 最小外部文本条件检查：不做 TTS 全量合成，也不验证可听性。
// 用同一批 text token 的原生 embedding 作为外部 f32 输入，外部路径必须与
// text_embd lookup -> fc1 -> SiLU -> fc2 的默认路径逐值一致；同时检查
// role[0:3]、first[3]、trailing[4:] 与末尾 EOS 布局及严格尺寸校验。
#include "model/tts/qwen3/tts_transformer.h"

#include <algorithm>
#include <cctype>
#include <cerrno>
#include <cmath>
#include <cstddef>
#include <cstdint>
#include <cstdio>
#include <cstdlib>
#include <filesystem>
#include <fstream>
#include <iomanip>
#include <limits>
#include <sstream>
#include <string>
#include <utility>
#include <vector>

#ifdef _WIN32
#include <stdlib.h>
#endif

using namespace qwen3_tts;

namespace qwen3_tts {
struct TTSHiddenBridgeTestAccess {
    static tts_transformer_model& model(TTSTransformer& t) { return t.model_; }

    static bool validate(TTSTransformer& t, const TTSTransformer::ExternalTextCondition* cond,
                         int32_t n) {
        return t.validate_external_text(cond, n);
    }

    static bool project(TTSTransformer& t, const int32_t* tokens, int32_t n,
                        std::vector<float>& out, const float* external = nullptr) {
        return t.project_text_tokens(tokens, n, out, external);
    }

    static bool embedding_row(TTSTransformer& t, int32_t token, float* out) {
        return t.lookup_single_embedding_row(t.model_.text_embd, token, out);
    }

    static bool prefill(TTSTransformer& t, const int32_t* tokens, int32_t n,
                        const float* speaker, std::vector<float>& prefill,
                        std::vector<float>& trailing, std::vector<float>& pad,
                        const float* external) {
        return t.build_prefill_graph(tokens, n, speaker, -1, prefill, trailing, pad, nullptr, 0,
                                     external);
    }

    static bool build_prefill(TTSTransformer& t, const int32_t* tokens, int32_t n,
                              const float* speaker, int32_t language,
                              std::vector<float>& prefill, std::vector<float>& trailing,
                              std::vector<float>& pad) {
        return t.build_prefill_graph(tokens, n, speaker, language, prefill, trailing, pad, nullptr,
                                     0, nullptr);
    }

    static bool forward_prefill(TTSTransformer& t, const float* prefill, int32_t n,
                                std::vector<float>& hidden, std::vector<float>& logits) {
        return t.forward_prefill(prefill, n, 0, hidden, &logits);
    }
};
} // namespace qwen3_tts

namespace {

int failures = 0;

void check(bool ok, const std::string& what) {
    if (!ok) {
        std::printf("FAIL: %s\n", what.c_str());
        ++failures;
    }
}

double max_diff(const std::vector<float>& a, const std::vector<float>& b) {
    if (a.size() != b.size()) return INFINITY;
    double d = 0.0;
    for (size_t i = 0; i < a.size(); ++i) {
        d = std::max(d, static_cast<double>(std::fabs(a[i] - b[i])));
    }
    return d;
}

double row_diff(const std::vector<float>& a, const std::vector<float>& b, int row, int width) {
    if (row < 0 || a.size() != b.size() ||
        static_cast<size_t>((row + 1) * width) > a.size()) {
        return INFINITY;
    }
    const size_t begin = static_cast<size_t>(row) * width;
    double d = 0.0;
    for (int i = 0; i < width; ++i) {
        d = std::max(d, static_cast<double>(std::fabs(a[begin + i] - b[begin + i])));
    }
    return d;
}

std::string find_default_model() {
    const std::filesystem::path candidates[] = {
        "local_data/models/speech_generation/Qwen3-tts-0.6b-q8_0.gguf",
        "../local_data/models/speech_generation/Qwen3-tts-0.6b-q8_0.gguf",
    };
    for (const auto& p : candidates) {
        if (std::filesystem::is_regular_file(p)) return p.string();
    }
    return {};
}

std::string trim_copy(const std::string& value) {
    size_t begin = 0;
    while (begin < value.size() &&
           std::isspace(static_cast<unsigned char>(value[begin])) != 0) {
        ++begin;
    }
    size_t end = value.size();
    while (end > begin && std::isspace(static_cast<unsigned char>(value[end - 1])) != 0) {
        --end;
    }
    return value.substr(begin, end - begin);
}

bool parse_int32(const std::string& text, int32_t& result) {
    if (text.empty()) return false;
    errno = 0;
    char* end = nullptr;
    const long value = std::strtol(text.c_str(), &end, 10);
    if (errno != 0 || end != text.c_str() + text.size() ||
        value < std::numeric_limits<int32_t>::min() ||
        value > std::numeric_limits<int32_t>::max()) {
        return false;
    }
    result = static_cast<int32_t>(value);
    return true;
}

bool parse_tokens(const char* raw, std::vector<int32_t>& tokens) {
    if (raw == nullptr || *raw == '\0') return false;
    std::stringstream input(raw);
    std::string item;
    while (std::getline(input, item, ',')) {
        int32_t token = 0;
        if (!parse_int32(trim_copy(item), token)) return false;
        tokens.push_back(token);
    }
    return !tokens.empty();
}

bool read_f32(const std::string& path, size_t expected, std::vector<float>& values) {
    std::ifstream input(path, std::ios::binary | std::ios::ate);
    if (!input) return false;
    const std::streamoff bytes = input.tellg();
    if (bytes < 0 || static_cast<uintmax_t>(bytes) != expected * sizeof(float)) return false;
    input.seekg(0, std::ios::beg);
    values.resize(expected);
    if (expected > 0) {
        input.read(reinterpret_cast<char*>(values.data()),
                   static_cast<std::streamsize>(expected * sizeof(float)));
    }
    return static_cast<bool>(input);
}

bool write_f32(const std::string& path, const std::vector<float>& values) {
    std::ofstream output(path, std::ios::binary | std::ios::trunc);
    if (!output) return false;
    if (!values.empty()) {
        output.write(reinterpret_cast<const char*>(values.data()),
                     static_cast<std::streamsize>(values.size() * sizeof(float)));
    }
    output.close();
    return static_cast<bool>(output);
}

int run_prefill_oracle(TTSTransformer& tts, const std::string& output_prefix) {
    if (output_prefix.empty()) {
        std::fprintf(stderr, "oracle: TTS_ORACLE_OUT 不能为空\n");
        return 2;
    }
    const char* raw_tokens = std::getenv("TTS_ORACLE_TOKENS");
    std::vector<int32_t> tokens;
    if (!parse_tokens(raw_tokens, tokens) ||
        tokens.size() > static_cast<size_t>(std::numeric_limits<int32_t>::max())) {
        std::fprintf(stderr, "oracle: TTS_ORACLE_TOKENS 必须是逗号分隔的 int32 token 序列\n");
        return 2;
    }

    int32_t language = 2055;
    if (const char* raw_language = std::getenv("TTS_ORACLE_LANGUAGE");
        raw_language != nullptr && *raw_language != '\0' &&
        !parse_int32(raw_language, language)) {
        std::fprintf(stderr, "oracle: 非法 TTS_ORACLE_LANGUAGE=%s\n", raw_language);
        return 2;
    }

    const auto& model = TTSHiddenBridgeTestAccess::model(tts);
    const int32_t hidden = model.config.hidden_size;
    std::vector<float> speaker;
    if (const char* speaker_path = std::getenv("TTS_ORACLE_SPEAKER");
        speaker_path != nullptr && *speaker_path != '\0') {
        if (!read_f32(speaker_path, static_cast<size_t>(hidden), speaker)) {
            std::fprintf(stderr, "oracle: speaker 必须是 %d 个 F32: %s\n", hidden, speaker_path);
            return 2;
        }
    }

    std::vector<float> prefill, trailing, pad, hidden_out, logits;
    if (!TTSHiddenBridgeTestAccess::build_prefill(
            tts, tokens.data(), static_cast<int32_t>(tokens.size()),
            speaker.empty() ? nullptr : speaker.data(), language, prefill, trailing, pad)) {
        std::fprintf(stderr, "oracle: build_prefill_graph 失败: %s\n", tts.get_error().c_str());
        return 1;
    }

    if (hidden <= 0 || prefill.empty() || prefill.size() % static_cast<size_t>(hidden) != 0) {
        std::fprintf(stderr, "oracle: 非法 prefill 形状 hidden=%d elems=%zu\n", hidden,
                     prefill.size());
        tts.unload_model();
        return 1;
    }
    const int64_t prefill_rows = static_cast<int64_t>(prefill.size() / hidden);
    if (prefill_rows > std::numeric_limits<int32_t>::max() - 32) {
        std::fprintf(stderr, "oracle: prefill 太长: %lld\n",
                     static_cast<long long>(prefill_rows));
        tts.unload_model();
        return 2;
    }
    const int32_t prefill_len = static_cast<int32_t>(prefill_rows);
    if (!tts.init_kv_cache(prefill_len + 32)) {
        std::fprintf(stderr, "oracle: init_kv_cache 失败: %s\n", tts.get_error().c_str());
        return 1;
    }
    tts.clear_kv_cache();
    if (!TTSHiddenBridgeTestAccess::forward_prefill(tts, prefill.data(), prefill_len, hidden_out,
                                                    logits)) {
        std::fprintf(stderr, "oracle: forward_prefill 失败: %s\n", tts.get_error().c_str());
        tts.clear_kv_cache();
        tts.unload_model();
        return 1;
    }
    tts.clear_kv_cache();

    if (hidden_out.size() != prefill.size() || logits.empty() ||
        logits.size() != static_cast<size_t>(model.config.codec_vocab_size)) {
        std::fprintf(stderr, "oracle: 非法输出形状 hidden_elems=%zu logits=%zu vocab=%d\n",
                     hidden_out.size(), logits.size(), model.config.codec_vocab_size);
        tts.unload_model();
        return 1;
    }

    const std::vector<std::pair<const char*, const std::vector<float>*>> arrays = {
        {"prefill", &prefill}, {"trailing", &trailing}, {"pad", &pad},
        {"hidden", &hidden_out}, {"logits", &logits},
    };
    for (const auto& [name, values] : arrays) {
        const std::string path = output_prefix + "." + name + ".f32";
        if (!write_f32(path, *values)) {
            std::fprintf(stderr, "oracle: 写入失败: %s\n", path.c_str());
            tts.unload_model();
            return 1;
        }
    }

    std::vector<std::pair<int32_t, float>> ranked;
    ranked.reserve(logits.size());
    for (size_t i = 0; i < logits.size(); ++i) {
        ranked.emplace_back(static_cast<int32_t>(i), logits[i]);
    }
    const size_t top_count = std::min<size_t>(10, ranked.size());
    std::partial_sort(
        ranked.begin(), ranked.begin() + static_cast<std::ptrdiff_t>(top_count), ranked.end(),
        [](const auto& a, const auto& b) {
            if (a.second != b.second) return a.second > b.second;
            return a.first < b.first;
        });

    const std::string json_path = output_prefix + ".json";
    std::ofstream json(json_path, std::ios::trunc);
    if (!json) {
        std::fprintf(stderr, "oracle: 写入失败: %s\n", json_path.c_str());
        tts.unload_model();
        return 1;
    }
    json << std::setprecision(std::numeric_limits<float>::max_digits10);
    json << "{\n";
    json << "  \"n_tokens\": " << tokens.size() << ",\n";
    json << "  \"prefill_len\": " << prefill_len << ",\n";
    json << "  \"trailing_len\": " << trailing.size() / hidden << ",\n";
    json << "  \"pad_len\": " << pad.size() / hidden << ",\n";
    json << "  \"hidden\": " << hidden << ",\n";
    json << "  \"hidden_rows\": " << hidden_out.size() / hidden << ",\n";
    json << "  \"vocab\": " << logits.size() << ",\n";
    json << "  \"argmax\": " << (top_count > 0 ? ranked[0].first : -1) << ",\n";
    json << "  \"argmax_logit\": " << (top_count > 0 ? ranked[0].second : 0.0f) << ",\n";
    json << "  \"language\": " << language << ",\n";
    json << "  \"speaker\": " << (speaker.empty() ? "null" : "\"provided\"") << ",\n";
    json << "  \"tokens\": [";
    for (size_t i = 0; i < tokens.size(); ++i) {
        if (i != 0) json << ", ";
        json << tokens[i];
    }
    json << "],\n";
    json << "  \"top10\": [\n";
    for (size_t i = 0; i < top_count; ++i) {
        json << "    {\"id\": " << ranked[i].first << ", \"logit\": " << ranked[i].second << '}';
        if (i + 1 != top_count) json << ',';
        json << '\n';
    }
    json << "  ]\n";
    json << "}\n";
    json.close();
    if (!json) {
        std::fprintf(stderr, "oracle: JSON 写入失败: %s\n", json_path.c_str());
        tts.unload_model();
        return 1;
    }

    std::printf("oracle prefill_len=%d hidden=%d vocab=%zu argmax=%d logit=%.9f json=%s\n",
                prefill_len, hidden, logits.size(), ranked[0].first, ranked[0].second,
                json_path.c_str());
    tts.unload_model();
    return 0;
}

} // namespace

int main(int argc, char** argv) {
#ifdef _WIN32
    _putenv("QWEN3_TTS_BACKEND=cpu");
#else
    setenv("QWEN3_TTS_BACKEND", "cpu", 1);
#endif
    const char* oracle_out = std::getenv("TTS_ORACLE_OUT");
    const char* oracle_model = std::getenv("TTS_ORACLE_MODEL");
    std::string model_path;
    if (oracle_out != nullptr && oracle_model != nullptr && *oracle_model != '\0') {
        model_path = oracle_model;
    } else {
        model_path = argc > 1 ? argv[1] : find_default_model();
    }
    if (model_path.empty() || !std::filesystem::is_regular_file(model_path)) {
        if (oracle_out != nullptr) {
            std::fprintf(stderr, "oracle: 模型文件不存在: %s\n", model_path.c_str());
            return 2;
        }
        std::printf("SKIP: 未提供 Qwen3-TTS GGUF（argv[1]），未执行权重数值检查\n");
        return 0;
    }

    TTSTransformer tts;
    if (!tts.load_model(model_path)) {
        std::printf("FAIL: 装载 TTS 失败: %s\n", tts.get_error().c_str());
        return 1;
    }
    if (oracle_out != nullptr) return run_prefill_oracle(tts, oracle_out);

    auto& model = TTSHiddenBridgeTestAccess::model(tts);
    const int32_t text_dim = model.config.text_embd_dim;
    const int32_t hidden = model.config.hidden_size;
    std::printf("text_embd_dim=%d text_proj_dim=%d hidden=%d\n", text_dim,
                model.config.text_proj_dim, hidden);
    check(text_dim == 2048, "当前 TTS text_embd_dim 契约应为 2048");

    // 完整 text token 序列 13 个：role 3 + 正文 5 + tail 5。
    // 外部 hidden 条件只提供正文 5 行，按行 0..4 对应 text_tokens[3..7]。
    constexpr int32_t kTokens = 13;
    constexpr int32_t kBody = kTokens - 8;
    std::vector<int32_t> tokens(kTokens);
    for (int i = 0; i < kTokens; ++i) tokens[i] = 100 + i;

    std::vector<float> external(static_cast<size_t>(kBody) * text_dim);
    for (int i = 0; i < kBody; ++i) {
        std::vector<float> row(text_dim);
        const bool ok = TTSHiddenBridgeTestAccess::embedding_row(tts, tokens[3 + i], row.data());
        check(ok, "读取 text_embd 行 " + std::to_string(3 + i));
        if (!ok) break;
        std::copy(row.begin(), row.end(), external.begin() + static_cast<size_t>(i) * text_dim);
    }

    TTSTransformer::ExternalTextCondition cond;
    cond.values = external.data();
    cond.n_tokens = kBody;
    cond.dim = text_dim;
    check(TTSHiddenBridgeTestAccess::validate(tts, &cond, kTokens - 8), "合法外部条件被拒绝");

    auto bad_null = cond;
    bad_null.values = nullptr;
    check(!TTSHiddenBridgeTestAccess::validate(tts, &bad_null, kTokens - 8), "空 values 应报错");
    check(tts.get_error().find("null") != std::string::npos, "空 values 错误信息不明确");

    auto bad_count = cond;
    bad_count.n_tokens = kBody - 1;
    check(!TTSHiddenBridgeTestAccess::validate(tts, &bad_count, kTokens - 8),
          "n_tokens 不足必须报错，禁止静默补齐");
    check(tts.get_error().find("truncation/padding is not allowed") != std::string::npos,
          "长度错误必须明确禁止截断/补齐");

    auto too_many = cond;
    too_many.n_tokens = kBody + 1;
    check(!TTSHiddenBridgeTestAccess::validate(tts, &too_many, kTokens - 8),
          "n_tokens 过多必须报错，禁止静默截断");

    auto bad_dim = cond;
    bad_dim.dim = 1024;
    check(!TTSHiddenBridgeTestAccess::validate(tts, &bad_dim, kTokens - 8),
          "1024 不能直接冒充 2048 维 text_embd 条件");

    std::vector<int32_t> no_output;
    const bool rejected_generate = tts.generate(
        tokens.data(), kTokens, nullptr, 0, no_output, 2050, 1.0f, 0.0f, 1, nullptr, 0, 0.0f, 0,
        &bad_count);
    check(!rejected_generate, "generate 入口必须拒绝长度不匹配");

    std::vector<float> expected_proj;
    std::vector<float> body_proj;
    const bool default_ok =
        TTSHiddenBridgeTestAccess::project(tts, tokens.data() + 3, kBody, expected_proj);
    const bool external_ok = TTSHiddenBridgeTestAccess::project(
        tts, nullptr, kBody, body_proj, external.data());
    check(default_ok, "默认正文 text token 投影失败: " + tts.get_error());
    check(external_ok, "外部正文投影失败: " + tts.get_error());
    check(expected_proj.size() == static_cast<size_t>(kBody) * hidden,
          "投影输出形状应为 [n_body,hidden_size]");
    if (default_ok && external_ok) {
        const double d = max_diff(expected_proj, body_proj);
        std::printf("projection max_abs_diff=%.8g\n", d);
        check(std::isfinite(d) && d < 1e-4, "外部/默认投影数值不一致");
    }

    std::vector<float> speaker(hidden, 0.0f);
    for (int h = 0; h < hidden; ++h) speaker[h] = 0.001f * static_cast<float>((h % 17) - 8);

    std::vector<float> prefill_default, trailing_default, pad_default;
    std::vector<float> prefill_external, trailing_external, pad_external;
    const bool layout_default = TTSHiddenBridgeTestAccess::prefill(
        tts, tokens.data(), kTokens, speaker.data(), prefill_default, trailing_default,
        pad_default, nullptr);
    const bool layout_external = TTSHiddenBridgeTestAccess::prefill(
        tts, tokens.data(), kTokens, speaker.data(), prefill_external, trailing_external,
        pad_external, external.data());
    check(layout_default, "默认 prefill 布局构建失败: " + tts.get_error());
    check(layout_external, "外部 prefill 布局构建失败: " + tts.get_error());
    if (layout_default && layout_external) {
        check(prefill_default == prefill_external ||
                  max_diff(prefill_default, prefill_external) < 1e-4,
              "role/first/codec/speaker 布局或数值发生变化");
        check(trailing_default.size() == static_cast<size_t>(kTokens - 9 + 1) * hidden,
              "trailing 应为 n_tokens-9 行正文 + 1 行 tts_eos");
        check(max_diff(trailing_default, trailing_external) < 1e-4,
              "trailing 外部行或末尾 eos 不一致");
        check(max_diff(pad_default, pad_external) < 1e-4, "tts_pad 特殊段不应被外部输入替换");
        std::printf("prefill_rows=%zu trailing_rows=%zu\n", prefill_default.size() / hidden,
                    trailing_default.size() / hidden);

        // 正文第 0 行映射到 external row 0 → first_text_plus_codec_bos，
        // 不得影响 role 行或 trailing 行。
        constexpr int kFirstPrefillRow = 8;  // role 3 + codec 5 + first 1
        auto perturbed = external;
        perturbed[0] += 0.25f;
        std::vector<float> p_prefill, p_trailing, p_pad;
        const bool perturbed_ok = TTSHiddenBridgeTestAccess::prefill(
            tts, tokens.data(), kTokens, speaker.data(), p_prefill, p_trailing, p_pad,
            perturbed.data());
        check(perturbed_ok, "扰动正文第 0 行后 prefill 构建失败");
        if (perturbed_ok) {
            check(row_diff(p_prefill, prefill_external, kFirstPrefillRow, hidden) > 1e-5,
                  "first_text_plus_codec_bos 未消费 external row 0");
            check(row_diff(p_prefill, prefill_external, 0, hidden) == 0.0 &&
                      row_diff(p_prefill, prefill_external, 1, hidden) == 0.0,
                  "正文第 0 行扰动意外改变 role 行");
            check(max_diff(p_trailing, trailing_external) == 0.0,
                  "正文第 0 行扰动意外改变 trailing");

            // 正文第 1 行映射到 external row 1 → trailing[0]，不得移位。
            perturbed = external;
            perturbed[static_cast<size_t>(1) * text_dim] += 0.25f;
            const bool row1_ok = TTSHiddenBridgeTestAccess::prefill(
                tts, tokens.data(), kTokens, speaker.data(), p_prefill, p_trailing, p_pad,
                perturbed.data());
            check(row1_ok && row_diff(p_trailing, trailing_external, 0, hidden) > 1e-5,
                  "trailing[0] 未消费 external row 1");
            check(row1_ok && row_diff(p_trailing, trailing_external, 1, hidden) == 0.0,
                  "external row 1 扰动意外改变 trailing[1]");
            check(row1_ok &&
                      row_diff(p_trailing, trailing_external, kBody - 1, hidden) == 0.0,
                  "tts_eos 行不应被 external row 1 扰动");
            check(row1_ok && row_diff(p_prefill, prefill_external, kFirstPrefillRow, hidden) == 0.0,
                  "external row 1 扰动意外改变 first 行");

            // 最后一行正文（external row 4）只影响 trailing[3]，不影响其它行。
            perturbed = external;
            perturbed[static_cast<size_t>(kBody - 1) * text_dim] += 0.25f;
            const bool last_ok = TTSHiddenBridgeTestAccess::prefill(
                tts, tokens.data(), kTokens, speaker.data(), p_prefill, p_trailing, p_pad,
                perturbed.data());
            check(last_ok &&
                      row_diff(p_trailing, trailing_external, kBody - 2, hidden) > 1e-5,
                  "trailing[3] 未消费 external row 4");
            check(last_ok &&
                      row_diff(p_trailing, trailing_external, kBody - 3, hidden) == 0.0,
                  "external 末行扰动意外改变 trailing 前一行");
            check(last_ok &&
                      row_diff(p_trailing, trailing_external, kBody - 1, hidden) == 0.0,
                  "tts_eos 行不应被 external 末行扰动");
        }
    }

    std::printf("TTS hidden bridge check failures=%d（未运行声码器/可听性测试）\n", failures);
    tts.unload_model();
    return failures == 0 ? 0 : 1;
}
