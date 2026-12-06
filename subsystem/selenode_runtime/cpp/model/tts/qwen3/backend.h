#pragma once

// Qwen3-TTS 后端放置策略：整库共享一个后端实例，按组件可用环境变量强制 CPU。
// GGUF 读取与权重装载统一走 foundation（selenode/foundation/gguf_file.h）。

#include <selenode_backend.h>

#include <cstdint>
#include <string>

namespace qwen3_tts {

sn_backend_t init_preferred_backend(const char* component_name, std::string* error_msg);
void release_preferred_backend(sn_backend_t backend);
void set_cpu_threads(int32_t n_threads);

} // namespace qwen3_tts
