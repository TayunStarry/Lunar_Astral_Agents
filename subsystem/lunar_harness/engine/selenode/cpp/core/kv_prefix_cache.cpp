// 按 key（智能体标识）保存单序列 KV 前缀快照，供跨请求复用。
#include "kv_prefix_cache.h"

#include <algorithm>
#include <atomic>
#include <utility>

namespace ht {

namespace {

// 快照搬运（D2H / H2D）按 15 GB/s 估算，只用于判断「恢复是否值得」。
constexpr int64_t kCopyBytesPerMs = 15'000'000;
// 恢复至少要能省下这么多位置的重算，才值得整份搬运。
// 只有相对阈值时，小快照的估算拷贝耗时会被摊成 0ms，退化成「哪怕只对上 5 个位置也恢复」。
constexpr llama_pos kMinRestorePos = 32;

struct KvStatsAtomic {
    std::atomic<int64_t> live_hits{0};
    std::atomic<int64_t> saved{0};
    std::atomic<int64_t> saved_bytes{0};
    std::atomic<int64_t> skip_oversize{0};
    std::atomic<int64_t> restored{0};
    std::atomic<int64_t> restored_bytes{0};
    std::atomic<int64_t> skip_short{0};
    std::atomic<int64_t> skip_missing{0};
    std::atomic<int64_t> dropped_bad{0};
    std::atomic<int64_t> evicted{0};
};

KvStatsAtomic g_stats;

} // namespace

KvStats kv_stats_snapshot() {
    KvStats s;
    s.live_hits      = g_stats.live_hits.load(std::memory_order_relaxed);
    s.saved          = g_stats.saved.load(std::memory_order_relaxed);
    s.saved_bytes    = g_stats.saved_bytes.load(std::memory_order_relaxed);
    s.skip_oversize  = g_stats.skip_oversize.load(std::memory_order_relaxed);
    s.restored       = g_stats.restored.load(std::memory_order_relaxed);
    s.restored_bytes = g_stats.restored_bytes.load(std::memory_order_relaxed);
    s.skip_short     = g_stats.skip_short.load(std::memory_order_relaxed);
    s.skip_missing   = g_stats.skip_missing.load(std::memory_order_relaxed);
    s.dropped_bad    = g_stats.dropped_bad.load(std::memory_order_relaxed);
    s.evicted        = g_stats.evicted.load(std::memory_order_relaxed);
    return s;
}

void kv_note_live_hit() {
    g_stats.live_hits.fetch_add(1, std::memory_order_relaxed);
}

// 进程级热点名单。名单很小（topK 个短标识），直接拷贝进局部副本比较：
// 读取发生在每次请求的前缀解析处，不能为了命中判断去抢一把长时间的锁。
namespace {
std::mutex       g_hot_mu;
std::vector<std::string> g_hot_agents;
} // namespace

void kv_set_hot_agents(const std::vector<std::string> & ids) {
    std::lock_guard<std::mutex> lock(g_hot_mu);
    g_hot_agents.assign(ids.begin(), ids.end());
}

bool kv_is_hot_agent(const std::string & key) {
    if (key.empty()) {
        return false;
    }
    std::lock_guard<std::mutex> lock(g_hot_mu);
    return std::find(g_hot_agents.begin(), g_hot_agents.end(), key) != g_hot_agents.end();
}

size_t common_prefix_len(const std::vector<KvKey> & a,
                         const std::vector<KvKey> & b) {
    const size_t n = std::min(a.size(), b.size());
    size_t i = 0;
    while (i < n && a[i] == b[i]) {
        ++i;
    }
    return i;
}

void KvPrefixCache::configure(int64_t limit_bytes) {
    limit_bytes_ = limit_bytes > 0 ? limit_bytes : 0;
    evict_locked();
}

void KvPrefixCache::set_active(const std::string & key,
                               std::vector<KvKey> keys, int priority) {
    active_key_      = key;
    active_keys_     = std::move(keys);
    active_priority_ = priority;
}

void KvPrefixCache::clear_active() {
    active_key_.clear();
    active_keys_.clear();
    active_priority_ = 0;
    dirty_           = false;
}

bool KvPrefixCache::has(const std::string & key) const {
    return entries_.find(key) != entries_.end();
}

bool KvPrefixCache::save(llama_context * ctx, const std::string & key,
                         const std::vector<KvKey> & keys, int priority) {
    if (!enabled() || ctx == nullptr || key.empty() || keys.empty()) {
        return false;
    }
    const size_t size =
        llama_state_seq_get_size_ext(ctx, 0, LLAMA_STATE_SEQ_FLAGS_NONE);
    if (size == 0) {
        return false;
    }
    // 单条快照就超过预算时，拷贝后必然被 LRU 淘汰：直接跳过，
    // 省下一次整段 KV 的 D2H 同步（上下文越长这次拷贝越贵）。
    if (limit_bytes_ > 0 && static_cast<int64_t>(size) > limit_bytes_) {
        g_stats.skip_oversize.fetch_add(1, std::memory_order_relaxed);
        return false;
    }
    std::vector<uint8_t> buf(size);
    const size_t written = llama_state_seq_get_data_ext(
        ctx, buf.data(), buf.size(), 0, LLAMA_STATE_SEQ_FLAGS_NONE);
    if (written == 0) {
        return false;
    }
    buf.resize(written);

    auto it = entries_.find(key);
    if (it != entries_.end()) {
        total_bytes_ -= static_cast<int64_t>(it->second.state.size());
        entries_.erase(it);
    }

    Entry e;
    e.keys      = keys;
    e.state     = std::move(buf);
    e.last_used = ++clock_;
    e.priority  = priority;
    total_bytes_ += static_cast<int64_t>(e.state.size());
    entries_.emplace(key, std::move(e));

    g_stats.saved.fetch_add(1, std::memory_order_relaxed);
    g_stats.saved_bytes.fetch_add(static_cast<int64_t>(written),
                                  std::memory_order_relaxed);

    evict_locked();
    return true;
}

bool KvPrefixCache::flush_active(llama_context * ctx) {
    // 档位 0 的智能体只在同一轮内复用现场 seq，不落快照。
    if (!dirty_ || active_key_.empty() || active_priority_ <= 0) {
        return false;
    }
    // 无论如何都清 dirty：保存失败（超预算）说明这份快照不值得留，
    // 不要在每次换 key 时重复尝试整段拷贝。
    dirty_ = false;
    return save(ctx, active_key_, active_keys_, active_priority_);
}

bool KvPrefixCache::restore(llama_context * ctx, const std::string & key,
                            const std::vector<KvKey> & prompt,
                            size_t & common_out, size_t * stored_len_out,
                            bool extend_only) {
    common_out = 0;
    if (stored_len_out != nullptr) {
        *stored_len_out = 0;
    }
    if (!enabled() || ctx == nullptr || key.empty()) {
        return false;
    }
    auto it = entries_.find(key);
    if (it == entries_.end()) {
        g_stats.skip_missing.fetch_add(1, std::memory_order_relaxed);
        return false;
    }
    if (stored_len_out != nullptr) {
        *stored_len_out = it->second.keys.size();
    }

    // 先 peek 算公共前缀，再决定是否整份搬运：恢复要把存量长度的 KV 全部
    // H2D 拷一遍，公共前缀太短时不如直接重算。
    const size_t common = common_prefix_len(it->second.keys, prompt);
    common_out = common;
    // 混合 / 循环架构的状态不能从尾部回退：只有 prompt 完整覆盖整份快照、
    // 并且还有新增内容时，恢复后才可以不裁剪直接续算。
    if (extend_only &&
        (common < it->second.keys.size() || prompt.size() <= it->second.keys.size())) {
        g_stats.skip_short.fetch_add(1, std::memory_order_relaxed);
        return false;
    }
    llama_pos common_pos = 0;
    for (size_t i = 0; i < common; ++i) {
        common_pos += prompt[i].n_pos;
    }
    const int64_t copy_ms =
        static_cast<int64_t>(it->second.state.size()) / kCopyBytesPerMs;
    // 单 token 重算按 ~1ms 量级保守估计：重算比搬运还便宜就放弃恢复。
    // 同时要求够长的公共前缀（绝对下限），避免「大快照 + 只对上几个位置」白拷一遍。
    const llama_pos need =
        std::max<llama_pos>(kMinRestorePos, static_cast<llama_pos>(copy_ms * 3 / 2));
    if (common_pos <= 0 || common_pos < need) {
        g_stats.skip_short.fetch_add(1, std::memory_order_relaxed);
        return false;
    }

    const size_t restored = llama_state_seq_set_data_ext(
        ctx, it->second.state.data(), it->second.state.size(), 0,
        LLAMA_STATE_SEQ_FLAGS_NONE);
    if (restored == 0) {
        // 快照与当前上下文不兼容，丢弃后回退全量 prefill。
        total_bytes_ -= static_cast<int64_t>(it->second.state.size());
        entries_.erase(it);
        g_stats.dropped_bad.fetch_add(1, std::memory_order_relaxed);
        return false;
    }
    it->second.last_used = ++clock_;
    g_stats.restored.fetch_add(1, std::memory_order_relaxed);
    g_stats.restored_bytes.fetch_add(
        static_cast<int64_t>(it->second.state.size()), std::memory_order_relaxed);
    return true;
}

void KvPrefixCache::drop(const std::string & key) {
    auto it = entries_.find(key);
    if (it == entries_.end()) {
        return;
    }
    total_bytes_ -= static_cast<int64_t>(it->second.state.size());
    entries_.erase(it);
}

void KvPrefixCache::clear() {
    entries_.clear();
    total_bytes_ = 0;
    clear_active();
}

void KvPrefixCache::evict_locked() {
    while (total_bytes_ > limit_bytes_ && !entries_.empty()) {
        // 先淘汰优先级最低的快照，同级按最久未用淘汰；
        // 人格快照（高优先级）只有在同级之间才会被换出。
        auto victim = entries_.begin();
        for (auto it = entries_.begin(); it != entries_.end(); ++it) {
            const Entry & cur = it->second;
            const Entry & vic = victim->second;
            if (cur.priority < vic.priority ||
                (cur.priority == vic.priority && cur.last_used < vic.last_used)) {
                victim = it;
            }
        }
        total_bytes_ -= static_cast<int64_t>(victim->second.state.size());
        entries_.erase(victim);
        g_stats.evicted.fetch_add(1, std::memory_order_relaxed);
    }
}

bool KvCacheRegistry::take(const std::string & fingerprint, KvPrefixCache & out) {
    if (fingerprint.empty()) {
        return false;
    }
    std::lock_guard<std::mutex> lk(mu_);
    auto it = entries_.find(fingerprint);
    if (it == entries_.end()) {
        return false;
    }
    out = std::move(it->second);
    entries_.erase(it);
    return true;
}

void KvCacheRegistry::put(const std::string & fingerprint, KvPrefixCache && cache) {
    if (fingerprint.empty()) {
        return;
    }
    std::lock_guard<std::mutex> lk(mu_);
    entries_[fingerprint] = std::move(cache);
}

void KvCacheRegistry::clear() {
    std::lock_guard<std::mutex> lk(mu_);
    entries_.clear();
}

KvCacheRegistry & kv_cache_registry() {
    static KvCacheRegistry registry;
    return registry;
}

} // namespace ht
