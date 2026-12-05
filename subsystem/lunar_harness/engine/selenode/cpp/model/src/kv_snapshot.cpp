#include "selenode/model/kv_snapshot.h"

#include <algorithm>
#include <cstring>
#include <utility>

namespace selenode::model {
namespace {

uint64_t fnv1a(uint64_t hash, const void* data, size_t size) {
    const auto* bytes = static_cast<const uint8_t*>(data);
    for (size_t i = 0; i < size; ++i) {
        hash ^= bytes[i];
        hash *= 1099511628211ull;
    }
    return hash;
}

} // namespace

size_t kv_common_prefix(const std::vector<int32_t>& cached, const std::vector<int32_t>& prompt) {
    const size_t limit = std::min(cached.size(), prompt.size());
    size_t n = 0;
    while (n < limit && cached[n] == prompt[n]) {
        ++n;
    }
    return n;
}

uint64_t kv_media_hash(const std::vector<channel::MediaEmbedding>& media) {
    if (media.empty()) {
        return 0;
    }
    uint64_t hash = 1469598103934665603ull;
    for (const channel::MediaEmbedding& item : media) {
        const int32_t head[7] = {item.token_offset,
                                 item.n_tokens,
                                 item.grid_w,
                                 item.grid_h,
                                 item.linear_positions ? 1 : 0,
                                 static_cast<int32_t>(item.content_hash & 0xFFFFFFFFu),
                                 static_cast<int32_t>(item.content_hash >> 32)};
        hash = fnv1a(hash, head, sizeof(head));
        hash = fnv1a(hash, item.values.data(), item.values.size() * sizeof(float));
    }
    return hash;
}

size_t kv_used_bytes(size_t per_token, size_t total, int used) {
    if (used <= 0 || per_token == 0) {
        return 0;
    }
    const size_t want = per_token * static_cast<size_t>(used);
    return want < total ? want : total;
}

void KvSnapshotCache::configure(int64_t limit_bytes) {
    limit_bytes_ = limit_bytes > 0 ? limit_bytes : 0;
    if (limit_bytes_ <= 0) {
        clear();
        return;
    }
    evict_locked(0);
}

bool KvSnapshotCache::get(const std::string& key, KvSnapshot* out) {
    if (out == nullptr) {
        return false;
    }
    const auto it = entries_.find(key);
    if (it == entries_.end()) {
        return false;
    }
    it->second.last_used = ++clock_;
    *out = std::move(it->second);
    total_bytes_ -= static_cast<int64_t>(out->state.size());
    entries_.erase(it);
    return true;
}

bool KvSnapshotCache::put(const std::string& key, KvSnapshot snapshot) {
    if (limit_bytes_ <= 0) {
        return false;
    }
    const int64_t incoming = static_cast<int64_t>(snapshot.state.size());
    if (incoming > limit_bytes_) {
        return false;
    }
    drop(key);
    evict_locked(incoming);
    snapshot.last_used = ++clock_;
    entries_[key] = std::move(snapshot);
    total_bytes_ += incoming;
    return true;
}

bool KvSnapshotCache::has(const std::string& key) const {
    return entries_.find(key) != entries_.end();
}

void KvSnapshotCache::drop(const std::string& key) {
    const auto it = entries_.find(key);
    if (it == entries_.end()) {
        return;
    }
    total_bytes_ -= static_cast<int64_t>(it->second.state.size());
    entries_.erase(it);
}

void KvSnapshotCache::clear() {
    entries_.clear();
    total_bytes_ = 0;
}

void KvSnapshotCache::evict_locked(int64_t incoming) {
    while (!entries_.empty() && total_bytes_ + incoming > limit_bytes_) {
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

bool KvSnapshotRegistry::take(const std::string& fingerprint, KvSnapshotCache* out) {
    if (out == nullptr) {
        return false;
    }
    std::lock_guard<std::mutex> lk(mu_);
    const auto it = entries_.find(fingerprint);
    if (it == entries_.end()) {
        return false;
    }
    *out = std::move(it->second);
    entries_.erase(it);
    return true;
}

void KvSnapshotRegistry::put(const std::string& fingerprint, KvSnapshotCache cache) {
    std::lock_guard<std::mutex> lk(mu_);
    entries_[fingerprint] = std::move(cache);
}

void KvSnapshotRegistry::clear() {
    std::lock_guard<std::mutex> lk(mu_);
    entries_.clear();
}

KvSnapshotRegistry& kv_snapshot_registry() {
    static KvSnapshotRegistry registry;
    return registry;
}

} // namespace selenode::model
