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

#include "dgl/ops/audio.h"
#include "dgl/ops/video.h"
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

// 把 base64 图像解码成 U8 [3,W,H] 张量并绑定到视频参数（首帧 / 尾帧）。
bool bind_frame_tensor(sni_opt_t * opt, const char * key, const std::string & b64) {
    if (b64.empty()) {
        return true;
    }
    std::vector<uint8_t> bytes;
    std::vector<uint8_t> rgb;
    int w = 0, h = 0;
    if (!hti::base64_decode(b64, bytes) || bytes.empty()) {
        hti::set_error("%s 不是合法的 base64", key);
        return false;
    }
    if (!hti::decode_image(bytes, rgb, w, h)) {
        hti::set_error("%s 不是可解码的 PNG/JPEG", key);
        return false;
    }
    const int64_t shape[3] = {3, w, h};
    sni_tensor_t * tensor = sni_tensor_create(SNI_TENSOR_U8, 3, shape, rgb.data(), rgb.size());
    if (tensor == nullptr) {
        hti::set_error("创建 %s 张量失败", key);
        return false;
    }
    const sni_status_t st = sni_opt_set_tensor(opt, key, tensor);
    sni_tensor_free(tensor);
    if (st != SNI_STATUS_OK) {
        hti::set_error("%s 设置失败: %s", key, sni_error_text().c_str());
        return false;
    }
    return true;
}

// 绑定 Ref2VA 参考图（base64 PNG/JPEG 列表）到 ref_images 张量数组。
bool bind_reference_images(sni_opt_t * opt, const std::vector<std::string> & list) {
    if (list.empty()) {
        return true;
    }
    std::vector<sni_tensor_t *> tensors;
    tensors.reserve(list.size());
    bool ok = true;
    for (size_t i = 0; i < list.size() && ok; ++i) {
        std::vector<uint8_t> bytes;
        std::vector<uint8_t> rgb;
        int w = 0, h = 0;
        if (!hti::base64_decode(list[i], bytes) || bytes.empty()) {
            hti::set_error("ref_images[%zu] 不是合法的 base64", i);
            ok = false;
            break;
        }
        if (!hti::decode_image(bytes, rgb, w, h)) {
            hti::set_error("ref_images[%zu] 不是可解码的 PNG/JPEG", i);
            ok = false;
            break;
        }
        const int64_t shape[3] = {3, w, h};
        sni_tensor_t * tensor = sni_tensor_create(SNI_TENSOR_U8, 3, shape, rgb.data(), rgb.size());
        if (tensor == nullptr) {
            hti::set_error("创建 ref_images[%zu] 张量失败", i);
            ok = false;
            break;
        }
        tensors.push_back(tensor);
    }
    if (ok && sni_opt_set_tensors(opt, "ref_images", tensors.data(), tensors.size()) != SNI_STATUS_OK) {
        hti::set_error("ref_images 设置失败: %s", sni_error_text().c_str());
        ok = false;
    }
    for (sni_tensor_t * tensor : tensors) {
        sni_tensor_free(tensor);
    }
    return ok;
}

// 绑定 Ref2VA 参考音频（RIFF WAV 文件路径列表）到 ref_audios。
bool bind_reference_audios(sni_opt_t * opt, const std::vector<std::string> & paths,
                           std::vector<sd::dgl::ops::AudioReadResult> & holds) {
    if (paths.empty()) {
        return true;
    }
    std::vector<sni_audio_t> audios;
    audios.reserve(paths.size());
    holds.reserve(paths.size());
    try {
        for (size_t i = 0; i < paths.size(); ++i) {
            auto audio = sd::dgl::ops::read_wav(std::filesystem::u8path(paths[i]));
            if (!audio.samples || audio.sample_rate <= 0) {
                hti::set_error("ref_audios[%zu] 为空或不支持的 WAV", i);
                return false;
            }
            audios.push_back({uint32_t(audio.sample_rate), audio.samples.get()});
            holds.push_back(std::move(audio));
        }
    } catch (const std::exception & e) {
        hti::set_error("读取 ref_audios 失败: %s", e.what());
        return false;
    }
    if (sni_opt_set_audios(opt, "ref_audios", audios.data(), audios.size()) != SNI_STATUS_OK) {
        hti::set_error("ref_audios 设置失败: %s", sni_error_text().c_str());
        return false;
    }
    return true;
}

// 绑定 Ref2VA 参考视频（AVI 文件路径列表，帧序列 U8 [3,W,H,T] + 内嵌音轨）到 ref_videos。
bool bind_reference_videos(sni_opt_t * opt, const std::vector<std::string> & paths,
                           std::vector<sd::dgl::ops::VideoReadResult> & holds) {
    if (paths.empty()) {
        return true;
    }
    std::vector<sni_video_t> videos;
    videos.reserve(paths.size());
    holds.reserve(paths.size());
    try {
        for (size_t i = 0; i < paths.size(); ++i) {
            auto video = sd::dgl::ops::load_video(std::filesystem::u8path(paths[i]), 0, 24, 1, true);
            if (!video.frames || video.fps_num <= 0 || video.fps_den <= 0) {
                hti::set_error("ref_videos[%zu] 解码结果为空", i);
                return false;
            }
            sni_video_t item{};
            item.data = video.frames.get();
            item.fps  = static_cast<int>(std::llround(static_cast<double>(video.fps_num) / video.fps_den));
            if (item.fps <= 0) {
                item.fps = 24;
            }
            if (video.audio.samples && video.audio.sample_rate > 0) {
                item.audio = {uint32_t(video.audio.sample_rate), video.audio.samples.get()};
            }
            videos.push_back(item);
            holds.push_back(std::move(video));
        }
    } catch (const std::exception & e) {
        hti::set_error("读取 ref_videos 失败: %s", e.what());
        return false;
    }
    if (sni_opt_set_videos(opt, "ref_videos", videos.data(), videos.size()) != SNI_STATUS_OK) {
        hti::set_error("ref_videos 设置失败: %s", sni_error_text().c_str());
        return false;
    }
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
    std::string end_b64;
    get_str(j, "end_image", end_b64);
    // MiniMax H3 Ref2VA：参考图（base64 图片数组）与参考音频（WAV 路径数组），不能与首尾帧同用。
    std::vector<std::string> ref_images;
    if (auto hit = j.find("ref_images"); hit != j.end()) {
        if (!hit->is_array()) {
            set_error("ht_image_generate: ref_images 必须是字符串数组");
            return HT_ERR_ARG;
        }
        for (const auto & item : *hit) {
            if (!item.is_string()) {
                set_error("ht_image_generate: ref_images 元素必须是字符串");
                return HT_ERR_ARG;
            }
            ref_images.push_back(item.get<std::string>());
        }
    }
    std::vector<std::string> ref_audios;
    if (auto hit = j.find("ref_audios"); hit != j.end()) {
        if (!hit->is_array()) {
            set_error("ht_image_generate: ref_audios 必须是 WAV 路径字符串数组");
            return HT_ERR_ARG;
        }
        for (const auto & item : *hit) {
            if (!item.is_string() || item.get<std::string>().empty()) {
                set_error("ht_image_generate: ref_audios 元素必须是非空路径字符串");
                return HT_ERR_ARG;
            }
            ref_audios.push_back(item.get<std::string>());
        }
    }
    std::vector<std::string> ref_videos;
    if (auto hit = j.find("ref_videos"); hit != j.end()) {
        if (!hit->is_array()) {
            set_error("ht_image_generate: ref_videos 必须是 AVI 路径字符串数组");
            return HT_ERR_ARG;
        }
        for (const auto & item : *hit) {
            if (!item.is_string() || item.get<std::string>().empty()) {
                set_error("ht_image_generate: ref_videos 元素必须是非空路径字符串");
                return HT_ERR_ARG;
            }
            ref_videos.push_back(item.get<std::string>());
        }
    }
    int64_t frames = 0, fps = 0;
    get_int(j, "frames", frames);
    get_int(j, "fps", fps);
    if (frames < 0 || fps < 0) {
        set_error("ht_image_generate: frames/fps 不能为负数");
        return HT_ERR_ARG;
    }
    // 视频容器编码：默认沿用有损 MJPEG（体积小，适合普通预览）；rgb 输出无损 BI_RGB AVI，
    // 供后续抠像、超分和逐帧编辑使用，避免 4:2:0 色度抽样在纯色绿幕边缘产生彩边。
    std::string video_codec = "mjpeg";
    get_str(j, "video_codec", video_codec);
    video_codec = to_lower(video_codec.empty() ? std::string("mjpeg") : video_codec);
    if (video_codec != "mjpeg" && video_codec != "rgb") {
        set_error("ht_image_generate: video_codec 只支持 mjpeg 或 rgb");
        return HT_ERR_ARG;
    }
    int64_t video_quality = 88;
    get_int(j, "video_quality", video_quality);
    if (video_quality < 1 || video_quality > 100) {
        set_error("ht_image_generate: video_quality 必须在 1..100");
        return HT_ERR_ARG;
    }

    // 视频第二段精修（hires）：首段低分辨率采样 → latent 放大/插值 → 目标分辨率少步重绘。
    std::string scheduler;
    get_str(j, "scheduler", scheduler);
    if (to_lower(scheduler) == "auto") {
        scheduler.clear();
    }
    struct HiresReq {
        bool enabled             = false;
        std::string upscaler     = "latent";
        std::string model_path;
        double scale             = 2.0;
        int64_t target_width     = 0;
        int64_t target_height    = 0;
        int64_t steps            = 0;
        double denoising         = 0.7;
    } hires;
    if (auto hit = j.find("hires"); hit != j.end()) {
        if (!hit->is_object()) {
            set_error("ht_image_generate: hires 必须是 JSON 对象");
            return HT_ERR_ARG;
        }
        const auto & hj = *hit;
        if (auto it = hj.find("enabled"); it != hj.end() && it->is_boolean()) {
            hires.enabled = it->get<bool>();
        }
        get_str(hj, "upscaler", hires.upscaler);
        get_str(hj, "model_path", hires.model_path);
        get_num(hj, "scale", hires.scale);
        get_int(hj, "target_width", hires.target_width);
        get_int(hj, "target_height", hires.target_height);
        get_int(hj, "steps", hires.steps);
        get_num(hj, "denoising_strength", hires.denoising);
        if (hires.target_width < 0 || hires.target_height < 0 || hires.steps < 0 ||
            hires.scale <= 0.0 || hires.denoising <= 0.0 || hires.denoising > 1.0) {
            set_error("ht_image_generate: hires 参数越界（scale>0，0<denoising_strength<=1，尺寸/步数>=0）");
            return HT_ERR_ARG;
        }
        if (hires.enabled && to_lower(hires.upscaler) == "model" && hires.model_path.empty()) {
            set_error("ht_image_generate: hires.upscaler=model 需要 hires.model_path");
            return HT_ERR_ARG;
        }
    }

    // Qwen Image 系列（含 2.1 / Edit）的改图走 reference 编辑通道：
    // 参考图作为 ref_images 同时送入视觉编码器与参考 latent，由提示词下达修改指令；
    // 沿用 init_image+strength 只会做潜空间重绘，改发色/换背景这类指令基本不生效。
    const char * model_name = sni_get_model_version_name(h->ctx);
    const bool reference_edit = model_name != nullptr && std::strstr(model_name, "Qwen Image") != nullptr;

    // 视频模型（MiniMax H3 等）统一走本入口的视频分支：产出带音轨的 AVI（MJPEG + PCM16）。
    const bool video_model = sni_ctx_supports_video_generation(h->ctx);
    const int out_width  = width > 0 ? static_cast<int>(width) : (video_model ? 640 : 512);
    const int out_height = height > 0 ? static_cast<int>(height) : (video_model ? 384 : 512);
    int n_steps          = steps > 0 ? static_cast<int>(steps) : (h->params.steps > 0 ? h->params.steps : (video_model ? 8 : 20));
    const int batch_n    = batch > 0 ? static_cast<int>(batch) : 1;
    // 传统 img2img 按 strength 截取采样日程：sd.cpp 实际执行 floor(steps*strength)+1 步。
    // 这里把请求步数换算成完整日程长度，使实际去噪步数与配置/调用方给出的步数一致。
    // reference 编辑通道与视频首帧条件不做强度截取，按完整步数执行。
    const double eff_strength = strength > 0.0 ? std::min(strength, 1.0) : 0.75;
    if (!init_b64.empty() && !reference_edit && !video_model && eff_strength < 1.0) {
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

    if (video_model) {
        const int n_frames = frames > 0 ? static_cast<int>(frames) : 124;
        const int out_fps  = fps > 0 ? static_cast<int>(fps) : 24;
        sni_vid_gen_opt_t * vopt = sni_vid_gen_opt_create();
        if (vopt == nullptr) {
            set_error("ht_image_generate: 创建视频生成参数失败");
            return HT_ERR_INTERNAL;
        }
        bool vok = set_str(vopt, "prompt", prompt) &&
                   (negative_prompt.empty() || set_str(vopt, "negative_prompt", negative_prompt)) &&
                   set_int(vopt, "width", out_width) &&
                   set_int(vopt, "height", out_height) &&
                   set_int(vopt, "video_frames", n_frames) &&
                   set_int(vopt, "fps", out_fps) &&
                   set_int(vopt, "sample.steps", n_steps) &&
                   set_int(vopt, "seed", seed) &&
                   (cfg_value <= 0.0 || set_float(vopt, "sample.guidance.txt_cfg", cfg_value)) &&
                   (method.empty() || set_str(vopt, "sample.method", method)) &&
                   (scheduler.empty() || set_str(vopt, "sample.scheduler", scheduler));
        // 两段式 hires：仅透出显式启用的参数，未启用时保持单段直出。
        if (hires.enabled) {
            vok = vok && set_bool(vopt, "hires.enabled", true) &&
                  set_str(vopt, "hires.upscaler", hires.upscaler) &&
                  (hires.model_path.empty() || set_str(vopt, "hires.model_path", hires.model_path)) &&
                  set_float(vopt, "hires.scale", hires.scale) &&
                  (hires.target_width == 0 || set_int(vopt, "hires.target_width", hires.target_width)) &&
                  (hires.target_height == 0 || set_int(vopt, "hires.target_height", hires.target_height)) &&
                  (hires.steps == 0 || set_int(vopt, "hires.steps", hires.steps)) &&
                  set_float(vopt, "hires.denoising_strength", hires.denoising);
        }
        // MiniMax H3 fl2va：首帧 / 尾帧条件。
        vok = vok && bind_frame_tensor(vopt, "init_image", init_b64) &&
              bind_frame_tensor(vopt, "end_image", end_b64);
        // MiniMax H3 ref2va：参考图 / 参考音频 / 参考视频条件。
        std::vector<sd::dgl::ops::AudioReadResult> ref_audio_holds;
        std::vector<sd::dgl::ops::VideoReadResult> ref_video_holds;
        if (vok && (!ref_images.empty() || !ref_audios.empty() || !ref_videos.empty())) {
            vok = bind_reference_images(vopt, ref_images) &&
                  bind_reference_audios(vopt, ref_audios, ref_audio_holds) &&
                  bind_reference_videos(vopt, ref_videos, ref_video_holds);
        }
        if (!vok) {
            sni_opt_free(vopt);
            return HT_ERR_ARG;
        }

        ProgressCtx pc{h, cb, ctx_id, user};
        sni_result_t * vresult = nullptr;
        sni_set_generation_progress_callback(h->ctx, progress_bridge, &pc);
        const sni_status_t vst = sni_generate_video(h->ctx, vopt, &vresult);
        sni_set_generation_progress_callback(h->ctx, nullptr, nullptr);
        sni_opt_free(vopt);
        if (vst != SNI_STATUS_OK || vresult == nullptr) {
            const std::string msg = sni_error_text();
            set_error("ht_image_generate: %s", msg.c_str());
            sni_result_free(vresult);
            return result_rc(h, vst);
        }
        const sni_video_t * video = sni_result_get_video(vresult);
        if (video == nullptr || video->data == nullptr) {
            set_error("ht_image_generate: 视频结果为空: %s", sni_error_text().c_str());
            sni_result_free(vresult);
            return HT_ERR_FATAL;
        }
        const int vw   = static_cast<int>(sni_tensor_dim(video->data, 1));
        const int vh   = static_cast<int>(sni_tensor_dim(video->data, 2));
        const int vt   = static_cast<int>(sni_tensor_dim(video->data, 3));
        const int vfps = video->fps > 0 ? video->fps : out_fps;
        sd::dgl::ops::VideoSaveOptions save{};
        save.fps_num = vfps;
        const bool lossless_rgb = video_codec == "rgb";
        save.jpeg    = !lossless_rgb;
        save.quality = static_cast<int>(video_quality);
        save.pcm16   = !lossless_rgb;
        try {
            bool has_audio = false;
            if (!lossless_rgb && video->audio.data != nullptr && video->audio.sample_rate > 0) {
                save.audio = sd::dgl::ops::copy_audio(
                    sd::dgl::ops::audio_view(*video->audio.data, video->audio.sample_rate));
                has_audio = save.audio.samples && save.audio.samples->bytes > 0;
            }
            std::vector<uint8_t> avi = sd::dgl::ops::encode_avi(*video->data, save);
            const auto elapsed = std::chrono::duration_cast<std::chrono::milliseconds>(Clock::now() - started).count();
            nlohmann::json out;
            out["video_b64"]  = base64_encode(avi.data(), avi.size());
            out["mime"]       = "video/x-msvideo";
            out["width"]      = vw;
            out["height"]     = vh;
            out["frames"]     = vt;
            out["fps"]        = vfps;
            out["has_audio"]  = has_audio;
            out["seed"]       = seed;
            out["elapsed_ms"] = elapsed;
            *out_json = dup_cstr(out.dump());
            sni_result_free(vresult);
            return HT_OK;
        } catch (const std::exception & e) {
            set_error("ht_image_generate: 视频编码失败: %s", e.what());
            sni_result_free(vresult);
            return HT_ERR_INTERNAL;
        }
    }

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
