// 会话缓存的 SSD 层（conversation_spill.hpp）：它决定「留哪一份、哪一份最匹配」，字节与预算归 SpillStore。
// 两组用例：内存假端口（只验证缓存的决策，不碰磁盘）与真 kvstore 端口（验证去重、跨重启与丢弃）。无 GPU，无模型。
#include "kernel/core/conversation_spill.hpp"
#include "kvstore/kv_policy.h"
#include "kvstore/kv_spill_store.h"
#include "kvstore/kv_store.h"

#include <algorithm>
#include <cstdio>
#include <cstdlib>
#include <filesystem>
#include <fstream>
#include <map>
#include <random>
#include <string>
#include <vector>

using namespace selenode::kernel::core;
namespace fs = std::filesystem;

namespace {

int checks = 0, failures = 0;
void check(bool ok, const char* what) {
    ++checks;
    if (!ok) {
        ++failures;
        std::fprintf(stderr, "FAIL: %s\n", what);
    }
}

/// 内存里的端口：按 (owner, key) 存整份会话文件，meta 原样保存。重启 = 同一份对象再 open 一次。
class FakeStore : public SpillStore {
public:
    bool enabled() const override { return on; }
    int64_t capacity_bytes() const override { return cap; }
    int64_t used_bytes() const override {
        int64_t total = 0;
        for (const auto& item : rows) total += (int64_t) item.second.bytes.size();
        return total;
    }
    std::string location() const override { return "fake://kv"; }
    std::string temp_path(const char* suffix) override {
        static int seq = 0;
        const fs::path p = fs::temp_directory_path() / ("fake-spill-" + std::to_string(::rand()) + "-" + std::to_string(seq++) +
                                                         (suffix ? suffix : ""));
        return p.string();
    }
    std::string owner(uint64_t model, uint64_t config) const override {
        return "o" + std::to_string(model) + "-" + std::to_string(config);
    }
    bool put(const std::string& owner, const std::string& key, const std::string& path, std::vector<int32_t> tokens,
             std::vector<uint8_t> meta, std::string& error) override {
        std::ifstream in(path, std::ios::binary);
        if (!in) {
            error = "open " + path;
            return false;
        }
        Row row;
        row.bytes.assign((std::istreambuf_iterator<char>(in)), std::istreambuf_iterator<char>());
        row.tokens = std::move(tokens);
        row.meta = std::move(meta);
        rows[owner + "/" + key] = std::move(row);
        ++writes;
        return true;
    }
    bool take(const std::string& owner, const std::string& key, const std::string& path, std::string& error) override {
        const auto it = rows.find(owner + "/" + key);
        if (it == rows.end()) {
            error = "no such entry";
            return false;
        }
        std::ofstream out(path, std::ios::binary);
        if (!out) {
            error = "create " + path;
            return false;
        }
        out.write((const char*) it->second.bytes.data(), (std::streamsize) it->second.bytes.size());
        out.close();
        return true;
    }
    bool drop(const std::string& owner, const std::string& key) override {
        rows.erase(owner + "/" + key);
        return true;
    }
    bool list(const std::string& owner, std::vector<Item>* out) override {
        out->clear();
        for (const auto& item : rows) {
            if (item.first.compare(0, owner.size() + 1, owner + "/") != 0) continue;
            Item i;
            i.key = item.first.substr(owner.size() + 1);
            i.tokens = item.second.tokens;
            i.meta = item.second.meta;
            i.bytes = (int64_t) item.second.bytes.size();
            out->push_back(std::move(i));
        }
        std::sort(out->begin(), out->end(), [](const Item& a, const Item& b) { return a.key < b.key; });
        return true;
    }

    struct Row {
        std::vector<uint8_t> bytes;
        std::vector<int32_t> tokens;
        std::vector<uint8_t> meta;
    };
    std::map<std::string, Row> rows;
    bool on = true;
    int64_t cap = int64_t(64) << 20;
    int writes = 0;
};

SavedConversation image(std::vector<int32_t> ids, uint8_t fill) {
    SavedConversation s;
    s.live.ids = std::move(ids);
    s.live.gdn.assign(1 << 20, fill);   // (1 MiB 的运行状态：文件大小随 fill 变化)
    s.cvec = true;
    return s;
}

}  // namespace

int main() {
    const SessionFileIdentity A{0xa1, 5}, B{0xb2, 5}, A2{0xa1, 6};

    // ---------------------------------------------------------------- A. 缓存自己的决策（内存端口）
    {
        FakeStore fake;
        ConversationSpill s;
        std::string e;
        size_t adopted = 77;
        check(s.open(&fake, A, e, &adopted) && s.enabled() && adopted == 0, "open: an empty tier is enabled");
        check(s.persistent(), "open: entries live in the store, so they survive a restart");

        check(s.put(image({1, 2, 3, 4}, 7), A, e), "put: first entry");
        uint64_t second = 0;
        check(s.put(image({10, 11}, 8), A, e, &second) && s.size() == 2, "put: second entry");

        auto m = s.best(std::vector<int32_t>{1, 2, 3, 4, 9}, {}, true);
        check(m.tokens == 4 && m.live, "best: longest token prefix, live state");
        check(s.best(std::vector<int32_t>{1, 2, 3, 4, 0}, {}, true).tokens == 4, "best: a longer prompt still takes the whole entry");
        check(s.best(std::vector<int32_t>{1, 2, 3, 4}, {}, false).tokens == 0, "best: another steering never matches");

        SavedConversation back;
        check(s.take_serial(m.serial, A, {}, back, e) && back.live.ids == std::vector<int32_t>({1, 2, 3, 4}) &&
                  back.live.gdn == std::vector<uint8_t>(1 << 20, 7),
              "take: byte for byte");
        check(s.size() == 2 && s.find(m.serial), "take: the entry stays in the store");

        check(s.put(image({1, 2, 3, 4, 5, 6}, 9), A, e) && s.size() == 2 && !s.find(m.serial),
              "supersede: a grown conversation replaces its prefix");
        check(s.best(std::vector<int32_t>{10, 11, 0}, {}, true).tokens == 2, "supersede: an entry that is no prefix stays");
        check(s.best(std::vector<int32_t>{1, 2, 3, 4, 5, 6, 0}, {}, true).tokens == 6, "supersede: the grown one serves the resume");

        check(s.drop_superseded({1, 2}, {}, true).empty(), "drop_superseded: a shorter image removes nothing");
        check(s.drop_superseded({1, 2, 3, 4, 5, 6, 7}, {}, false).empty(), "drop_superseded: another steering removes nothing");
        const auto gone = s.drop_superseded({1, 2, 3, 4, 5, 6, 7, 8}, {}, true);
        check(gone == std::vector<size_t>({6}) && s.size() == 1, "drop_superseded: the prefix goes, the bytes with it");

        // 重启：同一身份再开一次，桩从 store 的 meta 读回来
        ConversationSpill again;
        size_t ad = 0;
        check(again.open(&fake, A, e, &ad) && ad == 1 && again.size() == 1, "restart: the entry is adopted from the store");
        check(again.best(std::vector<int32_t>{10, 11, 0}, {}, true).tokens == 2, "restart: it still matches");
        SavedConversation again_back;
        check(again.take_serial(again.best(std::vector<int32_t>{10, 11, 0}, {}, true).serial, A, {}, again_back, e) &&
                  again_back.live.gdn == std::vector<uint8_t>(1 << 20, 8),
              "restart: its bytes are intact");

        // 另一份配置（config 指纹不同）认不到这些条目
        ConversationSpill other;
        size_t ad2 = 99;
        check(other.open(&fake, A2, e, &ad2) && ad2 == 0 && other.size() == 0, "identity: another configuration adopts nothing");
        std::string e3;
        check(!other.put(image({1, 2}, 3), A, e3), "identity: the tier refuses another identity's write");

        // clear：条目与字节一起走
        const size_t n = again.clear();
        check(n == 1 && again.size() == 0 && fake.rows.empty(), "clear: the tier's entries go with their bytes");

        // 关闭 SSD 层：端口关掉就不开张
        FakeStore off;
        off.on = false;
        ConversationSpill no;
        std::string e4;
        check(!no.open(&off, A, e4) && !no.enabled() && !no.put(image({1}, 1), A, e4), "off: no ssd tier, no writes");
    }

    // ---------------------------------------------------------------- B. 真端口：块仓库的去重、持久化与丢弃
    {
        const fs::path dir = fs::temp_directory_path() / ("strata-kv-spill-" + std::to_string(std::random_device{}()));
        fs::remove_all(dir);
        selenode::kvstore::Policy policy = selenode::kvstore::current_policy();
        policy.ssd_dir = dir.string();
        policy.ssd_mib = 64;
        policy.block_mib = 1;
        selenode::kvstore::set_policy(policy);
        selenode::kvstore::store().initialize();

        selenode::kvstore::SpillStorage port;
        check(port.enabled(), "kv: the tier is on");

        ConversationSpill s;
        std::string e;
        check(s.open(&port, A, e) && s.enabled(), "kv: open over the repository");
        check(s.put(image({1, 2, 3, 4}, 7), A, e), "kv: first write");
        const int64_t after_first = selenode::kvstore::store().disk_used();
        check(after_first > 0, "kv: blocks reached the repository");

        // 同一份会话再写一次：块全命中，仓库字节不涨（只有旧 manifest 换成新的）
        check(s.put(image({1, 2, 3, 4}, 7), A, e) && s.size() == 1, "kv: the same conversation replaces itself");
        const int64_t after_second = selenode::kvstore::store().disk_used();
        check(after_second == after_first, "dedup: rewriting the same bytes costs no disk");

        // 长一点：只有尾部变化，仓库增量远小于整份
        check(s.put(image({1, 2, 3, 4, 5, 6}, 7), A, e) && s.size() == 1, "kv: a grown conversation");
        const int64_t grown = selenode::kvstore::store().disk_used();
        check(grown >= after_first && grown - after_first < (int64_t(1) << 20) / 2,
              "dedup: appending a short tail writes about the tail");

        // 重启：清索引 + 重新 initialize，manifest 把条目带回来
        selenode::kvstore::store().clear();
        selenode::kvstore::store().initialize();
        ConversationSpill again;
        size_t ad = 0;
        check(again.open(&port, A, e, &ad) && ad == 1 && again.size() == 1, "restart: adopted from the manifest");
        SavedConversation back;
        const auto m = again.best(std::vector<int32_t>{1, 2, 3, 4, 5, 6, 9}, {}, true);
        check(m.tokens == 6, "restart: the stub still matches");
        check(again.take_serial(m.serial, A, {}, back, e) && back.live.ids == std::vector<int32_t>({1, 2, 3, 4, 5, 6}) &&
                  back.live.gdn == std::vector<uint8_t>(1 << 20, 7),
              "restart: the session file reads back byte for byte");

        // 别的身份：同一仓库，互不可见
        ConversationSpill other;
        size_t ad2 = 0;
        check(other.open(&port, A2, e, &ad2) && ad2 == 0, "identity: another configuration sees nothing");

        // 丢弃：条目与它独占的块一起消失
        check(again.clear() == 1, "kv: clear drops the entry");
        selenode::kvstore::store().clear();
        selenode::kvstore::store().initialize();
        check(selenode::kvstore::store().disk_used() == 0, "kv: nothing is left on the disk");

        fs::remove_all(dir);
    }

    std::fprintf(stderr, "conversation_spill_check: %d 项，失败 %d 项\n", checks, failures);
    return failures == 0 ? 0 : 1;
}
