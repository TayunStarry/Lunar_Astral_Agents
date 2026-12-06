// qwen4exp 结构验收：用合成的最小 GGUF 校验「架构接管 + 超参解析 + 张量绑定」。
//
// 没有公开的 Qwen4 权重可用于推理验收，第一阶段只验证装载路径：
//   - general.architecture = qwen4exp 能被 model_factory 接管（由调用方先过工厂）；
//   - 超参（层数 / SSM / 超连接 / MoE / MTP）全部解析到位；
//   - 每一层的张量名与宽度按 llama.cpp 的绑定规则全部命中，融合与分开两种形态都能接。
//
// 用法：qwen4exp_check <model.gguf>
#include "selenode/foundation/gguf_file.h"
#include "selenode/model/model_factory.h"
#include "selenode/model/qwen4exp.h"

#include <algorithm>
#include <cmath>
#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <memory>
#include <string>
#include <vector>

using namespace selenode;

namespace {

int g_failures = 0;

void check(bool condition, const std::string& name, const std::string& detail = "") {
    if (condition) {
        std::printf("PASS %s\n", name.c_str());
        return;
    }
    ++g_failures;
    std::printf("FAIL %s", name.c_str());
    if (!detail.empty()) {
        std::printf(" | %s", detail.c_str());
    }
    std::printf("\n");
}

// 贪心生成：temperature=0 时采样退化成 argmax，便于逐 token 比对。
int32_t greedy_token(model::Qwen4ExpModel* m, const std::vector<int32_t>& prompt, int max_tokens,
                     std::vector<int32_t>* out, std::string* err) {
    channel::GenerateRequest req;
    req.prompt_tokens = prompt;
    req.max_tokens = max_tokens;
    req.sampling.temperature = 0.0f;
    req.sampling.top_k = 1;
    channel::GenerateResult res;
    const channel::Status st = m->generate(req, &res);
    if (!st.ok()) {
        *err = st.message;
        return -1;
    }
    *out = res.tokens;
    return static_cast<int32_t>(res.tokens.size());
}

// 前向验收：logits 有限、同一输入复算一致、分块前向与逐 token 续算一致。
int run_forward_checks(model::Qwen4ExpModel* m) {
    const std::vector<int32_t> prompt = {5, 9, 13, 21, 34, 55, 89};
    std::vector<float> logits;
    const channel::Status st = m->compute_logits(prompt, &logits);
    check(st.ok(), "前向执行", st.message);
    if (!st.ok()) {
        return 1;
    }
    check(logits.size() == static_cast<size_t>(m->config().n_vocab), "logits 宽度");

    bool finite = true;
    float lo = logits.empty() ? 0.0f : logits[0];
    float hi = lo;
    int32_t arg = 0;
    for (size_t i = 0; i < logits.size(); ++i) {
        if (!std::isfinite(logits[i])) {
            finite = false;
        }
        lo = std::min(lo, logits[i]);
        hi = std::max(hi, logits[i]);
        if (logits[i] > logits[static_cast<size_t>(arg)]) {
            arg = static_cast<int32_t>(i);
        }
    }
    check(finite, "logits 全为有限值", "min=" + std::to_string(lo) + " max=" + std::to_string(hi));
    std::printf("logits: min=%.4f max=%.4f argmax=%d\n", lo, hi, arg);

    std::vector<float> again;
    const channel::Status st2 = m->compute_logits(prompt, &again);
    check(st2.ok() && again.size() == logits.size(), "复算成功");
    double diff = 0.0;
    if (st2.ok() && again.size() == logits.size()) {
        for (size_t i = 0; i < logits.size(); ++i) {
            diff = std::max(diff, static_cast<double>(std::fabs(logits[i] - again[i])));
        }
    }
    check(diff == 0.0, "同一输入两次前向完全一致", "diff=" + std::to_string(diff));

    // 分块前向：把整段 prompt 用不同块大小跑一遍，末位 logits 必须一致。
    {
        std::vector<float> base;
        m->set_prefill_chunk(7);
        m->compute_logits(prompt, &base);
        double worst = 0.0;
        for (int chunk : {1, 2, 3, 4, 5}) {
            m->set_prefill_chunk(chunk);
            std::vector<float> got;
            m->compute_logits(prompt, &got);
            double cdiff = 0.0;
            int32_t ab = 0;
            int32_t ag = 0;
            for (size_t i = 0; i < got.size() && i < base.size(); ++i) {
                cdiff = std::max(cdiff, static_cast<double>(std::fabs(got[i] - base[i])));
                if (base[i] > base[static_cast<size_t>(ab)]) {
                    ab = static_cast<int32_t>(i);
                }
                if (got[i] > got[static_cast<size_t>(ag)]) {
                    ag = static_cast<int32_t>(i);
                }
            }
            std::printf("chunk=%d diff=%.6f argmax=%d (base=%d)\n", chunk, cdiff, ag, ab);
            worst = std::max(worst, cdiff);
        }
        m->set_prefill_chunk(0);
        check(worst < 1e-3, "分块前向与整段前向一致", "worst=" + std::to_string(worst));
    }

    // 分块前向 vs 逐 token 续算：同一段 token 序列走两条路径，下一步预测必须相同。
    const std::vector<int32_t> head = {5, 9, 13};
    std::vector<int32_t> step;
    std::string err;
    const int32_t n1 = greedy_token(m, head, 2, &step, &err);
    check(n1 == 2, "贪心生成 2 个 token", err);
    if (n1 != 2) {
        return 1;
    }
    std::printf("续算 token: %d %d\n", step[0], step[1]);

    std::vector<int32_t> combined = head;
    combined.push_back(step[0]);
    std::vector<int32_t> single;
    const int32_t n2 = greedy_token(m, combined, 1, &single, &err);
    check(n2 == 1, "批量前向 1 个 token", err);
    if (n2 != 1) {
        return 1;
    }
    check(single[0] == step[1], "分块前向与逐 token 续算一致",
          "batch=" + std::to_string(single[0]) + " step=" + std::to_string(step[1]));
    return 0;
}

// 后端名：默认 cpu，-gpu 切到 cuda（同一条前向要在两个后端上都对得上）。
static std::string g_backend = "cpu";
static int g_ngl = -1;  // -1：不覆盖，交给 LoadConfig 的默认值
static bool g_no_page_cache = false;
static int g_n_ubatch = 0;

// 用指定草稿上限装一份模型；失败返回空指针（调用方负责报错）。
std::unique_ptr<model::Qwen4ExpModel> load_model(const std::string& path, int spec_draft_max,
                                                 int n_ctx, int threads) {
    std::string factory_error;
    auto created = model::create_text_channel(path, &factory_error);
    auto* m = dynamic_cast<model::Qwen4ExpModel*>(created.get());
    if (m == nullptr) {
        return nullptr;
    }
    channel::LoadConfig cfg;
    cfg.model_path = path;
    cfg.backend = g_backend;
    cfg.n_ctx = n_ctx;
    cfg.threads = threads;
    cfg.spec_draft_max = spec_draft_max;
    cfg.no_page_cache = g_no_page_cache;
    cfg.n_ubatch = g_n_ubatch;
    if (g_ngl >= 0) {
        cfg.n_gpu_layers = g_ngl;
    }
    const channel::Status st = m->load(cfg);
    if (!st.ok()) {
        std::printf("装载失败(spec=%d): %s\n", spec_draft_max, st.message.c_str());
        return nullptr;
    }
    created.release();  // 对象本体就是 Qwen4ExpModel，交由返回的 unique_ptr 持有
    return std::unique_ptr<model::Qwen4ExpModel>(m);
}

// 投机解码：草稿器开与关必须给出完全相同的贪心输出；同时要求草稿确实被提出。
int run_spec_checks(const std::string& path, int n_ctx, int threads) {
    auto off = load_model(path, 0, n_ctx, threads);
    auto on = load_model(path, 2, n_ctx, threads);
    check(off != nullptr && on != nullptr, "投机模型装载");
    if (!off || !on) {
        return 1;
    }
    check(!off->spec_active(), "spec_draft_max=0 时草稿器关闭");
    check(on->spec_active(), "spec_draft_max=2 时草稿器开启");

    // 主干不依赖 MTP 层：两边同一段前向的 logits 必须逐位相同。
    const std::vector<int32_t> prompt = {5, 9, 13, 21, 34, 55};
    std::vector<float> la;
    std::vector<float> lb;
    check(off->compute_logits(prompt, &la).ok() && on->compute_logits(prompt, &lb).ok(),
          "对照前向");
    double head_diff = 0.0;
    for (size_t i = 0; i < la.size() && i < lb.size(); ++i) {
        head_diff = std::max(head_diff, static_cast<double>(std::fabs(la[i] - lb[i])));
    }
    check(la.size() == lb.size() && head_diff == 0.0, "MTP 层不改变主干 logits",
          "diff=" + std::to_string(head_diff));

    const std::vector<int32_t> head = {5, 9, 13};
    auto gen = [&](model::Qwen4ExpModel* m, std::vector<int32_t>* out, channel::GenerateResult* res,
                   std::string* err) {
        channel::GenerateRequest req;
        req.prompt_tokens = head;
        req.max_tokens = 12;
        req.sampling.temperature = 0.0f;
        req.sampling.top_k = 1;
        const channel::Status st = m->generate(req, res);
        if (!st.ok()) {
            *err = st.message;
            return false;
        }
        *out = res->tokens;
        return true;
    };
    std::vector<int32_t> a;
    std::vector<int32_t> b;
    channel::GenerateResult ra;
    channel::GenerateResult rb;
    std::string ea;
    std::string eb;
    const bool oka = gen(off.get(), &a, &ra, &ea);
    const bool okb = gen(on.get(), &b, &rb, &eb);
    check(oka, "逐 token 生成", ea);
    check(okb, "投机生成", eb);
    if (!oka || !okb) {
        return 1;
    }
    check(a == b, "投机解码与逐 token 输出完全一致",
          "a=" + std::to_string(a.size()) + " b=" + std::to_string(b.size()));
    const int proposed = rb.draft_proposed;
    const int accepted = rb.draft_accepted;
    std::printf("draft: proposed=%d accepted=%d\n", proposed, accepted);
    check(proposed > 0, "草稿确实被提出", "proposed=" + std::to_string(proposed));
    check(accepted <= proposed && accepted >= 0, "接受数合法");
    return 0;
}


// -spec-check "文本"：同一份真机权重上，草稿器开 / 关 / 再开三次生成。
// 投机与逐 token 解码只保证在「没有近并列」的位置上一致：本模型是 4-bit 递归栈，
// 参考实现在同一序列上换分块形状也会让 logits 抖动（实测 max 0.6、mean 0.09）并翻转
// 0.1 量级的并列，因此这里比的是公共前缀，并单独检查接受数与重复性。
int run_spec_check(const std::string& path, const std::string& text, int n_predict, int n_ctx,
                   int threads) {
    auto m = load_model(path, 2, n_ctx, threads);
    check(m != nullptr, "装载（spec=2）");
    if (!m) {
        std::printf("绑定报告:\n%s\n", "见上");
        return 1;
    }
    std::vector<int32_t> prompt;
    const channel::Status tst = m->tokenize(text, &prompt);
    check(tst.ok() && !prompt.empty(), "分词", tst.message);
    if (!tst.ok() || prompt.empty()) {
        return 1;
    }
    auto gen = [&](std::vector<int32_t>* out, channel::GenerateResult* res) {
        channel::GenerateRequest req;
        req.prompt_tokens = prompt;
        req.max_tokens = n_predict;
        req.sampling.temperature = 0.0f;
        req.sampling.top_k = 1;
        const channel::Status st = m->generate(req, res);
        if (!st.ok()) {
            return false;
        }
        *out = res->tokens;
        return true;
    };
    std::vector<int32_t> a;
    std::vector<int32_t> b;
    std::vector<int32_t> c;
    channel::GenerateResult ra;
    channel::GenerateResult rb;
    channel::GenerateResult rc;
    check(gen(&a, &ra), "生成（投机）");
    m->set_spec_draft_max(0);
    check(gen(&b, &rb), "生成（草稿关闭）");
    m->set_spec_draft_max(2);
    check(gen(&c, &rc), "生成（重新开启）");

    std::printf("spec : prefill=%.0fms gen=%.0fms tok/s=%.3f proposed=%d accepted=%d\n",
                ra.prefill_ms, ra.gen_ms, static_cast<double>(a.size()) / (ra.gen_ms / 1000.0),
                ra.draft_proposed, ra.draft_accepted);
    std::printf("plain: prefill=%.0fms gen=%.0fms tok/s=%.3f\n", rb.prefill_ms, rb.gen_ms,
                static_cast<double>(b.size()) / (rb.gen_ms / 1000.0));
    size_t common = 0;
    while (common < a.size() && common < b.size() && a[common] == b[common]) {
        ++common;
    }
    std::printf("common prefix=%zu/%zu (spec vs plain)\n", common,
                std::min(a.size(), b.size()));
    {
        const size_t n = std::min<size_t>(16, std::min(a.size(), b.size()));
        std::printf("head spec :");
        for (size_t i = 0; i < n; ++i) std::printf(" %d", a[i]);
        std::printf("\nhead plain:");
        for (size_t i = 0; i < n; ++i) std::printf(" %d", b[i]);
        std::printf("\n");
    }
    check(a == c, "重复开启后输出一致");
    check(ra.draft_proposed > 0, "草稿被提出");
    check(ra.draft_accepted > 0, "草稿被接受");
    check(common == std::min(a.size(), b.size()) || common >= 4, "与逐 token 输出保持公共前缀",
          "prefix=" + std::to_string(common));
    return g_failures == 0 ? 0 : 1;
}

// -meta：只做「多分片合并 + 张量表」审计，不分配权重（22GB 级模型也能秒开）。
int run_meta(const std::string& path) {
    std::string open_error;
    auto file = GgufFile::open(path, &open_error);
    check(file != nullptr, "打开模型（含分片）", open_error);
    if (!file) {
        return 1;
    }
    const int shards = file->shard_count();
    size_t total_bytes = 0;
    std::vector<size_t> layer_bytes(64, 0);
    size_t input_bytes = 0;
    for (const auto& info : file->tensors()) {
        total_bytes += info.size;
        int layer = -1;
        if (info.name.rfind("blk.", 0) == 0) {
            layer = std::atoi(info.name.c_str() + 4);
        }
        if (layer >= 0 && static_cast<size_t>(layer) < layer_bytes.size()) {
            layer_bytes[static_cast<size_t>(layer)] += info.size;
        } else {
            input_bytes += info.size;
        }
    }
    std::printf("分片=%d 张量=%zu 权重=%.2f GB 非层张量=%.2f GB\n", shards,
                file->tensors().size(),
                static_cast<double>(total_bytes) / (1024.0 * 1024.0 * 1024.0),
                static_cast<double>(input_bytes) / (1024.0 * 1024.0 * 1024.0));
    for (size_t i = 0; i < layer_bytes.size() && layer_bytes[i] > 0; ++i) {
        std::printf("blk.%zu %.3f GiB\n", i,
                     static_cast<double>(layer_bytes[i]) / (1024.0 * 1024.0 * 1024.0));
    }
    check(shards >= 1, "分片数");
    // 关键超参：QSA 的压缩比/预算、超连接、Engram 规模，装载前先确认与实现假设一致。
    {
        const auto u32 = [&](const char* key) { return file->kv_u32(key, 0); };
        std::printf("indexer: head=%u key=%u top_k=%u\n", u32("qwen4exp.attention.indexer.head_count"),
                    u32("qwen4exp.attention.indexer.key_length"),
                    u32("qwen4exp.attention.indexer.top_k"));
        std::printf("hyper: count=%u low_rank=%u\n", u32("qwen4exp.hyper_connection.count"),
                    u32("qwen4exp.hyper_connection.low_rank"));
        std::printf("ple: ngram=%u heads_per_ngram=%u conv=%u head_dim=%u\n",
                    u32("qwen4exp.ple.ngram_size"), u32("qwen4exp.ple.heads_per_ngram"),
                    u32("qwen4exp.ple.conv_kernel"),
                    u32("qwen4exp.embedding_length_per_layer_input"));
        const size_t n_ratio = file->arr_n("qwen4exp.attention.compress_ratios");
        const gguf_type rtype = file->arr_type("qwen4exp.attention.compress_ratios");
        std::printf("compress_ratios: n=%zu type=%d\n", n_ratio, static_cast<int>(rtype));
        if (n_ratio > 0 && file->arr_data("qwen4exp.attention.compress_ratios") != nullptr) {
            const void* raw = file->arr_data("qwen4exp.attention.compress_ratios");
            std::printf("compress_ratios:");
            for (size_t i = 0; i < n_ratio; ++i) {
                uint32_t v = 0;
                if (rtype == GGUF_TYPE_UINT32 || rtype == GGUF_TYPE_INT32) {
                    v = static_cast<const uint32_t*>(raw)[i];
                } else if (rtype == GGUF_TYPE_UINT64 || rtype == GGUF_TYPE_INT64) {
                    v = static_cast<uint32_t>(static_cast<const uint64_t*>(raw)[i]);
                }
                std::printf(" %u", v);
            }
            std::printf("\n");
        }
    }
    if (shards > 1) {
        // 尾部大表只在最后一个分片里：合并后应能按名字找到。
        const auto* ple = file->find_tensor("per_layer_token_embd.weight");
        check(ple != nullptr, "跨分片找到 per_layer_token_embd");
        if (ple != nullptr) {
            check(ple->shard == shards - 1, "Engram 表位于最后一片",
                  "shard=" + std::to_string(ple->shard));
            check(file->map_tensor_data(*ple) != nullptr, "Engram 表数据指针可用");
        }
    }
    std::printf("\n失败 %d 项\n", g_failures);
    return g_failures == 0 ? 0 : 1;
}

} // namespace

// -text "..." [-n N] [-spec N]：真机权重的最小生成验收（CPU），打印解码后的文本。
int run_text(const std::string& path, const std::string& text, int n_predict, int n_ctx,
             int threads, int spec_draft_max) {
    std::string factory_error;
    auto created = model::create_text_channel(path, &factory_error);
    check(created != nullptr, "model_factory 接管 qwen4exp", factory_error);
    auto* m = dynamic_cast<model::Qwen4ExpModel*>(created.get());
    check(m != nullptr, "工厂返回 Qwen4ExpModel");
    if (m == nullptr) {
        return 1;
    }
    channel::LoadConfig cfg;
    cfg.model_path = path;
    cfg.backend = g_backend;
    cfg.n_ctx = n_ctx;
    cfg.threads = threads;
    cfg.spec_draft_max = spec_draft_max;
    cfg.no_page_cache = g_no_page_cache;
    cfg.n_ubatch = g_n_ubatch;
    if (g_ngl >= 0) {
        cfg.n_gpu_layers = g_ngl;
    }
    const channel::Status st = m->load(cfg);
    check(st.ok(), "装载成功", st.message);
    if (!st.ok()) {
        std::printf("绑定报告:\n%s\n", m->tensor_report().c_str());
        return 1;
    }

    std::vector<int32_t> prompt;
    const channel::Status tst = m->tokenize(text, &prompt);
    check(tst.ok(), "分词", tst.message);
    check(!prompt.empty(), "分词结果非空", "text=" + text);
    if (!tst.ok() || prompt.empty()) {
        return 1;
    }
    std::printf("prompt tokens:");
    for (int32_t id : prompt) {
        std::printf(" %d", id);
    }
    std::printf("\n");

    channel::GenerateRequest req;
    req.prompt_tokens = prompt;
    req.max_tokens = n_predict;
    req.sampling.temperature = 0.0f;
    req.sampling.top_k = 1;
    channel::GenerateResult res;
    const channel::Status gst = m->generate(req, &res);
    check(gst.ok(), "生成", gst.message);
    if (!gst.ok()) {
        return 1;
    }
    std::printf("prefill=%.1fms gen=%.1fms first=%.1fms 输出=%zu tok\n", res.prefill_ms,
                res.gen_ms, res.first_token_ms, res.tokens.size());
    std::printf("spec: proposed=%d accepted=%d\n", res.draft_proposed, res.draft_accepted);
    const double gen_s = res.gen_ms / 1000.0;
    if (gen_s > 0.0) {
        std::printf("tok/s=%.3f\n", static_cast<double>(res.tokens.size()) / gen_s);
    }
    std::string out;
    for (int32_t id : res.tokens) {
        std::string piece;
        m->token_piece(id, &piece);
        out += piece;
    }
    std::printf("生成 token:");
    for (int32_t id : res.tokens) {
        std::printf(" %d", id);
    }
    std::printf("\n文本: %s\n", out.c_str());
    std::printf("\n失败 %d 项\n", g_failures);
    return g_failures == 0 ? 0 : 1;
}

// -logits tok...：对显式 token 序列整段前向一次，按 "id 值" 打印 logits（供与参考实现对比）。
int run_logits(const std::string& path, const std::vector<int32_t>& tokens, int chunk) {
    std::string factory_error;
    auto created = model::create_text_channel(path, &factory_error);
    auto* m = dynamic_cast<model::Qwen4ExpModel*>(created.get());
    check(m != nullptr, "工厂返回 Qwen4ExpModel", factory_error);
    if (m == nullptr) {
        return 1;
    }
    channel::LoadConfig cfg;
    cfg.model_path = path;
    cfg.backend = g_backend;
    cfg.n_ctx = 512;
    cfg.threads = 4;
    if (g_ngl >= 0) {
        cfg.n_gpu_layers = g_ngl;
    }
    const channel::Status st = m->load(cfg);
    check(st.ok(), "装载成功", st.message);
    if (!st.ok()) {
        std::printf("绑定报告:\n%s\n", m->tensor_report().c_str());
        return 1;
    }
    m->set_prefill_chunk(chunk > 0 ? chunk : static_cast<int>(tokens.size()));
    std::vector<float> logits;
    const channel::Status lst = m->compute_logits(tokens, &logits);
    check(lst.ok(), "前向执行", lst.message);
    if (!lst.ok()) {
        return 1;
    }
    for (size_t i = 0; i < logits.size(); ++i) {
        std::printf("%d %.6f\n", static_cast<int>(i), logits[i]);
    }
    return 0;
}

// 逐位置 logits：一次前向覆盖整段 prompt，按「位置 词表项 值」打印。
int run_all_logits(const std::string& path, const std::vector<int32_t>& tokens) {
    auto m = load_model(path, 0, 512, 4);
    check(m != nullptr, "装载成功");
    if (!m) {
        return 1;
    }
    std::vector<float> logits;
    const channel::Status st = m->compute_all_logits(tokens, &logits);
    check(st.ok(), "前向执行", st.message);
    if (!st.ok()) {
        return 1;
    }
    const int n_vocab = m->config().n_vocab;
    const size_t rows = logits.size() / static_cast<size_t>(n_vocab);
    for (size_t t = 0; t < rows; ++t) {
        for (int v = 0; v < n_vocab; ++v) {
            std::printf("%zu %d %.6f\n", t, v,
                        logits[t * static_cast<size_t>(n_vocab) + static_cast<size_t>(v)]);
        }
    }
    return 0;
}

int main(int argc, char** argv) {
    // 崩溃时也要看到已经跑过的检查项，因此不做输出缓冲。
    std::setvbuf(stdout, nullptr, _IONBF, 0);
    if (argc < 2) {
        std::printf("用法: qwen4exp_check <model.gguf> [-meta] [-text 文本 -n N] [-ctx N] [-threads N]\n");
        return 1;
    }
    const std::string path = argv[1];
    std::string text;
    int n_predict = 8;
    int n_ctx = 4096;
    int threads = 0;
    int spec_draft_max = 0;
    bool mode_text = false;
    std::vector<int32_t> logits_tokens;
    int logits_chunk = 0;
    bool all_logits_mode = false;
    for (int i = 2; i < argc; ++i) {
        const std::string arg = argv[i];
        if (arg == "-meta") {
            return run_meta(path);
        }
        if (arg == "-spec-check") {
            const std::string prompt = (i + 1 < argc && argv[i + 1][0] != '-') ? argv[++i]
                                                                               : "你好";
            return run_spec_check(path, prompt, n_predict, n_ctx, threads);
        }
        if (arg == "-text" && i + 1 < argc) {
            text = argv[++i];
            mode_text = true;
        } else if (arg == "-n" && i + 1 < argc) {
            n_predict = std::atoi(argv[++i]);
        } else if (arg == "-ctx" && i + 1 < argc) {
            n_ctx = std::atoi(argv[++i]);
        } else if (arg == "-gpu") {
            g_backend = "cuda";
        } else if (arg == "-ngl" && i + 1 < argc) {
            g_ngl = std::atoi(argv[++i]);
            g_backend = g_ngl > 0 ? "cuda" : "cpu";
        } else if (arg == "-threads" && i + 1 < argc) {
            threads = std::atoi(argv[++i]);
        } else if (arg == "-no-page-cache") {
            g_no_page_cache = true;
        } else if (arg == "-ubatch" && i + 1 < argc) {
            g_n_ubatch = std::atoi(argv[++i]);
        } else if (arg == "-spec" && i + 1 < argc) {
            spec_draft_max = std::atoi(argv[++i]);
        } else if (arg == "-chunk" && i + 1 < argc) {
            logits_chunk = std::atoi(argv[++i]);
        } else if (arg == "-logits") {
            for (int j = i + 1; j < argc; ++j) {
                logits_tokens.push_back(std::atoi(argv[j]));
            }
            i = argc;
        } else if (arg == "-logits-all") {
            for (int j = i + 1; j < argc; ++j) {
                logits_tokens.push_back(std::atoi(argv[j]));
            }
            i = argc;
            all_logits_mode = true;
        }
    }
    if (!logits_tokens.empty()) {
        return all_logits_mode ? run_all_logits(path, logits_tokens)
                               : run_logits(path, logits_tokens, logits_chunk);
    }
    if (mode_text) {
        return run_text(path, text, n_predict, n_ctx, threads, spec_draft_max);
    }

    std::string factory_error;
    auto created = model::create_text_channel(path, &factory_error);
    check(created != nullptr, "model_factory 接管 qwen4exp", factory_error);
    auto* m = dynamic_cast<model::Qwen4ExpModel*>(created.get());
    check(m != nullptr, "工厂返回 Qwen4ExpModel");
    if (m == nullptr) {
        return 1;
    }

    channel::LoadConfig cfg;
    cfg.model_path = path;
    cfg.backend = g_backend;
    cfg.n_ctx = 512;
    cfg.threads = 4;
    if (g_ngl >= 0) {
        cfg.n_gpu_layers = g_ngl;
    }
    const channel::Status st = m->load(cfg);
    check(st.ok(), "装载成功", st.message);
    if (!st.ok()) {
        // 装载失败时也把绑定报告打出来：分词器问题与张量绑定问题是两类故障。
        std::printf("绑定报告:\n%s\n", m->tensor_report().c_str());
        return 1;
    }

    const model::Qwen4ExpConfig& c = m->config();
    std::printf("n_layers=%d n_layer_all=%d n_embd=%d hc=%d low_rank=%d head=%d kv=%d dim=%d\n",
                c.n_layers, c.n_layer_all, c.n_embd, c.hc, c.hc_low_rank, c.n_head, c.n_head_kv,
                c.head_dim);
    std::printf("ssm: conv=%d state=%d inner=%d dt=%d group=%d\n", c.ssm_conv_kernel, c.ssm_state,
                c.ssm_inner, c.ssm_dt_rank, c.ssm_group);
    std::printf("moe: expert=%d used=%d ff_exp=%d shexp=%d mtp=%d\n", c.n_expert, c.n_expert_used,
                c.n_ff_exp, c.n_ff_shexp, c.has_mtp ? 1 : 0);

    check(c.n_layers == 4, "主干层数");
    check(c.n_layer_all == 5, "含 MTP 的总层数");
    check(c.hc == 2 && c.hc_low_rank == 4, "超连接超参");
    check(c.n_embd_out() == c.hc * c.n_embd, "超连接输出宽度");
    check(c.recurrent.size() == static_cast<size_t>(c.n_layers), "逐层线性注意力标记");
    check(c.is_recurrent(0) && c.is_recurrent(1) && c.is_recurrent(2) && !c.is_recurrent(3),
          "第 4 层为全注意力");
    check(c.has_mtp, "MTP 块被识别");
    check(m->tensor_report() == "全部张量已绑定", "张量绑定无缺失", m->tensor_report());
    check(c.ple_n_heads == 2 && c.ple_head_dim == 32, "PLE 超参",
          "heads=" + std::to_string(c.ple_n_heads) + " dim=" + std::to_string(c.ple_head_dim));
    check(m->kv_cache_bytes() > 0, "KV 缓存已分配");
    run_forward_checks(m);
    run_spec_checks(path, 512, 4);

    std::printf("\n失败 %d 项\n", g_failures);
    return g_failures == 0 ? 0 : 1;
}
