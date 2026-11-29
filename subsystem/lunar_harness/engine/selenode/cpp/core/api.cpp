// 生命周期、全局错误、句柄注册表与日志桥接。
#include "selenode_internal.h"

#include "mtmd.h"

#include <atomic>
#include <cstdarg>
#include <cstdio>
#include <cstring>
#include <mutex>
#include <string>
#include <unordered_map>
#include <vector>

namespace {

std::mutex  g_err_mu;
std::string g_last_error;

std::atomic<bool> g_backend_ready{false};
std::mutex        g_backend_mu;

std::mutex g_reg_mu;
std::unordered_map<std::string, ht::Handle *> g_by_id;
std::vector<ht::Handle *> g_all;

std::atomic<ht_stream_cb> g_log_cb{nullptr};
std::atomic<void *>       g_log_user{nullptr};

void log_bridge(enum ggml_log_level level, const char * text, void * /*user_data*/) {
    ht_stream_cb cb = g_log_cb.load(std::memory_order_acquire);
    if (cb == nullptr || text == nullptr) {
        return;
    }
    void * user = g_log_user.load(std::memory_order_acquire);
    cb(0, HT_CB_LOG, text, static_cast<int32_t>(std::strlen(text)),
       static_cast<int32_t>(level), user);
}

} // namespace

namespace ht {

void set_error(const char * fmt, ...) {
    char buf[2048];
    va_list ap;
    va_start(ap, fmt);
    std::vsnprintf(buf, sizeof(buf), fmt, ap);
    va_end(ap);
    std::lock_guard<std::mutex> lk(g_err_mu);
    g_last_error = buf;
}

std::string last_error_text() {
    std::lock_guard<std::mutex> lk(g_err_mu);
    return g_last_error;
}

void log_message(int32_t level, const char * fmt, ...) {
    ht_stream_cb cb = g_log_cb.load(std::memory_order_acquire);
    if (cb == nullptr || fmt == nullptr) {
        return;
    }
    char buf[1024];
    va_list ap;
    va_start(ap, fmt);
    const int n = std::vsnprintf(buf, sizeof(buf), fmt, ap);
    va_end(ap);
    const int len = n < 0 ? 0 : (n < static_cast<int>(sizeof(buf)) ? n : static_cast<int>(sizeof(buf)) - 1);
    void * user = g_log_user.load(std::memory_order_acquire);
    cb(0, HT_CB_LOG, buf, len, level, user);
}

bool ensure_backend() {
    std::lock_guard<std::mutex> lk(g_backend_mu);
    if (!g_backend_ready.load(std::memory_order_acquire)) {
        llama_backend_init();
        g_backend_ready.store(true, std::memory_order_release);
    }
    return true;
}

void shutdown_backend() {
    std::lock_guard<std::mutex> lk(g_backend_mu);
    // 进程级寄存表与后端同生命周期：后端关闭后快照无法再恢复。
    kv_cache_registry().clear();
    if (g_backend_ready.load(std::memory_order_acquire)) {
        llama_backend_free();
        g_backend_ready.store(false, std::memory_order_release);
    }
}

bool register_handle(Handle * h) {
    std::lock_guard<std::mutex> lk(g_reg_mu);
    if (g_by_id.find(h->id) != g_by_id.end()) {
        return false;
    }
    g_by_id.emplace(h->id, h);
    g_all.push_back(h);
    return true;
}

void unregister_handle(Handle * h) {
    std::lock_guard<std::mutex> lk(g_reg_mu);
    auto it = g_by_id.find(h->id);
    if (it != g_by_id.end() && it->second == h) {
        g_by_id.erase(it);
    }
}

Handle * find_handle(const std::string & id) {
    std::lock_guard<std::mutex> lk(g_reg_mu);
    auto it = g_by_id.find(id);
    return it == g_by_id.end() ? nullptr : it->second;
}

void unload_all_handles() {
    std::vector<Handle *> all;
    {
        std::lock_guard<std::mutex> lk(g_reg_mu);
        all.swap(g_all);
        g_by_id.clear();
    }
    for (Handle * h : all) {
        {
            std::lock_guard<std::mutex> lk(h->mu);
            release_handle_resources(h);
            h->loaded.store(false);
        }
        delete h;
    }
}

int32_t emit_cb(ht_stream_cb cb, uint32_t ctx_id, int32_t kind,
                const void * data, int32_t len, int32_t flags, void * user) {
    if (cb == nullptr) {
        return 0;
    }
    return cb(ctx_id, kind, data, len, flags, user);
}

char * dup_cstr(const std::string & s) {
    char * p = new char[s.size() + 1];
    std::memcpy(p, s.data(), s.size());
    p[s.size()] = '\0';
    return p;
}

} // namespace ht

extern "C" {

int32_t ht_abi_version(void) {
    return HT_ABI_VERSION;
}

int32_t ht_init(const char * cfg_json) {
    if (cfg_json != nullptr && cfg_json[0] != '\0') {
        try {
            auto cfg = nlohmann::json::parse(cfg_json);
            if (!cfg.is_object()) {
                ht::set_error("ht_init: cfg_json 必须是 JSON 对象");
                return HT_ERR_ARG;
            }
        } catch (const std::exception & e) {
            ht::set_error("ht_init: 解析 cfg_json 失败: %s", e.what());
            return HT_ERR_ARG;
        }
    }

    ht::ensure_backend();
    ht::install_crash_handler();
    llama_log_set(log_bridge, nullptr);
    mtmd_log_set(log_bridge, nullptr);
    // 启动即完成一次 GPU 后端探测：CUDA → Vulkan → CPU，结果在进程内固定。
    ht::init_backend_plan();
    return HT_OK;
}

void ht_shutdown(void) {
    ht::unload_all_handles();
    ht::shutdown_backend();
    ht::set_error("");
}

void ht_set_log_callback(ht_stream_cb cb, void * user) {
    g_log_cb.store(cb, std::memory_order_release);
    g_log_user.store(user, std::memory_order_release);
    if (cb == nullptr) {
        llama_log_set(nullptr, nullptr);
        mtmd_log_set(nullptr, nullptr);
    } else {
        llama_log_set(log_bridge, nullptr);
        mtmd_log_set(log_bridge, nullptr);
    }
}

// 进程级热点智能体名单：装配层按调用频次自动维护后直接推送，
// 不必等下一次模型装载才生效。空串或 "[]" 表示清空。
int32_t ht_set_kv_hot_agents(const char * json) {
    std::vector<std::string> ids;
    if (json != nullptr && json[0] != '\0') {
        try {
            auto arr = nlohmann::json::parse(json);
            if (!arr.is_array()) {
                ht::set_error("ht_set_kv_hot_agents: 参数必须是字符串数组");
                return HT_ERR_ARG;
            }
            for (const auto & item : arr) {
                if (item.is_string()) {
                    ids.push_back(item.get<std::string>());
                }
            }
        } catch (const std::exception & e) {
            ht::set_error("ht_set_kv_hot_agents: 解析名单失败: %s", e.what());
            return HT_ERR_ARG;
        }
    }
    ht::kv_set_hot_agents(ids);
    return HT_OK;
}

int32_t ht_last_error(char * buf, int32_t len) {
    std::string msg = ht::last_error_text();
    if (buf == nullptr || len <= 0) {
        return HT_OK;
    }
    if (msg.empty()) {
        buf[0] = '\0';
        return HT_OK;
    }
    const size_t n = msg.size() < static_cast<size_t>(len - 1)
                         ? msg.size()
                         : static_cast<size_t>(len - 1);
    std::memcpy(buf, msg.data(), n);
    buf[n] = '\0';
    return HT_OK;
}

// 后端探测结果（启动时确定）：{selected, gpu, cuda{available,count,devices[]}, vulkan{...}}
int32_t ht_backend_info(char ** out_json) {    if (out_json == nullptr) {
        ht::set_error("ht_backend_info: out_json 为空");
        return HT_ERR_ARG;
    }
    *out_json = nullptr;
    *out_json = ht::dup_cstr(ht::backend_plan_json());
    return HT_OK;
}

void ht_free_string(char * s) {
    delete[] s;
}
} // extern "C"
