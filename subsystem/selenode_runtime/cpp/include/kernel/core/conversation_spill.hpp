#pragma once
// include/kernel/core/conversation_spill.hpp - the SSD tier of the conversation cache (phase P2 of the admission design,
// RESULTS-ENG-1116.md): where a parked conversation goes when RAM refuses it.
//
// Where the bytes live is not decided here any more.  The tier keeps a SpillStore (spill_store.hpp) - one
// implementation, kvstore::SpillStorage, over the KV repository's content-addressed block store - so this file only
// answers: which parked conversations are worth the disk (SpillCost), which entry serves a prompt best (best), and which
// entries a longer write supersedes.  The folder, the budget and the cleaner all belong to the repository now: one SSD
// budget (policy.ssd_mib) covers the agent KV snapshots and these sessions alike, one LRU evicts them, one sweep reclaims
// the blocks nobody references.
//
// Consequences worth knowing:
//   - an append-only conversation costs only its changed tail: the prefix blocks already in the store are reused, so the
//     same session written twice does not occupy twice the disk;
//   - a manifest is the commit point (blocks first, manifest after, atomically): a crash leaves orphaned blocks that the
//     next start sweeps, never a half-written session that reads back as valid;
//   - entries survive a restart by construction (the manifest is the index), so --conversation-spill-persist and the
//     per-process folder are gone; what the cache keeps is the matching stub, and that travels in the entry's meta.
//
// The cache still writes a real session file (conversation_file.hpp: a temporary name, then a rename; bounded reads) and
// hands it over: a read back is a materialize + a bounded session read, exactly the file the engine expects.

#include "kernel/core/conversation_cache.hpp"
#include "kernel/core/conversation_file.hpp"
#include "kernel/core/spill_store.hpp"

#include <algorithm>
#include <condition_variable>
#include <cstring>
#include <cstdint>
#include <deque>
#include <filesystem>
#include <functional>
#include <mutex>
#include <optional>
#include <string>
#include <system_error>
#include <thread>
#include <utility>
#include <vector>

#if defined(_WIN32)
#ifndef NOMINMAX
#define NOMINMAX
#endif
#ifndef WIN32_LEAN_AND_MEAN
#define WIN32_LEAN_AND_MEAN
#endif
#include <windows.h>
#elif defined(__linux__)
#include <sys/resource.h>
#include <sys/syscall.h>
#include <unistd.h>
#endif

namespace selenode::kernel::core {

namespace spill_detail {
/// The calling thread gives way (the SSD tier's background writer, P2 step 2c): on Linux nice +10 and the lowest best-effort I/O
/// level (not the idle class, which a steady stream of expert reads could starve - and a starved writer would hold the serve loop
/// at its next push); on Windows a below-normal thread priority; elsewhere nothing.  Best effort: a refusal changes nothing.
inline void lower_thread_priority() {
#if defined(_WIN32)
    (void) SetThreadPriority(GetCurrentThread(), THREAD_PRIORITY_BELOW_NORMAL);
#elif defined(__linux__)
    const long tid = ::syscall(SYS_gettid);
    (void) ::setpriority(PRIO_PROCESS, (id_t) tid, 10);
    constexpr int kWhoProcess = 1, kClassBestEffort = 2, kLowest = 7, kClassShift = 13;
    (void) ::syscall(SYS_ioprio_set, kWhoProcess, (int) tid, (kClassBestEffort << kClassShift) | kLowest);
#endif
}
}  // namespace spill_detail

/// Whether a conversation is worth writing to the SSD tier: reading it back (and writing it first) must cost less than reading its
/// prompt again.  A parked image has a fixed-size running state (about 236 MB on Qwen3.8-Flash-Next) whatever its length, so a short
/// conversation is cheaper to re-read than to round-trip through the disk, and a long one is not (l620, RTX PRO 5000: a 51-token
/// conversation re-read in about 220 ms against 120 ms written + 220 ms read back; an 8K one 1.6 s against about 0.5 s).  The speeds
/// are this engine's own, measured as it runs (moving averages; defaults until the first measurement: 2 tokens per ms - a mid-range
/// card's prompt speed - and 1 GB/s each way).  The prompt speed is learned only from passes of at least kMinTokens fresh tokens, so
/// a request's fixed costs do not make re-reading look slow.
struct SpillCost {
    static constexpr int64_t kMinTokens = 512;
    static constexpr double kAlpha = 0.3, kMargin = 1.25;
    double reread_tokens_per_ms = 2.0;
    double write_bytes_per_ms = 1.0e6, read_bytes_per_ms = 1.0e6;
    static void blend(double& avg, double sample) {
        if (sample > 0.0 && sample < 1e300) avg = avg * (1.0 - kAlpha) + sample * kAlpha;
    }
    void saw_prompt(int64_t tokens, double ms) { if (tokens >= kMinTokens && ms > 0.0) blend(reread_tokens_per_ms, (double) tokens / ms); }
    void saw_write(uint64_t bytes, double ms) { if (bytes > 0 && ms > 0.0) blend(write_bytes_per_ms, (double) bytes / ms); }
    void saw_read(uint64_t bytes, double ms) { if (bytes > 0 && ms > 0.0) blend(read_bytes_per_ms, (double) bytes / ms); }
    double reread_ms(int64_t tokens) const { return tokens > 0 ? (double) tokens / reread_tokens_per_ms : 0.0; }
    double round_trip_ms(uint64_t bytes) const { return (double) bytes / write_bytes_per_ms + (double) bytes / read_bytes_per_ms; }
    bool worth(int64_t tokens, uint64_t bytes) const { return reread_ms(tokens) > kMargin * round_trip_ms(bytes); }
};

/// The SSD tier of the conversation cache: the parked conversations a SpillStore holds for this model + configuration, and the
/// matching stubs that say which of them serves a prompt.  Creation and budget belong to the store (see the top of this file).
class ConversationSpill {
public:
    struct Entry {
        uint64_t serial = 0;
        uint64_t bytes = 0;                               // the session file this entry was written from
        bool cvec = false;
        uint64_t loop_key = 0;
        uint64_t used = 0;                                // last use (written, matched-and-read): the oldest goes first
        ConversationCheckpoint live;                      // ids and images only
        std::vector<ConversationCheckpoint> checkpoints;   // ids and images only
    };

    /// Opens the tier over `store` for the model + configuration `id`: the entries a previous run left for that identity are
    /// adopted (oldest use first, counted in `*adopted`), anything of that identity whose stub does not read back is dropped.
    /// False (with `error`) when there is no store or its SSD layer is off; the tier is then disabled, not fatal.
    bool open(SpillStore* store, const SessionFileIdentity& id, std::string& error, size_t* adopted = nullptr) {
        std::lock_guard<std::mutex> lk(mu_);
        entries_.clear();
        tick_ = 0;
        next_serial_ = 1;
        store_ = store;
        owner_.clear();
        if (adopted) *adopted = 0;
        if (store_ == nullptr) { error = "no SSD store"; return false; }
        owner_ = store_->owner(id.model, id.config);
        if (!store_->enabled()) {
            error = "the SSD tier is off (kv policy ssd_mib is 0)";
            return false;
        }
        std::vector<SpillStore::Item> items;
        if (!store_->list(owner_, &items)) { error = "the SSD store cannot list its entries"; return false; }
        for (auto& item : items) {
            Entry e;
            if (!parse_stub(item, e)) { store_->drop(owner_, item.key); continue; }
            e.used = ++tick_;   // (the store lists oldest use first)
            if (e.serial >= next_serial_) next_serial_ = e.serial + 1;
            entries_.push_back(std::move(e));
        }
        if (adopted) *adopted = entries_.size();
        return true;
    }
    bool enabled() const { std::lock_guard<std::mutex> lk(mu_); return enabled_locked(); }
    /// Entries live in the store, which keeps them across restarts: always true when open (kept for the callers' logs).
    bool persistent() const { return true; }
    size_t size() const { std::lock_guard<std::mutex> lk(mu_); return entries_.size(); }
    /// The tier's own payload (the session files it holds; blocks shared with earlier entries of the same conversation count once
    /// here and are deduped in the store).
    uint64_t bytes() const {
        std::lock_guard<std::mutex> lk(mu_);
        uint64_t total = 0;
        for (const Entry& e : entries_) total += e.bytes;
        return total;
    }
    /// What the store's whole SSD layer may hold (all models, all agents, these sessions), and what it holds now.
    int64_t capacity() const { return store_ != nullptr ? store_->capacity_bytes() : 0; }
    int64_t store_used() const { return store_ != nullptr ? store_->used_bytes() : 0; }
    std::string dir() const { return store_ != nullptr ? store_->location() : std::string(); }
    Entry entry(size_t i) const { std::lock_guard<std::mutex> lk(mu_); return entries_.at(i); }
    /// the entry `serial` (a copy), if it is still listed
    std::optional<Entry> find(uint64_t serial) const {
        std::lock_guard<std::mutex> lk(mu_);
        const size_t i = index_locked(serial);
        return i == SIZE_MAX ? std::nullopt : std::optional<Entry>(entries_[i]);
    }

    /// Writes `image` into the tier (its serial in `*serial_out`).  False (with `error`) when the tier is off, the store refuses it
    /// (larger than the whole SSD budget, no room, a failed write) - nothing of this call is left behind then.  The session file is
    /// written and handed over outside the lock.
    bool put(const SavedConversation& image, const SessionFileIdentity& id, std::string& error, uint64_t* serial_out = nullptr) {
        uint64_t serial = 0;
        std::string owner;
        {
            std::lock_guard<std::mutex> lk(mu_);
            if (!enabled_locked()) { error = "the SSD tier is off"; return false; }
            if (owner_ != store_->owner(id.model, id.config)) {
                error = "the tier belongs to another model or configuration";
                return false;
            }
            serial = next_serial_;
            owner = owner_;
        }
        const std::string key = key_of(serial);
        const std::string tmp = store_->temp_path(".session");
        size_t written = 0;
        bool ok = false;
        if (session_file_write(tmp, image, id, written, error)) {
            std::vector<uint8_t> meta;
            encode_stub(image, written, meta);
            ok = store_->put(owner, key, tmp, image.live.ids, std::move(meta), error);
        }
        std::error_code ec;
        std::filesystem::remove(std::filesystem::path(tmp), ec);
        if (!ok) return false;

        Entry e;
        e.serial = serial;
        e.bytes = written;
        e.cvec = image.cvec;
#ifdef SNK_WITH_LOOP
        e.loop_key = image.loop_key;
#endif
        e.live = stub(image.live);
        for (const auto& c : image.checkpoints) e.checkpoints.push_back(stub(c));
        std::vector<std::string> gone;
        {
            std::lock_guard<std::mutex> lk(mu_);
            next_serial_ = serial + 1;
            e.used = ++tick_;
            // the same conversation grown: an entry whose tokens are a prefix of this one's is served by this one in full
            for (size_t i = entries_.size(); i-- > 0;)
                if (superseded_by(entries_[i], image)) {
                    gone.push_back(key_of(entries_[i].serial));
                    entries_.erase(entries_.begin() + (std::ptrdiff_t) i);
                }
            entries_.push_back(std::move(e));
        }
        // (outside our lock: the store's budget is global and its drop is its own business)
        for (const auto& stale : gone) store_->drop(owner, stale);
        if (serial_out) *serial_out = serial;
        return true;
    }

    /// The entry and the prefix it gives `prompt`, by the RAM cache's rule (ConversationCache::best): its live state or a
    /// checkpoint, same pictures, same steering; ties prefer the newest.  Reach it by `serial` (find / take_serial).
    template <class Token>
    ConversationCache::Match best(const std::vector<Token>& prompt, const std::vector<ConversationImageKey>& images,
                                  bool cvec, uint64_t loop_key = 0) const {
        std::lock_guard<std::mutex> lk(mu_);
        ConversationCache::Match m;
        for (size_t i = entries_.size(); i-- > 0;) {
            const Entry& e = entries_[i];
            if (e.cvec != cvec || e.loop_key != loop_key) continue;
            auto consider = [&](const ConversationCheckpoint& c, bool live) {
                const int64_t n = conversation_prefix(c, prompt, images);
                if (n > m.tokens) m = {i, n, live, e.serial};
            };
            consider(e.live, true);
            for (const auto& c : e.checkpoints) consider(c, false);
        }
        return m;
    }

    /// Reads entry `serial` back into `out` (bounded by `limits`, the identity checked).  The entry stays in the store (the budget
    /// reclaims it).  False: `out` is unchanged and the entry is gone (the store lost it, or the file did not read back).
    bool take_serial(uint64_t serial, const SessionFileIdentity& id, const SessionReadLimits& limits, SavedConversation& out,
                     std::string& error) {
        std::string key;
        {
            std::lock_guard<std::mutex> lk(mu_);
            const size_t i = index_locked(serial);
            if (i == SIZE_MAX) { error = "no such SSD entry"; return false; }
            entries_[i].used = ++tick_;
            key = key_of(serial);
        }
        const std::string tmp = store_ != nullptr ? store_->temp_path(".session") : std::string();
        bool ok = store_ != nullptr && !tmp.empty() && store_->take(owner_, key, tmp, error);
        if (ok) {
            size_t read = 0;
            ok = session_file_read(tmp, id, out, read, error, limits);
        }
        if (!tmp.empty()) {
            std::error_code ec;
            std::filesystem::remove(std::filesystem::path(tmp), ec);
        }
        if (!ok) drop_serial(serial);   // (an entry that does not read back is not tried again)
        return ok;
    }
    bool take(size_t i, const SessionFileIdentity& id, const SessionReadLimits& limits, SavedConversation& out, std::string& error) {
        uint64_t serial = 0;
        {
            std::lock_guard<std::mutex> lk(mu_);
            if (i >= entries_.size()) { error = "no such SSD entry"; return false; }
            serial = entries_[i].serial;
        }
        return take_serial(serial, id, limits, out, error);
    }

    void drop(size_t i) {
        std::string key;
        {
            std::lock_guard<std::mutex> lk(mu_);
            if (i >= entries_.size()) return;
            key = key_of(entries_[i].serial);
            entries_.erase(entries_.begin() + (std::ptrdiff_t) i);
        }
        if (store_ != nullptr) store_->drop(owner_, key);
    }
    /// Drops entry `serial`; false when it was not listed.
    bool drop_serial(uint64_t serial) {
        std::string key;
        {
            std::lock_guard<std::mutex> lk(mu_);
            const size_t i = index_locked(serial);
            if (i == SIZE_MAX) return false;
            key = key_of(serial);
            entries_.erase(entries_.begin() + (std::ptrdiff_t) i);
        }
        if (store_ != nullptr) store_->drop(owner_, key);
        return true;
    }
    /// A snapshot of the same conversation is being parked, grown past these tokens: deletes the entries whose live tokens are a
    /// prefix of `image_live` (same steering and pictures) - they would never be read again.  Returns the token counts of the deleted
    /// entries.
    std::vector<size_t> drop_superseded(const std::vector<int32_t>& ids, const std::vector<ConversationImageKey>& imgs,
                                        bool cvec, uint64_t loop_key = 0) {
        SavedConversation image_live;   // (tokens and pictures only)
        image_live.live.ids = ids;
        image_live.live.imgs = imgs;
        image_live.cvec = cvec;
#ifdef SNK_WITH_LOOP
        image_live.loop_key = loop_key;
#else
        (void) loop_key;
#endif
        std::vector<std::string> gone;
        std::vector<size_t> out;
        {
            std::lock_guard<std::mutex> lk(mu_);
            for (size_t i = entries_.size(); i-- > 0;)
                if (superseded_by(entries_[i], image_live)) {
                    out.push_back(entries_[i].live.ids.size());
                    gone.push_back(key_of(entries_[i].serial));
                    entries_.erase(entries_.begin() + (std::ptrdiff_t) i);
                }
        }
        if (store_ != nullptr) for (const auto& key : gone) store_->drop(owner_, key);
        return out;
    }
    /// Drops every entry (#879: after non-finite logits no parked conversation is kept).  Returns how many.
    size_t clear() {
        std::vector<std::string> gone;
        size_t n = 0;
        {
            std::lock_guard<std::mutex> lk(mu_);
            n = entries_.size();
            for (const Entry& e : entries_) gone.push_back(key_of(e.serial));
            entries_.clear();
        }
        if (store_ != nullptr) for (const auto& key : gone) store_->drop(owner_, key);
        return n;
    }
    /// Forgets the list; the entries stay in the store (that is the point of it) and come back at the next open.
    void close() {
        std::lock_guard<std::mutex> lk(mu_);
        entries_.clear();
        owner_.clear();
        store_ = nullptr;
    }

private:
    bool enabled_locked() const { return store_ != nullptr && store_->enabled(); }
    static std::string key_of(uint64_t serial) { return "c" + std::to_string(serial); }
    static bool serial_of(const std::string& key, uint64_t* out) {
        if (out == nullptr || key.size() < 2 || key[0] != 'c') return false;
        uint64_t v = 0;
        for (size_t i = 1; i < key.size(); ++i) {
            if (key[i] < '0' || key[i] > '9') return false;
            v = v * 10 + (uint64_t) (key[i] - '0');
        }
        *out = v;
        return true;
    }
    size_t index_locked(uint64_t serial) const {
        for (size_t i = 0; i < entries_.size(); ++i)
            if (entries_[i].serial == serial) return i;
        return SIZE_MAX;
    }
    /// `e` is a prefix (equal or shorter) of `image`'s live tokens, same steering and pictures: `image` serves every resume `e` could
    static bool same_steering(const Entry& e, const SavedConversation& image) {
#ifdef SNK_WITH_LOOP
        return e.cvec == image.cvec && e.loop_key == image.loop_key;
#else
        return e.cvec == image.cvec;
#endif
    }
    static bool superseded_by(const Entry& e, const SavedConversation& image) {
        const size_t n = e.live.ids.size();
        if (n == 0 || !same_steering(e, image) || n > image.live.ids.size() ||
            !std::equal(e.live.ids.begin(), e.live.ids.end(), image.live.ids.begin())) return false;
        for (const auto& k : e.live.imgs) {   // its pictures are the first ones of the image's
            bool found = false;
            for (const auto& m : image.live.imgs) if (m == k) { found = true; break; }
            if (!found) return false;
        }
        size_t within = 0;
        for (const auto& m : image.live.imgs) if (m.start < (int64_t) n) ++within;
        return within == e.live.imgs.size();
    }
    static ConversationCheckpoint stub(const ConversationCheckpoint& c) {
        ConversationCheckpoint s;
        s.ids = c.ids;
        s.imgs = c.imgs;
        return s;
    }
    // The entry's stub, as the store's opaque meta (`SPM3`): what matching needs, so a restart rebuilds the index without reading a
    // single session file.
    template <class T> static void put_pod(std::vector<uint8_t>& b, const T& v) {
        const size_t at = b.size();
        b.resize(at + sizeof v);
        std::memcpy(b.data() + at, &v, sizeof v);
    }
    static void put_ckpt(std::vector<uint8_t>& b, const ConversationCheckpoint& c) {
        put_pod(b, (uint64_t) c.ids.size());
        const size_t at = b.size();
        b.resize(at + c.ids.size() * sizeof(int32_t));
        if (!c.ids.empty()) std::memcpy(b.data() + at, c.ids.data(), c.ids.size() * sizeof(int32_t));
        put_pod(b, (uint64_t) c.imgs.size());
        for (const auto& k : c.imgs) { put_pod(b, k.start); put_pod(b, k.hash); }
    }
    static void encode_stub(const SavedConversation& image, uint64_t bytes, std::vector<uint8_t>& out) {
        out.clear();
        out.insert(out.end(), {'S', 'P', 'M', '3'});
        put_pod(out, (uint8_t) (image.cvec ? 1 : 0));
#ifdef SNK_WITH_LOOP
        put_pod(out, (uint64_t) image.loop_key);
#else
        put_pod(out, (uint64_t) 0);
#endif
        put_pod(out, bytes);
        put_ckpt(out, stub(image.live));
        put_pod(out, (uint64_t) image.checkpoints.size());
        for (const auto& c : image.checkpoints) put_ckpt(out, stub(c));
    }
    struct Rd {
        const std::vector<uint8_t>& b; size_t at = 0; bool bad = false;
        template <class T> T pod() {
            T v{};
            if (bad || at + sizeof v > b.size()) { bad = true; return v; }
            std::memcpy(&v, b.data() + at, sizeof v);
            at += sizeof v;
            return v;
        }
        const uint8_t* take(size_t n) {
            if (bad || at + n > b.size()) { bad = true; return nullptr; }
            const uint8_t* p = b.data() + at;
            at += n;
            return p;
        }
    };
    static bool get_ckpt(Rd& r, ConversationCheckpoint& c, uint64_t file_bytes) {
        const uint64_t n = r.pod<uint64_t>();
        if (r.bad || n > file_bytes) return false;
        c.ids.resize((size_t) n);
        if (n > 0) {
            const uint8_t* p = r.take((size_t) n * sizeof(int32_t));
            if (p == nullptr) return false;
            std::memcpy(c.ids.data(), p, (size_t) n * sizeof(int32_t));
        }
        const uint64_t m = r.pod<uint64_t>();
        if (r.bad || m > file_bytes) return false;
        for (uint64_t i = 0; i < m; ++i) {
            ConversationImageKey k;
            k.start = r.pod<int64_t>();
            k.hash = r.pod<uint64_t>();
            if (r.bad) return false;
            c.imgs.push_back(k);
        }
        return !r.bad;
    }
    static bool parse_stub(const SpillStore::Item& item, Entry& e) {
        if (!serial_of(item.key, &e.serial)) return false;
        const std::vector<uint8_t>& b = item.meta;
        if (b.size() < 4 || b[0] != 'S' || b[1] != 'P' || b[2] != 'M' || b[3] != '3') return false;
        Rd r{b};
        r.at = 4;
        e.cvec = r.pod<uint8_t>() != 0;
        e.loop_key = r.pod<uint64_t>();
        e.bytes = r.pod<uint64_t>();
        if (!get_ckpt(r, e.live, e.bytes)) return false;
        const uint64_t nc = r.pod<uint64_t>();
        if (r.bad || nc > item.tokens.size() + 1) return false;
        for (uint64_t i = 0; i < nc; ++i) {
            ConversationCheckpoint c;
            if (!get_ckpt(r, c, e.bytes)) return false;
            e.checkpoints.push_back(std::move(c));
        }
        return !r.bad;
    }

    mutable std::mutex mu_;
    SpillStore* store_ = nullptr;
    std::string owner_;
    std::vector<Entry> entries_;
    uint64_t next_serial_ = 1, tick_ = 0;
};

/// The best prefix a parked image gives `prompt`, by the RAM cache's rule (its live state or a checkpoint, same pictures, same
/// steering): for the images the background writer still holds in RAM.  {tokens, live}; tokens 0 = none.
template <class Token>
std::pair<int64_t, bool> conversation_image_prefix(const SavedConversation& s, const std::vector<Token>& prompt,
                                                   const std::vector<ConversationImageKey>& images, bool cvec,
                                                   uint64_t loop_key = 0) {
    std::pair<int64_t, bool> m{0, false};
#ifdef SNK_WITH_LOOP
    if (s.cvec != cvec || s.loop_key != loop_key) return m;
#else
    (void) loop_key;
    if (s.cvec != cvec) return m;
#endif
    const int64_t l = conversation_prefix(s.live, prompt, images);
    if (l > m.first) m = {l, true};
    for (const auto& c : s.checkpoints) {
        const int64_t n = conversation_prefix(c, prompt, images);
        if (n > m.first) m = {n, false};
    }
    return m;
}

/// P2 step 2c: writes parked conversations to the SSD tier on its own thread, so a request's park does not wait for the disk.
/// At most one image is written at a time and one waits behind it (push() blocks past that): what the writer holds in RAM is at
/// most two images over the RAM tier's budget, and the physical-RAM gate sees it (it is still allocated).  A written image is not
/// freed on the writer thread: it is handed back (take_done) to be freed - or reused, it is still in RAM - on the caller's
/// thread, the one that owns the cache's allocators.  `write` runs on the writer thread and returns the SSD serial (0: failed).
template <class Item>
class BackgroundWriter {
public:
    struct Done {
        Item item;
        uint64_t serial = 0;   // its SSD entry; 0: the write failed (the image is all there is)
    };
    /// `on_start`: runs first on the writer thread (the serve loop lowers its priority there: spill_detail::lower_thread_priority)
    explicit BackgroundWriter(std::function<uint64_t(const Item&)> write, std::function<void()> on_start = {})
        : write_(std::move(write)), on_start_(std::move(on_start)), th_([this] { if (on_start_) on_start_(); run(); }) {}
    BackgroundWriter(const BackgroundWriter&) = delete;
    BackgroundWriter& operator=(const BackgroundWriter&) = delete;
    /// what is queued is not written (the store keeps what was already written); a write in flight finishes first
    ~BackgroundWriter() {
        {
            std::lock_guard<std::mutex> lk(mu_);
            stop_ = true;
            queue_.clear();
        }
        cv_.notify_all();
        th_.join();
    }
    void push(Item&& it) {
        std::unique_lock<std::mutex> lk(mu_);
        cv_.wait(lk, [&] { return queue_.empty() || stop_; });
        if (stop_) return;
        queue_.push_back(std::move(it));
        cv_.notify_all();
    }
    void wait_idle() {
        std::unique_lock<std::mutex> lk(mu_);
        cv_.wait(lk, [&] { return (queue_.empty() && !busy_) || stop_; });
    }
    bool idle() const { std::lock_guard<std::mutex> lk(mu_); return queue_.empty() && !busy_; }
    /// the written ones, to free or reuse on this thread
    std::vector<Done> take_done() {
        std::lock_guard<std::mutex> lk(mu_);
        std::vector<Done> out;
        out.swap(done_);
        return out;
    }
    /// the queued ones (not the one in flight) back, unwritten - #879 clears them with the cache
    std::vector<Item> take_queued() {
        std::lock_guard<std::mutex> lk(mu_);
        std::vector<Item> out;
        for (auto& q : queue_) out.push_back(std::move(q));
        queue_.clear();
        cv_.notify_all();
        return out;
    }
    /// f(const Item&) over every image not yet handed back - queued, in flight, written - under the lock (the writer only
    /// reads an image in flight, so reading it here as well is safe)
    template <class F>
    void for_each_held(F f) const {
        std::lock_guard<std::mutex> lk(mu_);
        for (const auto& q : queue_) f(q);
        if (inflight_) f(*inflight_);
        for (const auto& d : done_) f(d.item);
    }

private:
    void run() {
        std::unique_lock<std::mutex> lk(mu_);
        for (;;) {
            cv_.wait(lk, [&] { return stop_ || !queue_.empty(); });
            if (stop_) return;
            inflight_.emplace(std::move(queue_.front()));
            queue_.pop_front();
            busy_ = true;
            cv_.notify_all();   // (a push waiting for room)
            lk.unlock();
            uint64_t serial = 0;
            try { serial = write_(*inflight_); } catch (...) { serial = 0; }
            lk.lock();
            done_.push_back(Done{std::move(*inflight_), serial});
            inflight_.reset();
            busy_ = false;
            cv_.notify_all();
        }
    }
    std::function<uint64_t(const Item&)> write_;
    std::function<void()> on_start_;
    mutable std::mutex mu_;
    std::condition_variable cv_;
    std::deque<Item> queue_;
    std::optional<Item> inflight_;
    std::vector<Done> done_;
    bool busy_ = false, stop_ = false;
    std::thread th_;   // (last: it starts once the rest exists)
};

}  // namespace selenode::kernel::core
