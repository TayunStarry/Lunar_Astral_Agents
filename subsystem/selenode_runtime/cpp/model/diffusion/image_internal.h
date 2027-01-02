// 图像侧内部共享定义：句柄、装载参数与图像编解码。
#ifndef HT_IMAGE_INTERNAL_H
#define HT_IMAGE_INTERNAL_H

#include "selenode_runtime.h"

#include "selenode_image.h"

#include <atomic>
#include <cstddef>
#include <cstdint>
#include <mutex>
#include <string>
#include <vector>

namespace hti {

// ht_load_model 的 params_json 解析结果。
struct ModelParams {
    std::string model_path;  // 扩散模型（qwen-image gguf / safetensors）
    std::string vae;
    std::string audio_vae;  // 音频 VAE（MiniMax H3 等音视频模型）
    std::string clip_l;
    std::string t5xxl;
    std::string llm;      // 文本编码器（Qwen3-VL gguf）
    std::string llm_vision; // 文本编码器的视觉投影（mmproj；指令编辑必需）
    std::string upscale;  // 放大模型（可选）
    std::string backend;  // "" / "cpu" / "cuda0" ...

    // 显存策略：max_gib 为每卡预算（GiB），offload_cpu 把参数放到 CPU，
    // vae_decode 把 VAE 参数放到 CPU（Runtime 的 vram 对象）。
    int32_t max_gib     = 0;
    bool    offload_cpu = false;
    bool    vae_decode  = false;

    int32_t threads = 0;
    bool    preload = true;

    // 生成默认值（请求未给出时使用）。
    int32_t     steps   = 0;
    double      cfg     = 0.0;
    std::string sampler;
};

} // namespace hti

// 图像能力句柄；统一 ABI 以不透明指针持有。
struct img_handle {
    std::string     id;
    hti::ModelParams params;

    sni_ctx_t * ctx = nullptr;

    std::recursive_mutex mu;
    std::atomic<bool>    cancel{false};
    std::atomic<bool>    loaded{false};
};

namespace hti {

using Handle = ::img_handle;

// 全局错误与日志
void        set_error(const char * fmt, ...);
std::string last_error_text();

// 句柄注册表
bool     register_handle(Handle * h);
void     unregister_handle(Handle * h);
Handle * find_handle(const std::string & id);
void     release_handle(Handle * h);
void     unload_all_handles();

// 回调与字符串
int32_t emit_cb(ht_stream_cb cb, uint32_t ctx_id, int32_t kind, const void * data,
                int32_t len, int32_t flags, void * user);
char * dup_cstr(const std::string & s);

// sni_status_t -> HT_ERR_*
int32_t map_status(sni_status_t st);

// 引擎实现（image.cpp 生成 / upscale.cpp 放大）
int32_t image_generate(Handle * h, const char * req_json, ht_stream_cb cb,
                       uint32_t ctx_id, void * user, char ** out_json);
int32_t image_upscale(Handle * h, const char * req_json, char ** out_json);

// 图像编解码（codec.cpp）
std::string base64_encode(const void * data, size_t len);
bool        base64_decode(const std::string & in, std::vector<uint8_t> & out);

// format 为 "png" / "jpeg" / "jpg"。
bool encode_image(const uint8_t * pixels, int width, int height, int channels,
                  const std::string & format, std::string & out);
bool decode_image(const std::vector<uint8_t> & bytes, std::vector<uint8_t> & rgb,
                  int & width, int & height);

} // namespace hti

#endif // HT_IMAGE_INTERNAL_H
