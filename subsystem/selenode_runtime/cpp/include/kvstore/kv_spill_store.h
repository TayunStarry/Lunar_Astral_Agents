// The conversation cache's SSD tier, implemented on the KV repository.
//
// Why here and not in the cache: the repository already owns the only SSD budget, the only LRU and the only sweep - the
// block repository dedups an append-only conversation's prefix for free.  The cache keeps deciding what is worth
// keeping and which entry serves a prompt; this class only moves its session files in and out of the store.
#pragma once

#include "kernel/core/spill_store.hpp"
#include "kvstore/kv_store.h"

#include <cstdint>
#include <string>
#include <vector>

namespace selenode::kvstore {

// Owner for one model + engine configuration: the store keys entries by (owner, key), so a session file written by
// another identity can never be adopted by this one (its bytes would mean something else).
std::string spill_owner(uint64_t model_fingerprint, uint64_t config_fingerprint);

class SpillStorage : public selenode::kernel::core::SpillStore {
public:
    bool enabled() const override;
    int64_t capacity_bytes() const override;
    int64_t used_bytes() const override;
    std::string location() const override;
    std::string temp_path(const char* suffix) override;
    std::string owner(uint64_t model_fingerprint, uint64_t config_fingerprint) const override;
    bool put(const std::string& owner, const std::string& key, const std::string& path,
             std::vector<int32_t> tokens, std::vector<uint8_t> meta, std::string& error) override;
    bool take(const std::string& owner, const std::string& key, const std::string& path, std::string& error) override;
    bool drop(const std::string& owner, const std::string& key) override;
    bool list(const std::string& owner, std::vector<Item>* out) override;
};

} // namespace selenode::kvstore
