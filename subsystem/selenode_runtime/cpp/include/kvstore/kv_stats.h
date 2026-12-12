// KV 快照的观测层：一次调用里 KV 复用的结局计数 + 每个模型快照表的水位。
//
// 它只记账，不参与决策：谁存、存哪、什么时候删由 kvstore 的仓库与策略层决定
// （`cpp/kvstore/src/kv_store.cpp`）。把口径先统一，控制台的 KV 区块与 Go 侧的
// 持久目录才有一致的数字可以对齐；在此之前引擎从不回传 kv_cache，界面上的 KV 段永远是空的。
#pragma once

#include <cstdint>
#include <mutex>
#include <string>
#include <unordered_map>

namespace selenode::kvstore {

// 一次调用的四种结局 + 四种放弃原因。
//   live_hit        同一标识连续调用，现场 seq 直接续用（零拷贝）；
//   restored        从快照恢复成功（bytes 为搬运量）；
//   saved           生成结束后落表（bytes 为写入量）；
//   skip_missing    该标识没有快照；
//   skip_short      公共前缀太短，恢复不划算；
//   skip_oversize   单份快照超过预算；
//   dropped_bad     快照与当前上下文不兼容（尺寸/指纹不符）；
//   evicted         预算不足被淘汰（bytes 为释放量）。
enum class Event : uint8_t {
    live_hit,
    restored,
    saved,
    skip_missing,
    skip_short,
    skip_oversize,
    dropped_bad,
    evicted,
};

class Stats {
public:
    static Stats& instance();

    void note(Event event, int64_t bytes = 0);
    // 内存层的水位（每次存/取/淘汰后由仓库上报）。owner 用模型指纹。
    void set_resident(const std::string& owner, int entries, int64_t bytes);
    // SSD 层的水位（份数与块字节；块去重后是实际占用）。
    void set_disk(const std::string& owner, int entries, int64_t bytes);
    void clear_resident(const std::string& owner);

    // 一次调用回传的 kv_cache 对象；tier 为本次请求的保留档位。
    std::string json(int tier) const;
    // 全量水位清单（Go 侧目录启动对账用）。
    std::string inventory_json() const;

    // 进程重新初始化时清零（ht_shutdown）：原生模块常驻，静态状态不能带进下一轮。
    void reset();

private:
    struct Resident {
        int64_t entries = 0;
        int64_t bytes = 0;
    };

    Stats() = default;

    mutable std::mutex mu_;
    int64_t live_hits_ = 0;
    int64_t saved_ = 0;
    int64_t restored_ = 0;
    int64_t skip_missing_ = 0;
    int64_t skip_short_ = 0;
    int64_t skip_oversize_ = 0;
    int64_t dropped_bad_ = 0;
    int64_t evicted_ = 0;
    double saved_mb_ = 0.0;
    double restored_mb_ = 0.0;
    std::unordered_map<std::string, Resident> resident_;
    std::unordered_map<std::string, Resident> disk_;
};

inline Stats& stats() { return Stats::instance(); }

} // namespace selenode::kvstore
