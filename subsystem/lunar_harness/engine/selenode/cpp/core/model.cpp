// 模型装载 / 卸载 / 状态。
#include "selenode_internal.h"

#include "json_util.h"
#include "mtmd.h"
#include "chat.h"

#include <algorithm>
#include <cctype>
#include <cstring>
#include <filesystem>
#include <string>
#include <thread>
#include <utility>

namespace {

std::string to_lower(std::string s) {
    std::transform(s.begin(), s.end(), s.begin(),
                   [](unsigned char c) { return static_cast<char>(std::tolower(c)); });
    return s;
}

bool file_exists(const std::string & path) {
    std::error_code ec;
    return std::filesystem::is_regular_file(path, ec);
}

bool parse_kv_type(const std::string & name, ggml_type & out) {
    const std::string n = to_lower(name);
    if (n == "f32")  { out = GGML_TYPE_F32;  return true; }
    if (n == "f16")  { out = GGML_TYPE_F16;  return true; }
    if (n == "bf16") { out = GGML_TYPE_BF16; return true; }
    if (n == "q8_0") { out = GGML_TYPE_Q8_0; return true; }
    if (n == "q5_1") { out = GGML_TYPE_Q5_1; return true; }
    if (n == "q5_0") { out = GGML_TYPE_Q5_0; return true; }
    if (n == "q4_1") { out = GGML_TYPE_Q4_1; return true; }
    if (n == "q4_0") { out = GGML_TYPE_Q4_0; return true; }
    if (n == "q2_k") { out = GGML_TYPE_Q2_K; return true; }
    if (n == "q3_k") { out = GGML_TYPE_Q3_K; return true; }
    if (n == "q4_k") { out = GGML_TYPE_Q4_K; return true; }
    if (n == "q5_k") { out = GGML_TYPE_Q5_K; return true; }
    if (n == "q6_k") { out = GGML_TYPE_Q6_K; return true; }
    if (n == "iq2_xxs") { out = GGML_TYPE_IQ2_XXS; return true; }
    if (n == "iq2_xs")  { out = GGML_TYPE_IQ2_XS;  return true; }
    if (n == "iq3_xxs") { out = GGML_TYPE_IQ3_XXS; return true; }
    return false;
}

bool parse_params(const nlohmann::json & j, const std::string & id, ht::ModelParams & p) {
    if (!htjson::get_string(j, "model_path", p.model_path) || p.model_path.empty()) {
        ht::set_error("模型 %s: 缺少 model_path", id.c_str());
        return false;
    }

    htjson::get_string(j, "mmproj_path", p.mmproj_path);
    htjson::get_string(j, "draft_path", p.draft_path);

    htjson::get_int(j, "ctx", p.ctx);
    htjson::get_int(j, "ngl", p.ngl);
    htjson::get_int(j, "n_batch", p.n_batch);
    htjson::get_int(j, "n_ubatch", p.n_ubatch);
    htjson::get_int(j, "threads", p.threads);

    htjson::get_string(j, "backend", p.backend);
    htjson::get_bool(j, "flash_attn", p.flash_attn);
    htjson::get_bool(j, "mmap", p.mmap);
    htjson::get_bool(j, "embedding", p.embedding);
    htjson::get_bool(j, "normalize", p.normalize);
    htjson::get_string(j, "pooling", p.pooling);
    htjson::get_u32(j, "seed", p.seed);
    htjson::get_int(j, "spec_draft_max", p.spec_draft_max);
    htjson::get_int(j, "kv_prefix_cache_mb", p.kv_prefix_cache_mb);
    if (auto it = j.find("kv_cache_hot_agents"); it != j.end() && it->is_array()) {
        p.kv_cache_hot_agents.clear();
        for (const auto & v : *it) {
            if (v.is_string()) {
                p.kv_cache_hot_agents.push_back(v.get<std::string>());
            }
        }
    }

    // 采样默认值：请求未显式给出的字段回落到这里，而不是硬编码常量。
    if (auto it = j.find("sampling"); it != j.end() && it->is_object()) {
        htjson::get_float(*it, "temperature", p.temperature);
        htjson::get_float(*it, "top_p", p.top_p);
        htjson::get_int(*it, "top_k", p.top_k);
        htjson::get_float(*it, "min_p", p.min_p);
        htjson::get_float(*it, "repeat_penalty", p.repeat_penalty);
        htjson::get_float(*it, "presence_penalty", p.presence_penalty);
        htjson::get_float(*it, "frequency_penalty", p.frequency_penalty);
        htjson::get_u32(*it, "seed", p.seed);
    }

    std::string kv;
    if (htjson::get_string(j, "kv_k", kv) && !parse_kv_type(kv, p.kv_k)) {
        ht::set_error("模型 %s: 未知 kv_k 类型: %s", id.c_str(), kv.c_str());
        return false;
    }
    if (htjson::get_string(j, "kv_v", kv) && !parse_kv_type(kv, p.kv_v)) {
        ht::set_error("模型 %s: 未知 kv_v 类型: %s", id.c_str(), kv.c_str());
        return false;
    }

    p.backend = to_lower(p.backend);
    p.pooling = to_lower(p.pooling);

    if (p.ctx <= 0)      { p.ctx = 4096; }
    if (p.n_batch <= 0)  { p.n_batch = 2048; }
    if (p.n_ubatch <= 0) { p.n_ubatch = 512; }
    if (p.n_ubatch > p.n_batch) { p.n_ubatch = p.n_batch; }
    // 嵌入模型不产生全词表 logits，批大小可以放宽到上下文长度；
    // 否则超过 n_batch 的整段文本无法一次编码（例如 2547 token > 默认 2048）。
    if (p.embedding && p.n_batch < p.ctx) { p.n_batch = p.ctx; }
    if (p.threads <= 0) {
        p.threads = static_cast<int32_t>(std::max(1u, std::thread::hardware_concurrency()));
    }
    if (p.spec_draft_max <= 0) { p.spec_draft_max = 2; }
    if (p.spec_draft_max > 8)  { p.spec_draft_max = 8; }
    if (p.kv_prefix_cache_mb < 0) { p.kv_prefix_cache_mb = 0; }

    if (p.backend != "cuda" && p.backend != "cpu" && p.backend != "auto" &&
        p.backend != "vulkan") {
        ht::set_error("模型 %s: 未知 backend: %s", id.c_str(), p.backend.c_str());
        return false;
    }
    if (p.pooling != "mean" && p.pooling != "cls" && p.pooling != "last" &&
        p.pooling != "none") {
        ht::set_error("模型 %s: 未知 pooling: %s", id.c_str(), p.pooling.c_str());
        return false;
    }

    return true;
}

// KV 快照只在模型文件与 KV 布局一致时可复用；其余参数（线程、批大小等）
// 不影响快照内容，不进入指纹。
std::string kv_fingerprint(const ht::ModelParams & p) {
    if (p.model_path.empty()) {
        return std::string();
    }
    std::string fp = p.model_path;
    fp += "|mmproj=";
    fp += p.mmproj_path;
    fp += "|ctx=";
    fp += std::to_string(p.ctx);
    fp += "|k=";
    fp += std::to_string(static_cast<int>(p.kv_k));
    fp += "|v=";
    fp += std::to_string(static_cast<int>(p.kv_v));
    fp += "|fa=";
    fp += p.flash_attn ? "1" : "0";
    return fp;
}

} // namespace

namespace ht {

void release_handle_resources(Handle * h) {
    if (h == nullptr) {
        return;
    }
    // 模型卸载后 GPU 上的 seq 0 已失效，但快照要留给同模型的后续装载：
    // 切换到绘图模型再切回主模型时，主模型上下文无需重新预填充。
    // 惰性保存的最后一站：卸载前先把当前活动状态落成快照，再寄存整张表。
    // loaded 为 false 说明本次是装载失败清理，seq 0 不可信，直接跳过。
    if (h->ctx != nullptr && h->loaded.load(std::memory_order_acquire)) {
        h->kv_prefix_cache.flush_active(h->ctx);
    }
    h->kv_prefix_cache.clear_active();
    if (!h->kv_fingerprint.empty()) {
        kv_cache_registry().put(h->kv_fingerprint, std::move(h->kv_prefix_cache));
        h->kv_prefix_cache = KvPrefixCache{};
        h->kv_fingerprint.clear();
    }
    if (h->cached_sampler != nullptr) {
        if (h->cached_sampler_attached && h->ctx != nullptr) {
            llama_set_sampler(h->ctx, 0, nullptr);
        }
        llama_sampler_free(h->cached_sampler);
        h->cached_sampler = nullptr;
        h->cached_sampler_attached = false;
        h->has_cached_sampler = false;
    }
    if (h->chat_tmpls != nullptr) {
        common_chat_templates_free(h->chat_tmpls);
        h->chat_tmpls = nullptr;
    }
    if (h->draft_ctx != nullptr) {
        llama_free(h->draft_ctx);
        h->draft_ctx = nullptr;
    }
    if (h->draft_model != nullptr) {
        llama_model_free(h->draft_model);
        h->draft_model = nullptr;
    }
    h->draft_vocab = nullptr;
    if (h->mctx != nullptr) {
        mtmd_free(h->mctx);
        h->mctx = nullptr;
    }
    if (h->ctx != nullptr) {
        llama_free(h->ctx);
        h->ctx = nullptr;
    }
    if (h->model != nullptr) {
        llama_model_free(h->model);
        h->model = nullptr;
    }
    h->vocab = nullptr;
}

} // namespace ht

extern "C" {

int32_t ht_load_model(const char * id, const char * params_json, ht_handle ** out) {
    if (out == nullptr) {
        ht::set_error("ht_load_model: out 为空");
        return HT_ERR_ARG;
    }
    *out = nullptr;
    if (id == nullptr || id[0] == '\0') {
        ht::set_error("ht_load_model: id 为空");
        return HT_ERR_ARG;
    }
    if (params_json == nullptr) {
        ht::set_error("ht_load_model: params_json 为空");
        return HT_ERR_ARG;
    }

    nlohmann::json j;
    try {
        j = nlohmann::json::parse(params_json);
    } catch (const std::exception & e) {
        ht::set_error("ht_load_model: 解析参数失败: %s", e.what());
        return HT_ERR_ARG;
    }
    if (!j.is_object()) {
        ht::set_error("ht_load_model: params_json 必须是 JSON 对象");
        return HT_ERR_ARG;
    }

    ht::ModelParams p;
    const std::string sid = id;
    if (!parse_params(j, sid, p)) {
        return HT_ERR_ARG;
    }

    ht::ensure_backend();

    // 启动期探测已确定唯一 GPU 后端（CUDA → Vulkan → CPU）。
    // 配置写 cuda 表示「需要 GPU 加速」：CUDA 不可用时回退 Vulkan，两者都没有才落回 CPU。
    std::string actual_backend;
    std::string backend_note;
    if (!ht::resolve_backend(p.backend, actual_backend, backend_note)) {
        return HT_ERR_ARG;
    }
    if (!backend_note.empty()) {
        ht::log_message(GGML_LOG_LEVEL_WARN, "ht_load_model: 模型 %s %s\n",
                        id, backend_note.c_str());
    }
    p.backend = actual_backend;

    if (!file_exists(p.model_path)) {
        ht::set_error("ht_load_model: 模型文件不存在: %s", p.model_path.c_str());
        return HT_ERR_IO;
    }
    if (!p.mmproj_path.empty() && !file_exists(p.mmproj_path)) {
        ht::set_error("ht_load_model: mmproj 文件不存在: %s", p.mmproj_path.c_str());
        return HT_ERR_IO;
    }
    if (!p.draft_path.empty() && !file_exists(p.draft_path)) {
        ht::set_error("ht_load_model: draft 文件不存在: %s", p.draft_path.c_str());
        return HT_ERR_IO;
    }

    auto * h = new ht::Handle();
    h->id = sid;
    h->params = p;
    h->kv_fingerprint = kv_fingerprint(p);
    h->kv_prefix_cache.configure(static_cast<int64_t>(p.kv_prefix_cache_mb) * 1024 * 1024);
    // 同模型上次卸载时寄存的快照（含生成 token 的完整上下文）在此取回。
    ht::kv_cache_registry().take(h->kv_fingerprint, h->kv_prefix_cache);
    h->kv_prefix_cache.configure(static_cast<int64_t>(p.kv_prefix_cache_mb) * 1024 * 1024);

    struct llama_model_params mp = llama_model_default_params();
    mp.n_gpu_layers = (p.backend == "cpu") ? 0 : p.ngl;
    mp.load_mode = p.mmap ? LLAMA_LOAD_MODE_MMAP : LLAMA_LOAD_MODE_NONE;

    // 只把所选后端的设备交给加载器：CUDA 与 Vulkan 同时注册时若让它自选，
    // 同一块物理卡会被两个后端按显存重复切层。
    const ht::BackendPlan & plan = ht::backend_plan();
    std::vector<ggml_backend_dev_t> devices;
    if (p.backend == "cpu") {
        if (plan.cpu == nullptr) {
            delete h;
            ht::set_error("ht_load_model: 找不到 CPU 后端设备");
            return HT_ERR_BACKEND;
        }
        devices.push_back(plan.cpu);
    } else {
        devices = (p.backend == "cuda") ? plan.cuda_devices : plan.vulkan_devices;
        if (devices.empty()) {
            delete h;
            ht::set_error("ht_load_model: 模型 %s 所需的 %s 后端没有可用设备", id, p.backend.c_str());
            return HT_ERR_BACKEND;
        }
    }
    devices.push_back(nullptr);
    mp.devices = devices.data();

    h->model = llama_model_load_from_file(p.model_path.c_str(), mp);
    if (h->model == nullptr) {
        delete h;
        ht::set_error("ht_load_model: 加载模型失败: %s", p.model_path.c_str());
        return HT_ERR_IO;
    }
    h->vocab = llama_model_get_vocab(h->model);

    try {
        auto tmpls = common_chat_templates_init(h->model, "");
        h->chat_tmpls = tmpls.release();
    } catch (const std::exception &) {
        h->chat_tmpls = nullptr;
    }

    struct llama_context_params cp = llama_context_default_params();
    cp.n_ctx           = static_cast<uint32_t>(p.ctx);
    cp.n_batch         = static_cast<uint32_t>(p.n_batch);
    cp.n_ubatch        = static_cast<uint32_t>(p.n_ubatch);
    cp.n_seq_max       = 1;
    cp.n_threads       = p.threads;
    cp.n_threads_batch = p.threads;
    cp.flash_attn_type = p.flash_attn ? LLAMA_FLASH_ATTN_TYPE_ENABLED
                                      : LLAMA_FLASH_ATTN_TYPE_AUTO;
    cp.type_k          = p.kv_k;
    cp.type_v          = p.kv_v;
    cp.embeddings      = p.embedding;
    // 单序列推理：统一 KV 缓冲 + 关闭每步 perf 计时，减少解码固定开销。
    cp.kv_unified      = true;
    cp.no_perf         = true;
    if (!p.embedding) {
        // chat 每次 decode 通常只输出最后一个 token；投机验证需要 k+1 个输出。
        const int32_t n_out_max = p.draft_path.empty()
            ? 1
            : std::max<int32_t>(1, p.spec_draft_max + 1);
        cp.n_outputs_max         = static_cast<uint32_t>(n_out_max);
        cp.n_outputs_max_per_seq = static_cast<uint32_t>(n_out_max);
    }
    // 投机验证要把主模型序列回退到被拒绝草稿之前。混合 / 循环架构只能依靠
    // 逐 token 的状态快照（n_rs_seq）做到这一点；不支持的架构会被原生层清零。
    if (!p.draft_path.empty()) {
        cp.n_rs_seq = static_cast<uint32_t>(p.spec_draft_max);
    }
    // 手工按 token 做 mean/cls/last 池化，因此上下文本身不做池化。
    cp.pooling_type    = LLAMA_POOLING_TYPE_NONE;

    h->ctx = llama_init_from_model(h->model, cp);
    if (h->ctx == nullptr) {
        ht::release_handle_resources(h);
        delete h;
        ht::set_error("ht_load_model: 创建上下文失败（ctx=%d, ngl=%d）", p.ctx, p.ngl);
        return HT_ERR_BACKEND;
    }
    llama_set_embeddings(h->ctx, p.embedding);

    // 混合 / 循环架构（如 qwen35 的 SSM 层）的状态不在逐 token 的 KV 里，
    // llama_memory_seq_rm 无法把序列裁剪到任意位置。此时前缀复用只能走
    // 「新提示词完整覆盖已有序列、直接往后续算」这一条路径。
    h->kv_can_trim_tail =
        !llama_model_is_hybrid(h->model) && !llama_model_is_recurrent(h->model);

    if (!p.draft_path.empty()) {
        struct llama_model_params dmp = mp;
        dmp.load_mtp = true;
        h->draft_model = llama_model_load_from_file(p.draft_path.c_str(), dmp);
        if (h->draft_model == nullptr) {
            ht::release_handle_resources(h);
            delete h;
            ht::set_error("ht_load_model: 加载 draft 模型失败: %s", p.draft_path.c_str());
            return HT_ERR_IO;
        }
        h->draft_vocab = llama_model_get_vocab(h->draft_model);
        if (llama_vocab_n_tokens(h->draft_vocab) != llama_vocab_n_tokens(h->vocab)) {
            ht::release_handle_resources(h);
            delete h;
            ht::set_error("ht_load_model: draft 词表与主模型不兼容");
            return HT_ERR_ARG;
        }

        char arch[128] = {0};
        const int32_t arch_len = llama_model_meta_val_str(
            h->draft_model, "general.architecture", arch, sizeof(arch));
        const std::string arch_s = arch_len > 0 ? std::string(arch, arch_len) : std::string();
        h->draft_is_mtp = llama_model_n_layer_nextn(h->draft_model) > 0 ||
                          arch_s.find("assistant") != std::string::npos ||
                          arch_s.find("mtp") != std::string::npos;

        struct llama_context_params dcp = cp;
        dcp.embeddings = false;
        if (h->draft_is_mtp) {
            // Gemma4 系 MTP 头与主模型共享 KV，通过 ctx_other 连接。
            dcp.ctx_type = LLAMA_CONTEXT_TYPE_MTP;
            dcp.ctx_other = h->ctx;
            dcp.n_outputs_max = 1;
            dcp.n_outputs_max_per_seq = 1;
            // MTP 头没有自己的状态层，不需要回退快照。
            dcp.n_rs_seq = 0;
        }
        h->draft_ctx = llama_init_from_model(h->draft_model, dcp);
        if (h->draft_ctx == nullptr) {
            ht::release_handle_resources(h);
            delete h;
            ht::set_error("ht_load_model: 创建 draft 上下文失败");
            return HT_ERR_BACKEND;
        }
        if (h->draft_is_mtp) {
            llama_set_embeddings_nextn(h->ctx, true, /*masked*/ true);
            llama_set_embeddings_nextn(h->draft_ctx, true, /*masked*/ true);
        }
    }

    if (!p.mmproj_path.empty()) {
        struct mtmd_context_params mcp = mtmd_context_params_default();
        mcp.use_gpu        = (p.backend != "cpu");
        // 显式指定所选后端的设备：CUDA 与 Vulkan 同时注册时，nullptr 会拿到 CUDA 设备。
        mcp.device         = (p.backend == "cpu") ? plan.cpu : devices.front();
        mcp.print_timings  = false;
        mcp.warmup         = false;
        mcp.n_threads      = p.threads;
        mcp.flash_attn_type = cp.flash_attn_type;

        h->mctx = mtmd_init_from_file(p.mmproj_path.c_str(), h->model, mcp);
        if (h->mctx == nullptr) {
            ht::release_handle_resources(h);
            delete h;
            ht::set_error("ht_load_model: 加载 mmproj 失败: %s", p.mmproj_path.c_str());
            return HT_ERR_BACKEND;
        }
    }

    h->loaded.store(true, std::memory_order_release);

    if (!ht::register_handle(h)) {
        ht::release_handle_resources(h);
        delete h;
        ht::set_error("ht_load_model: 模型 id 已存在: %s", id);
        return HT_ERR_ARG;
    }

    *out = h;
    return HT_OK;
}

int32_t ht_unload_model(ht_handle * h) {
    if (h == nullptr) {
        ht::set_error("ht_unload_model: 句柄为空");
        return HT_ERR_ARG;
    }
    if (!h->loaded.load(std::memory_order_acquire)) {
        ht::set_error("ht_unload_model: 模型未加载");
        return HT_ERR_NOT_LOADED;
    }
    h->cancel.store(true, std::memory_order_release);
    {
        std::lock_guard<std::mutex> lk(h->mu);
        ht::release_handle_resources(h);
        h->loaded.store(false, std::memory_order_release);
    }
    ht::unregister_handle(h);
    return HT_OK;
}

int32_t ht_cancel(ht_handle * h) {
    if (h == nullptr) {
        ht::set_error("ht_cancel: 句柄为空");
        return HT_ERR_ARG;
    }
    h->cancel.store(true, std::memory_order_release);
    return HT_OK;
}

int32_t ht_status(const char * id, char * buf, int32_t len) {
    if (id == nullptr || id[0] == '\0') {
        ht::set_error("ht_status: id 为空");
        return HT_ERR_ARG;
    }
    if (buf == nullptr || len <= 0) {
        ht::set_error("ht_status: 输出缓冲区无效");
        return HT_ERR_ARG;
    }
    ht::Handle * h = ht::find_handle(id);
    if (h == nullptr || !h->loaded.load(std::memory_order_acquire)) {
        ht::set_error("ht_status: 模型未加载: %s", id);
        return HT_ERR_NOT_LOADED;
    }

    nlohmann::json st;
    st["id"]        = h->id;
    st["loaded"]    = true;
    st["backend"]   = h->params.backend;
    st["n_ctx"]     = llama_n_ctx(h->ctx);
    st["n_batch"]   = llama_n_batch(h->ctx);
    st["n_ubatch"]  = llama_n_ubatch(h->ctx);
    st["n_embd"]    = llama_model_n_embd(h->model);
    st["embedding"] = h->params.embedding;
    st["pooling"]   = h->params.pooling;
    st["mmproj"]    = (h->mctx != nullptr);

    const std::string s = st.dump();
    if (static_cast<int32_t>(s.size()) >= len) {
        ht::set_error("ht_status: 缓冲区不足（需要 %d 字节）", static_cast<int32_t>(s.size() + 1));
        return HT_ERR_ARG;
    }
    std::memcpy(buf, s.data(), s.size());
    buf[s.size()] = '\0';
    return HT_OK;
}

} // extern "C"
