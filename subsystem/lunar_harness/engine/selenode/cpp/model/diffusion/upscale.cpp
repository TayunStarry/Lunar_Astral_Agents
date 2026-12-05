// ESRGAN 图像放大：独立于扩散生成路径，按分块与 CPU 回退保证显存紧张时可用。
//
// 放大输入直接 base64 解码为原始 RGB：不经过媒体层 LoadFrames，
// 不叠印句柄、不按视觉理解默认值缩边，保证 4x 放大从原图细节开始。
#include "image_common.h"
#include "image_internal.h"

#include <chrono>
#include <memory>
#include <string>
#include <vector>

namespace hti {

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
    auto run_upscale = [&](const std::string & backend, int64_t tile, sni_result_t ** out,
                           std::string & err) -> bool {
        *out = nullptr;
        sni_upscaler_opt_t * load_opt = sni_upscaler_opt_create();
        if (load_opt == nullptr) {
            err = "创建放大参数失败";
            return false;
        }
        bool ok = set_str(load_opt, "model_path", h->params.upscale) &&
                  set_int(load_opt, "n_threads", h->params.threads) &&
                  set_int(load_opt, "tile_size", tile) &&
                  (backend.empty() || set_str(load_opt, "backend", backend));
        sni_upscaler_t * upscaler = nullptr;
        sni_status_t st = ok ? sni_upscaler_create(load_opt, &upscaler) : SNI_STATUS_INVALID_ARGUMENT;
        sni_opt_free(load_opt);
        if (!ok || st != SNI_STATUS_OK || upscaler == nullptr) {
            err = sni_error_text();
            sni_upscaler_free(upscaler);
            return false;
        }
        const int64_t shape[3] = {3, iw, ih};
        sni_tensor_t * tensor = sni_tensor_create(SNI_TENSOR_U8, 3, shape, rgb.data(), rgb.size());
        if (tensor == nullptr) {
            sni_upscaler_free(upscaler);
            err = "创建输入张量失败";
            return false;
        }
        sni_upscale_opt_t * opt = sni_upscale_opt_create();
        ok = opt != nullptr && sni_opt_set_tensor(opt, "image", tensor) == SNI_STATUS_OK;
        sni_tensor_free(tensor);
        st = ok ? sni_upscale(upscaler, opt, out) : SNI_STATUS_INVALID_ARGUMENT;
        sni_opt_free(opt);
        sni_upscaler_free(upscaler);
        if (!ok || st != SNI_STATUS_OK || *out == nullptr) {
            err = sni_error_text();
            if (*out != nullptr) {
                sni_result_free(*out);
            }
            *out = nullptr;
            return false;
        }
        return true;
    };

    sni_result_t * result = nullptr;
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
    sni_result_free(result);
    if (!encoded) {
        return HT_ERR_INTERNAL;
    }
    if (images.empty()) {
        set_error("ht_image_upscale: 放大结果为空");
        return HT_ERR_FATAL;
    }

    const auto elapsed = std::chrono::duration_cast<std::chrono::milliseconds>(Clock::now() - started).count();
    nlohmann::json out;
    out["images"]       = images;
    out["width"]        = out_w;
    out["height"]       = out_h;
    out["elapsed_ms"]   = elapsed;
    out["cpu_fallback"] = cpu_fallback;
    *out_json = dup_cstr(out.dump());
    return HT_OK;
}

} // namespace hti

namespace imgcap {

int32_t ht_image_upscale(img_handle * h, const char * req_json, char ** out_json) {
    return hti::image_upscale(h, req_json, out_json);
}

} // namespace imgcap
