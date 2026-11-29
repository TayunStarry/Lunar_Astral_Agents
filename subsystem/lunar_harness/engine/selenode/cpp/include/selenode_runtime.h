// selenode_runtime.h —— 月枢统一推理架构（Selenode Unified Inference Runtime）的稳定 C ABI。
//
// 约定：
//   - 所有跨边界的文本均为 UTF-8，JSON 以 0 结尾字符串传入；输出 JSON 由
//     ht_free_string 释放。
//   - 句柄由原生侧持有模型与上下文，Go 侧只保存不透明指针。
//   - 同一句柄上的回调串行触发；函数返回后不会再触发回调。
//   - 返回码见 HT_OK 等常量；详细错误用 ht_last_error 读取。
#ifndef SELENODE_RUNTIME_H
#define SELENODE_RUNTIME_H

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

/* 后端探测结果：启动时按 CUDA → Vulkan → CPU 选定唯一 GPU 后端。
   out_json: {selected:"cuda"|"vulkan"|"cpu", gpu:bool,
              cuda:{available,count,devices:[{name,description,memory_free_mib,memory_total_mib}]},
              vulkan:{...}}
   由 ht_free_string 释放。 */
HT_API int32_t ht_backend_info(char ** out_json);

/* 模型装载：params_json 见 engine/selenode/README 或 Go 侧 native.ModelParams */
HT_API int32_t ht_load_model(const char * id, const char * params_json, ht_handle ** out);
HT_API int32_t ht_unload_model(ht_handle * h);
HT_API int32_t ht_cancel(ht_handle * h);
HT_API int32_t ht_status(const char * id, char * buf, int32_t len);
HT_API int32_t ht_last_error(char * buf, int32_t len);
HT_API void    ht_free_string(char * s);

/* 进程级热点智能体名单（跨调用保留 KV 快照的子智能体）。
   json 为字符串数组，例如 ["dialogue_bridging","memory_tagger"]；
   传 "[]" 或空串清空。名单与每个句柄参数里的 kv_cache_hot_agents 取并集，
   运行时推送即可生效，不必等下一次模型装载。 */
HT_API int32_t ht_set_kv_hot_agents(const char * json);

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

/* 图像生成（selenode_runtime_2.dll） */
HT_API int32_t ht_image_generate(ht_handle * h, const char * req_json, ht_stream_cb cb,
                                 uint32_t ctx_id, void * user, char ** out_json);
HT_API int32_t ht_image_upscale(ht_handle * h, const char * req_json, char ** out_json);

/* 语音合成（selenode_runtime_3.dll = Qwen3-TTS，selenode_runtime_4.dll = OmniVoice，
 *          selenode_runtime_9.dll = GPT-SoVITS-cpp / ONNX Runtime）
 *
 * 装载参数 req_json（ht_load_model）：
 *   {"engine":"qwen"|"omnivoice"|"gpt_sovits","model_dir":"...","model":"...","codec":"...",
 *    "resources":"...","voice_design":false,"threads":8}
 *   gpt_sovits 的 model 为 config.json 文件名，resources 为 G2P 资源目录（res/）。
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

/* 音乐生成（selenode_runtime_5.dll = minimaxmusic.cpp / MiniMax Music 3 / GGML）
 *
 * 宿主槽位与 1/2 号库相同：gpu_generate（与主推理、图像、其它音乐模型互斥），
 * 因此音乐库与核心库共享同一份 ggml，切换时由调度器先卸载前者。
 *
 * 装载参数 req_json（ht_load_model）：
 *   {"engine":"minimax_music3","model_dir":"...",
 *    "model":"MiniMax-Music3-language_model-*.gguf",        // LM（8B Qwen3 主干）
 *    "depth":"MiniMax-Music3-rvq_depth_decoder-*.gguf",     // RVQ 深度解码
 *    "cond":"MiniMax-Music3-condition_encoder-*.gguf",      // 条件编码
 *    "dit":"MiniMax-Music3-transformer-*.gguf",             // flow matching DiT
 *    "vocoder":"MiniMax-Music3-vocoder-*.gguf",             // flow VAE
 *    "steps":30,"duration":60,"lm_cfg":1.5,"lm_top_k":50,"dit_cfg":1.7,
 *    "peak_clip":10,"max_batch":1,"use_fa":true}
 *   五个 GGUF 可写相对 model_dir 的文件名；装载是惰性的，权重在首次生成时读入。
 *
 * 生成请求 req_json（ht_music_generate）：
 *   {"caption":"...","lyrics":"[verse]...","duration":60,"steps":30,
 *    "seed":-1,"lm_seed":-1,"lm_cfg":1.5,"lm_top_k":50,"dit_cfg":1.7,
 *    "peak_clip":10,"lm_batch_size":1,"synth_batch_size":1,
 *    "audio_codes":"8113,404,...",        // 可选：省略 AR 阶段，按给定 codes 复现
 *    "out_dir":"...","out_base":"song","return_pcm":false}
 *
 * 生成结果 out_json：
 *   {"sample_rate":44100,"channels":2,"seed":N,"lm_seed":N,
 *    "tracks":[{"path":"...wav","n_samples":T,"sample_rate":44100,"channels":2,
 *               "samples_b64":"..."}...],
 *    "codes":["8113,404,..."]}
 *   每首歌写一个 16bit 立体声 WAV；return_pcm=true 时附交织 float32 采样的 base64。
 */
HT_API int32_t ht_music_generate(ht_handle * h, const char * req_json, ht_stream_cb cb,
                                 uint32_t ctx_id, void * user, char ** out_json);

#ifdef __cplusplus
}
#endif

#endif /* SELENODE_THINKING_H */
