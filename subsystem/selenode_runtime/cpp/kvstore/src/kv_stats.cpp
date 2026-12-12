#include "kvstore/kv_stats.h"

#include "nlohmann/json.hpp"

#include <algorithm>
#include <map>

namespace selenode::kvstore {
namespace {

constexpr double kMiB = 1024.0 * 1024.0;

} // namespace

Stats& Stats::instance() {
    static Stats instance;
    return instance;
}

void Stats::note(Event event, int64_t bytes) {
    const double mb = static_cast<double>(bytes) / kMiB;
    std::lock_guard<std::mutex> lock(mu_);
    switch (event) {
        case Event::live_hit: ++live_hits_; break;
        case Event::restored: ++restored_; restored_mb_ += mb; break;
        case Event::saved: ++saved_; saved_mb_ += mb; break;
        case Event::skip_missing: ++skip_missing_; break;
        case Event::skip_short: ++skip_short_; break;
        case Event::skip_oversize: ++skip_oversize_; break;
        case Event::dropped_bad: ++dropped_bad_; break;
        case Event::evicted: ++evicted_; break;
    }
}

void Stats::set_resident(const std::string& owner, int entries, int64_t bytes) {
    if (owner.empty()) return;
    std::lock_guard<std::mutex> lock(mu_);
    resident_[owner] = Resident{entries, bytes};
}

void Stats::set_disk(const std::string& owner, int entries, int64_t bytes) {
    if (owner.empty()) return;
    std::lock_guard<std::mutex> lock(mu_);
    disk_[owner] = Resident{entries, bytes};
}

void Stats::clear_resident(const std::string& owner) {
    std::lock_guard<std::mutex> lock(mu_);
    resident_.erase(owner);
}

std::string Stats::json(int tier) const {
    int64_t entries = 0;
    int64_t bytes = 0;
    int64_t disk_entries = 0;
    int64_t disk_bytes = 0;
    {
        std::lock_guard<std::mutex> lock(mu_);
        for (const auto& item : resident_) {
            entries += item.second.entries;
            bytes += item.second.bytes;
        }
        for (const auto& item : disk_) {
            disk_entries += item.second.entries;
            disk_bytes += item.second.bytes;
        }
        nlohmann::json out;
        out["tier"] = tier;
        out["live_hits"] = live_hits_;
        out["saved"] = saved_;
        out["saved_mb"] = saved_mb_;
        out["restored"] = restored_;
        out["restored_mb"] = restored_mb_;
        out["skip_oversize"] = skip_oversize_;
        out["skip_short"] = skip_short_;
        out["skip_missing"] = skip_missing_;
        out["dropped_bad"] = dropped_bad_;
        out["evicted"] = evicted_;
        out["resident_mb"] = static_cast<double>(bytes) / kMiB;
        out["entries"] = entries;
        out["disk_entries"] = disk_entries;
        out["disk_mb"] = static_cast<double>(disk_bytes) / kMiB;
        return out.dump();
    }
}

std::string Stats::inventory_json() const {
    // 按 owner 排序输出：同一份输入产生同一份清单，便于对账与回归比对。
    std::map<std::string, Resident> sorted;
    std::map<std::string, Resident> sorted_disk;
    {
        std::lock_guard<std::mutex> lock(mu_);
        sorted.insert(resident_.begin(), resident_.end());
        sorted_disk.insert(disk_.begin(), disk_.end());
    }
    nlohmann::json models = nlohmann::json::array();
    for (const auto& item : sorted) {
        nlohmann::json row;
        row["owner"] = item.first;
        row["entries"] = item.second.entries;
        row["bytes"] = item.second.bytes;
        const auto disk_it = sorted_disk.find(item.first);
        row["disk_entries"] = disk_it == sorted_disk.end() ? 0 : disk_it->second.entries;
        row["disk_bytes"] = disk_it == sorted_disk.end() ? 0 : disk_it->second.bytes;
        models.push_back(std::move(row));
    }
    nlohmann::json out;
    out["models"] = std::move(models);
    return out.dump();
}

void Stats::reset() {
    std::lock_guard<std::mutex> lock(mu_);
    live_hits_ = 0;
    saved_ = 0;
    restored_ = 0;
    skip_missing_ = 0;
    skip_short_ = 0;
    skip_oversize_ = 0;
    dropped_bad_ = 0;
    evicted_ = 0;
    saved_mb_ = 0.0;
    restored_mb_ = 0.0;
    resident_.clear();
    disk_.clear();
}

} // namespace selenode::kvstore
