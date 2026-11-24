// 按 key（智能体标识）保存单序列 KV 前缀快照，供跨请求复用。
#include "kv_prefix_cache.h"

#include <algorithm>
#include <utility>

namespace ht {

size_t common_prefix_len(const std::vector<llama_token> & a,
                         const std::vector<llama_token> & b) {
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
                               std::vector<llama_token> tokens) {
    active_key_    = key;
    active_tokens_ = std::move(tokens);
}

void KvPrefixCache::clear_active() {
    active_key_.clear();
    active_tokens_.clear();
}

bool KvPrefixCache::has(const std::string & key) const {
    return entries_.find(key) != entries_.end();
}

bool KvPrefixCache::save(llama_context * ctx, const std::string & key,
                         const std::vector<llama_token> & tokens) {
    if (!enabled() || ctx == nullptr || key.empty() || tokens.empty()) {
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
    e.tokens    = tokens;
    e.state     = std::move(buf);
    e.last_used = ++clock_;
    total_bytes_ += static_cast<int64_t>(e.state.size());
    entries_.emplace(key, std::move(e));

    evict_locked();
    return true;
}

bool KvPrefixCache::load(llama_context * ctx, const std::string & key,
                         std::vector<llama_token> & tokens) {
    if (!enabled() || ctx == nullptr) {
        return false;
    }
    auto it = entries_.find(key);
    if (it == entries_.end()) {
        return false;
    }
    const size_t read = llama_state_seq_set_data_ext(
        ctx, it->second.state.data(), it->second.state.size(), 0,
        LLAMA_STATE_SEQ_FLAGS_NONE);
    if (read == 0) {
        // 快照与当前上下文不兼容，丢弃后回退全量 prefill。
        total_bytes_ -= static_cast<int64_t>(it->second.state.size());
        entries_.erase(it);
        return false;
    }
    it->second.last_used = ++clock_;
    tokens = it->second.tokens;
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
        auto victim = entries_.begin();
        for (auto it = entries_.begin(); it != entries_.end(); ++it) {
            if (it->second.last_used < victim->second.last_used) {
                victim = it;
            }
        }
        total_bytes_ -= static_cast<int64_t>(victim->second.state.size());
        entries_.erase(victim);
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
