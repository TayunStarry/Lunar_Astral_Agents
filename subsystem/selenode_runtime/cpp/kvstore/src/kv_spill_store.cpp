#include "kvstore/kv_spill_store.h"

#include <cstdio>
#include <string>

namespace selenode::kvstore {
namespace {

// 会话缓存的条目优先级：它只在 RAM 层已经放不下时才写盘，属于「值得留但不是人格级」的一档；
// 与智能体快照共用全库「优先级 → LRU」淘汰，数值比人格低、比一次性调用高。
constexpr int kSpillPriority = 1;

std::string hex16(uint64_t value) {
    char buffer[24];
    std::snprintf(buffer, sizeof buffer, "%016llx", static_cast<unsigned long long>(value));
    return std::string(buffer, 16);
}

} // namespace

std::string spill_owner(uint64_t model_fingerprint, uint64_t config_fingerprint) {
    return "conv:" + hex16(model_fingerprint) + "-" + hex16(config_fingerprint);
}

bool SpillStorage::enabled() const { return store().disk_enabled(); }

int64_t SpillStorage::capacity_bytes() const { return store().disk_capacity(); }

int64_t SpillStorage::used_bytes() const { return store().disk_used(); }

std::string SpillStorage::location() const { return store().disk_location(); }

std::string SpillStorage::temp_path(const char* suffix) {
    // 临时区属于仓库：先确保目录在，否则会话文件的第一笔写就会失败。
    disk::ensure_dirs();
    return disk::temp_path(suffix);
}

std::string SpillStorage::owner(uint64_t model_fingerprint, uint64_t config_fingerprint) const {
    return spill_owner(model_fingerprint, config_fingerprint);
}

bool SpillStorage::put(const std::string& owner, const std::string& key, const std::string& path,
                       std::vector<int32_t> tokens, std::vector<uint8_t> meta, std::string& error) {
    if (!store().disk_enabled()) {
        error = "the SSD tier is off (policy ssd_mib is 0)";
        return false;
    }
    if (!store().put_file(owner, key, path, std::move(tokens), std::move(meta), kSpillPriority)) {
        error = "the KV repository refused the entry (bigger than the SSD budget, or the write failed)";
        return false;
    }
    return true;
}

bool SpillStorage::take(const std::string& owner, const std::string& key, const std::string& path,
                        std::string& error) {
    if (!store().take_file(owner, key, path)) {
        error = "the KV repository could not rebuild entry " + key + " (" + path + ")";
        return false;
    }
    return true;
}

bool SpillStorage::drop(const std::string& owner, const std::string& key) {
    store().drop(owner, key);
    return true;
}

bool SpillStorage::list(const std::string& owner, std::vector<Item>* out) {
    if (out == nullptr) return false;
    out->clear();
    std::vector<std::pair<std::string, Entry>> rows;
    if (!store().list(owner, &rows)) return false;
    out->reserve(rows.size());
    for (auto& row : rows) {
        Item item;
        item.key = std::move(row.first);
        item.tokens = std::move(row.second.tokens);
        item.meta = std::move(row.second.meta);
        item.bytes = entry_disk_bytes(row.second);
        out->push_back(std::move(item));
    }
    return true;
}

} // namespace selenode::kvstore
