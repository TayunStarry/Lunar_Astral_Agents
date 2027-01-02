#include "kvstore/kv_store.h"

#include "kvstore/kv_policy.h"
#include "kvstore/kv_stats.h"

#include <algorithm>
#include <cstdio>
#include <system_error>
#include <unordered_set>
#include <utility>

namespace selenode::kvstore {
namespace {

constexpr int64_t kMiB = 1024 * 1024;

uint64_t fnv1a(uint64_t hash, const void* data, size_t size) {
    const auto* bytes = static_cast<const uint8_t*>(data);
    for (size_t i = 0; i < size; ++i) {
        hash ^= bytes[i];
        hash *= 1099511628211ull;
    }
    return hash;
}

} // namespace

int64_t entry_bytes(const Entry& entry) { return static_cast<int64_t>(entry.state.size()); }

int64_t entry_disk_bytes(const Entry& entry) {
    int64_t total = 0;
    for (const BlockRef& block : entry.blocks) {
        total += block.bytes;
    }
    return total;
}

size_t common_prefix(const std::vector<int32_t>& cached, const std::vector<int32_t>& prompt) {
    const size_t limit = std::min(cached.size(), prompt.size());
    size_t n = 0;
    while (n < limit && cached[n] == prompt[n]) {
        ++n;
    }
    return n;
}

uint64_t media_hash_prefix(const std::vector<channel::MediaEmbedding>& media, size_t token_limit) {
    uint64_t hash = 1469598103934665603ull;
    bool any = false;
    for (const channel::MediaEmbedding& item : media) {
        if (item.token_offset < 0 || static_cast<size_t>(item.token_offset) >= token_limit) {
            continue;
        }
        any = true;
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
    return any ? hash : 0;
}

uint64_t media_hash(const std::vector<channel::MediaEmbedding>& media) {
    return media_hash_prefix(media, static_cast<size_t>(-1));
}

size_t used_bytes(size_t per_token, size_t total, int used) {
    if (used <= 0 || per_token == 0) {
        return 0;
    }
    const size_t want = per_token * static_cast<size_t>(used);
    return want < total ? want : total;
}

Store& Store::instance() {
    static Store instance;
    return instance;
}

bool Store::enabled() const {
    // 只看策略：两个 limit_ 都是「上次操作时刷新」的缓存值，冷启动时还没被赋过值。
    const Policy policy = current_policy();
    return policy.ram_mib > 0 || policy.ssd_mib > 0;
}

void Store::sync_disk_locked() {
    const Policy policy = current_policy();
    limit_bytes_ = policy.ram_mib > 0 ? static_cast<uint64_t>(policy.ram_mib) * kMiB : 0;
    disk_limit_bytes_ = policy.ssd_mib > 0 ? static_cast<uint64_t>(policy.ssd_mib) * kMiB : 0;
    if (policy.ssd_mib <= 0 && !disk_opened_) {
        // 未启用 SSD 时不应接触默认 KV 目录：既不 configure，也不 ensure_dirs
        // 或扫描 manifest。
        return;
    }
    const int64_t block_bytes = (policy.block_mib > 0 ? policy.block_mib : 4) * kMiB;
    const std::string dir = policy.ssd_dir.empty() ? std::string(disk::kDefaultDir) : policy.ssd_dir;
    if (disk_opened_ && dir == disk_dir_open_ && block_bytes == disk_block_bytes_open_) {
        const uint64_t disk_limit = policy.ssd_mib > 0 ? static_cast<uint64_t>(policy.ssd_mib) * kMiB : 0;
        const uint64_t ram_limit = policy.ram_mib > 0 ? static_cast<uint64_t>(policy.ram_mib) * kMiB : 0;
        const bool shrank = disk_limit < disk_limit_bytes_ || ram_limit < limit_bytes_;
        disk_limit_bytes_ = disk_limit;
        limit_bytes_ = ram_limit;
        if (shrank) {
            // 预算被调小：当场收敛，别等到下一次 put 才回收。
            evict_ram_locked(0);
            evict_disk_locked(0);
        }
        return;
    }
    // 换目录或换块大小：旧索引作废，按新配置重建（旧目录的 manifest 原地保留）。
    tables_.clear();
    block_refs_.clear();
    total_bytes_ = 0;
    total_disk_bytes_ = 0;
    clock_ = 0;
    disk::configure(dir, block_bytes);
    disk_dir_open_ = dir;
    disk_block_bytes_open_ = block_bytes;
    disk_opened_ = true;
    disk_limit_bytes_ = policy.ssd_mib > 0 ? static_cast<uint64_t>(policy.ssd_mib) * kMiB : 0;
    limit_bytes_ = policy.ram_mib > 0 ? static_cast<uint64_t>(policy.ram_mib) * kMiB : 0;
    if (policy.ssd_mib <= 0 || !disk::ensure_dirs()) {
        return;
    }
    std::vector<disk::Manifest> manifests;
    disk::load_manifests(&manifests);
    // 先按文件时间排序（旧的先入表），让重建后的 LRU 顺序与原写入顺序一致。
    for (disk::Manifest& m : manifests) {
        Slot slot;
        slot.entry.tokens = std::move(m.tokens);
        slot.entry.blocks = std::move(m.blocks);
        slot.entry.media_hash = m.media_hash;
        slot.entry.meta = std::move(m.meta);
        slot.priority = m.priority;
        slot.last_used = ++clock_;
        retain_blocks_locked(slot.entry.blocks);
        total_disk_bytes_ += entry_disk_bytes(slot.entry);
        tables_[m.owner][m.key] = std::move(slot);
    }
    std::unordered_set<std::string> live;
    live.reserve(block_refs_.size());
    for (const auto& item : block_refs_) {
        live.insert(item.first);
    }
    disk::sweep_orphans(live);
    physical_bytes_ = disk::physical_bytes();
    // 重启后总量可能超过新预算：立即回收到水位以内。
    evict_disk_locked(0);
}

// 按盘上的 manifest 重算「活」块集合并回炉：这样别的进程写下的条目（它的 manifest 在盘上）
// 不会被当成孤儿删掉，而任何没人引用的块（切块后条目没入表、进程中途退出）都会当场消失。
void Store::sweep_locked() {
    if (disk_limit_bytes_ == 0) return;
    std::vector<disk::Manifest> manifests;
    if (!disk::load_manifests(&manifests)) return;
    std::unordered_set<std::string> live;
    for (const disk::Manifest& m : manifests) {
        for (const BlockRef& block : m.blocks) {
            if (!block.sha.empty()) live.insert(block.sha);
        }
    }
    const int64_t freed = disk::sweep_orphans(live);
    physical_bytes_ = disk::physical_bytes();
    ++sweeps_;
    std::fprintf(stderr, "[kvstore] 清扫孤儿块：%lld 字节，块目录现为 %lld 字节（预算 %llu）\n",
                 static_cast<long long>(freed), static_cast<long long>(physical_bytes_),
                 static_cast<unsigned long long>(disk_limit_bytes_));
}

void Store::initialize() {
    std::lock_guard<std::mutex> lock(mu_);
    sync_disk_locked();
}

void Store::retain_blocks_locked(const std::vector<BlockRef>& blocks) {
    for (const BlockRef& block : blocks) {
        if (block.sha.empty()) continue;
        ++block_refs_[block.sha];
    }
}

void Store::release_blocks_locked(const std::vector<BlockRef>& blocks) {
    for (const BlockRef& block : blocks) {
        if (block.sha.empty()) continue;
        const auto it = block_refs_.find(block.sha);
        if (it == block_refs_.end()) continue;
        if (--it->second <= 0) {
            block_refs_.erase(it);
            disk::release(block);
            physical_bytes_ -= block.bytes;
            if (physical_bytes_ < 0) physical_bytes_ = 0;
        }
    }
}

void Store::report_locked(const std::string& owner) const {
    const auto it = tables_.find(owner);
    const Table empty;
    const Table& table = it == tables_.end() ? empty : it->second;
    int disk_count = 0;
    int64_t disk_bytes_total = 0;
    for (const auto& item : table) {
        if (!item.second.entry.blocks.empty()) {
            ++disk_count;
            disk_bytes_total += entry_disk_bytes(item.second.entry);
        }
    }
    stats().set_resident(owner, static_cast<int>(table.size() - static_cast<size_t>(disk_count)),
                         table_bytes_locked(table));
    stats().set_disk(owner, disk_count, disk_bytes_total);
}

int64_t Store::table_bytes_locked(const Table& table) const {
    int64_t total = 0;
    for (const auto& item : table) {
        total += entry_bytes(item.second.entry);
    }
    return total;
}

int64_t Store::table_disk_bytes_locked(const Table& table) const {
    int64_t total = 0;
    for (const auto& item : table) {
        total += entry_disk_bytes(item.second.entry);
    }
    return total;
}

void Store::evict_ram_locked(int64_t incoming) {
    while (total_bytes_ + incoming > static_cast<int64_t>(limit_bytes_)) {
        std::string victim_owner;
        Table::iterator victim;
        bool found = false;
        for (auto& table_item : tables_) {
            for (auto it = table_item.second.begin(); it != table_item.second.end(); ++it) {
                if (!it->second.entry.blocks.empty()) continue;   // SSD 层的条目不占 RAM 预算
                if (!found) {
                    victim_owner = table_item.first;
                    victim = it;
                    found = true;
                    continue;
                }
                const Slot& cand = it->second;
                const Slot& best = victim->second;
                // 优先级低者先走；同优先级按最近使用时间（LRU）。
                if (cand.priority < best.priority ||
                    (cand.priority == best.priority && cand.last_used < best.last_used)) {
                    victim_owner = table_item.first;
                    victim = it;
                }
            }
        }
        if (!found) {
            return;   // 已经没有可淘汰的条目，交给 put 判超预算
        }
        const int64_t freed = entry_bytes(victim->second.entry);
        total_bytes_ -= freed;
        Table& table = tables_[victim_owner];
        table.erase(victim);
        stats().note(Event::evicted, freed);
        report_locked(victim_owner);
    }
}

void Store::evict_disk_locked(int64_t incoming) {
    while (total_disk_bytes_ + incoming > static_cast<int64_t>(disk_limit_bytes_)) {
        std::string victim_owner;
        std::string victim_key;
        Table::iterator victim;
        bool found = false;
        for (auto& table_item : tables_) {
            for (auto it = table_item.second.begin(); it != table_item.second.end(); ++it) {
                if (it->second.entry.blocks.empty()) continue;   // RAM 层的条目不占 SSD 预算
                if (!found) {
                    victim_owner = table_item.first;
                    victim_key = it->first;
                    victim = it;
                    found = true;
                    continue;
                }
                const Slot& cand = it->second;
                const Slot& best = victim->second;
                if (cand.priority < best.priority ||
                    (cand.priority == best.priority && cand.last_used < best.last_used)) {
                    victim_owner = table_item.first;
                    victim_key = it->first;
                    victim = it;
                }
            }
        }
        if (!found) {
            return;
        }
        const int64_t freed = entry_disk_bytes(victim->second.entry);
        const std::vector<BlockRef> blocks = victim->second.entry.blocks;
        total_disk_bytes_ -= freed;
        Table& table = tables_[victim_owner];
        table.erase(victim);
        disk::remove_manifest(victim_owner, victim_key);
        release_blocks_locked(blocks);
        stats().note(Event::evicted, freed);
        report_locked(victim_owner);
    }
}

bool Store::put(const std::string& owner, const std::string& key, Entry entry, int priority) {
    if (owner.empty() || key.empty()) return false;
    std::lock_guard<std::mutex> lock(mu_);
    sync_disk_locked();
    if (entry.blocks.empty()) {
        return put_ram_locked(owner, key, std::move(entry), priority);
    }
    return put_disk_locked(owner, key, std::move(entry), priority);
}

bool Store::put_ram_locked(const std::string& owner, const std::string& key, Entry entry, int priority) {
    limit_bytes_ = current_policy().ram_mib > 0 ? static_cast<uint64_t>(current_policy().ram_mib) * kMiB : 0;
    if (limit_bytes_ == 0) {
        return false;
    }
    const int64_t incoming = entry_bytes(entry);
    if (incoming > static_cast<int64_t>(limit_bytes_)) {
        stats().note(Event::skip_oversize, incoming);
        return false;
    }
    Table& table = tables_[owner];
    const auto existing = table.find(key);
    if (existing != table.end()) {
        total_bytes_ -= entry_bytes(existing->second.entry);
        if (!existing->second.entry.blocks.empty()) {
            total_disk_bytes_ -= entry_disk_bytes(existing->second.entry);
            disk::remove_manifest(owner, key);
            release_blocks_locked(existing->second.entry.blocks);
        }
        table.erase(existing);
    }
    evict_ram_locked(incoming);
    Slot slot;
    slot.entry = std::move(entry);
    slot.priority = priority;
    slot.last_used = ++clock_;
    total_bytes_ += incoming;
    table[key] = std::move(slot);
    report_locked(owner);
    return true;
}

bool Store::put_disk_locked(const std::string& owner, const std::string& key, Entry entry, int priority) {
    const int64_t incoming = entry_disk_bytes(entry);
    if (disk_limit_bytes_ == 0 || incoming <= 0) {
        // SSD 层关闭或空快照：块已经写出来了，直接回收，不留孤儿。
        release_blocks_locked(entry.blocks);
        stats().note(Event::skip_oversize, incoming);
        return false;
    }
    if (incoming > static_cast<int64_t>(disk_limit_bytes_)) {
        release_blocks_locked(entry.blocks);
        stats().note(Event::skip_oversize, incoming);
        return false;
    }
    // 先按「本份也要放得下」腾空间，再写 manifest：写失败时不会留下"已统计但无清单"的条目。
    evict_disk_locked(incoming);
    disk::Manifest manifest;
    manifest.owner = owner;
    manifest.key = key;
    manifest.tokens = entry.tokens;
    manifest.blocks = entry.blocks;
    manifest.media_hash = entry.media_hash;
    manifest.priority = priority;
    manifest.meta = entry.meta;
    if (!disk::write_manifest(manifest)) {
        release_blocks_locked(entry.blocks);
        return false;
    }
    Table& table = tables_[owner];
    const auto existing = table.find(key);
    if (existing != table.end()) {
        total_bytes_ -= entry_bytes(existing->second.entry);
        total_disk_bytes_ -= entry_disk_bytes(existing->second.entry);
        const std::vector<BlockRef> old = existing->second.entry.blocks;
        table.erase(existing);
        // 先登记新引用再释放旧引用：两者共享的块不会被误删。
        retain_blocks_locked(entry.blocks);
        release_blocks_locked(old);
    } else {
        retain_blocks_locked(entry.blocks);
    }
    total_disk_bytes_ += incoming;
    Slot slot;
    slot.entry = std::move(entry);
    slot.priority = priority;
    slot.last_used = ++clock_;
    table[key] = std::move(slot);
    report_locked(owner);
    return true;
}

bool Store::take(const std::string& owner, const std::string& key, Entry* out) {
    if (out == nullptr) {
        return false;
    }
    std::lock_guard<std::mutex> lock(mu_);
    const auto table_it = tables_.find(owner);
    if (table_it == tables_.end()) {
        return false;
    }
    const auto it = table_it->second.find(key);
    if (it == table_it->second.end()) {
        return false;
    }
    it->second.last_used = ++clock_;
    total_bytes_ -= entry_bytes(it->second.entry);
    total_disk_bytes_ -= entry_disk_bytes(it->second.entry);
    *out = std::move(it->second.entry);
    table_it->second.erase(it);
    report_locked(owner);
    return true;
}

bool Store::has(const std::string& owner, const std::string& key) const {
    std::lock_guard<std::mutex> lock(mu_);
    const auto table_it = tables_.find(owner);
    return table_it != tables_.end() && table_it->second.count(key) > 0;
}

void Store::drop(const std::string& owner, const std::string& key) {
    std::lock_guard<std::mutex> lock(mu_);
    const auto table_it = tables_.find(owner);
    if (table_it == tables_.end()) {
        return;
    }
    const auto it = table_it->second.find(key);
    if (it == table_it->second.end()) {
        return;
    }
    total_bytes_ -= entry_bytes(it->second.entry);
    if (!it->second.entry.blocks.empty()) {
        total_disk_bytes_ -= entry_disk_bytes(it->second.entry);
        disk::remove_manifest(owner, key);
        release_blocks_locked(it->second.entry.blocks);
    }
    table_it->second.erase(it);
    report_locked(owner);
}

int Store::entries(const std::string& owner) const {
    std::lock_guard<std::mutex> lock(mu_);
    const auto it = tables_.find(owner);
    return it == tables_.end() ? 0 : static_cast<int>(it->second.size());
}

int64_t Store::bytes(const std::string& owner) const {
    std::lock_guard<std::mutex> lock(mu_);
    const auto it = tables_.find(owner);
    return it == tables_.end() ? 0 : table_bytes_locked(it->second);
}

int Store::disk_entries(const std::string& owner) const {
    std::lock_guard<std::mutex> lock(mu_);
    const auto it = tables_.find(owner);
    if (it == tables_.end()) return 0;
    int count = 0;
    for (const auto& item : it->second) {
        if (!item.second.entry.blocks.empty()) ++count;
    }
    return count;
}

int64_t Store::disk_bytes(const std::string& owner) const {
    std::lock_guard<std::mutex> lock(mu_);
    const auto it = tables_.find(owner);
    return it == tables_.end() ? 0 : table_disk_bytes_locked(it->second);
}

bool Store::disk_enabled() const {
    const Policy policy = current_policy();
    return policy.ssd_mib > 0;
}

int64_t Store::disk_capacity() {
    std::lock_guard<std::mutex> lock(mu_);
    sync_disk_locked();
    return static_cast<int64_t>(disk_limit_bytes_);
}

std::string Store::disk_location() const { return disk::dir(); }

int64_t Store::disk_used() const {
    std::lock_guard<std::mutex> lock(mu_);
    return total_disk_bytes_;
}

int64_t Store::disk_physical() {
    std::lock_guard<std::mutex> lock(mu_);
    sync_disk_locked();
    physical_bytes_ = disk::physical_bytes();
    return physical_bytes_;
}

bool Store::put_file(const std::string& owner, const std::string& key, const std::string& path,
                     std::vector<int32_t> tokens, std::vector<uint8_t> meta, int priority) {
    if (owner.empty() || key.empty() || path.empty()) return false;
    {
        std::lock_guard<std::mutex> lock(mu_);
        sync_disk_locked();
        if (disk_limit_bytes_ == 0) {
            stats().note(Event::skip_oversize, 0);
            return false;
        }
    }
    // 切块在锁外做：写盘不阻塞其它智能体的读写。
    Entry entry;
    std::string error;
    int64_t written = 0;
    if (!disk::chunk(path, &entry.blocks, &written, &error)) {
        return false;
    }
    entry.tokens = std::move(tokens);
    entry.meta = std::move(meta);
    std::lock_guard<std::mutex> lock(mu_);
    sync_disk_locked();
    physical_bytes_ += written;   // 这次真正落到盘上的字节（去重命中的块不在其中）
    const bool ok = put_disk_locked(owner, key, std::move(entry), priority);
    // 预算管的是「被引用的字节」，物理占用还包含没人引用的残块。这个计数只随本进程的加减漂移：
    // 别的进程写下的块、切块成功但没能入表的块都不在其中，所以临近预算时以盘上实际占用为准，
    // 越线就按盘上 manifest 重算活集合并回炉。
    if (physical_bytes_ > static_cast<int64_t>(disk_limit_bytes_) / 10 * 9) {
        physical_bytes_ = disk::physical_bytes();
    }
    if (physical_bytes_ > static_cast<int64_t>(disk_limit_bytes_)) sweep_locked();
    return ok;
}

bool Store::take_file(const std::string& owner, const std::string& key, const std::string& path) {
    if (path.empty()) return false;
    std::vector<BlockRef> blocks;
    {
        std::lock_guard<std::mutex> lock(mu_);
        const auto table_it = tables_.find(owner);
        if (table_it == tables_.end()) return false;
        const auto it = table_it->second.find(key);
        if (it == table_it->second.end() || it->second.entry.blocks.empty()) return false;
        it->second.last_used = ++clock_;
        blocks = it->second.entry.blocks;
    }
    // 还原同样在锁外：只借用块的副本，条目本身不动。
    std::string error;
    if (!disk::materialize(blocks, path, &error)) {
        return false;
    }
    return true;
}

bool Store::list(const std::string& owner, std::vector<std::pair<std::string, Entry>>* out) const {
    if (out == nullptr) return false;
    out->clear();
    std::lock_guard<std::mutex> lock(mu_);
    const auto table_it = tables_.find(owner);
    if (table_it == tables_.end()) return true;
    std::vector<std::pair<uint64_t, std::pair<std::string, Entry>>> rows;
    rows.reserve(table_it->second.size());
    for (const auto& item : table_it->second) {
        if (item.second.entry.blocks.empty()) continue;   // 只要 SSD 层的条目
        rows.emplace_back(item.second.last_used, std::make_pair(item.first, item.second.entry));
    }
    std::sort(rows.begin(), rows.end(),
              [](const auto& a, const auto& b) { return a.first != b.first ? a.first < b.first : a.second.first < b.second.first; });
    out->reserve(rows.size());
    for (auto& row : rows) out->push_back(std::move(row.second));
    return true;
}

void Store::clear() {
    std::lock_guard<std::mutex> lock(mu_);
    // 清内存索引与块引用计数，但保留 manifest 与块文件：它们跨进程有效，
    // 何时删除由 SSD 层预算决定。下一次 initialize() 会重新读回。
    for (const auto& item : tables_) {
        stats().set_resident(item.first, 0, 0);
        stats().set_disk(item.first, 0, 0);
    }
    tables_.clear();
    block_refs_.clear();
    total_bytes_ = 0;
    total_disk_bytes_ = 0;
    physical_bytes_ = 0;
    clock_ = 0;
    limit_bytes_ = 0;
    disk_limit_bytes_ = 0;
    disk_opened_ = false;
    disk_dir_open_.clear();
    disk_block_bytes_open_ = 0;
}

} // namespace selenode::kvstore
