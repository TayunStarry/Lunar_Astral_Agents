// KV 上下文快照：按智能体标识保存「提示词 + 已生成 token」对应的整段 KV，
// 供跨请求复用与跨模型切换（卸载寄存、重载恢复）使用。
//
// 只保存操作性状态（KV 字节与 token 序列），不承载语义记忆；语义记忆统一在
// engine/memory。快照按字节上限做 LRU 淘汰。
#pragma once

#include "channel/text_channel.h"

#include <cstdint>
#include <mutex>
#include <string>
#include <unordered_map>
#include <vector>

namespace selenode::model {

struct KvSnapshot {
    std::vector<int32_t> tokens;  // 快照覆盖的完整上下文 token
    std::vector<uint8_t> state;   // 各层 K/V 与递归状态的原始字节
    // 状态在外部文件里时非空（qwen4 引擎的会话文件：序列化、校验与流式 K/V 都在引擎内完成）。
    // 这种快照 state 为空、不计入字节预算，生命周期（保留/淘汰/删除文件）仍由本表统一管理。
    std::string external_path;
    // tokens 末位对应的 logits；为空表示全量命中后需要重新计算末位。
    std::vector<float> last_logits;
    // 媒体块指纹：带图请求的 token 序列无法区分图片内容，只有指纹一致才能复用。
    uint64_t media_hash = 0;
    uint64_t last_used = 0;
};

// 最长公共前缀长度。
//
// 快照（或现场 session）覆盖的是「上一轮请求 + 已生成 token」，下一次请求通常只到
// prompt 末尾，因此不能要求快照整体是请求的前缀；公共前缀之前的 KV 都可以直接复用。
size_t kv_common_prefix(const std::vector<int32_t>& cached, const std::vector<int32_t>& prompt);

// 媒体块指纹：同一图像/帧序列的编码结果确定，用嵌入内容做 FNV-1a 得到指纹。
// 无媒体时为 0。
uint64_t kv_media_hash(const std::vector<channel::MediaEmbedding>& media);

// KV cache 里前 used 个 token 占用的字节数。
//
// 缓存按 n_ctx 一次性分配，而一轮对话通常只用到几百到几千个 token；快照只搬运
// 已用部分，否则每次换标识都要整段拷贝（12B/8192 上是 1.2GB），快照预算也会被
// 空行吃掉，LRU 里放不下第二份。
// per_token：一个 token 的字节数（缓存张量的 nb[2]）；total：整张缓存的字节数。
size_t kv_used_bytes(size_t per_token, size_t total, int used);

// 单个模型（fingerprint）的快照表，按字节上限 LRU 淘汰。
class KvSnapshotCache {
public:
    // limit_bytes <= 0 表示关闭。
    void configure(int64_t limit_bytes);
    bool enabled() const { return limit_bytes_ > 0; }

    // 查询并刷新最近使用时间；命中时把快照移出到 out。
    bool get(const std::string& key, KvSnapshot* out);

    // 覆盖写入；单份快照超过预算时丢弃并返回 false。
    bool put(const std::string& key, KvSnapshot snapshot);

    bool has(const std::string& key) const;
    void drop(const std::string& key);
    void clear();

    int64_t bytes() const { return total_bytes_; }
    size_t entries() const { return entries_.size(); }

private:
    void evict_locked(int64_t incoming);

    int64_t limit_bytes_ = 0;
    int64_t total_bytes_ = 0;
    uint64_t clock_ = 0;
    std::unordered_map<std::string, KvSnapshot> entries_;
};

// 进程级寄存表：模型卸载时把整张快照表寄存到这里，同 fingerprint 再次装载时取回。
class KvSnapshotRegistry {
public:
    // 取出并移除；不存在时保持 out 不变并返回 false。
    bool take(const std::string& fingerprint, KvSnapshotCache* out);
    void put(const std::string& fingerprint, KvSnapshotCache cache);
    void clear();

private:
    std::mutex mu_;
    std::unordered_map<std::string, KvSnapshotCache> entries_;
};

KvSnapshotRegistry& kv_snapshot_registry();

} // namespace selenode::model
