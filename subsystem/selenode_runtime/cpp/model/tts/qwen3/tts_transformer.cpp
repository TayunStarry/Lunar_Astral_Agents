#include "tts_transformer.h"
#include "qwen3_tts_log.h"
#include "backend.h"
#include "qwen3_tts_mask.h"
#include "foundation/gguf_file.h"
#include "channel/text_channel.h"
#include "model/sampling.h"

#include <cmath>
#include <cstring>
#include <cstdio>
#include <algorithm>
#include <numeric>
#include <random>
#include <unordered_set>
#include <cstdlib>
#include <cctype>
#include <sys/stat.h>

namespace qwen3_tts {

namespace {
// CrispASR 等第三方转换器使用 qwen3tts.* 命名（如 qwen3tts.talker.d_model），
// 本引擎使用 qwen3-tts.* 命名。这里做键名别名，兼容两种 GGUF。
struct gguf_key_alias {
    const char * canonical;
    const char * alternative;
};

const gguf_key_alias GGUF_KEY_ALIASES[] = {
    {"qwen3-tts.text.vocab_size",                    "qwen3tts.talker.text_vocab_size"},
    {"qwen3-tts.text_vocab_size",                    "qwen3tts.talker.text_vocab_size"},
    {"qwen3-tts.text.embedding_dim",                 "qwen3tts.talker.text_hidden_size"},
    {"qwen3-tts.text_hidden_size",                   "qwen3tts.talker.text_hidden_size"},
    {"qwen3-tts.talker.embedding_length",            "qwen3tts.talker.d_model"},
    {"qwen3-tts.embedding_length",                   "qwen3tts.talker.d_model"},
    {"qwen3-tts.talker.block_count",                 "qwen3tts.talker.n_layers"},
    {"qwen3-tts.block_count",                        "qwen3tts.talker.n_layers"},
    {"qwen3-tts.talker.attention.head_count",        "qwen3tts.talker.n_heads"},
    {"qwen3-tts.attention.head_count",               "qwen3tts.talker.n_heads"},
    {"qwen3-tts.talker.attention.head_count_kv",     "qwen3tts.talker.n_kv_heads"},
    {"qwen3-tts.attention.head_count_kv",            "qwen3tts.talker.n_kv_heads"},
    {"qwen3-tts.talker.feed_forward_length",         "qwen3tts.talker.ff_dim"},
    {"qwen3-tts.feed_forward_length",                "qwen3tts.talker.ff_dim"},
    {"qwen3-tts.talker.attention.key_length",        "qwen3tts.talker.head_dim"},
    {"qwen3-tts.attention.key_length",               "qwen3tts.talker.head_dim"},
    {"qwen3-tts.talker.attention.layer_norm_rms_epsilon", "qwen3tts.talker.rms_norm_eps"},
    {"qwen3-tts.attention.layer_norm_rms_epsilon",   "qwen3tts.talker.rms_norm_eps"},
    {"qwen3-tts.talker.rope.freq_base",              "qwen3tts.talker.rope_theta"},
    {"qwen3-tts.rope.freq_base",                     "qwen3tts.talker.rope_theta"},
    {"qwen3-tts.talker.codec_vocab_size",            "qwen3tts.talker.vocab_size"},
    {"qwen3-tts.vocab_size",                         "qwen3tts.talker.vocab_size"},
    {"qwen3-tts.talker.num_codebooks",               "qwen3tts.talker.n_code_groups"},
    {"qwen3-tts.num_code_groups",                    "qwen3tts.talker.n_code_groups"},
    {"qwen3-tts.code_pred.layer_count",              "qwen3tts.code_pred.n_layers"},
    {"qwen3-tts.code_predictor.layer_count",         "qwen3tts.code_pred.n_layers"},
    {"qwen3-tts.code_pred.vocab_size",               "qwen3tts.code_pred.vocab_size"},
    {"qwen3-tts.code_predictor.vocab_size",          "qwen3tts.code_pred.vocab_size"},
    {"qwen3-tts.codec.pad_id",                       "qwen3tts.talker.codec_pad_id"},
    {"qwen3-tts.codec.bos_id",                       "qwen3tts.talker.codec_bos_id"},
    {"qwen3-tts.codec.eos_id",                       "qwen3tts.talker.codec_eos_token_id"},
    {"qwen3-tts.codec.eos_token_id",                 "qwen3tts.talker.codec_eos_token_id"},
    {"qwen3-tts.tts_bos_token_id",                   "qwen3tts.tts_bos_token_id"},
    {"qwen3-tts.tts.bos_token_id",                   "qwen3tts.tts_bos_token_id"},
    {"qwen3-tts.tts.bos_id",                         "qwen3tts.tts_bos_token_id"},
    {"qwen3-tts.tts_eos_token_id",                   "qwen3tts.tts_eos_token_id"},
    {"qwen3-tts.tts.eos_token_id",                   "qwen3tts.tts_eos_token_id"},
    {"qwen3-tts.tts.eos_id",                         "qwen3tts.tts_eos_token_id"},
    {"qwen3-tts.tts_pad_token_id",                   "qwen3tts.tts_pad_token_id"},
    {"qwen3-tts.tts.pad_token_id",                   "qwen3tts.tts_pad_token_id"},
    {"qwen3-tts.tts.pad_id",                         "qwen3tts.tts_pad_token_id"},
    {"qwen3-tts.codec.think_id",                     "qwen3tts.talker.codec_think_id"},
    {"qwen3-tts.codec_think_id",                     "qwen3tts.talker.codec_think_id"},
    {"qwen3-tts.codec.nothink_id",                   "qwen3tts.talker.codec_nothink_id"},
    {"qwen3-tts.codec_nothink_id",                   "qwen3tts.talker.codec_nothink_id"},
    {"qwen3-tts.codec.think_bos_id",                 "qwen3tts.talker.codec_think_bos_id"},
    {"qwen3-tts.codec_think_bos_id",                 "qwen3tts.talker.codec_think_bos_id"},
    {"qwen3-tts.codec.think_eos_id",                 "qwen3tts.talker.codec_think_eos_id"},
    {"qwen3-tts.codec_think_eos_id",                 "qwen3tts.talker.codec_think_eos_id"},
};

const char * alias_for_key(const char * key) {
    for (const auto & entry : GGUF_KEY_ALIASES) {
        if (std::strcmp(entry.canonical, key) == 0) {
            return entry.alternative;
        }
    }
    return nullptr;
}
}

TTSTransformer::TTSTransformer() = default;

TTSTransformer::~TTSTransformer() {
    unload_model();
}

void TTSTransformer::unload_model() {
    free_code_pred_step_cache();
    free_tts_kv_cache(state_.cache);
    free_tts_kv_cache(state_.code_pred_cache);
    free_transformer_model(model_);

    coreml_code_predictor_.unload();
    use_coreml_code_predictor_ = false;
    coreml_code_predictor_path_.clear();
    skip_code_pred_layers_ = false;

    if (state_.sched) {
        sn_backend_sched_free(state_.sched);
        state_.sched = nullptr;
    }
    if (state_.backend) {
        release_preferred_backend(state_.backend);
        state_.backend = nullptr;
    }
    if (state_.backend_cpu) {
        sn_backend_free(state_.backend_cpu);
        state_.backend_cpu = nullptr;
    }

    state_.compute_meta.clear();
    last_hidden_.clear();
    embd_row_fp16_scratch_.clear();
    host_embed_cache_.clear();
}

bool TTSTransformer::load_model(const std::string & model_path) {
    unload_model();

    skip_code_pred_layers_ = false;
#if defined(__APPLE__)
    const char * use_coreml_env = std::getenv("QWEN3_TTS_USE_COREML");
    bool coreml_disabled = false;
    if (use_coreml_env && use_coreml_env[0] != '\0') {
        std::string use_coreml = use_coreml_env;
        std::transform(use_coreml.begin(), use_coreml.end(), use_coreml.begin(),
                       [](unsigned char c) { return (char) std::tolower(c); });
        coreml_disabled = use_coreml == "0" || use_coreml == "false" ||
                          use_coreml == "off" || use_coreml == "no";
    }

    if (!coreml_disabled) {
        std::string coreml_path;
        const char * override_env = std::getenv("QWEN3_TTS_COREML_MODEL");
        if (override_env && override_env[0] != '\0') {
            coreml_path = override_env;
        } else {
            size_t slash = model_path.find_last_of("/\\");
            const std::string model_dir = (slash == std::string::npos) ? "." : model_path.substr(0, slash);
            coreml_path = model_dir + "/coreml/code_predictor.mlpackage";
        }

        struct stat st = {};
        if (stat(coreml_path.c_str(), &st) == 0) {
            // Skip SN code-predictor weights when CoreML package is present.
            skip_code_pred_layers_ = true;
        } else if (use_coreml_env && use_coreml_env[0] != '\0') {
            // Explicit opt-in should remain strict to surface configuration errors.
            skip_code_pred_layers_ = true;
        }
    }
#endif

    auto gf = selenode::GgufFile::open(model_path, &error_msg_);
    if (!gf) {
        return false;
    }
    
    if (!parse_config(*gf)) {
        return false;
    }
    
    if (!create_tensors(*gf)) {
        return false;
    }
    
    if (!load_tensor_data(*gf)) {
        free_transformer_model(model_);
        return false;
    }
    
    state_.backend = init_preferred_backend("TTSTransformer", &error_msg_);
    if (!state_.backend) {
        return false;
    }
    sn_backend_dev_t device = sn_backend_get_device(state_.backend);
    const char * device_name = device ? sn_backend_dev_name(device) : "Unknown";
    bool is_gpu = device && sn_backend_dev_type(device) != SN_BACKEND_DEVICE_TYPE_CPU;
    TTS_LOG( "  [Backend] Active: %s [%s]\n", device_name, is_gpu ? "GPU Acceleration" : "CPU Only");

    if (device && sn_backend_dev_type(device) != SN_BACKEND_DEVICE_TYPE_CPU) {
        state_.backend_cpu = sn_backend_init_by_type(SN_BACKEND_DEVICE_TYPE_CPU, nullptr);
        if (!state_.backend_cpu) {
            error_msg_ = "Failed to initialize CPU fallback backend for TTSTransformer";
            return false;
        }
    }
    
    std::vector<sn_backend_t> backends;
    backends.push_back(state_.backend);
    if (state_.backend_cpu) {
        backends.push_back(state_.backend_cpu);
    }
    state_.sched = sn_backend_sched_new(backends.data(), nullptr, (int)backends.size(), QWEN3_TTS_MAX_NODES, false, true);
    if (!state_.sched) {
        error_msg_ = "Failed to create backend scheduler";
        return false;
    }
    
    state_.compute_meta.resize(sn_tensor_overhead() * QWEN3_TTS_MAX_NODES + sn_graph_overhead());

    if (!try_init_coreml_code_predictor(model_path)) {
        return false;
    }
    
    return true;
}

bool TTSTransformer::try_init_coreml_code_predictor(const std::string & model_path) {
    // model_path 仅在 Apple 平台分支使用，其余平台显式标记避免 -Wunused-parameter
#if !defined(__APPLE__)
    (void) model_path;
#endif
    use_coreml_code_predictor_ = false;
    coreml_code_predictor_path_.clear();

    const char * use_coreml_env = std::getenv("QWEN3_TTS_USE_COREML");
    bool coreml_disabled = false;
    if (use_coreml_env && use_coreml_env[0] != '\0') {
        std::string use_coreml = use_coreml_env;
        std::transform(use_coreml.begin(), use_coreml.end(), use_coreml.begin(),
                       [](unsigned char c) { return (char) std::tolower(c); });
        coreml_disabled = use_coreml == "0" || use_coreml == "false" ||
                          use_coreml == "off" || use_coreml == "no";
    }

    if (coreml_disabled) {
        return true;
    }

#if !defined(__APPLE__)
    if (use_coreml_env && use_coreml_env[0] != '\0') {
        TTS_LOG( "  CoreML code predictor requested but this build is not on Apple platform\n");
    }
    return true;
#else
    std::string coreml_path;
    const char * override_env = std::getenv("QWEN3_TTS_COREML_MODEL");
    if (override_env && override_env[0] != '\0') {
        coreml_path = override_env;
    } else {
        size_t slash = model_path.find_last_of("/\\");
        const std::string model_dir = (slash == std::string::npos) ? "." : model_path.substr(0, slash);
        coreml_path = model_dir + "/coreml/code_predictor.mlpackage";
    }

    if (!coreml_code_predictor_.load(coreml_path, model_.config.n_codebooks - 1)) {
        if (skip_code_pred_layers_) {
            error_msg_ = "CoreML code predictor load failed in strict mode: " + coreml_code_predictor_.get_error();
            return false;
        } else {
            TTS_LOG( "  CoreML code predictor load failed: %s\n",
                    coreml_code_predictor_.get_error().c_str());
            TTS_LOG( "  Falling back to SN code predictor\n");
            return true;
        }
    }

    use_coreml_code_predictor_ = true;
    coreml_code_predictor_path_ = coreml_path;
    TTS_LOG( "  CoreML code predictor enabled: %s\n", coreml_code_predictor_path_.c_str());
    return true;
#endif
}

bool TTSTransformer::parse_config(const selenode::GgufFile & file) {
    auto find_any = [&](std::initializer_list<const char *> keys) -> const char * {
        for (const char * key : keys) {
            if (file.has_key(key)) {
                return key;
            }
        }
        // 兼容第三方转换器的 qwen3tts.* 元数据键
        for (const char * key : keys) {
            const char * alt = alias_for_key(key);
            if (alt && file.has_key(alt)) {
                return alt;
            }
        }
        return nullptr;
    };

    auto get_u32_any = [&](std::initializer_list<const char *> keys, int32_t default_val) -> int32_t {
        const char * key = find_any(keys);
        return key ? (int32_t)file.kv_u32(key, (uint32_t)default_val) : default_val;
    };
    
    auto get_f32_any = [&](std::initializer_list<const char *> keys, float default_val) -> float {
        const char * key = find_any(keys);
        return key ? file.kv_f32(key, default_val) : default_val;
    };
    
    auto & cfg = model_.config;
    cfg.text_vocab_size = get_u32_any({
        "qwen3-tts.text.vocab_size",
        "qwen3-tts.text_vocab_size",
        "qwen3tts.talker.text_vocab_size",
    }, 151936);
    cfg.text_embd_dim = get_u32_any({
        "qwen3-tts.text.embedding_dim",
        "qwen3-tts.text_hidden_size",
        "qwen3tts.talker.text_hidden_size",
    }, 2048);
    cfg.hidden_size = get_u32_any({
        "qwen3-tts.talker.embedding_length",
        "qwen3-tts.embedding_length",
        "qwen3tts.talker.embedding_length",
        "qwen3tts.talker.d_model",
    }, 1024);
    cfg.n_layers = get_u32_any({
        "qwen3-tts.talker.block_count",
        "qwen3-tts.block_count",
        "qwen3tts.talker.block_count",
        "qwen3tts.talker.n_layers",
    }, 28);
    cfg.n_attention_heads = get_u32_any({
        "qwen3-tts.talker.attention.head_count",
        "qwen3-tts.attention.head_count",
        "qwen3tts.talker.attention.head_count",
        "qwen3tts.talker.n_heads",
    }, 16);
    cfg.n_key_value_heads = get_u32_any({
        "qwen3-tts.talker.attention.head_count_kv",
        "qwen3-tts.attention.head_count_kv",
        "qwen3tts.talker.attention.head_count_kv",
        "qwen3tts.talker.n_kv_heads",
    }, 8);
    cfg.intermediate_size = get_u32_any({
        "qwen3-tts.talker.feed_forward_length",
        "qwen3-tts.feed_forward_length",
        "qwen3tts.talker.feed_forward_length",
        "qwen3tts.talker.ff_dim",
    }, 3072);
    cfg.head_dim = get_u32_any({
        "qwen3-tts.talker.attention.key_length",
        "qwen3-tts.attention.key_length",
        "qwen3tts.talker.attention.key_length",
        "qwen3tts.talker.head_dim",
    }, 128);
    cfg.rms_norm_eps = get_f32_any({
        "qwen3-tts.talker.attention.layer_norm_rms_epsilon",
        "qwen3-tts.attention.layer_norm_rms_epsilon",
        "qwen3tts.talker.attention.layer_norm_rms_epsilon",
        "qwen3tts.talker.rms_norm_eps",
    }, 1e-6f);
    cfg.rope_theta = get_f32_any({
        "qwen3-tts.talker.rope.freq_base",
        "qwen3-tts.rope.freq_base",
        "qwen3tts.talker.rope.freq_base",
        "qwen3tts.talker.rope_theta",
    }, 1000000.0f);

    cfg.codec_vocab_size = get_u32_any({
        "qwen3-tts.talker.codec_vocab_size",
        "qwen3-tts.vocab_size",
        "qwen3tts.talker.vocab_size",
    }, 3072);
    cfg.n_codebooks = get_u32_any({
        "qwen3-tts.talker.num_codebooks",
        "qwen3-tts.num_code_groups",
        "qwen3tts.talker.num_codebooks",
        "qwen3tts.talker.n_code_groups",
    }, 16);

    cfg.code_pred_layers = get_u32_any({
        "qwen3-tts.code_pred.layer_count",
        "qwen3-tts.code_predictor.layer_count",
        "qwen3tts.code_pred.layer_count",
        "qwen3tts.code_pred.n_layers",
    }, 5);
    cfg.code_pred_vocab_size = get_u32_any({
        "qwen3-tts.code_pred.vocab_size",
        "qwen3-tts.code_predictor.vocab_size",
        "qwen3tts.code_pred.vocab_size",
    }, 2048);

    cfg.codec_pad_id = get_u32_any({
        "qwen3-tts.codec.pad_id",
        "qwen3tts.talker.codec_pad_id",
    }, 2148);
    cfg.codec_bos_id = get_u32_any({
        "qwen3-tts.codec.bos_id",
        "qwen3tts.talker.codec_bos_id",
    }, 2149);
    cfg.codec_eos_id = get_u32_any({
        "qwen3-tts.codec.eos_id",
        "qwen3-tts.codec.eos_token_id",
        "qwen3tts.talker.codec_eos_id",
        "qwen3tts.talker.codec_eos_token_id",
    }, 2150);

    cfg.tts_bos_token_id = get_u32_any({
        "qwen3-tts.tts_bos_token_id",
        "qwen3-tts.tts.bos_token_id",
        "qwen3-tts.tts.bos_id",
    }, 151672);
    cfg.tts_eos_token_id = get_u32_any({
        "qwen3-tts.tts_eos_token_id",
        "qwen3-tts.tts.eos_token_id",
        "qwen3-tts.tts.eos_id",
    }, 151673);
    cfg.tts_pad_token_id = get_u32_any({
        "qwen3-tts.tts_pad_token_id",
        "qwen3-tts.tts.pad_token_id",
        "qwen3-tts.tts.pad_id",
    }, 151671);

    cfg.codec_think_id = get_u32_any({
        "qwen3-tts.codec.think_id",
        "qwen3-tts.codec_think_id",
        "qwen3tts.talker.codec_think_id",
    }, 2154);
    cfg.codec_nothink_id = get_u32_any({
        "qwen3-tts.codec.nothink_id",
        "qwen3-tts.codec_nothink_id",
        "qwen3tts.talker.codec_nothink_id",
    }, 2155);
    cfg.codec_think_bos_id = get_u32_any({
        "qwen3-tts.codec.think_bos_id",
        "qwen3-tts.codec_think_bos_id",
        "qwen3tts.talker.codec_think_bos_id",
    }, 2156);
    cfg.codec_think_eos_id = get_u32_any({
        "qwen3-tts.codec.think_eos_id",
        "qwen3-tts.codec_think_eos_id",
        "qwen3tts.talker.codec_think_eos_id",
    }, 2157);

    cfg.english_language_id = get_u32_any({
        "qwen3-tts.language.english_id",
        "qwen3-tts.codec.language.english_id",
        "qwen3-tts.language_id",
    }, 2050);
    
    return true;
}

// CrispASR 转换的 VoiceDesign GGUF 沿用上游社区命名，
// 这里映射到本引擎内部命名（talker.text_embd / codec_embd / codec_head，
// code_pred.codec_embd / lm_head）。返回原名的其余张量不受影响。
static std::string canonical_tensor_name(const char * name) {
    if (strcmp(name, "talker.token_embd_text.weight") == 0) return "talker.text_embd.weight";
    if (strcmp(name, "talker.token_embd.weight") == 0) return "talker.codec_embd.weight";
    if (strcmp(name, "talker.output.weight") == 0) return "talker.codec_head.weight";

    int idx = -1;
    if (sscanf(name, "code_pred.token_embd.%d.weight", &idx) == 1) {
        char buf[SN_MAX_NAME];
        snprintf(buf, sizeof(buf), "code_pred.codec_embd.%d.weight", idx);
        return buf;
    }
    if (sscanf(name, "code_pred.output.%d.weight", &idx) == 1) {
        char buf[SN_MAX_NAME];
        snprintf(buf, sizeof(buf), "code_pred.lm_head.%d.weight", idx);
        return buf;
    }
    return name;
}

bool TTSTransformer::create_tensors(const selenode::GgufFile & file) {
    const int64_t n_tensors = (int64_t)file.tensors().size();
    auto & cfg = model_.config;

    // code predictor 的宽度可能独立于 talker（1.7B: talker 2048 / predictor 1024），
    // 直接按文件里 code_pred 权重张量的实际维度推断，避免依赖元数据键名。
    auto meta_tensor = [&file](const char * name) -> const selenode::GgufFile::TensorInfo * {
        return file.find_tensor(name);
    };
    if (const auto * fc1 = meta_tensor("talker.text_proj.fc1.weight")) {
        if (fc1->n_dims != 2 || fc1->ne[0] != cfg.text_embd_dim || fc1->ne[1] <= 0) {
            error_msg_ = "Unexpected talker.text_proj.fc1.weight shape";
            return false;
        }
        cfg.text_proj_dim = static_cast<int32_t>(fc1->ne[1]);
    }
    if (const auto * fc2 = meta_tensor("talker.text_proj.fc2.weight")) {
        if (fc2->n_dims != 2 || fc2->ne[0] != cfg.text_proj_dim ||
            fc2->ne[1] != cfg.hidden_size) {
            error_msg_ = "talker.text_proj dimensions do not match fc1/talker hidden size";
            return false;
        }
    }

    if (cfg.code_pred_hidden_size <= 0) {
        const auto * t = meta_tensor("code_pred.blk.0.attn_norm.weight");
        cfg.code_pred_hidden_size = t ? (int32_t) t->ne[0] : cfg.hidden_size;
    }
    if (cfg.code_pred_intermediate_size <= 0) {
        const auto * t = meta_tensor("code_pred.blk.0.ffn_gate.weight");
        cfg.code_pred_intermediate_size = t ? (int32_t) t->ne[1] : cfg.intermediate_size;
    }
    if (cfg.code_pred_head_dim <= 0) {
        const auto * t = meta_tensor("code_pred.blk.0.attn_q_norm.weight");
        cfg.code_pred_head_dim = t ? (int32_t) t->ne[0] : cfg.head_dim;
    }
    if (cfg.code_pred_n_heads <= 0) {
        const auto * t = meta_tensor("code_pred.blk.0.attn_q.weight");
        cfg.code_pred_n_heads = t ? (int32_t) (t->ne[1] / cfg.code_pred_head_dim) : cfg.n_attention_heads;
    }
    if (cfg.code_pred_n_kv_heads <= 0) {
        const auto * t = meta_tensor("code_pred.blk.0.attn_k.weight");
        cfg.code_pred_n_kv_heads = t ? (int32_t) (t->ne[1] / cfg.code_pred_head_dim) : cfg.n_key_value_heads;
    }
    
    const size_t ctx_size = n_tensors * sn_tensor_overhead();
    struct sn_init_params params = {
        /*.mem_size   =*/ ctx_size,
        /*.mem_buffer =*/ nullptr,
        /*.no_alloc   =*/ true,
    };
    
    model_.ctx = sn_init(params);
    if (!model_.ctx) {
        error_msg_ = "Failed to create SN context";
        return false;
    }
    
    model_.layers.resize(cfg.n_layers);
    model_.code_pred_layers.resize(cfg.code_pred_layers);
    model_.code_pred_embd.resize(cfg.n_codebooks - 1);
    model_.code_pred_head.resize(cfg.n_codebooks - 1);
    
    for (const auto & file_tensor : file.tensors()) {
        const char * raw_name = file_tensor.name.c_str();
        const std::string canon_name = canonical_tensor_name(raw_name);
        const char * name = canon_name.c_str();
        enum sn_type type = file_tensor.type;
        
        int64_t ne[SN_MAX_DIMS] = {1, 1, 1, 1};
        int n_dims = 0;
        
        if (strstr(name, "spk_enc.") || strstr(name, "tok_")) {
            continue;
        }
        
        if (strstr(name, "talker.text_embd.weight")) {
            ne[0] = cfg.text_embd_dim;
            ne[1] = cfg.text_vocab_size;
            n_dims = 2;
        } else if (strstr(name, "talker.text_proj.fc1.weight")) {
            ne[0] = cfg.text_embd_dim;
            ne[1] = cfg.text_proj_dim;
            n_dims = 2;
        } else if (strstr(name, "talker.text_proj.fc1.bias")) {
            ne[0] = cfg.text_proj_dim;
            n_dims = 1;
        } else if (strstr(name, "talker.text_proj.fc2.weight")) {
            ne[0] = cfg.text_proj_dim;
            ne[1] = cfg.hidden_size;
            n_dims = 2;
        } else if (strstr(name, "talker.text_proj.fc2.bias")) {
            ne[0] = cfg.hidden_size;
            n_dims = 1;
        } else if (strstr(name, "talker.codec_embd.weight")) {
            ne[0] = cfg.hidden_size;
            ne[1] = cfg.codec_vocab_size;
            n_dims = 2;
        } else if (strstr(name, "talker.codec_head.weight")) {
            ne[0] = cfg.hidden_size;
            ne[1] = cfg.codec_vocab_size;
            n_dims = 2;
        } else if (strstr(name, "talker.output_norm.weight")) {
            ne[0] = cfg.hidden_size;
            n_dims = 1;
        } else if (strstr(name, "talker.blk.")) {
            int layer_idx = -1;
            if (sscanf(name, "talker.blk.%d.", &layer_idx) == 1 && 
                layer_idx >= 0 && layer_idx < cfg.n_layers) {
                
                if (strstr(name, "attn_norm.weight")) {
                    ne[0] = cfg.hidden_size;
                    n_dims = 1;
                } else if (strstr(name, "attn_q_norm.weight")) {
                    ne[0] = cfg.head_dim;
                    n_dims = 1;
                } else if (strstr(name, "attn_k_norm.weight")) {
                    ne[0] = cfg.head_dim;
                    n_dims = 1;
                } else if (strstr(name, "attn_q.weight")) {
                    ne[0] = cfg.hidden_size;
                    ne[1] = cfg.n_attention_heads * cfg.head_dim;
                    n_dims = 2;
                } else if (strstr(name, "attn_k.weight")) {
                    ne[0] = cfg.hidden_size;
                    ne[1] = cfg.n_key_value_heads * cfg.head_dim;
                    n_dims = 2;
                } else if (strstr(name, "attn_v.weight")) {
                    ne[0] = cfg.hidden_size;
                    ne[1] = cfg.n_key_value_heads * cfg.head_dim;
                    n_dims = 2;
                } else if (strstr(name, "attn_output.weight")) {
                    ne[0] = cfg.n_attention_heads * cfg.head_dim;
                    ne[1] = cfg.hidden_size;
                    n_dims = 2;
                } else if (strstr(name, "ffn_norm.weight")) {
                    ne[0] = cfg.hidden_size;
                    n_dims = 1;
                } else if (strstr(name, "ffn_gate.weight")) {
                    ne[0] = cfg.hidden_size;
                    ne[1] = cfg.intermediate_size;
                    n_dims = 2;
                } else if (strstr(name, "ffn_up.weight")) {
                    ne[0] = cfg.hidden_size;
                    ne[1] = cfg.intermediate_size;
                    n_dims = 2;
                } else if (strstr(name, "ffn_down.weight")) {
                    ne[0] = cfg.intermediate_size;
                    ne[1] = cfg.hidden_size;
                    n_dims = 2;
                } else {
                    continue;
                }
            } else {
                continue;
            }
        } else if (strstr(name, "code_pred.blk.")) {
            if (skip_code_pred_layers_) {
                continue;
            }
            int layer_idx = -1;
            if (sscanf(name, "code_pred.blk.%d.", &layer_idx) == 1 && 
                layer_idx >= 0 && layer_idx < cfg.code_pred_layers) {
                
                if (strstr(name, "attn_norm.weight")) {
                    ne[0] = cfg.code_pred_hidden_size;
                    n_dims = 1;
                } else if (strstr(name, "attn_q_norm.weight")) {
                    ne[0] = cfg.code_pred_head_dim;
                    n_dims = 1;
                } else if (strstr(name, "attn_k_norm.weight")) {
                    ne[0] = cfg.code_pred_head_dim;
                    n_dims = 1;
                } else if (strstr(name, "attn_q.weight")) {
                    ne[0] = cfg.code_pred_hidden_size;
                    ne[1] = cfg.code_pred_n_heads * cfg.code_pred_head_dim;
                    n_dims = 2;
                } else if (strstr(name, "attn_k.weight")) {
                    ne[0] = cfg.code_pred_hidden_size;
                    ne[1] = cfg.code_pred_n_kv_heads * cfg.code_pred_head_dim;
                    n_dims = 2;
                } else if (strstr(name, "attn_v.weight")) {
                    ne[0] = cfg.code_pred_hidden_size;
                    ne[1] = cfg.code_pred_n_kv_heads * cfg.code_pred_head_dim;
                    n_dims = 2;
                } else if (strstr(name, "attn_output.weight")) {
                    ne[0] = cfg.code_pred_n_heads * cfg.code_pred_head_dim;
                    ne[1] = cfg.code_pred_hidden_size;
                    n_dims = 2;
                } else if (strstr(name, "ffn_norm.weight")) {
                    ne[0] = cfg.code_pred_hidden_size;
                    n_dims = 1;
                } else if (strstr(name, "ffn_gate.weight")) {
                    ne[0] = cfg.code_pred_hidden_size;
                    ne[1] = cfg.code_pred_intermediate_size;
                    n_dims = 2;
                } else if (strstr(name, "ffn_up.weight")) {
                    ne[0] = cfg.code_pred_hidden_size;
                    ne[1] = cfg.code_pred_intermediate_size;
                    n_dims = 2;
                } else if (strstr(name, "ffn_down.weight")) {
                    ne[0] = cfg.code_pred_intermediate_size;
                    ne[1] = cfg.code_pred_hidden_size;
                    n_dims = 2;
                } else {
                    continue;
                }
            } else {
                continue;
            }
        } else if (strstr(name, "code_pred.codec_embd.")) {
            int cb_idx = -1;
            if (sscanf(name, "code_pred.codec_embd.%d.weight", &cb_idx) == 1 &&
                cb_idx >= 0 && cb_idx < cfg.n_codebooks - 1) {
                ne[0] = cfg.hidden_size;
                ne[1] = cfg.code_pred_vocab_size;
                n_dims = 2;
            } else {
                continue;
            }
         } else if (strstr(name, "code_pred.lm_head.")) {
             if (skip_code_pred_layers_) {
                 continue;
             }
             int cb_idx = -1;
             if (sscanf(name, "code_pred.lm_head.%d.weight", &cb_idx) == 1 &&
                 cb_idx >= 0 && cb_idx < cfg.n_codebooks - 1) {
                 ne[0] = cfg.code_pred_hidden_size;
                 ne[1] = cfg.code_pred_vocab_size;
                 n_dims = 2;
             } else {
                 continue;
             }
         } else if (strstr(name, "code_pred.output_norm.weight")) {
             if (skip_code_pred_layers_) {
                 continue;
             }
             ne[0] = cfg.code_pred_hidden_size;
             n_dims = 1;
         } else if (strstr(name, "code_pred.small_to_mtp.weight")) {
             // talker 隐状态 -> code predictor 宽度的输入投影（仅 1.7B 有）
             ne[0] = cfg.hidden_size;
             ne[1] = cfg.code_pred_hidden_size;
             n_dims = 2;
         } else if (strstr(name, "code_pred.small_to_mtp.bias")) {
             ne[0] = cfg.code_pred_hidden_size;
             n_dims = 1;
         } else {
             continue;
         }
        
        struct sn_tensor * tensor = sn_new_tensor(model_.ctx, type, n_dims, ne);
        if (!tensor) {
            error_msg_ = "Failed to create tensor: " + std::string(name);
            return false;
        }
        // 张量名必须保留 GGUF 里的原始名：GgufFile::load_tensor_data 用
        // sn_get_tensor(ctx, info.name) 按文件内名字反查上下文张量，写成规范化名会让
        // 被重命名的张量（talker.output / talker.token_embd / code_pred.output.*）
        // 匹配失败而被整体跳过，权重保持零初始化。内部引用全部走 model_ 成员指针，
        // 不依赖名字查找。
        sn_set_name(tensor, raw_name);
        // 以文件中的原名登记，加载权重时按原文件名查找。
        model_.tensors[raw_name] = tensor;
        
        if (strstr(name, "talker.text_embd.weight")) {
            model_.text_embd = tensor;
        } else if (strstr(name, "talker.text_proj.fc1.weight")) {
            model_.text_proj_fc1 = tensor;
        } else if (strstr(name, "talker.text_proj.fc1.bias")) {
            model_.text_proj_fc1_bias = tensor;
        } else if (strstr(name, "talker.text_proj.fc2.weight")) {
            model_.text_proj_fc2 = tensor;
        } else if (strstr(name, "talker.text_proj.fc2.bias")) {
            model_.text_proj_fc2_bias = tensor;
        } else if (strstr(name, "talker.codec_embd.weight")) {
            model_.codec_embd = tensor;
        } else if (strstr(name, "talker.codec_head.weight")) {
            model_.codec_head = tensor;
        } else if (strstr(name, "talker.output_norm.weight")) {
            model_.output_norm = tensor;
        } else if (strstr(name, "talker.blk.")) {
            int layer_idx = -1;
            sscanf(name, "talker.blk.%d.", &layer_idx);
            if (layer_idx >= 0 && layer_idx < cfg.n_layers) {
                auto & layer = model_.layers[layer_idx];
                if (strstr(name, "attn_norm.weight")) layer.attn_norm = tensor;
                else if (strstr(name, "attn_q_norm.weight")) layer.attn_q_norm = tensor;
                else if (strstr(name, "attn_k_norm.weight")) layer.attn_k_norm = tensor;
                else if (strstr(name, "attn_q.weight")) layer.attn_q = tensor;
                else if (strstr(name, "attn_k.weight")) layer.attn_k = tensor;
                else if (strstr(name, "attn_v.weight")) layer.attn_v = tensor;
                else if (strstr(name, "attn_output.weight")) layer.attn_output = tensor;
                else if (strstr(name, "ffn_norm.weight")) layer.ffn_norm = tensor;
                else if (strstr(name, "ffn_gate.weight")) layer.ffn_gate = tensor;
                else if (strstr(name, "ffn_up.weight")) layer.ffn_up = tensor;
                else if (strstr(name, "ffn_down.weight")) layer.ffn_down = tensor;
            }
        } else if (strstr(name, "code_pred.blk.")) {
            int layer_idx = -1;
            sscanf(name, "code_pred.blk.%d.", &layer_idx);
            if (layer_idx >= 0 && layer_idx < cfg.code_pred_layers) {
                auto & layer = model_.code_pred_layers[layer_idx];
                if (strstr(name, "attn_norm.weight")) layer.attn_norm = tensor;
                else if (strstr(name, "attn_q_norm.weight")) layer.attn_q_norm = tensor;
                else if (strstr(name, "attn_k_norm.weight")) layer.attn_k_norm = tensor;
                else if (strstr(name, "attn_q.weight")) layer.attn_q = tensor;
                else if (strstr(name, "attn_k.weight")) layer.attn_k = tensor;
                else if (strstr(name, "attn_v.weight")) layer.attn_v = tensor;
                else if (strstr(name, "attn_output.weight")) layer.attn_output = tensor;
                else if (strstr(name, "ffn_norm.weight")) layer.ffn_norm = tensor;
                else if (strstr(name, "ffn_gate.weight")) layer.ffn_gate = tensor;
                else if (strstr(name, "ffn_up.weight")) layer.ffn_up = tensor;
                else if (strstr(name, "ffn_down.weight")) layer.ffn_down = tensor;
            }
        } else if (strstr(name, "code_pred.codec_embd.")) {
            int cb_idx = -1;
            sscanf(name, "code_pred.codec_embd.%d.weight", &cb_idx);
            if (cb_idx >= 0 && cb_idx < cfg.n_codebooks - 1) {
                model_.code_pred_embd[cb_idx] = tensor;
            }
         } else if (strstr(name, "code_pred.lm_head.")) {
             int cb_idx = -1;
             sscanf(name, "code_pred.lm_head.%d.weight", &cb_idx);
             if (cb_idx >= 0 && cb_idx < cfg.n_codebooks - 1) {
                 model_.code_pred_head[cb_idx] = tensor;
             }
         } else if (strstr(name, "code_pred.output_norm.weight")) {
             model_.code_pred_output_norm = tensor;
         } else if (strstr(name, "code_pred.small_to_mtp.weight")) {
             model_.code_pred_proj = tensor;
         } else if (strstr(name, "code_pred.small_to_mtp.bias")) {
             model_.code_pred_proj_bias = tensor;
         }
     }
     
     return true;
 }

bool TTSTransformer::load_tensor_data(const selenode::GgufFile & file) {
    sn_backend_t backend = init_preferred_backend("TTSTransformer", &error_msg_);
    if (!backend) {
        return false;
    }
    
    const bool loaded = file.load_tensor_data(model_.ctx, backend, &model_.buffer, &error_msg_);
    release_preferred_backend(backend);
    
    return loaded;
}

bool TTSTransformer::init_kv_cache(int32_t n_ctx) {
    const auto & cfg = model_.config;
    
    free_tts_kv_cache(state_.cache);
    
    state_.cache.n_ctx = n_ctx;
    state_.cache.n_used = 0;
    state_.cache.head_dim = cfg.head_dim;
    state_.cache.n_kv_heads = cfg.n_key_value_heads;
    state_.cache.n_layers = cfg.n_layers;
    
    const size_t n_tensors = cfg.n_layers * 2;
    const size_t ctx_size = n_tensors * sn_tensor_overhead();
    
    struct sn_init_params params = {
        /*.mem_size   =*/ ctx_size,
        /*.mem_buffer =*/ nullptr,
        /*.no_alloc   =*/ true,
    };
    
    state_.cache.ctx = sn_init(params);
    if (!state_.cache.ctx) {
        error_msg_ = "Failed to create KV cache context";
        return false;
    }
    
    state_.cache.k_cache.resize(cfg.n_layers);
    state_.cache.v_cache.resize(cfg.n_layers);
    
    for (int il = 0; il < cfg.n_layers; ++il) {
        state_.cache.k_cache[il] = sn_new_tensor_3d(
            state_.cache.ctx, SN_TYPE_F16,
            cfg.head_dim, cfg.n_key_value_heads, n_ctx);
        sn_format_name(state_.cache.k_cache[il], "k_cache_%d", il);
        
        state_.cache.v_cache[il] = sn_new_tensor_3d(
            state_.cache.ctx, SN_TYPE_F16,
            cfg.head_dim, cfg.n_key_value_heads, n_ctx);
        sn_format_name(state_.cache.v_cache[il], "v_cache_%d", il);
    }
    
    state_.cache.buffer = sn_backend_alloc_ctx_tensors(state_.cache.ctx, state_.backend);
    if (!state_.cache.buffer) {
        error_msg_ = "Failed to allocate KV cache buffer";
        return false;
    }
    
    return true;
}

void TTSTransformer::clear_kv_cache() {
    state_.cache.n_used = 0;
}

bool TTSTransformer::init_code_pred_kv_cache(int32_t n_ctx) {
    const auto & cfg = model_.config;
    
    free_code_pred_step_cache();
    free_tts_kv_cache(state_.code_pred_cache);
    
    state_.code_pred_cache.n_ctx = n_ctx;
    state_.code_pred_cache.n_used = 0;
    state_.code_pred_cache.head_dim = cfg.code_pred_head_dim;
    state_.code_pred_cache.n_kv_heads = cfg.code_pred_n_kv_heads;
    state_.code_pred_cache.n_layers = cfg.code_pred_layers;
    
    const size_t n_tensors = cfg.code_pred_layers * 2;
    const size_t ctx_size = n_tensors * sn_tensor_overhead();
    
    struct sn_init_params params = {
        /*.mem_size   =*/ ctx_size,
        /*.mem_buffer =*/ nullptr,
        /*.no_alloc   =*/ true,
    };
    
    state_.code_pred_cache.ctx = sn_init(params);
    if (!state_.code_pred_cache.ctx) {
        error_msg_ = "Failed to create code predictor KV cache context";
        return false;
    }
    
    state_.code_pred_cache.k_cache.resize(cfg.code_pred_layers);
    state_.code_pred_cache.v_cache.resize(cfg.code_pred_layers);
    
    for (int il = 0; il < cfg.code_pred_layers; ++il) {
        state_.code_pred_cache.k_cache[il] = sn_new_tensor_3d(
            state_.code_pred_cache.ctx, SN_TYPE_F16,
            cfg.code_pred_head_dim, cfg.code_pred_n_kv_heads, n_ctx);
        sn_format_name(state_.code_pred_cache.k_cache[il], "code_pred_k_cache_%d", il);
        
        state_.code_pred_cache.v_cache[il] = sn_new_tensor_3d(
            state_.code_pred_cache.ctx, SN_TYPE_F16,
            cfg.code_pred_head_dim, cfg.code_pred_n_kv_heads, n_ctx);
        sn_format_name(state_.code_pred_cache.v_cache[il], "code_pred_v_cache_%d", il);
    }
    
    state_.code_pred_cache.buffer = sn_backend_alloc_ctx_tensors(state_.code_pred_cache.ctx, state_.backend);
    if (!state_.code_pred_cache.buffer) {
        error_msg_ = "Failed to allocate code predictor KV cache buffer";
        return false;
    }
    
    return true;
}

void TTSTransformer::clear_code_pred_kv_cache() {
    state_.code_pred_cache.n_used = 0;
}

bool TTSTransformer::lookup_embedding_rows(struct sn_tensor * embedding, const int32_t * token_ids,
                                           int32_t n_tokens, const char * input_name,
                                           const char * output_name, std::vector<float> & output) {
    if (!model_.ctx) {
        error_msg_ = "Model not loaded";
        return false;
    }
    if (!embedding) {
        error_msg_ = "Embedding tensor not found";
        return false;
    }
    if (n_tokens <= 0) {
        output.clear();
        return true;
    }

    const int32_t embd_dim = (int32_t) embedding->ne[0];
    if (n_tokens <= 32 &&
        (embedding->type == SN_TYPE_F16 || embedding->type == SN_TYPE_F32)) {
        output.resize((size_t) embd_dim * n_tokens);
        for (int32_t t = 0; t < n_tokens; ++t) {
            if (!lookup_single_embedding_row(embedding, token_ids[t],
                                             output.data() + (size_t) t * embd_dim)) {
                return false;
            }
        }
        return true;
    }

    struct sn_init_params params = {
        /*.mem_size   =*/ state_.compute_meta.size(),
        /*.mem_buffer =*/ state_.compute_meta.data(),
        /*.no_alloc   =*/ true,
    };

    struct sn_context * ctx0 = sn_init(params);
    struct sn_cgraph * gf = sn_new_graph_custom(ctx0, QWEN3_TTS_MAX_NODES, false);

    struct sn_tensor * inp_tokens = sn_new_tensor_1d(ctx0, SN_TYPE_I32, n_tokens);
    sn_set_name(inp_tokens, input_name);
    sn_set_input(inp_tokens);

    struct sn_tensor * rows = sn_get_rows(ctx0, embedding, inp_tokens);
    rows = sn_cast(ctx0, rows, SN_TYPE_F32);
    sn_set_name(rows, output_name);
    sn_set_output(rows);

    sn_build_forward_expand(gf, rows);

    if (!sn_backend_sched_alloc_graph(state_.sched, gf)) {
        error_msg_ = "Failed to allocate embedding lookup graph";
        sn_free(ctx0);
        return false;
    }

    struct sn_tensor * inp = sn_graph_get_tensor(gf, input_name);
    sn_backend_tensor_set(inp, token_ids, 0, n_tokens * sizeof(int32_t));

    if (sn_backend_sched_graph_compute(state_.sched, gf) != SN_STATUS_SUCCESS) {
        error_msg_ = "Failed to compute embedding lookup graph";
        sn_backend_sched_reset(state_.sched);
        sn_free(ctx0);
        return false;
    }

    struct sn_tensor * out = sn_graph_get_tensor(gf, output_name);
    if (!out) {
        error_msg_ = "Failed to find embedding lookup output tensor";
        sn_backend_sched_reset(state_.sched);
        sn_free(ctx0);
        return false;
    }

    output.resize((size_t)embedding->ne[0] * n_tokens);
    sn_backend_tensor_get(out, output.data(), 0, output.size() * sizeof(float));

    sn_backend_sched_reset(state_.sched);
    sn_free(ctx0);
    return true;
}

bool TTSTransformer::lookup_single_embedding_row(struct sn_tensor * embedding, int32_t token_id,
                                                 float * out_row) {
    if (!embedding) {
        error_msg_ = "Embedding tensor not found";
        return false;
    }
    if (!out_row) {
        error_msg_ = "Embedding output row is null";
        return false;
    }

    const int64_t embd_dim = embedding->ne[0];
    const int64_t vocab_size = embedding->ne[1];
    if (token_id < 0 || token_id >= vocab_size) {
        error_msg_ = "Embedding token ID out of range";
        return false;
    }

    const size_t row_offset = (size_t) token_id * embedding->nb[1];

    // 首次访问时把整个嵌入表取到 host，之后按行反量化/读取；避免每 token 一次同步 GPU 往返。
    const struct sn_type_traits * traits = sn_get_type_traits(embedding->type);
    if (traits && traits->to_float) {
        auto it = host_embed_cache_.find(embedding);
        if (it == host_embed_cache_.end()) {
            std::vector<uint8_t> table(sn_nbytes(embedding));
            sn_backend_tensor_get(embedding, table.data(), 0, table.size());
            it = host_embed_cache_.emplace(embedding, std::move(table)).first;
        }
        const char * row = (const char *) it->second.data() + row_offset;
        traits->to_float(row, out_row, embd_dim);
        return true;
    }

    std::vector<int32_t> single_token = { token_id };
    std::vector<float> single_out;
    if (!lookup_embedding_rows(embedding, single_token.data(), 1,
                               "inp_compat_embed", "out_compat_embed", single_out)) {
        return false;
    }
    memcpy(out_row, single_out.data(), (size_t) embd_dim * sizeof(float));
    return true;
}

bool TTSTransformer::validate_external_text(const ExternalTextCondition * external_text,
                                            int32_t n_tokens) {
    if (external_text == nullptr) {
        return true;
    }
    if (external_text->values == nullptr) {
        error_msg_ = "external_text.values is null";
        return false;
    }
    if (external_text->n_tokens != n_tokens) {
        error_msg_ = "external_text.n_tokens=" +
                     std::to_string(external_text->n_tokens) +
                     " does not match original text token count " + std::to_string(n_tokens) +
                     "; truncation/padding is not allowed";
        return false;
    }
    if (external_text->n_tokens <= 0) {
        error_msg_ = "external_text.n_tokens must be positive";
        return false;
    }
    if (external_text->dim != model_.config.text_embd_dim) {
        error_msg_ = "external_text.dim=" + std::to_string(external_text->dim) +
                     " must match text_embd_dim=" +
                     std::to_string(model_.config.text_embd_dim);
        return false;
    }
    return true;
}

bool TTSTransformer::project_text_tokens(const int32_t * text_tokens, int32_t n_tokens,
                                         std::vector<float> & output,
                                         const float * external_embd) {
    if (!model_.ctx) {
        error_msg_ = "Model not loaded";
        return false;
    }
    if (n_tokens <= 0) {
        output.clear();
        return true;
    }
    if (external_embd == nullptr && text_tokens == nullptr) {
        error_msg_ = "text_tokens is null";
        return false;
    }
    if (model_.text_proj_fc1 == nullptr || model_.text_proj_fc1_bias == nullptr ||
        model_.text_proj_fc2 == nullptr || model_.text_proj_fc2_bias == nullptr) {
        error_msg_ = "text_proj fc1/fc2 weights are incomplete";
        return false;
    }
    if (external_embd == nullptr && model_.text_embd == nullptr) {
        error_msg_ = "text_embd weight not found";
        return false;
    }

    struct sn_init_params params = {
        /*.mem_size   =*/ state_.compute_meta.size(),
        /*.mem_buffer =*/ state_.compute_meta.data(),
        /*.no_alloc   =*/ true,
    };

    struct sn_context * ctx0 = sn_init(params);
    struct sn_cgraph * gf = sn_new_graph_custom(ctx0, QWEN3_TTS_MAX_NODES, false);

    struct sn_tensor * cur = nullptr;
    if (external_embd != nullptr) {
        cur = sn_new_tensor_2d(ctx0, SN_TYPE_F32, model_.config.text_embd_dim, n_tokens);
        sn_set_name(cur, "inp_external_text_embd");
        sn_set_input(cur);
    } else {
        struct sn_tensor * inp_tokens = sn_new_tensor_1d(ctx0, SN_TYPE_I32, n_tokens);
        sn_set_name(inp_tokens, "inp_text_tokens");
        sn_set_input(inp_tokens);
        cur = sn_get_rows(ctx0, model_.text_embd, inp_tokens);
    }
    cur = sn_mul_mat(ctx0, model_.text_proj_fc1, cur);
    cur = sn_add(ctx0, cur, model_.text_proj_fc1_bias);
    cur = sn_silu(ctx0, cur);
    cur = sn_mul_mat(ctx0, model_.text_proj_fc2, cur);
    cur = sn_add(ctx0, cur, model_.text_proj_fc2_bias);

    sn_set_name(cur, "text_proj_out");
    sn_set_output(cur);
    sn_build_forward_expand(gf, cur);

    if (!sn_backend_sched_alloc_graph(state_.sched, gf)) {
        error_msg_ = "Failed to allocate text projection graph";
        sn_free(ctx0);
        return false;
    }

    if (external_embd != nullptr) {
        struct sn_tensor * inp = sn_graph_get_tensor(gf, "inp_external_text_embd");
        if (!inp) {
            error_msg_ = "Failed to find external text embedding input";
            sn_backend_sched_reset(state_.sched);
            sn_free(ctx0);
            return false;
        }
        sn_backend_tensor_set(inp, external_embd, 0,
                              static_cast<size_t>(n_tokens) * model_.config.text_embd_dim *
                                  sizeof(float));
    } else {
        struct sn_tensor * inp = sn_graph_get_tensor(gf, "inp_text_tokens");
        if (!inp) {
            error_msg_ = "Failed to find text token input";
            sn_backend_sched_reset(state_.sched);
            sn_free(ctx0);
            return false;
        }
        sn_backend_tensor_set(inp, text_tokens, 0, n_tokens * sizeof(int32_t));
    }

    if (sn_backend_sched_graph_compute(state_.sched, gf) != SN_STATUS_SUCCESS) {
        error_msg_ = "Failed to compute text projection graph";
        sn_backend_sched_reset(state_.sched);
        sn_free(ctx0);
        return false;
    }

    struct sn_tensor * out = sn_graph_get_tensor(gf, "text_proj_out");
    if (!out) {
        error_msg_ = "Failed to find text projection output tensor";
        sn_backend_sched_reset(state_.sched);
        sn_free(ctx0);
        return false;
    }

    output.resize((size_t)model_.config.hidden_size * n_tokens);
    sn_backend_tensor_get(out, output.data(), 0, output.size() * sizeof(float));

    sn_backend_sched_reset(state_.sched);
    sn_free(ctx0);
    return true;
}

bool TTSTransformer::build_prefill_graph(const int32_t * text_tokens, int32_t n_tokens,
                                         const float * speaker_embd, int32_t language_id,
                                         std::vector<float> & prefill_embd,
                                         std::vector<float> & trailing_text_hidden,
                                         std::vector<float> & tts_pad_embed,
                                         const int32_t * instruct_tokens,
                                         int32_t n_instruct,
                                         const float * external_embd) {
    if (!text_tokens) {
        error_msg_ = "text_tokens is null";
        return false;
    }
    if (n_tokens < 4) {
        error_msg_ = "Need at least 4 text tokens for prefill";
        return false;
    }

    const auto & cfg = model_.config;
    const int32_t hidden_size = cfg.hidden_size;

    int32_t special_tokens[3] = {
        cfg.tts_bos_token_id,
        cfg.tts_eos_token_id,
        cfg.tts_pad_token_id,
    };

    std::vector<float> special_proj;
    if (!project_text_tokens(special_tokens, 3, special_proj)) {
        return false;
    }

    std::vector<float> tts_bos_embed(hidden_size);
    std::vector<float> tts_eos_embed(hidden_size);
    tts_pad_embed.resize(hidden_size);
    memcpy(tts_bos_embed.data(), special_proj.data() + 0 * hidden_size, hidden_size * sizeof(float));
    memcpy(tts_eos_embed.data(), special_proj.data() + 1 * hidden_size, hidden_size * sizeof(float));
    memcpy(tts_pad_embed.data(), special_proj.data() + 2 * hidden_size, hidden_size * sizeof(float));

    std::vector<float> role_embed;
    // 前 3 行是 TTS 自己的角色/格式 token，必须始终查 TTS 词表；
    // 外部 hidden 只替换从第 4 行开始的正文内容。
    if (!project_text_tokens(text_tokens, 3, role_embed, nullptr)) {
        return false;
    }

    std::vector<int32_t> codec_prefill_tokens;
    if (language_id < 0) {
        codec_prefill_tokens = {
            cfg.codec_nothink_id,
            cfg.codec_think_bos_id,
            cfg.codec_think_eos_id,
        };
    } else {
        codec_prefill_tokens = {
            cfg.codec_think_id,
            cfg.codec_think_bos_id,
            language_id,
            cfg.codec_think_eos_id,
        };
    }

    std::vector<float> codec_prefill_embed;
    if (!lookup_embedding_rows(model_.codec_embd, codec_prefill_tokens.data(),
                               (int32_t)codec_prefill_tokens.size(),
                               "inp_codec_prefill_tokens", "codec_prefill_rows",
                               codec_prefill_embed)) {
        return false;
    }

    int32_t codec_tail_tokens[2] = { cfg.codec_pad_id, cfg.codec_bos_id };
    std::vector<float> codec_tail_embed;
    if (!lookup_embedding_rows(model_.codec_embd, codec_tail_tokens, 2,
                               "inp_codec_tail_tokens", "codec_tail_rows",
                               codec_tail_embed)) {
        return false;
    }

    const bool has_speaker = (speaker_embd != nullptr);
    const int32_t codec_input_len = (int32_t)codec_prefill_tokens.size() + (has_speaker ? 1 : 0) + 2;
    std::vector<float> codec_input_embedding((size_t)codec_input_len * hidden_size);

    int32_t dst_token = 0;
    memcpy(codec_input_embedding.data(), codec_prefill_embed.data(), codec_prefill_embed.size() * sizeof(float));
    dst_token += (int32_t)codec_prefill_tokens.size();

    if (has_speaker) {
        memcpy(codec_input_embedding.data() + (size_t)dst_token * hidden_size,
               speaker_embd, hidden_size * sizeof(float));
        ++dst_token;
    }

    memcpy(codec_input_embedding.data() + (size_t)dst_token * hidden_size,
           codec_tail_embed.data(), codec_tail_embed.size() * sizeof(float));

    const int32_t codec_plus_overlay_len = codec_input_len - 1;
    std::vector<float> codec_plus_overlay((size_t)codec_plus_overlay_len * hidden_size);
    for (int32_t t = 0; t < codec_plus_overlay_len; ++t) {
        const float * overlay = (t == codec_plus_overlay_len - 1)
            ? tts_bos_embed.data()
            : tts_pad_embed.data();
        const float * codec_row = codec_input_embedding.data() + (size_t)t * hidden_size;
        float * out_row = codec_plus_overlay.data() + (size_t)t * hidden_size;
        for (int32_t h = 0; h < hidden_size; ++h) {
            out_row[h] = overlay[h] + codec_row[h];
        }
    }

    std::vector<float> first_text_embed;
    // 外部条件只覆盖正文（text_tokens[3 .. n_tokens-6]），行 0 即正文第一个 token。
    const float * first_external =
        external_embd != nullptr ? external_embd : nullptr;
    if (!project_text_tokens(text_tokens + 3, 1, first_text_embed, first_external)) {
        return false;
    }

    std::vector<float> first_text_plus_codec_bos(hidden_size);
    const float * codec_bos_embed = codec_input_embedding.data() + (size_t)(codec_input_len - 1) * hidden_size;
    for (int32_t h = 0; h < hidden_size; ++h) {
        first_text_plus_codec_bos[h] = first_text_embed[h] + codec_bos_embed[h];
    }

    // 语音设计风格指令（可选）：把 instruct 的 user 轮次投影后整体前置到标准 prefill，
    // 与官方 qwen_tts 的 generate_voice_design 保持一致。
    std::vector<float> instruct_proj;
    int32_t instruct_len = 0;
    if (instruct_tokens && n_instruct > 0) {
        if (!project_text_tokens(instruct_tokens, n_instruct, instruct_proj)) {
            return false;
        }
        instruct_len = n_instruct;
    }

    const int32_t prefill_len = instruct_len + 3 + codec_plus_overlay_len + 1;
    prefill_embd.resize((size_t)prefill_len * hidden_size);
    if (instruct_len > 0) {
        memcpy(prefill_embd.data(), instruct_proj.data(), instruct_proj.size() * sizeof(float));
    }
    // 诊断：instruct 段的实际长度与能量，用于确认它真的进入了 prefill。
    if (instruct_len > 0) {
        double acc = 0.0;
        const size_t cnt = instruct_proj.size();
        for (size_t i = 0; i < cnt; ++i) acc += (double)instruct_proj[i] * instruct_proj[i];
        TTS_LOG("[tts.prefill] instruct_len=%d proj_elems=%zu proj_l2=%.6f prefill_len=%d"
                " first=%.4f,%.4f,%.4f,%.4f\n",
                instruct_len, cnt, cnt > 0 ? std::sqrt(acc) : 0.0, prefill_len,
                cnt > 0 ? instruct_proj[0] : 0.0f, cnt > 1 ? instruct_proj[1] : 0.0f,
                cnt > 2 ? instruct_proj[2] : 0.0f, cnt > 3 ? instruct_proj[3] : 0.0f);
    } else {
        TTS_LOG("[tts.prefill] no instruct segment, prefill_len=%d\n", prefill_len);
    }
    memcpy(prefill_embd.data() + (size_t)instruct_len * hidden_size,
           role_embed.data(), role_embed.size() * sizeof(float));
    memcpy(prefill_embd.data() + (size_t)(instruct_len + 3) * hidden_size,
           codec_plus_overlay.data(), codec_plus_overlay.size() * sizeof(float));
    memcpy(prefill_embd.data() + (size_t)(prefill_len - 1) * hidden_size,
           first_text_plus_codec_bos.data(), hidden_size * sizeof(float));

    const int32_t trailing_token_count = std::max(0, n_tokens - 9);
    std::vector<float> trailing_text_proj;
    if (trailing_token_count > 0) {
        const float * trailing_external =
            external_embd != nullptr
                ? external_embd + static_cast<size_t>(cfg.text_embd_dim)
                : nullptr;
        if (!project_text_tokens(text_tokens + 4, trailing_token_count, trailing_text_proj,
                                 trailing_external)) {
            return false;
        }
    }

    const int32_t trailing_len = trailing_token_count + 1;
    trailing_text_hidden.resize((size_t)trailing_len * hidden_size);
    if (trailing_token_count > 0) {
        memcpy(trailing_text_hidden.data(), trailing_text_proj.data(), trailing_text_proj.size() * sizeof(float));
    }
    memcpy(trailing_text_hidden.data() + (size_t)(trailing_len - 1) * hidden_size,
           tts_eos_embed.data(), hidden_size * sizeof(float));

    return true;
}

struct sn_cgraph * TTSTransformer::build_prefill_forward_graph(int32_t n_tokens, int32_t n_past) {
    const auto & cfg = model_.config;
    const int n_head = cfg.n_attention_heads;
    const int n_kv_head = cfg.n_key_value_heads;
    const int head_dim = cfg.head_dim;
    const int hidden_size = cfg.hidden_size;
    const float eps = cfg.rms_norm_eps;
    const float rope_theta = cfg.rope_theta;
    const int n_layer = cfg.n_layers;
    
    struct sn_init_params params = {
        /*.mem_size   =*/ state_.compute_meta.size(),
        /*.mem_buffer =*/ state_.compute_meta.data(),
        /*.no_alloc   =*/ true,
    };
    
    struct sn_context * ctx0 = sn_init(params);
    struct sn_cgraph * gf = sn_new_graph_custom(ctx0, QWEN3_TTS_MAX_NODES, false);

    struct sn_tensor * inp_prefill_embd = sn_new_tensor_2d(ctx0, SN_TYPE_F32, hidden_size, n_tokens);
    sn_set_name(inp_prefill_embd, "inp_prefill_embd");
    sn_set_input(inp_prefill_embd);
    
    struct sn_tensor * inp_pos = sn_new_tensor_1d(ctx0, SN_TYPE_I32, n_tokens);
    sn_set_name(inp_pos, "inp_pos");
    sn_set_input(inp_pos);

    struct sn_tensor * cur = inp_prefill_embd;
    
    struct sn_tensor * inpL = cur;
    
    const float KQscale = 1.0f / sqrtf(float(head_dim));
    
    for (int il = 0; il < n_layer; ++il) {
        const auto & layer = model_.layers[il];
        
        cur = sn_rms_norm(ctx0, inpL, eps);
        cur = sn_mul(ctx0, cur, layer.attn_norm);
        
        struct sn_tensor * Qcur = sn_mul_mat(ctx0, layer.attn_q, cur);
        struct sn_tensor * Kcur = sn_mul_mat(ctx0, layer.attn_k, cur);
        struct sn_tensor * Vcur = sn_mul_mat(ctx0, layer.attn_v, cur);
        
        Qcur = sn_reshape_3d(ctx0, Qcur, head_dim, n_head, n_tokens);
        Kcur = sn_reshape_3d(ctx0, Kcur, head_dim, n_kv_head, n_tokens);
        Vcur = sn_reshape_3d(ctx0, Vcur, head_dim, n_kv_head, n_tokens);
        
        if (layer.attn_q_norm) {
            Qcur = sn_rms_norm(ctx0, Qcur, eps);
            Qcur = sn_mul(ctx0, Qcur, layer.attn_q_norm);
        }
        
        if (layer.attn_k_norm) {
            Kcur = sn_rms_norm(ctx0, Kcur, eps);
            Kcur = sn_mul(ctx0, Kcur, layer.attn_k_norm);
        }
        
        Qcur = sn_rope_ext(ctx0, Qcur, inp_pos, nullptr,
                             head_dim, SN_ROPE_TYPE_NEOX, 0,
                             rope_theta, 1.0f, 0.0f, 1.0f, 0.0f, 0.0f);
        
        Kcur = sn_rope_ext(ctx0, Kcur, inp_pos, nullptr,
                             head_dim, SN_ROPE_TYPE_NEOX, 0,
                             rope_theta, 1.0f, 0.0f, 1.0f, 0.0f, 0.0f);
        
        struct sn_tensor * k_cache = state_.cache.k_cache[il];
        struct sn_tensor * v_cache = state_.cache.v_cache[il];
        
        struct sn_tensor * k_cache_view = sn_view_3d(ctx0, k_cache,
            head_dim, n_kv_head, n_tokens,
            k_cache->nb[1], k_cache->nb[2],
            n_past * k_cache->nb[2]);
        
        struct sn_tensor * v_cache_view = sn_view_3d(ctx0, v_cache,
            head_dim, n_kv_head, n_tokens,
            v_cache->nb[1], v_cache->nb[2],
            n_past * v_cache->nb[2]);
        
        sn_build_forward_expand(gf, sn_cpy(ctx0, Kcur, k_cache_view));
        sn_build_forward_expand(gf, sn_cpy(ctx0, Vcur, v_cache_view));
        
        int n_kv = n_past + n_tokens;
        
        struct sn_tensor * K = sn_view_3d(ctx0, k_cache,
            head_dim, n_kv_head, n_kv,
            k_cache->nb[1], k_cache->nb[2], 0);
        
        struct sn_tensor * V = sn_view_3d(ctx0, v_cache,
            head_dim, n_kv_head, n_kv,
            v_cache->nb[1], v_cache->nb[2], 0);
        
        struct sn_tensor * Q = sn_permute(ctx0, Qcur, 0, 2, 1, 3);
        K = sn_permute(ctx0, K, 0, 2, 1, 3);
        V = sn_permute(ctx0, V, 0, 2, 1, 3);
        
        struct sn_tensor * KQ = sn_mul_mat(ctx0, K, Q);
        KQ = sn_scale(ctx0, KQ, KQscale);
        KQ = qwen_diag_mask_inf(ctx0, KQ, n_past);
        KQ = sn_soft_max(ctx0, KQ);
        
        V = sn_cont(ctx0, sn_transpose(ctx0, V));
        
        struct sn_tensor * KQV = sn_mul_mat(ctx0, V, KQ);
        KQV = sn_permute(ctx0, KQV, 0, 2, 1, 3);
        cur = sn_cont_2d(ctx0, KQV, n_head * head_dim, n_tokens);
        
        cur = sn_mul_mat(ctx0, layer.attn_output, cur);
        cur = sn_add(ctx0, cur, inpL);
        struct sn_tensor * inpFF = cur;
        
        cur = sn_rms_norm(ctx0, inpFF, eps);
        cur = sn_mul(ctx0, cur, layer.ffn_norm);
        
        struct sn_tensor * gate = sn_mul_mat(ctx0, layer.ffn_gate, cur);
        struct sn_tensor * up = sn_mul_mat(ctx0, layer.ffn_up, cur);
        
        gate = sn_silu(ctx0, gate);
        
        cur = sn_mul(ctx0, gate, up);
        
        struct sn_tensor * ffn_down_f32 = layer.ffn_down;
        cur = sn_mul_mat(ctx0, ffn_down_f32, cur);
        
        inpL = sn_add(ctx0, cur, inpFF);
    }
    
    cur = inpL;
    
    cur = sn_rms_norm(ctx0, cur, eps);
    cur = sn_mul(ctx0, cur, model_.output_norm);
    sn_set_name(cur, "hidden_states");
    sn_set_output(cur);

    struct sn_tensor * logits = sn_mul_mat(ctx0, model_.codec_head, cur);
    sn_set_name(logits, "logits");
    sn_set_output(logits);
    
    sn_build_forward_expand(gf, logits);
    
    sn_free(ctx0);
    
    return gf;
}

struct sn_cgraph * TTSTransformer::build_step_graph(int32_t n_past) {
    const auto & cfg = model_.config;
    const int n_head = cfg.n_attention_heads;
    const int n_kv_head = cfg.n_key_value_heads;
    const int head_dim = cfg.head_dim;
    const int hidden_size = cfg.hidden_size;
    const float eps = cfg.rms_norm_eps;
    const float rope_theta = cfg.rope_theta;
    const int n_layer = cfg.n_layers;
    const int n_tokens = 1;
    
    struct sn_init_params params = {
        /*.mem_size   =*/ state_.compute_meta.size(),
        /*.mem_buffer =*/ state_.compute_meta.data(),
        /*.no_alloc   =*/ true,
    };
    
    struct sn_context * ctx0 = sn_init(params);
    struct sn_cgraph * gf = sn_new_graph_custom(ctx0, QWEN3_TTS_MAX_NODES, false);

    struct sn_tensor * inp_step_embd = sn_new_tensor_2d(ctx0, SN_TYPE_F32, hidden_size, 1);
    sn_set_name(inp_step_embd, "inp_step_embd");
    sn_set_input(inp_step_embd);
    
    struct sn_tensor * inp_pos = sn_new_tensor_1d(ctx0, SN_TYPE_I32, 1);
    sn_set_name(inp_pos, "inp_pos");
    sn_set_input(inp_pos);

    struct sn_tensor * cur = inp_step_embd;
    
    struct sn_tensor * inpL = cur;
    
    const float KQscale = 1.0f / sqrtf(float(head_dim));
    
    for (int il = 0; il < n_layer; ++il) {
        const auto & layer = model_.layers[il];
        
        cur = sn_rms_norm(ctx0, inpL, eps);
        cur = sn_mul(ctx0, cur, layer.attn_norm);
        
        struct sn_tensor * Qcur = sn_mul_mat(ctx0, layer.attn_q, cur);
        struct sn_tensor * Kcur = sn_mul_mat(ctx0, layer.attn_k, cur);
        struct sn_tensor * Vcur = sn_mul_mat(ctx0, layer.attn_v, cur);
        
        Qcur = sn_reshape_3d(ctx0, Qcur, head_dim, n_head, n_tokens);
        Kcur = sn_reshape_3d(ctx0, Kcur, head_dim, n_kv_head, n_tokens);
        Vcur = sn_reshape_3d(ctx0, Vcur, head_dim, n_kv_head, n_tokens);
        
        if (layer.attn_q_norm) {
            Qcur = sn_rms_norm(ctx0, Qcur, eps);
            Qcur = sn_mul(ctx0, Qcur, layer.attn_q_norm);
        }
        
        if (layer.attn_k_norm) {
            Kcur = sn_rms_norm(ctx0, Kcur, eps);
            Kcur = sn_mul(ctx0, Kcur, layer.attn_k_norm);
        }
        
        Qcur = sn_rope_ext(ctx0, Qcur, inp_pos, nullptr,
                             head_dim, SN_ROPE_TYPE_NEOX, 0,
                             rope_theta, 1.0f, 0.0f, 1.0f, 0.0f, 0.0f);
        
        Kcur = sn_rope_ext(ctx0, Kcur, inp_pos, nullptr,
                             head_dim, SN_ROPE_TYPE_NEOX, 0,
                             rope_theta, 1.0f, 0.0f, 1.0f, 0.0f, 0.0f);
        
        struct sn_tensor * k_cache = state_.cache.k_cache[il];
        struct sn_tensor * v_cache = state_.cache.v_cache[il];
        
        struct sn_tensor * k_cache_view = sn_view_3d(ctx0, k_cache,
            head_dim, n_kv_head, n_tokens,
            k_cache->nb[1], k_cache->nb[2],
            n_past * k_cache->nb[2]);
        
        struct sn_tensor * v_cache_view = sn_view_3d(ctx0, v_cache,
            head_dim, n_kv_head, n_tokens,
            v_cache->nb[1], v_cache->nb[2],
            n_past * v_cache->nb[2]);
        
        sn_build_forward_expand(gf, sn_cpy(ctx0, Kcur, k_cache_view));
        sn_build_forward_expand(gf, sn_cpy(ctx0, Vcur, v_cache_view));
        
        int n_kv = n_past + n_tokens;
        
        struct sn_tensor * K = sn_view_3d(ctx0, k_cache,
            head_dim, n_kv_head, n_kv,
            k_cache->nb[1], k_cache->nb[2], 0);
        
        struct sn_tensor * V = sn_view_3d(ctx0, v_cache,
            head_dim, n_kv_head, n_kv,
            v_cache->nb[1], v_cache->nb[2], 0);
        
        struct sn_tensor * Q = sn_permute(ctx0, Qcur, 0, 2, 1, 3);
        K = sn_permute(ctx0, K, 0, 2, 1, 3);
        V = sn_permute(ctx0, V, 0, 2, 1, 3);
        
        struct sn_tensor * KQ = sn_mul_mat(ctx0, K, Q);
        KQ = sn_scale(ctx0, KQ, KQscale);
        KQ = qwen_diag_mask_inf(ctx0, KQ, n_past);
        KQ = sn_soft_max(ctx0, KQ);
        
        V = sn_cont(ctx0, sn_transpose(ctx0, V));
        
        struct sn_tensor * KQV = sn_mul_mat(ctx0, V, KQ);
        KQV = sn_permute(ctx0, KQV, 0, 2, 1, 3);
        cur = sn_cont_2d(ctx0, KQV, n_head * head_dim, n_tokens);
        
        cur = sn_mul_mat(ctx0, layer.attn_output, cur);
        cur = sn_add(ctx0, cur, inpL);
        struct sn_tensor * inpFF = cur;
        
        cur = sn_rms_norm(ctx0, inpFF, eps);
        cur = sn_mul(ctx0, cur, layer.ffn_norm);
        
        struct sn_tensor * gate = sn_mul_mat(ctx0, layer.ffn_gate, cur);
        struct sn_tensor * up = sn_mul_mat(ctx0, layer.ffn_up, cur);
        
        gate = sn_silu(ctx0, gate);
        
        cur = sn_mul(ctx0, gate, up);
        
        struct sn_tensor * ffn_down_f32 = layer.ffn_down;
        cur = sn_mul_mat(ctx0, ffn_down_f32, cur);
        
        inpL = sn_add(ctx0, cur, inpFF);
    }
    
    cur = inpL;
    
    cur = sn_rms_norm(ctx0, cur, eps);
    cur = sn_mul(ctx0, cur, model_.output_norm);
    sn_set_name(cur, "hidden_states");
    sn_set_output(cur);
    
    struct sn_tensor * logits = sn_mul_mat(ctx0, model_.codec_head, cur);
    sn_set_name(logits, "logits");
    sn_set_output(logits);
    
    sn_build_forward_expand(gf, logits);
    
    sn_free(ctx0);
    
    return gf;
}

struct sn_cgraph * TTSTransformer::build_code_pred_graph(int32_t n_prev_codes) {
    const auto & cfg = model_.config;
    const int n_head = cfg.code_pred_n_heads;
    const int n_kv_head = cfg.code_pred_n_kv_heads;
    const int head_dim = cfg.code_pred_head_dim;
    const int hidden_size = cfg.code_pred_hidden_size;   // code predictor 宽度
    const int talker_hidden = cfg.hidden_size;           // 输入向量宽度
    const float eps = cfg.rms_norm_eps;
    const int n_layer = cfg.code_pred_layers;
    const int n_codebooks = cfg.n_codebooks;
    
    struct sn_init_params params = {
        /*.mem_size   =*/ state_.compute_meta.size(),
        /*.mem_buffer =*/ state_.compute_meta.data(),
        /*.no_alloc   =*/ true,
    };
    
    struct sn_context * ctx0 = sn_init(params);
    struct sn_cgraph * gf = sn_new_graph_custom(ctx0, QWEN3_TTS_MAX_NODES, false);
    
    struct sn_tensor * inp_hidden = sn_new_tensor_1d(ctx0, SN_TYPE_F32, talker_hidden);
    sn_set_name(inp_hidden, "inp_hidden");
    sn_set_input(inp_hidden);
    
    struct sn_tensor * inp_prev_codes = nullptr;
    if (n_prev_codes > 0) {
        inp_prev_codes = sn_new_tensor_1d(ctx0, SN_TYPE_I32, n_prev_codes);
        sn_set_name(inp_prev_codes, "inp_prev_codes");
        sn_set_input(inp_prev_codes);
    }
    
    struct sn_tensor * cur = sn_reshape_2d(ctx0, inp_hidden, talker_hidden, 1);
    
    if (n_prev_codes > 0 && inp_prev_codes) {
        for (int cb = 0; cb < n_prev_codes && cb < n_codebooks - 1; ++cb) {
            struct sn_tensor * code_idx = sn_view_1d(ctx0, inp_prev_codes, 1, cb * sizeof(int32_t));
            struct sn_tensor * code_embd = sn_get_rows(ctx0, model_.code_pred_embd[cb], code_idx);
            cur = sn_add(ctx0, cur, code_embd);
        }
    }

    // 1.7B：talker 隐状态投影到 code predictor 宽度（0.6B 无该张量，为恒等）
    if (model_.code_pred_proj) {
        cur = sn_mul_mat(ctx0, model_.code_pred_proj, cur);
        if (model_.code_pred_proj_bias) {
            cur = sn_add(ctx0, cur, model_.code_pred_proj_bias);
        }
    }
    
    struct sn_tensor * inpL = cur;
    
    const float KQscale = 1.0f / sqrtf(float(head_dim));
    
    for (int il = 0; il < n_layer; ++il) {
        const auto & layer = model_.code_pred_layers[il];
        
        cur = sn_rms_norm(ctx0, inpL, eps);
        cur = sn_mul(ctx0, cur, layer.attn_norm);
        
        struct sn_tensor * Qcur = sn_mul_mat(ctx0, layer.attn_q, cur);
        struct sn_tensor * Kcur = sn_mul_mat(ctx0, layer.attn_k, cur);
        struct sn_tensor * Vcur = sn_mul_mat(ctx0, layer.attn_v, cur);
        
        Qcur = sn_reshape_3d(ctx0, Qcur, head_dim, n_head, 1);
        Kcur = sn_reshape_3d(ctx0, Kcur, head_dim, n_kv_head, 1);
        Vcur = sn_reshape_3d(ctx0, Vcur, head_dim, n_kv_head, 1);
        
        if (layer.attn_q_norm) {
            Qcur = sn_rms_norm(ctx0, Qcur, eps);
            Qcur = sn_mul(ctx0, Qcur, layer.attn_q_norm);
        }
        
        if (layer.attn_k_norm) {
            Kcur = sn_rms_norm(ctx0, Kcur, eps);
            Kcur = sn_mul(ctx0, Kcur, layer.attn_k_norm);
        }
        
        struct sn_tensor * Q = sn_permute(ctx0, Qcur, 0, 2, 1, 3);
        struct sn_tensor * K = sn_permute(ctx0, Kcur, 0, 2, 1, 3);
        struct sn_tensor * V = sn_permute(ctx0, Vcur, 0, 2, 1, 3);
        
        struct sn_tensor * KQ = sn_mul_mat(ctx0, K, Q);
        KQ = sn_scale(ctx0, KQ, KQscale);
        KQ = sn_soft_max(ctx0, KQ);
        
        V = sn_cont(ctx0, sn_transpose(ctx0, V));
        
        struct sn_tensor * KQV = sn_mul_mat(ctx0, V, KQ);
        KQV = sn_permute(ctx0, KQV, 0, 2, 1, 3);
        cur = sn_cont_2d(ctx0, KQV, n_head * head_dim, 1);
        
        cur = sn_mul_mat(ctx0, layer.attn_output, cur);
        cur = sn_add(ctx0, cur, inpL);
        struct sn_tensor * inpFF = cur;
        
        cur = sn_rms_norm(ctx0, inpFF, eps);
        cur = sn_mul(ctx0, cur, layer.ffn_norm);
        
        struct sn_tensor * gate = sn_mul_mat(ctx0, layer.ffn_gate, cur);
        struct sn_tensor * up = sn_mul_mat(ctx0, layer.ffn_up, cur);
        
        gate = sn_silu(ctx0, gate);
        
        cur = sn_mul(ctx0, gate, up);
        
        struct sn_tensor * old_ffn_down_f32 = layer.ffn_down;
        cur = sn_mul_mat(ctx0, old_ffn_down_f32, cur);
        
        inpL = sn_add(ctx0, cur, inpFF);
    }
    
    cur = inpL;
    
    std::vector<struct sn_tensor *> all_logits;
    for (int cb = 0; cb < n_codebooks - 1; ++cb) {
        struct sn_tensor * cb_logits = sn_mul_mat(ctx0, model_.code_pred_head[cb], cur);
        sn_format_name(cb_logits, "logits_cb%d", cb + 1);
        sn_set_output(cb_logits);
        all_logits.push_back(cb_logits);
    }
    
    for (auto * logits : all_logits) {
        sn_build_forward_expand(gf, logits);
    }
    
    sn_free(ctx0);
    
    return gf;
}

struct sn_cgraph * TTSTransformer::build_code_pred_prefill_graph() {
    const auto & cfg = model_.config;
    const int n_head = cfg.code_pred_n_heads;
    const int n_kv_head = cfg.code_pred_n_kv_heads;
    const int head_dim = cfg.code_pred_head_dim;
    const int hidden_size = cfg.code_pred_hidden_size;   // code predictor 宽度
    const int talker_hidden = cfg.hidden_size;           // 输入向量宽度
    const float eps = cfg.rms_norm_eps;
    const float rope_theta = cfg.rope_theta;
    const int n_layer = cfg.code_pred_layers;
    const int n_tokens = 2;
    
    struct sn_init_params params = {
        /*.mem_size   =*/ state_.compute_meta.size(),
        /*.mem_buffer =*/ state_.compute_meta.data(),
        /*.no_alloc   =*/ true,
    };
    
    struct sn_context * ctx0 = sn_init(params);
    struct sn_cgraph * gf = sn_new_graph_custom(ctx0, QWEN3_TTS_MAX_NODES, false);
    
    // Input: past_hidden from talker [talker_hidden]
    struct sn_tensor * inp_hidden = sn_new_tensor_1d(ctx0, SN_TYPE_F32, talker_hidden);
    sn_set_name(inp_hidden, "inp_hidden");
    sn_set_input(inp_hidden);
    
    // Input: codebook 0 token embedding [talker_hidden] (pre-computed using talker's codec_embd)
    struct sn_tensor * inp_cb0_embd = sn_new_tensor_1d(ctx0, SN_TYPE_F32, talker_hidden);
    sn_set_name(inp_cb0_embd, "inp_cb0_embd");
    sn_set_input(inp_cb0_embd);
    
    struct sn_tensor * inp_pos = sn_new_tensor_1d(ctx0, SN_TYPE_I32, n_tokens);
    sn_set_name(inp_pos, "inp_pos");
    sn_set_input(inp_pos);
    
    // Concatenate [past_hidden, cb0_embd] -> [2, talker_hidden]
    struct sn_tensor * hidden_2d = sn_reshape_2d(ctx0, inp_hidden, talker_hidden, 1);
    struct sn_tensor * cb0_2d = sn_reshape_2d(ctx0, inp_cb0_embd, talker_hidden, 1);
    struct sn_tensor * cur = sn_concat(ctx0, hidden_2d, cb0_2d, 1);

    // 1.7B：投影到 code predictor 宽度（0.6B 无该张量，为恒等）
    if (model_.code_pred_proj) {
        cur = sn_mul_mat(ctx0, model_.code_pred_proj, cur);
        if (model_.code_pred_proj_bias) {
            cur = sn_add(ctx0, cur, model_.code_pred_proj_bias);
        }
    }
    
    struct sn_tensor * inpL = cur;
    
    const float KQscale = 1.0f / sqrtf(float(head_dim));
    
    for (int il = 0; il < n_layer; ++il) {
        const auto & layer = model_.code_pred_layers[il];
        
        cur = sn_rms_norm(ctx0, inpL, eps);
        cur = sn_mul(ctx0, cur, layer.attn_norm);
        
        struct sn_tensor * Qcur = sn_mul_mat(ctx0, layer.attn_q, cur);
        struct sn_tensor * Kcur = sn_mul_mat(ctx0, layer.attn_k, cur);
        struct sn_tensor * Vcur = sn_mul_mat(ctx0, layer.attn_v, cur);
        
        Qcur = sn_reshape_3d(ctx0, Qcur, head_dim, n_head, n_tokens);
        Kcur = sn_reshape_3d(ctx0, Kcur, head_dim, n_kv_head, n_tokens);
        Vcur = sn_reshape_3d(ctx0, Vcur, head_dim, n_kv_head, n_tokens);
        
        if (layer.attn_q_norm) {
            Qcur = sn_rms_norm(ctx0, Qcur, eps);
            Qcur = sn_mul(ctx0, Qcur, layer.attn_q_norm);
        }
        
        if (layer.attn_k_norm) {
            Kcur = sn_rms_norm(ctx0, Kcur, eps);
            Kcur = sn_mul(ctx0, Kcur, layer.attn_k_norm);
        }
        
        Qcur = sn_rope_ext(ctx0, Qcur, inp_pos, nullptr,
                             head_dim, SN_ROPE_TYPE_NEOX, 0,
                             rope_theta, 1.0f, 0.0f, 1.0f, 0.0f, 0.0f);
        
        Kcur = sn_rope_ext(ctx0, Kcur, inp_pos, nullptr,
                             head_dim, SN_ROPE_TYPE_NEOX, 0,
                             rope_theta, 1.0f, 0.0f, 1.0f, 0.0f, 0.0f);
        
        struct sn_tensor * k_cache = state_.code_pred_cache.k_cache[il];
        struct sn_tensor * v_cache = state_.code_pred_cache.v_cache[il];
        
        // Store at position 0 (prefill starts fresh)
        struct sn_tensor * k_cache_view = sn_view_3d(ctx0, k_cache,
            head_dim, n_kv_head, n_tokens,
            k_cache->nb[1], k_cache->nb[2], 0);
        
        struct sn_tensor * v_cache_view = sn_view_3d(ctx0, v_cache,
            head_dim, n_kv_head, n_tokens,
            v_cache->nb[1], v_cache->nb[2], 0);
        
        sn_build_forward_expand(gf, sn_cpy(ctx0, Kcur, k_cache_view));
        sn_build_forward_expand(gf, sn_cpy(ctx0, Vcur, v_cache_view));
        
        struct sn_tensor * Q = sn_permute(ctx0, Qcur, 0, 2, 1, 3);
        struct sn_tensor * K = sn_permute(ctx0, Kcur, 0, 2, 1, 3);
        struct sn_tensor * V = sn_permute(ctx0, Vcur, 0, 2, 1, 3);
        
        struct sn_tensor * KQ = sn_mul_mat(ctx0, K, Q);
        KQ = sn_scale(ctx0, KQ, KQscale);
        KQ = qwen_diag_mask_inf(ctx0, KQ, 0);
        KQ = sn_soft_max(ctx0, KQ);
        
        V = sn_cont(ctx0, sn_transpose(ctx0, V));
        
        struct sn_tensor * KQV = sn_mul_mat(ctx0, V, KQ);
        KQV = sn_permute(ctx0, KQV, 0, 2, 1, 3);
        cur = sn_cont_2d(ctx0, KQV, n_head * head_dim, n_tokens);
        
        cur = sn_mul_mat(ctx0, layer.attn_output, cur);
        cur = sn_add(ctx0, cur, inpL);
        struct sn_tensor * inpFF = cur;
        
        cur = sn_rms_norm(ctx0, inpFF, eps);
        cur = sn_mul(ctx0, cur, layer.ffn_norm);
        
        struct sn_tensor * gate = sn_mul_mat(ctx0, layer.ffn_gate, cur);
        struct sn_tensor * up = sn_mul_mat(ctx0, layer.ffn_up, cur);
        
        gate = sn_silu(ctx0, gate);
        
        cur = sn_mul(ctx0, gate, up);
        
        struct sn_tensor * ffn_down_f32 = layer.ffn_down;
        cur = sn_mul_mat(ctx0, ffn_down_f32, cur);
        
        inpL = sn_add(ctx0, cur, inpFF);
    }
    
     cur = inpL;
     
     cur = sn_rms_norm(ctx0, cur, eps);
     cur = sn_mul(ctx0, cur, model_.code_pred_output_norm);
     
     struct sn_tensor * last_hidden = sn_view_2d(ctx0, cur, hidden_size, 1, 
                                                      cur->nb[1], hidden_size * sizeof(float));
     
     struct sn_tensor * logits = sn_mul_mat(ctx0, model_.code_pred_head[0], last_hidden);
    sn_set_name(logits, "logits");
    sn_set_output(logits);
    
    sn_build_forward_expand(gf, logits);
    
    sn_free(ctx0);
    
    return gf;
}

struct sn_cgraph * TTSTransformer::build_code_pred_step_graph_ctx(
        struct sn_context * ctx0, int32_t n_past, int32_t generation_step) {
    const auto & cfg = model_.config;
    const int n_head = cfg.code_pred_n_heads;
    const int n_kv_head = cfg.code_pred_n_kv_heads;
    const int head_dim = cfg.code_pred_head_dim;
    const int hidden_size = cfg.code_pred_hidden_size;   // code predictor 宽度
    const int talker_hidden = cfg.hidden_size;           // 输入向量宽度
    const float eps = cfg.rms_norm_eps;
    const float rope_theta = cfg.rope_theta;
    const int n_layer = cfg.code_pred_layers;
    const int n_tokens = 1;
    
    struct sn_cgraph * gf = sn_new_graph_custom(ctx0, 4096, false);
    
    struct sn_tensor * inp_hidden = sn_new_tensor_1d(ctx0, SN_TYPE_F32, talker_hidden);
    sn_set_name(inp_hidden, "inp_hidden");
    sn_set_input(inp_hidden);
    
    struct sn_tensor * inp_code = sn_new_tensor_1d(ctx0, SN_TYPE_I32, 1);
    sn_set_name(inp_code, "inp_code");
    sn_set_input(inp_code);
    
    struct sn_tensor * inp_pos = sn_new_tensor_1d(ctx0, SN_TYPE_I32, 1);
    sn_set_name(inp_pos, "inp_pos");
    sn_set_input(inp_pos);
    
    struct sn_tensor * cur;
    if (generation_step == 0) {
        cur = sn_reshape_2d(ctx0, inp_hidden, talker_hidden, 1);
    } else {
        cur = sn_get_rows(ctx0, model_.code_pred_embd[generation_step - 1], inp_code);
        cur = sn_reshape_2d(ctx0, cur, talker_hidden, 1);
    }

    // 1.7B：投影到 code predictor 宽度（0.6B 无该张量，为恒等）
    if (model_.code_pred_proj) {
        cur = sn_mul_mat(ctx0, model_.code_pred_proj, cur);
        if (model_.code_pred_proj_bias) {
            cur = sn_add(ctx0, cur, model_.code_pred_proj_bias);
        }
    }
    
    struct sn_tensor * inpL = cur;
    
    const float KQscale = 1.0f / sqrtf(float(head_dim));
    
    for (int il = 0; il < n_layer; ++il) {
        const auto & layer = model_.code_pred_layers[il];
        
        cur = sn_rms_norm(ctx0, inpL, eps);
        cur = sn_mul(ctx0, cur, layer.attn_norm);
        
        struct sn_tensor * Qcur = sn_mul_mat(ctx0, layer.attn_q, cur);
        struct sn_tensor * Kcur = sn_mul_mat(ctx0, layer.attn_k, cur);
        struct sn_tensor * Vcur = sn_mul_mat(ctx0, layer.attn_v, cur);
        
        Qcur = sn_reshape_3d(ctx0, Qcur, head_dim, n_head, n_tokens);
        Kcur = sn_reshape_3d(ctx0, Kcur, head_dim, n_kv_head, n_tokens);
        Vcur = sn_reshape_3d(ctx0, Vcur, head_dim, n_kv_head, n_tokens);
        
        if (layer.attn_q_norm) {
            Qcur = sn_rms_norm(ctx0, Qcur, eps);
            Qcur = sn_mul(ctx0, Qcur, layer.attn_q_norm);
        }
        
        if (layer.attn_k_norm) {
            Kcur = sn_rms_norm(ctx0, Kcur, eps);
            Kcur = sn_mul(ctx0, Kcur, layer.attn_k_norm);
        }
        
        Qcur = sn_rope_ext(ctx0, Qcur, inp_pos, nullptr,
                             head_dim, SN_ROPE_TYPE_NEOX, 0,
                             rope_theta, 1.0f, 0.0f, 1.0f, 0.0f, 0.0f);
        
        Kcur = sn_rope_ext(ctx0, Kcur, inp_pos, nullptr,
                             head_dim, SN_ROPE_TYPE_NEOX, 0,
                             rope_theta, 1.0f, 0.0f, 1.0f, 0.0f, 0.0f);
        
        struct sn_tensor * k_cache = state_.code_pred_cache.k_cache[il];
        struct sn_tensor * v_cache = state_.code_pred_cache.v_cache[il];
        
        struct sn_tensor * k_cache_view = sn_view_3d(ctx0, k_cache,
            head_dim, n_kv_head, n_tokens,
            k_cache->nb[1], k_cache->nb[2],
            n_past * k_cache->nb[2]);
        
        struct sn_tensor * v_cache_view = sn_view_3d(ctx0, v_cache,
            head_dim, n_kv_head, n_tokens,
            v_cache->nb[1], v_cache->nb[2],
            n_past * v_cache->nb[2]);
        
        sn_build_forward_expand(gf, sn_cpy(ctx0, Kcur, k_cache_view));
        sn_build_forward_expand(gf, sn_cpy(ctx0, Vcur, v_cache_view));
        
        int n_kv = n_past + n_tokens;
        
        struct sn_tensor * K = sn_view_3d(ctx0, k_cache,
            head_dim, n_kv_head, n_kv,
            k_cache->nb[1], k_cache->nb[2], 0);
        
        struct sn_tensor * V = sn_view_3d(ctx0, v_cache,
            head_dim, n_kv_head, n_kv,
            v_cache->nb[1], v_cache->nb[2], 0);
        
        struct sn_tensor * Q = sn_permute(ctx0, Qcur, 0, 2, 1, 3);
        K = sn_permute(ctx0, K, 0, 2, 1, 3);
        V = sn_permute(ctx0, V, 0, 2, 1, 3);
        
        struct sn_tensor * KQ = sn_mul_mat(ctx0, K, Q);
        KQ = sn_scale(ctx0, KQ, KQscale);
        KQ = qwen_diag_mask_inf(ctx0, KQ, n_past);
        KQ = sn_soft_max(ctx0, KQ);
        
        V = sn_cont(ctx0, sn_transpose(ctx0, V));
        
        struct sn_tensor * KQV = sn_mul_mat(ctx0, V, KQ);
        KQV = sn_permute(ctx0, KQV, 0, 2, 1, 3);
        cur = sn_cont_2d(ctx0, KQV, n_head * head_dim, n_tokens);
        
        cur = sn_mul_mat(ctx0, layer.attn_output, cur);
        cur = sn_add(ctx0, cur, inpL);
        struct sn_tensor * inpFF = cur;
        
        cur = sn_rms_norm(ctx0, inpFF, eps);
        cur = sn_mul(ctx0, cur, layer.ffn_norm);
        
        struct sn_tensor * gate = sn_mul_mat(ctx0, layer.ffn_gate, cur);
        struct sn_tensor * up = sn_mul_mat(ctx0, layer.ffn_up, cur);
        
        gate = sn_silu(ctx0, gate);
        
        cur = sn_mul(ctx0, gate, up);
        
        struct sn_tensor * step_ffn_down_f32 = layer.ffn_down;
        cur = sn_mul_mat(ctx0, step_ffn_down_f32, cur);
        
        inpL = sn_add(ctx0, cur, inpFF);
    }
    
     cur = inpL;
     
     cur = sn_rms_norm(ctx0, cur, eps);
     cur = sn_mul(ctx0, cur, model_.code_pred_output_norm);
     
     struct sn_tensor * logits = sn_mul_mat(ctx0, model_.code_pred_head[generation_step], cur);
     sn_set_name(logits, "logits");
     sn_set_output(logits);
     
     sn_build_forward_expand(gf, logits);
    
    return gf;
}

bool TTSTransformer::prepare_code_pred_step_cache(int32_t generation_step) {
    auto & cg = code_pred_step_cache_[generation_step];
    if (cg.gf) {
        return true;
    }

    cg.mem.resize(4 * 1024 * 1024);
    struct sn_init_params params = {
        /*.mem_size   =*/ cg.mem.size(),
        /*.mem_buffer =*/ cg.mem.data(),
        /*.no_alloc   =*/ true,
    };
    cg.ctx = sn_init(params);
    if (!cg.ctx) {
        return false;
    }

    std::vector<sn_backend_t> backends;
    backends.push_back(state_.backend);
    if (state_.backend_cpu) {
        backends.push_back(state_.backend_cpu);
    }
    cg.sched = sn_backend_sched_new(backends.data(), nullptr, (int)backends.size(), 4096, false, true);
    if (!cg.sched) {
        sn_free(cg.ctx);
        cg.ctx = nullptr;
        return false;
    }

    cg.gf = build_code_pred_step_graph_ctx(cg.ctx, generation_step + 1, generation_step);
    if (!sn_backend_sched_alloc_graph(cg.sched, cg.gf)) {
        free_code_pred_step_cache();
        return false;
    }
    return true;
}

void TTSTransformer::free_code_pred_step_cache() {
    for (auto & cg : code_pred_step_cache_) {
        if (cg.sched) {
            sn_backend_sched_free(cg.sched);
            cg.sched = nullptr;
        }
        if (cg.ctx) {
            sn_free(cg.ctx);
            cg.ctx = nullptr;
        }
        cg.gf = nullptr;
        cg.mem.clear();
    }
}

bool TTSTransformer::forward_prefill(const float * prefill_embd, int32_t n_tokens,
                                     int32_t n_past, std::vector<float> & output,
                                     std::vector<float> * logits_out) {
    if (!model_.ctx) {
        error_msg_ = "Model not loaded";
        return false;
    }
    if (!prefill_embd) {
        error_msg_ = "prefill_embd is null";
        return false;
    }
    if (n_tokens <= 0) {
        error_msg_ = "n_tokens must be > 0";
        return false;
    }
    
    if (state_.cache.n_ctx == 0) {
        const int32_t min_ctx = std::max<int32_t>(256, n_past + n_tokens + 16);
        if (!init_kv_cache(min_ctx)) {
            return false;
        }
    }
    
    if (n_past + n_tokens > state_.cache.n_ctx) {
        error_msg_ = "Context length exceeded";
        return false;
    }
    
#ifdef QWEN3_TTS_TIMING
    using clk = std::chrono::high_resolution_clock;
    auto t0 = clk::now(), t1 = t0;
#endif

#ifdef QWEN3_TTS_TIMING
    t0 = clk::now();
#endif
    struct sn_cgraph * gf = build_prefill_forward_graph(n_tokens, n_past);
#ifdef QWEN3_TTS_TIMING
    t1 = clk::now();
    if (timing_) timing_->t_prefill_graph_build_ms += std::chrono::duration<double, std::milli>(t1 - t0).count();
#endif

#ifdef QWEN3_TTS_TIMING
    t0 = clk::now();
#endif
    if (!sn_backend_sched_alloc_graph(state_.sched, gf)) {
        error_msg_ = "Failed to allocate graph";
        return false;
    }
#ifdef QWEN3_TTS_TIMING
    t1 = clk::now();
    if (timing_) timing_->t_prefill_graph_alloc_ms += std::chrono::duration<double, std::milli>(t1 - t0).count();
#endif

#ifdef QWEN3_TTS_TIMING
    t0 = clk::now();
#endif
    struct sn_tensor * inp_prefill = sn_graph_get_tensor(gf, "inp_prefill_embd");
    if (inp_prefill) {
        sn_backend_tensor_set(inp_prefill, prefill_embd, 0,
                                (size_t)n_tokens * model_.config.hidden_size * sizeof(float));
    }
    
    struct sn_tensor * inp_pos = sn_graph_get_tensor(gf, "inp_pos");
    if (inp_pos) {
        std::vector<int32_t> positions(n_tokens);
        for (int i = 0; i < n_tokens; ++i) {
            positions[i] = n_past + i;
        }
        sn_backend_tensor_set(inp_pos, positions.data(), 0, n_tokens * sizeof(int32_t));
    }
#ifdef QWEN3_TTS_TIMING
    t1 = clk::now();
    if (timing_) timing_->t_prefill_data_ms += std::chrono::duration<double, std::milli>(t1 - t0).count();
#endif

#ifdef QWEN3_TTS_TIMING
    t0 = clk::now();
#endif
    if (sn_backend_sched_graph_compute(state_.sched, gf) != SN_STATUS_SUCCESS) {
        error_msg_ = "Failed to compute graph";
        sn_backend_sched_reset(state_.sched);
        return false;
    }
#ifdef QWEN3_TTS_TIMING
    t1 = clk::now();
    if (timing_) timing_->t_prefill_compute_ms += std::chrono::duration<double, std::milli>(t1 - t0).count();
#endif
    
    struct sn_tensor * hidden = sn_graph_get_tensor(gf, "hidden_states");
    if (!hidden) {
        error_msg_ = "Failed to find hidden_states tensor";
        sn_backend_sched_reset(state_.sched);
        return false;
    }

#ifdef QWEN3_TTS_TIMING
    t0 = clk::now();
#endif
    output.resize(n_tokens * model_.config.hidden_size);
    sn_backend_tensor_get(hidden, output.data(), 0, output.size() * sizeof(float));
    
    last_hidden_.resize(model_.config.hidden_size);
    sn_backend_tensor_get(hidden, last_hidden_.data(), 
                           (n_tokens - 1) * model_.config.hidden_size * sizeof(float),
                           model_.config.hidden_size * sizeof(float));

    if (logits_out) {
        struct sn_tensor * logits = sn_graph_get_tensor(gf, "logits");
        if (!logits) {
            error_msg_ = "Failed to find logits tensor";
            sn_backend_sched_reset(state_.sched);
            return false;
        }

        logits_out->resize(model_.config.codec_vocab_size);
        sn_backend_tensor_get(logits, logits_out->data(),
                                (n_tokens - 1) * model_.config.codec_vocab_size * sizeof(float),
                                model_.config.codec_vocab_size * sizeof(float));
    }
    
    state_.cache.n_used = n_past + n_tokens;
    
    sn_backend_sched_reset(state_.sched);
#ifdef QWEN3_TTS_TIMING
    t1 = clk::now();
    if (timing_) timing_->t_prefill_data_ms += std::chrono::duration<double, std::milli>(t1 - t0).count();
#endif
    
    return true;
}

bool TTSTransformer::forward_text(const int32_t * text_tokens, int32_t n_tokens,
                                  const float * speaker_embd, int32_t n_past,
                                  std::vector<float> & output,
                                  const ExternalTextCondition * external_text) {
    if (!text_tokens) {
        error_msg_ = "text_tokens is null";
        return false;
    }
    if (n_tokens <= 0) {
        error_msg_ = "n_tokens must be > 0";
        return false;
    }
    if (!validate_external_text(external_text, n_tokens - 8)) {
        return false;
    }

    std::vector<float> projected;
    if (external_text == nullptr) {
        if (!project_text_tokens(text_tokens, n_tokens, projected, nullptr)) {
            return false;
        }
    } else {
        // 外部条件只覆盖正文；role 3 行与 tail 5 行仍查 TTS 词表，正文行按
        // 外部条件顺序一一对应，禁止截断/移位。
        const int32_t n_body = external_text->n_tokens;
        const int32_t hidden_size = model_.config.hidden_size;
        std::vector<float> role_proj;
        std::vector<float> body_proj;
        std::vector<float> tail_proj;
        if (!project_text_tokens(text_tokens, 3, role_proj, nullptr) ||
            !project_text_tokens(nullptr, n_body, body_proj, external_text->values) ||
            !project_text_tokens(text_tokens + 3 + n_body, 5, tail_proj, nullptr)) {
            return false;
        }
        projected.resize(static_cast<size_t>(n_tokens) * hidden_size);
        std::memcpy(projected.data(), role_proj.data(), role_proj.size() * sizeof(float));
        std::memcpy(projected.data() + static_cast<size_t>(3) * hidden_size, body_proj.data(),
                    body_proj.size() * sizeof(float));
        std::memcpy(projected.data() + static_cast<size_t>(3 + n_body) * hidden_size,
                    tail_proj.data(), tail_proj.size() * sizeof(float));
    }

    if (speaker_embd) {
        const int32_t hidden_size = model_.config.hidden_size;
        for (int32_t t = 0; t < n_tokens; ++t) {
            float * row = projected.data() + (size_t)t * hidden_size;
            for (int32_t h = 0; h < hidden_size; ++h) {
                row[h] += speaker_embd[h];
            }
        }
    }

    return forward_prefill(projected.data(), n_tokens, n_past, output, nullptr);
}

bool TTSTransformer::forward_step(const float * step_embd, int32_t n_past,
                                  std::vector<float> & output,
                                  std::vector<float> * hidden_out) {
    if (!model_.ctx) {
        error_msg_ = "Model not loaded";
        return false;
    }
    if (!step_embd) {
        error_msg_ = "step_embd is null";
        return false;
    }

    if (state_.cache.n_ctx == 0) {
        const int32_t min_ctx = std::max<int32_t>(256, n_past + 1 + 16);
        if (!init_kv_cache(min_ctx)) {
            return false;
        }
    }

    if (n_past + 1 > state_.cache.n_ctx) {
        error_msg_ = "Context length exceeded";
        return false;
    }
    
#ifdef QWEN3_TTS_TIMING
    using clk = std::chrono::high_resolution_clock;
    auto t0 = clk::now(), t1 = t0;
#endif

#ifdef QWEN3_TTS_TIMING
    t0 = clk::now();
#endif
    struct sn_cgraph * gf = build_step_graph(n_past);
#ifdef QWEN3_TTS_TIMING
    t1 = clk::now();
    if (timing_) timing_->t_talker_graph_build_ms += std::chrono::duration<double, std::milli>(t1 - t0).count();
#endif

#ifdef QWEN3_TTS_TIMING
    t0 = clk::now();
#endif
    if (!sn_backend_sched_alloc_graph(state_.sched, gf)) {
        error_msg_ = "Failed to allocate graph";
        return false;
    }
#ifdef QWEN3_TTS_TIMING
    t1 = clk::now();
    if (timing_) timing_->t_talker_graph_alloc_ms += std::chrono::duration<double, std::milli>(t1 - t0).count();
#endif

#ifdef QWEN3_TTS_TIMING
    t0 = clk::now();
#endif
    struct sn_tensor * inp_step = sn_graph_get_tensor(gf, "inp_step_embd");
    if (inp_step) {
        sn_backend_tensor_set(inp_step, step_embd, 0,
                                model_.config.hidden_size * sizeof(float));
    }
    
    struct sn_tensor * inp_pos = sn_graph_get_tensor(gf, "inp_pos");
    if (inp_pos) {
        int32_t pos = n_past;
        sn_backend_tensor_set(inp_pos, &pos, 0, sizeof(int32_t));
    }
#ifdef QWEN3_TTS_TIMING
    t1 = clk::now();
    if (timing_) timing_->t_talker_data_ms += std::chrono::duration<double, std::milli>(t1 - t0).count();
#endif

#ifdef QWEN3_TTS_TIMING
    t0 = clk::now();
#endif
    if (sn_backend_sched_graph_compute(state_.sched, gf) != SN_STATUS_SUCCESS) {
        error_msg_ = "Failed to compute graph";
        sn_backend_sched_reset(state_.sched);
        return false;
    }
#ifdef QWEN3_TTS_TIMING
    t1 = clk::now();
    if (timing_) timing_->t_talker_compute_ms += std::chrono::duration<double, std::milli>(t1 - t0).count();
#endif
    
    struct sn_tensor * hidden = sn_graph_get_tensor(gf, "hidden_states");

#ifdef QWEN3_TTS_TIMING
    t0 = clk::now();
#endif
    if (hidden) {
        last_hidden_.resize(model_.config.hidden_size);
        sn_backend_tensor_get(hidden, last_hidden_.data(), 0, 
                               model_.config.hidden_size * sizeof(float));
        if (hidden_out) {
            *hidden_out = last_hidden_;
        }
    }
    
    struct sn_tensor * logits = sn_graph_get_tensor(gf, "logits");
    if (!logits) {
        error_msg_ = "Failed to find logits tensor";
        sn_backend_sched_reset(state_.sched);
        return false;
    }
    
    output.resize(model_.config.codec_vocab_size);
    sn_backend_tensor_get(logits, output.data(), 0, output.size() * sizeof(float));
    
    state_.cache.n_used = n_past + 1;
    
    sn_backend_sched_reset(state_.sched);
#ifdef QWEN3_TTS_TIMING
    t1 = clk::now();
    if (timing_) timing_->t_talker_data_ms += std::chrono::duration<double, std::milli>(t1 - t0).count();
#endif
    
    return true;
}

bool TTSTransformer::forward_codec(int32_t codec_token, int32_t n_past,
                                   std::vector<float> & output) {
    std::vector<float> codec_row;
    if (!lookup_embedding_rows(model_.codec_embd, &codec_token, 1,
                               "inp_legacy_codec_token", "legacy_codec_row",
                               codec_row)) {
        return false;
    }

    return forward_step(codec_row.data(), n_past, output, nullptr);
}

bool TTSTransformer::get_hidden_states(std::vector<float> & hidden) const {
    if (last_hidden_.empty()) {
        return false;
    }
    hidden = last_hidden_;
    return true;
}

bool TTSTransformer::predict_codes(const float * hidden, const int32_t * prev_codes,
                                    std::vector<float> & output) {
    if (!model_.ctx) {
        error_msg_ = "Model not loaded";
        return false;
    }
    
    const auto & cfg = model_.config;
    int n_prev = (prev_codes != nullptr) ? cfg.n_codebooks - 1 : 0;
    
    struct sn_cgraph * gf = build_code_pred_graph(n_prev);
    
    if (!sn_backend_sched_alloc_graph(state_.sched, gf)) {
        error_msg_ = "Failed to allocate code predictor graph";
        return false;
    }
    
    struct sn_tensor * inp_hidden = sn_graph_get_tensor(gf, "inp_hidden");
    if (inp_hidden) {
        sn_backend_tensor_set(inp_hidden, hidden, 0, cfg.hidden_size * sizeof(float));
    }
    
    if (n_prev > 0) {
        struct sn_tensor * inp_prev = sn_graph_get_tensor(gf, "inp_prev_codes");
        if (inp_prev) {
            sn_backend_tensor_set(inp_prev, prev_codes, 0, n_prev * sizeof(int32_t));
        }
    }
    
    if (sn_backend_sched_graph_compute(state_.sched, gf) != SN_STATUS_SUCCESS) {
        error_msg_ = "Failed to compute code predictor graph";
        sn_backend_sched_reset(state_.sched);
        return false;
    }
    
    output.resize((cfg.n_codebooks - 1) * cfg.code_pred_vocab_size);
    
    for (int cb = 0; cb < cfg.n_codebooks - 1; ++cb) {
        char name[32];
        snprintf(name, sizeof(name), "logits_cb%d", cb + 1);
        struct sn_tensor * cb_logits = sn_graph_get_tensor(gf, name);
        if (cb_logits) {
            sn_backend_tensor_get(cb_logits, output.data() + cb * cfg.code_pred_vocab_size,
                                   0, cfg.code_pred_vocab_size * sizeof(float));
        }
    }
    
    sn_backend_sched_reset(state_.sched);
    
    return true;
}

// 统一采样：温度 <= 0 为贪心，否则 top-k + 温度 + 随机抽取。
// 语音码本只做温度/top-k，不需要重复或核采样，因此把其余项显式置为中性。
static int32_t sample_from_logits(const float * logits, int32_t vocab_size,
                                  float temperature, int32_t top_k, std::mt19937 & rng) {
    std::vector<float> values(logits, logits + vocab_size);
    selenode::channel::SamplingConfig cfg;
    cfg.temperature = temperature;
    cfg.top_k = top_k;
    cfg.top_p = 1.0f;
    cfg.min_p = 0.0f;
    cfg.repeat_penalty = 1.0f;
    static const std::vector<int32_t> no_history;
    return selenode::model::sample_logits(values, cfg, no_history, &rng);
}

bool TTSTransformer::predict_codes_autoregressive_coreml(const float * hidden,
                                                         int32_t codebook_0_token,
                                                         std::vector<int32_t> & output,
                                                         float temperature,
                                                         int32_t top_k) {
    if (!use_coreml_code_predictor_ || !coreml_code_predictor_.is_loaded()) {
        error_msg_ = "CoreML code predictor is not loaded";
        return false;
    }

    const auto & cfg = model_.config;
    const int32_t n_steps = cfg.n_codebooks - 1;

    output.resize(n_steps);
    std::vector<float> logits_data(cfg.code_pred_vocab_size);
    std::vector<float> seq_embd((size_t)16 * cfg.hidden_size, 0.0f);

#ifdef QWEN3_TTS_TIMING
    using clk = std::chrono::high_resolution_clock;
    auto t0 = clk::now(), t1 = t0;
#endif

    auto sample_or_argmax = [&](float * logits_ptr, int32_t vocab_size) -> int32_t {
        return sample_from_logits(logits_ptr, vocab_size, temperature, top_k, rng_);
    };

    memcpy(seq_embd.data(), hidden, (size_t)cfg.hidden_size * sizeof(float));
    if (!lookup_single_embedding_row(model_.codec_embd, codebook_0_token,
                                     seq_embd.data() + cfg.hidden_size)) {
        return false;
    }

#ifdef QWEN3_TTS_TIMING
    t1 = clk::now();
    if (timing_) timing_->t_code_pred_init_ms += std::chrono::duration<double, std::milli>(t1 - t0).count();
#endif

    for (int32_t step = 0; step < n_steps; ++step) {
        if (step > 0) {
            float * dst = seq_embd.data() + (size_t)(step + 1) * cfg.hidden_size;
            if (!lookup_single_embedding_row(model_.code_pred_embd[step - 1], output[step - 1], dst)) {
                return false;
            }
        }

#ifdef QWEN3_TTS_TIMING
        t0 = clk::now();
#endif
        if (!coreml_code_predictor_.predict_step(step, seq_embd.data(), step + 2, cfg.hidden_size, logits_data)) {
            error_msg_ = "CoreML predictor step failed: " + coreml_code_predictor_.get_error();
            return false;
        }
#ifdef QWEN3_TTS_TIMING
        t1 = clk::now();
        const double dt_ms = std::chrono::duration<double, std::milli>(t1 - t0).count();
        if (timing_) timing_->t_code_pred_compute_ms += dt_ms;
        if (timing_) timing_->t_code_pred_coreml_ms += dt_ms;
#endif

        if ((int32_t)logits_data.size() != cfg.code_pred_vocab_size) {
            error_msg_ = "CoreML predictor returned unexpected logits size";
            return false;
        }
        output[step] = sample_or_argmax(logits_data.data(), cfg.code_pred_vocab_size);

#ifdef QWEN3_TTS_TIMING
        if (timing_) {
            if (step == 0) {
                timing_->t_code_pred_prefill_ms += dt_ms;
            } else {
                timing_->t_code_pred_steps_ms += dt_ms;
            }
        }
#endif
    }

    return true;
}

bool TTSTransformer::predict_codes_autoregressive(const float * hidden, int32_t codebook_0_token,
                                                   std::vector<int32_t> & output,
                                                   float temperature, int32_t top_k) {
    if (!model_.ctx) {
        error_msg_ = "Model not loaded";
        return false;
    }
    
    const auto & cfg = model_.config;

#ifdef QWEN3_TTS_TIMING
    using clk = std::chrono::high_resolution_clock;
    auto t0 = clk::now(), t1 = t0;
#endif

    if (use_coreml_code_predictor_ && coreml_code_predictor_.is_loaded()) {
        if (predict_codes_autoregressive_coreml(hidden, codebook_0_token, output, temperature, top_k)) {
            return true;
        }
        if (skip_code_pred_layers_) {
            return false;
        }
        TTS_LOG( "  CoreML code predictor failed, falling back to SN: %s\n", error_msg_.c_str());
        use_coreml_code_predictor_ = false;
    }
    
    if (state_.code_pred_cache.n_ctx < 16) {
        if (!init_code_pred_kv_cache(16)) {
            return false;
        }
    }
    clear_code_pred_kv_cache();
    
    output.resize(15);
    std::vector<float> logits_data(cfg.code_pred_vocab_size);

    // Helper lambda: 统一走 foundation 采样（temperature + top-k，温度 <= 0 为贪心）
    auto sample_or_argmax = [&](float * logits_ptr, int32_t vocab_size) -> int32_t {
        return sample_from_logits(logits_ptr, vocab_size, temperature, top_k, rng_);
    };
    
    std::vector<float> cb0_embd(cfg.hidden_size);
    if (!lookup_single_embedding_row(model_.codec_embd, codebook_0_token, cb0_embd.data())) {
        return false;
    }
#ifdef QWEN3_TTS_TIMING
    t1 = clk::now();
    if (timing_) timing_->t_code_pred_init_ms += std::chrono::duration<double, std::milli>(t1 - t0).count();
#endif
    
    // Prefill with 2 tokens [past_hidden, cb0_embd]
    {
#ifdef QWEN3_TTS_TIMING
        auto t_pf_start = clk::now();
#endif

#ifdef QWEN3_TTS_TIMING
        t0 = clk::now();
#endif
        struct sn_cgraph * gf = build_code_pred_prefill_graph();
#ifdef QWEN3_TTS_TIMING
        t1 = clk::now();
        if (timing_) timing_->t_code_pred_graph_build_ms += std::chrono::duration<double, std::milli>(t1 - t0).count();
#endif

#ifdef QWEN3_TTS_TIMING
        t0 = clk::now();
#endif
        if (!sn_backend_sched_alloc_graph(state_.sched, gf)) {
            error_msg_ = "Failed to allocate code predictor prefill graph";
            return false;
        }
#ifdef QWEN3_TTS_TIMING
        t1 = clk::now();
        if (timing_) timing_->t_code_pred_graph_alloc_ms += std::chrono::duration<double, std::milli>(t1 - t0).count();
#endif

#ifdef QWEN3_TTS_TIMING
        t0 = clk::now();
#endif
        struct sn_tensor * inp_hidden = sn_graph_get_tensor(gf, "inp_hidden");
        if (inp_hidden) {
            sn_backend_tensor_set(inp_hidden, hidden, 0, cfg.hidden_size * sizeof(float));
        }
        
        struct sn_tensor * inp_cb0_embd = sn_graph_get_tensor(gf, "inp_cb0_embd");
        if (inp_cb0_embd) {
            sn_backend_tensor_set(inp_cb0_embd, cb0_embd.data(), 0, cfg.hidden_size * sizeof(float));
        }
        
        struct sn_tensor * inp_pos = sn_graph_get_tensor(gf, "inp_pos");
        if (inp_pos) {
            int32_t positions[2] = {0, 1};
            sn_backend_tensor_set(inp_pos, positions, 0, 2 * sizeof(int32_t));
        }
#ifdef QWEN3_TTS_TIMING
        t1 = clk::now();
        if (timing_) timing_->t_code_pred_data_ms += std::chrono::duration<double, std::milli>(t1 - t0).count();
#endif

#ifdef QWEN3_TTS_TIMING
        t0 = clk::now();
#endif
        if (sn_backend_sched_graph_compute(state_.sched, gf) != SN_STATUS_SUCCESS) {
            error_msg_ = "Failed to compute code predictor prefill graph";
            sn_backend_sched_reset(state_.sched);
            return false;
        }
#ifdef QWEN3_TTS_TIMING
        t1 = clk::now();
        if (timing_) timing_->t_code_pred_compute_ms += std::chrono::duration<double, std::milli>(t1 - t0).count();
#endif
        
        struct sn_tensor * logits = sn_graph_get_tensor(gf, "logits");
        if (!logits) {
            error_msg_ = "Failed to find logits tensor in prefill";
            sn_backend_sched_reset(state_.sched);
            return false;
        }

#ifdef QWEN3_TTS_TIMING
        t0 = clk::now();
#endif
        sn_backend_tensor_get(logits, logits_data.data(), 0, 
                                 cfg.code_pred_vocab_size * sizeof(float));
        
        output[0] = sample_or_argmax(logits_data.data(), cfg.code_pred_vocab_size);
        
        sn_backend_sched_reset(state_.sched);
#ifdef QWEN3_TTS_TIMING
        t1 = clk::now();
        if (timing_) timing_->t_code_pred_data_ms += std::chrono::duration<double, std::milli>(t1 - t0).count();
        if (timing_) timing_->t_code_pred_prefill_ms += std::chrono::duration<double, std::milli>(t1 - t_pf_start).count();
#endif
    }
    
    // Generate 14 more tokens autoregressively
#ifdef QWEN3_TTS_TIMING
    auto t_steps_start = clk::now();
#endif
    for (int step = 1; step < 15; ++step) {
        int32_t n_past = step + 1;

#ifdef QWEN3_TTS_TIMING
        t0 = clk::now();
#endif
        if (!prepare_code_pred_step_cache(step)) {
            error_msg_ = "Failed to prepare code predictor step graph";
            return false;
        }
        struct sn_cgraph * gf = code_pred_step_cache_[step].gf;
        sn_backend_sched_t step_sched = code_pred_step_cache_[step].sched;
#ifdef QWEN3_TTS_TIMING
        t1 = clk::now();
        if (timing_) timing_->t_code_pred_graph_build_ms += std::chrono::duration<double, std::milli>(t1 - t0).count();
#endif
#ifdef QWEN3_TTS_TIMING
        t0 = clk::now();
#endif
        struct sn_tensor * inp_hidden = sn_graph_get_tensor(gf, "inp_hidden");
        if (inp_hidden) {
            sn_backend_tensor_set(inp_hidden, hidden, 0, cfg.hidden_size * sizeof(float));
        }
        
        struct sn_tensor * inp_code = sn_graph_get_tensor(gf, "inp_code");
        if (inp_code) {
            int32_t prev_code = output[step - 1];
            sn_backend_tensor_set(inp_code, &prev_code, 0, sizeof(int32_t));
        }
        
        struct sn_tensor * inp_pos = sn_graph_get_tensor(gf, "inp_pos");
        if (inp_pos) {
            int32_t pos = n_past;
            sn_backend_tensor_set(inp_pos, &pos, 0, sizeof(int32_t));
        }
#ifdef QWEN3_TTS_TIMING
        t1 = clk::now();
        if (timing_) timing_->t_code_pred_data_ms += std::chrono::duration<double, std::milli>(t1 - t0).count();
#endif

#ifdef QWEN3_TTS_TIMING
        t0 = clk::now();
#endif
        if (sn_backend_sched_graph_compute(step_sched, gf) != SN_STATUS_SUCCESS) {
            error_msg_ = "Failed to compute code predictor step graph";
            sn_backend_sched_reset(step_sched);
            return false;
        }
#ifdef QWEN3_TTS_TIMING
        t1 = clk::now();
        if (timing_) timing_->t_code_pred_compute_ms += std::chrono::duration<double, std::milli>(t1 - t0).count();
#endif
        
        struct sn_tensor * logits = sn_graph_get_tensor(gf, "logits");
        if (!logits) {
            error_msg_ = "Failed to find logits tensor";
            sn_backend_sched_reset(step_sched);
            return false;
        }

#ifdef QWEN3_TTS_TIMING
        t0 = clk::now();
#endif
        sn_backend_tensor_get(logits, logits_data.data(), 0, 
                                 cfg.code_pred_vocab_size * sizeof(float));
        
        output[step] = sample_or_argmax(logits_data.data(), cfg.code_pred_vocab_size);
        
#ifdef QWEN3_TTS_TIMING
        t1 = clk::now();
        if (timing_) timing_->t_code_pred_data_ms += std::chrono::duration<double, std::milli>(t1 - t0).count();
#endif
    }
#ifdef QWEN3_TTS_TIMING
    if (timing_) timing_->t_code_pred_steps_ms += std::chrono::duration<double, std::milli>(clk::now() - t_steps_start).count();
#endif
    
    return true;
}

bool TTSTransformer::generate(const int32_t * text_tokens, int32_t n_tokens,
                               const float * speaker_embd, int32_t max_len,
                               std::vector<int32_t> & output,
                               int32_t language_id,
                               float repetition_penalty,
                               float temperature,
                               int32_t top_k,
                               const int32_t * instruct_tokens,
                               int32_t n_instruct,
                               float eos_bias,
                               int32_t target_frames,
                               const ExternalTextCondition * external_text) {
#ifdef QWEN3_TTS_TIMING
    using clk = std::chrono::high_resolution_clock;
    tts_timing timing = {};
    auto t_gen_start = clk::now();
    auto t0 = t_gen_start, t1 = t_gen_start;
    timing_ = &timing;
#endif

    if (!model_.ctx) {
        error_msg_ = "Model not loaded";
        return false;
    }
    if (!text_tokens) {
        error_msg_ = "text_tokens is null";
        return false;
    }
    if (n_tokens < 4) {
        error_msg_ = "Need at least 4 text tokens for generation";
        return false;
    }
    if (!validate_external_text(external_text, n_tokens - 8)) {
        return false;
    }
    if (max_len <= 0) {
        output.clear();
        return true;
    }

    const auto & cfg = model_.config;

    std::vector<float> prefill_embd;
    std::vector<float> trailing_text_hidden;
    std::vector<float> tts_pad_embed;

#ifdef QWEN3_TTS_TIMING
    t0 = clk::now();
#endif
    if (!build_prefill_graph(text_tokens, n_tokens, speaker_embd, language_id,
                             prefill_embd, trailing_text_hidden, tts_pad_embed,
                             instruct_tokens, n_instruct,
                             external_text != nullptr ? external_text->values : nullptr)) {
        return false;
    }
#ifdef QWEN3_TTS_TIMING
    t1 = clk::now();
    timing.t_prefill_build_ms = std::chrono::duration<double, std::milli>(t1 - t0).count();
#endif

    const int32_t prefill_len = (int32_t)(prefill_embd.size() / cfg.hidden_size);
    const int32_t trailing_len = (int32_t)(trailing_text_hidden.size() / cfg.hidden_size);

    const int32_t required_ctx = prefill_len + max_len + 8;
    if (state_.cache.n_ctx < required_ctx || state_.cache.n_ctx > std::max<int32_t>(required_ctx * 2, 512)) {
        if (!init_kv_cache(required_ctx)) {
            return false;
        }
    }
    clear_kv_cache();
    
    std::vector<float> hidden_out;
    std::vector<float> logits;

#ifdef QWEN3_TTS_TIMING
    t0 = clk::now();
#endif
    if (!forward_prefill(prefill_embd.data(), prefill_len, 0, hidden_out, &logits)) {
        return false;
    }
#ifdef QWEN3_TTS_TIMING
    t1 = clk::now();
    timing.t_prefill_forward_ms = std::chrono::duration<double, std::milli>(t1 - t0).count();
#endif
    
    output.clear();
    output.reserve(max_len * cfg.n_codebooks);
    last_stop_reason_.clear();

    int32_t n_past = prefill_len;
    // 语音设计模式的时长兜底上限：正常由 eos 偏置收尾，这里只防极端文本无限拖尾。
    // 取 3 倍目标（至少 +24 帧）：少量样本会走"拖长音"路径，eos 概率极低，
    // 这类样本由上层按时长/静音比筛掉，不能靠压 cap 硬截（截断就是"话没说完"）。
    const int32_t length_cap = (target_frames > 0)
        ? std::max<int32_t>(target_frames * 3, target_frames + 24)
        : max_len;
    // 最短长度保护：语音设计模式没有参考音频约束语速，采样偶尔会在半句就吐 eos，
    // 后半段被截掉听起来就是"话没说完就断了"。目标帧数的 45%（至少 14 帧）之内禁止 eos。
    const int32_t min_frames = (target_frames > 0)
        ? std::max<int32_t>(14, target_frames * 45 / 100)
        : 0;
    std::vector<int32_t> frame_codes(cfg.n_codebooks);
    std::unordered_set<int32_t> generated_cb0_tokens;
    const int32_t suppress_start = cfg.codec_vocab_size - 1024;
    
    std::vector<float> step_embd(cfg.hidden_size, 0.0f);
    std::vector<float> embd_row(cfg.hidden_size);
    
    for (int frame = 0; frame < max_len; ++frame) {
        // Suppress tokens in [codec_vocab_size - 1024, codec_vocab_size), except codec_eos_id
        for (int32_t i = suppress_start; i < cfg.codec_vocab_size; ++i) {
            if (i != cfg.codec_eos_id) {
                logits[i] = -INFINITY;
            }
        }

        // Repetition penalty (HuggingFace style) on previously generated CB0 tokens
        if (repetition_penalty != 1.0f) {
            for (int32_t tok : generated_cb0_tokens) {
                if (tok >= 0 && tok < cfg.codec_vocab_size) {
                    if (logits[tok] > 0.0f) {
                        logits[tok] /= repetition_penalty;
                    } else {
                        logits[tok] *= repetition_penalty;
                    }
                }
            }
        }

        // EOS logit bias：语音设计模式没有参考音频可推导语速，
        // 超过目标帧数后按帧递增偏置，促使轨迹在目标时长附近收敛，避免无限拖尾。
        // 斜率取 1.5/帧：句末 eos 与最高码字的 logits 差常在 10~20，低于 1.2/帧
        // 压不住（实测 0.7/帧 时单词会被拖到 3 秒以上并掉音高）。目标帧数已按
        // 音节数估准，1.5/帧 只在说完整句之后才开始生效。
        float eff_eos_bias = eos_bias;
        if (target_frames > 0 && frame > target_frames) {
            eff_eos_bias += 1.5f * (float)(frame - target_frames);
            if (eff_eos_bias > 30.0f) eff_eos_bias = 30.0f;
        }

        // 兜底：偏置仍未压住时收尾。正常情况下 eos 会在达到 cap 之前若干帧胜出，
        // 这里的 cap 只是防止极端文本跑成几十秒。
        if (target_frames > 0 && frame >= length_cap) {
            last_stop_reason_ = "length_cap";
            break;
        }

        // 采样前的偏置保持模块语义：温度 <= 0 时直接叠加，否则先按温度缩放，
        // 交由统一采样器除以温度后等价于原实现的“先除温度再加重”。
        if (eff_eos_bias != 0.0f) {
            logits[cfg.codec_eos_id] += (temperature > 0.0f) ? eff_eos_bias * temperature : eff_eos_bias;
        }
        if (frame < min_frames) {
            logits[cfg.codec_eos_id] = -INFINITY;
        }
        const int32_t next_token = sample_from_logits(logits.data(), cfg.codec_vocab_size,
                                                      temperature, top_k, rng_);
        
        if (next_token == cfg.codec_eos_id) {
            last_stop_reason_ = "eos";
            break;
        }

        frame_codes[0] = next_token;
        generated_cb0_tokens.insert(next_token);
        
#ifdef QWEN3_TTS_TIMING
        t0 = clk::now();
#endif
        std::vector<int32_t> codes_1_15;
        if (!predict_codes_autoregressive(last_hidden_.data(), frame_codes[0], codes_1_15, temperature, top_k)) {
            return false;
        }
#ifdef QWEN3_TTS_TIMING
        t1 = clk::now();
        timing.t_code_pred_ms += std::chrono::duration<double, std::milli>(t1 - t0).count();
#endif
        
        for (int cb = 1; cb < cfg.n_codebooks; ++cb) {
            frame_codes[cb] = codes_1_15[cb - 1];
        }
        
        for (int cb = 0; cb < cfg.n_codebooks; ++cb) {
            output.push_back(frame_codes[cb]);
        }

#ifdef QWEN3_TTS_TIMING
        timing.n_frames = frame + 1;
#endif

        if (frame + 1 >= max_len) {
            last_stop_reason_ = "max_tokens";
            break;
        }

        std::fill(step_embd.begin(), step_embd.end(), 0.0f);

#ifdef QWEN3_TTS_TIMING
        t0 = clk::now();
#endif
        if (!lookup_single_embedding_row(model_.codec_embd, frame_codes[0], embd_row.data())) {
            return false;
        }
        for (int32_t h = 0; h < cfg.hidden_size; ++h) {
            step_embd[h] = embd_row[h];
        }

        for (int cb = 1; cb < cfg.n_codebooks; ++cb) {
            int32_t code_token = frame_codes[cb];
            if (!lookup_single_embedding_row(model_.code_pred_embd[cb - 1], code_token, embd_row.data())) {
                return false;
            }
            for (int32_t h = 0; h < cfg.hidden_size; ++h) {
                step_embd[h] += embd_row[h];
            }
        }
#ifdef QWEN3_TTS_TIMING
        t1 = clk::now();
        timing.t_embed_lookup_ms += std::chrono::duration<double, std::milli>(t1 - t0).count();
#endif

        const float * trailing_row = (frame < trailing_len)
            ? trailing_text_hidden.data() + (size_t)frame * cfg.hidden_size
            : tts_pad_embed.data();
        for (int32_t h = 0; h < cfg.hidden_size; ++h) {
            step_embd[h] += trailing_row[h];
        }

#ifdef QWEN3_TTS_TIMING
        t0 = clk::now();
#endif
        if (!forward_step(step_embd.data(), n_past, logits)) {
            return false;
        }
#ifdef QWEN3_TTS_TIMING
        t1 = clk::now();
        timing.t_talker_forward_ms += std::chrono::duration<double, std::milli>(t1 - t0).count();
#endif
        
        n_past++;
    }
    
#ifdef QWEN3_TTS_TIMING
    timing.t_generate_total_ms = std::chrono::duration<double, std::milli>(clk::now() - t_gen_start).count();
    timing_ = nullptr;
    const auto & t = timing;
    int nf = t.n_frames;
    TTS_LOG( "\n=== Detailed Generation Timing (%d frames) ===\n", nf);
    TTS_LOG( "\n  Prefill:\n");
    TTS_LOG( "    Build graph:      %8.1f ms\n", t.t_prefill_build_ms);
    TTS_LOG( "    Forward total:    %8.1f ms\n", t.t_prefill_forward_ms);
    TTS_LOG( "      Graph build:    %8.1f ms\n", t.t_prefill_graph_build_ms);
    TTS_LOG( "      Graph alloc:    %8.1f ms\n", t.t_prefill_graph_alloc_ms);
    TTS_LOG( "      Compute:        %8.1f ms\n", t.t_prefill_compute_ms);
    TTS_LOG( "      Data I/O:       %8.1f ms\n", t.t_prefill_data_ms);
    TTS_LOG( "\n  Talker forward_step (total / per-frame):\n");
    TTS_LOG( "    Total:            %8.1f ms   (%.1f ms/frame)\n", t.t_talker_forward_ms, nf > 0 ? t.t_talker_forward_ms / nf : 0.0);
    TTS_LOG( "      Graph build:    %8.1f ms   (%.1f ms/frame)\n", t.t_talker_graph_build_ms, nf > 0 ? t.t_talker_graph_build_ms / nf : 0.0);
    TTS_LOG( "      Graph alloc:    %8.1f ms   (%.1f ms/frame)\n", t.t_talker_graph_alloc_ms, nf > 0 ? t.t_talker_graph_alloc_ms / nf : 0.0);
    TTS_LOG( "      Compute:        %8.1f ms   (%.1f ms/frame)\n", t.t_talker_compute_ms, nf > 0 ? t.t_talker_compute_ms / nf : 0.0);
    TTS_LOG( "      Data I/O:       %8.1f ms   (%.1f ms/frame)\n", t.t_talker_data_ms, nf > 0 ? t.t_talker_data_ms / nf : 0.0);
    TTS_LOG( "\n  Code predictor (total / per-frame):\n");
    TTS_LOG( "    Backend:          %s\n", use_coreml_code_predictor_ ? "CoreML (CPU+NE)" : "SN");
    if (use_coreml_code_predictor_ && !coreml_code_predictor_path_.empty()) {
        TTS_LOG( "    CoreML model:     %s\n", coreml_code_predictor_path_.c_str());
    }
    TTS_LOG( "    Total:            %8.1f ms   (%.1f ms/frame)\n", t.t_code_pred_ms, nf > 0 ? t.t_code_pred_ms / nf : 0.0);
    TTS_LOG( "      Init/KV/embed:  %8.1f ms   (%.1f ms/frame)\n", t.t_code_pred_init_ms, nf > 0 ? t.t_code_pred_init_ms / nf : 0.0);
    TTS_LOG( "      Prefill (2tok): %8.1f ms   (%.1f ms/frame)\n", t.t_code_pred_prefill_ms, nf > 0 ? t.t_code_pred_prefill_ms / nf : 0.0);
    TTS_LOG( "      Steps (14):     %8.1f ms   (%.1f ms/frame)\n", t.t_code_pred_steps_ms, nf > 0 ? t.t_code_pred_steps_ms / nf : 0.0);
    TTS_LOG( "      Graph build:    %8.1f ms   (%.1f ms/frame)\n", t.t_code_pred_graph_build_ms, nf > 0 ? t.t_code_pred_graph_build_ms / nf : 0.0);
    TTS_LOG( "      Graph alloc:    %8.1f ms   (%.1f ms/frame)\n", t.t_code_pred_graph_alloc_ms, nf > 0 ? t.t_code_pred_graph_alloc_ms / nf : 0.0);
    TTS_LOG( "      Compute:        %8.1f ms   (%.1f ms/frame)\n", t.t_code_pred_compute_ms, nf > 0 ? t.t_code_pred_compute_ms / nf : 0.0);
    TTS_LOG( "      Data I/O:       %8.1f ms   (%.1f ms/frame)\n", t.t_code_pred_data_ms, nf > 0 ? t.t_code_pred_data_ms / nf : 0.0);
    TTS_LOG( "      CoreML total:   %8.1f ms   (%.1f ms/frame)\n", t.t_code_pred_coreml_ms, nf > 0 ? t.t_code_pred_coreml_ms / nf : 0.0);
    TTS_LOG( "\n  Embed lookups:      %8.1f ms   (%.1f ms/frame)\n", t.t_embed_lookup_ms, nf > 0 ? t.t_embed_lookup_ms / nf : 0.0);
    double accounted = t.t_prefill_build_ms + t.t_prefill_forward_ms + t.t_talker_forward_ms + t.t_code_pred_ms + t.t_embed_lookup_ms;
    TTS_LOG( "  Other/overhead:     %8.1f ms\n", t.t_generate_total_ms - accounted);
    TTS_LOG( "  ─────────────────────────────────────────\n");
    TTS_LOG( "  Total generate:     %8.1f ms\n", t.t_generate_total_ms);
    if (nf > 0) {
        TTS_LOG( "  Throughput:         %8.1f ms/frame (%.1f frames/s)\n",
                t.t_generate_total_ms / nf, 1000.0 * nf / t.t_generate_total_ms);
    }
#endif

    return true;
}

bool TTSTransformer::forward(const int32_t * tokens, int32_t n_tokens, int32_t n_past,
                              std::vector<float> & output) {
    return forward_text(tokens, n_tokens, nullptr, n_past, output);
}

bool TTSTransformer::forward_with_audio(const int32_t * tokens, int32_t n_tokens,
                                         const float * audio_embd, int32_t n_audio,
                                         int32_t audio_start_pos, int32_t n_past,
                                         std::vector<float> & output) {
    (void)audio_embd;
    (void)n_audio;
    (void)audio_start_pos;
    return forward_text(tokens, n_tokens, nullptr, n_past, output);
}

bool TTSTransformer::generate_streaming(const int32_t * text_tokens, int32_t n_tokens,
                                         const float * speaker_embd, int32_t max_len,
                                         frame_callback_t frame_cb,
                                         int32_t language_id,
                                         float repetition_penalty,
                                         float temperature,
                                         int32_t top_k,
                                         const ExternalTextCondition * external_text) {
    if (!model_.ctx) {
        error_msg_ = "Model not loaded";
        return false;
    }
    if (!text_tokens) {
        error_msg_ = "text_tokens is null";
        return false;
    }
    if (n_tokens < 4) {
        error_msg_ = "Need at least 4 text tokens for generation";
        return false;
    }
    if (!validate_external_text(external_text, n_tokens - 8)) {
        return false;
    }
    if (max_len <= 0) {
        return true;
    }

    const auto & cfg = model_.config;

    std::vector<float> prefill_embd;
    std::vector<float> trailing_text_hidden;
    std::vector<float> tts_pad_embed;

    if (!build_prefill_graph(text_tokens, n_tokens, speaker_embd, language_id,
                             prefill_embd, trailing_text_hidden, tts_pad_embed,
                             nullptr, 0,
                             external_text != nullptr ? external_text->values : nullptr)) {
        return false;
    }

    const int32_t prefill_len = (int32_t)(prefill_embd.size() / cfg.hidden_size);
    const int32_t trailing_len = (int32_t)(trailing_text_hidden.size() / cfg.hidden_size);

    const int32_t required_ctx = prefill_len + max_len + 8;
    if (state_.cache.n_ctx < required_ctx || state_.cache.n_ctx > std::max<int32_t>(required_ctx * 2, 512)) {
        if (!init_kv_cache(required_ctx)) {
            return false;
        }
    }
    clear_kv_cache();

    std::vector<float> hidden_out;
    std::vector<float> logits;

    if (!forward_prefill(prefill_embd.data(), prefill_len, 0, hidden_out, &logits)) {
        return false;
    }

    last_stop_reason_.clear();
    int32_t n_past = prefill_len;
    std::vector<int32_t> frame_codes(cfg.n_codebooks);
    std::unordered_set<int32_t> generated_cb0_tokens;
    const int32_t suppress_start = cfg.codec_vocab_size - 1024;

    std::vector<float> step_embd(cfg.hidden_size, 0.0f);
    std::vector<float> embd_row(cfg.hidden_size);

    for (int frame = 0; frame < max_len; ++frame) {
        for (int32_t i = suppress_start; i < cfg.codec_vocab_size; ++i) {
            if (i != cfg.codec_eos_id) {
                logits[i] = -INFINITY;
            }
        }

        if (repetition_penalty != 1.0f) {
            for (int32_t tok : generated_cb0_tokens) {
                if (tok >= 0 && tok < cfg.codec_vocab_size) {
                    if (logits[tok] > 0.0f) {
                        logits[tok] /= repetition_penalty;
                    } else {
                        logits[tok] *= repetition_penalty;
                    }
                }
            }
        }

        const int32_t next_token = sample_from_logits(logits.data(), cfg.codec_vocab_size,
                                                      temperature, top_k, rng_);

        if (next_token == cfg.codec_eos_id) {
            last_stop_reason_ = "eos";
            break;
        }

        frame_codes[0] = next_token;
        generated_cb0_tokens.insert(next_token);

        std::vector<int32_t> codes_1_15;
        if (!predict_codes_autoregressive(last_hidden_.data(), frame_codes[0], codes_1_15, temperature, top_k)) {
            return false;
        }

        for (int cb = 1; cb < cfg.n_codebooks; ++cb) {
            frame_codes[cb] = codes_1_15[cb - 1];
        }

        if (!frame_cb(frame_codes.data(), frame)) {
            return false;
        }

        if (frame + 1 >= max_len) {
            last_stop_reason_ = "max_tokens";
            break;
        }

        std::fill(step_embd.begin(), step_embd.end(), 0.0f);

        if (!lookup_single_embedding_row(model_.codec_embd, frame_codes[0], embd_row.data())) {
            return false;
        }
        for (int32_t h = 0; h < cfg.hidden_size; ++h) {
            step_embd[h] = embd_row[h];
        }

        for (int cb = 1; cb < cfg.n_codebooks; ++cb) {
            int32_t code_token = frame_codes[cb];
            if (!lookup_single_embedding_row(model_.code_pred_embd[cb - 1], code_token, embd_row.data())) {
                return false;
            }
            for (int32_t h = 0; h < cfg.hidden_size; ++h) {
                step_embd[h] += embd_row[h];
            }
        }

        const float * trailing_row = (frame < trailing_len)
            ? trailing_text_hidden.data() + (size_t)frame * cfg.hidden_size
            : tts_pad_embed.data();
        for (int32_t h = 0; h < cfg.hidden_size; ++h) {
            step_embd[h] += trailing_row[h];
        }

        if (!forward_step(step_embd.data(), n_past, logits)) {
            return false;
        }

        n_past++;
    }

    return true;
}

void free_transformer_model(tts_transformer_model & model) {
    if (model.buffer) {
        sn_backend_buffer_free(model.buffer);
        model.buffer = nullptr;
    }
    if (model.ctx) {
        sn_free(model.ctx);
        model.ctx = nullptr;
    }
    model.tensors.clear();
    model.layers.clear();
    model.code_pred_layers.clear();
    model.code_pred_embd.clear();
    model.code_pred_head.clear();
}

void free_tts_kv_cache(tts_kv_cache & cache) {
    if (cache.buffer) {
        sn_backend_buffer_free(cache.buffer);
        cache.buffer = nullptr;
    }
    if (cache.ctx) {
        sn_free(cache.ctx);
        cache.ctx = nullptr;
    }
    cache.k_cache.clear();
    cache.v_cache.clear();
    cache.n_ctx = 0;
    cache.n_used = 0;
}

} // namespace qwen3_tts
