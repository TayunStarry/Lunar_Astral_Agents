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

// KV 位置键：一位文本 token 一个键；一张图片按像素内容哈希成一个键，
// 占用 n_pos 个位置（多模态模型 M-RoPE 下 n_pos 不一定等于 token 数）。
// 图片占位 token 对所有图片都相同，只用 token 比较会把不同图片当成同一段
// 上下文，所以图片必须按内容入键。
struct KvKey {
    uint64_t  value  = 0;     // 文本为 token id；图片为内容哈希低 64 位
    uint64_t  value2 = 0;     // 图片为内容哈希高 64 位；文本为 0
    llama_pos n_pos  = 1;     // 该键占用的位置数
    bool      image  = false;

    static KvKey from_token(llama_token id) {
        KvKey k;
        k.value = static_cast<uint64_t>(id);
        return k;
    }

    bool operator==(const KvKey & o) const {
        return image == o.image && n_pos == o.n_pos &&
               value == o.value && value2 == o.value2;
    }
    bool operator!=(const KvKey & o) const { return !(*this == o); }
};

// 两个键序列的最长公共前缀长度（按整键比较，图片键不会拆开）。
size_t common_prefix_len(const std::vector<KvKey> & a,
                         const std::vector<KvKey> & b);

// 最近使用顺序的 KV 快照表。快照包含提示词与已解码的生成 token，
// 即 seq 0 的完整上下文。同一时刻只有一个快照位于 seq 0，
// 其余快照以 host 内存形式保存，按字节上限淘汰。
//
// 淘汰顺序先看 priority（越大越不容易被淘汰），同级再按 LRU。
// 人格智能体（琉璃 / 月华）写入的快照设为高优先级，其余默认 0。
class KvPrefixCache {
public:
    // limit_bytes <= 0 表示关闭上下文缓存。
    void configure(int64_t limit_bytes);

    bool enabled() const { return limit_bytes_ > 0; }

    // 当前 seq 0 已写入的键序列及其来源 key。
    void set_active(const std::string & key, std::vector<KvKey> keys);
    void clear_active();

    const std::string & active_key() const { return active_key_; }
    const std::vector<KvKey> & active_keys() const { return active_keys_; }

    // 把当前 seq 0 的完整上下文存为 key 的快照（覆盖同 key 旧快照）。
    bool save(llama_context * ctx, const std::string & key,
              const std::vector<KvKey> & keys, int priority = 0);

    // 恢复 key 的快照并输出其键序列；失败时返回 false。
    bool load(llama_context * ctx, const std::string & key,
              std::vector<KvKey> & keys);

    bool has(const std::string & key) const;
    void drop(const std::string & key);
    void clear();

    int64_t bytes() const { return total_bytes_; }

private:
    struct Entry {
        std::vector<KvKey> keys;
        std::vector<uint8_t> state;
        uint64_t             last_used = 0;
        int                  priority  = 0;
    };

    void evict_locked();

    int64_t  limit_bytes_ = 0;
    int64_t  total_bytes_ = 0;
    uint64_t clock_       = 0;

    std::string             active_key_;
    std::vector<KvKey>      active_keys_;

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

} // namespace ht

#endif // HT_KV_PREFIX_CACHE_H
