// include/kernel/core/shard_manifest.hpp - synthesize a pack manifest from GGUF shards.
//
// The pack's `index.txt` is written offline by tools/pack_index.py from a REPACKED (de-fused) GGUF.  This builds
// the same manifest straight from a standard published file (Unsloth split GGUFs, fused tensors and all), so the
// engine can load the file as shipped: every row points INTO the shard that holds its bytes (file id >= 16), so
// no weight is copied to disk.  The arena the rows describe is byte-identical to the one the packed manifest
// describes - the de-fusing is a row slice, and the two conversions are the pack's own (see docs).
#pragma once

#include <string>
#include <vector>

namespace selenode::kernel::core {

/// Writes `<dir>/index.txt` and `<dir>/native_experts.txt` from `shards[0..]` (a split model, shard 0 first).
/// `n_layers` and the tensor shapes come from the file itself (core::geometry_from_gguf), so a 41-block file
/// with an in-file MTP block produces the 40-layer trunk's manifest.  Refuses rather than guesses when a tensor
/// the FORM table needs is missing or has an unexpected type.
bool manifest_from_shards(const std::vector<std::string>& shards, const std::string& dir, std::string& err);

/// Whether `<dir>/index.txt` is already a manifest for these shards (same shard paths AND same per-file byte sizes
/// and mtimes - the `# shards-sig` header line); false when it is missing, stale or lacks the signature, and must
/// be rebuilt.  Cheap: reads the header lines only.
bool manifest_is_current(const std::vector<std::string>& shards, const std::string& dir);

}  // namespace selenode::kernel::core
