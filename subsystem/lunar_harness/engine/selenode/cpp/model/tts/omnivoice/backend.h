#pragma once
// backend.h: SN backend initialization
//
// All modules use the same pattern: load all backends, pick best GPU,
// keep CPU as fallback. Each backend_init call returns a fresh backend
// pair with its own device context and memory pool, so independent
// ov_contexts never share allocator state and can run concurrently.
// Sharing within one pipeline is done by passing the same BackendPair
// to each module.

#include "selenode_backend.h"
#include "ov-error.h"

#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <string>
#include <thread>

struct BackendPair {
    sn_backend_t backend;
    sn_backend_t cpu_backend;
    bool           has_gpu;
};

// Physical core count heuristic (logical / 2 for HT/SMT).
// Used for SN CPU thread count: GEMM shares SIMD units across hyperthreads,
// so one thread per physical core is optimal.
static int backend_cpu_n_threads(void) {
    int n = (int) std::thread::hardware_concurrency() / 2;
    return n > 0 ? n : 1;
}

// Standalone CPU backend via Registry API (DL-safe, no selenode_cpu.h needed).
// Sets thread count via proc address since sn_backend_cpu_device_init_backend
// ignores its params string and always defaults to SN_DEFAULT_N_THREADS (4).
// Returns NULL on failure.
static sn_backend_t cpu_backend_new(int n_threads) {
    sn_backend_dev_t cpu_dev = sn_backend_dev_by_type(SN_BACKEND_DEVICE_TYPE_CPU);
    sn_backend_t     cpu     = NULL;
    if (cpu_dev) {
        cpu = sn_backend_dev_init(cpu_dev, NULL);
    }
    if (!cpu) {
        cpu = sn_backend_init_by_type(SN_BACKEND_DEVICE_TYPE_CPU, NULL);
    }
    if (!cpu) {
        return NULL;
    }

    sn_backend_dev_t dev = sn_backend_get_device(cpu);
    sn_backend_reg_t reg = dev ? sn_backend_dev_backend_reg(dev) : NULL;
    if (reg) {
        auto set_fn =
            (sn_backend_set_n_threads_t) sn_backend_reg_get_proc_address(reg, "sn_backend_set_n_threads");
        if (set_fn) {
            set_fn(cpu, n_threads);
        }
    }
    return cpu;
}

// Initialize backends: probe CUDA, pick the best one, keep CPU as fallback.
// label: log prefix, e.g. "DiT", "VAE", "LM"
// Each call returns a fresh backend pair with its own memory pool.
// Returns a BackendPair with .backend == NULL when initialisation fails;
// the caller must check this before passing it to any pipeline_*_load.
// Map a sn log level onto the omnivoice vocabulary so bridged lines carry
// the same severity as native ov_log call sites.
static enum ov_log_level ov_log_level_map(enum sn_log_level level) {
    switch (level) {
        case SN_LOG_LEVEL_ERROR:
            return OV_LOG_ERROR;
        case SN_LOG_LEVEL_WARN:
            return OV_LOG_WARN;
        case SN_LOG_LEVEL_DEBUG:
            return OV_LOG_DEBUG;
        default:
            return OV_LOG_INFO;
    }
}

// Collapse exact consecutive duplicate sn log lines and report the total
// count when the run ends (tames the CUDA graph capture "reused" flood).
static void ov_log_bridge(enum sn_log_level level, const char * text, void * user_data) {
    (void) user_data;
    static char last[256] = { 0 };
    static int  count     = 0;

    if (count > 0 && strcmp(text, last) == 0) {
        count++;
        return;
    }

    if (count > 1) {
        ov_log(OV_LOG_INFO, "[Dedup] Previous line repeated %d times total", count);
    }

    // sn lines carry their own trailing newline; strip it so the ov_log
    // sink does not append a second one.
    std::string line(text);
    while (!line.empty() && (line.back() == '\n' || line.back() == '\r')) {
        line.pop_back();
    }
    ov_log(ov_log_level_map(level), "%s", line.c_str());

    strncpy(last, text, sizeof(last) - 1);
    last[sizeof(last) - 1] = 0;
    count                  = 1;
    fflush(stderr);
}

static BackendPair backend_init(const char * label) {
    // Magic static: log callback install and dynamic backend loading
    // happen exactly once, safe under concurrent init calls.
    static const bool loaded = [] {
        sn_log_set(ov_log_bridge, nullptr);
        sn_backend_load_all();
        return true;
    }();
    (void) loaded;

    BackendPair bp = {};

    // SN_BACKEND env var: force a specific device instead of auto-best.
    // Device names: CUDA0, CPU (see sn_backend_dev_name).
    const char * force_backend = std::getenv("SN_BACKEND");
    if (force_backend) {
        bp.backend = sn_backend_init_by_name(force_backend, nullptr);
        if (!bp.backend) {
            // Assemble the device list inline so the log callback gets one
            // self-contained line instead of three. The available list can
            // grow with each backend that registers, so a std::string here
            // keeps the formatting allocation-free for the common case.
            std::string msg = "[Load] SN_BACKEND=";
            msg += force_backend;
            msg += " not found. Available:";
            for (size_t i = 0; i < sn_backend_dev_count(); i++) {
                msg += ' ';
                msg += sn_backend_dev_name(sn_backend_dev_get(i));
            }
            ov_log(OV_LOG_ERROR, "%s", msg.c_str());
            return BackendPair{};
        }
    } else {
        bp.backend = sn_backend_init_best();
    }
    if (!bp.backend) {
        ov_log(OV_LOG_ERROR, "[Load] no backend available");
        return BackendPair{};
    }
    bool best_is_cpu = (strcmp(sn_backend_name(bp.backend), "CPU") == 0);
    int  n_threads   = backend_cpu_n_threads();
    if (best_is_cpu) {
        sn_backend_free(bp.backend);
        bp.backend     = cpu_backend_new(n_threads);
        bp.cpu_backend = bp.backend;
    } else {
        bp.cpu_backend = cpu_backend_new(n_threads);
    }
    if (!bp.cpu_backend) {
        ov_log(OV_LOG_ERROR, "[Load] failed to init CPU backend");
        if (bp.backend && bp.backend != bp.cpu_backend) {
            sn_backend_free(bp.backend);
        }
        return BackendPair{};
    }
    bp.has_gpu = !best_is_cpu;
    ov_log(OV_LOG_INFO, "[Load] %s backend: %s (CPU threads: %d)", label, sn_backend_name(bp.backend), n_threads);
    return bp;
}

// Free a backend pair returned by backend_init.
static void backend_release(sn_backend_t backend, sn_backend_t cpu_backend) {
    if (backend && backend != cpu_backend) {
        sn_backend_free(backend);
    }
    if (cpu_backend) {
        sn_backend_free(cpu_backend);
    }
}

// Create a scheduler from a backend pair.
// max_nodes: graph size hint (4096 for small models, 8192 for large)
// When a GPU is present, use its host buffer type for the CPU backend.
// Pinned memory lets the scheduler keep more ops on GPU instead of
// falling back to CPU with plain malloc.
static sn_backend_sched_t backend_sched_new(BackendPair bp, int max_nodes) {
    sn_backend_t             backends[2] = { bp.backend, bp.cpu_backend };
    sn_backend_buffer_type_t bufts[2]    = { NULL, NULL };
    int                        n           = (bp.backend == bp.cpu_backend) ? 1 : 2;

    bufts[0] = sn_backend_get_default_buffer_type(bp.backend);
    if (n == 2) {
        sn_backend_dev_t         gpu_dev   = sn_backend_get_device(bp.backend);
        sn_backend_buffer_type_t host_buft = gpu_dev ? sn_backend_dev_host_buffer_type(gpu_dev) : NULL;
        bufts[1] = host_buft ? host_buft : sn_backend_get_default_buffer_type(bp.cpu_backend);
    }

    sn_backend_sched_t sched = sn_backend_sched_new(backends, bufts, n, max_nodes, false, true);
    if (!sched) {
        ov_log(OV_LOG_ERROR, "[Load] failed to create scheduler");
        return nullptr;
    }
    return sched;
}
