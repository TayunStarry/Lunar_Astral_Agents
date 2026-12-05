#ifndef __SD_CORE_OPTION_TYPES_H__
#define __SD_CORE_OPTION_TYPES_H__

#include "selenode_image.h"

enum rng_type_t {
    STD_DEFAULT_RNG,
    CUDA_RNG,
    CPU_RNG,
    RNG_TYPE_COUNT
};

enum sample_method_t {
    EULER_SAMPLE_METHOD,
    EULER_A_SAMPLE_METHOD,
    HEUN_SAMPLE_METHOD,
    DPM2_SAMPLE_METHOD,
    DPMPP2S_A_SAMPLE_METHOD,
    DPMPP2M_SAMPLE_METHOD,
    DPMPP2Mv2_SAMPLE_METHOD,
    IPNDM_SAMPLE_METHOD,
    IPNDM_V_SAMPLE_METHOD,
    LCM_SAMPLE_METHOD,
    DDIM_TRAILING_SAMPLE_METHOD,
    TCD_SAMPLE_METHOD,
    RES_MULTISTEP_SAMPLE_METHOD,
    RES_2S_SAMPLE_METHOD,
    ER_SDE_SAMPLE_METHOD,
    EULER_CFG_PP_SAMPLE_METHOD,
    EULER_A_CFG_PP_SAMPLE_METHOD,
    EULER_GE_SAMPLE_METHOD,
    DPMPP2M_SDE_SAMPLE_METHOD,
    DPMPP2M_SDE_BT_SAMPLE_METHOD,
    LMS_SAMPLE_METHOD,
    SAMPLE_METHOD_COUNT
};

enum scheduler_t {
    DISCRETE_SCHEDULER,
    KARRAS_SCHEDULER,
    EXPONENTIAL_SCHEDULER,
    AYS_SCHEDULER,
    GITS_SCHEDULER,
    SGM_UNIFORM_SCHEDULER,
    SIMPLE_SCHEDULER,
    SMOOTHSTEP_SCHEDULER,
    KL_OPTIMAL_SCHEDULER,
    LCM_SCHEDULER,
    BONG_TANGENT_SCHEDULER,
    LTX2_SCHEDULER,
    LOGIT_NORMAL_SCHEDULER,
    FLUX2_SCHEDULER,
    FLUX_SCHEDULER,
    BETA_SCHEDULER,
    LLADA_IMAGE_SCHEDULER,
    SCHEDULER_COUNT
};

enum prediction_t {
    EPS_PRED,
    V_PRED,
    EDM_V_PRED,
    FLOW_PRED,
    FLUX_FLOW_PRED,
    SEFI_FLOW_PRED,
    MINIT2I_FLOW_PRED,
    SENSENOVA_U1_FLOW_PRED,
    FLUX3_FLOW_PRED,
    H3_AV_FLOW_PRED,
    MING_IMAGE_FLOW_PRED,
    PREDICTION_COUNT
};

enum lora_apply_mode_t {
    LORA_APPLY_AUTO,
    LORA_APPLY_IMMEDIATELY,
    LORA_APPLY_AT_RUNTIME,
    LORA_APPLY_MODE_COUNT,
};

enum sni_vae_format_t {
    SNI_VAE_FORMAT_AUTO = -1,
    SNI_VAE_FORMAT_FLUX,
    SNI_VAE_FORMAT_SD3,
    SNI_VAE_FORMAT_FLUX2,
    SNI_VAE_FORMAT_WAN,
    SNI_VAE_FORMAT_COUNT,
};

enum sni_cache_mode_t {
    SNI_CACHE_DISABLED = 0,
    SNI_CACHE_EASYCACHE,
    SNI_CACHE_UCACHE,
    SNI_CACHE_DBCACHE,
    SNI_CACHE_TAYLORSEER,
    SNI_CACHE_CACHE_DIT,
    SNI_CACHE_SPECTRUM,
};

enum sni_hires_upscaler_t {
    SNI_HIRES_UPSCALER_NONE,
    SNI_HIRES_UPSCALER_LATENT,
    SNI_HIRES_UPSCALER_LATENT_NEAREST,
    SNI_HIRES_UPSCALER_LATENT_NEAREST_EXACT,
    SNI_HIRES_UPSCALER_LATENT_ANTIALIASED,
    SNI_HIRES_UPSCALER_LATENT_BICUBIC,
    SNI_HIRES_UPSCALER_LATENT_BICUBIC_ANTIALIASED,
    SNI_HIRES_UPSCALER_LANCZOS,
    SNI_HIRES_UPSCALER_NEAREST,
    SNI_HIRES_UPSCALER_MODEL,
    SNI_HIRES_UPSCALER_COUNT,
};

enum sni_control_type_t {
    SNI_CONTROL_TYPE_NONE,
    SNI_CONTROL_TYPE_OPENPOSE,
    SNI_CONTROL_TYPE_DEPTH,
    SNI_CONTROL_TYPE_SCRIBBLE,  // thick lines: scribble, hed, softedge, ted
    SNI_CONTROL_TYPE_CANNY,     // thin lines: canny, lineart, anime lineart, mlsd
    SNI_CONTROL_TYPE_NORMAL,
    SNI_CONTROL_TYPE_SEGMENT,
    SNI_CONTROL_TYPE_TILE,
    SNI_CONTROL_TYPE_REPAINT,  // inpaint, outpaint
    SNI_CONTROL_TYPE_COUNT,
};

const char* sni_rng_type_name(enum rng_type_t rng_type);

enum rng_type_t str_to_rng_type(const char* str);

const char* sni_sample_method_name(enum sample_method_t sample_method);

enum sample_method_t str_to_sample_method(const char* str);

const char* sni_scheduler_name(enum scheduler_t scheduler);

enum scheduler_t str_to_scheduler(const char* str);

const char* sni_prediction_name(enum prediction_t prediction);

enum prediction_t str_to_prediction(const char* str);

const char* sni_lora_apply_mode_name(enum lora_apply_mode_t mode);

enum lora_apply_mode_t str_to_lora_apply_mode(const char* str);

const char* sni_hires_upscaler_name(enum sni_hires_upscaler_t upscaler);

enum sni_hires_upscaler_t str_to_sd_hires_upscaler(const char* str);

const char* sni_control_type_name(enum sni_control_type_t control_type);

enum sni_control_type_t str_to_sd_control_type(const char* str);

enum preview_t {
    PREVIEW_NONE,
    PREVIEW_PROJ,
    PREVIEW_TAE,
    PREVIEW_VAE,
    PREVIEW_COUNT
};
const char* sni_preview_name(enum preview_t preview);
enum preview_t str_to_preview(const char* str);

#endif  // __SD_CORE_OPTION_TYPES_H__
