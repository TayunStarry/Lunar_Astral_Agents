// The storage port of the conversation cache's SSD tier.
//
// What the split is: the conversation cache knows WHICH parked conversations are worth keeping and which one serves a
// prompt best (its checkpoints, its pictures, its steering); the KV repository knows WHERE the bytes live, HOW LONG they
// may stay and WHICH one goes when room runs out.  This header is the seam between the two - deliberately tiny and free
// of any dependency, so the cache keeps no folder, no budget and no cleaner of its own, and the repository needs to know
// nothing about conversations.
//
// One implementation exists: `kvstore::SpillStorage` (kvstore/kv_spill_store.h), which puts the session file's bytes
// into the content-addressed block repository, keys them by (model fingerprint, serial) and lets the repository's single
// SSD budget (`policy.ssd_mib`) decide their fate - the same budget, the same LRU, the same sweep as every agent's KV
// snapshot.
#pragma once

#include <cstdint>
#include <string>
#include <vector>

namespace selenode::kernel::core {

class SpillStore {
public:
    /// One entry the repository holds for an owner: what a restart needs to rebuild the cache's index without reading
    /// any session file (the key it was stored under, the tokens it covers, and the cache's own stub bytes).
    struct Item {
        std::string key;
        std::vector<int32_t> tokens;
        std::vector<uint8_t> meta;
        int64_t bytes = 0;   // the entry's own payload (blocks summed; shared blocks count in each entry)
    };

    virtual ~SpillStore() = default;

    /// Whether the tier is on: the repository has an SSD layer with a budget above zero.
    virtual bool enabled() const = 0;
    virtual int64_t capacity_bytes() const = 0;
    virtual int64_t used_bytes() const = 0;
    /// Where the bytes go, for the start of serve ('<dir>/blocks, <dir>/entries').
    virtual std::string location() const = 0;
    /// A scratch path the repository sweeps when it starts (it must be on the repository's own volume, so moving a
    /// session file in and out stays a read + a write, not a copy across disks).  The caller removes it.
    virtual std::string temp_path(const char* suffix) = 0;
    /// The owner string for one model + engine configuration: two identities never share entries.
    virtual std::string owner(uint64_t model_fingerprint, uint64_t config_fingerprint) const = 0;

    /// Takes the complete session file at `path` into the repository under `owner`/`key`: content-addressed blocks, a
    /// manifest written atomically after them, eviction of whatever the shared budget needs.  `meta` is kept with the
    /// entry and handed back by list().  False (with `error`) when the tier is off, the payload is larger than the whole
    /// tier, or the write failed; nothing of this call is left behind.
    virtual bool put(const std::string& owner, const std::string& key, const std::string& path,
                     std::vector<int32_t> tokens, std::vector<uint8_t> meta, std::string& error) = 0;
    /// Rebuilds the entry's session file at `path`.  The entry stays in the repository (the budget and the TTL reclaim
    /// it, not the read).  False: `path` is not written and `error` says why.
    virtual bool take(const std::string& owner, const std::string& key, const std::string& path, std::string& error) = 0;
    virtual bool drop(const std::string& owner, const std::string& key) = 0;
    /// Every entry `owner` holds, oldest use last.  False when the tier is off.
    virtual bool list(const std::string& owner, std::vector<Item>* out) = 0;
};

}  // namespace selenode::kernel::core
