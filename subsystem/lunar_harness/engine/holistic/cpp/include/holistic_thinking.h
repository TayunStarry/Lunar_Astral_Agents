// holistic_thinking.h —— HolisticThinking 统一推理引擎的稳定 C ABI。
//
// 约定：
//   - 所有跨边界的文本均为 UTF-8，JSON 以 0 结尾字符串传入；输出 JSON 由
//     ht_free_string 释放。
//   - 句柄由原生侧持有模型与上下文，Go 侧只保存不透明指针。
//   - 同一句柄上的回调串行触发；函数返回后不会再触发回调。
//   - 返回码见 HT_OK 等常量；详细错误用 ht_last_error 读取。
#ifndef HOLISTIC_THINKING_H
#define HOLISTIC_THINKING_H

#include <stdint.h>

#ifdef __cplusplus
extern "C" {
#endif

#if defined(_WIN32)
#define HT_API __declspec(dllexport)
#else
#define HT_API __attribute__((visibility("default")))
#endif

#define HT_ABI_VERSION 1

/* 返回码 */
#define HT_OK              0
#define HT_ERR_ARG         1
#define HT_ERR_NOT_LOADED  2
#define HT_ERR_BUSY        3
#define HT_ERR_CANCELED    4
#define HT_ERR_BACKEND     5
#define HT_ERR_FATAL       6
#define HT_ERR_UNSUPPORTED 7
#define HT_ERR_IO          8
#define HT_ERR_INTERNAL    9

/* 回调 kind */
#define HT_CB_TOKEN    0
#define HT_CB_THINK    1
#define HT_CB_PROGRESS 2
#define HT_CB_AUDIO    3
#define HT_CB_LOG      4
#define HT_CB_DONE     5

/* 回调返回值：非 0 表示请求取消 */
typedef int32_t (*ht_stream_cb)(uint32_t ctx_id, int32_t kind, const void * data,
                                int32_t len, int32_t flags, void * user);

typedef struct ht_handle ht_handle;

/* 基础生命周期 */
HT_API int32_t ht_abi_version(void);
HT_API int32_t ht_init(const char * cfg_json);
HT_API void    ht_shutdown(void);
HT_API void    ht_set_log_callback(ht_stream_cb cb, void * user);

/* 模型装载：params_json 见 engine/holistic/README 或 Go 侧 native.ModelParams */
HT_API int32_t ht_load_model(const char * id, const char * params_json, ht_handle ** out);
HT_API int32_t ht_unload_model(ht_handle * h);
HT_API int32_t ht_cancel(ht_handle * h);
HT_API int32_t ht_status(const char * id, char * buf, int32_t len);
HT_API int32_t ht_last_error(char * buf, int32_t len);
HT_API void    ht_free_string(char * s);

/* 推理 */
HT_API int32_t ht_chat(ht_handle * h, const char * req_json, ht_stream_cb cb,
                       uint32_t ctx_id, void * user, char ** out_json);
HT_API int32_t ht_embedding(ht_handle * h, const char * req_json, char ** out_json);
HT_API int32_t ht_transcribe(ht_handle * h, const char * req_json, char ** out_json);
HT_API int32_t ht_tokenize(ht_handle * h, const char * text, char ** out_json);

/* 原始 token 补全：不经聊天模板与文本解码，直接返回采样到的词表 id。
   req_json: {prompt, max_tokens|n_predict, temperature, top_p, top_k, min_p,
              repeat_penalty, presence_penalty, seed, stop}
   out_json: {tokens:[id...], count, stop} */
HT_API int32_t ht_token_completion(ht_handle * h, const char * req_json, char ** out_json);

/* 图像生成（holistic_thinking_2.dll） */
HT_API int32_t ht_image_generate(ht_handle * h, const char * req_json, ht_stream_cb cb,
                                 uint32_t ctx_id, void * user, char ** out_json);
HT_API int32_t ht_image_upscale(ht_handle * h, const char * req_json, char ** out_json);

/* 语音合成（holistic_thinking_3.dll = Qwen3-TTS，holistic_thinking_4.dll = OmniVoice）
 *
 * 装载参数 req_json（ht_load_model）：
 *   {"engine":"qwen"|"omnivoice","model_dir":"...","model":"...","codec":"...",
 *    "voice_design":false,"threads":8}
 *
 * 合成请求 req_json（ht_speech_synthesize）：
 *   {"text":"...","lang":"zh","instruct":"...","temperature":0.8,"top_k":50,
 *    "top_p":0.9,"max_tokens":0,"repetition_penalty":1.1,"threads":4,
 *    "seed":0,"postproc":true,
 *    "ref_wav_b64":"...",              // Qwen：完整 WAV 字节
 *    "ref_pcm_b64":"...",              // OmniVoice：24kHz 单声道 float32
 *    "ref_n_samples":0,"ref_text":"..."}
 *
 * 合成结果 out_json：
 *   {"samples_b64":"...","n_samples":123,"sample_rate":24000}
 *   samples_b64 为小端 float32 PCM 的 base64。
 */
HT_API int32_t ht_speech_synthesize(ht_handle * h, const char * req_json, char ** out_json);
HT_API int32_t ht_speech_languages(ht_handle * h, char ** out_json);
HT_API int32_t ht_speech_version(ht_handle * h, char ** out_json);

#ifdef __cplusplus
}
#endif

#endif /* HOLISTIC_THINKING_H */
