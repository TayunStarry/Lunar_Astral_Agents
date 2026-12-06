// 采样：重复惩罚 → top-k → 温度 → top-p → min-p → 随机抽取。
//
// 词表有 25 万级条目，采样必须是顺序内存访问：按 token id 对 logits 做随机访问
// 排序会让每次比较都落在缓存外，decode 时每步要采好几次，代价会直接吃掉吞吐。
#pragma once

#include "selenode/channel/text_channel.h"

#include <cstdint>
#include <random>
#include <vector>

namespace selenode::model {

// 从一段 logits 里采样一个 token id；logits 为空时返回 -1。
// generated 为本次请求已生成的 token（重复惩罚的窗口，最多回看 64 个）。
int32_t sample_logits(const std::vector<float>& logits,
                      const channel::SamplingConfig& sampling,
                      const std::vector<int32_t>& generated, std::mt19937* rng);

} // namespace selenode::model
