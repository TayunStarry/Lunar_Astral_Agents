// qwen4exp 通道：qwen4 的唯一实现。
//
// 推理由 qwen4exp 引擎在同进程内承担（引擎编进本库，与主库共用同一个 CUDA 上下文，
// 源码在 cpp/kernel/src 与 cpp/operator/src，没有子进程、没有管道）。本类只做三件事：
// 拼引擎参数、把请求行与输出行搬进搬出、用主干 GGUF 元数据里的分词器与聊天模板在文本与 id 间转换。
//
// 引擎自带 serve 协议：输入 `GEN <max_new> [key=value ...] <id,id,...>`，输出逐 token 的 `T <id>`，
// 请求结束输出 `DONE <gen> <prompt> <prompt_ms> <decode_ms> <finish> ...`，另有 `SAVE <path>` /
// `RESTORE <path>` 存取整段会话（含 KV）。带图请求走 `GENI <max_new> [key=value ...] <embeddings> <ids>`：
// 图像嵌入按名字在内存里交给引擎（进程内，不落盘），提示词里的 image_pad 由本类按视觉塔的 token 数展开。
#pragma once

#include "channel/text_channel.h"
#include "kvstore/kv_store.h"

#include <cstdint>
#include <memory>
#include <string>
#include <vector>

namespace selenode::model {

class BpeTokenizer;
class ChatTemplate;
class Qwen3VLVisionEncoder;
struct Qwen4ExpServeHost;

class Qwen4ExpChannel final : public channel::TextChannel {
public:
    Qwen4ExpChannel();
    ~Qwen4ExpChannel() override;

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

    // Qwen 系模板：思考段由模型自己写成 <think>…</think>；旧模板会把 opening
    // 标记预置在提示词里、只让模型吐收尾，所以 begin 里也带上模板的 assistant 头。
    channel::ThinkingMarkers thinking_markers() const override {
        return channel::ThinkingMarkers{
            {"<think>", "<thinking>", "<|im_start|>assistant", "assistant\n"},
            {"</think>", "</thinking>"}};
    }

    // 引擎的会话状态（线性注意力段 + 专家缓存）只按「整段会话续写」保存与恢复，
    // 不能回退到任意前缀：提示词必须严格延长上一轮已生成的 token 序列。
    bool append_only_context() const override { return true; }

    // KV 能力：整段会话只能整段还原；K/V 字节由引擎自己管理，单 token 字节数未知（0）。
    channel::KvCapability kv_capability() const override {
        channel::KvCapability cap;
        cap.truncatable = false;
        cap.append_only = true;
        cap.max_ctx = max_context_;
        cap.bytes_per_token = 0;
        cap.media_sensitive = true;
        return cap;
    }

    // 视觉输入：装载了 mmproj 时为真。
    bool supports_vision() const override { return vision_ != nullptr; }
    channel::Status encode_image(const channel::ImageInput& image,
                                 channel::MediaEmbedding* out) override;
    channel::Status media_tokens(channel::MediaTokens* out) const override;

private:
    channel::LoadConfig config_;
    int max_context_ = 0;
    std::unique_ptr<BpeTokenizer> tokenizer_;
    std::unique_ptr<ChatTemplate> chat_template_;
    std::string template_error_;
    int32_t eos_ = -1;
    std::unique_ptr<Qwen4ExpServeHost> engine_;
    // 视觉塔（mmproj，qwen3vl_merger）；纯文本模型为空。
    std::unique_ptr<Qwen3VLVisionEncoder> vision_;
    int32_t media_begin_ = -1;
    int32_t media_end_ = -1;
    int32_t media_placeholder_ = -1;
    // 当前请求的图像嵌入（SVE1 记录序列）：引擎按名字取用，DONE 之后清空。
    std::vector<uint8_t> media_blob_;
    std::string media_blob_name_;
    // 按智能体标识（cache_key）保存的整段会话：引擎写一份临时会话文件，本类把它切块
    // 进 kvstore 的 SSD 层并删掉临时文件；索引与生命周期（保留/淘汰/删除）由全局仓库统一管理。
    std::string fingerprint_;

    // 引擎的 SAVE / RESTORE：成功返回 true（REFUSED / FATAL / 超时都算失败）。
    bool engine_save(const std::string& path, int timeout_ms);
    bool engine_restore(const std::string& path, int timeout_ms);
    // 把引擎会话文件切成块写进 CAS，返回条目（blocks 非空即成功）。
    bool capture_session(kvstore::Entry* out, int64_t* written);
    // 把条目的块还原成临时会话文件并交给引擎，用完即删。
    bool restore_session(const kvstore::Entry& snapshot);
};

} // namespace selenode::model
