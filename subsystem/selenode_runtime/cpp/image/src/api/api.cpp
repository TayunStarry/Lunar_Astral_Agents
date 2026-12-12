#include "api.h"
#include "generation.h"
#include "options.h"
#include "result.h"
#include "tensor.h"

#include <algorithm>
#include <chrono>
#include <cstdio>
#include <cstring>

#include "core/kernel_extend.h"
#include "core/option_types.h"
#include "core/util.h"

static thread_local char last_error[512] = {};

sni_ctx_t::sni_ctx_t()  = default;
sni_ctx_t::~sni_ctx_t() = default;

void sd::api::clear_error() {
    last_error[0] = '\0';
}

sni_status_t sd::api::error(sni_status_t status, const char* key, const char* reason) {
    snprintf(last_error, sizeof(last_error), "%s%s%s", key ? key : "", key ? ": " : "", reason);
    return status;
}

const char* sni_get_last_error(void) {
    return last_error;
}

const char* sni_type_name(enum sni_type_t type) {
    if (type == SNI_TYPE_F8_E4M3) {
        return "f8_e4m3";
    }
    if (type == SNI_TYPE_F8_E5M2) {
        return "f8_e5m2";
    }
    const auto sn_type = sni_type_to_sn_type(type);
    if (sn_type != SN_TYPE_COUNT) {
        return sn_type_name(sn_type);
    }
    return "NONE";
}

enum sni_type_t str_to_sd_type(const char* str) {
    if (!strcmp(str, "f8_e4m3")) {
        return SNI_TYPE_F8_E4M3;
    }
    if (!strcmp(str, "f8_e5m2")) {
        return SNI_TYPE_F8_E5M2;
    }
    for (int i = 0; i < std::min<int>(SNI_TYPE_COUNT, SN_TYPE_COUNT); i++) {
        auto trait = sn_get_type_traits((sn_type)i);
        if (!strcmp(str, trait->type_name)) {
            return (enum sni_type_t)i;
        }
    }
    return SNI_TYPE_COUNT;
}

sni_status_t sni_set_preview_callback(sni_preview_cb_t cb, const char* mode, int interval, bool denoised, bool noisy, void* data) {
    sd::api::clear_error();
    if (!mode)
        return sd::api::error(SNI_STATUS_INVALID_ARGUMENT, "preview.mode", "mode is required");
    const auto parsed = str_to_preview(mode);
    if (parsed == PREVIEW_COUNT)
        return sd::api::error(SNI_STATUS_INVALID_ARGUMENT, "preview.mode", "unknown preview mode");
    sni_set_preview_callback_impl(cb, parsed, interval, denoised, noisy, data);
    return SNI_STATUS_OK;
}

void sni_set_prompt_image_callback(sni_ctx_t* ctx, sni_prompt_image_cb_t callback, void* data) {
    if (!ctx || !ctx->engine)
        return;
    auto& engine = *ctx->engine;
    std::lock_guard<std::recursive_mutex> lock(engine.mutex);
    if (!engine.executing) {
        engine.prompt_image      = callback;
        engine.prompt_image_data = data;
    }
}

void sni_set_generation_progress_callback(sni_ctx_t* ctx, sni_generation_progress_cb_t callback, void* data) {
    if (!ctx || !ctx->engine)
        return;
    auto& engine = *ctx->engine;
    std::lock_guard<std::recursive_mutex> lock(engine.mutex);
    if (!engine.executing) {
        engine.progress      = callback;
        engine.progress_data = data;
        engine.sample_pass   = 0;
    }
}

sni_status_t sni_ctx_create(const sni_ctx_opt_t* options, sni_ctx_t** out) {
    if (out)
        *out = nullptr;
    return sd::api::call([&] {
        if (!out)
            return sd::api::error(SNI_STATUS_INVALID_ARGUMENT, nullptr, "ctx_out is required");
        auto ctx    = std::make_unique<sni_ctx_t>();
        ctx->engine = std::make_unique<sd::api::GenerationContext>(options, sd::api::Context);
        *out        = ctx.release();
        return SNI_STATUS_OK;
    },
                         SNI_STATUS_LOAD_FAILED);
}

void sni_ctx_free(sni_ctx_t* context) {
    delete context;
}

sni_status_t sni_ctx_prepare(sni_ctx_t* context) {
    // 准备阶段要把扩散主干、文本编码器、VAE 依次读盘并放到目标后端，
    // 是整条绘图链路里最长的一段；开始与结束各留一条，配合组件日志定位停点。
    LOG_INFO("图像引擎开始准备组件");
    const auto started = std::chrono::steady_clock::now();
    const auto status  = sd::api::call([&] {
        if (!context || !context->engine)
            return sd::api::error(SNI_STATUS_INVALID_ARGUMENT, nullptr, "context is required");
        auto& engine = *context->engine;
        sd::api::GenerationRun preparation(engine);
        sd::FileAccessScope access(engine.execution.file_access);
        sd::api::execute_program(engine, sd::api::component_program(engine));
        return SNI_STATUS_OK;
    },
                         SNI_STATUS_LOAD_FAILED);
    const auto ms = std::chrono::duration_cast<std::chrono::milliseconds>(
                        std::chrono::steady_clock::now() - started)
                        .count();
    LOG_INFO("图像引擎组件准备结束（状态 %d，用时 %.1f s）", static_cast<int>(status),
             static_cast<double>(ms) / 1000.0);
    return status;
}

void sni_cancel_generation(sni_ctx_t* context, enum sni_cancel_mode_t mode) {
    if (!context || !context->engine)
        return;
    if (mode < SNI_CANCEL_ALL || mode > SNI_CANCEL_RESET)
        mode = SNI_CANCEL_ALL;
    auto& engine = *context->engine;
    std::lock_guard<std::recursive_mutex> lock(engine.mutex);
    if (!engine.executing)
        return;
    engine.cancellation.store(mode);
    if (engine.active_run && mode != SNI_CANCEL_NEW_LATENTS)
        engine.active_run->set_cancelled(mode == SNI_CANCEL_ALL);
}

static const ModelDefinition* context_definition(const sni_ctx_t* context) {
    const ModelDefinition* definition = nullptr;
    sd::api::call([&] {
        if (!context || !context->engine)
            return sd::api::error(SNI_STATUS_INVALID_ARGUMENT, nullptr, "context is required");
        auto& engine      = *context->engine;
        const auto family = engine.family.load();
        if (family != VERSION_COUNT) {
            definition = find_model_definition(family);
        } else {
            std::lock_guard<std::recursive_mutex> lock(engine.mutex);
            sd::FileAccessScope access(engine.execution.file_access);
            definition = &engine.model_definition();
        }
        return SNI_STATUS_OK;
    },
                  SNI_STATUS_LOAD_FAILED);
    return definition;
}

bool sni_ctx_supports_image_generation(const sni_ctx_t* context) {
    const auto* definition = context_definition(context);
    return definition && !definition->traits.supports_video_generation && definition->version != VERSION_ESRGAN && definition->version != VERSION_SEEDVR2 && definition->version != VERSION_RELAY_VSR;
}

bool sni_ctx_supports_video_generation(const sni_ctx_t* context) {
    const auto* definition = context_definition(context);
    return definition && definition->traits.supports_video_generation && definition->version != VERSION_SEEDVR2 && definition->version != VERSION_RELAY_VSR;
}

const char* sni_get_model_version_name(const sni_ctx_t* context) {
    const auto* definition = context_definition(context);
    return definition ? definition->name : "Unknown";
}

sni_status_t sni_ctx_set_file_access_callback(sni_ctx_t* context, sni_dgl_file_access_cb_t callback, void* data) {
    return sd::api::call([&] {
        if (!context || !context->engine)
            return sd::api::error(SNI_STATUS_INVALID_ARGUMENT, nullptr, "context is required");
        auto& engine = *context->engine;
        std::unique_lock<std::recursive_mutex> lock(engine.mutex, std::try_to_lock);
        if (!lock.owns_lock() || engine.executing)
            return sd::api::error(SNI_STATUS_BUSY, nullptr, "context is busy");
        engine.execution.file_access = {callback, data};
        return SNI_STATUS_OK;
    });
}

sni_status_t sni_generate_image(sni_ctx_t* context, const sni_img_gen_opt_t* params, sni_result_t** out) {
    if (out)
        *out = nullptr;
    return sd::api::call([&] {
        if (!out || !context || !context->engine)
            return sd::api::error(SNI_STATUS_INVALID_ARGUMENT, nullptr, "context and result_out are required");
        return sd::api::generate_images(*context->engine, params, out);
    },
                         SNI_STATUS_GENERATION_FAILED);
}

sni_status_t sni_generate_video(sni_ctx_t* context, const sni_vid_gen_opt_t* params, sni_result_t** out) {
    if (out)
        *out = nullptr;
    return sd::api::call([&] {
        if (!out || !context || !context->engine)
            return sd::api::error(SNI_STATUS_INVALID_ARGUMENT, nullptr, "context and result_out are required");
        return sd::api::generate_video(*context->engine, params, out);
    },
                         SNI_STATUS_GENERATION_FAILED);
}
