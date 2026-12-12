#include "audio_tokenizer_encoder.h"
#include "backend.h"
#include "selenode_cpu.h"
#include "qwen3_tts_log.h"
#include "foundation/gguf_file.h"

#include <cmath>
#include <cstring>
#include <algorithm>
#include <numeric>

#define QWEN3_TTS_MAX_NODES 16384

namespace qwen3_tts {

// Mel filterbank computation using librosa slaney normalization
// This matches librosa.filters.mel with norm='slaney'
static void compute_mel_filterbank_slaney(float * filterbank, int n_mels, int n_fft,  int sample_rate, float f_min, float f_max) {
    // Slaney-style mel scale (used by librosa default)
    auto hz_to_mel_slaney = [](float hz) -> float {
        // Linear below 1000 Hz, logarithmic above
        const float f_sp = 200.0f / 3.0f;  // 66.67 Hz
        const float min_log_hz = 1000.0f;
        const float min_log_mel = (min_log_hz - 0.0f) / f_sp;  // 15
        const float logstep = logf(6.4f) / 27.0f;  // log(6400/1000) / 27
        
        if (hz < min_log_hz) {
            return (hz - 0.0f) / f_sp;
        } else {
            return min_log_mel + logf(hz / min_log_hz) / logstep;
        }
    };
    
    auto mel_to_hz_slaney = [](float mel) -> float {
        const float f_sp = 200.0f / 3.0f;
        const float min_log_hz = 1000.0f;
        const float min_log_mel = (min_log_hz - 0.0f) / f_sp;
        const float logstep = logf(6.4f) / 27.0f;
        
        if (mel < min_log_mel) {
            return 0.0f + f_sp * mel;
        } else {
            return min_log_hz * expf(logstep * (mel - min_log_mel));
        }
    };
    
    float mel_min = hz_to_mel_slaney(f_min);
    float mel_max = hz_to_mel_slaney(f_max);
    
    int n_fft_bins = n_fft / 2 + 1;
    
    // Compute mel center frequencies
    std::vector<float> mel_points(n_mels + 2);
    for (int i = 0; i < n_mels + 2; ++i) {
        mel_points[i] = mel_min + (mel_max - mel_min) * i / (n_mels + 1);
    }
    
    // Convert to Hz and then to FFT bin indices
    std::vector<float> hz_points(n_mels + 2);
    std::vector<float> fft_freqs(n_fft_bins);
    
    for (int i = 0; i < n_mels + 2; ++i) {
        hz_points[i] = mel_to_hz_slaney(mel_points[i]);
    }
    
    for (int i = 0; i < n_fft_bins; ++i) {
        fft_freqs[i] = (float)i * sample_rate / n_fft;
    }
    
    memset(filterbank, 0, n_mels * n_fft_bins * sizeof(float));
    
    // Create triangular filters with slaney normalization
    for (int m = 0; m < n_mels; ++m) {
        float f_left = hz_points[m];
        float f_center = hz_points[m + 1];
        float f_right = hz_points[m + 2];
        
        // Slaney normalization: divide by bandwidth (area normalization)
        float enorm = 2.0f / (f_right - f_left);
        
        for (int k = 0; k < n_fft_bins; ++k) {
            float freq = fft_freqs[k];
            
            if (freq >= f_left && freq <= f_center) {
                if (f_center > f_left) {
                    filterbank[m * n_fft_bins + k] = enorm * (freq - f_left) / (f_center - f_left);
                }
            } else if (freq > f_center && freq <= f_right) {
                if (f_right > f_center) {
                    filterbank[m * n_fft_bins + k] = enorm * (f_right - freq) / (f_right - f_center);
                }
            }
        }
    }
}

static void compute_dft(const float * input, float * real, float * imag, int n) {
    for (int k = 0; k < n; ++k) {
        real[k] = 0.0f;
        imag[k] = 0.0f;
        for (int t = 0; t < n; ++t) {
            float angle = -2.0f * M_PI * k * t / n;
            real[k] += input[t] * cosf(angle);
            imag[k] += input[t] * sinf(angle);
        }
    }
}

// Periodic Hann window (matches torch.hann_window with periodic=True, which is default)
static void compute_hann_window(float * window, int n) {
    for (int i = 0; i < n; ++i) {
        window[i] = 0.5f * (1.0f - cosf(2.0f * M_PI * i / n));
    }
}

// Compute centered window for STFT (PyTorch centers win_length window in n_fft frame)
static void compute_centered_window(float * window, int n_fft, int win_length) {
    // Zero-initialize
    memset(window, 0, n_fft * sizeof(float));
    
    // Compute Hann window of win_length
    int offset = (n_fft - win_length) / 2;
    for (int i = 0; i < win_length; ++i) {
        window[offset + i] = 0.5f * (1.0f - cosf(2.0f * M_PI * i / win_length));
    }
}

AudioTokenizerEncoder::AudioTokenizerEncoder() = default;

namespace {

int64_t gguf_nelements(const selenode::GgufFile::TensorInfo & info) {
    int64_t n = 1;
    for (int i = 0; i < info.n_dims; ++i) {
        n *= info.ne[i];
    }
    return n;
}

// 说话人编码器的卷积权重必须按 F16 装载：sn_conv_1d 的 im2col 只接受 F16 src0，
// 量化权重交给它会在嵌入提取时直接崩溃（Q4_K 的行长 640 / 192 还不是 256 的倍数）。
// 这里把文件里的量化 / 其它精度权重反量化成 F32 再降到目标类型。
bool load_spk_tensor(const selenode::GgufFile & gf,
                     const selenode::GgufFile::TensorInfo & info,
                     struct sn_tensor * dst,
                     std::vector<uint8_t> & scratch,
                     std::string * error) {
    const void * src = gf.tensor_data(info);
    if (src == nullptr) {
        scratch.resize(info.size);
        if (!gf.read_tensor_range(info, 0, info.size, scratch.data())) {
            *error = "Failed to read tensor: " + info.name;
            return false;
        }
        src = scratch.data();
    }

    if (dst->type == info.type) {
        sn_backend_tensor_set(dst, src, 0, info.size);
        return true;
    }

    const int64_t n = sn_nelements(dst);
    if (n != gguf_nelements(info)) {
        *error = "Tensor shape mismatch: " + info.name;
        return false;
    }

    std::vector<float> f32((size_t) n);
    if (info.type == SN_TYPE_F32) {
        std::memcpy(f32.data(), src, (size_t) n * sizeof(float));
    } else if (info.type == SN_TYPE_BF16) {
        sn_bf16_to_fp32_row((const sn_bf16_t *) src, f32.data(), n);
    } else {
        const struct sn_type_traits * traits = sn_get_type_traits(info.type);
        if (!traits || !traits->to_float) {
            *error = std::string("Unsupported tensor quantization: ") + info.name +
                     " (" + sn_type_name(info.type) + ")";
            return false;
        }
        traits->to_float(src, f32.data(), n);
    }

    if (dst->type == SN_TYPE_F16) {
        std::vector<sn_fp16_t> f16((size_t) n);
        sn_fp32_to_fp16_row(f32.data(), f16.data(), n);
        sn_backend_tensor_set(dst, f16.data(), 0, (size_t) n * sizeof(sn_fp16_t));
        return true;
    }
    if (dst->type == SN_TYPE_F32) {
        sn_backend_tensor_set(dst, f32.data(), 0, (size_t) n * sizeof(float));
        return true;
    }

    *error = std::string("Unsupported target tensor type: ") + info.name +
             " (" + sn_type_name(dst->type) + ")";
    return false;
}

} // namespace

AudioTokenizerEncoder::~AudioTokenizerEncoder() {
    free_speaker_encoder_model(model_);
    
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
}

bool AudioTokenizerEncoder::load_model(const std::string & model_path) {
    // 上一次装载失败会在 model_ 里留下半套张量/缓冲；重装前先释放，避免每次重试都泄漏。
    free_speaker_encoder_model(model_);

    auto gf = selenode::GgufFile::open(model_path, &error_msg_);
    if (!gf) {
        return false;
    }
    
    model_.config.sample_rate = (int32_t)gf->kv_u32("qwen3-tts.speaker_encoder.sample_rate", 24000);
    model_.config.embedding_dim = (int32_t)gf->kv_u32("qwen3-tts.speaker_encoder.embedding_length", 1024);
    
    int spk_tensor_count = 0;
    for (const auto & info : gf->tensors()) {
        if (strncmp(info.name.c_str(), "spk_enc.", 8) == 0) {
            spk_tensor_count++;
        }
    }
    
    if (spk_tensor_count == 0) {
        error_msg_ = "No speaker encoder tensors found in model";
        return false;
    }
    
    size_t ctx_size = sn_tensor_overhead() * spk_tensor_count;
    struct sn_init_params params = {
        /*.mem_size   =*/ ctx_size,
        /*.mem_buffer =*/ nullptr,
        /*.no_alloc   =*/ true,
    };
    
    model_.ctx = sn_init(params);
    if (!model_.ctx) {
        error_msg_ = "Failed to initialize SN context";
        return false;
    }
    
    for (const auto & info : gf->tensors()) {
        const char * name = info.name.c_str();
        if (strncmp(name, "spk_enc.", 8) != 0) {
            continue;
        }

        // spk_enc 里所有 .weight 都是卷积权重，统一按 F16 创建（量化/F32 文件在装载时转换）；
        // bias 供 F32 卷积输出做广播加，保持文件类型。
        const bool is_conv_weight = strlen(name) > 7 &&
                                    strcmp(name + strlen(name) - 7, ".weight") == 0;
        const enum sn_type dst_type = is_conv_weight ? SN_TYPE_F16 : info.type;
        struct sn_tensor * tensor = sn_new_tensor(model_.ctx, dst_type, info.n_dims, info.ne);
        sn_set_name(tensor, name);
        
        model_.tensors[name] = tensor;
        
        std::string sname(name);
        
        if (sname == "spk_enc.conv0.weight") model_.conv0_w = tensor;
        else if (sname == "spk_enc.conv0.bias") model_.conv0_b = tensor;
        else if (sname == "spk_enc.mfa.weight") model_.mfa_w = tensor;
        else if (sname == "spk_enc.mfa.bias") model_.mfa_b = tensor;
        else if (sname == "spk_enc.asp.conv.weight") model_.asp_conv_w = tensor;
        else if (sname == "spk_enc.asp.conv.bias") model_.asp_conv_b = tensor;
        else if (sname == "spk_enc.asp.tdnn.weight") model_.asp_tdnn_w = tensor;
        else if (sname == "spk_enc.asp.tdnn.bias") model_.asp_tdnn_b = tensor;
        else if (sname == "spk_enc.fc.weight") model_.fc_w = tensor;
        else if (sname == "spk_enc.fc.bias") model_.fc_b = tensor;
        else {
            int blk_idx, res_idx;
            char suffix[64];
            
            if (sscanf(name, "spk_enc.blk.%d.tdnn1.%s", &blk_idx, suffix) == 2) {
                if (blk_idx >= 1 && blk_idx <= 3) {
                    if (strcmp(suffix, "weight") == 0) model_.blocks[blk_idx-1].tdnn1_w = tensor;
                    else if (strcmp(suffix, "bias") == 0) model_.blocks[blk_idx-1].tdnn1_b = tensor;
                }
            }
            else if (sscanf(name, "spk_enc.blk.%d.tdnn2.%s", &blk_idx, suffix) == 2) {
                if (blk_idx >= 1 && blk_idx <= 3) {
                    if (strcmp(suffix, "weight") == 0) model_.blocks[blk_idx-1].tdnn2_w = tensor;
                    else if (strcmp(suffix, "bias") == 0) model_.blocks[blk_idx-1].tdnn2_b = tensor;
                }
            }
            else if (sscanf(name, "spk_enc.blk.%d.res2net.%d.%s", &blk_idx, &res_idx, suffix) == 3) {
                if (blk_idx >= 1 && blk_idx <= 3 && res_idx >= 0 && res_idx < 7) {
                    if (strcmp(suffix, "weight") == 0) model_.blocks[blk_idx-1].res2net_w[res_idx] = tensor;
                    else if (strcmp(suffix, "bias") == 0) model_.blocks[blk_idx-1].res2net_b[res_idx] = tensor;
                }
            }
            else if (sscanf(name, "spk_enc.blk.%d.se.conv1.%s", &blk_idx, suffix) == 2) {
                if (blk_idx >= 1 && blk_idx <= 3) {
                    if (strcmp(suffix, "weight") == 0) model_.blocks[blk_idx-1].se_conv1_w = tensor;
                    else if (strcmp(suffix, "bias") == 0) model_.blocks[blk_idx-1].se_conv1_b = tensor;
                }
            }
            else if (sscanf(name, "spk_enc.blk.%d.se.conv2.%s", &blk_idx, suffix) == 2) {
                if (blk_idx >= 1 && blk_idx <= 3) {
                    if (strcmp(suffix, "weight") == 0) model_.blocks[blk_idx-1].se_conv2_w = tensor;
                    else if (strcmp(suffix, "bias") == 0) model_.blocks[blk_idx-1].se_conv2_b = tensor;
                }
            }
        }
    }
    
    sn_backend_t load_backend = sn_backend_init_by_type(SN_BACKEND_DEVICE_TYPE_CPU, nullptr);
    if (!load_backend) {
        error_msg_ = "Failed to initialize CPU backend for tensor loader";
        return false;
    }
    model_.buffer = sn_backend_alloc_ctx_tensors(model_.ctx, load_backend);
    if (!model_.buffer) {
        sn_backend_free(load_backend);
        error_msg_ = "Failed to allocate tensor buffer";
        return false;
    }
    std::vector<uint8_t> scratch;
    bool loaded = true;
    for (const auto & info : gf->tensors()) {
        if (strncmp(info.name.c_str(), "spk_enc.", 8) != 0) {
            continue;
        }
        struct sn_tensor * dst = sn_get_tensor(model_.ctx, info.name.c_str());
        if (!dst) {
            continue;
        }
        if (!load_spk_tensor(*gf, info, dst, scratch, &error_msg_)) {
            loaded = false;
            break;
        }
    }
    if (loaded) {
        // 缺任何一个必需的卷积权重都会在后面构图时空指针解引用，这里提前拒绝。
        const char * missing = nullptr;
        if (!model_.conv0_w) missing = "spk_enc.conv0.weight";
        else if (!model_.mfa_w) missing = "spk_enc.mfa.weight";
        else if (!model_.asp_conv_w) missing = "spk_enc.asp.conv.weight";
        else if (!model_.asp_tdnn_w) missing = "spk_enc.asp.tdnn.weight";
        else if (!model_.fc_w) missing = "spk_enc.fc.weight";
        else {
            for (int b = 0; b < 3 && !missing; ++b) {
                if (!model_.blocks[b].tdnn1_w) missing = "spk_enc.blk.*.tdnn1.weight";
                else if (!model_.blocks[b].tdnn2_w) missing = "spk_enc.blk.*.tdnn2.weight";
                else if (!model_.blocks[b].se_conv1_w) missing = "spk_enc.blk.*.se.conv1.weight";
                else if (!model_.blocks[b].se_conv2_w) missing = "spk_enc.blk.*.se.conv2.weight";
            }
        }
        if (missing) {
            error_msg_ = std::string("Speaker encoder is incomplete, missing ") + missing;
            loaded = false;
        }
    }
    sn_backend_free(load_backend);
    if (!loaded) {
        return false;
    }
    
    state_.backend = init_preferred_backend("AudioTokenizerEncoder", &error_msg_);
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
            error_msg_ = "Failed to initialize CPU fallback backend for AudioTokenizerEncoder";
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
    
    return true;
}

bool AudioTokenizerEncoder::compute_mel_spectrogram(const float * samples, int32_t n_samples,
                                                     std::vector<float> & mel, int32_t & n_frames) {
    const auto & cfg = model_.config;
    
    // Match PyTorch STFT padding: (n_fft - hop_size) // 2 on each side with reflect
    int padding = (cfg.n_fft - cfg.hop_length) / 2;
    int padded_length = n_samples + 2 * padding;
    
    // Create padded signal with reflect padding
    std::vector<float> padded(padded_length);
    for (int i = 0; i < padded_length; ++i) {
        int src_idx;
        if (i < padding) {
            // Reflect left: padding-1, padding-2, ..., 0 -> samples[padding-i], samples[padding-1-i], ...
            src_idx = padding - i;
        } else if (i >= padding + n_samples) {
            // Reflect right
            src_idx = 2 * n_samples - (i - padding) - 2;
        } else {
            src_idx = i - padding;
        }
        // Clamp to valid range
        src_idx = std::max(0, std::min(n_samples - 1, src_idx));
        padded[i] = samples[src_idx];
    }
    
    // With center=False, frames start at 0 and step by hop_length
    n_frames = (padded_length - cfg.n_fft) / cfg.hop_length + 1;
    // 反射填充最多向两侧各要 4 帧（block3 的 dilation=4），少于 3 帧既做不了
    // 反射也拿不到任何音色信息，直接按非法参考音频拒绝，不带着退化图往下算。
    if (n_frames < 3) {
        error_msg_ = "Reference audio too short for speaker embedding";
        return false;
    }
    
    int n_fft_bins = cfg.n_fft / 2 + 1;
    
    std::vector<float> filterbank(cfg.n_mels * n_fft_bins);
    compute_mel_filterbank_slaney(filterbank.data(), cfg.n_mels, cfg.n_fft, 
                                   cfg.sample_rate, cfg.f_min, cfg.f_max);
    
    // PyTorch STFT with win_length < n_fft centers the window in the n_fft frame
    // This is critical for matching PyTorch's output
    std::vector<float> window(cfg.n_fft);
    compute_centered_window(window.data(), cfg.n_fft, cfg.win_length);
    
    // Output: [batch, n_mels, n_frames] but we store as [n_mels, n_frames] row-major
    // which means mel[m * n_frames + f] = value at mel bin m, frame f
    mel.resize(cfg.n_mels * n_frames);
    
    std::vector<float> frame(cfg.n_fft, 0.0f);
    std::vector<float> fft_real(cfg.n_fft);
    std::vector<float> fft_imag(cfg.n_fft);
    std::vector<float> magnitude(n_fft_bins);
    
    for (int32_t f = 0; f < n_frames; ++f) {
        int start = f * cfg.hop_length;
        
        // Apply centered window to n_fft samples
        for (int i = 0; i < cfg.n_fft; ++i) {
            frame[i] = padded[start + i] * window[i];
        }
        
        compute_dft(frame.data(), fft_real.data(), fft_imag.data(), cfg.n_fft);
        
        // Compute magnitude (not power) - matches torch.stft with return_complex=True then abs()
        // spec = torch.sqrt(torch.view_as_real(spec).pow(2).sum(-1) + 1e-9)
        for (int k = 0; k < n_fft_bins; ++k) {
            magnitude[k] = sqrtf(fft_real[k] * fft_real[k] + fft_imag[k] * fft_imag[k] + 1e-9f);
        }
        
        // Apply mel filterbank and log compression
        // mel_spec = torch.matmul(mel_basis, spec)
        // mel_spec = dynamic_range_compression_torch(mel_spec)  # log(clamp(x, min=1e-5) * 1)
        for (int m = 0; m < cfg.n_mels; ++m) {
            float sum = 0.0f;
            for (int k = 0; k < n_fft_bins; ++k) {
                sum += filterbank[m * n_fft_bins + k] * magnitude[k];
            }
            // dynamic_range_compression: log(clamp(x, min=1e-5))
            mel[m * n_frames + f] = logf(std::max(sum, 1e-5f));
        }
    }
    
    return true;
}

static struct sn_tensor * apply_reflect_pad_1d(struct sn_context * ctx,
                                                  struct sn_tensor * x,
                                                  int pad) {
    if (pad == 0) {
        return x;
    }
    
    int64_t T = x->ne[0];
    int64_t C = x->ne[1];
    int64_t B = x->ne[2];
    
    struct sn_tensor * left_slices[16];
    struct sn_tensor * right_slices[16];
    
    for (int i = 0; i < pad && i < 16; ++i) {
        // 反射索引必须落在 [0, T-1]：短音频（帧数少于 pad 跨度）时
        // pad-i / T-2-i 会越界成负数偏移，view 指向缓冲区之前，GPU 上直接崩。
        int64_t left_src_idx = pad - i;
        if (left_src_idx > T - 1) left_src_idx = T - 1;
        if (left_src_idx < 0) left_src_idx = 0;
        left_slices[i] = sn_view_3d(ctx, x, 1, C, B,
                                       x->nb[1], x->nb[2],
                                       left_src_idx * x->nb[0]);
        left_slices[i] = sn_cont(ctx, left_slices[i]);
        
        int64_t right_src_idx = T - 2 - i;
        if (right_src_idx < 0) right_src_idx = 0;
        if (right_src_idx > T - 1) right_src_idx = T - 1;
        right_slices[i] = sn_view_3d(ctx, x, 1, C, B,
                                        x->nb[1], x->nb[2],
                                        right_src_idx * x->nb[0]);
        right_slices[i] = sn_cont(ctx, right_slices[i]);
    }
    
    struct sn_tensor * left_pad = left_slices[0];
    for (int i = 1; i < pad && i < 16; ++i) {
        left_pad = sn_concat(ctx, left_pad, left_slices[i], 0);
    }
    
    struct sn_tensor * right_pad = right_slices[0];
    for (int i = 1; i < pad && i < 16; ++i) {
        right_pad = sn_concat(ctx, right_pad, right_slices[i], 0);
    }
    
    struct sn_tensor * padded = sn_concat(ctx, left_pad, x, 0);
    padded = sn_concat(ctx, padded, right_pad, 0);
    
    return padded;
}

static struct sn_tensor * apply_conv1d(struct sn_context * ctx,
                                          struct sn_tensor * w,
                                          struct sn_tensor * b,
                                          struct sn_tensor * x,
                                          int stride, int pad, int dilation,
                                          const char * debug_name = nullptr,
                                          bool use_reflect_pad = true) {
    struct sn_tensor * input = x;
    int actual_pad = pad;
    
    if (use_reflect_pad && pad > 0) {
        input = apply_reflect_pad_1d(ctx, x, pad);
        actual_pad = 0;
    }
    
    struct sn_tensor * y = sn_conv_1d(ctx, w, input, stride, actual_pad, dilation);
    if (debug_name) {
        char name[64];
        snprintf(name, sizeof(name), "%s_conv", debug_name);
        sn_set_name(y, name);
    }
    if (b) {
        int64_t oc = y->ne[1];
        y = sn_add(ctx, y, sn_reshape_3d(ctx, b, 1, oc, 1));
    }
    return y;
}

struct sn_cgraph * AudioTokenizerEncoder::build_graph(int32_t n_frames) {
    const auto & cfg = model_.config;
    const int hidden_dim = cfg.hidden_dim;  // 512
    const int scale = cfg.res2net_scale;    // 8
    const int branch_dim = hidden_dim / scale;  // 64
    
    struct sn_init_params params = {
        /*.mem_size   =*/ state_.compute_meta.size(),
        /*.mem_buffer =*/ state_.compute_meta.data(),
        /*.no_alloc   =*/ true,
    };
    
    struct sn_context * ctx0 = sn_init(params);
    struct sn_cgraph * gf = sn_new_graph_custom(ctx0, QWEN3_TTS_MAX_NODES, false);
    
     // Input: mel spectrogram [n_mels, n_frames] - stored as [n_mels, n_frames] row-major
     // SN uses column-major, so this is [n_frames, n_mels] in SN notation
     struct sn_tensor * mel = sn_new_tensor_2d(ctx0, SN_TYPE_F32, n_frames, cfg.n_mels);
     sn_set_name(mel, "mel");
     sn_set_input(mel);
     
     // PyTorch: hidden_states = hidden_states.transpose(1, 2)  # [B, T, C] -> [B, C, T]
     // Our mel is [n_frames, n_mels] in SN = [n_mels, n_frames] row-major
     // For conv1d, we need [T, C, B] in SN = [B, C, T] row-major
     // So reshape to [n_frames, n_mels, 1]
     struct sn_tensor * cur = sn_reshape_3d(ctx0, mel, n_frames, cfg.n_mels, 1);
     sn_set_name(cur, "mel_3d");
     
     struct sn_tensor * mel_padded = apply_reflect_pad_1d(ctx0, cur, 2);
     sn_set_name(mel_padded, "mel_padded");
    
     cur = sn_conv_1d(ctx0, model_.conv0_w, mel_padded, 1, 0, 1);
     sn_set_name(cur, "conv0_conv");

     if (model_.conv0_b) {
         int64_t oc = cur->ne[1];
         cur = sn_add(ctx0, cur, sn_reshape_3d(ctx0, model_.conv0_b, 1, oc, 1));
     }
     sn_set_name(cur, "conv0_pre_relu");
     cur = sn_relu(ctx0, cur);
     sn_set_name(cur, "conv0_out");
    
    int64_t seq_len = cur->ne[0];
    
    // Store block outputs for MFA (including block 0)
    struct sn_tensor * block_outputs[4];
    block_outputs[0] = cur;  // Initial TDNN output
    
    // Blocks 1-3: SE-Res2Net blocks
    // Dilations: block1=2, block2=3, block3=4
    int dilations[3] = {2, 3, 4};
    
    for (int blk = 0; blk < 3; ++blk) {
        const auto & block = model_.blocks[blk];
        int dilation = dilations[blk];
        
        struct sn_tensor * residual = cur;
        
         cur = apply_conv1d(ctx0, block.tdnn1_w, block.tdnn1_b, cur, 1, 0, 1);
         cur = sn_relu(ctx0, cur);
         if (blk == 0) {
             sn_set_name(cur, "blk1_tdnn1");
         }
        
        // Res2Net: Split into 8 branches of 64 channels each
        // cur shape: [seq_len, 512, 1]
        // Branch 0: identity (no conv)
        // Branch i (1-7): conv(hidden_part + previous_output) for i >= 2, conv(hidden_part) for i == 1
        
        // Split channels: view as [seq_len, 64, 8] then split
        struct sn_tensor * branches[8];
        
        // Extract each branch using view operations
        // cur is [seq_len, 512, 1], we want to split dim 1 into 8 parts of 64
        for (int b = 0; b < scale; ++b) {
            // View into the b-th chunk of 64 channels
            // cur shape: [seq_len, 512, 1], we want [seq_len, 64, 1] starting at channel b*64
            // nb1 = stride for dim 1 = cur->nb[1] (bytes to move from one channel to next)
            // nb2 = stride for dim 2 = cur->nb[2] (bytes to move from one batch to next)
            // offset = b * 64 * cur->nb[1] (skip b*64 channels)
            branches[b] = sn_view_3d(ctx0, cur, 
                                        seq_len, branch_dim, 1,
                                        cur->nb[1], cur->nb[2], 
                                        b * branch_dim * cur->nb[1]);
            branches[b] = sn_cont(ctx0, branches[b]);
        }
        
        // Process branches according to Res2Net logic
        struct sn_tensor * outputs[8];
        outputs[0] = branches[0];  // Branch 0: identity
        
        for (int b = 1; b < scale; ++b) {
            struct sn_tensor * input;
            if (b == 1) {
                input = branches[b];
            } else {
                // Add previous output to current branch
                input = sn_add(ctx0, branches[b], outputs[b - 1]);
            }
            
            // Apply conv with dilation (kernel=3)
            // Padding for kernel=3, dilation=d: pad = d * (3-1) / 2 = d
            if (block.res2net_w[b - 1]) {
                outputs[b] = apply_conv1d(ctx0, block.res2net_w[b - 1], block.res2net_b[b - 1], 
                                          input, 1, dilation, dilation);
                outputs[b] = sn_relu(ctx0, outputs[b]);
            } else {
                outputs[b] = input;  // Fallback if weight missing
            }
        }
        
         cur = outputs[0];
         for (int b = 1; b < scale; ++b) {
             cur = sn_concat(ctx0, cur, outputs[b], 1);
         }
         if (blk == 0) {
             sn_set_name(cur, "blk1_res2net");
             for (int b = 0; b < scale; ++b) {
                 char name[32];
                 snprintf(name, sizeof(name), "blk1_branch%d", b);
                 sn_set_name(outputs[b], name);
             }
         }
        
         cur = apply_conv1d(ctx0, block.tdnn2_w, block.tdnn2_b, cur, 1, 0, 1);
         cur = sn_relu(ctx0, cur);
         if (blk == 0) {
             sn_set_name(cur, "blk1_tdnn2");
         }
         
         // SE (Squeeze-Excitation)
         // Global average pooling over time: mean(dim=2, keepdim=True)
         struct sn_tensor * se = sn_pool_1d(ctx0, cur, SN_OP_POOL_AVG, seq_len, seq_len, 0);
         se = sn_reshape_3d(ctx0, se, 1, hidden_dim, 1);
         
         // SE conv1: 512 -> 128 with ReLU
         se = apply_conv1d(ctx0, block.se_conv1_w, block.se_conv1_b, se, 1, 0, 1);
         se = sn_relu(ctx0, se);
         
         // SE conv2: 128 -> 512 with Sigmoid
         se = apply_conv1d(ctx0, block.se_conv2_w, block.se_conv2_b, se, 1, 0, 1);
         se = sn_sigmoid(ctx0, se);
         
         cur = sn_mul(ctx0, cur, se);
         if (blk == 0) {
             sn_set_name(cur, "blk1_se");
         }

         cur = sn_add(ctx0, cur, residual);
        
        char block_name[32];
        snprintf(block_name, sizeof(block_name), "block_%d", blk + 1);
        sn_set_name(cur, block_name);
        
        block_outputs[blk + 1] = cur;
    }
    
     // MFA: Concatenate block outputs [1:] (blocks 1, 2, 3 = indices 1, 2, 3)
     // hidden_states = torch.cat(hidden_states_list[1:], dim=1)
     // Each block output is [seq_len, 512, 1]
     // Concatenated: [seq_len, 1536, 1]
     struct sn_tensor * mfa_input = sn_concat(ctx0, block_outputs[1], block_outputs[2], 1);
     mfa_input = sn_concat(ctx0, mfa_input, block_outputs[3], 1);
     sn_set_name(mfa_input, "mfa_input");
     
     // MFA conv: 1536 -> 1536 with ReLU
     cur = apply_conv1d(ctx0, model_.mfa_w, model_.mfa_b, mfa_input, 1, 0, 1);
     cur = sn_relu(ctx0, cur);
     sn_set_name(cur, "mfa_out");
    
    // ASP (Attentive Statistics Pooling)
    // cur shape: [seq_len, 1536, 1]
    
    // Step 1: Compute global mean and std over time
    // mean = hidden_states.mean(dim=2, keepdim=True)  # [1, 1536, 1]
    struct sn_tensor * global_mean = sn_pool_1d(ctx0, cur, SN_OP_POOL_AVG, seq_len, seq_len, 0);
    global_mean = sn_reshape_3d(ctx0, global_mean, 1, 1536, 1);
    
    // std = sqrt(E[x^2] - E[x]^2)
    struct sn_tensor * sq = sn_sqr(ctx0, cur);
    struct sn_tensor * mean_sq = sn_pool_1d(ctx0, sq, SN_OP_POOL_AVG, seq_len, seq_len, 0);
    mean_sq = sn_reshape_3d(ctx0, mean_sq, 1, 1536, 1);
    struct sn_tensor * var = sn_sub(ctx0, mean_sq, sn_sqr(ctx0, global_mean));
    var = sn_clamp(ctx0, var, 1e-12f, 1e10f);
    struct sn_tensor * global_std = sn_sqrt(ctx0, var);
    
    // Step 2: Expand mean and std to full sequence length and concatenate with hidden_states
    // mean = mean.repeat(1, 1, seq_length)  # [1, 1536, seq_len]
    // std = std.repeat(1, 1, seq_length)    # [1, 1536, seq_len]
    // attention = torch.cat([hidden_states, mean, std], dim=1)  # [1, 4608, seq_len]
    struct sn_tensor * mean_expanded = sn_repeat(ctx0, global_mean, 
                                                      sn_new_tensor_3d(ctx0, SN_TYPE_F32, seq_len, 1536, 1));
    struct sn_tensor * std_expanded = sn_repeat(ctx0, global_std,
                                                     sn_new_tensor_3d(ctx0, SN_TYPE_F32, seq_len, 1536, 1));
    
    struct sn_tensor * attention = sn_concat(ctx0, cur, mean_expanded, 1);
    attention = sn_concat(ctx0, attention, std_expanded, 1);
    // attention shape: [seq_len, 4608, 1]
    
     // Step 3: TDNN (4608 -> 128) with ReLU, then Tanh
     // self.tdnn = TimeDelayNetBlock(channels * 3, attention_channels, 1, 1)  # has ReLU
     // attention = self.conv(self.tanh(self.tdnn(attention)))
     attention = apply_conv1d(ctx0, model_.asp_tdnn_w, model_.asp_tdnn_b, attention, 1, 0, 1);
     attention = sn_relu(ctx0, attention);  // TDNN has ReLU
     sn_set_name(attention, "asp_tdnn");
     attention = sn_tanh(ctx0, attention);  // Then tanh is applied
     
     // Step 4: Conv (128 -> 1536) for attention weights
     // self.conv = nn.Conv1d(attention_channels, channels, kernel_size=1)
     attention = apply_conv1d(ctx0, model_.asp_conv_w, model_.asp_conv_b, attention, 1, 0, 1);
     sn_set_name(attention, "asp_conv");
     // attention shape: [seq_len, 1536, 1]
     
     // Step 5: Softmax over time dimension
     attention = sn_soft_max(ctx0, attention);
     sn_set_name(attention, "asp_softmax");
    
    // Step 6: Compute weighted mean and std
    // mean, std = self._compute_statistics(hidden_states, attention)
    // mean = (attention * hidden_states).sum(dim=2)
    struct sn_tensor * weighted = sn_mul(ctx0, attention, cur);
    struct sn_tensor * weighted_mean = sn_pool_1d(ctx0, weighted, SN_OP_POOL_AVG, seq_len, seq_len, 0);
    weighted_mean = sn_scale(ctx0, weighted_mean, (float)seq_len);  // Convert avg to sum
    weighted_mean = sn_reshape_3d(ctx0, weighted_mean, 1, 1536, 1);
    
    // std = sqrt((attention * (hidden_states - mean)^2).sum(dim=2).clamp(eps))
    struct sn_tensor * mean_for_std = sn_repeat(ctx0, weighted_mean,
                                                     sn_new_tensor_3d(ctx0, SN_TYPE_F32, seq_len, 1536, 1));
    struct sn_tensor * diff = sn_sub(ctx0, cur, mean_for_std);
    struct sn_tensor * diff_sq = sn_sqr(ctx0, diff);
    struct sn_tensor * weighted_var = sn_mul(ctx0, attention, diff_sq);
    struct sn_tensor * var_sum = sn_pool_1d(ctx0, weighted_var, SN_OP_POOL_AVG, seq_len, seq_len, 0);
    var_sum = sn_scale(ctx0, var_sum, (float)seq_len);  // Convert avg to sum
    var_sum = sn_reshape_3d(ctx0, var_sum, 1, 1536, 1);
    var_sum = sn_clamp(ctx0, var_sum, 1e-12f, 1e10f);
    struct sn_tensor * weighted_std = sn_sqrt(ctx0, var_sum);
    
     // Step 7: Concatenate mean and std: [1, 3072, 1]
     struct sn_tensor * pooled = sn_concat(ctx0, weighted_mean, weighted_std, 1);
     sn_set_name(pooled, "asp_pooled");
     
     // FC: 3072 -> 1024
     cur = apply_conv1d(ctx0, model_.fc_w, model_.fc_b, pooled, 1, 0, 1);
     sn_set_name(cur, "fc_out");
    
    // Squeeze to 1D
    cur = sn_reshape_1d(ctx0, cur, cfg.embedding_dim);
    
    sn_set_name(cur, "embedding");
    sn_set_output(cur);
    
    sn_build_forward_expand(gf, cur);
    
    sn_free(ctx0);
    
    return gf;
}

bool AudioTokenizerEncoder::encode(const float * samples, int32_t n_samples,
                                    std::vector<float> & embedding) {
    if (!model_.ctx) {
        error_msg_ = "Model not loaded";
        return false;
    }
    
    std::vector<float> mel;
    int32_t n_frames;
    if (!compute_mel_spectrogram(samples, n_samples, mel, n_frames)) {
        return false;
    }
    
    struct sn_cgraph * gf = build_graph(n_frames);

    if (!sn_backend_sched_alloc_graph(state_.sched, gf)) {
        error_msg_ = "Failed to allocate graph";
        return false;
    }
    
    struct sn_tensor * mel_tensor = sn_graph_get_tensor(gf, "mel");
    if (!mel_tensor) {
        error_msg_ = "Failed to find mel tensor";
        sn_backend_sched_reset(state_.sched);
        return false;
    }
    
    // mel is stored as [n_mels, n_frames] row-major: mel[m * n_frames + f] = mel bin m at frame f
    // SN tensor is [n_frames, n_mels] column-major: element (f, m) at memory[f + m * n_frames]
    // For SN conv1d, we want input(t, c) = mel bin c at time t
    // So SN memory[t + c * n_frames] should equal mel[c * n_frames + t]
    // Since the memory layout matches (both are contiguous in frame order for each mel bin),
    // we can copy directly!
    sn_backend_tensor_set(mel_tensor, mel.data(), 0, mel.size() * sizeof(float));
    
    if (sn_backend_sched_graph_compute(state_.sched, gf) != SN_STATUS_SUCCESS) {
        error_msg_ = "Failed to compute graph";
        sn_backend_sched_reset(state_.sched);
        return false;
    }

    struct sn_tensor * emb_tensor = sn_graph_get_tensor(gf, "embedding");
    if (!emb_tensor) {
        error_msg_ = "Failed to find embedding tensor";
        sn_backend_sched_reset(state_.sched);
        return false;
    }
    
    embedding.resize(model_.config.embedding_dim);
    sn_backend_tensor_get(emb_tensor, embedding.data(), 0, embedding.size() * sizeof(float));
    
    sn_backend_sched_reset(state_.sched);
    
    return true;
}

void free_speaker_encoder_model(speaker_encoder_model & model) {
    if (model.buffer) {
        sn_backend_buffer_free(model.buffer);
    }
    if (model.ctx) {
        sn_free(model.ctx);
    }
    // 连指针字段一起复位：装载失败后重试时，旧的悬空指针不能被当成有效权重。
    model = speaker_encoder_model{};
}

} // namespace qwen3_tts
