// CPU 推理线程数的统一默认值。
//
// 规则：最大逻辑线程数的一半，同时不超过总线程数减 1，最低 1 核。
// 调用方显式传入正数线程数时以调用方为准。
#pragma once

#include <algorithm>
#include <thread>

namespace selenode {

inline int default_cpu_threads() {
    const int logical = static_cast<int>(std::thread::hardware_concurrency());
    if (logical <= 1) return 1;
    return std::max(1, std::min(logical / 2, logical - 1));
}

}  // namespace selenode