#ifndef __STABLE_DIFFUSION_H__
#define __STABLE_DIFFUSION_H__

#if defined(_WIN32) || defined(__CYGWIN__)
#ifndef SNI_BUILD_SHARED_LIB
#define SNI_API
#else
#ifdef SNI_BUILD_DLL
#define SNI_API __declspec(dllexport)
#else
#define SNI_API __declspec(dllimport)
#endif
#endif
#else
#if __GNUC__ >= 4
#define SNI_API __attribute__((visibility("default")))
#else
#define SNI_API
#endif
#endif

#include <stdbool.h>
#include <stddef.h>
#include <stdint.h>
#include <string.h>

#ifdef __cplusplus
extern "C" {
#endif

// Opaque handles

typedef struct sni_tensor_t sni_tensor_t;
typedef struct sni_ctx_t sni_ctx_t;
typedef struct sni_result sni_result_t;
typedef struct sni_opt sni_opt_t;
typedef struct sni_upscaler sni_upscaler_t;
typedef struct sni_dgl_ctx_t sni_dgl_ctx_t;
typedef struct sni_dgl_result_t sni_dgl_result_t;
typedef struct sni_dgl_value_t sni_dgl_value_t;

// Status and diagnostics

typedef enum {
    SNI_STATUS_OK                = 0,
    SNI_STATUS_INVALID_ARGUMENT  = 1,
    SNI_STATUS_UNKNOWN_KEY       = 2,
    SNI_STATUS_TYPE_MISMATCH     = 3,
    SNI_STATUS_OUT_OF_RANGE      = 4,
    SNI_STATUS_UNSUPPORTED       = 5,
    SNI_STATUS_OUT_OF_MEMORY     = 6,
    SNI_STATUS_LOAD_FAILED       = 7,
    SNI_STATUS_GENERATION_FAILED = 8,
    SNI_STATUS_BUSY              = 9,
    SNI_STATUS_CANCELLED         = 10,
} sni_status_t;

// Thread-local diagnostic, cleared by successful status/accessor calls.
// Valid until the next API call; free functions and tensor retain preserve it.
SNI_API const char* sni_get_last_error(void);

// Generation metadata

// Returns inferred image parameters and infotext as UTF-8 JSON, or {} when no
// image parameters can be inferred. Does not execute source or read files.
// Borrowed until the next call to this function on the same thread.
// Returns NULL on failure; see sni_get_last_error().
SNI_API const char* sni_get_generation_metadata(const char* source);

typedef enum {
    SNI_METADATA_READ_JSON       = 1u << 0,
    SNI_METADATA_READ_RAW        = 1u << 1,
    SNI_METADATA_READ_BRIEF      = 1u << 2,
    SNI_METADATA_READ_STRUCTURAL = 1u << 3,
} sni_metadata_read_flags_t;

// Reads container metadata without loading a model. Flags may be ORed together;
// zero selects the default text report. Returns NULL on failure.
// Borrowed until the next call to this function on the same thread.
SNI_API const char* sni_read_metadata(const char* path, uint32_t flags);

typedef enum {
    SNI_METADATA_PNG,
    SNI_METADATA_JPEG,
    SNI_METADATA_XMP,
    SNI_METADATA_AVI,
} sni_metadata_format_t;

// Builds PNG iTXt chunks, JPEG COM segments, UTF-8 XMP or an AVI INFO chunk.
// PNG/JPEG/XMP contain the DGL source and inferred infotext; AVI stores source.
// Does not write files. Borrowed bytes remain valid until the next call to this
// function on the same thread. Empty source succeeds with NULL, 0.
// Output pointers are required and cleared on failure.
SNI_API sni_status_t sni_get_metadata_chunk(const char* source, sni_metadata_format_t format, const void** data_out, size_t* size_out);

// File access for generation and DGL contexts

typedef enum {
    SNI_DGL_FILE_READ,
    SNI_DGL_FILE_READ_MODEL,
    SNI_DGL_FILE_WRITE,
} sni_dgl_file_access_t;

// Return false to reject the access. The UTF-8 path is valid only during the callback.
typedef bool (*sni_dgl_file_access_cb_t)(const char* path, sni_dgl_file_access_t access, void* userdata);

// Tensors and media

typedef int32_t sni_tensor_type_t;
#define SNI_TENSOR_U8 1
#define SNI_TENSOR_I32 2
#define SNI_TENSOR_I64 3
#define SNI_TENSOR_F32 4
#define SNI_TENSOR_F64 5

typedef struct {
    uint32_t sample_rate;
    const sni_tensor_t* data;
} sni_audio_t;

typedef struct {
    const sni_tensor_t* data;
    int fps;
    sni_audio_t audio;
} sni_video_t;

// Contiguous dimension first. Images: U8 [C,W,H], audio: F32 [C,N], video: U8 [C,W,H,T].
// create copies data; data_size must exactly match type and shape. Rank <= 8.
// Rank zero is a scalar; zero dimensions represent empty tensors.
SNI_API sni_tensor_t* sni_tensor_create(
    sni_tensor_type_t type,
    size_t rank,
    const int64_t* shape,
    const void* data,
    size_t data_size);

// retain returns the same immutable handle with one additional ownership reference.
SNI_API sni_tensor_t* sni_tensor_retain(const sni_tensor_t* tensor);
SNI_API void sni_tensor_free(sni_tensor_t* tensor);
SNI_API sni_tensor_type_t sni_tensor_type(const sni_tensor_t* tensor);
SNI_API size_t sni_tensor_rank(const sni_tensor_t* tensor);
SNI_API int64_t sni_tensor_dim(const sni_tensor_t* tensor, size_t axis);
SNI_API size_t sni_tensor_byte_size(const sni_tensor_t* tensor);
SNI_API const void* sni_tensor_data(const sni_tensor_t* tensor);

// Saves a NumPy .npy file. NumPy shape is the reverse of sni_tensor shape.
// Failures use sni_get_last_error().
SNI_API bool sni_tensor_save(const sni_tensor_t* tensor, const char* path);

// Options

typedef struct {
    const char* name;
    const char* path;
} sni_embedding_t;

typedef struct {
    bool is_high_noise;
    float multiplier;
    const char* path;
} sni_lora_t;

typedef sni_opt_t sni_ctx_opt_t;
typedef sni_opt_t sni_img_gen_opt_t;
typedef sni_opt_t sni_vid_gen_opt_t;
typedef sni_opt_t sni_upscaler_opt_t;
typedef sni_opt_t sni_upscale_opt_t;

// Parameter keys and types are documented in docs/guides/c_api.md.
// Setters replace values atomically; a failed setter preserves the previous value.
// Strings, arrays and media descriptors are copied. Tensor storage is retained;
// callers may free their tensor handles after a successful setter.
// Do not mutate/free params concurrently with an operation using them.
// The aliases share one C type; constructors bind their purpose at runtime.
SNI_API sni_ctx_opt_t* sni_ctx_opt_create(void);
SNI_API sni_img_gen_opt_t* sni_img_gen_opt_create(void);
SNI_API sni_vid_gen_opt_t* sni_vid_gen_opt_create(void);
SNI_API sni_upscaler_opt_t* sni_upscaler_opt_create(void);
SNI_API sni_upscale_opt_t* sni_upscale_opt_create(void);
SNI_API void sni_opt_free(sni_opt_t* params);

SNI_API sni_status_t sni_opt_set_bool(sni_opt_t* params, const char* key, bool value);
SNI_API sni_status_t sni_opt_set_int(sni_opt_t* params, const char* key, int64_t value);
SNI_API sni_status_t sni_opt_set_float(sni_opt_t* params, const char* key, double value);
SNI_API sni_status_t sni_opt_set_string(sni_opt_t* params, const char* key, const char* value);
SNI_API sni_status_t sni_opt_set_tensor(sni_opt_t* params, const char* key, const sni_tensor_t* tensor);
SNI_API sni_status_t sni_opt_set_tensors(
    sni_opt_t* params,
    const char* key,
    const sni_tensor_t* const* tensors,
    size_t count);
SNI_API sni_status_t sni_opt_set_floats(sni_opt_t* params, const char* key, const float* values, size_t count);
SNI_API sni_status_t sni_opt_set_ints(sni_opt_t* params, const char* key, const int32_t* values, size_t count);
SNI_API sni_status_t sni_opt_set_loras(sni_opt_t* params, const char* key, const sni_lora_t* values, size_t count);
SNI_API sni_status_t sni_opt_set_embeddings(
    sni_opt_t* params,
    const char* key,
    const sni_embedding_t* values,
    size_t count);
SNI_API sni_status_t sni_opt_set_audios(sni_opt_t* params, const char* key, const sni_audio_t* values, size_t count);
SNI_API sni_status_t sni_opt_set_videos(sni_opt_t* params, const char* key, const sni_video_t* values, size_t count);

// Setters/unset reject keys for another purpose. Unsetting an applicable known
// absent key succeeds; unknown keys fail. NULL is not a string value.
SNI_API sni_status_t sni_opt_unset(sni_opt_t* params, const char* key);

// Context and generation

// Output pointers are required and set to NULL on failure. Context creation retains
// its own configuration; params may be freed immediately after the call returns.
SNI_API sni_status_t sni_ctx_create(const sni_ctx_opt_t* params, sni_ctx_t** ctx_out);
SNI_API void sni_ctx_free(sni_ctx_t* ctx);
// Applies to generated programs and model probing. Register or clear while idle.
SNI_API sni_status_t sni_ctx_set_file_access_callback(sni_ctx_t* ctx, sni_dgl_file_access_cb_t callback, void* userdata);
// Probe the model and prepare its configured components without generating.
// Optional for lazy C API use; call after setting file permissions to validate loading.
SNI_API sni_status_t sni_ctx_prepare(sni_ctx_t* ctx);

SNI_API sni_status_t sni_generate_image(sni_ctx_t* ctx, const sni_img_gen_opt_t* params, sni_result_t** result_out);
SNI_API sni_status_t sni_generate_video(sni_ctx_t* ctx, const sni_vid_gen_opt_t* params, sni_result_t** result_out);

SNI_API bool sni_ctx_supports_image_generation(const sni_ctx_t* sni_ctx);
SNI_API bool sni_ctx_supports_video_generation(const sni_ctx_t* sni_ctx);

// Probes model metadata lazily; returns a static string, or "Unknown" on error.
SNI_API const char* sni_get_model_version_name(const sni_ctx_t* sni_ctx);

enum sni_cancel_mode_t {
    // Stop the current generation as soon as possible.
    SNI_CANCEL_ALL,
    // Finish the current image sample, then skip additional batch latents and return completed images.
    SNI_CANCEL_NEW_LATENTS,
    // Clear a pending cancellation request.
    SNI_CANCEL_RESET
};

SNI_API void sni_cancel_generation(sni_ctx_t* sni_ctx, enum sni_cancel_mode_t mode);

// Results

typedef enum {
    SNI_RESULT_INVALID = 0,
    SNI_RESULT_IMAGE   = 1,
    SNI_RESULT_VIDEO   = 2,
} sni_result_kind_t;

// Results own all outputs independently of ctx and params. Views are read-only and
// borrowed until sni_result_free(). Retain a tensor to keep its data independently.
// Media descriptors contain metadata and borrowed immutable tensor handles.
SNI_API sni_result_kind_t sni_result_get_kind(const sni_result_t* result);
SNI_API size_t sni_result_get_image_count(const sni_result_t* result);
SNI_API const sni_tensor_t* sni_result_get_image(const sni_result_t* result, size_t index);

// Materializes contiguous U8 [C,W,H,T] storage on first access.
SNI_API const sni_video_t* sni_result_get_video(const sni_result_t* result);

// Returns the exact UTF-8 DGL program used for inference. Image programs are per image;
// video programs are shared by all frame indices. Host inputs must be supplied again to replay.
SNI_API const char* sni_result_get_generation_info(const sni_result_t* result, size_t index);
SNI_API const sni_audio_t* sni_result_get_audio(const sni_result_t* result);
SNI_API int sni_result_get_fps(const sni_result_t* result);

SNI_API void sni_result_free(sni_result_t* result);

// Callbacks and progress

enum sni_log_level_t {
    SNI_LOG_DEBUG,
    SNI_LOG_VERBOSE,
    SNI_LOG_INFO,
    SNI_LOG_WARN,
    SNI_LOG_ERROR
};

typedef void (*sni_log_cb_t)(enum sni_log_level_t level, const char* text, void* data);
SNI_API void sni_set_log_callback(sni_log_cb_t sni_log_cb, void* data);

typedef void (*sni_progress_cb_t)(int step, int steps, float time, void* data);
SNI_API void sni_set_progress_callback(sni_progress_cb_t cb, void* data);

typedef struct {
    const char* stage;
    const char* detail;
    const char* unit;
    int sample_pass;
    int64_t completed;
    int64_t total;
} sni_generation_progress_t;
typedef void (*sni_generation_progress_cb_t)(const sni_generation_progress_t* progress, void* data);

// Context-local generation events, independent of preview and the legacy progress callback.
// Strings and the event are valid only during the synchronous callback. Callbacks must not throw.
// total == 0 means unknown; sample_pass counts from 1 since callback registration.
// Register/clear only while the context is idle. Passing NULL clears the callback.
SNI_API void sni_set_generation_progress_callback(sni_ctx_t* ctx, sni_generation_progress_cb_t cb, void* data);

typedef struct {
    int sample_pass;
    int total_steps;
} sni_preview_info_t;

// Frames are borrowed during the callback; retain a tensor to keep its snapshot.
typedef void (*sni_preview_cb_t)(int step, int frame_count, const sni_tensor_t* const* frames, bool is_noisy, void* data);

// In each sampling pass, a positive interval previews every Nth denoiser step, while a
// negative interval previews only completed logical step -interval. Zero previews the final
// completed step of the first sampling pass (base-resolution or high-noise).
// Mode is "none", "proj", "tae" or "vae"; invalid input preserves registration.
SNI_API sni_status_t sni_set_preview_callback(
    sni_preview_cb_t cb,
    const char* mode,
    int interval,
    bool denoised,
    bool noisy,
    void* data);

// Query from a preview callback. Passes are numbered from 1 since the last
// sni_set_preview_callback call; total_steps is the actual count in that pass.
// Both fields are zero before sampling starts.
SNI_API sni_preview_info_t sni_get_preview_info();

// Resolves <image:source> markers. The returned U8 [C,W,H] tensor is borrowed
// and copied before the next callback. Register/clear while ctx is idle.
typedef bool (*sni_prompt_image_cb_t)(const char* source, void* data, const sni_tensor_t** image_out);
SNI_API void sni_set_prompt_image_callback(sni_ctx_t* ctx, sni_prompt_image_cb_t cb, void* data);

struct sn_tensor;

typedef bool (*sni_graph_eval_callback_t)(struct sn_tensor* t, bool ask, void* user_data);
SNI_API void sni_set_backend_eval_callback(sni_graph_eval_callback_t cb, void* data);

// Image upscaling

SNI_API sni_status_t sni_upscaler_create(const sni_upscaler_opt_t* opt, sni_upscaler_t** out);
SNI_API void sni_upscaler_free(sni_upscaler_t* upscaler);
SNI_API sni_status_t sni_upscale(sni_upscaler_t* upscaler, const sni_upscale_opt_t* opt, sni_result_t** out);
SNI_API int sni_upscaler_get_scale(const sni_upscaler_t* upscaler);

// Reads model metadata only; returns 0 if it is not a recognized RGB upscaler.
SNI_API int sni_upscaler_probe_scale(const char* model_path);

// DGL (Diffusion Graph Language)

SNI_API const char* sni_dgl_builtin_catalog(void);

// A context shares loaded components across scripts and runs one script at a time.
// Keep the context alive until all calls using it return.
SNI_API sni_dgl_ctx_t* sni_dgl_ctx_create(void);
// Creates a context that releases models after their last use in each run.
SNI_API sni_dgl_ctx_t* sni_dgl_ctx_create_once(void);
SNI_API void sni_dgl_ctx_free(sni_dgl_ctx_t* ctx);
// Sets options on an idle context: max_vram, max_ram, conditioning_cache_size, batched_cfg,
// n_threads, auto_fit, enable_mmap, eager_load, disable_prefetch, disable_segmented_compute,
// embed_metadata (default on; controls generation metadata in DGL image/video saves).
// Threading, placement and weight-loading options invalidate cached models when changed.
SNI_API bool sni_dgl_ctx_set(sni_dgl_ctx_t* ctx, const char* key, const char* value);

// Optional per-context callback. A null callback restores unrestricted file access.
SNI_API bool sni_dgl_ctx_set_file_access_callback(sni_dgl_ctx_t* ctx, sni_dgl_file_access_cb_t callback, void* userdata);

// Callbacks run synchronously on the executing thread. Set or clear while idle.
// Pass counts start at 1 in each run. Data supplied by the library is borrowed
// until the callback returns. Callbacks may request cancellation and must not throw.
typedef void (*sni_dgl_preview_cb_t)(
    const sni_preview_info_t* info,
    int step,
    int frame_count,
    const sni_tensor_t* const* frames,
    bool is_noisy,
    void* userdata);
SNI_API sni_status_t sni_dgl_ctx_set_progress_callback(sni_dgl_ctx_t* ctx, sni_generation_progress_cb_t callback, void* userdata);
// Modes: none, proj, tae, vae. Pass NULL as callback to clear.
// Sampling uses projection previews by default. Positive intervals count
// completed logical steps; supply preview(decoder=...) for tae or vae decoding.
SNI_API sni_status_t sni_dgl_ctx_set_preview_callback(
    sni_dgl_ctx_t* ctx,
    sni_dgl_preview_cb_t callback,
    const char* mode,
    int interval,
    bool denoised,
    bool noisy,
    void* userdata);

typedef struct {
    const char* name;
    const sni_tensor_t* tensor;
} sni_dgl_tensor_input_t;

// Checks syntax and types without creating a context or loading models.
// Set allow_tensor_inputs to accept named tensor parameters in fn main(name, ...).
SNI_API sni_status_t sni_dgl_check(const char* source, bool allow_tensor_inputs);

// Compiles source once per call, binds inputs and executes in the required context.
// Supply every declared tensor parameter exactly once, or NULL, 0 for no inputs.
// The run retains tensors as needed; result tensors can share their storage.
// On failure, *result_out is NULL. Compare the return value with SNI_STATUS_OK.
SNI_API sni_status_t sni_dgl_run(
    sni_dgl_ctx_t* ctx,
    const char* source,
    const sni_dgl_tensor_input_t* inputs,
    size_t input_count,
    sni_dgl_result_t** result_out);
// Thread-safe. Requests cooperative cancellation of the current run only,
// including during compilation; it is checked before execution begins.
// An idle context accepts the request without queuing it for the next run.
SNI_API sni_status_t sni_dgl_ctx_cancel(sni_dgl_ctx_t* ctx);
// Alias for sni_get_last_error().
SNI_API const char* sni_dgl_error(void);

SNI_API void sni_dgl_result_free(sni_dgl_result_t* result);

typedef enum {
    SNI_DGL_VALUE_INVALID = 0,
    SNI_DGL_VALUE_BOOL,
    SNI_DGL_VALUE_INT,
    SNI_DGL_VALUE_NUMBER,
    SNI_DGL_VALUE_STRING,
    SNI_DGL_VALUE_TENSOR,
    SNI_DGL_VALUE_LIST,
    SNI_DGL_VALUE_DICT,
    SNI_DGL_VALUE_OPAQUE = 11,
    SNI_DGL_VALUE_VOID = 12,
    SNI_DGL_VALUE_BYTES = 13,
} sni_dgl_value_kind_t;

// Structured values, names and tensor handles are borrowed from the result.
// Retain tensors to use them after the result is freed.
SNI_API const sni_dgl_value_t* sni_dgl_result_root(const sni_dgl_result_t* result);
SNI_API sni_dgl_value_kind_t sni_dgl_value_kind(const sni_dgl_value_t* value);
SNI_API size_t sni_dgl_value_count(const sni_dgl_value_t* value);
SNI_API const sni_dgl_value_t* sni_dgl_value_at(const sni_dgl_value_t* value, size_t index);
SNI_API const char* sni_dgl_value_name(const sni_dgl_value_t* value);
SNI_API const sni_dgl_value_t* sni_dgl_value_field(const sni_dgl_value_t* value, const char* name);
SNI_API sni_status_t sni_dgl_value_get_bool(const sni_dgl_value_t* value, bool* out);
SNI_API sni_status_t sni_dgl_value_get_int(const sni_dgl_value_t* value, int64_t* out);
SNI_API sni_status_t sni_dgl_value_get_number(const sni_dgl_value_t* value, double* out);
SNI_API sni_status_t sni_dgl_value_get_string(const sni_dgl_value_t* value, const char** out, size_t* size);
// Borrowed immutable bytes, valid until the result is freed. No NUL terminator.
SNI_API sni_status_t sni_dgl_value_get_bytes(const sni_dgl_value_t* value, const void** out, size_t* size);
SNI_API const sni_tensor_t* sni_dgl_value_tensor(const sni_dgl_value_t* value);

// Flat tensor convenience access. Scalar values are materialized as tensors on demand.
SNI_API const char* sni_dgl_result_type(const sni_dgl_result_t* result);
SNI_API size_t sni_dgl_result_count(const sni_dgl_result_t* result);
SNI_API const char* sni_dgl_result_name(const sni_dgl_result_t* result, size_t index);
// Borrowed read-only tensor. Use sni_tensor_retain() to keep it past result free.
SNI_API const sni_tensor_t* sni_dgl_result_tensor(const sni_dgl_result_t* result, const char* name);

// Weight types and model conversion

// same as enum sn_type
enum sni_type_t {
    SNI_TYPE_F32  = 0,
    SNI_TYPE_F16  = 1,
    SNI_TYPE_Q4_0 = 2,
    SNI_TYPE_Q4_1 = 3,
    // SNI_TYPE_Q4_2 = 4, support has been removed
    // SNI_TYPE_Q4_3 = 5, support has been removed
    SNI_TYPE_Q5_0    = 6,
    SNI_TYPE_Q5_1    = 7,
    SNI_TYPE_Q8_0    = 8,
    SNI_TYPE_Q8_1    = 9,
    SNI_TYPE_Q2_K    = 10,
    SNI_TYPE_Q3_K    = 11,
    SNI_TYPE_Q4_K    = 12,
    SNI_TYPE_Q5_K    = 13,
    SNI_TYPE_Q6_K    = 14,
    SNI_TYPE_Q8_K    = 15,
    SNI_TYPE_IQ2_XXS = 16,
    SNI_TYPE_IQ2_XS  = 17,
    SNI_TYPE_IQ3_XXS = 18,
    SNI_TYPE_IQ1_S   = 19,
    SNI_TYPE_IQ4_NL  = 20,
    SNI_TYPE_IQ3_S   = 21,
    SNI_TYPE_IQ2_S   = 22,
    SNI_TYPE_IQ4_XS  = 23,
    SNI_TYPE_I8      = 24,
    SNI_TYPE_I16     = 25,
    SNI_TYPE_I32     = 26,
    SNI_TYPE_I64     = 27,
    SNI_TYPE_F64     = 28,
    SNI_TYPE_IQ1_M   = 29,
    SNI_TYPE_BF16    = 30,
    // SNI_TYPE_Q4_0_4_4 = 31, support has been removed from gguf files
    // SNI_TYPE_Q4_0_4_8 = 32,
    // SNI_TYPE_Q4_0_8_8 = 33,
    SNI_TYPE_TQ1_0 = 34,
    SNI_TYPE_TQ2_0 = 35,
    // SNI_TYPE_IQ4_NL_4_4 = 36,
    // SNI_TYPE_IQ4_NL_4_8 = 37,
    // SNI_TYPE_IQ4_NL_8_8 = 38,
    SNI_TYPE_MXFP4   = 39,  // MXFP4 (1 block)
    SNI_TYPE_NVFP4   = 40,  // NVFP4 (4 blocks, E4M3 scale)
    SNI_TYPE_Q1_0    = 41,
    SNI_TYPE_Q2_0    = 42,
    SNI_TYPE_F8_E4M3 = 43,
    SNI_TYPE_F8_E5M2 = 44,
    SNI_TYPE_COUNT   = 45,
};

SNI_API const char* sni_type_name(enum sni_type_t type);
SNI_API enum sni_type_t str_to_sd_type(const char* str);

SNI_API bool convert(
    const char* input_path,
    const char* vae_path,
    const char* output_path,
    enum sni_type_t output_type,
    const char* tensor_type_rules,
    bool convert_name);

SNI_API bool convert_with_components(
    const char* model_path,
    const char* clip_l_path,
    const char* clip_g_path,
    const char* t5xxl_path,
    const char* diffusion_model_path,
    const char* vae_path,
    const char* output_path,
    enum sni_type_t output_type,
    const char* tensor_type_rules,
    bool convert_name,
    int n_threads,
    const sni_lora_t* loras,
    int lora_count);

// Importance matrix

SNI_API bool load_imatrix(const char* imatrix_path);
SNI_API void save_imatrix(const char* imatrix_path);
SNI_API void enable_imatrix_collection(void);
SNI_API void disable_imatrix_collection(void);

// Devices and system information

// List available sn backend devices, one `name<TAB>description` per line.
// The names are the device names accepted by the --backend / --params-backend
// assignment specs. Returns the number of bytes required, excluding the null
// terminator. Passing nullptr or buffer_size 0 only queries the required size.
SNI_API size_t sni_list_devices(char* buffer, size_t buffer_size);

// Register comma-separated RPC endpoints (host:port) before listing devices.
// Repeated endpoints are safe; nullptr or an empty string is a no-op.
// Returns false if RPC is unavailable or an endpoint has no usable devices.
SNI_API bool sni_add_rpc_servers(const char* servers);

SNI_API int32_t sni_get_num_physical_cores();
SNI_API const char* sni_get_system_info();

// Build information

SNI_API const char* sni_commit(void);
SNI_API const char* sni_version(void);

#ifdef __cplusplus
}
#endif

#endif  // __STABLE_DIFFUSION_H__
