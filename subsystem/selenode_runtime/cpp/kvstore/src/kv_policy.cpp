#include "kvstore/kv_policy.h"

#include "nlohmann/json.hpp"

#include <mutex>

namespace selenode::kvstore {
namespace {

std::mutex g_policy_mu;
Policy g_policy;

int64_t read_mib(const nlohmann::json& in, const char* key, int64_t fallback) {
    const auto it = in.find(key);
    if (it == in.end() || !it->is_number()) return fallback;
    const int64_t value = it->get<int64_t>();
    return value >= 0 ? value : fallback;
}

} // namespace

bool parse_policy(const char* json, Policy* out, std::string* error) {
    if (out == nullptr) return false;
    if (json == nullptr || *json == '\0') {
        if (error != nullptr) *error = "策略为空";
        return false;
    }
    nlohmann::json in;
    try {
        in = nlohmann::json::parse(json);
    } catch (const std::exception& e) {
        if (error != nullptr) *error = std::string("策略不是合法 JSON: ") + e.what();
        return false;
    }
    if (!in.is_object()) {
        if (error != nullptr) *error = "策略必须是对象";
        return false;
    }
    Policy next = current_policy();
    next.ram_mib = read_mib(in, "ram_mib", next.ram_mib);
    next.vram_mib = read_mib(in, "vram_mib", next.vram_mib);
    next.ssd_mib = read_mib(in, "ssd_mib", next.ssd_mib);
    next.block_mib = read_mib(in, "block_mib", next.block_mib);
    next.min_capture_tokens = read_mib(in, "min_capture_tokens", next.min_capture_tokens);
    next.hit_decay_seconds = read_mib(in, "hit_decay_seconds", next.hit_decay_seconds);
    next.ttl_priority2_s = read_mib(in, "ttl_priority2_s", next.ttl_priority2_s);
    next.ttl_priority1_s = read_mib(in, "ttl_priority1_s", next.ttl_priority1_s);
    next.ttl_priority0_s = read_mib(in, "ttl_priority0_s", next.ttl_priority0_s);
    if (const auto it = in.find("ssd_dir"); it != in.end() && it->is_string()) {
        next.ssd_dir = it->get<std::string>();
    }
    if (const auto it = in.find("watermark_high"); it != in.end() && it->is_number()) {
        next.watermark_high = it->get<double>();
    }
    if (const auto it = in.find("watermark_hard"); it != in.end() && it->is_number()) {
        next.watermark_hard = it->get<double>();
    }
    if (const auto it = in.find("persona_pin"); it != in.end() && it->is_boolean()) {
        next.persona_pin = it->get<bool>();
    }
    if (const auto it = in.find("hot_agents"); it != in.end() && it->is_array()) {
        std::vector<std::string> agents;
        for (const auto& item : *it) {
            if (item.is_string() && !item.get<std::string>().empty()) {
                agents.push_back(item.get<std::string>());
            }
        }
        next.hot_agents = std::move(agents);
    }
    if (next.block_mib <= 0) next.block_mib = 4;
    if (next.watermark_high <= 0.0 || next.watermark_high >= 1.0) next.watermark_high = 0.80;
    if (next.watermark_hard <= next.watermark_high || next.watermark_hard > 1.0) {
        next.watermark_hard = 0.95;
    }
    *out = std::move(next);
    return true;
}

Policy current_policy() {
    std::lock_guard<std::mutex> lock(g_policy_mu);
    return g_policy;
}

void set_policy(Policy policy) {
    std::lock_guard<std::mutex> lock(g_policy_mu);
    g_policy = std::move(policy);
}

std::string policy_json() {
    std::lock_guard<std::mutex> lock(g_policy_mu);
    nlohmann::json out;
    out["ram_mib"] = g_policy.ram_mib;
    out["vram_mib"] = g_policy.vram_mib;
    out["ssd_mib"] = g_policy.ssd_mib;
    out["ssd_dir"] = g_policy.ssd_dir;
    out["block_mib"] = g_policy.block_mib;
    out["min_capture_tokens"] = g_policy.min_capture_tokens;
    out["hit_decay_seconds"] = g_policy.hit_decay_seconds;
    out["watermark_high"] = g_policy.watermark_high;
    out["watermark_hard"] = g_policy.watermark_hard;
    out["persona_pin"] = g_policy.persona_pin;
    out["hot_agents"] = g_policy.hot_agents;
    out["ttl_priority2_s"] = g_policy.ttl_priority2_s;
    out["ttl_priority1_s"] = g_policy.ttl_priority1_s;
    out["ttl_priority0_s"] = g_policy.ttl_priority0_s;
    return out.dump();
}

} // namespace selenode::kvstore
