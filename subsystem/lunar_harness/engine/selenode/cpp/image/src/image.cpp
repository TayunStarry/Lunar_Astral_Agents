// ht_image_generate / ht_image_upscale：文生图、图生图与图像放大。
#include "image_internal.h"

#include <algorithm>
#include <chrono>
#include <cctype>
#include <cmath>
#include <cstdio>
#include <cstring>
#include <random>
#include <string>
#include <vector>

#include "json.hpp"

namespace {

using Clock = std::chrono::steady_clock;

std::string sd_error_text() {
    const char * e = sd_get_last_error();
    return (e != nullptr && e[0] != '\0') ? std::string(e) : std::string("未知错误");
}

std::string to_lower(std::string s) {
    std::transform(s.begin(), s.end(), s.begin(),
                   [](unsigned char c) { return static_cast<char>(std::tolower(c)); });
    return s;
}

bool set_str(sd_opt_t * opt, const char * key, const std::string & value) {
    if (sd_opt_set_string(opt, key, value.c_str()) == SD_STATUS_OK) {
        return true;
    }
    hti::set_error("参数 %s 无效: %s", key, sd_error_text().c_str());
    return false;
}

bool set_int(sd_opt_t * opt, const char * key, int64_t value) {
    if (sd_opt_set_int(opt, key, value) == SD_STATUS_OK) {
        return true;
    }
    hti::set_error("参数 %s 无效: %s", key, sd_error_text().c_str());
    return false;
}

bool set_float(sd_opt_t * opt, const char * key, double value) {
    if (sd_opt_set_float(opt, key, value) == SD_STATUS_OK) {
        return true;
    }
    hti::set_error("参数 %s 无效: %s", key, sd_error_text().c_str());
    return false;
}

bool get_str(const nlohmann::json & j, const char * key, std::string & out) {
    auto it = j.find(key);
    if (it == j.end() || !it->is_string()) {
        return false;
    }
    out = it->get<std::string>();
    return true;
}

bool get_int(const nlohmann::json & j, const char * key, int64_t & out) {
    auto it = j.find(key);
    if (it == j.end()) {
        return false;
    }
    if (it->is_number_integer()) {
        out = it->get<int64_t>();
        return true;
    }
    if (it->is_number_float()) {
        out = static_cast<int64_t>(it->get<double>());
        return true;
    }
    return false;
}

bool get_num(const nlohmann::json & j, const char * key, double & out) {
    auto it = j.find(key);
    if (it == j.end() || !it->is_number()) {
        return false;
    }
    out = it->get<double>();
    return true;
}

int64_t random_seed() {
    std::random_device entropy;
    return static_cast<int64_t>((static_cast<uint64_t>(entropy()) << 32 | entropy()) & INT64_MAX);
}

// 进度桥：stage=="sampling" 的步进事件转换成 HT_CB_PROGRESS。
struct ProgressCtx {
    ht_handle *  h      = nullptr;
    ht_stream_cb cb     = nullptr;
    uint32_t     ctx_id = 0;
    void *       user   = nullptr;
};

void progress_bridge(const sd_generation_progress_t * p, void * data) {
    auto * pc = static_cast<ProgressCtx *>(data);
    if (pc == nullptr || p == nullptr) {
        return;
    }
    if (pc->h != nullptr && pc->h->cancel.load(std::memory_order_acquire)) {
        sd_cancel_generation(pc->h->ctx, SD_CANCEL_ALL);
        return;
    }
    if (pc->cb == nullptr || p->stage == nullptr || std::strcmp(p->stage, "sampling") != 0 || p->total <= 0) {
        return;
    }
    nlohmann::json ev{{"step", p->completed}, {"total", p->total}};
    const std::string s = ev.dump();
    if (hti::emit_cb(pc->cb, pc->ctx_id, HT_CB_PROGRESS, s.data(),
                     static_cast<int32_t>(s.size()), 0, pc->user) != 0) {
        pc->h->cancel.store(true, std::memory_order_release);
        sd_cancel_generation(pc->h->ctx, SD_CANCEL_ALL);
    }
}

// 把 sd 结果里的图像编码成 base64 并填充输出 JSON。
bool collect_images(sd_result_t * result, const std::string & format,
                    nlohmann::json & images, int & out_w, int & out_h) {
    const size_t count = sd_result_get_image_count(result);
    for (size_t i = 0; i < count; ++i) {
        const sd_tensor_t * t = sd_result_get_image(result, i);
        if (t == nullptr) {
            continue;
        }
        const int c  = static_cast<int>(sd_tensor_dim(t, 0));
        const int w  = static_cast<int>(sd_tensor_dim(t, 1));
        const int hh = static_cast<int>(sd_tensor_dim(t, 2));
        const auto * data = static_cast<const uint8_t *>(sd_tensor_data(t));
        if (data == nullptr || w <= 0 || hh <= 0) {
            continue;
        }
        std::string encoded;
        if (!hti::encode_image(data, w, hh, c, format, encoded)) {
            hti::set_error("图像编码失败（format=%s, %dx%d, channels=%d）",
                           format.c_str(), w, hh, c);
            return false;
        }
        images.push_back(hti::base64_encode(encoded.data(), encoded.size()));
        out_w = w;
        out_h = hh;
    }
    return true;
}

int32_t result_rc(ht_handle * h, sd_status_t st) {
    if (h->cancel.load(std::memory_order_acquire) || st == SD_STATUS_CANCELLED) {
        return HT_ERR_CANCELED;
    }
    return hti::map_status(st == SD_STATUS_OK ? SD_STATUS_GENERATION_FAILED : st);
}

} // namespace

namespace hti {

int32_t image_generate(Handle * h, const char * req_json, ht_stream_cb cb,
                       uint32_t ctx_id, void * user, char ** out_json) {
    if (h == nullptr) {
        set_error("ht_image_generate: 句柄为空");
        return HT_ERR_ARG;
    }
    if (req_json == nullptr || out_json == nullptr) {
        set_error("ht_image_generate: 请求或输出指针为空");
        return HT_ERR_ARG;
    }
    *out_json = nullptr;
    if (!h->loaded.load(std::memory_order_acquire) || h->ctx == nullptr) {
        set_error("ht_image_generate: 模型未加载");
        return HT_ERR_NOT_LOADED;
    }

    std::unique_lock<std::recursive_mutex> lk(h->mu, std::try_to_lock);
    if (!lk.owns_lock()) {
        set_error("ht_image_generate: 同一句柄正在生成");
        return HT_ERR_BUSY;
    }

    nlohmann::json j;
    try {
        j = nlohmann::json::parse(req_json);
    } catch (const std::exception & e) {
        set_error("ht_image_generate: 解析请求失败: %s", e.what());
        return HT_ERR_ARG;
    }
    if (!j.is_object()) {
        set_error("ht_image_generate: req_json 必须是 JSON 对象");
        return HT_ERR_ARG;
    }

    std::string prompt;
    if (!get_str(j, "prompt", prompt) || prompt.empty()) {
        set_error("ht_image_generate: 缺少 prompt");
        return HT_ERR_ARG;
    }
    std::string negative_prompt;
    get_str(j, "negative_prompt", negative_prompt);

    int64_t width = 0, height = 0, steps = 0, batch = 0;
    get_int(j, "width", width);
    get_int(j, "height", height);
    get_int(j, "steps", steps);
    get_int(j, "batch", batch);
    if (width < 0 || height < 0 || steps < 0 || batch < 0) {
        set_error("ht_image_generate: width/height/steps/batch 不能为负数");
        return HT_ERR_ARG;
    }

    double cfg = 0.0;
    get_num(j, "cfg_scale", cfg);
    int64_t seed = -1;
    get_int(j, "seed", seed);
    double strength = 0.0;
    get_num(j, "strength", strength);

    std::string sampler;
    get_str(j, "sampler", sampler);
    if (to_lower(sampler) == "auto") {
        sampler.clear();
    }
    std::string format = "png";
    get_str(j, "output_format", format);
    format = to_lower(format.empty() ? std::string("png") : format);

    std::string init_b64;
    get_str(j, "init_image", init_b64);

    // Qwen Image 系列（含 2.1 / Edit）的改图走 reference 编辑通道：
    // 参考图作为 ref_images 同时送入视觉编码器与参考 latent，由提示词下达修改指令；
    // 沿用 init_image+strength 只会做潜空间重绘，改发色/换背景这类指令基本不生效。
    const char * model_name = sd_get_model_version_name(h->ctx);
    const bool reference_edit = model_name != nullptr && std::strstr(model_name, "Qwen Image") != nullptr;

    const int out_width  = width > 0 ? static_cast<int>(width) : 512;
    const int out_height = height > 0 ? static_cast<int>(height) : 512;
    int n_steps          = steps > 0 ? static_cast<int>(steps) : (h->params.steps > 0 ? h->params.steps : 20);
    const int batch_n    = batch > 0 ? static_cast<int>(batch) : 1;
    // 传统 img2img 按 strength 截取采样日程：sd.cpp 实际执行 floor(steps*strength)+1 步。
    // 这里把请求步数换算成完整日程长度，使实际去噪步数与配置/调用方给出的步数一致。
    // reference 编辑通道不做强度截取，按完整步数执行。
    const double eff_strength = strength > 0.0 ? std::min(strength, 1.0) : 0.75;
    if (!init_b64.empty() && !reference_edit && eff_strength < 1.0) {
        const double wanted   = std::max(1, n_steps - 1);
        const int    schedule = static_cast<int>(std::ceil(wanted / eff_strength));
        n_steps = std::min(std::max(schedule, n_steps), 150);
    }
    if (seed < 0) {
        seed = random_seed();
    }
    const double cfg_value = cfg > 0.0 ? cfg : h->params.cfg;
    const std::string method = sampler.empty() ? h->params.sampler : sampler;

    const Clock::time_point started = Clock::now();
    h->cancel.store(false, std::memory_order_release);

    sd_img_gen_opt_t * opt = sd_img_gen_opt_create();
    if (opt == nullptr) {
        set_error("ht_image_generate: 创建生成参数失败");
        return HT_ERR_INTERNAL;
    }

    bool ok = set_str(opt, "prompt", prompt) &&
              (negative_prompt.empty() || set_str(opt, "negative_prompt", negative_prompt)) &&
              set_int(opt, "width", out_width) &&
              set_int(opt, "height", out_height) &&
              set_int(opt, "sample.steps", n_steps) &&
              set_int(opt, "seed", seed) &&
              set_int(opt, "batch_count", batch_n) &&
              (cfg_value <= 0.0 || set_float(opt, "sample.guidance.txt_cfg", cfg_value)) &&
              (method.empty() || set_str(opt, "sample.method", method));

    if (ok && !init_b64.empty()) {
        std::vector<uint8_t> bytes;
        std::vector<uint8_t> rgb;
        int iw = 0, ih = 0;
        if (!hti::base64_decode(init_b64, bytes) || bytes.empty()) {
            set_error("ht_image_generate: init_image 不是合法的 base64");
            ok = false;
        } else if (!hti::decode_image(bytes, rgb, iw, ih)) {
            set_error("ht_image_generate: init_image 不是可解码的 PNG/JPEG");
            ok = false;
        } else {
            const int64_t shape[3] = {3, iw, ih};
            sd_tensor_t * tensor = sd_tensor_create(SD_TENSOR_U8, 3, shape,
                                                    rgb.data(), rgb.size());
            if (tensor == nullptr) {
                set_error("ht_image_generate: 创建参考图张量失败");
                ok = false;
            } else if (reference_edit) {
                // 指令编辑：参考图作为 ref_images（视觉 + 参考 latent），不做强度截取。
                const sd_tensor_t * refs[1] = {tensor};
                if (sd_opt_set_tensors(opt, "ref_images", refs, 1) != SD_STATUS_OK) {
                    set_error("ht_image_generate: 设置 ref_images 失败: %s", sd_error_text().c_str());
                    ok = false;
                }
                sd_tensor_free(tensor);
            } else {
                if (sd_opt_set_tensor(opt, "init_image", tensor) != SD_STATUS_OK) {
                    set_error("ht_image_generate: 设置 init_image 失败: %s", sd_error_text().c_str());
                    ok = false;
                }
                sd_tensor_free(tensor);
            }
            if (ok && !reference_edit) {
                double s = eff_strength;
                if (s > 1.0) {
                    s = 1.0;
                }
                ok = set_float(opt, "strength", s);
            }
        }
    }

    if (!ok) {
        sd_opt_free(opt);
        return HT_ERR_ARG;
    }

    ProgressCtx pc{h, cb, ctx_id, user};
    sd_result_t * result = nullptr;
    sd_set_generation_progress_callback(h->ctx, progress_bridge, &pc);
    const sd_status_t st = sd_generate_image(h->ctx, opt, &result);
    sd_set_generation_progress_callback(h->ctx, nullptr, nullptr);
    sd_opt_free(opt);

    if (st != SD_STATUS_OK || result == nullptr) {
        const std::string msg = sd_error_text();
        set_error("ht_image_generate: %s", msg.c_str());
        sd_result_free(result);
        return result_rc(h, st);
    }

    nlohmann::json images = nlohmann::json::array();
    int out_w = 0, out_h = 0;
    const bool encoded = collect_images(result, format, images, out_w, out_h);
    sd_result_free(result);
    if (!encoded) {
        return HT_ERR_INTERNAL;
    }
    if (images.empty()) {
        set_error("ht_image_generate: 生成结果为空");
        return HT_ERR_FATAL;
    }

    const auto elapsed = std::chrono::duration_cast<std::chrono::milliseconds>(Clock::now() - started).count();
    nlohmann::json out;
    out["images"]     = images;
    out["width"]      = out_w;
    out["height"]     = out_h;
    out["seed"]       = seed;
    out["elapsed_ms"] = elapsed;
    *out_json = dup_cstr(out.dump());
    return HT_OK;
}

int32_t image_upscale(Handle * h, const char * req_json, char ** out_json) {
    if (h == nullptr) {
        set_error("ht_image_upscale: 句柄为空");
        return HT_ERR_ARG;
    }
    if (req_json == nullptr || out_json == nullptr) {
        set_error("ht_image_upscale: 请求或输出指针为空");
        return HT_ERR_ARG;
    }
    *out_json = nullptr;
    if (!h->loaded.load(std::memory_order_acquire) || h->ctx == nullptr) {
        set_error("ht_image_upscale: 模型未加载");
        return HT_ERR_NOT_LOADED;
    }
    if (h->params.upscale.empty()) {
        set_error("ht_image_upscale: 装载参数未配置 upscale 模型");
        return HT_ERR_UNSUPPORTED;
    }

    std::unique_lock<std::recursive_mutex> lk(h->mu, std::try_to_lock);
    if (!lk.owns_lock()) {
        set_error("ht_image_upscale: 同一句柄正在生成");
        return HT_ERR_BUSY;
    }

    nlohmann::json j;
    try {
        j = nlohmann::json::parse(req_json);
    } catch (const std::exception & e) {
        set_error("ht_image_upscale: 解析请求失败: %s", e.what());
        return HT_ERR_ARG;
    }
    std::string b64;
    if (!get_str(j, "image", b64) || b64.empty()) {
        if (!get_str(j, "init_image", b64) || b64.empty()) {
            set_error("ht_image_upscale: 缺少 image");
            return HT_ERR_ARG;
        }
    }
    std::string format = "png";
    get_str(j, "output_format", format);
    format = to_lower(format.empty() ? std::string("png") : format);

    // 放大分块尺寸：ESRGAN 整图 4x 的中间激活很大；扩散模型常驻时显存只剩
    // 1-2 GiB，不分块会因分配失败返回空结果。默认 128 像素分块（输出 512），
    // 调用方可用 tile_size 覆盖；<=0 表示不分块。
    int64_t tile_size = 128;
    get_int(j, "tile_size", tile_size);
    if (tile_size < 0) {
        tile_size = 0;
    }

    std::vector<uint8_t> bytes;
    std::vector<uint8_t> rgb;
    int iw = 0, ih = 0;
    if (!hti::base64_decode(b64, bytes) || bytes.empty()) {
        set_error("ht_image_upscale: image 不是合法的 base64");
        return HT_ERR_ARG;
    }
    if (!hti::decode_image(bytes, rgb, iw, ih)) {
        set_error("ht_image_upscale: image 不是可解码的 PNG/JPEG");
        return HT_ERR_ARG;
    }

    const Clock::time_point started = Clock::now();
    h->cancel.store(false, std::memory_order_release);

    // 放大执行：扩散模型常驻后 GPU 剩余显存可能只剩 1-2 GiB，ESRGAN 的中间
    // 激活在碎片化显存上分配失败时，自动退回 CPU 再跑一次，保证功能可用。
    auto run_upscale = [&](const std::string & backend, int64_t tile, sd_result_t ** out,
                           std::string & err) -> bool {
        *out = nullptr;
        sd_upscaler_opt_t * load_opt = sd_upscaler_opt_create();
        if (load_opt == nullptr) {
            err = "创建放大参数失败";
            return false;
        }
        bool ok = set_str(load_opt, "model_path", h->params.upscale) &&
                  set_int(load_opt, "n_threads", h->params.threads) &&
                  set_int(load_opt, "tile_size", tile) &&
                  (backend.empty() || set_str(load_opt, "backend", backend));
        sd_upscaler_t * upscaler = nullptr;
        sd_status_t st = ok ? sd_upscaler_create(load_opt, &upscaler) : SD_STATUS_INVALID_ARGUMENT;
        sd_opt_free(load_opt);
        if (!ok || st != SD_STATUS_OK || upscaler == nullptr) {
            err = sd_error_text();
            sd_upscaler_free(upscaler);
            return false;
        }
        const int64_t shape[3] = {3, iw, ih};
        sd_tensor_t * tensor = sd_tensor_create(SD_TENSOR_U8, 3, shape, rgb.data(), rgb.size());
        if (tensor == nullptr) {
            sd_upscaler_free(upscaler);
            err = "创建输入张量失败";
            return false;
        }
        sd_upscale_opt_t * opt = sd_upscale_opt_create();
        ok = opt != nullptr && sd_opt_set_tensor(opt, "image", tensor) == SD_STATUS_OK;
        sd_tensor_free(tensor);
        st = ok ? sd_upscale(upscaler, opt, out) : SD_STATUS_INVALID_ARGUMENT;
        sd_opt_free(opt);
        sd_upscaler_free(upscaler);
        if (!ok || st != SD_STATUS_OK || *out == nullptr) {
            err = sd_error_text();
            if (*out != nullptr) {
                sd_result_free(*out);
            }
            *out = nullptr;
            return false;
        }
        return true;
    };

    sd_result_t * result = nullptr;
    std::string err;
    bool done = run_upscale(h->params.backend, tile_size, &result, err);
    bool cpu_fallback = false;
    if (!done && !h->params.backend.empty() && h->params.backend != "cpu") {
        // GPU 路径失败：先把分块进一步缩小再退回 CPU，避免同样的分配峰值。
        int64_t fallback_tile = tile_size > 0 && tile_size < 64 ? tile_size : 64;
        done = run_upscale("cpu", fallback_tile, &result, err);
        cpu_fallback = done;
    }
    if (!done) {
        set_error("ht_image_upscale: 放大失败: %s", err.c_str());
        return HT_ERR_FATAL;
    }

    nlohmann::json images = nlohmann::json::array();
    int out_w = 0, out_h = 0;
    const bool encoded = collect_images(result, format, images, out_w, out_h);
    sd_result_free(result);
    if (!encoded) {
        return HT_ERR_INTERNAL;
    }
    if (images.empty()) {
        set_error("ht_image_upscale: 放大结果为空");
        return HT_ERR_FATAL;
    }

    const auto elapsed = std::chrono::duration_cast<std::chrono::milliseconds>(Clock::now() - started).count();
    nlohmann::json out;
    out["images"]     = images;
    out["width"]      = out_w;
    out["height"]     = out_h;
    out["elapsed_ms"] = elapsed;
    out["cpu_fallback"] = cpu_fallback;
    *out_json = dup_cstr(out.dump());
    return HT_OK;
}

} // namespace hti

extern "C" {

int32_t ht_image_generate(ht_handle * h, const char * req_json, ht_stream_cb cb,
                          uint32_t ctx_id, void * user, char ** out_json) {
    return hti::image_generate(h, req_json, cb, ctx_id, user, out_json);
}

int32_t ht_image_upscale(ht_handle * h, const char * req_json, char ** out_json) {
    return hti::image_upscale(h, req_json, out_json);
}

} // extern "C"
