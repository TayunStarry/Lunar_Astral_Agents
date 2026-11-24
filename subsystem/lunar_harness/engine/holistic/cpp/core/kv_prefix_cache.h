// 按 key（智能体标识）保存单序列 KV 上下文快照，供跨请求、跨模型切换复用。
#ifndef HT_KV_PREFIX_CACHE_H
#define HT_KV_PREFIX_CACHE_H

#include "llama.h"

#include <cstdint>
#include <mutex>
#include <string>
#include <unordered_map>
#include <vector>

namespace ht {

// 最近使用顺序的 KV 快照表。快照包含提示词与已解码的生成 token，
// 即 seq 0 的完整上下文。同一时刻只有一个快照位于 seq 0，
// 其余快照以 host 内存形式保存，按字节上限 LRU 淘汰。
class KvPrefixCache {
public:
    // limit_bytes <= 0 表示关闭上下文缓存。
    void configure(int64_t limit_bytes);

    bool enabled() const { return limit_bytes_ > 0; }

    // 当前 seq 0 已写入的 token 序列及其来源 key。
    void set_active(const std::string & key, std::vector<llama_token> tokens);
    void clear_active();

    const std::string & active_key() const { return active_key_; }
    const std::vector<llama_token> & active_tokens() const { return active_tokens_; }

    // 把当前 seq 0 的完整上下文存为 key 的快照（覆盖同 key 旧快照）。
    bool save(llama_context * ctx, const std::string & key,
              const std::vector<llama_token> & tokens);

    // 恢复 key 的快照并输出其 token 序列；失败时返回 false。
    bool load(llama_context * ctx, const std::string & key,
              std::vector<llama_token> & tokens);

    bool has(const std::string & key) const;
    void drop(const std::string & key);
    void clear();

    int64_t bytes() const { return total_bytes_; }

private:
    struct Entry {
        std::vector<llama_token> tokens;
        std::vector<uint8_t>     state;
        uint64_t                 last_used = 0;
    };

    void evict_locked();

    int64_t  limit_bytes_ = 0;
    int64_t  total_bytes_ = 0;
    uint64_t clock_       = 0;

    std::string              active_key_;
    std::vector<llama_token> active_tokens_;

    std::unordered_map<std::string, Entry> entries_;
};

// 跨句柄生命周期保存各模型的快照表：模型卸载（例如切换到绘图模型）
// 时把整张表寄存到这里，同一模型再次装载时取回，使跨智能体、跨模型
// 切换后的上下文不丢。fingerprint 由模型文件与 KV 布局共同决定。
class KvCacheRegistry {
public:
    // 取出 fingerprint 对应的缓存；不存在时保持 out 不变并返回 false。
    bool take(const std::string & fingerprint, KvPrefixCache & out);

    // 寄存 fingerprint 的缓存（覆盖同 fingerprint 旧值）。
    void put(const std::string & fingerprint, KvPrefixCache && cache);

    void clear();

private:
    std::mutex mu_;
    std::unordered_map<std::string, KvPrefixCache> entries_;
};

KvCacheRegistry & kv_cache_registry();

// 两个 token 序列的最长公共前缀长度。
size_t common_prefix_len(const std::vector<llama_token> & a,
                         const std::vector<llama_token> & b);

} // namespace ht

#endif // HT_KV_PREFIX_CACHE_H
