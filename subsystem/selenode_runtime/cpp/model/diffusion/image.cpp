// ht_image_generate / ht_image_upscale：文生图、图生图与图像放大。
//
// 生成输入（init_image / ref_images）直接 base64 解码为原始 RGB：
// 不经过媒体层 LoadFrames，不叠印句柄、不按视觉理解默认值缩边。
// 需要限制尺寸时由调用方按生成参数给出 width/height，而不是沿用视觉定档。
#include "image_common.h"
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
    img_handle *  h      = nullptr;
    ht_stream_cb cb     = nullptr;
    uint32_t     ctx_id = 0;
    void *       user   = nullptr;
};

void progress_bridge(const sni_generation_progress_t * p, void * data) {
    auto * pc = static_cast<ProgressCtx *>(data);
    if (pc == nullptr || p == nullptr) {
        return;
    }
    if (pc->h != nullptr && pc->h->cancel.load(std::memory_order_acquire)) {
        sni_cancel_generation(pc->h->ctx, SNI_CANCEL_ALL);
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
        sni_cancel_generation(pc->h->ctx, SNI_CANCEL_ALL);
    }
}

int32_t result_rc(img_handle * h, sni_status_t st) {
    if (h->cancel.load(std::memory_order_acquire) || st == SNI_STATUS_CANCELLED) {
        return HT_ERR_CANCELED;
    }
    return hti::map_status(st == SNI_STATUS_OK ? SNI_STATUS_GENERATION_FAILED : st);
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
    const char * model_name = sni_get_model_version_name(h->ctx);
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

    sni_img_gen_opt_t * opt = sni_img_gen_opt_create();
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
            sni_tensor_t * tensor = sni_tensor_create(SNI_TENSOR_U8, 3, shape,
                                                    rgb.data(), rgb.size());
            if (tensor == nullptr) {
                set_error("ht_image_generate: 创建参考图张量失败");
                ok = false;
            } else if (reference_edit) {
                // 指令编辑：参考图作为 ref_images（视觉 + 参考 latent），不做强度截取。
                const sni_tensor_t * refs[1] = {tensor};
                if (sni_opt_set_tensors(opt, "ref_images", refs, 1) != SNI_STATUS_OK) {
                    set_error("ht_image_generate: 设置 ref_images 失败: %s", sni_error_text().c_str());
                    ok = false;
                }
                sni_tensor_free(tensor);
            } else {
                if (sni_opt_set_tensor(opt, "init_image", tensor) != SNI_STATUS_OK) {
                    set_error("ht_image_generate: 设置 init_image 失败: %s", sni_error_text().c_str());
                    ok = false;
                }
                sni_tensor_free(tensor);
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
        sni_opt_free(opt);
        return HT_ERR_ARG;
    }

    ProgressCtx pc{h, cb, ctx_id, user};
    sni_result_t * result = nullptr;
    sni_set_generation_progress_callback(h->ctx, progress_bridge, &pc);
    const sni_status_t st = sni_generate_image(h->ctx, opt, &result);
    sni_set_generation_progress_callback(h->ctx, nullptr, nullptr);
    sni_opt_free(opt);

    if (st != SNI_STATUS_OK || result == nullptr) {
        const std::string msg = sni_error_text();
        set_error("ht_image_generate: %s", msg.c_str());
        sni_result_free(result);
        return result_rc(h, st);
    }

    nlohmann::json images = nlohmann::json::array();
    int out_w = 0, out_h = 0;
    const bool encoded = collect_images(result, format, images, out_w, out_h);
    sni_result_free(result);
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

} // namespace hti

namespace imgcap {

int32_t ht_image_generate(img_handle * h, const char * req_json, ht_stream_cb cb,
                          uint32_t ctx_id, void * user, char ** out_json) {
    return hti::image_generate(h, req_json, cb, ctx_id, user, out_json);
}

} // namespace imgcap
