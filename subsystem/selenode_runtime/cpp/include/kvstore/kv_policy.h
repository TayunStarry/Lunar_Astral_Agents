// KV 快照策略：预算、水位、捕获门槛与清理 TTL。
//
// 一份策略全局生效（不分模型）：模型之间的差异只由 KvCapability 表达，预算与阈值
// 不再按模型各写一套 —— 现状是「每模型 kv_prefix_cache_mb + 每模型快照目录预算 +
// 引擎会话缓存预算」三套口径，谁也回答不了这台机器一共能用多少 KV。
#pragma once

#include <cstdint>
#include <string>
#include <vector>

namespace selenode::kvstore {

struct Policy {
    // 三级预算（MiB）。
    int64_t ram_mib = 4096;
    int64_t vram_mib = 0;   // 0：只保留现场 seq，不额外占显存
    int64_t ssd_mib = 8192;
    // 块仓库目录；空表示由宿主配置注入。
    std::string ssd_dir;
    int64_t block_mib = 4;
    // 捕获门槛：低于这个 token 数的上下文不值得快照。
    int64_t min_capture_tokens = 64;
    // 价值模型的时间衰减（秒）。
    int64_t hit_decay_seconds = 900;
    // 层压与强制驱逐水位（占预算比例）。
    double watermark_high = 0.80;
    double watermark_hard = 0.95;
    // 人格快照固定在 RAM 层。
    bool persona_pin = true;
    // 跨调用保留的智能体名单（宿主按调用频次维护）。
    std::vector<std::string> hot_agents;
    // 清理 TTL（秒），按保留档位 2 / 1 / 0。
    int64_t ttl_priority2_s = 604800;
    int64_t ttl_priority1_s = 172800;
    int64_t ttl_priority0_s = 21600;
};

// 解析宿主下发的策略 JSON；失败时不改动 out，并写 error。
bool parse_policy(const char* json, Policy* out, std::string* error);

// 当前生效的策略（进程内唯一，副本返回）。未下发时用上面的默认值。
Policy current_policy();
void set_policy(Policy policy);

// 当前策略的 JSON 形态（统计接口回显，便于确认宿主下发成功）。
std::string policy_json();

} // namespace selenode::kvstore
