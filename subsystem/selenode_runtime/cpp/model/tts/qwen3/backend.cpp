#include "backend.h"
#include "selenode_cpu.h"
#include "qwen3_tts_log.h"

#include <cstdlib>
#include <cctype>

namespace qwen3_tts {

namespace {
struct shared_backend_state {
    sn_backend_t backend = nullptr;
    int32_t ref_count = 0;
};

shared_backend_state & get_shared_backend_state() {
    static shared_backend_state state;
    return state;
}

std::string to_lower_copy(const char * s) {
    std::string out = s ? s : "";
    for (char & c : out) {
        c = (char)std::tolower((unsigned char)c);
    }
    return out;
}

// 后端放置策略（显存不足时把部分权重留在内存）：
//   QWEN3_TTS_BACKEND=cpu
//       全部组件强制 CPU，显存占用为零；
//   QWEN3_TTS_CPU_COMPONENTS=AudioTokenizerDecoder,AudioTokenizerEncoder
//       逗号分隔的组件名（大小写不敏感、支持子串），命中的组件强制 CPU，
//       其余组件仍走 GPU。可把声码器/说话人编码器留在内存，只让 Transformer 占显存。
bool should_force_cpu(const char * component_name) {
    const char * backend_env = std::getenv("QWEN3_TTS_BACKEND");
    if (backend_env) {
        const std::string mode = to_lower_copy(backend_env);
        if (mode == "cpu") {
            return true;
        }
    }

    const char * list_env = std::getenv("QWEN3_TTS_CPU_COMPONENTS");
    if (!list_env || !component_name) {
        return false;
    }
    const std::string list = to_lower_copy(list_env);
    const std::string name = to_lower_copy(component_name);

    size_t pos = 0;
    while (pos <= list.size()) {
        const size_t comma = list.find(',', pos);
        const std::string raw = list.substr(pos, comma == std::string::npos ? std::string::npos : comma - pos);
        const size_t begin = raw.find_first_not_of(" \t");
        if (begin != std::string::npos) {
            const size_t end = raw.find_last_not_of(" \t");
            const std::string item = raw.substr(begin, end - begin + 1);
            if (!item.empty() && name.find(item) != std::string::npos) {
                return true;
            }
        }
        if (comma == std::string::npos) {
            break;
        }
        pos = comma + 1;
    }
    return false;
}
} // namespace

sn_backend_t init_preferred_backend(const char * component_name, std::string * error_msg) {
    if (error_msg) error_msg->clear();

    // 显存不足时的放置策略：命中强制 CPU 的组件不进入共享 GPU 后端
    if (should_force_cpu(component_name)) {
        sn_backend_t cpu_backend = sn_backend_init_by_type(SN_BACKEND_DEVICE_TYPE_CPU, nullptr);
        if (cpu_backend) {
            TTS_LOG( "[Backend] %s -> CPU (forced by QWEN3_TTS_BACKEND/QWEN3_TTS_CPU_COMPONENTS)\n",
                     component_name ? component_name : "component");
            return cpu_backend;
        }
        if (error_msg) {
            *error_msg = "Failed to initialize forced CPU backend for " +
                         std::string(component_name ? component_name : "component");
        }
        return nullptr;
    }

    auto & shared = get_shared_backend_state();
    if (shared.backend) {
        shared.ref_count++;
        sn_backend_dev_t dev = sn_backend_get_device(shared.backend);
        const char * dev_name = dev ? sn_backend_dev_name(dev) : "unknown";
        TTS_LOG( "[Backend] Reusing existing backend: %s\n", dev_name);
        return shared.backend;
    }

    sn_backend_t backend = sn_backend_init_by_type(SN_BACKEND_DEVICE_TYPE_GPU, nullptr);
    if (backend) {
        sn_backend_dev_t dev = sn_backend_get_device(backend);
        const char * dev_name = dev ? sn_backend_dev_name(dev) : "unknown";
        TTS_LOG( "[Backend] Initialized GPU backend: %s\n", dev_name);
    }

    if (!backend) {
        backend = sn_backend_init_by_type(SN_BACKEND_DEVICE_TYPE_ACCEL, nullptr);
        if (backend) {
            sn_backend_dev_t dev = sn_backend_get_device(backend);
            const char * dev_name = dev ? sn_backend_dev_name(dev) : "unknown";
            TTS_LOG( "[Backend] Initialized ACCEL backend: %s\n", dev_name);
        }
    }

    if (!backend) {
        backend = sn_backend_init_by_type(SN_BACKEND_DEVICE_TYPE_CPU, nullptr);
        if (backend) {
            TTS_LOG( "[Backend] Initialized CPU backend (GPU/ACCEL not available)\n");
        }
    }

    if (!backend && error_msg) {
        const char * name = component_name ? component_name : "component";
        *error_msg = "Failed to initialize backend (GPU/ACCEL/CPU) for " + std::string(name);
    }

    if (backend) {
        shared.backend = backend;
        shared.ref_count = 1;
    }

    return backend;
}

void set_cpu_threads(int32_t n_threads) {
    auto & shared = get_shared_backend_state();
    if (shared.backend) {
        sn_backend_dev_t dev = sn_backend_get_device(shared.backend);
        if (dev && sn_backend_dev_type(dev) == SN_BACKEND_DEVICE_TYPE_CPU) {
            sn_backend_cpu_set_n_threads(shared.backend, (int)n_threads);
            TTS_LOG( "  [Backend] CPU threads configured: %d\n", (int)n_threads);
        }
    }
}

void release_preferred_backend(sn_backend_t backend) {
    if (!backend) {
        return;
    }

    auto & shared = get_shared_backend_state();
    if (shared.backend == backend) {
        shared.ref_count--;
        if (shared.ref_count <= 0) {
            sn_backend_free(shared.backend);
            shared.backend = nullptr;
            shared.ref_count = 0;
        }
        return;
    }

    sn_backend_free(backend);
}

} // namespace qwen3_tts
