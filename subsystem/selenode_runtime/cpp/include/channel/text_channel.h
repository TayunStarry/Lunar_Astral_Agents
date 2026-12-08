// Channel：ABI 与模型实现之间的稳定接口层。
//
// 这里只描述「文本通道」需要什么，不出现任何模型族名、权重文件名或 sn 类型，
// 具体模型（model/）实现该接口，abi/ 只做 JSON 与 C 结构体的编解码。
#pragma once

#include <atomic>
#include <cstdint>
#include <functional>
#include <string>
#include <utility>
#include <vector>

namespace selenode { namespace channel {

enum class StatusCode {
    Ok = 0,
    InvalidArgument,
    NotLoaded,
    Unsupported,
    Backend,
    Internal,
    Canceled,
};

struct Status {
    StatusCode code = StatusCode::Ok;
    std::string message;

    bool ok() const { return code == StatusCode::Ok; }

    static Status success() { return Status{}; }
    static Status error(StatusCode code, std::string message) {
        return Status{code, std::move(message)};
    }
};

struct SamplingConfig {
    float temperature = 0.7f;
    float top_p = 0.95f;
    int top_k = 64;
    float min_p = 0.0f;
    float repeat_penalty = 1.0f;
    float presence_penalty = 0.0f;
    float frequency_penalty = 0.0f;
    uint32_t seed = 0;
};

// 模型装载参数（与原生 ABI 的 params_json 一一对应，由 abi/ 解析后填充）。
struct LoadConfig {
    std::string model_path;
    // 视觉投影（mmproj）路径；为空表示纯文本模型。
    std::string mmproj_path;
    // 投机解码草稿模型（MTP）路径；为空表示不启用。
    std::string draft_path;
    std::string backend = "cpu";  // cpu / cuda / auto
    int n_ctx = 4096;
    int n_gpu_layers = 0;
    bool flash_attn = false;
    std::string kv_k = "f16";
    std::string kv_v = "f16";
    int n_batch = 2048;
    int n_ubatch = 512;
    int threads = 0;
    bool embedding = false;
    std::string pooling = "mean";
    bool normalize = true;
    int spec_draft_max = 0;
    int kv_prefix_cache_mb = 0;
    bool no_page_cache = false;
    // 是否允许把主机权重的算子提升到 GPU。-1 自动：混合放置的 Qwen4Exp 关闭，
    // 避免大批量 prefill 反复通过 PCIe 复制整块 CPU 权重；0 关闭，1 开启。
    int op_offload = -1;
    // 模型级采样默认值（models.yaml 的 sampling 段）；请求里没写的字段用它。
    SamplingConfig sampling;
};

// 图像块在词表中的边界：“开始标记 + n_tokens 个占位 token + 结束标记”。
struct MediaTokens {
    int32_t begin = -1;
    int32_t end = -1;
    int32_t placeholder = 0;
};

// 一段图像嵌入：token_offset 为 prompt 序列中的起始下标，values 为
// n_tokens 行、每行模型隐藏维度（行主序），直接替换该位置的原 token 嵌入。
// 一段归一化后的视觉输入：RGB 三通道，行主序，宽高由媒体层给出。
struct ImageInput {
    const uint8_t* rgb = nullptr;
    int width = 0;
    int height = 0;
};

struct MediaEmbedding {
    int token_offset = 0;
    int n_tokens = 0;
    // 图像块在 prompt 中的二维 token 网格（列、行）；0 表示该模型不区分二维位置。
    int grid_w = 0;
    int grid_h = 0;
    // 顺序位置（音频）：每个 token 消耗 1 个位置，不做二维网格展开。
    bool linear_positions = false;
    // 内容指纹：媒体层对归一化像素（含句柄叠印）计算的 FNV-1a；
    // 参与 KV 前缀比对，媒体内容变化时前缀必须失效。
    uint64_t content_hash = 0;
    std::vector<float> values;
};

struct GenerateRequest {
    std::vector<int32_t> prompt_tokens;
    // 图文混合输入：按 token_offset 覆盖对应位置的 token 嵌入。
    std::vector<MediaEmbedding> media;
    int max_tokens = 0;  // 0 表示直到上下文余量
    SamplingConfig sampling;
    std::vector<int32_t> stop_tokens;
    // 智能体标识：非空且启用了 KV 快照时，复用该标识下已缓存的前缀上下文。
    std::string cache_key;
    // 快照保留优先级：0 表示一次性调用，上下文只在同一标识的连续调用内复用，
    // 换标识即丢弃（不落快照）；>=1 时落进程级快照，供跨调用/跨卸载恢复。
    int cache_priority = 0;
    // 每采样一个 token（不含 EOS）回调一次；返回 false 表示取消。
    std::function<bool(int32_t)> on_token;
    // 跨线程取消标志；非空时每个 token 前检查。
    const std::atomic<bool>* cancel = nullptr;
};

struct GenerateResult {
    std::vector<int32_t> tokens;
    std::string stop = "length";
    int32_t prompt_tokens = 0;
    int32_t cached_tokens = 0;  // 复用 KV 前缀而未重算的 prompt token 数
    // 投机解码统计（未启用时均为 0）。
    int32_t draft_proposed = 0;
    int32_t draft_accepted = 0;
    double prefill_ms = 0.0;
    double gen_ms = 0.0;
    double first_token_ms = 0.0;
};

struct EmbeddingResult {
    std::vector<float> values;
    int dim = 0;
};

class TextChannel {
public:
    virtual ~TextChannel() = default;

    virtual Status load(const LoadConfig& config) = 0;
    virtual void unload() = 0;

    virtual Status tokenize(const std::string& text, std::vector<int32_t>* out) = 0;
    // add_special：按模型配置补 BOS/EOS；parse_special：把特殊 token 原文解析为单个 id。
    virtual Status tokenize_ex(const std::string& text, bool add_special, bool parse_special,
                               std::vector<int32_t>* out) = 0;
    virtual Status generate(const GenerateRequest& request, GenerateResult* out) = 0;
    virtual Status embed(const std::string& text, EmbeddingResult* out) = 0;
    // 用 GGUF 聊天模板渲染提示词；vars_json 为模板变量对象（messages 等）。
    virtual Status apply_chat_template(const std::string& vars_json, std::string* out) = 0;
    // 单个 token 的原始字节（流式输出按 UTF-8 边界拼接）。
    virtual Status token_piece(int32_t id, std::string* out) const = 0;
    // 词表 BOS id（无 BOS 返回 -1）；用于避免模板已带 BOS 时重复添加。
    virtual int32_t bos_token() const = 0;
    // 聊天回合结束标记（如 <turn|>，无则返回 -1）。
    // 只对带聊天模板的对话生成生效，原始 token 补全不追加该停止条件。
    virtual int32_t eot_token() const { return -1; }

    // 视觉输入：模型未装载 mmproj 时返回 false。
    virtual bool supports_vision() const { return false; }
    // 编码一张已完成通用归一化的图片（RGB），输出 n_tokens 行隐藏向量与二维网格。
    // 模型内部的 patch 网格重采样在这里完成，媒体层只负责通用缩放。
    virtual Status encode_image(const ImageInput& image, MediaEmbedding* out) {
        (void)image;
        (void)out;
        return Status::error(StatusCode::Unsupported, "模型不支持图像输入");
    }
    // 图像块在词表中的边界 token。
    virtual Status media_tokens(MediaTokens* out) const {
        (void)out;
        return Status::error(StatusCode::Unsupported, "模型不支持图像输入");
    }

    // 语音输入：模型装载的是音频 mmproj 时返回 true。
    virtual bool supports_audio() const { return false; }
    // 语音转写：输入 WAV 字节（PCM16 / IEEE float32），输出识别文本。
    virtual Status transcribe(const uint8_t* wav, size_t size, std::string* text) {
        (void)wav;
        (void)size;
        (void)text;
        return Status::error(StatusCode::Unsupported, "模型不支持语音转写");
    }
};

} } // namespace selenode::channel
