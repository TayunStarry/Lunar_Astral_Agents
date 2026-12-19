// KV 快照的 SSD 层：内容寻址块仓库 + 每份快照一份 manifest。
//
// 设计取舍：
//   - 块按内容哈希命名（CAS），同一份会话的相邻两轮只有尾部不同，前缀块自动复用，
//     写盘量因此只与"真正变了的部分"成正比，而不是每轮重写整份会话；
//   - 一份快照的块清单写在 manifest 里，manifest 用「临时文件 + rename」原子发布：
//     块先落地、清单后提交，崩在中间只会留下没有清单引用的孤儿块（启动时清掉），
//     绝不会出现"半截会话被当成有效快照"；
//   - 目录本身就是索引：启动时扫一遍 manifest 就能重建全部条目与块引用计数，
//     不需要独立索引库，也不需要 SQL 参与存删决策。
#pragma once

#include <cstdint>
#include <string>
#include <unordered_set>
#include <vector>

namespace selenode::kvstore {

// 一段块的引用：sha 是 32 位十六进制的内容哈希。
struct BlockRef {
    std::string sha;
    int64_t bytes = 0;
};

namespace disk {

// 目录参数：dir 为空时用 kDefaultDir；block_bytes 至少 64 KiB。
constexpr const char* kDefaultDir = "local_data/database/kv";

// manifest 里的一份快照（与 Store 的条目一一对应）。
struct Manifest {
    std::string owner;      // 模型指纹
    std::string key;        // 智能体标识 / 会话序列
    std::vector<int32_t> tokens;
    std::vector<BlockRef> blocks;
    uint64_t media_hash = 0;
    int priority = 0;
    // 旁挂元数据：仓库不懂它，只负责原样存取。会话缓存把「检查点桩 + 转向/图片」放这里，
    // 于是重启后不必读任何会话文件就能重建索引；普通 KV 快照为空。
    std::vector<uint8_t> meta;
};

void configure(const std::string& dir, int64_t block_bytes);
const std::string& dir();
std::string blocks_dir();
std::string entries_dir();
// 目录结构不存在时按需创建；返回 false 表示建不出来（调用方应关闭 SSD 层）。
bool ensure_dirs();

// 唯一临时文件路径（放在临时目录下，调用方负责删除）。
std::string temp_path(const char* suffix);

// 把文件切成块写进 CAS。out 为块清单；written 返回实际写盘字节（去重命中的块不写）。
bool chunk(const std::string& file, std::vector<BlockRef>* out, int64_t* written, std::string* error);
// 把块清单还原成一个文件（顺序拼回原始字节）。
bool materialize(const std::vector<BlockRef>& blocks, const std::string& out_path, std::string* error);
// 删除一个块文件（调用方保证没有别的条目引用它）。
void release(const BlockRef& block);
bool exists(const BlockRef& block);

// manifest 的发布与删除；写失败返回 false（条目就不该进索引）。
bool write_manifest(const Manifest& manifest);
void remove_manifest(const std::string& owner, const std::string& key);
// 启动时读取全部 manifest（读不出来的文件直接删掉：宁可丢快照，不留坏索引）。
bool load_manifests(std::vector<Manifest>* out);
// 清掉没有被任何 manifest 引用的块文件与残留临时文件，返回删掉的字节数。
int64_t sweep_orphans(const std::unordered_set<std::string>& live_shas);
// 块目录当前的物理字节（含孤儿）：只用于对账与「超预算就地回炉」的触发。
int64_t physical_bytes();

} // namespace disk
} // namespace selenode::kvstore
