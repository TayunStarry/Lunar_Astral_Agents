// qwen4exp 通道：qwen4 的唯一实现。
//
// 推理由 qwen4exp 引擎在同进程内承担（引擎编进本库，与主库共用同一个 CUDA 上下文，
// 源码在 cpp/kernel/src/qwen4 与 cpp/operator/src/qwen4，没有子进程、没有管道）。本类只做三件事：
// 拼引擎参数、把请求行与输出行搬进搬出、用主干 GGUF 元数据里的分词器与聊天模板在文本与 id 间转换。
//
// 引擎自带 serve 协议：输入 `GEN <max_new> [key=value ...] <id,id,...>`，输出逐 token 的 `T <id>`，
// 请求结束输出 `DONE <gen> <prompt> <prompt_ms> <decode_ms> <finish> ...`，另有 `SAVE <path>` /
// `RESTORE <path>` 存取整段会话（含 KV）。带图请求走 `GENI <max_new> [key=value ...] <embeddings> <ids>`：
// 图像嵌入按名字在内存里交给引擎（进程内，不落盘），提示词里的 image_pad 由本类按视觉塔的 token 数展开。
#pragma once

#include "channel/text_channel.h"
#include "model/kv_snapshot.h"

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

    // 引擎的会话状态（线性注意力段 + 专家缓存）只按「整段会话续写」保存与恢复，
    // 不能回退到任意前缀：提示词必须严格延长上一轮已生成的 token 序列。
    bool append_only_context() const override { return true; }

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
    // 按智能体标识（cache_key）保存的整段会话：快照指向引擎写的会话文件，
    // 生命周期（保留/淘汰/删除）由 kv_snapshot_registry 统一管理。
    KvSnapshotCache snapshots_;
    std::string fingerprint_;
    // 本模型的快照目录（<kv_snapshot_dir>/<主干文件名>/），每个智能体一个会话文件。
    std::string snapshot_dir_;

    // 引擎的 SAVE / RESTORE：成功返回 true（REFUSED / FATAL / 超时都算失败）。
    bool engine_save(const std::string& path, int timeout_ms);
    bool engine_restore(const std::string& path, int timeout_ms);
    // 某个智能体标识对应的会话文件路径。
    std::string snapshot_path(const std::string& key) const;
    // 会话文件旁的元数据（覆盖的 token 序列与媒体指纹）：冷启动后按 key 恢复要靠它判断前缀。
    static bool load_snapshot_meta(const std::string& session_path, KvSnapshot* out);
    static void write_snapshot_meta(const std::string& session_path, const KvSnapshot& snapshot);
    // 把目录里的会话文件按最旧优先删到总预算（MiB）以内；total_mb <= 0 表示不限制。
    static void prune_snapshots(const std::string& dir, int total_mb);
};

} // namespace selenode::model
