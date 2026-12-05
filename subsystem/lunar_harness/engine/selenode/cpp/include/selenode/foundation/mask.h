// MaskHost：注意力掩码的主机侧构造（F16，0 表示可见，-inf 表示屏蔽）。
#pragma once

#include <selenode_kernel.h>

#include <cstddef>
#include <limits>
#include <vector>

namespace selenode {

class MaskHost {
public:
    // 因果掩码：rows × cols，行 r 只看 kv <= p0 + r。
    static std::vector<sn_fp16_t> causal(int rows, int cols, int p0) {
        return build(rows, cols, [p0](int r, int kv) { return kv <= p0 + r; });
    }

    // 逐元素由 visible(row, col) 决定是否可见。
    template <typename Visible>
    static std::vector<sn_fp16_t> build(int rows, int cols, Visible&& visible) {
        const sn_fp16_t on = sn_fp32_to_fp16(0.0f);
        const sn_fp16_t off =
            sn_fp32_to_fp16(-std::numeric_limits<float>::infinity());
        std::vector<sn_fp16_t> out(static_cast<size_t>(rows) * static_cast<size_t>(cols));
        for (int r = 0; r < rows; ++r) {
            for (int c = 0; c < cols; ++c) {
                out[static_cast<size_t>(r) * static_cast<size_t>(cols) + static_cast<size_t>(c)] =
                    visible(r, c) ? on : off;
            }
        }
        return out;
    }
};

} // namespace selenode
