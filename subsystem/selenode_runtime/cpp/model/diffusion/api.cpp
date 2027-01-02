// 生命周期、全局错误、句柄注册表、日志桥接与模型装载/卸载。
#include "image_internal.h"

#include <algorithm>
#include <cstdarg>
#include <cstdio>
#include <cstring>
#include <filesystem>
#include <memory>
#include <string>
#include <thread>
#include <unordered_map>
#include <utility>
#include <vector>

#include "json.hpp"

namespace {

std::mutex  g_err_mu;
std::string g_last_error;

std::mutex g_reg_mu;
std::unordered_map<std::string, hti::Handle *> g_by_id;
std::vector<hti::Handle *> g_all;

std::atomic<ht_stream_cb> g_log_cb{nullptr};
std::atomic<void *>       g_log_user{nullptr};

void log_bridge(enum sni_log_level_t level, const char * text, void * /*user_data*/) {
    ht_stream_cb cb = g_log_cb.load(std::memory_order_acquire);
    if (cb == nullptr || text == nullptr) {
        return;
    }
    void * user = g_log_user.load(std::memory_order_acquire);
    cb(0, HT_CB_LOG, text, static_cast<int32_t>(std::strlen(text)),
       static_cast<int32_t>(level), user);
}

std::string to_lower(std::string s) {
    std::transform(s.begin(), s.end(), s.begin(),
                   [](unsigned char c) { return static_cast<char>(std::tolower(c)); });
    return s;
}

bool file_exists(const std::string & path) {
    std::error_code ec;
    return std::filesystem::is_regular_file(std::filesystem::u8path(path), ec);
}

std::string sni_error_text() {
    const char * e = sni_get_last_error();
    return (e != nullptr && e[0] != '\0') ? std::string(e) : std::string("未知错误");
}

bool set_opt_string(sni_opt_t * opt, const char * key, const std::string & value) {
    if (sni_opt_set_string(opt, key, value.c_str()) == SNI_STATUS_OK) {
        return true;
    }
    hti::set_error("设置参数 %s 失败: %s", key, sni_error_text().c_str());
    return false;
}

bool set_opt_int(sni_opt_t * opt, const char * key, int64_t value) {
    if (sni_opt_set_int(opt, key, value) == SNI_STATUS_OK) {
        return true;
    }
    hti::set_error("设置参数 %s 失败: %s", key, sni_error_text().c_str());
    return false;
}

bool get_json_string(const nlohmann::json & j, const char * key, std::string & out) {
    auto it = j.find(key);
    if (it == j.end() || !it->is_string()) {
        return false;
    }
    out = it->get<std::string>();
    return true;
}

bool get_json_int(const nlohmann::json & j, const char * key, int64_t & out) {
    auto it = j.find(key);
    if (it == j.end()) {
        return false;
    }
    if (it->is_number_integer()) {
        out = it->get<int64_t>();
        return true;
    }
    if (it->is_number_float()) {
        out = static_cast<int64_t>(it->get<double>());
        return true;
    }
    return false;
}

bool get_json_number(const nlohmann::json & j, const char * key, double & out) {
    auto it = j.find(key);
    if (it == j.end() || !it->is_number()) {
        return false;
    }
    out = it->get<double>();
    return true;
}

bool get_json_bool(const nlohmann::json & j, const char * key, bool & out) {
    auto it = j.find(key);
    if (it == j.end() || !it->is_boolean()) {
        return false;
    }
    out = it->get<bool>();
    return true;
}

int32_t parse_params(const nlohmann::json & j, const std::string & id, hti::ModelParams & p) {
    if (!j.is_object()) {
        hti::set_error("ht_load_model: params_json 必须是 JSON 对象");
        return HT_ERR_ARG;
    }
    if (!get_json_string(j, "model_path", p.model_path) || p.model_path.empty()) {
        hti::set_error("模型 %s: 缺少 model_path", id.c_str());
        return HT_ERR_ARG;
    }
    get_json_string(j, "vae", p.vae);
    get_json_string(j, "audio_vae", p.audio_vae);
    get_json_string(j, "clip_l", p.clip_l);
    get_json_string(j, "t5xxl", p.t5xxl);
    get_json_string(j, "llm", p.llm);
    get_json_string(j, "mmproj_path", p.llm_vision);
    get_json_string(j, "upscale", p.upscale);
    get_json_string(j, "backend", p.backend);
    get_json_string(j, "sampler", p.sampler);

    int64_t v = 0;
    if (get_json_int(j, "threads", v)) {
        p.threads = static_cast<int32_t>(v);
    }
    if (get_json_int(j, "steps", v)) {
        p.steps = static_cast<int32_t>(v);
    }
    double d = 0.0;
    if (get_json_number(j, "cfg", d)) {
        p.cfg = d;
    }
    get_json_bool(j, "preload", p.preload);

    auto vram = j.find("vram");
    if (vram != j.end() && vram->is_object()) {
        if (get_json_int(*vram, "max_gib", v)) {
            p.max_gib = static_cast<int32_t>(v);
        }
        get_json_bool(*vram, "offload_cpu", p.offload_cpu);
        get_json_bool(*vram, "vae_decode", p.vae_decode);
    }

    if (p.threads <= 0) {
        p.threads = static_cast<int32_t>(std::max(1u, std::thread::hardware_concurrency()));
    }
    p.backend = to_lower(p.backend);
    if (p.backend == "auto" || p.backend == "cuda") {
        // 交给图像引擎的默认设备选择（CUDA 优先）。
        p.backend.clear();
    } else if (p.backend == "cpu") {
        p.backend = "cpu";
    }
    return HT_OK;
}

} // namespace

namespace hti {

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
    // ht_unload_model 会释放句柄，必须同时移出 g_all，否则 ht_shutdown 会二次释放。
    for (auto git = g_all.begin(); git != g_all.end(); ++git) {
        if (*git == h) {
            g_all.erase(git);
            break;
        }
    }
}

Handle * find_handle(const std::string & id) {
    std::lock_guard<std::mutex> lk(g_reg_mu);
    auto it = g_by_id.find(id);
    return it == g_by_id.end() ? nullptr : it->second;
}

void release_handle(Handle * h) {
    if (h == nullptr) {
        return;
    }
    if (h->ctx != nullptr) {
        sni_ctx_free(h->ctx);
        h->ctx = nullptr;
    }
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
            std::lock_guard<std::recursive_mutex> lk(h->mu);
            release_handle(h);
            h->loaded.store(false, std::memory_order_release);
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

int32_t map_status(sni_status_t st) {
    switch (st) {
        case SNI_STATUS_OK:                return HT_OK;
        case SNI_STATUS_INVALID_ARGUMENT:
        case SNI_STATUS_UNKNOWN_KEY:
        case SNI_STATUS_TYPE_MISMATCH:
        case SNI_STATUS_OUT_OF_RANGE:      return HT_ERR_ARG;
        case SNI_STATUS_UNSUPPORTED:       return HT_ERR_UNSUPPORTED;
        case SNI_STATUS_OUT_OF_MEMORY:
        case SNI_STATUS_LOAD_FAILED:       return HT_ERR_BACKEND;
        case SNI_STATUS_BUSY:              return HT_ERR_BUSY;
        case SNI_STATUS_CANCELLED:         return HT_ERR_CANCELED;
        case SNI_STATUS_GENERATION_FAILED: return HT_ERR_FATAL;
        default:                          return HT_ERR_INTERNAL;
    }
}

} // namespace hti

namespace imgcap {

int32_t ht_abi_version(void) {
    return HT_ABI_VERSION;
}

int32_t ht_init(const char * cfg_json) {
    if (cfg_json != nullptr && cfg_json[0] != '\0') {
        try {
            auto cfg = nlohmann::json::parse(cfg_json);
            if (!cfg.is_object()) {
                hti::set_error("ht_init: cfg_json 必须是 JSON 对象");
                return HT_ERR_ARG;
            }
        } catch (const std::exception & e) {
            hti::set_error("ht_init: 解析 cfg_json 失败: %s", e.what());
            return HT_ERR_ARG;
        }
    }
    sni_set_log_callback(log_bridge, nullptr);
    return HT_OK;
}

void ht_shutdown(void) {
    hti::unload_all_handles();
    sni_set_log_callback(nullptr, nullptr);
    hti::set_error("");
}

void ht_set_log_callback(ht_stream_cb cb, void * user) {
    g_log_cb.store(cb, std::memory_order_release);
    g_log_user.store(user, std::memory_order_release);
    sni_set_log_callback(cb == nullptr ? nullptr : log_bridge, nullptr);
}

int32_t ht_last_error(char * buf, int32_t len) {
    std::string msg = hti::last_error_text();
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

void ht_free_string(char * s) {
    delete[] s;
}

int32_t ht_load_model(const char * id, const char * params_json, img_handle ** out) {
    if (out == nullptr) {
        hti::set_error("ht_load_model: out 为空");
        return HT_ERR_ARG;
    }
    *out = nullptr;
    if (id == nullptr || id[0] == '\0') {
        hti::set_error("ht_load_model: id 为空");
        return HT_ERR_ARG;
    }
    if (params_json == nullptr) {
        hti::set_error("ht_load_model: params_json 为空");
        return HT_ERR_ARG;
    }

    nlohmann::json j;
    try {
        j = nlohmann::json::parse(params_json);
    } catch (const std::exception & e) {
        hti::set_error("ht_load_model: 解析参数失败: %s", e.what());
        return HT_ERR_ARG;
    }

    hti::ModelParams p;
    const std::string sid = id;
    const int32_t prc = parse_params(j, sid, p);
    if (prc != HT_OK) {
        return prc;
    }

    const std::pair<const char *, const std::string *> files[] = {
        {"model_path", &p.model_path},
        {"vae", &p.vae},
        {"audio_vae", &p.audio_vae},
        {"clip_l", &p.clip_l},
        {"t5xxl", &p.t5xxl},
        {"llm", &p.llm},
        {"mmproj_path", &p.llm_vision},
        {"upscale", &p.upscale},
    };
    for (const auto & f : files) {
        if (f.second->empty()) {
            continue;
        }
        if (!file_exists(*f.second)) {
            hti::set_error("ht_load_model: %s 文件不存在: %s", f.first, f.second->c_str());
            return HT_ERR_IO;
        }
    }

    sni_ctx_opt_t * opt = sni_ctx_opt_create();
    if (opt == nullptr) {
        hti::set_error("ht_load_model: 创建上下文参数失败");
        return HT_ERR_INTERNAL;
    }
    struct OptGuard {
        sni_opt_t * opt;
        ~OptGuard() { sni_opt_free(opt); }
    } guard{opt};

    if (!set_opt_string(opt, "diffusion_model_path", p.model_path) ||
        (!p.vae.empty() && !set_opt_string(opt, "vae_path", p.vae)) ||
        (!p.audio_vae.empty() && !set_opt_string(opt, "audio_vae_path", p.audio_vae)) ||
        (!p.clip_l.empty() && !set_opt_string(opt, "clip_l_path", p.clip_l)) ||
        (!p.t5xxl.empty() && !set_opt_string(opt, "t5xxl_path", p.t5xxl)) ||
        (!p.llm.empty() && !set_opt_string(opt, "llm_path", p.llm)) ||
        (!p.llm_vision.empty() && !set_opt_string(opt, "llm_vision_path", p.llm_vision)) ||
        (!p.backend.empty() && !set_opt_string(opt, "backend", p.backend)) ||
        !set_opt_int(opt, "n_threads", p.threads)) {
        return HT_ERR_ARG;
    }

    if (p.max_gib > 0 &&
        !set_opt_string(opt, "max_vram", "cuda0=" + std::to_string(p.max_gib))) {
        return HT_ERR_ARG;
    }
    std::string params_backend;
    if (p.offload_cpu) {
        params_backend = "cpu";
    }
    if (p.vae_decode) {
        params_backend += params_backend.empty() ? "vae=cpu" : ",vae=cpu";
    }
    if (!params_backend.empty() && !set_opt_string(opt, "params_backend", params_backend)) {
        return HT_ERR_ARG;
    }

    auto * h = new hti::Handle();
    h->id     = sid;
    h->params = p;

    sni_status_t st = sni_ctx_create(opt, &h->ctx);
    if (st != SNI_STATUS_OK || h->ctx == nullptr) {
        hti::set_error("ht_load_model: 创建上下文失败: %s", sni_error_text().c_str());
        delete h;
        return hti::map_status(st == SNI_STATUS_OK ? SNI_STATUS_LOAD_FAILED : st);
    }

    if (p.preload) {
        st = sni_ctx_prepare(h->ctx);
        if (st != SNI_STATUS_OK) {
            hti::set_error("ht_load_model: 预装载模型失败: %s", sni_error_text().c_str());
            hti::release_handle(h);
            delete h;
            return hti::map_status(st == SNI_STATUS_OK ? SNI_STATUS_LOAD_FAILED : st);
        }
    }

    if (!hti::register_handle(h)) {
        hti::release_handle(h);
        delete h;
        hti::set_error("ht_load_model: 模型 id 已存在: %s", id);
        return HT_ERR_ARG;
    }

    h->loaded.store(true, std::memory_order_release);
    *out = h;
    return HT_OK;
}

int32_t ht_unload_model(img_handle * h) {
    if (h == nullptr) {
        hti::set_error("ht_unload_model: 句柄为空");
        return HT_ERR_ARG;
    }
    if (!h->loaded.load(std::memory_order_acquire)) {
        hti::set_error("ht_unload_model: 模型未加载");
        return HT_ERR_NOT_LOADED;
    }
    h->cancel.store(true, std::memory_order_release);
    {
        std::lock_guard<std::recursive_mutex> lk(h->mu);
        hti::release_handle(h);
        h->loaded.store(false, std::memory_order_release);
    }
    hti::unregister_handle(h);
    delete h;
    return HT_OK;
}

int32_t ht_cancel(img_handle * h) {
    if (h == nullptr) {
        hti::set_error("ht_cancel: 句柄为空");
        return HT_ERR_ARG;
    }
    h->cancel.store(true, std::memory_order_release);
    if (h->ctx != nullptr) {
        sni_cancel_generation(h->ctx, SNI_CANCEL_ALL);
    }
    return HT_OK;
}

int32_t ht_status(const char * id, char * buf, int32_t len) {
    if (id == nullptr || id[0] == '\0') {
        hti::set_error("ht_status: id 为空");
        return HT_ERR_ARG;
    }
    if (buf == nullptr || len <= 0) {
        hti::set_error("ht_status: 输出缓冲区无效");
        return HT_ERR_ARG;
    }
    hti::Handle * h = hti::find_handle(id);
    if (h == nullptr || !h->loaded.load(std::memory_order_acquire)) {
        hti::set_error("ht_status: 模型未加载: %s", id);
        return HT_ERR_NOT_LOADED;
    }

    nlohmann::json st;
    st["id"]      = h->id;
    st["loaded"]  = true;
    st["backend"] = h->params.backend.empty() ? "auto" : h->params.backend;
    st["model"]   = sni_get_model_version_name(h->ctx);
    st["upscale"] = !h->params.upscale.empty();
    st["preload"] = h->params.preload;
    st["threads"] = h->params.threads;

    const std::string s = st.dump();
    if (static_cast<int32_t>(s.size()) >= len) {
        hti::set_error("ht_status: 缓冲区不足（需要 %d 字节）",
                       static_cast<int32_t>(s.size() + 1));
        return HT_ERR_ARG;
    }
    std::memcpy(buf, s.data(), s.size());
    buf[s.size()] = '\0';
    return HT_OK;
}

} // namespace imgcap
