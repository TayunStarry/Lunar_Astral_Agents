// T7 Qwen3VL hidden sink 验收：
//  - 每个实际产生 logits 的采样位置恰好一个事件（含最终 EOS/stop 位置）；
//  - request/sequence/index/绝对 position/token_id/dim 对齐；
//  - 长 prompt 分段 prefill 只导出真正最后位置；
//  - 事件向量与 compute_logits(..., hidden) 的最终 norm 后 hidden 对应行一致。
#include "model/qwen3vl.h"

#include <algorithm>
#include <cmath>
#include <cstdio>
#include <filesystem>
#include <string>
#include <vector>

using namespace selenode;

namespace selenode::model {
struct Qwen3VLHiddenBridgeTestAccess {
    static void suppress_eos(Qwen3VLModel& m) { m.cfg_.eos_token = -1; }

    static channel::Status decode_reference(Qwen3VLModel& m,
                                            const std::vector<int32_t>& prefix,
                                            std::vector<float>* hidden) {
        if (prefix.size() < 2) {
            return channel::Status::error(channel::StatusCode::InvalidArgument, "prefix too short");
        }
        std::vector<int32_t> prior(prefix.begin(), prefix.end() - 1);
        std::vector<float> logits;
        channel::Status st = m.compute_logits(prior, &logits);
        if (!st.ok()) return st;

        const int32_t p = static_cast<int32_t>(prefix.size()) - 1;
        const int32_t gen_pos[4] = {p, p, p, 0};
        std::vector<Qwen3VLModel::MediaUpload> uploads;
        return m.run({prefix.back()}, p, gen_pos, true, &logits, nullptr, &uploads, hidden);
    }
};
} // namespace selenode::model

namespace {

struct Captured {
    std::string request_id;
    uint64_t sequence = 0;
    int64_t index = -1;
    int64_t position = -1;
    int32_t token_id = -1;
    int32_t dim = 0;
    std::vector<float> values;
};

int failures = 0;

void check(bool ok, const std::string& what) {
    if (!ok) {
        std::printf("FAIL: %s\n", what.c_str());
        ++failures;
    }
}

double max_diff(const std::vector<float>& a, const float* b, size_t n) {
    if (a.size() != n || b == nullptr) return INFINITY;
    double d = 0.0;
    for (size_t i = 0; i < n; ++i) {
        if (!std::isfinite(a[i]) || !std::isfinite(b[i])) return INFINITY;
        d = std::max(d, static_cast<double>(std::fabs(a[i] - b[i])));
    }
    return d;
}

std::string find_default_model() {
    const std::filesystem::path candidates[] = {
        "local_data/models/audio_transcriber/Qwen3-ASR-0.6B-Q8_0.gguf",
        "../local_data/models/audio_transcriber/Qwen3-ASR-0.6B-Q8_0.gguf",
    };
    for (const auto& p : candidates) {
        if (std::filesystem::is_regular_file(p)) return p.string();
    }
    return {};
}

} // namespace

int main(int argc, char** argv) {
    const std::string model_path = argc > 1 ? argv[1] : find_default_model();
    const std::string backend = argc > 2 ? argv[2] : "cpu";
    if (model_path.empty() || !std::filesystem::is_regular_file(model_path)) {
        std::printf("SKIP: 未提供 Qwen3VL/Qwen3-ASR GGUF（argv[1]），未执行模型数值检查\n");
        return 0;
    }

    model::Qwen3VLModel m;
    channel::LoadConfig cfg;
    cfg.model_path = model_path;
    cfg.backend = backend;
    cfg.n_ctx = 1024;
    cfg.n_batch = 128;
    cfg.n_ubatch = 64;
    cfg.threads = 8;
    cfg.kv_k = "f16";
    cfg.kv_v = "f16";
    cfg.flash_attn = false;
    channel::Status st = m.load(cfg);
    if (!st.ok()) {
        std::printf("FAIL: 模型装载失败: %s\n", st.message.c_str());
        return 1;
    }
    const int dim = m.config().n_embd;
    std::printf("backend=%s layers=%d hidden=%d ubatch=%d\n", m.backend().c_str(),
                m.config().n_layers, dim, m.config().n_ubatch);
    check(dim == 1024, "已确认对话 Qwen3VL hidden 应为 1024");
    // 仅测试实例：禁止 EOS 提前结束，确保 prefill + 至少两个 decode 事件都被覆盖。
    selenode::model::Qwen3VLHiddenBridgeTestAccess::suppress_eos(m);

    std::string prompt_text =
        "<|im_start|>user\n请记住以下数字：0, 1, 2, 3, 4, 5, 6, 7, 8, 9, "
        "10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20, 21, 22, 23, 24, 25, "
        "26, 27, 28, 29, 30, 31, 32, 33, 34, 35, 36, 37, 38, 39。"
        "请从 40 开始继续数数。<|im_end|>\n<|im_start|>assistant\n";
    std::vector<int32_t> prompt;
    st = m.tokenize_ex(prompt_text, false, true, &prompt);
    if (!st.ok() || prompt.size() <= 64) {
        std::printf("FAIL: 构造超过分段阈值的 prompt 失败: %s tokens=%zu\n",
                    st.message.c_str(), prompt.size());
        return 1;
    }
    std::printf("prompt_tokens=%zu（CPU prefill 分片上限 64）\n", prompt.size());

    channel::GenerateRequest req;
    req.prompt_tokens = prompt;
    req.max_tokens = 3;
    req.sampling.temperature = 0.0f;
    req.sampling.top_k = 1;
    req.sampling.top_p = 1.0f;
    req.sampling.repeat_penalty = 1.0f;

    model::Qwen3VLModel::GenerateParams params;
    params.request_id = "t7-hidden-check";
    params.sequence = 42;
    std::vector<Captured> captured;
    params.hidden_sink = [&](const model::Qwen3VLModel::GenerateParams::HiddenState& h) {
        Captured c;
        c.request_id = h.request_id;
        c.sequence = h.sequence;
        c.index = h.generation_index;
        c.position = h.position;
        c.token_id = h.token_id;
        c.dim = h.dim;
        if (h.values != nullptr && h.dim > 0) c.values.assign(h.values, h.values + h.dim);
        captured.push_back(std::move(c));
    };

    channel::GenerateResult result;
    st = m.generate(req, &result, params);
    if (!st.ok()) {
        std::printf("FAIL: generate 失败: %s\n", st.message.c_str());
        return 1;
    }
    std::printf("generated_tokens=%zu hidden_events=%zu stop=%s\n", result.tokens.size(),
                captured.size(), result.stop.c_str());
    check(!result.tokens.empty(), "成功生成应至少有一个 logits 位置");
    check(captured.size() == result.tokens.size(),
          "hidden 事件数必须等于实际采样/logits 步数（含终止 token）");

    for (size_t i = 0; i < captured.size(); ++i) {
        const auto& h = captured[i];
        check(h.request_id == params.request_id && h.sequence == params.sequence,
              "事件 request_id/sequence 未透传");
        check(h.index == static_cast<int64_t>(i), "generation_index 必须从 0 连续递增");
        check(h.position == static_cast<int64_t>(prompt.size() + i - 1),
              "position 应为最后 prompt 下标及其后 decode 下标");
        const int32_t expected_token =
            i == 0 ? prompt.back() : result.tokens[i - 1];
        check(h.token_id == expected_token, "token_id 必须是 hidden 所在位置的输入 token");
        check(h.dim == dim && h.values.size() == static_cast<size_t>(dim),
              "事件必须携带完整 1024 维 f32 CPU 副本");
    }

    // 用现有 run() 的 hidden 输出逐位置对照。每次只检查前 2 个位置，避免
    // 为长 prompt 的每个 decode 步做整段前缀重算。
    const size_t comparisons = std::min<size_t>(2, captured.size());
    std::vector<int32_t> prefix = prompt;
    for (size_t i = 0; i < comparisons; ++i) {
        std::vector<float> logits;
        std::vector<float> all_hidden;
        if (i == 0) {
            st = m.compute_logits(prefix, &logits, nullptr, &all_hidden);
        } else {
            st = selenode::model::Qwen3VLHiddenBridgeTestAccess::decode_reference(m, prefix,
                                                                                 &all_hidden);
        }
        if (!st.ok()) {
            check(false, "参考 hidden 前向失败: " + st.message);
            break;
        }
        check(all_hidden.size() >= static_cast<size_t>(dim), "参考 hidden 输出为空");
        const float* last_row = all_hidden.data() + all_hidden.size() - dim;
        const double d = max_diff(captured[i].values, last_row, dim);
        std::printf("hidden@%zu max_abs_diff=%.8g\n", i, d);
        check(std::isfinite(d) && d < 2e-3, "sink hidden 与 run() 最终 norm hidden 不一致");
        if (i < result.tokens.size()) prefix.push_back(result.tokens[i]);
    }

    std::printf("Qwen3VL hidden check failures=%d\n", failures);
    return failures == 0 ? 0 : 1;
}
