// KV 快照的全局仓库：进程内唯一的一份「谁存了什么」的账。
//
// 取代原先每个模型各持一张 KvSnapshotCache + 一张跨卸载寄存表的结构：
//   - 键是 (模型指纹, 智能体标识)，指纹变了就是另一套快照（模型文件/上下文
//     长度/KV 量化不同时字节不可混用）；
//   - 预算按层各一份、口径全局唯一：RAM 层取 policy.ram_mib，SSD 层取 policy.ssd_mib，
//     淘汰都在全库范围按「优先级 → 最近使用」选受害者，而不是各表按自己的上限各淘汰一遍；
//   - 卸载不再搬表：表就留在库里，同指纹再次装载时原样可见，寄存表因此消失。
//
// 条目只有两种形态，由 Entry 的载荷决定：
//   - RAM 层：state 里是各层 K/V 与递归状态的原始字节；
//   - SSD 层：blocks 是内容寻址块（disk 命名空间）的引用，索引随 manifest 落盘，
//     进程重启后由 manifest 重建，因此冷启动也能命中。
//
// 只保存操作性状态（KV 字节 / 块引用 / token 序列），不承载语义记忆。
#pragma once

#include "channel/text_channel.h"
#include "kvstore/kv_disk.h"

#include <cstdint>
#include <mutex>
#include <string>
#include <unordered_map>
#include <vector>

namespace selenode::kvstore {

// 一份快照。state 与 blocks 二选一：
//   - state：RAM 层字节，计入 ram_mib；
//   - blocks：SSD 层的块引用，计入 ssd_mib，字节由 disk 命名空间持有。
struct Entry {
    // 快照覆盖的完整上下文 token（上一轮请求 + 已生成 token）。
    std::vector<int32_t> tokens;
    std::vector<uint8_t> state;
    std::vector<BlockRef> blocks;
    // 媒体块指纹：带图请求的 token 序列无法区分图片内容，只有指纹一致才能复用。
    uint64_t media_hash = 0;
    // SSD 层的旁挂元数据（会话缓存的检查点桩）：仓库只存不解释，随 manifest 一起跨重启。
    std::vector<uint8_t> meta;
};

// 单份快照在对应层预算里的成本（SSD 层为块字节之和）。
int64_t entry_bytes(const Entry& entry);
int64_t entry_disk_bytes(const Entry& entry);

class Store {
public:
    static Store& instance();

    // 是否启用快照（策略 ram_mib > 0 且至少一层有预算）。
    bool enabled() const;

    // 按当前策略打开 SSD 层、读回 manifest、清掉孤儿块。ht_init 调一次；
    // 之后每次读写都会核对策略，目录或块大小变了就重新打开。
    void initialize();

    // 写入并覆盖同键；自动按载荷选层（state → RAM，blocks → SSD）。
    // 单份超过该层预算时丢弃并返回 false（SSD 层的块会被回收，不留孤儿）。
    // priority 只影响淘汰顺序：数值越小越先被淘汰。
    bool put(const std::string& owner, const std::string& key, Entry entry, int priority);

    // 命中即取出（调用方负责恢复或放回），与旧表语义一致：
    // 取出的条目不再占预算，恢复失败时应原样 put 回去。
    bool take(const std::string& owner, const std::string& key, Entry* out);

    bool has(const std::string& owner, const std::string& key) const;
    void drop(const std::string& owner, const std::string& key);

    // ---------------------------------------------------------------- 整文件条目（会话缓存的 SSD 层）
    //
    // 与上面的 state/blocks 条目共用同一份 SSD 预算、同一套淘汰与同一个 sweep，区别只在载荷的来源：
    // 这里把磁盘上一个已经写好的文件切块收进来，而不是从内存搬字节。

    // SSD 层是否可用（策略 ssd_mib > 0 且目录建得出来）。
    bool disk_enabled() const;
    int64_t disk_capacity();
    int64_t disk_used() const;
    std::string disk_location() const;

    // 把 path 的文件切块收进仓库，附上旁挂元数据；超预算或写失败时把刚写出的块回收掉。
    bool put_file(const std::string& owner, const std::string& key, const std::string& path,
                  std::vector<int32_t> tokens, std::vector<uint8_t> meta, int priority);
    // 把条目还原到 path。条目留在库里（何时删由预算决定），只刷新最近使用时间。
    bool take_file(const std::string& owner, const std::string& key, const std::string& path);
    // 该 owner 名下的全部条目（只读快照，不搬运字节），按最近使用时间从旧到新。
    bool list(const std::string& owner, std::vector<std::pair<std::string, Entry>>* out) const;

    // 该指纹当前驻留的份数与字节数（目录对账、日志用）。
    int entries(const std::string& owner) const;
    int64_t bytes(const std::string& owner) const;
    // SSD 层的份数与字节（块去重后的实际占用）。
    int disk_entries(const std::string& owner) const;
    int64_t disk_bytes(const std::string& owner) const;
    // 块目录的物理字节（含尚未回炉的孤儿）：预算按引用字节管，物理占用靠「超预算就地清扫」收敛。
    int64_t disk_physical();

    // 进程收尾：清空内存索引与块引用计数，但保留 manifest 与块文件
    // （它们跨进程有效，由 SSD 层预算回收）。
    void clear();

private:
    Store() = default;

    struct Slot {
        Entry entry;
        int priority = 0;
        uint64_t last_used = 0;
    };
    using Table = std::unordered_map<std::string, Slot>;

    void sync_disk_locked();
    void sweep_locked();
    bool put_ram_locked(const std::string& owner, const std::string& key, Entry entry, int priority);
    bool put_disk_locked(const std::string& owner, const std::string& key, Entry entry, int priority);
    void evict_ram_locked(int64_t incoming);
    void evict_disk_locked(int64_t incoming);
    void retain_blocks_locked(const std::vector<BlockRef>& blocks);
    void release_blocks_locked(const std::vector<BlockRef>& blocks);
    int64_t table_bytes_locked(const Table& table) const;
    int64_t table_disk_bytes_locked(const Table& table) const;
    void report_locked(const std::string& owner) const;

    mutable std::mutex mu_;
    std::unordered_map<std::string, Table> tables_;
    int64_t total_bytes_ = 0;
    uint64_t limit_bytes_ = 0;   // RAM 层预算，策略变更后首次操作时刷新
    int64_t total_disk_bytes_ = 0;
    uint64_t disk_limit_bytes_ = 0;
    // 块目录的物理字节：预算只算被引用的部分，物理占用要单独盯——释放路径上没登记引用的块
    // （切块完成但条目没入表、进程中途退出）不会自己消失，超过预算时按 manifest 重算活集合并回炉。
    int64_t physical_bytes_ = 0;
    int64_t sweeps_ = 0;
    std::unordered_map<std::string, int> block_refs_;
    std::string disk_dir_open_;
    int64_t disk_block_bytes_open_ = 0;
    bool disk_opened_ = false;
    uint64_t clock_ = 0;
};

inline Store& store() { return Store::instance(); }

// ---------------------------------------------------------------- 前缀匹配工具

// 最长公共前缀长度。
//
// 快照（或现场 session）覆盖的是「上一轮请求 + 已生成 token」，下一次请求通常只到
// prompt 末尾，因此不能要求快照整体是请求的前缀；公共前缀之前的 KV 都可以直接复用。
size_t common_prefix(const std::vector<int32_t>& cached, const std::vector<int32_t>& prompt);

// 媒体块指纹：同一图像/帧序列的编码结果确定，用嵌入内容做 FNV-1a 得到指纹。
// 无媒体时为 0。
uint64_t media_hash(const std::vector<channel::MediaEmbedding>& media);

// 前缀范围内的媒体块指纹：只计入 token_offset < token_limit 的媒体项。
// 快照覆盖的只是一个前缀时（后续回合追加了新图片），只比较该前缀内的媒体，
// 新追加的媒体不参与，旧快照仍可恢复续算；前缀截断到图片 token 中间时该图仍计入。
uint64_t media_hash_prefix(const std::vector<channel::MediaEmbedding>& media, size_t token_limit);

// KV cache 里前 used 个 token 占用的字节数。
//
// 缓存按 n_ctx 一次性分配，而一轮对话通常只用到几百到几千个 token；快照只搬运
// 已用部分，否则每次换标识都要整段拷贝（12B/8192 上是 1.2GB），预算也会被空行吃掉。
// per_token：一个 token 的字节数（缓存张量的 nb[2]）；total：整张缓存的字节数。
size_t used_bytes(size_t per_token, size_t total, int used);

} // namespace selenode::kvstore
