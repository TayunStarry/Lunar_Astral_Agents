// Selenode 核心文本运行时（selenode_runtime.dll）的 C ABI 实现。
//
// 只做 JSON 编解码、句柄生命周期与并发串行化；模型选择与推理全部走
// channel/model 层，不直接出现 sn 或具体模型族的权重逻辑。
#include "selenode_runtime.h"

#include "foundation/backend.h"
#include "kvstore/kv_policy.h"
#include "kvstore/kv_stats.h"
#include "kvstore/kv_store.h"
#include "media/media.h"
#include "model/model_factory.h"
#include "model/gemma4.h"
#include "model/qwen3.h"
#include "model/qwen35.h"
#include "model/qwen3asr_audio.h"

#include "nlohmann/json.hpp"

#include <algorithm>
#include <array>
#include <atomic>
#include <cctype>
#include <chrono>
#include <cmath>
#include <cstdarg>
#include <cstdio>
#include <cstring>
#include <functional>
#include <mutex>
#include <string>
#include <unordered_map>
#include <vector>

// 能力句柄与入口：各能力模块在独立命名空间内实现，主库统一分派。
struct img_handle;
struct qwen_handle;
struct omni_handle;
struct music_handle;
struct align_handle;

namespace imgcap {
int32_t ht_init(const char *cfg_json);
void ht_shutdown();
void ht_set_log_callback(ht_stream_cb cb, void *user);
int32_t ht_load_model(const char *id, const char *params_json,
                      ::img_handle **out);
int32_t ht_unload_model(::img_handle *h);
int32_t ht_cancel(::img_handle *h);
int32_t ht_last_error(char *buf, int32_t len);
int32_t ht_image_generate(::img_handle *h, const char *req_json,
                          ht_stream_cb cb, uint32_t ctx_id, void *user,
                          char **out_json);
int32_t ht_image_upscale(::img_handle *h, const char *req_json,
                         char **out_json);
} // namespace imgcap

namespace qwenspeech {
int32_t ht_load_model(const char *id, const char *params_json,
                      ::qwen_handle **out);
int32_t ht_unload_model(::qwen_handle *h);
int32_t ht_last_error(char *buf, int32_t len);
int32_t ht_speech_synthesize(::qwen_handle *h, const char *req_json,
                             char **out_json);
int32_t ht_speech_languages(::qwen_handle *h, char **out_json);
int32_t ht_speech_version(::qwen_handle *h, char **out_json);
} // namespace qwenspeech

namespace omnispeech {
void ht_set_log_callback(ht_stream_cb cb, void *user);
int32_t ht_load_model(const char *id, const char *params_json,
                      ::omni_handle **out);
int32_t ht_unload_model(::omni_handle *h);
int32_t ht_last_error(char *buf, int32_t len);
int32_t ht_speech_synthesize(::omni_handle *h, const char *req_json,
                             char **out_json);
int32_t ht_speech_languages(::omni_handle *h, char **out_json);
int32_t ht_speech_version(::omni_handle *h, char **out_json);
} // namespace omnispeech

namespace musiccap {
int32_t ht_load_model(const char *id, const char *params_json,
                      ::music_handle **out);
int32_t ht_unload_model(::music_handle *h);
int32_t ht_cancel(::music_handle *h);
int32_t ht_last_error(char *buf, int32_t len);
int32_t ht_music_generate(::music_handle *h, const char *req_json,
                          ht_stream_cb cb, uint32_t ctx_id, void *user,
                          char **out_json);
} // namespace musiccap

namespace aligncap {
int32_t ht_load_model(const char *id, const char *params_json,
                      ::align_handle **out);
int32_t ht_unload_model(::align_handle *h);
int32_t ht_last_error(char *buf, int32_t len);
int32_t ht_align(::align_handle *h, const char *req_json, char **out_json);
} // namespace aligncap

namespace separatecap {
struct separate_handle;
int32_t ht_load_model(const char *id, const char *params_json,
                      separate_handle **out);
int32_t ht_unload_model(separate_handle *h);
int32_t ht_cancel(separate_handle *h);
int32_t ht_last_error(char *buf, int32_t len);
int32_t ht_separate(separate_handle *h, const char *req_json, char **out_json);
} // namespace separatecap

// 单个媒体的视觉嵌入缓存：历史图片每个回合都会随 messages 原样重发，而 KV 快照
// 恢复后并不需要重新编码，重新编码（CPU 视觉塔一张 1024×1024 约 16 秒）纯属重复开销。
// 键由媒体来源与影响像素的参数组成：项目里的图片 URL 指向内容寻址的
// multimedia/<hash>.<ext> 实体，路径不同即内容不同，同一 URL 的像素不变。
// 命中时连解码（LoadFrames）都跳过，直接复用上次编码好的嵌入与内容指纹。
struct MediaEmbeddingCache {
  struct Entry {
    uint64_t content_hash = 0;
    std::vector<selenode::channel::MediaEmbedding> frames;
    int64_t bytes = 0;
    uint64_t used = 0;
  };

  static constexpr int64_t kMaxBytes = 384LL << 20;
  static constexpr size_t kMaxEntries = 64;

  std::unordered_map<std::string, Entry> entries;
  int64_t bytes = 0;
  uint64_t clock = 0;

  bool take(const std::string &key, Entry *out) {
    const auto it = entries.find(key);
    if (it == entries.end()) {
      return false;
    }
    it->second.used = ++clock;
    *out = it->second;
    return true;
  }

  void put(const std::string &key, const Entry &entry) {
    Entry copy = entry;
    copy.used = ++clock;
    bytes += copy.bytes;
    const auto old = entries.find(key);
    if (old != entries.end()) {
      bytes -= old->second.bytes;
      old->second = std::move(copy);
    } else {
      entries.emplace(key, std::move(copy));
    }
    while (!entries.empty() && (bytes > kMaxBytes || entries.size() > kMaxEntries)) {
      auto victim = entries.begin();
      for (auto i = entries.begin(); i != entries.end(); ++i) {
        if (i->second.used < victim->second.used) {
          victim = i;
        }
      }
      bytes -= victim->second.bytes;
      entries.erase(victim);
    }
  }
};

struct ht_handle {
  enum class Kind {
    Text,
    Image,
    QwenSpeech,
    OmniSpeech,
    Music,
    Align,
    Separate
  };

  std::string id;
  Kind kind = Kind::Text;
  void *capability = nullptr; // 图像 / 语音 / 音乐 / 对齐的专用句柄

  std::unique_ptr<selenode::channel::TextChannel> model;
  // 工具模型（kind=tool / priori_routing）在同一句柄内懒加载的人声分离子能力；
  // 复用该工具模型的单文件权重与线程配置，不再需要独立 separate 模型条目。
  separatecap::separate_handle *spleeter = nullptr;
  std::mutex mu;
  std::atomic<bool> loaded{false};
  std::atomic<bool> cancel{false};
  selenode::channel::LoadConfig params;
  std::string backend = "cpu";
  // 带图请求的视觉嵌入缓存（句柄生命周期内有效，ht_chat 由 h->mu 串行持有）。
  MediaEmbeddingCache media_cache;
};

namespace {

using nlohmann::json;

std::mutex g_error_mu;
std::string g_last_error;

std::mutex g_handles_mu;
std::unordered_map<std::string, ht_handle *> g_handles;

std::vector<std::string> g_hot_agents;
std::mutex g_hot_mu;

std::atomic<ht_stream_cb> g_log_cb{nullptr};
std::atomic<void *> g_log_user{nullptr};

void set_error(const char *fmt, ...) {
  char buf[2048];
  va_list ap;
  va_start(ap, fmt);
  std::vsnprintf(buf, sizeof(buf), fmt, ap);
  va_end(ap);
  std::lock_guard<std::mutex> lk(g_error_mu);
  g_last_error = buf;
}

std::string last_error_text() {
  std::lock_guard<std::mutex> lk(g_error_mu);
  return g_last_error;
}

// 能力模块各有自己的错误槽；装载失败时把它的错误原文搬进统一错误槽。
template <typename Fn> void adopt_capability_error(Fn read_error) {
  char buf[2048];
  buf[0] = '\0';
  read_error(buf, static_cast<int32_t>(sizeof(buf)));
  if (buf[0] != '\0') {
    set_error("%s", buf);
  }
}

char *dup_cstr(const std::string &text) {
  char *p = new char[text.size() + 1];
  std::memcpy(p, text.data(), text.size());
  p[text.size()] = '\0';
  return p;
}

std::string base64_encode(const std::vector<uint8_t> &data) {
  static const char table[] =
      "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/";
  std::string out;
  out.reserve((data.size() + 2) / 3 * 4);
  size_t i = 0;
  for (; i + 3 <= data.size(); i += 3) {
    const uint32_t v = (static_cast<uint32_t>(data[i]) << 16) |
                       (static_cast<uint32_t>(data[i + 1]) << 8) | data[i + 2];
    out.push_back(table[(v >> 18) & 0x3F]);
    out.push_back(table[(v >> 12) & 0x3F]);
    out.push_back(table[(v >> 6) & 0x3F]);
    out.push_back(table[v & 0x3F]);
  }
  const size_t rest = data.size() - i;
  if (rest == 1) {
    const uint32_t v = static_cast<uint32_t>(data[i]) << 16;
    out.push_back(table[(v >> 18) & 0x3F]);
    out.push_back(table[(v >> 12) & 0x3F]);
    out.append("==");
  } else if (rest == 2) {
    const uint32_t v = (static_cast<uint32_t>(data[i]) << 16) |
                       (static_cast<uint32_t>(data[i + 1]) << 8);
    out.push_back(table[(v >> 18) & 0x3F]);
    out.push_back(table[(v >> 12) & 0x3F]);
    out.push_back(table[(v >> 6) & 0x3F]);
    out.push_back('=');
  }
  return out;
}

bool base64_decode(const std::string &in, std::vector<uint8_t> *out) {
  static const auto table = [] {
    std::array<int8_t, 256> t{};
    t.fill(-1);
    const char *alphabet =
        "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/";
    for (int i = 0; i < 64; ++i) {
      t[static_cast<size_t>(alphabet[i])] = static_cast<int8_t>(i);
    }
    return t;
  }();
  out->clear();
  out->reserve(in.size() / 4 * 3);
  uint32_t acc = 0;
  int bits = 0;
  for (const char ch : in) {
    const int8_t v = table[static_cast<uint8_t>(ch)];
    if (v < 0) {
      if (ch == '=') {
        break;
      }
      continue; // 忽略换行与空白
    }
    acc = (acc << 6) | static_cast<uint32_t>(v);
    bits += 6;
    if (bits >= 8) {
      bits -= 8;
      out->push_back(static_cast<uint8_t>((acc >> bits) & 0xFF));
    }
  }
  return !out->empty();
}

int32_t to_rc(selenode::channel::StatusCode code) {
  using selenode::channel::StatusCode;
  switch (code) {
  case StatusCode::Ok:
    return HT_OK;
  case StatusCode::InvalidArgument:
    return HT_ERR_ARG;
  case StatusCode::NotLoaded:
    return HT_ERR_NOT_LOADED;
  case StatusCode::Unsupported:
    return HT_ERR_UNSUPPORTED;
  case StatusCode::Backend:
    return HT_ERR_BACKEND;
  case StatusCode::Internal:
    return HT_ERR_INTERNAL;
  case StatusCode::Canceled:
    return HT_ERR_CANCELED;
  }
  return HT_ERR_INTERNAL;
}

ht_handle *find_handle(const std::string &id) {
  std::lock_guard<std::mutex> lk(g_handles_mu);
  const auto it = g_handles.find(id);
  return it == g_handles.end() ? nullptr : it->second;
}

void unregister_handle(ht_handle *handle) {
  {
    std::lock_guard<std::mutex> lk(g_handles_mu);
    g_handles.erase(handle->id);
  }
  delete handle;
}

bool get_string(const json &j, const char *key, std::string &out) {
  const auto it = j.find(key);
  if (it == j.end() || !it->is_string()) {
    return false;
  }
  out = it->get<std::string>();
  return true;
}

int32_t get_int(const json &j, const char *key, int32_t fallback) {
  const auto it = j.find(key);
  if (it == j.end()) {
    return fallback;
  }
  if (it->is_number_integer()) {
    return it->get<int32_t>();
  }
  if (it->is_number_unsigned()) {
    return static_cast<int32_t>(it->get<uint64_t>());
  }
  if (it->is_number_float()) {
    return static_cast<int32_t>(it->get<double>());
  }
  return fallback;
}

float get_float(const json &j, const char *key, float fallback) {
  const auto it = j.find(key);
  if (it == j.end() || !it->is_number()) {
    return fallback;
  }
  return static_cast<float>(it->get<double>());
}

bool get_bool(const json &j, const char *key, bool fallback) {
  const auto it = j.find(key);
  return it == j.end() || !it->is_boolean() ? fallback : it->get<bool>();
}

// 请求级采样参数：请求里出现的字段覆盖模型默认值，未出现的沿用 models.yaml 的
// sampling 配置。
void parse_sampling(const json &req,
                    const selenode::channel::SamplingConfig &base,
                    selenode::channel::SamplingConfig *out) {
  *out = base;
  const auto number = [&req](const char *key, float *dst) {
    const auto it = req.find(key);
    if (it != req.end() && it->is_number()) {
      *dst = static_cast<float>(it->get<double>());
    }
  };
  number("temperature", &out->temperature);
  number("top_p", &out->top_p);
  number("min_p", &out->min_p);
  number("repeat_penalty", &out->repeat_penalty);
  number("presence_penalty", &out->presence_penalty);
  number("frequency_penalty", &out->frequency_penalty);
  const auto integer = [&req](const char *key, int *dst) {
    const auto it = req.find(key);
    if (it != req.end() && it->is_number()) {
      *dst = it->get<int>();
    }
  };
  integer("top_k", &out->top_k);
  const auto it_seed = req.find("seed");
  if (it_seed != req.end() && it_seed->is_number()) {
    out->seed = static_cast<uint32_t>(it_seed->get<int64_t>());
  }

  if (out->temperature < 0.0f) {
    out->temperature = 0.0f;
  }
  if (out->top_p <= 0.0f || out->top_p > 1.0f) {
    out->top_p = 0.95f;
  }
  if (out->top_k < 0) {
    out->top_k = 0;
  }
  if (out->min_p < 0.0f || out->min_p > 1.0f) {
    out->min_p = 0.0f;
  }
  if (out->repeat_penalty <= 0.0f) {
    out->repeat_penalty = 1.0f;
  }
}

// 字符串或字符串数组字段；其它类型忽略。
void get_string_list(const json &j, const char *key,
                     std::vector<std::string> *out) {
  const auto it = j.find(key);
  if (it == j.end()) {
    return;
  }
  if (it->is_string()) {
    out->push_back(it->get<std::string>());
    return;
  }
  if (!it->is_array()) {
    return;
  }
  for (const auto &item : *it) {
    if (item.is_string()) {
      out->push_back(item.get<std::string>());
    }
  }
}

// 图文/音频消息的占位：模板渲染后按对应字符串切成文本段与媒体块。
constexpr char kMediaMarker[] = "<__media__>";
constexpr char kAudioMarker[] = "<__audio__>";

// 单个媒体请求：来源地址 + 叠印句柄 + 视频/动图时间窗。
// 尺寸、帧数与帧率全部由媒体层按内容自动定档，这里不接受补丁式参数。
enum class PartKind { Image, Video, Audio };

struct MediaPart {
  PartKind kind = PartKind::Image;
  std::string url;
  std::string handle;
  double start = 0.0;
  double end = 0.0;
  // image_url.detail = "low"：视觉细节档位，媒体层按缩略图档（长边 512）缩放。
  bool low_detail = false;
};

// 从 image / image_url / input_image / video / audio_url / input_audio
// 片段读取来源地址、句柄与时间窗。音频 base64 在读取阶段转成 data URI，
// 后续复用媒体层的 data URI 落盘与 FFmpeg 解码能力。
bool read_media_part(const json &part, MediaPart *out, std::string *error) {
  const std::string type = part.value("type", "");
  const bool audio_url = type == "audio_url";
  const bool input_audio = type == "input_audio";
  out->kind = type == "video" ? PartKind::Video
                              : ((audio_url || input_audio) ? PartKind::Audio
                                                            : PartKind::Image);
  const bool openAIImage = type == "image_url" || type == "input_image";
  const char *key = out->kind == PartKind::Video
                        ? "video"
                        : (out->kind == PartKind::Audio
                               ? (input_audio ? "input_audio" : "audio_url")
                               : (openAIImage ? "image_url" : "image"));
  const json *payload = nullptr;
  const auto it = part.find(key);
  if (it != part.end()) {
    payload = &*it;
  } else if (out->kind == PartKind::Image) {
    const auto data = part.find("data");
    if (data != part.end()) {
      payload = &*data;
    }
  }
  if (payload == nullptr) {
    *error = input_audio ? "input_audio 片段缺少 input_audio 载荷"
                         : "媒体内容片段缺少地址";
    return false;
  }
  if (input_audio) {
    if (!payload->is_object()) {
      *error = "input_audio 载荷必须是对象";
      return false;
    }
    std::string data;
    if (!get_string(*payload, "data", data) || data.empty()) {
      *error = "input_audio.data 必须是非空 base64 字符串";
      return false;
    }
    std::vector<uint8_t> decoded;
    if (!base64_decode(data, &decoded)) {
      *error = "input_audio.data base64 解码失败";
      return false;
    }
    out->url = "data:application/octet-stream;base64," + data;
  } else if (payload->is_string()) {
    out->url = payload->get<std::string>();
  } else if (payload->is_object()) {
    if (!get_string(*payload, "url", out->url) || out->url.empty()) {
      *error = "媒体内容片段缺少地址";
      return false;
    }
    get_string(*payload, "handle", out->handle);
    std::string detail;
    get_string(*payload, "detail", detail);
    std::transform(detail.begin(), detail.end(), detail.begin(),
                   [](unsigned char ch) { return static_cast<char>(std::tolower(ch)); });
    out->low_detail = detail == "low";
    if (payload->contains("start") && (*payload)["start"].is_number()) {
      out->start = (*payload)["start"].get<double>();
    }
    if (payload->contains("end") && (*payload)["end"].is_number()) {
      out->end = (*payload)["end"].get<double>();
    }
  } else {
    *error = "媒体内容片段的地址必须是字符串或对象";
    return false;
  }
  if (out->url.empty()) {
    *error = "媒体内容片段缺少地址";
    return false;
  }
  if (out->kind == PartKind::Audio) {
    std::string lower = out->url;
    std::transform(lower.begin(), lower.end(), lower.begin(),
                   [](unsigned char ch) { return static_cast<char>(std::tolower(ch)); });
    const bool known_scheme =
        lower.rfind("data:", 0) == 0 || lower.rfind("file://", 0) == 0 ||
        lower.rfind("http://", 0) == 0 || lower.rfind("https://", 0) == 0;
    const size_t colon = out->url.find(':');
    const bool windows_drive =
        colon == 1 && out->url.size() > 2 &&
        std::isalpha(static_cast<unsigned char>(out->url[0])) != 0 &&
        (out->url[2] == '\\' || out->url[2] == '/');
    const bool uri_scheme =
        colon != std::string::npos && colon > 0 && !windows_drive;
    if (!known_scheme && (uri_scheme || out->url[0] == '@')) {
      *error = "不支持的音频资源句柄或协议；请提供 data:audio/*、file:/// 或 HTTP(S) URL";
      return false;
    }
  }
  if (out->handle.empty()) {
    get_string(part, "handle", out->handle);
  }
  if (part.contains("start") && part["start"].is_number()) {
    out->start = part["start"].get<double>();
  }
  if (part.contains("end") && part["end"].is_number()) {
    out->end = part["end"].get<double>();
  }
  return true;
}

// 把 messages 的 content 规整成字符串：数组时拼接 text 片段，媒体片段改写为
// 媒体标记并媒体来源按出现顺序收集到 media。
bool normalize_messages(const json &req, json *out,
                        std::vector<MediaPart> *media, std::string *error) {
  const auto it = req.find("messages");
  if (it == req.end() || !it->is_array() || it->empty()) {
    *error = "messages 必须是非空数组";
    return false;
  }
  json messages = json::array();
  for (const auto &raw : *it) {
    if (!raw.is_object()) {
      *error = "messages 元素必须是对象";
      return false;
    }
    json msg = raw;
    const auto content = raw.find("content");
    if (content == raw.end() || content->is_null()) {
      msg["content"] = "";
    } else if (content->is_string()) {
      // 保持原文。
    } else if (content->is_array()) {
      std::string text;
      for (const auto &part : *content) {
        if (!part.is_object()) {
          continue;
        }
        const std::string type = part.value("type", "");
        if (type == "text" || type == "input_text") {
          text += part.value("text", "");
          continue;
        }
        if (type != "image" && type != "image_url" && type != "input_image" &&
            type != "video" && type != "audio_url" && type != "input_audio") {
          // 静默跳过等于让模型对着看不见的画面编故事：疑似媒体的未知类型直接报错。
          const bool looks_media =
              type.find("image") != std::string::npos ||
              type.find("video") != std::string::npos ||
              type.find("audio") != std::string::npos ||
              type.find("file") != std::string::npos;
          if (looks_media) {
            *error = "未知媒体内容片段类型: " + type;
            return false;
          }
          continue;
        }
        MediaPart item;
        std::string part_error;
        if (!read_media_part(part, &item, &part_error)) {
          *error = part_error;
          return false;
        }
        const bool is_audio = item.kind == PartKind::Audio;
        media->push_back(std::move(item));
        text += is_audio ? kAudioMarker : kMediaMarker;
      }
      msg["content"] = text;
    } else {
      *error = "content 必须是字符串或内容片段数组";
      return false;
    }
    if (!msg.contains("role") || !msg["role"].is_string()) {
      msg["role"] = "user";
    }
    // 工具调用的 arguments 在 OpenAI 线上格式里是 JSON
    // 字符串，模板要的是结构化对象 （Qwen 系直接拿 arguments 逐个展开成
    // <parameter=...>），这里统一解析一次；
    // 空串给空对象，解析不了的原样留给模板。
    const auto calls = msg.find("tool_calls");
    if (calls != msg.end() && calls->is_array()) {
      for (auto &call : *calls) {
        if (!call.is_object())
          continue;
        auto fn = call.find("function");
        if (fn == call.end() || !fn->is_object())
          continue;
        auto args = fn->find("arguments");
        if (args == fn->end() || !args->is_string())
          continue;
        const std::string text = args->get<std::string>();
        if (text.empty()) {
          *args = json::object();
          continue;
        }
        try {
          json parsed = json::parse(text);
          if (parsed.is_object())
            *args = std::move(parsed);
        } catch (const std::exception &) {
          // 不是 JSON 对象就保持字符串。
        }
      }
    }
    messages.push_back(std::move(msg));
  }
  *out = std::move(messages);
  return true;
}

// 从 text 头部取出可安全下发的 UTF-8 片段：只保留完整、合法的序列，
// 半截序列留给下一次 push；非法字节直接跳过（JSON 与流式输出都要求合法
// UTF-8）。 consumed 返回对应消耗的输入字节数。
std::string utf8_clean_prefix(const std::string &text, size_t limit,
                              size_t *consumed) {
  std::string out;
  size_t pos = 0;
  while (pos < text.size() && pos < limit) {
    const unsigned char c = static_cast<unsigned char>(text[pos]);
    size_t len = 1;
    bool valid = true;
    if (c < 0x80) {
      len = 1;
    } else if (c >= 0xC2 && c <= 0xDF) {
      len = 2;
    } else if (c >= 0xE0 && c <= 0xEF) {
      len = 3;
    } else if (c >= 0xF0 && c <= 0xF4) {
      len = 4;
    } else {
      ++pos;
      continue;
    }
    if (pos + len > text.size() || pos + len > limit) {
      break;
    }
    if (len >= 2) {
      const unsigned char c1 = static_cast<unsigned char>(text[pos + 1]);
      if ((c1 & 0xC0) != 0x80) {
        valid = false;
      } else if (c == 0xE0 && c1 < 0xA0) {
        valid = false;
      } else if (c == 0xED && c1 > 0x9F) {
        valid = false;
      } else if (c == 0xF0 && c1 < 0x90) {
        valid = false;
      } else if (c == 0xF4 && c1 > 0x8F) {
        valid = false;
      }
    }
    if (valid && len >= 3) {
      const unsigned char c2 = static_cast<unsigned char>(text[pos + 2]);
      if ((c2 & 0xC0) != 0x80) {
        valid = false;
      }
    }
    if (valid && len >= 4) {
      const unsigned char c3 = static_cast<unsigned char>(text[pos + 3]);
      if ((c3 & 0xC0) != 0x80) {
        valid = false;
      }
    }
    if (!valid) {
      ++pos;
      continue;
    }
    out.append(text, pos, len);
    pos += len;
  }
  if (consumed != nullptr) {
    *consumed = pos;
  }
  return out;
}

std::string trim_ascii_ws(std::string s) {
  const char *ws = " \t\r\n";
  const size_t first = s.find_first_not_of(ws);
  if (first == std::string::npos) {
    return std::string();
  }
  const size_t last = s.find_last_not_of(ws);
  return s.substr(first, last - first + 1);
}

// 解析一个 <tool_call> 内容块（Qwen 系为 {"name":..., "arguments":...}）。
// Gemma 系的工具调用体是声明式语法：call:name{key:<|"|>值<|"|>,...}。
// 这里把它转成 JSON 对象，供 parse_tool_call_block 统一成 OpenAI 形状。
bool gemma_value_to_json(const std::string &s, size_t *pos, json *out);

bool gemma_skip_ws(const std::string &s, size_t *pos) {
  while (*pos < s.size() && (s[*pos] == ' ' || s[*pos] == '\t' ||
                             s[*pos] == '\n' || s[*pos] == '\r')) {
    ++*pos;
  }
  return *pos < s.size();
}

bool gemma_string_to_json(const std::string &s, size_t *pos, json *out) {
  static constexpr const char *kQuote = "<|\"|>";
  const size_t qlen = std::strlen(kQuote);
  if (s.compare(*pos, qlen, kQuote) != 0) {
    return false;
  }
  const size_t end = s.find(kQuote, *pos + qlen);
  if (end == std::string::npos) {
    return false;
  }
  *out = s.substr(*pos + qlen, end - *pos - qlen);
  *pos = end + qlen;
  return true;
}

bool gemma_value_to_json(const std::string &s, size_t *pos, json *out) {
  if (!gemma_skip_ws(s, pos)) {
    return false;
  }
  const char c = s[*pos];
  if (c == '{') {
    ++*pos;
    json obj = json::object();
    while (true) {
      if (!gemma_skip_ws(s, pos)) {
        return false;
      }
      if (s[*pos] == '}') {
        ++*pos;
        break;
      }
      std::string key;
      json key_json;
      if (gemma_string_to_json(s, pos, &key_json)) {
        key = key_json.get<std::string>();
      } else {
        const size_t start = *pos;
        while (*pos < s.size() && s[*pos] != ':' && s[*pos] != '}') {
          ++*pos;
        }
        key = trim_ascii_ws(s.substr(start, *pos - start));
      }
      gemma_skip_ws(s, pos);
      if (*pos < s.size() && s[*pos] == ':') {
        ++*pos;
      }
      json value;
      if (!gemma_value_to_json(s, pos, &value)) {
        return false;
      }
      if (!key.empty()) {
        obj[key] = std::move(value);
      }
      gemma_skip_ws(s, pos);
      if (*pos < s.size() && s[*pos] == ',') {
        ++*pos;
      }
    }
    *out = std::move(obj);
    return true;
  }
  if (c == '[') {
    ++*pos;
    json arr = json::array();
    while (true) {
      if (!gemma_skip_ws(s, pos)) {
        return false;
      }
      if (s[*pos] == ']') {
        ++*pos;
        break;
      }
      json value;
      if (!gemma_value_to_json(s, pos, &value)) {
        return false;
      }
      arr.push_back(std::move(value));
      gemma_skip_ws(s, pos);
      if (*pos < s.size() && s[*pos] == ',') {
        ++*pos;
      }
    }
    *out = std::move(arr);
    return true;
  }
  if (s.compare(*pos, 5, "<|\"|>") == 0) {
    return gemma_string_to_json(s, pos, out);
  }
  const size_t start = *pos;
  while (*pos < s.size()) {
    const char ch = s[*pos];
    if (ch == ',' || ch == '}' || ch == ']') {
      break;
    }
    ++*pos;
  }
  const std::string token = trim_ascii_ws(s.substr(start, *pos - start));
  if (token.empty()) {
    return false;
  }
  if (token == "true" || token == "false") {
    *out = token == "true";
    return true;
  }
  try {
    size_t used = 0;
    const double number = std::stod(token, &used);
    if (used == token.size()) {
      *out = number;
      return true;
    }
  } catch (const std::exception &) {
    // 落到下面的裸标识符：按字符串处理。
  }
  // 模型会把历史里的 JSON 参数照抄回来（"key":"值"），这里去掉成对的引号，
  // 否则引号会作为值的一部分进入工具参数。
  if (token.size() >= 2 && token.front() == '"' && token.back() == '"') {
    try {
      *out = json::parse(token).get<std::string>();
      return true;
    } catch (const std::exception &) {
      // 不是合法 JSON 字符串就按原文保留。
    }
  }
  *out = token;
  return true;
}

// parse_gemma_tool_call 解析 call:name{...}；name
// 允许带命名空间（取最后一段）。
bool parse_gemma_tool_call(const std::string &raw, int index, json *out) {
  const std::string body = trim_ascii_ws(raw);
  if (body.compare(0, 5, "call:") != 0) {
    return false;
  }
  const size_t brace = body.find('{');
  if (brace == std::string::npos) {
    return false;
  }
  std::string name = trim_ascii_ws(body.substr(5, brace - 5));
  const size_t colon = name.rfind(':');
  if (colon != std::string::npos) {
    name = name.substr(colon + 1);
  }
  if (name.empty()) {
    return false;
  }
  size_t pos = brace;
  json args;
  // 模型有时把参数写成标准 JSON（照抄历史里的回放格式）。先按 JSON 解一次，
  // 失败再走 Gemma 的 key:<|"|>值<|"|> 语法。
  bool parsed = false;
  try {
    const json direct = json::parse(body.substr(brace));
    if (direct.is_object()) {
      args = direct;
      parsed = true;
    }
  } catch (const std::exception &) {
    // 不是 JSON，走声明式语法。
  }
  if (!parsed && !gemma_value_to_json(body, &pos, &args)) {
    return false;
  }
  json call;
  call["id"] = "call_" + std::to_string(index);
  call["type"] = "function";
  call["function"]["name"] = name;
  call["function"]["arguments"] = args.dump();
  *out = std::move(call);
  return true;
}

// parse_qwen_tool_call 解析 Qwen 模板写出的声明式工具调用块：
//   <function=名字>
//   <parameter=键>
//   值
//   </parameter>
//   </function>
// 值本身就是该模板写出的 JSON（字符串 / 数组 / 对象 / 数字），能解析就按 JSON
// 下发， 解析不了就按原文当字符串；同名参数出现多次时并成数组。
bool parse_qwen_tool_call(const std::string &raw, int index, json *out) {
  const std::string fn_open = "<function=";
  const size_t fn = raw.find(fn_open);
  if (fn == std::string::npos) {
    return false;
  }
  const size_t name_begin = fn + fn_open.size();
  const size_t name_end = raw.find('>', name_begin);
  if (name_end == std::string::npos) {
    return false;
  }
  const std::string name =
      trim_ascii_ws(raw.substr(name_begin, name_end - name_begin));
  if (name.empty()) {
    return false;
  }
  json args = json::object();
  const std::string p_open = "<parameter=";
  const std::string p_close = "</parameter>";
  size_t pos = name_end + 1;
  for (;;) {
    const size_t open = raw.find(p_open, pos);
    if (open == std::string::npos)
      break;
    const size_t key_begin = open + p_open.size();
    const size_t key_end = raw.find('>', key_begin);
    if (key_end == std::string::npos)
      return false;
    const std::string key =
        trim_ascii_ws(raw.substr(key_begin, key_end - key_begin));
    if (key.empty())
      return false;
    const size_t value_end = raw.find(p_close, key_end + 1);
    if (value_end == std::string::npos)
      return false;
    const std::string value =
        trim_ascii_ws(raw.substr(key_end + 1, value_end - key_end - 1));
    json decoded;
    bool parsed = false;
    if (!value.empty()) {
      try {
        decoded = json::parse(value);
        parsed = true;
      } catch (const std::exception &) {
        // 不是 JSON（纯文本参数）：按原文交出去。
      }
    }
    if (!parsed)
      decoded = value;
    auto it = args.find(key);
    if (it == args.end()) {
      args[key] = decoded;
    } else if (it->is_array()) {
      it->push_back(decoded);
    } else {
      *it = json::array({*it, decoded});
    }
    pos = value_end + p_close.size();
  }
  json call;
  call["id"] = "call_" + std::to_string(index);
  call["type"] = "function";
  call["function"]["name"] = name;
  call["function"]["arguments"] = args.dump();
  *out = std::move(call);
  return true;
}

bool parse_tool_call_block(const std::string &raw, int index, json *out) {
  std::string body = trim_ascii_ws(raw);
  if (body.empty()) {
    return false;
  }
  // Qwen 系的声明式工具调用先认掉：它不是 JSON，按 JSON 兜底会把整次调用丢掉，
  // 上层只能拿到空正文。
  if (parse_qwen_tool_call(body, index, out)) {
    return true;
  }
  // 容忍 JSON 前后夹带说明文字：截取第一个 { 到最后一个 }。
  if (body.front() != '{') {
    // Gemma 系声明式语法优先，避免把 call:name{...} 当成坏 JSON 丢掉。
    if (parse_gemma_tool_call(body, index, out)) {
      return true;
    }
    const size_t begin = body.find('{');
    const size_t end = body.rfind('}');
    if (begin == std::string::npos || end == std::string::npos ||
        end <= begin) {
      return false;
    }
    body = body.substr(begin, end - begin + 1);
  }
  json obj;
  try {
    obj = json::parse(body);
  } catch (const std::exception &) {
    return false;
  }
  if (!obj.is_object() || !obj.contains("name") || !obj["name"].is_string()) {
    return false;
  }
  const std::string name = obj["name"].get<std::string>();
  if (name.empty()) {
    return false;
  }
  std::string arguments = "{}";
  if (obj.contains("arguments")) {
    arguments = obj["arguments"].is_string()
                    ? obj["arguments"].get<std::string>()
                    : obj["arguments"].dump();
  }
  json call;
  call["id"] = "call_" + std::to_string(index);
  call["type"] = "function";
  call["function"]["name"] = name;
  call["function"]["arguments"] = arguments;
  *out = std::move(call);
  return true;
}

// 工具调用过滤器：把工具调用标记块从流式正文中剥离并累积，
// 供 ht_chat 在结束时解析成 tool_calls；标记本身不下发给调用方。
//
// 两套标记：Qwen 系的 <tool_call>…</tool_call>（JSON 体），
// Gemma 系的 <|tool_call>…<tool_call|>（call:name{...} 声明式体）。
// 另外吞掉模型自造的
// <|tool_response>…<tool_response|>（那是它替工具编的回复，不该出现在正文）。
class ToolCallFilter {
public:
  struct Marker {
    const char *open;
    const char *close;
  };
  static const Marker *markers() {
    static const Marker list[] = {
        {"<tool_call>", "</tool_call>"},
        {"<|tool_call>", "<tool_call|>"},
        {"<|tool_response>", "<tool_response|>"},
    };
    return list;
  }
  static size_t marker_count() { return 3; }

  template <typename Emit>
  void feed(const std::string &chunk, bool flush, Emit &emit) {
    if (done_) {
      return;
    }
    buf_ += chunk;
    process(flush, emit);
    if (flush) {
      done_ = true;
    }
  }

  std::vector<std::string> take_calls() {
    std::vector<std::string> out;
    out.swap(calls_);
    return out;
  }

private:
  template <typename Emit> void process(bool flush, Emit &emit) {
    while (true) {
      if (!in_tool_) {
        size_t best = std::string::npos;
        int which = -1;
        for (size_t i = 0; i < marker_count(); ++i) {
          const size_t pos = buf_.find(markers()[i].open);
          if (pos != std::string::npos &&
              (best == std::string::npos || pos < best)) {
            best = pos;
            which = static_cast<int>(i);
          }
        }
        if (which >= 0) {
          if (best > 0) {
            emit(buf_.substr(0, best));
          }
          buf_.erase(0, best + std::strlen(markers()[which].open));
          in_tool_ = true;
          marker_ = which;
          tool_.clear();
          continue;
        }
        if (flush) {
          if (!buf_.empty()) {
            emit(buf_);
          }
          buf_.clear();
          return;
        }
        // 尾部可能是某个开始标记的前半截，先扣住。
        size_t keep = 0;
        for (size_t i = 0; i < marker_count(); ++i) {
          const size_t len = std::strlen(markers()[i].open);
          const size_t max_keep = std::min(buf_.size(), len - 1);
          for (size_t n = max_keep; n > 0; --n) {
            if (buf_.compare(buf_.size() - n, n, markers()[i].open, n) == 0) {
              keep = std::max(keep, n);
              break;
            }
          }
        }
        if (buf_.size() > keep) {
          emit(buf_.substr(0, buf_.size() - keep));
        }
        buf_.erase(0, buf_.size() - keep);
        return;
      }
      const char *close = markers()[marker_].close;
      const size_t pos = buf_.find(close);
      if (pos != std::string::npos) {
        tool_ += buf_.substr(0, pos);
        buf_.erase(0, pos + std::strlen(close));
        if (marker_ != 2) {
          calls_.push_back(tool_);
        }
        tool_.clear();
        in_tool_ = false;
        continue;
      }
      if (flush) {
        // 未闭合：尽力把剩余内容当成一次调用，不当作正文下发。
        if (!buf_.empty()) {
          tool_ += buf_;
          buf_.clear();
        }
        if (!tool_.empty()) {
          if (marker_ != 2) {
            calls_.push_back(tool_);
          }
          tool_.clear();
        }
        in_tool_ = false;
        return;
      }
      tool_ += buf_;
      buf_.clear();
      return;
    }
  }

  std::string buf_;
  std::string tool_;
  std::vector<std::string> calls_;
  bool in_tool_ = false;
  bool done_ = false;
  int marker_ = 0;
};

// 思考通道分流：Gemma4 / Qwen 系模板用 <|channel>thought … <channel|> 或
//  thinking … <｜end▁of▁thinking｜>
//  表示思考段。原生解析器缺失时整段思考会混进正文，
// 这里按标记拆开：思考走 HT_CB_THINK，正文继续进工具调用过滤器。
class ThinkFilter {
public:
  using Markers = selenode::channel::ThinkingMarkers;
  using Sink = std::function<void(const std::string &)>;

  ThinkFilter() : markers_(fallback_markers()) {}
  explicit ThinkFilter(Markers markers) : markers_(std::move(markers)) {
    // 通道没声明（或只声明了一半）时用通用表，保证任何模型都有分界可依。
    if (markers_.begin.empty() || markers_.end.empty()) {
      markers_ = fallback_markers();
    }
  }
  // starts_thinking：提示词已把模型放进思考段（模板预置了未闭合的 <think>），
  // 此时生成内容从第一片起就是思考，直到出现收尾标记。
  ThinkFilter(Markers markers, bool starts_thinking)
      : markers_(std::move(markers)), thinking_(starts_thinking) {
    if (markers_.begin.empty() || markers_.end.empty()) {
      markers_ = fallback_markers();
    }
  }

  // flush 表示生成结束：不再等待更多增量，未闭合的思考段按思考收尾。
  void feed(const std::string &chunk, bool flush, const Sink &on_think,
            const Sink &on_content) {
    if (!chunk.empty()) {
      buf_ += chunk;
    }
    decide(flush, on_think, on_content);
  }

private:
  // 通道没声明标记时用的通用表：覆盖 Qwen
  // 系（<think>）、Gemma4（<|channel>thought）、
  // DeepSeek（begin/end▁of▁thinking）、Harmony（analysis 通道）等常见写法。
  static const Markers &fallback_markers() {
    static const Markers list = {
        {"<think>", "<thinking>", "<|channel>thought",
         "<|channel|>analysis<|message|>", "<|channel|>analysis",
         "<|im_start|>assistant", "assistant\r\n", "assistant\n",
         "thinking\r\n", "thinking\n", "＜｜begin▁of▁thinking｜＞",
         "<|begin_of_thinking|>"},
        {"</think>", "</thinking>", "＜｜end▁of▁thinking｜＞", "",
         "<|end_of_thought|>", "<|end_of_thinking|>", "<channel|>", "<|end|>"},
    };
    return list;
  }

  const Markers &markers() const { return markers_; }

  // 分界标记的最大长度：增量收尾时要留够这么多字节，免得半截标记被提前发出。
  size_t marker_tail() const {
    size_t tail = 0;
    for (const std::string &m : markers_.begin) {
      tail = std::max(tail, m.size());
    }
    for (const std::string &m : markers_.end) {
      tail = std::max(tail, m.size());
    }
    return tail;
  }

  void decide(bool flush, const Sink &on_think, const Sink &on_content) {
    // 状态机逐片推进：思考段按收尾标记终结，正文段继续扫描起始标记——
    // 模型可能「思考→回答→再思考→补充」，不能认定正文后就再不回头。
    for (;;) {
      if (thinking_) {
        size_t best = std::string::npos;
        size_t best_len = 0;
        for (const std::string &m : markers_.end) {
          const size_t pos = buf_.find(m);
          if (pos != std::string::npos &&
              (best == std::string::npos || pos < best)) {
            best = pos;
            best_len = m.size();
          }
        }
        if (best != std::string::npos) {
          emit_think(buf_.substr(0, best), on_think);
          buf_.erase(0, best + best_len);
          trim_leading_newlines(&buf_);
          thinking_ = false;
          decided_ = true;
          continue;
        }
        if (!flush) {
          // 收尾标记可能被增量切断：只保留一个标记长度的尾巴。
          const size_t tail = marker_tail();
          if (buf_.size() > tail) {
            const size_t keep = utf8_prefix_len(buf_, buf_.size() - tail);
            if (keep > 0) {
              emit_think(buf_.substr(0, keep), on_think);
              buf_.erase(0, keep);
            }
          }
          return;
        }
        emit_think(buf_, on_think);
        buf_.clear();
        thinking_ = false;
        decided_ = true;
        return;
      }

      const size_t begin = find_marker(markers_.begin);
      if (begin != std::string::npos) {
        if (begin > 0) {
          emit_content(buf_.substr(0, begin), on_content);
          buf_.erase(0, begin);
        }
        buf_.erase(0, marker_len_at(0, markers_.begin));
        trim_leading_newlines(&buf_);
        thinking_ = true;
        continue;
      }

      if (!decided_) {
        // 开头只出现收尾标记（模板把 <think> 预置在提示词里、模型只吐
        // </think>）： 它之前的内容全是思考。
        const size_t closer = find_marker(markers_.end);
        if (closer != std::string::npos) {
          emit_think(buf_.substr(0, closer), on_think);
          buf_.erase(0, closer + marker_len_at(closer, markers_.end));
          trim_leading_newlines(&buf_);
          decided_ = true;
          continue;
        }
        if (!flush && marker_pending()) {
          return;
        }
        decided_ = true;
        continue;
      }

      if (!flush) {
        // 正文末尾可能是半截标记：留到下一片再判断。
        const size_t keep = pending_tail();
        if (keep >= buf_.size()) {
          return;
        }
        emit_content(buf_.substr(0, buf_.size() - keep), on_content);
        buf_.erase(0, buf_.size() - keep);
        return;
      }
      emit_content(buf_, on_content);
      buf_.clear();
      return;
    }
  }

  // 缓冲中最靠前的标记位置。
  size_t find_marker(const std::vector<std::string> &list) const {
    size_t best = std::string::npos;
    for (const std::string &m : list) {
      const size_t pos = buf_.find(m);
      if (pos != std::string::npos &&
          (best == std::string::npos || pos < best)) {
        best = pos;
      }
    }
    return best;
  }

  // 缓冲中某个位置命中的标记长度（取最长，避免短标记抢先匹配复合标记）。
  size_t marker_len_at(size_t pos, const std::vector<std::string> &list) const {
    size_t len = 0;
    for (const std::string &m : list) {
      if (buf_.compare(pos, m.size(), m) == 0) {
        len = std::max(len, m.size());
      }
    }
    return len;
  }

  // 整个缓冲仍是某个标记的前缀：等下一片再说。
  bool marker_pending() const {
    for (const std::vector<std::string> *list :
         {&markers_.begin, &markers_.end}) {
      for (const std::string &m : *list) {
        if (buf_.size() < m.size() && m.compare(0, buf_.size(), buf_) == 0) {
          return true;
        }
      }
    }
    return false;
  }

  // 缓冲末尾可能是标记开头的最长长度。
  size_t pending_tail() const {
    size_t keep = 0;
    for (const std::vector<std::string> *list :
         {&markers_.begin, &markers_.end}) {
      for (const std::string &m : *list) {
        const size_t max = std::min(m.size() - 1, buf_.size());
        for (size_t len = max; len > keep; --len) {
          if (buf_.compare(buf_.size() - len, len, m, 0, len) == 0) {
            keep = len;
            break;
          }
        }
      }
    }
    return keep;
  }

  static void emit_think(const std::string &text, const Sink &on_think) {
    if (!text.empty()) {
      on_think(text);
    }
  }

  static void emit_content(const std::string &text, const Sink &on_content) {
    if (!text.empty()) {
      on_content(text);
    }
  }

  static void trim_leading_newlines(std::string *text) {
    size_t pos = 0;
    while (pos < text->size() &&
           ((*text)[pos] == '\r' || (*text)[pos] == '\n')) {
      ++pos;
    }
    text->erase(0, pos);
  }

  // 不超过 limit 的最长合法 UTF-8 前缀长度。
  static size_t utf8_prefix_len(const std::string &text, size_t limit) {
    size_t pos = 0;
    while (pos < text.size() && pos < limit) {
      const unsigned char c = static_cast<unsigned char>(text[pos]);
      size_t len = 1;
      if (c >= 0xC2 && c <= 0xDF) {
        len = 2;
      } else if (c >= 0xE0 && c <= 0xEF) {
        len = 3;
      } else if (c >= 0xF0 && c <= 0xF4) {
        len = 4;
      } else if (c >= 0x80) {
        break;
      }
      if (pos + len > limit) {
        break;
      }
      pos += len;
    }
    return pos;
  }

  Markers markers_;
  std::string buf_;
  bool thinking_ = false;
  bool decided_ = false;
};

// 流式正文过滤器：按 UTF-8 边界下发增量，截住 stop 串与半截编码。
class ChatStreamer {
public:
  ChatStreamer(ht_stream_cb cb, uint32_t ctx_id, void *user,
               std::vector<std::string> stops, ThinkFilter::Markers markers,
               bool starts_thinking)
      : cb_(cb), ctx_id_(ctx_id), user_(user), stops_(std::move(stops)),
        think_(std::move(markers), starts_thinking) {
    for (const auto &stop : stops_) {
      if (stop.size() > hold_) {
        hold_ = stop.size();
      }
    }
  }

  // 返回 false 表示停止生成（命中 stop 或回调取消）。
  bool push(const std::string &piece) {
    if (finished_) {
      return false;
    }
    data_ += piece;
    if (!stops_.empty()) {
      size_t best = std::string::npos;
      for (const auto &stop : stops_) {
        if (stop.empty()) {
          continue;
        }
        const size_t pos = data_.find(stop);
        if (pos != std::string::npos && pos < best) {
          best = pos;
        }
      }
      if (best != std::string::npos) {
        size_t used = 0;
        feed_text(utf8_clean_prefix(data_, best, &used));
        flush_filters();
        data_.clear();
        finished_ = true;
        stopped_ = true;
        return false;
      }
    }
    const size_t safe = data_.size() > hold_ ? data_.size() - hold_ : 0;
    if (safe > 0) {
      size_t used = 0;
      const std::string clean = utf8_clean_prefix(data_, safe, &used);
      if (used > 0) {
        feed_text(clean);
        data_.erase(0, used);
      }
    }
    return !canceled_;
  }

  // 生成结束：把剩余完整 UTF-8 全部下发，并结束思考与工具调用累积。
  void finish() {
    if (finished_) {
      return;
    }
    finished_ = true;
    size_t used = 0;
    const std::string clean = utf8_clean_prefix(data_, data_.size(), &used);
    feed_text(clean);
    flush_filters();
    data_.clear();
  }

  bool stopped() const { return stopped_; }
  bool canceled() const { return canceled_; }
  const std::string &text() const { return text_; }
  const std::string &reasoning() const { return reasoning_; }
  std::vector<std::string> take_tool_calls() { return tools_.take_calls(); }

private:
  void feed_text(const std::string &chunk) {
    if (chunk.empty()) {
      return;
    }
    think_.feed(
        chunk, false, [this](const std::string &s) { emit_think(s); },
        [this](const std::string &s) { emit_content(s); });
  }

  void flush_filters() {
    think_.feed(
        std::string(), true, [this](const std::string &s) { emit_think(s); },
        [this](const std::string &s) { emit_content(s); });
    const auto sink = [this](const std::string &s) { emit_token(s); };
    tools_.feed(std::string(), true, sink);
  }

  void emit_think(const std::string &chunk) {
    if (chunk.empty()) {
      return;
    }
    reasoning_ += chunk;
    if (cb_ != nullptr &&
        cb_(ctx_id_, HT_CB_THINK, chunk.data(),
            static_cast<int32_t>(chunk.size()), 0, user_) != 0) {
      canceled_ = true;
    }
  }

  // 正文先过工具调用过滤器，再把非 <tool_call> 的部分下发给调用方。
  void emit_content(const std::string &chunk) {
    if (chunk.empty()) {
      return;
    }
    const auto sink = [this](const std::string &s) { emit_token(s); };
    tools_.feed(chunk, false, sink);
  }

  void emit_token(const std::string &chunk) {
    if (chunk.empty()) {
      return;
    }
    text_ += chunk;
    if (cb_ != nullptr &&
        cb_(ctx_id_, HT_CB_TOKEN, chunk.data(),
            static_cast<int32_t>(chunk.size()), 0, user_) != 0) {
      canceled_ = true;
    }
  }

  ht_stream_cb cb_ = nullptr;
  uint32_t ctx_id_ = 0;
  void *user_ = nullptr;
  std::vector<std::string> stops_;
  size_t hold_ = 0;
  std::string data_;
  std::string text_;
  std::string reasoning_;
  ThinkFilter think_;
  ToolCallFilter tools_;
  bool finished_ = false;
  bool stopped_ = false;
  bool canceled_ = false;
};

} // namespace

extern "C" {

int32_t ht_abi_version(void) { return HT_ABI_VERSION; }

int32_t ht_init(const char *cfg_json) {
  json cfg = json::object();
  if (cfg_json != nullptr && cfg_json[0] != '\0') {
    try {
      cfg = json::parse(cfg_json);
      if (!cfg.is_object()) {
        set_error("ht_init: cfg_json 必须是 JSON 对象");
        return HT_ERR_ARG;
      }
    } catch (const std::exception &e) {
      set_error("ht_init: 解析 cfg_json 失败: %s", e.what());
      return HT_ERR_ARG;
    }
  }
  // 宿主可在首次打开仓库前下发 KV 策略（例如关闭 SSD 持久化或指定数据目录）。
  // 普通 Harness 配置不含该字段，保持默认。
  if (cfg.contains("kv_policy")) {
    if (!cfg["kv_policy"].is_object()) {
      set_error("ht_init: kv_policy 必须是 JSON 对象");
      return HT_ERR_ARG;
    }
    const std::string policy_json = cfg["kv_policy"].dump();
    selenode::kvstore::Policy policy;
    std::string policy_error;
    if (!selenode::kvstore::parse_policy(policy_json.c_str(), &policy,
                                         &policy_error)) {
      set_error("ht_init: kv_policy 无效: %s", policy_error.c_str());
      return HT_ERR_ARG;
    }
    selenode::kvstore::set_policy(std::move(policy));
  }
  // 进程级 GPU 探测：CUDA 后端在此注册一次，结果供 ht_backend_info 与装载使用。
  selenode::Backend::register_cuda();
  // 主库内嵌图像能力：把 sd 的日志接到统一回调。
  imgcap::ht_init(cfg_json);
  // KV 仓库：按当前策略打开 SSD 层、读回 manifest（冷启动的命中靠它）、清掉孤儿块。
  selenode::kvstore::store().initialize();
  set_error("");
  return HT_OK;
}

void ht_shutdown(void) {
  std::vector<ht_handle *> handles;
  {
    std::lock_guard<std::mutex> lk(g_handles_mu);
    for (auto &item : g_handles) {
      handles.push_back(item.second);
    }
    g_handles.clear();
  }
  for (ht_handle *handle : handles) {
    if (handle->loaded.load(std::memory_order_acquire)) {
      switch (handle->kind) {
      case ht_handle::Kind::Text: {
        std::lock_guard<std::mutex> lk(handle->mu);
        if (handle->spleeter != nullptr) {
          separatecap::ht_unload_model(handle->spleeter);
          handle->spleeter = nullptr;
        }
        handle->model.reset();
        break;
      }
      case ht_handle::Kind::Image:
        imgcap::ht_unload_model(static_cast<img_handle *>(handle->capability));
        break;
      case ht_handle::Kind::QwenSpeech:
        qwenspeech::ht_unload_model(
            static_cast<qwen_handle *>(handle->capability));
        break;
      case ht_handle::Kind::OmniSpeech:
        omnispeech::ht_unload_model(
            static_cast<omni_handle *>(handle->capability));
        break;
      case ht_handle::Kind::Music:
        musiccap::ht_unload_model(
            static_cast<music_handle *>(handle->capability));
        break;
      case ht_handle::Kind::Align:
        aligncap::ht_unload_model(
            static_cast<align_handle *>(handle->capability));
        break;
      }
      handle->loaded.store(false, std::memory_order_release);
    }
    delete handle;
  }
  imgcap::ht_shutdown();
  // 进程级快照仓库随引擎生命周期清空：Shutdown 之后重新 Init
  // 必须从冷状态开始，不能把上一轮的 KV 快照、热点名单带进新实例。
  selenode::kvstore::store().clear();
  // 观测计数与水位同样清零：原生模块常驻进程，静态状态不能跨实例累积。
  selenode::kvstore::stats().reset();
  // 策略回到默认值：宿主在 Init 之后重新下发，不让上一轮的预算带进新实例。
  selenode::kvstore::set_policy(selenode::kvstore::Policy{});
  {
    std::lock_guard<std::mutex> lk(g_hot_mu);
    g_hot_agents.clear();
  }
  set_error("");
}

void ht_set_log_callback(ht_stream_cb cb, void *user) {
  g_log_cb.store(cb, std::memory_order_release);
  g_log_user.store(user, std::memory_order_release);
  imgcap::ht_set_log_callback(cb, user);
  omnispeech::ht_set_log_callback(cb, user);
}

int32_t ht_backend_info(char **out_json) {
  if (out_json == nullptr) {
    set_error("ht_backend_info: out_json 为空");
    return HT_ERR_ARG;
  }
  *out_json = nullptr;
  selenode::Backend::register_cuda();

  json out;
  out["selected"] = "cpu";
  out["gpu"] = false;
  out["cuda"] =
      json{{"available", false}, {"count", 0}, {"devices", json::array()}};
  for (const auto &dev : selenode::Backend::devices()) {
    json entry;
    entry["name"] = dev.name;
    entry["description"] = dev.description;
    entry["type"] = dev.type;
    // 显存按 ABI 契约输出 MiB：设备层给的是字节（cudaMemGetInfo），
    // 这里换算并显式带单位后缀，避免调用方按字节/MiB 各自猜。
    // 装载前等待显存归还的判定直接依赖这两个数（见 scheduler.waitVRAMRelease）。
    entry["memory_free_mib"] = dev.memory_free / (1024 * 1024);
    entry["memory_total_mib"] = dev.memory_total / (1024 * 1024);
    if (dev.name.rfind("CUDA", 0) == 0) {
      out["cuda"]["devices"].push_back(entry);
      if (!out["gpu"].get<bool>()) {
        out["selected"] = "cuda";
        out["gpu"] = true;
      }
    }
  }
  out["cuda"]["count"] = out["cuda"]["devices"].size();
  out["cuda"]["available"] = out["cuda"]["count"].get<size_t>() > 0;
  *out_json = dup_cstr(out.dump());
  return HT_OK;
}

int32_t ht_load_model(const char *id, const char *params_json,
                      ht_handle **out) {
  if (out == nullptr) {
    set_error("ht_load_model: out 为空");
    return HT_ERR_ARG;
  }
  *out = nullptr;
  if (id == nullptr || id[0] == '\0') {
    set_error("ht_load_model: id 为空");
    return HT_ERR_ARG;
  }
  if (params_json == nullptr) {
    set_error("ht_load_model: params_json 为空");
    return HT_ERR_ARG;
  }

  json params;
  try {
    params = json::parse(params_json);
  } catch (const std::exception &e) {
    set_error("ht_load_model: 解析参数失败: %s", e.what());
    return HT_ERR_ARG;
  }
  if (!params.is_object()) {
    set_error("ht_load_model: params_json 必须是 JSON 对象");
    return HT_ERR_ARG;
  }

  // 统一分派：所有 SN 能力都在主库内，按 kind 选择分支。
  std::string kind;
  if (!get_string(params, "kind", kind) || kind.empty()) {
    std::string engine;
    if (get_string(params, "engine", engine)) {
      kind = (engine == "qwen" || engine == "omnivoice") ? "tts" : "music";
    } else {
      kind = "text";
    }
  }
  if (kind != "text") {
    if (find_handle(id) != nullptr) {
      set_error("ht_load_model: 模型 id 已存在: %s", id);
      return HT_ERR_ARG;
    }
    auto *handle = new ht_handle();
    handle->id = id;
    int32_t rc = HT_ERR_UNSUPPORTED;
    if (kind == "image") {
      img_handle *cap = nullptr;
      rc = imgcap::ht_load_model(id, params_json, &cap);
      if (rc != HT_OK) {
        adopt_capability_error(imgcap::ht_last_error);
      }
      handle->kind = ht_handle::Kind::Image;
      handle->capability = cap;
    } else if (kind == "tts") {
      const std::string engine = params.value("engine", std::string());
      if (engine == "qwen") {
        qwen_handle *cap = nullptr;
        rc = qwenspeech::ht_load_model(id, params_json, &cap);
        if (rc != HT_OK) {
          adopt_capability_error(qwenspeech::ht_last_error);
        }
        handle->kind = ht_handle::Kind::QwenSpeech;
        handle->capability = cap;
      } else if (engine == "omnivoice") {
        omni_handle *cap = nullptr;
        rc = omnispeech::ht_load_model(id, params_json, &cap);
        if (rc != HT_OK) {
          adopt_capability_error(omnispeech::ht_last_error);
        }
        handle->kind = ht_handle::Kind::OmniSpeech;
        handle->capability = cap;
      } else {
        set_error("ht_load_model: 不支持的语音引擎 %s", engine.c_str());
        rc = HT_ERR_UNSUPPORTED;
      }
    } else if (kind == "music") {
      music_handle *cap = nullptr;
      rc = musiccap::ht_load_model(id, params_json, &cap);
      if (rc != HT_OK) {
        adopt_capability_error(musiccap::ht_last_error);
      }
      handle->kind = ht_handle::Kind::Music;
      handle->capability = cap;
    } else if (kind == "align") {
      align_handle *cap = nullptr;
      rc = aligncap::ht_load_model(id, params_json, &cap);
      if (rc != HT_OK) {
        adopt_capability_error(aligncap::ht_last_error);
      }
      handle->kind = ht_handle::Kind::Align;
      handle->capability = cap;
    } else if (kind == "separate") {
      separatecap::separate_handle *cap = nullptr;
      rc = separatecap::ht_load_model(id, params_json, &cap);
      if (rc != HT_OK) {
        adopt_capability_error(separatecap::ht_last_error);
      }
      handle->kind = ht_handle::Kind::Separate;
      handle->capability = cap;
    } else {
      set_error("ht_load_model: 未知 kind %s", kind.c_str());
      rc = HT_ERR_ARG;
    }
    if (rc != HT_OK) {
      delete handle;
      return rc;
    }
    handle->loaded.store(true, std::memory_order_release);
    {
      std::lock_guard<std::mutex> lk(g_handles_mu);
      g_handles.emplace(handle->id, handle);
    }
    *out = handle;
    return HT_OK;
  }

  selenode::channel::LoadConfig cfg;
  if (!get_string(params, "model_path", cfg.model_path) ||
      cfg.model_path.empty()) {
    set_error("ht_load_model: 缺少 model_path");
    return HT_ERR_ARG;
  }
  cfg.n_ctx = get_int(params, "ctx", get_int(params, "n_ctx", 4096));
  cfg.n_gpu_layers = get_int(params, "ngl", get_int(params, "n_gpu_layers", 0));
  cfg.n_cpu_moe = get_int(params, "n_cpu_moe", 0);
  cfg.expert_vram_mb = get_int(params, "expert_vram_mb", 0);
  get_string(params, "expert_profile", cfg.expert_profile);
  get_string(params, "engram_path", cfg.engram_path);
  get_string(params, "experts_path", cfg.experts_path);
  get_string(params, "mtp_path", cfg.mtp_path);
  get_string(params, "audio_adapter_path", cfg.audio_adapter_path);
  get_string(params, "audio_mmproj_path", cfg.audio_mmproj_path);
  get_string(params, "reverse_path", cfg.reverse_path);
  get_string(params, "engram_path", cfg.engram_path);
  if (params.contains("lora_adapters")) {
    if (!params["lora_adapters"].is_array()) {
      set_error("ht_load_model: lora_adapters 必须是数组");
      return HT_ERR_ARG;
    }
    for (const auto& item : params["lora_adapters"]) {
      if (!item.is_object()) {
        set_error("ht_load_model: lora_adapters 元素必须是对象");
        return HT_ERR_ARG;
      }
      selenode::channel::LoadConfig::LoraSpec spec;
      if (!get_string(item, "id", spec.id) || spec.id.empty() ||
          !get_string(item, "path", spec.path) || spec.path.empty()) {
        set_error("ht_load_model: 每个 LoRA 注册项需要非空 id 和 path");
        return HT_ERR_ARG;
      }
      cfg.lora_adapters.push_back(std::move(spec));
    }
  }
  cfg.flash_attn = get_bool(params, "flash_attn", false);
  get_string(params, "kv_k", cfg.kv_k);
  get_string(params, "kv_v", cfg.kv_v);
  get_string(params, "mmproj_path", cfg.mmproj_path);
  get_string(params, "draft_path", cfg.draft_path);
  cfg.n_batch = get_int(params, "n_batch", 2048);
  cfg.n_ubatch = get_int(params, "n_ubatch", 512);
  cfg.threads = get_int(params, "threads", 0);
  cfg.embedding = get_bool(params, "embedding", false);
  get_string(params, "pooling", cfg.pooling);
  cfg.normalize = get_bool(params, "normalize", true);
  cfg.spec_draft_max = get_int(params, "spec_draft_max", 0);
  if (params.contains("sampling") && params["sampling"].is_object()) {
    parse_sampling(params["sampling"], cfg.sampling, &cfg.sampling);
  }
  // 顶层 seed：ParamsJSON 只在配置了种子（>0）时下发，等价于 sampling.seed。
  const auto seed_it = params.find("seed");
  if (seed_it != params.end() && seed_it->is_number()) {
    cfg.sampling.seed = static_cast<uint32_t>(seed_it->get<int64_t>());
  }

  get_string(params, "backend", cfg.backend);
  if (cfg.backend.empty()) {
    cfg.backend = "cpu";
  }
  if (cfg.backend != "cpu" && cfg.backend != "cuda" && cfg.backend != "auto") {
    set_error("ht_load_model: 不支持的后端 %s", cfg.backend.c_str());
    return HT_ERR_UNSUPPORTED;
  }
  // qwen4exp 通道（qwen4
  // 的唯一实现）：生成交给编进本库的引擎，这里只取它的权重产物与开关；
  // 提示词模板与分词仍由主干 GGUF 的元数据提供。
  get_string(params, "pack", cfg.pack);
  get_string(params, "ple", cfg.ple);
  get_string(params, "engram_placement", cfg.engram_placement);
  cfg.engram_row_cache = get_int(params, "engram_row_cache", 0);
  get_string(params, "expert_cache_mode", cfg.expert_cache_mode);
  get_string(params, "prefill_mode", cfg.prefill_mode);
  cfg.spec_window = get_int(params, "spec_window", 0);
  // 采样请求是否也走 MTP 投机（qwen36 引擎）：打开后解码更快，但每轮除首个 token 外按贪心接受。
  cfg.spec_sampled = get_bool(params, "spec_sampled", false);

  if (find_handle(id) != nullptr) {
    set_error("ht_load_model: 模型 id 已存在: %s", id);
    return HT_ERR_ARG;
  }

  // 模型静态热点名单并入进程级名单：名单内的智能体即使请求没带优先级，
  // 也保留跨调用 KV 快照（与运行时推送的名单取并集）。
  {
    std::vector<std::string> hot;
    get_string_list(params, "kv_cache_hot_agents", &hot);
    if (!hot.empty()) {
      std::lock_guard<std::mutex> lk(g_hot_mu);
      for (const std::string &agent : hot) {
        if (std::find(g_hot_agents.begin(), g_hot_agents.end(), agent) ==
            g_hot_agents.end()) {
          g_hot_agents.push_back(agent);
        }
      }
    }
  }

  std::string factory_error;
  std::unique_ptr<selenode::channel::TextChannel> model =
      selenode::model::create_text_channel(cfg.model_path, &factory_error);
  if (!model) {
    set_error("ht_load_model: %s", factory_error.c_str());
    return HT_ERR_ARG;
  }
  const selenode::channel::Status st = model->load(cfg);
  if (!st.ok()) {
    set_error("ht_load_model: %s", st.message.c_str());
    return to_rc(st.code);
  }

  auto *handle = new ht_handle();
  handle->id = id;
  handle->model = std::move(model);
  handle->params = cfg;
  handle->backend = "cpu";
  if (auto *qwen =
          dynamic_cast<selenode::model::Qwen3Model *>(handle->model.get())) {
    handle->backend = qwen->backend();
  }
  handle->loaded.store(true, std::memory_order_release);
  {
    std::lock_guard<std::mutex> lk(g_handles_mu);
    g_handles.emplace(handle->id, handle);
  }
  *out = handle;
  return HT_OK;
}

int32_t ht_unload_model(ht_handle *h) {
  if (h == nullptr) {
    set_error("ht_unload_model: 句柄为空");
    return HT_ERR_ARG;
  }
  if (!h->loaded.load(std::memory_order_acquire)) {
    set_error("ht_unload_model: 模型未加载");
    return HT_ERR_NOT_LOADED;
  }
  if (h->kind != ht_handle::Kind::Text) {
    int32_t rc = HT_OK;
    switch (h->kind) {
    case ht_handle::Kind::Image:
      rc = imgcap::ht_unload_model(static_cast<img_handle *>(h->capability));
      break;
    case ht_handle::Kind::QwenSpeech:
      rc = qwenspeech::ht_unload_model(
          static_cast<qwen_handle *>(h->capability));
      break;
    case ht_handle::Kind::OmniSpeech:
      rc = omnispeech::ht_unload_model(
          static_cast<omni_handle *>(h->capability));
      break;
    case ht_handle::Kind::Music:
      rc =
          musiccap::ht_unload_model(static_cast<music_handle *>(h->capability));
      break;
    case ht_handle::Kind::Align:
      rc =
          aligncap::ht_unload_model(static_cast<align_handle *>(h->capability));
      break;
    case ht_handle::Kind::Separate:
      rc = separatecap::ht_unload_model(
          static_cast<separatecap::separate_handle *>(h->capability));
      break;
    default:
      break;
    }
    if (rc != HT_OK) {
      return rc;
    }
    h->capability = nullptr;
    h->loaded.store(false, std::memory_order_release);
    unregister_handle(h);
    return HT_OK;
  }
  h->cancel.store(true, std::memory_order_release);
  {
    std::lock_guard<std::mutex> lk(h->mu);
    if (h->spleeter != nullptr) {
      separatecap::ht_unload_model(h->spleeter);
      h->spleeter = nullptr;
    }
    h->model.reset();
    h->loaded.store(false, std::memory_order_release);
  }
  unregister_handle(h);
  return HT_OK;
}

int32_t ht_cancel(ht_handle *h) {
  if (h == nullptr) {
    set_error("ht_cancel: 句柄为空");
    return HT_ERR_ARG;
  }
  switch (h->kind) {
  case ht_handle::Kind::Image:
    return imgcap::ht_cancel(static_cast<img_handle *>(h->capability));
  case ht_handle::Kind::Music:
    return musiccap::ht_cancel(static_cast<music_handle *>(h->capability));
  case ht_handle::Kind::Separate:
    return separatecap::ht_cancel(
        static_cast<separatecap::separate_handle *>(h->capability));
  case ht_handle::Kind::QwenSpeech:
  case ht_handle::Kind::OmniSpeech:
    return HT_ERR_UNSUPPORTED;
  default:
    break;
  }
  h->cancel.store(true, std::memory_order_release);
  return HT_OK;
}

int32_t ht_status(const char *id, char *buf, int32_t len) {
  if (id == nullptr || id[0] == '\0') {
    set_error("ht_status: id 为空");
    return HT_ERR_ARG;
  }
  if (buf == nullptr || len <= 0) {
    set_error("ht_status: 输出缓冲区无效");
    return HT_ERR_ARG;
  }
  ht_handle *h = find_handle(id);
  if (h == nullptr || !h->loaded.load(std::memory_order_acquire)) {
    set_error("ht_status: 模型未加载: %s", id);
    return HT_ERR_NOT_LOADED;
  }

  if (h->kind != ht_handle::Kind::Text) {
    const char *kind_name = "image";
    switch (h->kind) {
    case ht_handle::Kind::QwenSpeech:
      kind_name = "tts_qwen";
      break;
    case ht_handle::Kind::OmniSpeech:
      kind_name = "tts_omnivoice";
      break;
    case ht_handle::Kind::Music:
      kind_name = "music";
      break;
    case ht_handle::Kind::Align:
      kind_name = "align";
      break;
    case ht_handle::Kind::Separate:
      kind_name = "separate";
      break;
    default:
      break;
    }
    json st;
    st["id"] = h->id;
    st["loaded"] = true;
    st["kind"] = kind_name;
    const std::string text = st.dump();
    if (static_cast<int32_t>(text.size()) >= len) {
      set_error("ht_status: 缓冲区不足（需要 %d 字节）",
                static_cast<int32_t>(text.size() + 1));
      return HT_ERR_ARG;
    }
    std::memcpy(buf, text.data(), text.size());
    buf[text.size()] = '\0';
    return HT_OK;
  }

  json st;
  st["id"] = h->id;
  st["loaded"] = true;
  st["backend"] = h->backend;
  st["n_ctx"] = h->params.n_ctx;
  st["n_batch"] = h->params.n_batch;
  st["n_ubatch"] = h->params.n_ubatch;
  st["embedding"] = h->params.embedding;
  st["pooling"] = h->params.pooling;
  if (auto *qwen =
          dynamic_cast<selenode::model::Qwen3Model *>(h->model.get())) {
    const auto &cfg = qwen->config();
    st["n_ctx"] = cfg.n_ctx;
    st["n_embd"] = cfg.n_embd;
    st["n_layer"] = cfg.n_layers;
    st["n_vocab"] = cfg.n_vocab;
  }

  const std::string text = st.dump();
  if (static_cast<int32_t>(text.size()) >= len) {
    set_error("ht_status: 缓冲区不足（需要 %d 字节）",
              static_cast<int32_t>(text.size() + 1));
    return HT_ERR_ARG;
  }
  std::memcpy(buf, text.data(), text.size());
  buf[text.size()] = '\0';
  return HT_OK;
}

int32_t ht_last_error(char *buf, int32_t len) {
  const std::string msg = last_error_text();
  if (buf == nullptr || len <= 0) {
    return HT_OK;
  }
  const size_t n = msg.size() < static_cast<size_t>(len - 1)
                       ? msg.size()
                       : static_cast<size_t>(len - 1);
  std::memcpy(buf, msg.data(), n);
  buf[n] = '\0';
  return HT_OK;
}

void ht_free_string(char *s) { delete[] s; }

int32_t ht_set_kv_hot_agents(const char *json_text) {
  std::vector<std::string> ids;
  if (json_text != nullptr && json_text[0] != '\0') {
    try {
      const json arr = json::parse(json_text);
      if (!arr.is_array()) {
        set_error("ht_set_kv_hot_agents: 参数必须是字符串数组");
        return HT_ERR_ARG;
      }
      for (const auto &item : arr) {
        if (item.is_string()) {
          ids.push_back(item.get<std::string>());
        }
      }
    } catch (const std::exception &e) {
      set_error("ht_set_kv_hot_agents: 解析名单失败: %s", e.what());
      return HT_ERR_ARG;
    }
  }
  std::lock_guard<std::mutex> lk(g_hot_mu);
  g_hot_agents = std::move(ids);
  return HT_OK;
}

int32_t ht_kv_stats(char **out_json) {
  if (out_json == nullptr) {
    set_error("ht_kv_stats: out_json 为空");
    return HT_ERR_ARG;
  }
  *out_json = nullptr;
  // tier -1：进程级汇总，不代表某一次请求的保留档位。
  *out_json = dup_cstr(selenode::kvstore::stats().json(-1));
  return HT_OK;
}

int32_t ht_kv_inventory(char **out_json) {
  if (out_json == nullptr) {
    set_error("ht_kv_inventory: out_json 为空");
    return HT_ERR_ARG;
  }
  *out_json = nullptr;
  *out_json = dup_cstr(selenode::kvstore::stats().inventory_json());
  return HT_OK;
}

int32_t ht_kv_policy_get(char **out_json) {
  if (out_json == nullptr) {
    set_error("ht_kv_policy_get: out_json 为空");
    return HT_ERR_ARG;
  }
  *out_json = nullptr;
  *out_json = dup_cstr(selenode::kvstore::policy_json());
  return HT_OK;
}

int32_t ht_kv_policy_set(const char *json_text) {
  selenode::kvstore::Policy next;
  std::string error;
  if (!selenode::kvstore::parse_policy(json_text, &next, &error)) {
    set_error("ht_kv_policy_set: %s", error.c_str());
    return HT_ERR_ARG;
  }
  selenode::kvstore::set_policy(std::move(next));
  // 立即按新策略收敛：目录/块大小变了就重建索引，预算变小就当场回收到水位以内。
  selenode::kvstore::store().initialize();
  return HT_OK;
}

int32_t ht_chat(ht_handle *h, const char *req_json, ht_stream_cb cb,
                uint32_t ctx_id, void *user, char **out_json) {
  if (out_json == nullptr) {
    set_error("ht_chat: out_json 为空");
    return HT_ERR_ARG;
  }
  *out_json = nullptr;
  if (h == nullptr || !h->loaded.load(std::memory_order_acquire)) {
    set_error("ht_chat: 模型未加载");
    return HT_ERR_NOT_LOADED;
  }
  if (req_json == nullptr) {
    set_error("ht_chat: req_json 为空");
    return HT_ERR_ARG;
  }

  json req;
  try {
    req = json::parse(req_json);
  } catch (const std::exception &e) {
    set_error("ht_chat: 解析请求失败: %s", e.what());
    return HT_ERR_ARG;
  }
  if (!req.is_object()) {
    set_error("ht_chat: req_json 必须是 JSON 对象");
    return HT_ERR_ARG;
  }

  std::unique_lock<std::mutex> lk(h->mu, std::try_to_lock);
  if (!lk.owns_lock()) {
    set_error("ht_chat: 句柄正在执行其它请求");
    return HT_ERR_BUSY;
  }
  h->cancel.store(false, std::memory_order_release);
  // 取消是“本次请求”的状态，不是句柄的永久状态。包括参数/模板错误在内
  // 的每个返回路径都要清除，否则上一轮取消会让下一轮在生成时立即退出。
  struct ClearCancelOnReturn {
    std::atomic<bool>& flag;
    ~ClearCancelOnReturn() {
      flag.store(false, std::memory_order_release);
    }
  } clear_cancel_on_return{h->cancel};
  if (std::getenv("HT_DEBUG_CHAT") != nullptr) {
    std::setvbuf(stderr, nullptr, _IONBF, 0);
    std::fprintf(stderr, "[chat] enter\n");
  }

  // 模板变量：messages 原样进入模板，content 先规整成字符串。
  json vars;
  std::vector<MediaPart> media_parts;
  std::string message_error;
  if (!normalize_messages(req, &vars["messages"], &media_parts,
                          &message_error)) {
    set_error("ht_chat: %s", message_error.c_str());
    return HT_ERR_ARG;
  }
  if (std::getenv("HT_DEBUG_CHAT") != nullptr) {
    std::fprintf(stderr, "[chat] normalized media=%zu\n", media_parts.size());
  }
  vars["add_generation_prompt"] = true;
  bool thinking = true;
  thinking = get_bool(req, "thinking", thinking);
  if (req.contains("chat_template_kwargs") &&
      req["chat_template_kwargs"].is_object()) {
    const json &kwargs = req["chat_template_kwargs"];
    for (auto it = kwargs.begin(); it != kwargs.end(); ++it) {
      if (it.key() == "enable_thinking") {
        thinking = get_bool(kwargs, "enable_thinking", thinking);
        continue;
      }
      vars[it.key()] = it.value();
    }
  }
  vars["enable_thinking"] = thinking;

  // OpenAI 工具声明在模板里展开为扁平函数对象。
  if (req.contains("tools") && req["tools"].is_array() &&
      !req["tools"].empty()) {
    json tools = json::array();
    for (const auto &tool : req["tools"]) {
      if (tool.is_object() && tool.contains("function") &&
          tool["function"].is_object()) {
        tools.push_back(tool["function"]);
      } else {
        tools.push_back(tool);
      }
    }
    vars["tools"] = std::move(tools);
  }

  std::string prompt;
  std::string vars_json;
  try {
    vars_json = vars.dump();
  } catch (const std::exception &e) {
    set_error("ht_chat: 模板变量不是合法 UTF-8: %s", e.what());
    return HT_ERR_ARG;
  }
  selenode::channel::Status rt;
  try {
    rt = h->model->apply_chat_template(vars_json, &prompt);
  } catch (const std::exception &e) {
    set_error("ht_chat: 渲染聊天模板异常: %s", e.what());
    return HT_ERR_INTERNAL;
  }
  if (const char *dbg = std::getenv("HT_DEBUG_CHAT")) {
    std::fprintf(stderr, "[chat] template rc=%d prompt_len=%zu\n",
                 static_cast<int>(rt.code), prompt.size());
  }
  if (const char *dump = std::getenv("HT_DEBUG_PROMPT")) {
    if (FILE *fp = std::fopen(dump, "wb")) {
      std::fwrite(prompt.data(), 1, prompt.size(), fp);
      std::fclose(fp);
    }
  }
  if (!rt.ok()) {
    set_error("ht_chat: %s", rt.message.c_str());
    return to_rc(rt.code);
  }
  if (prompt.empty()) {
    set_error("ht_chat: 聊天模板渲染结果为空");
    return HT_ERR_INTERNAL;
  }
  // 提示词尾部以未闭合的 <think> 结束：模板已把模型放进思考段
  // （thinking 开启时的常见渲染），生成内容从第一片起就属于思考。
  bool prompt_in_thinking = false;
  {
    size_t tail = prompt.size();
    while (tail > 0 && (prompt[tail - 1] == '\n' || prompt[tail - 1] == '\r' ||
                        prompt[tail - 1] == ' ' || prompt[tail - 1] == '\t')) {
      --tail;
    }
    static const std::string kThinkStart = "<think>";
    prompt_in_thinking =
        tail >= kThinkStart.size() &&
        prompt.compare(tail - kThinkStart.size(), kThinkStart.size(), kThinkStart) == 0;
  }
  // 关闭思考时模板会在生成提示词尾部预置一个已闭合的空思考块
  // （`<|im_start|>assistant\n<think>\n\n</think>\n\n`）。模型若仍继续思考，
  // 输出里就一个标记都没有，整段思考会混进正文——引擎此时无法再分清哪段是思考。
  // 去掉这个空块：模型要么直接作答，要么按训练习惯自己写完整的
  // <think>…</think>，两种都能被分流器识别。
  if (!thinking) {
    // 尾部形如 `<think>` + 任意空白 + `</think>`（可再带缩进）就整段去掉。
    static const std::string kOpen = "<think>";
    static const std::string kClose = "</think>";
    const size_t close = prompt.rfind(kClose);
    if (close != std::string::npos && close + kClose.size() == prompt.size()) {
      const size_t open = prompt.rfind(kOpen, close);
      if (open != std::string::npos) {
        bool blank = true;
        for (size_t i = open + kOpen.size(); i < close; ++i) {
          const char c = prompt[i];
          if (c != '\n' && c != '\r' && c != ' ' && c != '\t') {
            blank = false;
            break;
          }
        }
        if (blank)
          prompt.erase(open);
      }
    }
  }

  selenode::channel::GenerateRequest generate;
  parse_sampling(req, h->params.sampling, &generate.sampling);
  get_string(req, "cache_key", generate.cache_key);
  get_string(req, "lora_id", generate.lora_id);
  generate.engram = get_bool(req, "engram", false);
  generate.return_token_hidden = get_bool(req, "return_token_hidden", false);
    generate.cache_priority = get_int(req, "cache_priority", 0);
  // 热点名单里的智能体即使请求没带优先级，也保留跨调用快照。
  if (generate.cache_priority < 1 && !generate.cache_key.empty()) {
    std::lock_guard<std::mutex> hot_lk(g_hot_mu);
    if (std::find(g_hot_agents.begin(), g_hot_agents.end(),
                  generate.cache_key) != g_hot_agents.end()) {
      generate.cache_priority = 1;
    }
  }
  generate.max_tokens = get_int(req, "max_tokens", 0);
  if (generate.max_tokens <= 0) {
    generate.max_tokens = get_int(req, "n_predict", 0);
  }
  std::vector<std::string> stops;
  get_string_list(req, "stop", &stops);
  // 聊天模板对应的回合结束标记（Gemma4 的 <turn|>）必须作为硬停止，
  // 否则模型会继续续写下一回合；原始 token 补全不经过这里。
  const int32_t eot = h->model->eot_token();
  if (eot >= 0) {
    generate.stop_tokens.push_back(eot);
  }

  // 模板自带 BOS 时不再由分词器补一次（Gemma4 模板以 {{ bos_token }} 开头）。
  bool add_special = true;
  const int32_t bos = h->model->bos_token();
  if (bos >= 0) {
    std::string bos_piece;
    if (h->model->token_piece(bos, &bos_piece).ok() && !bos_piece.empty() &&
        prompt.compare(0, bos_piece.size(), bos_piece) == 0) {
      add_special = false;
    }
  }

  size_t audio_part_count = 0;
  for (const MediaPart &part : media_parts) {
    if (part.kind == PartKind::Audio) {
      ++audio_part_count;
    }
  }
  struct AudioChatLog {
    size_t audio_parts = 0;
    size_t embedding_frames = 0;
    ~AudioChatLog() {
      if (audio_parts > 0) {
        std::fprintf(stderr,
                     "[chat] audio_parts=%zu audio_embedding_frames=%zu "
                     "asr_transcript_to_prompt=0\n",
                     audio_parts, embedding_frames);
      }
    }
  } audio_chat_log;
  audio_chat_log.audio_parts = audio_part_count;

  // 机制隔离：Engram 先验仅允许纯文本请求；任何携带图片/音频的多模态请求
  // 一律拒绝，避免声学转写与视觉输入被先验表干扰。
  if (!media_parts.empty() && generate.engram) {
    set_error("ht_chat: Engram 先验机制仅用于纯文本请求，不得用于多模态输入");
    return HT_ERR_ARG;
  }
  if (media_parts.empty()) {
    const selenode::channel::Status tok = h->model->tokenize_ex(
        prompt, add_special, true, &generate.prompt_tokens);
    if (!tok.ok() || generate.prompt_tokens.empty()) {
      set_error("ht_chat: 提示词分词失败: %s", tok.message.c_str());
      return tok.ok() ? HT_ERR_INTERNAL : to_rc(tok.code);
    }
  } else {
    const bool has_audio = audio_part_count > 0;
    const bool has_visual = audio_part_count != media_parts.size();
    if (has_audio && !h->model->supports_audio()) {
      set_error("ht_chat: 模型未装载音频投影（mmproj），无法处理音频");
      return HT_ERR_UNSUPPORTED;
    }
    if (has_visual && !h->model->supports_vision()) {
      set_error("ht_chat: 模型未装载视觉投影（mmproj），无法处理图片/视频");
      return HT_ERR_UNSUPPORTED;
    }
    selenode::channel::MediaTokens media_tokens;
    selenode::channel::MediaTokens audio_tokens;
    if (has_visual) {
      const selenode::channel::Status mst = h->model->media_tokens(&media_tokens);
      if (!mst.ok()) {
        set_error("ht_chat: %s", mst.message.c_str());
        return to_rc(mst.code);
      }
    }
    if (has_audio) {
      const selenode::channel::Status ast = h->model->audio_tokens(&audio_tokens);
      if (!ast.ok()) {
        set_error("ht_chat: %s", ast.message.c_str());
        return to_rc(ast.code);
      }
    }
    size_t image_marker_count = 0;
    size_t audio_marker_count = 0;
    for (size_t pos = prompt.find(kMediaMarker); pos != std::string::npos;
         pos = prompt.find(kMediaMarker, pos + std::strlen(kMediaMarker))) {
      ++image_marker_count;
    }
    for (size_t pos = prompt.find(kAudioMarker); pos != std::string::npos;
         pos = prompt.find(kAudioMarker, pos + std::strlen(kAudioMarker))) {
      ++audio_marker_count;
    }
    if (image_marker_count != media_parts.size() - audio_part_count ||
        audio_marker_count != audio_part_count) {
      set_error("ht_chat: 模板中的图像标记数(%zu)/音频标记数(%zu)与媒体数(%zu/%zu)不一致",
                image_marker_count, audio_marker_count,
                media_parts.size() - audio_part_count, audio_part_count);
      return HT_ERR_ARG;
    }

    generate.prompt_tokens.clear();
    generate.media.clear();
    generate.media.reserve(media_parts.size() * 2);
    // 与 mtmd 的 add_special 一致：模板开头没有 <bos> 时才补 BOS，
    // 否则会多出一个 BOS 使图像批次的位置整体后移。
    bool prepend_bos = bos >= 0;
    if (bos >= 0) {
      std::string bos_piece;
      if (h->model->token_piece(bos, &bos_piece).ok() && !bos_piece.empty() &&
          prompt.compare(0, bos_piece.size(), bos_piece) == 0) {
        prepend_bos = false;
      }
    }
    if (prepend_bos) {
      generate.prompt_tokens.push_back(bos);
    }
    size_t cursor = 0;
    size_t index = 0;
    while (true) {
      const size_t image_found = prompt.find(kMediaMarker, cursor);
      const size_t audio_found = prompt.find(kAudioMarker, cursor);
      const bool have_image = image_found != std::string::npos;
      const bool have_audio = audio_found != std::string::npos;
      const bool choose_audio =
          have_audio && (!have_image || audio_found < image_found);
      const size_t found = choose_audio ? audio_found : image_found;
      const char *marker = choose_audio ? kAudioMarker : kMediaMarker;
      const size_t marker_len = std::strlen(marker);
      const std::string text =
          prompt.substr(cursor, found == std::string::npos ? std::string::npos
                                                           : found - cursor);
      if (!text.empty()) {
        std::vector<int32_t> text_tokens;
        const selenode::channel::Status tst =
            h->model->tokenize_ex(text, false, true, &text_tokens);
        if (!tst.ok()) {
          set_error("ht_chat: 提示词分词失败: %s", tst.message.c_str());
          return to_rc(tst.code);
        }
        generate.prompt_tokens.insert(generate.prompt_tokens.end(),
                                      text_tokens.begin(), text_tokens.end());
      }
      if (found == std::string::npos) {
        break;
      }
      if (index >= media_parts.size()) {
        set_error("ht_chat: 模板媒体标记多于媒体片段");
        return HT_ERR_ARG;
      }

      const MediaPart &part = media_parts[index];
      if ((part.kind == PartKind::Audio) != choose_audio ||
          (!choose_audio && part.kind == PartKind::Audio)) {
        set_error("ht_chat: 媒体标记顺序与内容片段类型不一致");
        return HT_ERR_ARG;
      }

      if (choose_audio) {
        selenode::media::MediaAudio audio;
        const selenode::media::Status load =
            selenode::media::LoadAudio(part.url, &audio);
        if (!load.ok()) {
          set_error("ht_chat: 第 %zu 个音频读取/解码失败: %s", index,
                    load.message.c_str());
          return load.code == selenode::media::StatusCode::InvalidArgument
                     ? HT_ERR_ARG
                     : (load.code == selenode::media::StatusCode::Unsupported
                            ? HT_ERR_UNSUPPORTED
                            : HT_ERR_IO);
        }
        std::vector<float> pcm;
        if (!selenode::model::Qwen3ASRAudioEncoder::decode_wav(
                audio.wav.data(), audio.wav.size(), &pcm)) {
          set_error("ht_chat: 第 %zu 个音频 WAV/PCM 解码失败", index);
          return HT_ERR_ARG;
        }
        selenode::channel::MediaEmbedding embedding;
        const selenode::channel::Status est = h->model->encode_audio(
            selenode::channel::AudioInput{pcm.data(),
                                           static_cast<int>(pcm.size()), 16000},
            &embedding);
        if (!est.ok()) {
          set_error("ht_chat: 第 %zu 个音频编码失败: %s", index,
                    est.message.c_str());
          return to_rc(est.code);
        }
        embedding.content_hash = audio.info.content_hash;
        embedding.token_offset =
            static_cast<int>(generate.prompt_tokens.size()) + 1;
        generate.prompt_tokens.push_back(audio_tokens.begin);
        generate.prompt_tokens.insert(generate.prompt_tokens.end(),
                                      embedding.n_tokens,
                                      audio_tokens.placeholder);
        generate.prompt_tokens.push_back(audio_tokens.end);
        audio_chat_log.embedding_frames +=
            static_cast<size_t>(embedding.n_tokens);
        if (std::getenv("HT_DEBUG_CHAT") != nullptr) {
          std::fprintf(stderr, "[chat] audio[%zu] pcm_samples=%zu frames=%d "
                               "hash=%016llx\n",
                       index, pcm.size(), embedding.n_tokens,
                       static_cast<unsigned long long>(audio.info.content_hash));
        }
        generate.media.push_back(std::move(embedding));
      } else {
        // 缓存键：媒体类型 + 细节档 + 叠印句柄 + 时间窗 + 来源。任一影响像素的参数不同都独立成项。
        std::string media_cache_key;
        media_cache_key.reserve(part.url.size() + part.handle.size() + 64);
        media_cache_key += part.kind == PartKind::Video ? "v|" : "i|";
        media_cache_key += part.low_detail ? "low|" : "auto|";
        media_cache_key += part.handle;
        media_cache_key.push_back('|');
        media_cache_key += std::to_string(part.start);
        media_cache_key.push_back('|');
        media_cache_key += std::to_string(part.end);
        media_cache_key.push_back('|');
        media_cache_key += part.url;

        MediaEmbeddingCache::Entry cached;
        const bool cache_hit = h->media_cache.take(media_cache_key, &cached);
        const auto media_t0 = std::chrono::steady_clock::now();
        if (!cache_hit) {
          selenode::media::MediaRequest media_request;
          media_request.source = part.url;
          media_request.handle = part.handle;
          media_request.detail = part.low_detail ? selenode::media::ImageDetail::Thumbnail
                                                 : selenode::media::ImageDetail::Auto;
          media_request.start = part.start;
          media_request.end = part.end;
          selenode::media::MediaFrames media;
          const selenode::media::Status load =
              selenode::media::LoadFrames(media_request, &media);
          std::vector<selenode::media::Image> &frames = media.frames;
          if (!load.ok()) {
            // 图片/视频保留原有降级行为；音频在上面的分支直接报错，不伪装成功。
            if (std::getenv("HT_DEBUG_CHAT") != nullptr) {
              std::fprintf(stderr, "[chat] media %zu load failed: %s\n", index,
                           load.message.c_str());
            }
            const char *note = part.kind == PartKind::Video
                                   ? "（这段视频暂时无法读取，已跳过）"
                                   : "（这张图片暂时无法读取，已跳过）";
            std::vector<int32_t> placeholder;
            const selenode::channel::Status pst =
                h->model->tokenize_ex(note, false, true, &placeholder);
            if (!pst.ok()) {
              set_error("ht_chat: 提示词分词失败: %s", pst.message.c_str());
              return to_rc(pst.code);
            }
            generate.prompt_tokens.insert(generate.prompt_tokens.end(),
                                          placeholder.begin(), placeholder.end());
            ++index;
            cursor = found + marker_len;
            continue;
          }
          if (std::getenv("HT_DEBUG_CHAT") != nullptr) {
            std::fprintf(stderr,
                         "[chat] media[%zu] kind=%s handle=%s frames=%zu "
                         "hash=%016llx url=%s\n",
                         index, part.kind == PartKind::Video ? "video" : "image",
                         part.handle.c_str(), frames.size(),
                         static_cast<unsigned long long>(media.info.content_hash),
                         part.url.c_str());
            for (size_t fi = 0; fi < frames.size(); ++fi) {
              std::fprintf(stderr, "[chat]   frame[%zu] %dx%d\n", fi,
                           frames[fi].width, frames[fi].height);
            }
          }
          cached.content_hash = media.info.content_hash;
          cached.frames.clear();
          cached.frames.reserve(frames.size());
          cached.bytes = 0;
          for (auto &image : frames) {
            const selenode::channel::ImageInput input{image.pixels.data(),
                                                      image.width, image.height};
            selenode::channel::MediaEmbedding embedding;
            const selenode::channel::Status est =
                h->model->encode_image(input, &embedding);
            if (!est.ok()) {
              set_error("ht_chat: 第 %zu 个媒体帧编码失败: %s", index,
                        est.message.c_str());
              return to_rc(est.code);
            }
            // 内容指纹参与 KV 前缀比对：像素变了，前缀必须失效。
            embedding.content_hash = media.info.content_hash;
            cached.bytes += static_cast<int64_t>(embedding.values.size() * sizeof(float));
            cached.frames.push_back(std::move(embedding));
          }
          h->media_cache.put(media_cache_key, cached);
        }
        if (std::getenv("HT_DEBUG_CHAT") != nullptr) {
          const double media_ms =
              std::chrono::duration<double, std::milli>(std::chrono::steady_clock::now() - media_t0).count();
          std::fprintf(stderr,
                       "[chat] media[%zu] cache=%s frames=%zu hash=%016llx ms=%.1f\n",
                       index, cache_hit ? "hit" : "miss", cached.frames.size(),
                       static_cast<unsigned long long>(cached.content_hash), media_ms);
        }
        for (const selenode::channel::MediaEmbedding &frame_embedding : cached.frames) {
          selenode::channel::MediaEmbedding embedding = frame_embedding;
          // 内容指纹参与 KV 前缀比对：像素变了，前缀必须失效。
          embedding.content_hash = cached.content_hash;
          // 占位 token 位于开始标记之后。
          embedding.token_offset =
              static_cast<int>(generate.prompt_tokens.size()) + 1;
          generate.prompt_tokens.push_back(media_tokens.begin);
          generate.prompt_tokens.insert(generate.prompt_tokens.end(),
                                        embedding.n_tokens,
                                        media_tokens.placeholder);
          generate.prompt_tokens.push_back(media_tokens.end);
          generate.media.push_back(std::move(embedding));
        }
      }
      ++index;
      cursor = found + marker_len;
    }
    if (index != media_parts.size()) {
      set_error("ht_chat: 并非所有媒体片段都匹配到模板标记");
      return HT_ERR_ARG;
    }
    if (generate.prompt_tokens.empty()) {
      set_error("ht_chat: 提示词分词失败");
      return HT_ERR_INTERNAL;
    }
    if (const char *dump = std::getenv("HT_DEBUG_TOKENS")) {
      if (FILE *fp = std::fopen(dump, "wb")) {
        for (int32_t t : generate.prompt_tokens) {
          std::fprintf(fp, "%d\n", t);
        }
        std::fclose(fp);
      }
    }
  }

  ChatStreamer streamer(cb, ctx_id, user, stops, h->model->thinking_markers(),
                        prompt_in_thinking);
  generate.cancel = &h->cancel;
  generate.on_token = [&](int32_t id) {
    std::string piece;
    if (!h->model->token_piece(id, &piece).ok() || piece.empty()) {
      return true;
    }
    return streamer.push(piece);
  };

  selenode::channel::GenerateResult result;
  if (std::getenv("HT_DEBUG_CHAT") != nullptr) {
    std::fprintf(stderr, "[chat] prompt_tokens=%zu media=%zu -> generate\n",
                 generate.prompt_tokens.size(), generate.media.size());
  }
  selenode::channel::Status st;
  try {
    st = h->model->generate(generate, &result);
  } catch (const std::exception &e) {
    set_error("ht_chat: 生成异常: %s", e.what());
    return HT_ERR_INTERNAL;
  }
  streamer.finish();
  const std::vector<std::string> tool_call_blocks = streamer.take_tool_calls();
  // 命中 stop 串时生成器以 Canceled 收尾，对上层是一次正常结束。
  const bool stopped_by_text =
      st.code == selenode::channel::StatusCode::Canceled && streamer.stopped();
  if (!st.ok() && !stopped_by_text) {
    set_error("ht_chat: %s", st.message.c_str());
    return to_rc(st.code);
  }

  json out;
  out["text"] = streamer.text();
  if (!streamer.reasoning().empty()) {
    out["reasoning"] = streamer.reasoning();
  }
  if (!tool_call_blocks.empty()) {
    json calls = json::array();
    for (const std::string &raw : tool_call_blocks) {
      json call;
      if (parse_tool_call_block(raw, static_cast<int>(calls.size()), &call)) {
        calls.push_back(std::move(call));
      }
    }
    if (!calls.empty()) {
      out["tool_calls"] = std::move(calls);
    }
  }
  if (std::getenv("HT_DEBUG_CHAT") != nullptr) {
    const auto &t = out["text"].get_ref<const std::string &>();
    std::fprintf(stderr, "[chat] out text len=%zu:", t.size());
    for (size_t i = 0; i < t.size() && i < 32; ++i) {
      std::fprintf(stderr, " %02x", static_cast<unsigned char>(t[i]));
    }
    std::fprintf(stderr, "\n");
  }
  out["stop"] = streamer.stopped() ? "stop" : result.stop;
  out["tokens"] = static_cast<int32_t>(result.tokens.size());
  out["prompt_tokens"] = result.prompt_tokens;
  out["cached_tokens"] = result.cached_tokens;
  out["draft_proposed"] = result.draft_proposed;
  out["draft_accepted"] = result.draft_accepted;
  out["prefill_ms"] = result.prefill_ms;
  out["gen_ms"] = result.gen_ms;
  out["first_token_ms"] = result.first_token_ms;
  if (generate.return_token_hidden) {
    if (result.token_hidden_width <= 0 ||
        result.token_hidden.size() !=
            result.tokens.size() * static_cast<size_t>(result.token_hidden_width)) {
      set_error("ht_chat: token_hidden 与生成 token 数/宽度不一致");
      return HT_ERR_INTERNAL;
    }
    out["token_hidden_width"] = result.token_hidden_width;
    std::vector<uint8_t> bytes(result.token_hidden.size() * sizeof(float));
    std::memcpy(bytes.data(), result.token_hidden.data(), bytes.size());
    out["token_hidden_b64"] = base64_encode(bytes);
  }
  if (!result.lora_id.empty()) {
    out["lora_id"] = result.lora_id;
    out["lora_fingerprint"] = result.lora_fingerprint;
    out["lora_targets"] = result.lora_targets;
  }
    if (generate.engram) {
    out["engram_hits"] = result.engram_hits;
    out["engram_entries"] = result.engram_entries;
    out["engram_rows"] = result.engram_rows;
    out["engram_gate_mean"] = result.engram_gate_mean;
    out["engram_top1_changed"] = result.engram_top1_changed;
  }
  // 通道报告该模型的上下文复用方式：能按 token 裁剪 KV 尾部的模型可以重写历史；
  // 混合 /
  // 线性注意力模型只能纯追加，调用方必须让提示词严格延长上一轮已生成序列。
  out["append_only"] = h->model != nullptr && h->model->append_only_context();
  // 同一个能力声明的完整版本：能不能按前缀裁剪、单 token 的 K/V 字节、恢复门槛、
  // 上下文上限、带图是否必须比对媒体指纹。策略层只读这里，不按模型名分支。
  if (h->model != nullptr) {
    const auto capability = h->model->kv_capability();
    json cap;
    cap["truncatable"] = capability.truncatable;
    cap["append_only"] = capability.append_only;
    cap["bytes_per_token"] = capability.bytes_per_token;
    cap["min_restore_tokens"] = capability.min_restore_tokens;
    cap["max_ctx"] = capability.max_ctx;
    cap["media_sensitive"] = capability.media_sensitive;
    out["kv_capability"] = std::move(cap);
  }
  // 进程级 KV 复用结局 + 快照表水位；没开跨调用缓存（tier 0）时也照常回，
  // 让控制台能看见「有请求、有 KV、但没保留」这一档，而不是整段空白。
  out["kv_cache"] = json::parse(selenode::kvstore::stats().json(generate.cache_priority));
  try {
    *out_json = dup_cstr(out.dump());
  } catch (const std::exception &e) {
    set_error("ht_chat: 输出不是合法 UTF-8: %s", e.what());
    return HT_ERR_INTERNAL;
  }
  return HT_OK;
}

int32_t ht_embedding(ht_handle *h, const char *req_json, char **out_json) {
  if (out_json == nullptr) {
    set_error("ht_embedding: out_json 为空");
    return HT_ERR_ARG;
  }
  *out_json = nullptr;
  if (h == nullptr || !h->loaded.load(std::memory_order_acquire)) {
    set_error("ht_embedding: 模型未加载");
    return HT_ERR_NOT_LOADED;
  }
  if (req_json == nullptr) {
    set_error("ht_embedding: req_json 为空");
    return HT_ERR_ARG;
  }

  json req;
  try {
    req = json::parse(req_json);
  } catch (const std::exception &e) {
    set_error("ht_embedding: 解析请求失败: %s", e.what());
    return HT_ERR_ARG;
  }

  std::vector<std::string> texts;
  const auto it = req.find("input");
  if (it == req.end()) {
    set_error("ht_embedding: 缺少 input");
    return HT_ERR_ARG;
  }
  if (it->is_string()) {
    texts.push_back(it->get<std::string>());
  } else if (it->is_array()) {
    for (const auto &item : *it) {
      if (!item.is_string()) {
        set_error("ht_embedding: input 数组元素必须全部是字符串");
        return HT_ERR_ARG;
      }
      texts.push_back(item.get<std::string>());
    }
    if (texts.empty()) {
      set_error("ht_embedding: input 数组不能为空");
      return HT_ERR_ARG;
    }
  } else {
    set_error("ht_embedding: input 必须是字符串或字符串数组");
    return HT_ERR_ARG;
  }

  std::unique_lock<std::mutex> lk(h->mu, std::try_to_lock);
  if (!lk.owns_lock()) {
    set_error("ht_embedding: 句柄正在执行其它请求");
    return HT_ERR_BUSY;
  }
  if (!h->params.embedding) {
    set_error("ht_embedding: 该模型未以 embedding 模式加载");
    return HT_ERR_ARG;
  }

  json embeddings = json::array();
  int dim = 0;
  for (const auto &text : texts) {
    selenode::channel::EmbeddingResult result;
    const selenode::channel::Status st = h->model->embed(text, &result);
    if (!st.ok()) {
      set_error("ht_embedding: %s", st.message.c_str());
      return to_rc(st.code);
    }
    if (dim == 0) dim = result.dim;
    if (result.dim != dim) {
      set_error("ht_embedding: 多段文本输出维度不一致");
      return HT_ERR_INTERNAL;
    }
    embeddings.push_back(result.values);
  }

  json out;
  out["embeddings"] = embeddings;
  out["count"] = static_cast<int>(texts.size());
  out["dim"] = dim;
  if (texts.size() == 1) {
    out["embedding"] = embeddings[0];
  }
  *out_json = dup_cstr(out.dump());
  return HT_OK;
}

namespace {

// PR10 图像 raw 特征预算：align=32，像素上下限 [16384, 25600]（即约 128–160 边长），
// 与训练时 smart_resize 完全一致；随后 vision 编码器自带的 Qwen smart_resize 不再改变它。
void pr10_target_size(int src_w, int src_h, int *out_w, int *out_h) {
  constexpr int kAlign = 32;
  constexpr int64_t kMinPixels = 128LL * 128LL;
  constexpr int64_t kMaxPixels = 160LL * 160LL;
  const auto round_by = [&](float x) {
    return static_cast<int>(std::nearbyint(x / static_cast<float>(kAlign))) * kAlign;
  };
  const auto floor_by = [&](float x) {
    return static_cast<int>(std::floor(x / static_cast<float>(kAlign))) * kAlign;
  };
  const auto ceil_by = [&](float x) {
    return static_cast<int>(std::ceil(x / static_cast<float>(kAlign))) * kAlign;
  };
  int w = std::max(kAlign, round_by(static_cast<float>(src_w)));
  int h = std::max(kAlign, round_by(static_cast<float>(src_h)));
  if (static_cast<int64_t>(h) * w > kMaxPixels) {
    const float beta = std::sqrt(static_cast<float>(src_h) * src_w / static_cast<float>(kMaxPixels));
    h = std::max(kAlign, floor_by(static_cast<float>(src_h) / beta));
    w = std::max(kAlign, floor_by(static_cast<float>(src_w) / beta));
  } else if (static_cast<int64_t>(h) * w < kMinPixels) {
    const float beta = std::sqrt(static_cast<float>(kMinPixels) /
                                 (static_cast<float>(src_h) * src_w));
    h = ceil_by(static_cast<float>(src_h) * beta);
    w = ceil_by(static_cast<float>(src_w) * beta);
  }
  *out_w = std::max(kAlign, w);
  *out_h = std::max(kAlign, h);
}

std::vector<uint8_t> resize_rgb_bilinear(const selenode::media::Image &image, int dst_w,
                                         int dst_h) {
  const int sw = image.width;
  const int sh = image.height;
  std::vector<uint8_t> out(static_cast<size_t>(dst_w) * dst_h * 3);
  if (sw <= 0 || sh <= 0 || image.pixels.empty()) return out;
  const auto sample = [&](int x, int y, int c) -> float {
    x = std::min(std::max(x, 0), sw - 1);
    y = std::min(std::max(y, 0), sh - 1);
    return static_cast<float>(image.pixels[(static_cast<size_t>(y) * sw + x) * 3 + c]);
  };
  for (int y = 0; y < dst_h; ++y) {
    // 与 PIL Image.BILINEAR 一致的半像素中心映射。
    const float fy = (static_cast<float>(y) + 0.5f) * static_cast<float>(sh) /
                         static_cast<float>(dst_h) -
                     0.5f;
    const int y0 = static_cast<int>(std::floor(fy));
    const float wy = fy - static_cast<float>(y0);
    for (int x = 0; x < dst_w; ++x) {
      const float fx = (static_cast<float>(x) + 0.5f) * static_cast<float>(sw) /
                           static_cast<float>(dst_w) -
                       0.5f;
      const int x0 = static_cast<int>(std::floor(fx));
      const float wx = fx - static_cast<float>(x0);
      for (int c = 0; c < 3; ++c) {
        const float v00 = sample(x0, y0, c);
        const float v10 = sample(x0 + 1, y0, c);
        const float v01 = sample(x0, y0 + 1, c);
        const float v11 = sample(x0 + 1, y0 + 1, c);
        const float top = v00 * (1.0f - wx) + v10 * wx;
        const float bot = v01 * (1.0f - wx) + v11 * wx;
        const float v = top * (1.0f - wy) + bot * wy;
        out[(static_cast<size_t>(y) * dst_w + x) * 3 + c] =
            static_cast<uint8_t>(std::lround(std::min(255.0f, std::max(0.0f, v))));
      }
    }
  }
  return out;
}

}  // namespace

int32_t ht_embed_image(ht_handle *h, const char *req_json, char **out_json) {
  if (out_json == nullptr) {
    set_error("ht_embed_image: out_json 为空");
    return HT_ERR_ARG;
  }
  *out_json = nullptr;
  if (h == nullptr || !h->loaded.load(std::memory_order_acquire)) {
    set_error("ht_embed_image: 模型未加载");
    return HT_ERR_NOT_LOADED;
  }
  if (req_json == nullptr) {
    set_error("ht_embed_image: req_json 为空");
    return HT_ERR_ARG;
  }
  json req;
  try {
    req = json::parse(req_json);
  } catch (const std::exception &e) {
    set_error("ht_embed_image: 解析请求失败: %s", e.what());
    return HT_ERR_ARG;
  }
  std::string source;
  if (get_string(req, "image", source) || get_string(req, "source", source)) {
  } else {
    set_error("ht_embed_image: 缺少 image（data URI 或本地媒体路径）");
    return HT_ERR_ARG;
  }
  auto *qwen = dynamic_cast<selenode::model::Qwen35Model *>(h->model.get());
  auto *gemma = dynamic_cast<selenode::model::Gemma4Model *>(h->model.get());
  const bool gemma_embed = gemma != nullptr && gemma->is_embedding_model();
  if (qwen == nullptr && !gemma_embed) {
    set_error("ht_embed_image: 当前模型不支持图像嵌入");
    return HT_ERR_UNSUPPORTED;
  }

  std::unique_lock<std::mutex> lk(h->mu, std::try_to_lock);
  if (!lk.owns_lock()) {
    set_error("ht_embed_image: 句柄正在执行其它请求");
    return HT_ERR_BUSY;
  }

  selenode::media::MediaRequest media_request;
  media_request.source = source;
  media_request.detail = selenode::media::ImageDetail::Auto;
  selenode::media::MediaFrames media;
  const selenode::media::Status load = selenode::media::LoadFrames(media_request, &media);
  if (!load.ok()) {
    set_error("ht_embed_image: 媒体解码失败: %s", load.message.c_str());
    return HT_ERR_ARG;
  }
  if (media.frames.empty()) {
    set_error("ht_embed_image: 媒体中没有可用图像帧");
    return HT_ERR_ARG;
  }

  json embeddings = json::array();
  json frames = json::array();
  int dim = 0;
  for (const auto &frame : media.frames) {
    std::vector<float> vec;
    int out_w = frame.width;
    int out_h = frame.height;
    if (gemma_embed) {
      // EmbeddingGemma 2 的视觉塔自己做 smart_resize + 等比缩放 + 黑边填充，
      // 这里直接传原始 RGB 帧，不套用 PR10 的 Qwen 预缩放。
      selenode::channel::ImageInput input{frame.pixels.data(), frame.width, frame.height};
      const selenode::channel::Status st = gemma->image_embedding(input, &vec);
      if (!st.ok()) {
        set_error("ht_embed_image: 图像嵌入失败: %s", st.message.c_str());
        return to_rc(st.code);
      }
    } else {
      int tw = 0;
      int th = 0;
      pr10_target_size(frame.width, frame.height, &tw, &th);
      const std::vector<uint8_t> resized = resize_rgb_bilinear(frame, tw, th);
      selenode::channel::ImageInput input{resized.data(), tw, th};
      const selenode::channel::Status st = qwen->image_embedding(input, &vec);
      if (!st.ok()) {
        set_error("ht_embed_image: 图像嵌入失败: %s", st.message.c_str());
        return to_rc(st.code);
      }
      out_w = tw;
      out_h = th;
    }
    if (dim == 0) dim = static_cast<int>(vec.size());
    embeddings.push_back(vec);
    json f;
    f["width"] = out_w;
    f["height"] = out_h;
    f["src_width"] = frame.width;
    f["src_height"] = frame.height;
    frames.push_back(std::move(f));
  }
  json out;
  out["embeddings"] = std::move(embeddings);
  out["frames"] = std::move(frames);
  out["count"] = static_cast<int>(media.frames.size());
  out["dim"] = dim;
  *out_json = dup_cstr(out.dump());
  return HT_OK;
}

int32_t ht_reverse_concepts(ht_handle *h, const char *req_json, char **out_json) {
  if (out_json == nullptr) {
    set_error("ht_reverse_concepts: out_json 为空");
    return HT_ERR_ARG;
  }
  *out_json = nullptr;
  if (h == nullptr || !h->loaded.load(std::memory_order_acquire)) {
    set_error("ht_reverse_concepts: 模型未加载");
    return HT_ERR_NOT_LOADED;
  }
  if (req_json == nullptr) {
    set_error("ht_reverse_concepts: req_json 为空");
    return HT_ERR_ARG;
  }
  json req;
  try {
    req = json::parse(req_json);
  } catch (const std::exception &e) {
    set_error("ht_reverse_concepts: 解析请求失败: %s", e.what());
    return HT_ERR_ARG;
  }
  auto *qwen = dynamic_cast<selenode::model::Qwen35Model *>(h->model.get());
  auto *gemma = dynamic_cast<selenode::model::Gemma4Model *>(h->model.get());
  if (qwen == nullptr && gemma == nullptr) {
    set_error("ht_reverse_concepts: 当前模型不支持反向概念推理");
    return HT_ERR_UNSUPPORTED;
  }
  const int model_dim = h->model->reverse_dim();
  if (model_dim <= 0) {
    set_error("ht_reverse_concepts: 模型未装载 reverse.concept 模块");
    return HT_ERR_UNSUPPORTED;
  }
  const int dim = get_int(req, "dim", model_dim);
  if (dim != model_dim) {
    set_error("ht_reverse_concepts: dim=%d 与模型 reverse_dim=%d 不一致", dim, model_dim);
    return HT_ERR_ARG;
  }
  std::string modality = "auto";
  if (get_string(req, "modality", modality) && !modality.empty()) {
    // 接受上层显式指定的模态；auto 时两个概念头平均。
  } else {
    modality = "auto";
  }

  std::vector<float> vectors;
  int count = 0;
  if (req.contains("vectors_b64") && req["vectors_b64"].is_string()) {
    count = get_int(req, "count", 0);
    if (count <= 0) {
      set_error("ht_reverse_concepts: count 必须为正整数");
      return HT_ERR_ARG;
    }
    std::vector<uint8_t> raw;
    if (!base64_decode(req["vectors_b64"].get<std::string>(), &raw)) {
      set_error("ht_reverse_concepts: vectors_b64 不是合法 base64");
      return HT_ERR_ARG;
    }
    const size_t expect = static_cast<size_t>(count) * static_cast<size_t>(dim) * sizeof(float);
    if (raw.size() != expect) {
      set_error("ht_reverse_concepts: vectors_b64 字节数 %zu 与 count=%d dim=%d 不匹配",
                raw.size(), count, dim);
      return HT_ERR_ARG;
    }
    vectors.resize(static_cast<size_t>(count) * static_cast<size_t>(dim));
    std::memcpy(vectors.data(), raw.data(), expect);
  } else if (req.contains("vector") && req["vector"].is_array()) {
    vectors.resize(static_cast<size_t>(dim));
    if (static_cast<int>(req["vector"].size()) != dim) {
      set_error("ht_reverse_concepts: vector 长度必须等于 dim=%d", dim);
      return HT_ERR_ARG;
    }
    for (int i = 0; i < dim; ++i) vectors[static_cast<size_t>(i)] = req["vector"][i].get<float>();
    count = 1;
  } else {
    set_error("ht_reverse_concepts: 缺少 vector 或 vectors_b64");
    return HT_ERR_ARG;
  }

  std::unique_lock<std::mutex> lk(h->mu, std::try_to_lock);
  if (!lk.owns_lock()) {
    set_error("ht_reverse_concepts: 句柄正在执行其它请求");
    return HT_ERR_BUSY;
  }

  json results = json::array();
  for (int i = 0; i < count; ++i) {
    std::vector<float> vec(static_cast<size_t>(dim));
    std::memcpy(vec.data(), vectors.data() + static_cast<size_t>(i) * dim,
                static_cast<size_t>(dim) * sizeof(float));
    selenode::model::Qwen35ConceptReverse::Result result;
    const selenode::channel::Status st =
        qwen != nullptr ? qwen->concept_reverse(vec, modality, &result)
                        : gemma->concept_reverse(vec, modality, &result);
    if (!st.ok()) {
      set_error("ht_reverse_concepts: 第 %d 个向量反向概念推理失败: %s", i, st.message.c_str());
      return to_rc(st.code);
    }
    json item;
    item["index"] = i;
    item["modality"] = result.modality;
    item["concepts"] = result.concepts;
    item["memory_ref"] = result.memory_ref;
    item["memory_similarity"] = result.memory_similarity;
    item["top_concept_prob"] = result.top_concept_prob;
    results.push_back(std::move(item));
  }
  json out;
  out["dim"] = dim;
  out["count"] = count;
  out["modality"] = modality;
  out["results"] = std::move(results);
  *out_json = dup_cstr(out.dump());
  return HT_OK;
}

int32_t ht_tokenize(ht_handle *h, const char *text, char **out_json) {
  if (out_json == nullptr) {
    set_error("ht_tokenize: out_json 为空");
    return HT_ERR_ARG;
  }
  *out_json = nullptr;
  if (h == nullptr || !h->loaded.load(std::memory_order_acquire)) {
    set_error("ht_tokenize: 模型未加载");
    return HT_ERR_NOT_LOADED;
  }
  if (text == nullptr) {
    set_error("ht_tokenize: text 为空");
    return HT_ERR_ARG;
  }

  std::unique_lock<std::mutex> lk(h->mu, std::try_to_lock);
  if (!lk.owns_lock()) {
    set_error("ht_tokenize: 句柄正在执行其它请求");
    return HT_ERR_BUSY;
  }

  std::vector<int32_t> tokens;
  const selenode::channel::Status st =
      h->model->tokenize_ex(text, false, true, &tokens);
  if (!st.ok()) {
    set_error("ht_tokenize: %s", st.message.c_str());
    return to_rc(st.code);
  }

  json out;
  out["tokens"] = tokens;
  *out_json = dup_cstr(out.dump());
  return HT_OK;
}

int32_t ht_transcribe(ht_handle *h, const char *req_json, char **out_json) {
  if (out_json == nullptr) {
    set_error("ht_transcribe: out_json 为空");
    return HT_ERR_ARG;
  }
  *out_json = nullptr;
  if (h == nullptr || !h->loaded.load(std::memory_order_acquire)) {
    set_error("ht_transcribe: 模型未加载");
    return HT_ERR_NOT_LOADED;
  }
  if (req_json == nullptr) {
    set_error("ht_transcribe: req_json 为空");
    return HT_ERR_ARG;
  }

  json req;
  try {
    req = json::parse(req_json);
  } catch (const std::exception &e) {
    set_error("ht_transcribe: 解析请求失败: %s", e.what());
    return HT_ERR_ARG;
  }

  std::string b64;
  if (!get_string(req, "audio", b64) && !get_string(req, "audio_base64", b64) &&
      !get_string(req, "data", b64)) {
    set_error("ht_transcribe: 缺少 audio（base64 WAV）");
    return HT_ERR_ARG;
  }
  std::vector<uint8_t> wav;
  if (!base64_decode(b64, &wav)) {
    set_error("ht_transcribe: audio base64 解码失败");
    return HT_ERR_ARG;
  }

  std::unique_lock<std::mutex> lk(h->mu, std::try_to_lock);
  if (!lk.owns_lock()) {
    set_error("ht_transcribe: 句柄正在执行其它请求");
    return HT_ERR_BUSY;
  }

  std::string text;
  const selenode::channel::Status st =
      h->model->transcribe(wav.data(), wav.size(), &text);
  if (!st.ok()) {
    set_error("ht_transcribe: %s", st.message.c_str());
    return to_rc(st.code);
  }

  json out;
  out["text"] = text;
  *out_json = dup_cstr(out.dump());
  return HT_OK;
}

int32_t ht_token_completion(ht_handle *h, const char *req_json,
                            char **out_json) {
  if (out_json == nullptr) {
    set_error("ht_token_completion: out_json 为空");
    return HT_ERR_ARG;
  }
  *out_json = nullptr;
  if (h == nullptr || !h->loaded.load(std::memory_order_acquire)) {
    set_error("ht_token_completion: 模型未加载");
    return HT_ERR_NOT_LOADED;
  }
  if (req_json == nullptr) {
    set_error("ht_token_completion: req_json 为空");
    return HT_ERR_ARG;
  }

  json req;
  try {
    req = json::parse(req_json);
  } catch (const std::exception &e) {
    set_error("ht_token_completion: 解析请求失败: %s", e.what());
    return HT_ERR_ARG;
  }

  std::string prompt;
  if (!get_string(req, "prompt", prompt) || prompt.empty()) {
    set_error("ht_token_completion: 缺少 prompt");
    return HT_ERR_ARG;
  }

  selenode::channel::GenerateRequest generate;
  parse_sampling(req, h->params.sampling, &generate.sampling);
  get_string(req, "cache_key", generate.cache_key);
  generate.max_tokens = get_int(req, "max_tokens", 0);
  if (generate.max_tokens <= 0) {
    generate.max_tokens = get_int(req, "n_predict", 0);
  }

  std::unique_lock<std::mutex> lk(h->mu, std::try_to_lock);
  if (!lk.owns_lock()) {
    set_error("ht_token_completion: 句柄正在执行其它请求");
    return HT_ERR_BUSY;
  }
  h->cancel.store(false, std::memory_order_release);

  const selenode::channel::Status tok =
      h->model->tokenize_ex(prompt, true, true, &generate.prompt_tokens);
  if (!tok.ok() || generate.prompt_tokens.empty()) {
    set_error("ht_token_completion: 提示词分词失败: %s", tok.message.c_str());
    return tok.ok() ? HT_ERR_INTERNAL : to_rc(tok.code);
  }

  selenode::channel::GenerateResult result;
  const selenode::channel::Status st = h->model->generate(generate, &result);
  if (!st.ok()) {
    set_error("ht_token_completion: %s", st.message.c_str());
    return to_rc(st.code);
  }

  json out;
  out["tokens"] = result.tokens;
  out["count"] = static_cast<int32_t>(result.tokens.size());
  out["stop"] = result.stop;
  out["draft_proposed"] = result.draft_proposed;
  out["draft_accepted"] = result.draft_accepted;
  *out_json = dup_cstr(out.dump());
  return HT_OK;
}

int32_t ht_media_audio_wav(const char *source, char **out_wav_b64) {
  if (source == nullptr || out_wav_b64 == nullptr) {
    set_error("ht_media_audio_wav: 参数为空");
    return HT_ERR_ARG;
  }
  *out_wav_b64 = nullptr;
  selenode::media::MediaAudio audio;
  const selenode::media::Status st = selenode::media::LoadAudio(source, &audio);
  if (!st.ok()) {
    set_error("ht_media_audio_wav: %s", st.message.c_str());
    return HT_ERR_IO;
  }
  *out_wav_b64 = dup_cstr(base64_encode(audio.wav));
  return HT_OK;
}

int32_t ht_media_audio_window(const char *source, int64_t start_ms,
                              int64_t end_ms, char **out_wav_b64) {
  if (source == nullptr || out_wav_b64 == nullptr) {
    set_error("ht_media_audio_window: 参数为空");
    return HT_ERR_ARG;
  }
  *out_wav_b64 = nullptr;
  selenode::media::MediaRequest request;
  request.source = source;
  request.start = static_cast<double>(start_ms) / 1000.0;
  request.end = static_cast<double>(end_ms) / 1000.0;
  selenode::media::MediaAudio audio;
  const selenode::media::Status st =
      selenode::media::LoadAudioWindow(request, &audio);
  if (!st.ok()) {
    set_error("ht_media_audio_window: %s", st.message.c_str());
    return HT_ERR_IO;
  }
  *out_wav_b64 = dup_cstr(base64_encode(audio.wav));
  return HT_OK;
}

int32_t ht_media_probe(const char *source, char **out_json) {
  if (source == nullptr || out_json == nullptr) {
    set_error("ht_media_probe: 参数为空");
    return HT_ERR_ARG;
  }
  *out_json = nullptr;
  selenode::media::MediaInfo info;
  const selenode::media::Status st = selenode::media::ProbeMedia(source, &info);
  if (!st.ok()) {
    set_error("ht_media_probe: %s", st.message.c_str());
    return HT_ERR_IO;
  }
  const char *kind = "unknown";
  switch (info.kind) {
  case selenode::media::MediaKind::Image:
    kind = "image";
    break;
  case selenode::media::MediaKind::Animated:
    kind = "animated";
    break;
  case selenode::media::MediaKind::Video:
    kind = "video";
    break;
  case selenode::media::MediaKind::Audio:
    kind = "audio";
    break;
  case selenode::media::MediaKind::File:
    kind = "file";
    break;
  default:
    break;
  }
  json out;
  out["kind"] = kind;
  out["mime"] = info.mime;
  out["container"] = info.container;
  out["codec"] = info.codec;
  out["width"] = info.width;
  out["height"] = info.height;
  out["duration_ms"] = info.duration_ms;
  out["frame_count"] = info.frame_count;
  out["bytes"] = info.bytes;
  out["content_hash"] = info.content_hash;
  *out_json = dup_cstr(out.dump());
  return HT_OK;
}

int32_t ht_image_generate(ht_handle *h, const char *req_json, ht_stream_cb cb,
                          uint32_t ctx_id, void *user, char **out_json) {
  if (h == nullptr || h->kind != ht_handle::Kind::Image) {
    set_error("ht_image_generate: 句柄不是图像模型");
    return HT_ERR_NOT_LOADED;
  }
  return imgcap::ht_image_generate(static_cast<img_handle *>(h->capability),
                                   req_json, cb, ctx_id, user, out_json);
}

int32_t ht_image_upscale(ht_handle *h, const char *req_json, char **out_json) {
  if (h == nullptr || h->kind != ht_handle::Kind::Image) {
    set_error("ht_image_upscale: 句柄不是图像模型");
    return HT_ERR_NOT_LOADED;
  }
  return imgcap::ht_image_upscale(static_cast<img_handle *>(h->capability),
                                  req_json, out_json);
}

int32_t ht_speech_synthesize(ht_handle *h, const char *req_json,
                             char **out_json) {
  if (h == nullptr) {
    set_error("ht_speech_synthesize: 句柄为空");
    return HT_ERR_ARG;
  }
  if (h->kind == ht_handle::Kind::QwenSpeech) {
    const int32_t rc = qwenspeech::ht_speech_synthesize(
        static_cast<qwen_handle *>(h->capability), req_json, out_json);
    if (rc != HT_OK) {
      adopt_capability_error(qwenspeech::ht_last_error);
    }
    return rc;
  }
  if (h->kind == ht_handle::Kind::OmniSpeech) {
    const int32_t rc = omnispeech::ht_speech_synthesize(
        static_cast<omni_handle *>(h->capability), req_json, out_json);
    if (rc != HT_OK) {
      adopt_capability_error(omnispeech::ht_last_error);
    }
    return rc;
  }
  set_error("ht_speech_synthesize: 句柄不是语音模型");
  return HT_ERR_NOT_LOADED;
}

int32_t ht_speech_languages(ht_handle *h, char **out_json) {
  if (h == nullptr) {
    set_error("ht_speech_languages: 句柄为空");
    return HT_ERR_ARG;
  }
  if (h->kind == ht_handle::Kind::QwenSpeech) {
    return qwenspeech::ht_speech_languages(
        static_cast<qwen_handle *>(h->capability), out_json);
  }
  if (h->kind == ht_handle::Kind::OmniSpeech) {
    return omnispeech::ht_speech_languages(
        static_cast<omni_handle *>(h->capability), out_json);
  }
  set_error("ht_speech_languages: 句柄不是语音模型");
  return HT_ERR_NOT_LOADED;
}

int32_t ht_speech_version(ht_handle *h, char **out_json) {
  if (h == nullptr) {
    set_error("ht_speech_version: 句柄为空");
    return HT_ERR_ARG;
  }
  if (h->kind == ht_handle::Kind::QwenSpeech) {
    return qwenspeech::ht_speech_version(
        static_cast<qwen_handle *>(h->capability), out_json);
  }
  if (h->kind == ht_handle::Kind::OmniSpeech) {
    return omnispeech::ht_speech_version(
        static_cast<omni_handle *>(h->capability), out_json);
  }
  set_error("ht_speech_version: 句柄不是语音模型");
  return HT_ERR_NOT_LOADED;
}

int32_t ht_music_generate(ht_handle *h, const char *req_json, ht_stream_cb cb,
                          uint32_t ctx_id, void *user, char **out_json) {
  if (h == nullptr || h->kind != ht_handle::Kind::Music) {
    set_error("ht_music_generate: 句柄不是音乐模型");
    return HT_ERR_NOT_LOADED;
  }
  return musiccap::ht_music_generate(static_cast<music_handle *>(h->capability),
                                     req_json, cb, ctx_id, user, out_json);
}

int32_t ht_align(ht_handle *h, const char *req_json, char **out_json) {
  if (h == nullptr || h->kind != ht_handle::Kind::Align) {
    set_error("ht_align: 句柄不是对齐模型");
    return HT_ERR_NOT_LOADED;
  }
  return aligncap::ht_align(static_cast<align_handle *>(h->capability),
                            req_json, out_json);
}

int32_t ht_separate(ht_handle *h, const char *req_json, char **out_json) {
  if (h == nullptr || !h->loaded.load(std::memory_order_acquire)) {
    set_error("ht_separate: 模型未加载");
    return HT_ERR_NOT_LOADED;
  }
  if (h->kind == ht_handle::Kind::Separate) {
    return separatecap::ht_separate(
        static_cast<separatecap::separate_handle *>(h->capability), req_json,
        out_json);
  }
  if (h->kind != ht_handle::Kind::Text) {
    set_error("ht_separate: 句柄不支持人声分离");
    return HT_ERR_UNSUPPORTED;
  }
  // 工具模型句柄承接人声分离：首次调用时从同一单文件惰性装载 spleeter 子能力，
  // 后续调用复用该子能力；权重路径与线程数来自本句柄的模型配置。
  std::lock_guard<std::mutex> lk(h->mu);
  if (h->spleeter == nullptr) {
    if (h->params.model_path.empty()) {
      set_error("ht_separate: 当前工具模型句柄缺少 model_path");
      return HT_ERR_ARG;
    }
    const int threads = h->params.threads > 0 ? h->params.threads : 4;
    const json params{{"kind", "separate"},
                      {"model_path", h->params.model_path},
                      {"threads", threads}};
    separatecap::separate_handle *cap = nullptr;
    const int32_t rc =
        separatecap::ht_load_model(h->id.c_str(), params.dump().c_str(), &cap);
    if (rc != HT_OK) {
      adopt_capability_error(separatecap::ht_last_error);
      return rc;
    }
    h->spleeter = cap;
  }
  return separatecap::ht_separate(h->spleeter, req_json, out_json);
}

} // extern "C"
