// KV 快照验收（阶段 1：全局仓库）：
//   1) 同一智能体标识下，前缀续算结果与全量重算一致；
//   2) 模型卸载后快照留在进程级仓库里，同模型重载可命中并复现同一续写；
//   3) 全局预算过小时快照不落库，行为回落到全量重算。
//
// 快照只在 cache_priority >= 1 时寄存（0 为一次性调用），因此这里必须显式带优先级，
// 否则测试永远是全量重算，断言等于没测。
#include "kvstore/kv_policy.h"
#include "kvstore/kv_store.h"
#include "model/qwen3.h"

#include <cstdint>
#include <cstdio>
#include <cstdlib>
#include <string>
#include <vector>

namespace {

using selenode::channel::GenerateRequest;
using selenode::channel::GenerateResult;
using selenode::channel::SamplingConfig;
using selenode::channel::Status;
using selenode::model::Qwen3Model;

SamplingConfig greedy() {
    SamplingConfig s;
    s.temperature = 0.0f;
    s.top_k = 1;
    s.top_p = 1.0f;
    s.repeat_penalty = 1.0f;
    return s;
}

bool generate(Qwen3Model& model, const std::vector<int32_t>& prompt, int max_tokens,
              const char* cache_key, int cache_priority, std::vector<int32_t>* out,
              int* cached_tokens) {
    GenerateRequest req;
    req.prompt_tokens = prompt;
    req.max_tokens = max_tokens;
    req.sampling = greedy();
    req.cache_key = cache_key;
    req.cache_priority = cache_priority;
    GenerateResult result;
    const Status st = model.generate(req, &result);
    if (!st.ok()) {
        std::printf("生成失败: %s\n", st.message.c_str());
        return false;
    }
    *out = std::move(result.tokens);
    *cached_tokens = result.cached_tokens;
    return true;
}

bool load_model(Qwen3Model& model, const char* path, const char* backend) {
    selenode::channel::LoadConfig cfg;
    cfg.model_path = path;
    cfg.backend = backend;
    cfg.n_ctx = 4096;
    cfg.n_batch = 512;
    cfg.n_ubatch = 512;
    cfg.threads = 8;
    const char* kvk_env = std::getenv("SELENODE_KV_K");
    const char* kvv_env = std::getenv("SELENODE_KV_V");
    cfg.kv_k = kvk_env != nullptr ? kvk_env : "f16";
    cfg.kv_v = kvv_env != nullptr ? kvv_env : "f16";
    cfg.flash_attn = true;
    const Status st = model.load(cfg);
    if (!st.ok()) {
        std::printf("装载失败: %s\n", st.message.c_str());
        return false;
    }
    return true;
}

void print_tokens(const char* label, const std::vector<int32_t>& tokens) {
    std::printf("%s: ", label);
    for (int32_t t : tokens) {
        std::printf("%d,", t);
    }
    std::printf("\n");
}

int run_case(const char* model_path, const char* backend, int cache_mb, bool expect_snapshot) {
    int failures = 0;
    // 每个用例独立预算：仓库是进程级的，上一轮的条目必须先清掉，否则「预算过小」用例
    // 会看到上一轮留下的快照而误判。
    selenode::kvstore::store().clear();
    selenode::kvstore::Policy policy;
    policy.ram_mib = cache_mb;
    selenode::kvstore::set_policy(policy);
    Qwen3Model first;
    if (!load_model(first, model_path, backend)) {
        return 1;
    }

    // 快照恢复要求公共前缀 >= 64 token，prompt 太短会让测试退化成不复用。
    std::vector<int32_t> seed;
    Status st = first.tokenize_ex(
        "The capital of France is Paris. The capital of Germany is Berlin. "
        "The sky is blue and water is wet. The sun rises in the east.",
        false, true, &seed);
    if (!st.ok() || seed.empty()) {
        std::printf("分词失败\n");
        return 1;
    }
    std::vector<int32_t> prompt;
    while (prompt.size() < 96) {
        prompt.insert(prompt.end(), seed.begin(), seed.end());
    }

    // 首轮：agentA 生成 8 token，写入会话。
    std::vector<int32_t> a;
    int cached_a = -1;
    if (!generate(first, prompt, 8, "agentA", 1, &a, &cached_a)) {
        return 1;
    }
    std::printf("cache_mb=%d 首轮 8 token（cached=%d）: ", cache_mb, cached_a);
    for (int32_t t : a) {
        std::printf("%d,", t);
    }
    std::printf("\n");
    if (cached_a != 0) {
        std::printf("  首轮不应命中缓存\n");
        ++failures;
    }

    // 全量重算的参照；无 cache_key 会先把 agentA 现场落盘（priority=1）。
    const std::vector<int32_t> q = [&] {
        std::vector<int32_t> v = prompt;
        v.insert(v.end(), a.begin(), a.end());
        return v;
    }();
    std::vector<int32_t> want1;
    int cached_want1 = -1;
    if (!generate(first, q, 8, "", 0, &want1, &cached_want1)) {
        return 1;
    }
    if (cached_want1 != 0) {
        std::printf("  全量重算不应命中缓存\n");
        ++failures;
    }

    // 同模型内从快照恢复：应命中 q 的整段前缀，续写与全量重算一致。
    // 全量命中时引擎仍要重算最后一个 token 才能拿到 logits，命中数因此是 n-1。
    const int want_cont_hit = expect_snapshot ? static_cast<int>(q.size()) - 1 : 0;
    std::vector<int32_t> cont;
    int cached_cont = -1;
    if (!generate(first, q, 8, "agentA", 1, &cont, &cached_cont)) {
        return 1;
    }
    std::printf("cache_mb=%d 同模型恢复 cached=%d（期望%d）续写: %s\n", cache_mb, cached_cont,
                want_cont_hit, cont == want1 ? "PASS" : "FAIL");
    if (cached_cont != want_cont_hit) {
        ++failures;
    }
    if (cont != want1) {
        ++failures;
        print_tokens("  got ", cont);
        print_tokens("  want", want1);
    }

    const std::vector<int32_t> q2 = [&] {
        std::vector<int32_t> v = q;
        v.insert(v.end(), cont.begin(), cont.end());
        return v;
    }();
    std::vector<int32_t> want2;
    int cached_want2 = -1;
    if (!generate(first, q2, 8, "", 0, &want2, &cached_want2)) {
        return 1;
    }
    if (cached_want2 != 0) {
        std::printf("  全量重算不应命中缓存\n");
        ++failures;
    }
    first.unload();

    // 重载：注册表里的快照应随模型恢复。
    Qwen3Model second;
    if (!load_model(second, model_path, backend)) {
        return 1;
    }
    const size_t parked = second.snapshot_entries();
    std::printf("cache_mb=%d 重载后快照条目=%zu（期望%s）\n", cache_mb, parked,
                expect_snapshot ? "1" : "0");
    if (expect_snapshot && parked != 1) {
        ++failures;
    }
    if (!expect_snapshot && parked != 0) {
        ++failures;
    }

    std::vector<int32_t> got;
    int cached_got = -1;
    if (!generate(second, q2, 8, "agentA", 1, &got, &cached_got)) {
        return 1;
    }
    const int want_hit =
        expect_snapshot ? static_cast<int>(q2.size()) - 1 : 0;
    const bool same = got == want2;
    std::printf("cache_mb=%d 重载恢复 cached=%d（期望%d）续写: %s\n", cache_mb, cached_got,
                want_hit, same ? "PASS" : "FAIL");
    if (cached_got != want_hit) {
        ++failures;
    }
    if (!same) {
        ++failures;
        print_tokens("  got ", got);
        print_tokens("  want", want2);
    }
    second.unload();
    return failures;
}

} // namespace

int main(int argc, char** argv) {
    const char* model_path = argc > 1 ? argv[1]
                                      : "../../local_data/models/light_reasoning/"
                                        "Qwen3-0.6B-UD-Q4_K_XL.gguf";
    const char* backend_env = std::getenv("SELENODE_BACKEND");
    const char* backend = backend_env != nullptr ? backend_env : "cpu";

    int failures = 0;
    failures += run_case(model_path, backend, 1024, true);
    failures += run_case(model_path, backend, 1, false);

    std::printf("KV 快照验收失败 %d 项\n", failures);
    return failures == 0 ? 0 : 1;
}
