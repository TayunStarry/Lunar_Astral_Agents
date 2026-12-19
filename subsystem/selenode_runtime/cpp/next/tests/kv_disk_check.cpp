// kv_disk_check：SSD 层的独立验收（不需要模型）。
//
// 覆盖的是块仓库最容易出错、又最难在真机上观察的几条：
//   1. 切块 → 还原，字节完全一致；
//   2. 同内容再存一次，写盘字节为 0（去重命中）；
//   3. 尾部变化只写尾部块（写放大与"变了多少"成正比）；
//   4. manifest 落盘后重新 initialize()，条目与 token 序列原样回来（冷启动命中）；
//   5. 超预算时按「优先级 → LRU」淘汰，条目的 manifest 与无人引用的块一起消失；
//   6. 被两个条目共享的块，淘汰其中一个不会删块；
//   7. 没有 manifest 引用的孤儿块会在 initialize() 时被清掉。

#include "kvstore/kv_disk.h"
#include "kvstore/kv_policy.h"
#include "kvstore/kv_stats.h"
#include "kvstore/kv_store.h"

#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <chrono>
#include <filesystem>
#include <string>
#include <system_error>
#include <vector>

namespace fs = std::filesystem;

namespace {

int g_failures = 0;

void expect(bool ok, const char* what) {
    if (!ok) {
        std::fprintf(stderr, "FAIL %s\n", what);
        ++g_failures;
    }
}

std::string write_temp(const std::string& name, const std::string& bytes) {
    const fs::path path = fs::u8path(selenode::kvstore::disk::temp_path(name.c_str()));
    std::FILE* file = std::fopen(path.u8string().c_str(), "wb");
    if (file == nullptr) return std::string();
    std::fwrite(bytes.data(), 1, bytes.size(), file);
    std::fclose(file);
    return path.u8string();
}

std::string read_all(const fs::path& path) {
    std::string out;
    std::FILE* file = std::fopen(path.u8string().c_str(), "rb");
    if (file == nullptr) return out;
    char buffer[65536];
    size_t got = 0;
    while ((got = std::fread(buffer, 1, sizeof buffer, file)) > 0) {
        out.append(buffer, got);
    }
    std::fclose(file);
    return out;
}

std::string payload(size_t bytes, uint32_t seed) {
    std::string out;
    out.resize(bytes);
    uint32_t x = seed * 2654435761u + 1;
    for (size_t i = 0; i < bytes; ++i) {
        x = x * 1664525u + 1013904223u;
        out[i] = static_cast<char>(x >> 24);
    }
    return out;
}

size_t count_block_files() {
    size_t count = 0;
    std::error_code ec;
    const fs::path root = fs::u8path(selenode::kvstore::disk::blocks_dir());
    if (!fs::is_directory(root, ec)) return 0;
    for (const auto& shard : fs::directory_iterator(root, ec)) {
        if (ec) break;
        if (!shard.is_directory(ec)) continue;
        for (const auto& item : fs::directory_iterator(shard.path(), ec)) {
            if (ec) break;
            if (item.is_regular_file(ec)) ++count;
        }
    }
    return count;
}

size_t count_manifests() {
    size_t count = 0;
    std::error_code ec;
    const fs::path root = fs::u8path(selenode::kvstore::disk::entries_dir());
    if (!fs::is_directory(root, ec)) return 0;
    for (const auto& item : fs::directory_iterator(root, ec)) {
        if (ec) break;
        if (item.is_regular_file(ec) && item.path().extension() == ".man") ++count;
    }
    return count;
}

} // namespace

int main(int argc, char** argv) {
    const fs::path root = argc > 1 ? fs::u8path(argv[1])
                                   : fs::temp_directory_path() / "selenode-kv-disk-check";
    std::error_code ec;
    fs::remove_all(root, ec);
    fs::create_directories(root, ec);

    selenode::kvstore::Policy policy;
    policy.ssd_dir = root.u8string();
    policy.ssd_mib = 64;
    policy.block_mib = 1;   // 1 MiB 一块，小样本也能切出多块
    selenode::kvstore::set_policy(policy);
    selenode::kvstore::disk::configure(policy.ssd_dir, policy.block_mib << 20);
    selenode::kvstore::stats().reset();
    selenode::kvstore::store().clear();
    selenode::kvstore::store().initialize();

    // 1. 切块与还原一致。
    const std::string body = payload(3 * 1024 * 1024 + 777, 7);
    const std::string path = write_temp(".a", body);
    std::vector<selenode::kvstore::BlockRef> blocks;
    int64_t written = 0;
    std::string error;
    bool ok = selenode::kvstore::disk::chunk(path, &blocks, &written, &error);
    expect(ok, "切块成功");
    expect(blocks.size() == 4, "3MiB+777 应切成 4 块");
    expect(written == static_cast<int64_t>(body.size()), "首次写入字节等于文件大小");
    const std::string restored = selenode::kvstore::disk::temp_path(".b");
    expect(selenode::kvstore::disk::materialize(blocks, restored, &error), "还原成功");
    expect(read_all(fs::u8path(restored)) == body, "还原字节一致");
    std::remove(restored.c_str());

    // 2. 同内容再切一次：去重，写盘 0 字节。
    int64_t written2 = 0;
    std::vector<selenode::kvstore::BlockRef> again;
    expect(selenode::kvstore::disk::chunk(path, &again, &written2, &error), "重复切块成功");
    expect(written2 == 0, "同内容不应重复写盘");
    expect(again.size() == blocks.size(), "重复切块块数一致");

    // 3. 尾部变化：只有最后一块是新的。
    const std::string grown = body + payload(1024, 9);
    const std::string path2 = write_temp(".c", grown);
    std::vector<selenode::kvstore::BlockRef> grown_blocks;
    int64_t written3 = 0;
    expect(selenode::kvstore::disk::chunk(path2, &grown_blocks, &written3, &error), "追加切块成功");
    expect(written3 == 1024 + 777, "只写变化的尾块");

    // 4. 条目落库 → 重启（clear + initialize）后原样回来。
    selenode::kvstore::Entry entry;
    entry.tokens = {1, 2, 3, 4, 5};
    entry.blocks = grown_blocks;
    entry.media_hash = 0x1234;
    expect(selenode::kvstore::store().put("fp-a", "agent-a", entry, 2), "SSD 条目入仓");
    expect(selenode::kvstore::store().disk_entries("fp-a") == 1, "SSD 份数计为 1");
    selenode::kvstore::store().clear();
    expect(selenode::kvstore::store().disk_entries("fp-a") == 0, "clear 后内存索引为空");
    selenode::kvstore::store().initialize();
    expect(selenode::kvstore::store().disk_entries("fp-a") == 1, "重启后条目由 manifest 重建");
    selenode::kvstore::Entry taken;
    expect(selenode::kvstore::store().take("fp-a", "agent-a", &taken), "重启后可按 key 取回");
    expect(taken.tokens == entry.tokens, "token 序列一致");
    expect(taken.media_hash == entry.media_hash, "媒体指纹一致");
    expect(taken.blocks.size() == grown_blocks.size(), "块清单一致");
    selenode::kvstore::store().put("fp-a", "agent-a", std::move(taken), 2);

    // 5. 共享块：同文件的另一份快照（另一个 agent）不重复占盘。
    const size_t blocks_before = count_block_files();
    selenode::kvstore::Entry shared;
    shared.tokens = {1, 2, 3, 4, 5, 6};
    shared.blocks = grown_blocks;
    expect(selenode::kvstore::store().put("fp-a", "agent-b", shared, 2), "共享块的第二个条目入仓");
    expect(count_block_files() == blocks_before, "共享块不新增块文件");
    // 淘汰其中一个：块仍被另一个引用，不能被删。
    selenode::kvstore::store().drop("fp-a", "agent-b");
    expect(count_block_files() == blocks_before, "删一个条目不应删被共享的块");
    expect(count_manifests() == 1, "删条目同时删它的 manifest");

    // 6. 超预算淘汰：把预算压到 1 MiB，低优先级的先走。
    selenode::kvstore::Entry big;
    big.tokens = {9};
    big.blocks = grown_blocks;
    expect(selenode::kvstore::store().put("fp-a", "agent-c", big, 0), "低优先级条目入仓");
    policy.ssd_mib = 1;
    policy.block_mib = 1;
    selenode::kvstore::set_policy(policy);
    selenode::kvstore::store().initialize();
    expect(selenode::kvstore::store().disk_entries("fp-a") <= 1, "预算收紧后回收到 1 份以内");
    expect(count_manifests() <= 1, "被淘汰的条目不留 manifest");

    // 7. 孤儿块：手写一个没有 manifest 引用的块文件，静置过宽限期后 initialize 应清掉它。
    //    （清扫对 2 分钟内的新块留手：别的进程可能刚切完块、清单还没提交。）
    {
        const fs::path orphan_dir = fs::u8path(selenode::kvstore::disk::blocks_dir()) / "ff";
        fs::create_directories(orphan_dir, ec);
        const std::string orphan = (orphan_dir / "ffffffffffffffffffffffffffffffff").u8string();
        std::FILE* file = std::fopen(orphan.c_str(), "wb");
        if (file != nullptr) {
            std::fwrite("orphan", 1, 6, file);
            std::fclose(file);
        }
        // 把时间往前拨 10 分钟：模拟一份早就留在盘上、没人引用的残块。
        fs::last_write_time(fs::u8path(orphan), fs::file_time_type::clock::now() - std::chrono::minutes(10), ec);
        selenode::kvstore::store().clear();
        selenode::kvstore::store().initialize();
        expect(!fs::exists(fs::u8path(orphan), ec), "孤儿块被清掉");
        // 新写下去的块在宽限期内不该被动。
        const std::string fresh = (orphan_dir / "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee").u8string();
        std::FILE* f2 = std::fopen(fresh.c_str(), "wb");
        if (f2 != nullptr) {
            std::fwrite("fresh", 1, 5, f2);
            std::fclose(f2);
        }
        selenode::kvstore::store().initialize();
        expect(fs::exists(fs::u8path(fresh), ec), "宽限期内的新块不被抢");
        std::remove(fresh.c_str());
    }

    std::remove(path.c_str());
    std::remove(path2.c_str());
    std::fprintf(stderr, "kv_disk_check 失败 %d 项\n", g_failures);
    return g_failures == 0 ? 0 : 1;
}
