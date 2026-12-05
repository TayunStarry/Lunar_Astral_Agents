#ifndef __SD_CORE_GGML_EXTEND_BACKEND_H__
#define __SD_CORE_GGML_EXTEND_BACKEND_H__

#include <cstdint>
#include <cstring>
#include <memory>
#include <string>
#include <unordered_map>
#include <vector>

#include "selenode_backend.h"
#include "selenode_kernel.h"
#include "selenode_image.h"

enum class SDBackendModule {
    DIFFUSION,
    TE,
    CLIP_VISION,
    VAE,
    CONTROL_NET,
    PHOTOMAKER,
    UPSCALER,
    DETECTOR,
    AUDIO_ENCODER,
};

struct SDBackendAssignment {
    std::string default_name;
    std::unordered_map<SDBackendModule, std::string> module_names;

    bool empty() const;
    std::string get(SDBackendModule module) const;
    void set_default(const std::string& name);
    void set_module(SDBackendModule module, const std::string& name);
};

struct SDBackendHandleDeleter {
    void operator()(sn_backend_t backend) const;
};

using SDBackendHandle = std::unique_ptr<struct sn_backend, SDBackendHandleDeleter>;
using SDBackendPool   = std::unordered_map<std::string, SDBackendHandle>;

enum class SDSplitMode {
    LAYER,
    ROW,
};

class SDBackendManager {
private:
    SDBackendAssignment runtime_assignment_;
    SDBackendAssignment params_assignment_;
    SDBackendAssignment split_mode_assignment_;
    SDBackendPool backends_;
    std::shared_ptr<SDBackendPool> shared_backends_;

public:
    SDBackendManager() = default;
    explicit SDBackendManager(std::shared_ptr<SDBackendPool> backends)
        : shared_backends_(std::move(backends)) {}
    ~SDBackendManager();

    SDBackendManager(const SDBackendManager&)            = delete;
    SDBackendManager& operator=(const SDBackendManager&) = delete;

    bool init(const char* backend_spec,
              const char* params_backend_spec,
              const char* split_mode_spec,
              std::string* error);
    void reset();

    sn_backend_t runtime_backend(SDBackendModule module);
    sn_backend_t params_backend(SDBackendModule module);

    std::vector<sn_backend_t> runtime_backends(SDBackendModule module);
    sn_backend_t existing_backend(sn_backend_dev_t device) const;

    SDSplitMode split_mode(SDBackendModule module) const;
    sn_backend_buffer_type_t split_buffer_type(sn_backend_t backend,
                                                 const std::vector<float>& tensor_split);

    bool runtime_backend_is_cpu(SDBackendModule module);
    bool params_backend_is_cpu(SDBackendModule module);
    bool params_backend_is_disk(SDBackendModule module) const;
    bool params_backend_follows_runtime(SDBackendModule module) const;
    bool runtime_backend_supports_host_buffer(SDBackendModule module);

private:
    bool validate(std::string* error) const;
    sn_backend_t init_cached_backend(const std::string& name);
};

bool sni_backend_is(sn_backend_t backend, const std::string& name);
bool sni_backend_is_cpu(sn_backend_t backend);
bool sni_backend_supports_cuda_mma(sn_backend_t backend);
bool sni_backend_supports_hip_mma(sn_backend_t backend);
bool sni_backend_supports_conv_implicit_gemm(sn_backend_t backend, bool conv3d);
sn_backend_t sni_backend_cpu_init();
bool sni_backend_cpu_set_n_threads(sn_backend_t backend_cpu, int n_threads);
void sni_backend_set_buffer_cache_enabled(sn_backend_t backend, bool enabled);
void sni_backend_clear_buffer_cache(sn_backend_t backend);

std::string sni_backend_resolve_name(const std::string& name);
bool sni_parse_backend_assignment(const std::string& spec, SDBackendAssignment* assignment, std::string* error);
bool sni_parse_flash_attention_assignment(const std::string& spec, SDBackendAssignment* assignment, std::string* error);
bool sni_parse_conv_direct_assignment(const std::string& spec, SDBackendAssignment* assignment, std::string* error);
const char* sni_backend_module_name(SDBackendModule module);
void sn_ext_im_set_f32_1d(const struct sn_tensor* tensor, int i, float value);
bool add_rpc_devices(const std::string& servers);
void sn_ext_backend_tensor_get_and_sync(sn_backend_t backend, const sn_tensor* tensor, void* data, size_t offset, size_t size);
float sn_ext_backend_tensor_get_f32(sn_tensor* tensor);
#endif  // __SD_CORE_GGML_EXTEND_BACKEND_H__
