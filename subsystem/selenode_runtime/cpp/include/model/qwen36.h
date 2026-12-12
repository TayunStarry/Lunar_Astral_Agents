// qwen36 通道：Qwen3.6-35B-A3B（GGUF arch qwen35moe）的唯一实现。
//
// 推理由 Strata 的 q36 引擎在同进程内承担（引擎编进本库，与主库共用同一个 CUDA 上下文，
// 源码在 cpp/kernel/src 与 cpp/operator/src/qwen35，没有子进程、没有管道）。本类只做三件事：
// 拼引擎参数、把请求行与输出行搬进搬出、用主干 GGUF 元数据里的分词器与聊天模板在文本与 id 间转换。
//
// 行协议与 qwen4exp 相同（GEN / GENI / T / DONE / PP / STOP / ERR），另加会话导出：
// 引擎的会话（K/V 行 + 各 GDN 层的 conv/S + hlast + token 序列）可以用 SAVEAT / RESTORE 落成文件，
// 本通道把这些文件放进统一的 KV 仓库（按 模型指纹 + 智能体标识 记账，走仓库的 SSD 层与预算），
// 于是「换回上一个智能体」与「卸载重载后重问」都能从快照恢复，和其余通道同一口径。
#pragma once

#include "channel/text_channel.h"

#include <cstdint>
#include <memory>
#include <string>
#include <vector>

namespace selenode::model {

class BpeTokenizer;
class ChatTemplate;
class Qwen3VLVisionEncoder;
struct Qwen36ServeHost;

class Qwen36Channel final : public channel::TextChannel {
public:
    Qwen36Channel();
    ~Qwen36Channel() override;

    channel::Status load(const channel::LoadConfig& config) override;
    void unload() override;

    channel::Status tokenize(const std::string& text, std::vector<int32_t>* out) override;
    channel::Status tokenize_ex(const std::string& text, bool add_special, bool parse_special,
                                std::vector<int32_t>* out) override;
    channel::Status generate(const channel::GenerateRequest& request, channel::GenerateResult* out) override;
    channel::Status embed(const std::string& text, channel::EmbeddingResult* out) override;
    channel::Status apply_chat_template(const std::string& vars_json, std::string* out) override;
    channel::Status token_piece(int32_t id, std::string* out) const override;
    int32_t bos_token() const override;
    // 回合结束由引擎按 GGUF 的 eos 自行判定；这里不额外追加停止 token。
    int32_t eot_token() const override { return -1; }

    channel::ThinkingMarkers thinking_markers() const override {
        return channel::ThinkingMarkers{
            {"<think>", "<thinking>", "<|im_start|>assistant", "assistant\n"},
            {"</think>", "</thinking>"}};
    }

    // 视觉输入：装载了 mmproj 时为真。
    bool supports_vision() const override { return vision_ != nullptr; }
    channel::Status encode_image(const channel::ImageInput& image,
                                 channel::MediaEmbedding* out) override;
    channel::Status media_tokens(channel::MediaTokens* out) const override;

    // KV 能力：会话由引擎持有，可从前缀恢复而不要求严格延长；能落的边界是提示词的最后
    // 一个 token 之前（prompt-1），快照文件就是这个边界的会话。单 token 的 K/V 字节由引擎
    // 管理（--kv 决定宽度），这里不假装知道。
    channel::KvCapability kv_capability() const override;

private:
    // 统一快照：会话文件在仓库里的身份与往返。
    // owner = 模型指纹（模型文件 / 上下文 / KV 宽度变了就是另一套字节），key = 智能体标识。
    std::string kv_owner() const;
    std::string kv_temp(const char* tag) const;
    // 命中则把条目的文件装回引擎（只认严格短于提示词的前缀），返回装回的长度。
    size_t kv_restore(const channel::GenerateRequest& request, std::string* tmp);
    void kv_keep(const channel::GenerateRequest& request, const std::string& path, int64_t live);
    void kv_forget(const std::string& path);

    channel::LoadConfig config_;
    int max_context_ = 0;
    std::unique_ptr<BpeTokenizer> tokenizer_;
    std::unique_ptr<ChatTemplate> chat_template_;
    std::string template_error_;
    int32_t eos_ = -1;
    std::unique_ptr<Qwen36ServeHost> engine_;
    // 视觉塔（mmproj，qwen3vl_merger）；纯文本模型为空。
    std::unique_ptr<Qwen3VLVisionEncoder> vision_;
    int32_t media_begin_ = -1;
    int32_t media_end_ = -1;
    int32_t media_placeholder_ = -1;
    // 当前请求的图像嵌入（SVE1 记录序列）：引擎按名字取用，DONE 之后清空。
    std::vector<uint8_t> media_blob_;
    std::string media_blob_name_;
    // 模型指纹（路径 + 体积 + 上下文 + KV 宽度）：仓库条目的 owner。
    std::string fingerprint_;
};

} // namespace selenode::model
