#include "kvstore/kv_disk.h"

#include <algorithm>
#include <array>
#include <atomic>
#include <chrono>
#include <cstdio>
#include <cstring>
#include <filesystem>
#include <system_error>

namespace selenode::kvstore::disk {
namespace {

constexpr uint32_t kManifestMagic = 0x4d53564bu;   // "KVSM"
// v2 在 v1 之后追加了旁挂元数据（meta）的长度与字节。没有兼容分支：v1 的清单读不出来，
// 按坏清单删除（块随后作为孤儿被 sweep 回收）——它只是可重建的操作性状态。
constexpr uint16_t kManifestVersion = 2;
constexpr size_t kShaChars = 32;                   // 128 位哈希的十六进制长度

std::string g_dir = kDefaultDir;
int64_t g_block_bytes = 4ll << 20;
std::atomic<uint64_t> g_temp_seq{0};

namespace fs = std::filesystem;

// 目录与文件名一律以 UTF-8 的 std::string 表示：C++17 走 u8path/u8string，C++20 起 char8_t 版本，
// 两种标准下行为一致（Windows 上按 UTF-8 解释，不经过本地代码页）。
fs::path to_path(const std::string& utf8) {
#if defined(__cpp_lib_char8_t)
    return fs::path(std::u8string(utf8.begin(), utf8.end()));
#else
    return fs::u8path(utf8);
#endif
}
std::string from_path(const fs::path& path) {
#if defined(__cpp_lib_char8_t)
    const std::u8string s = path.u8string();
    return std::string(s.begin(), s.end());
#else
    return path.u8string();
#endif
}

// 128 位内容哈希：两轮 FNV-1a（不同偏移），拼成 32 位十六进制。
std::string content_hash(const uint8_t* data, size_t size) {
    uint64_t a = 1469598103934665603ull;
    uint64_t b = 1099511628211ull;
    for (size_t i = 0; i < size; ++i) {
        a ^= data[i];
        a *= 1099511628211ull;
        b ^= static_cast<uint64_t>(data[i]) + i;
        b *= 1469598103934665603ull;
    }
    char hex[kShaChars + 1];
    std::snprintf(hex, sizeof hex, "%016llx%016llx", static_cast<unsigned long long>(a),
                  static_cast<unsigned long long>(b));
    return std::string(hex, kShaChars);
}

std::string hex_encode(const std::string& raw) {
    static const char* kDigits = "0123456789abcdef";
    std::string out;
    out.reserve(raw.size() * 2);
    for (unsigned char c : raw) {
        out.push_back(kDigits[c >> 4]);
        out.push_back(kDigits[c & 0x0f]);
    }
    return out;
}

bool hex_decode(const std::string& hex, std::string* out) {
    if (hex.size() % 2 != 0) return false;
    out->clear();
    out->reserve(hex.size() / 2);
    auto nibble = [](char c) -> int {
        if (c >= '0' && c <= '9') return c - '0';
        if (c >= 'a' && c <= 'f') return c - 'a' + 10;
        if (c >= 'A' && c <= 'F') return c - 'A' + 10;
        return -1;
    };
    for (size_t i = 0; i < hex.size(); i += 2) {
        const int hi = nibble(hex[i]);
        const int lo = nibble(hex[i + 1]);
        if (hi < 0 || lo < 0) return false;
        out->push_back(static_cast<char>((hi << 4) | lo));
    }
    return true;
}

// 块文件路径：按哈希前两位分片，避免单目录十万级文件。
fs::path block_path(const std::string& sha) {
    return to_path(blocks_dir()) / sha.substr(0, 2) / sha;
}

fs::path manifest_path(const std::string& owner, const std::string& key) {
    // 文件名用 owner/key 的十六进制，避免智能体标识里的 '/'、':' 之类搅乱目录。
    return to_path(entries_dir()) / (hex_encode(owner) + "-" + hex_encode(key) + ".man");
}

template <typename T>
void put_pod(std::FILE* file, const T& value) {
    std::fwrite(&value, sizeof value, 1, file);
}

template <typename T>
bool get_pod(std::FILE* file, T* value) {
    return std::fread(value, sizeof(T), 1, file) == 1;
}

} // namespace

void configure(const std::string& dir, int64_t block_bytes) {
    g_dir = dir.empty() ? kDefaultDir : dir;
    g_block_bytes = block_bytes < (64 << 10) ? (64 << 10) : block_bytes;
}

const std::string& dir() { return g_dir; }
std::string blocks_dir() { return from_path(to_path(g_dir) / "blocks"); }
std::string entries_dir() { return from_path(to_path(g_dir) / "entries"); }

bool ensure_dirs() {
    std::error_code ec;
    fs::create_directories(to_path(blocks_dir()), ec);
    if (ec) return false;
    fs::create_directories(to_path(entries_dir()), ec);
    if (ec) return false;
    fs::create_directories(to_path(g_dir) / "tmp", ec);
    return !ec;
}

std::string temp_path(const char* suffix) {
    const uint64_t seq = g_temp_seq.fetch_add(1);
    const fs::path p = to_path(g_dir) / "tmp" / ("t" + std::to_string(seq) + (suffix != nullptr ? suffix : ""));
    return from_path(p);
}

bool exists(const BlockRef& block) {
    std::error_code ec;
    return !block.sha.empty() && fs::is_regular_file(block_path(block.sha), ec);
}

bool chunk(const std::string& file, std::vector<BlockRef>* out, int64_t* written, std::string* error) {
    if (out == nullptr) return false;
    out->clear();
    if (written != nullptr) *written = 0;
    std::FILE* in = std::fopen(file.c_str(), "rb");
    if (in == nullptr) {
        if (error != nullptr) *error = "打开待切块文件失败: " + file;
        return false;
    }
    std::vector<uint8_t> buffer(static_cast<size_t>(g_block_bytes));
    for (;;) {
        const size_t got = std::fread(buffer.data(), 1, buffer.size(), in);
        if (got == 0) break;
        BlockRef block;
        block.sha = content_hash(buffer.data(), got);
        block.bytes = static_cast<int64_t>(got);
        const fs::path path = block_path(block.sha);
        std::error_code ec;
        if (!fs::is_regular_file(path, ec)) {
            fs::create_directories(path.parent_path(), ec);
            if (ec) {
                std::fclose(in);
                if (error != nullptr) *error = "创建块分片目录失败: " + from_path(path.parent_path());
                return false;
            }
            // 先写临时文件再改名：块文件要么不存在，要么内容完整。
            const std::string tmp = from_path(path) + ".part";
            std::FILE* o = std::fopen(tmp.c_str(), "wb");
            if (o == nullptr) {
                std::fclose(in);
                if (error != nullptr) *error = "写块文件失败: " + tmp;
                return false;
            }
            const size_t put = std::fwrite(buffer.data(), 1, got, o);
            std::fclose(o);
            if (put != got) {
                std::remove(tmp.c_str());
                std::fclose(in);
                if (error != nullptr) *error = "块写入不完整: " + tmp;
                return false;
            }
            fs::rename(to_path(tmp), path, ec);
            if (ec) {
                std::remove(tmp.c_str());
                std::fclose(in);
                if (error != nullptr) *error = "块发布失败: " + from_path(path);
                return false;
            }
            if (written != nullptr) *written += block.bytes;
        }
        out->push_back(std::move(block));
        if (got < buffer.size()) break;
    }
    std::fclose(in);
    return true;
}

bool materialize(const std::vector<BlockRef>& blocks, const std::string& out_path, std::string* error) {
    if (out_path.empty()) return false;
    std::error_code ec;
    fs::create_directories(to_path(out_path).parent_path(), ec);
    std::FILE* out = std::fopen(out_path.c_str(), "wb");
    if (out == nullptr) {
        if (error != nullptr) *error = "打开还原文件失败: " + out_path;
        return false;
    }
    std::vector<uint8_t> buffer;
    for (const BlockRef& block : blocks) {
        std::FILE* in = std::fopen(from_path(block_path(block.sha)).c_str(), "rb");
        if (in == nullptr) {
            std::fclose(out);
            std::remove(out_path.c_str());
            if (error != nullptr) *error = "块丢失: " + block.sha;
            return false;
        }
        buffer.resize(static_cast<size_t>(block.bytes));
        const size_t got = std::fread(buffer.data(), 1, buffer.size(), in);
        std::fclose(in);
        if (got != buffer.size() || std::fwrite(buffer.data(), 1, got, out) != got) {
            std::fclose(out);
            std::remove(out_path.c_str());
            if (error != nullptr) *error = "块内容不完整: " + block.sha;
            return false;
        }
    }
    std::fclose(out);
    return true;
}

void release(const BlockRef& block) {
    if (block.sha.empty()) return;
    std::error_code ec;
    fs::remove(block_path(block.sha), ec);
}

bool write_manifest(const Manifest& manifest) {
    if (manifest.owner.empty() || manifest.key.empty()) return false;
    if (!ensure_dirs()) return false;
    const fs::path path = manifest_path(manifest.owner, manifest.key);
    const std::string tmp = from_path(path) + ".part";
    std::FILE* file = std::fopen(tmp.c_str(), "wb");
    if (file == nullptr) return false;

    const uint32_t magic = kManifestMagic;
    const uint16_t version = kManifestVersion;
    const uint16_t flags = 0;
    const uint32_t owner_len = static_cast<uint32_t>(manifest.owner.size());
    const uint32_t key_len = static_cast<uint32_t>(manifest.key.size());
    const int32_t priority = manifest.priority;
    const int64_t block_count = static_cast<int64_t>(manifest.blocks.size());
    const int64_t token_count = static_cast<int64_t>(manifest.tokens.size());
    put_pod(file, magic);
    put_pod(file, version);
    put_pod(file, flags);
    put_pod(file, owner_len);
    std::fwrite(manifest.owner.data(), 1, owner_len, file);
    put_pod(file, key_len);
    std::fwrite(manifest.key.data(), 1, key_len, file);
    put_pod(file, manifest.media_hash);
    put_pod(file, priority);
    put_pod(file, block_count);
    for (const BlockRef& block : manifest.blocks) {
        char sha[kShaChars + 1] = {0};
        std::memcpy(sha, block.sha.data(), std::min(block.sha.size(), kShaChars));
        std::fwrite(sha, 1, kShaChars, file);
        put_pod(file, block.bytes);
    }
    put_pod(file, token_count);
    if (token_count > 0) {
        std::fwrite(manifest.tokens.data(), sizeof(int32_t), static_cast<size_t>(token_count), file);
    }
    const int64_t meta_len = static_cast<int64_t>(manifest.meta.size());
    put_pod(file, meta_len);
    if (meta_len > 0) {
        std::fwrite(manifest.meta.data(), 1, static_cast<size_t>(meta_len), file);
    }
    const bool ok = std::fflush(file) == 0;
    std::fclose(file);
    if (!ok) {
        std::remove(tmp.c_str());
        return false;
    }
    std::error_code ec;
    fs::rename(to_path(tmp), path, ec);
    if (ec) {
        std::remove(tmp.c_str());
        return false;
    }
    return true;
}

void remove_manifest(const std::string& owner, const std::string& key) {
    if (owner.empty() || key.empty()) return;
    std::error_code ec;
    fs::remove(manifest_path(owner, key), ec);
}

bool load_manifests(std::vector<Manifest>* out) {
    if (out == nullptr) return false;
    out->clear();
    std::error_code ec;
    const fs::path root = to_path(entries_dir());
    if (!fs::is_directory(root, ec)) return true;
    for (const auto& item : fs::directory_iterator(root, ec)) {
        if (ec) break;
        if (!item.is_regular_file(ec) || item.path().extension() != ".man") continue;
        std::FILE* file = std::fopen(from_path(item.path()).c_str(), "rb");
        if (file == nullptr) continue;
        Manifest m;
        uint32_t magic = 0;
        uint16_t version = 0;
        uint16_t flags = 0;
        uint32_t owner_len = 0;
        uint32_t key_len = 0;
        bool ok = get_pod(file, &magic) && magic == kManifestMagic && get_pod(file, &version) &&
                  version == kManifestVersion && get_pod(file, &flags) && get_pod(file, &owner_len) &&
                  owner_len <= 256;
        if (ok) {
            m.owner.resize(owner_len);
            ok = std::fread(m.owner.data(), 1, owner_len, file) == owner_len && get_pod(file, &key_len) &&
                 key_len <= 512;
        }
        if (ok) {
            m.key.resize(key_len);
            ok = std::fread(m.key.data(), 1, key_len, file) == key_len;
        }
        int32_t priority = 0;
        int64_t block_count = 0;
        int64_t token_count = 0;
        ok = ok && get_pod(file, &m.media_hash) && get_pod(file, &priority) && get_pod(file, &block_count) &&
             block_count >= 0 && block_count <= (1 << 20);
        if (ok) {
            m.blocks.reserve(static_cast<size_t>(block_count));
            for (int64_t i = 0; i < block_count && ok; ++i) {
                char sha[kShaChars + 1] = {0};
                int64_t bytes = 0;
                ok = std::fread(sha, 1, kShaChars, file) == kShaChars && get_pod(file, &bytes) && bytes >= 0;
                if (ok) {
                    BlockRef block;
                    block.sha.assign(sha, kShaChars);
                    block.bytes = bytes;
                    m.blocks.push_back(std::move(block));
                }
            }
        }
        ok = ok && get_pod(file, &token_count) && token_count >= 0 && token_count <= (1 << 24);
        if (ok && token_count > 0) {
            m.tokens.resize(static_cast<size_t>(token_count));
            ok = std::fread(m.tokens.data(), sizeof(int32_t), static_cast<size_t>(token_count), file) ==
                 static_cast<size_t>(token_count);
        }
        int64_t meta_len = 0;
        ok = ok && get_pod(file, &meta_len) && meta_len >= 0 && meta_len <= (256 << 20);
        if (ok && meta_len > 0) {
            m.meta.resize(static_cast<size_t>(meta_len));
            ok = std::fread(m.meta.data(), 1, static_cast<size_t>(meta_len), file) == static_cast<size_t>(meta_len);
        }
        std::fclose(file);
        if (ok) {
            m.priority = priority;
            out->push_back(std::move(m));
        } else {
            // 坏清单直接删：它指向的块会在 sweep 里变成孤儿被回收。
            std::error_code ignored;
            fs::remove(item.path(), ignored);
        }
    }
    return true;
}

int64_t sweep_orphans(const std::unordered_set<std::string>& live_shas) {
    int64_t freed = 0;
    std::error_code ec;
    // 只回收「静置了一会儿」的残块：切块已落盘、清单还没提交之间有一个窗口，别的进程（常驻的宿主或另一个
    // 引擎实例）可能正好站在窗口里；刚写下去的字节留给下一轮清扫，不在这里抢。
    constexpr std::chrono::seconds kGrace(120);
    auto settled = [kGrace](const fs::directory_entry& item) {
        std::error_code terr;
        const auto mtime = item.last_write_time(terr);
        if (terr) return true;   // 拿不到时间就当它已经静置，别让一块坏掉的文件永远留着
        return fs::file_time_type::clock::now() - mtime >= kGrace;
    };
    const fs::path root = to_path(blocks_dir());
    if (fs::is_directory(root, ec)) {
        for (const auto& shard : fs::directory_iterator(root, ec)) {
            if (ec) break;
            if (!shard.is_directory(ec)) continue;
            for (const auto& item : fs::directory_iterator(shard.path(), ec)) {
                if (ec) break;
                if (!item.is_regular_file(ec)) continue;
                const std::string name = from_path(item.path().filename());
                if (!settled(item)) continue;
                if (name.size() >= 5 && name.compare(name.size() - 5, 5, ".part") == 0) {
                    std::error_code ignored;
                    const auto size = item.file_size(ignored);
                    fs::remove(item.path(), ignored);
                    if (!ignored) freed += static_cast<int64_t>(size);
                    continue;
                }
                if (live_shas.count(name) == 0) {
                    std::error_code err2;
                    const auto size = item.file_size(err2);
                    std::error_code ignored;
                    fs::remove(item.path(), ignored);
                    if (!ignored) freed += static_cast<int64_t>(err2 ? 0 : size);
                }
            }
        }
    }
    const fs::path tmp = to_path(g_dir) / "tmp";
    if (fs::is_directory(tmp, ec)) {
        for (const auto& item : fs::directory_iterator(tmp, ec)) {
            if (ec) break;
            std::error_code ignored;
            fs::remove(item.path(), ignored);
        }
    }
    return freed;
}

int64_t physical_bytes() {
    int64_t total = 0;
    std::error_code ec;
    const fs::path root = to_path(blocks_dir());
    if (!fs::is_directory(root, ec)) return 0;
    for (const auto& shard : fs::directory_iterator(root, ec)) {
        if (ec) break;
        if (!shard.is_directory(ec)) continue;
        for (const auto& item : fs::directory_iterator(shard.path(), ec)) {
            if (ec) break;
            if (!item.is_regular_file(ec)) continue;
            std::error_code size_ec;
            const auto size = item.file_size(size_ec);
            if (!size_ec) total += static_cast<int64_t>(size);
        }
    }
    return total;
}

} // namespace selenode::kvstore::disk
