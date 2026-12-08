// 运行时类型约束：KV 缓存类型与 GGUF 权重类型白名单。
//
// 这里只描述运行时真正能计算的类型，模型实现用它做装载校验，避免 create_raw
// 把任意 sn_type 放进来、到前向阶段才崩。
#pragma once

#include "selenode/channel/text_channel.h"
#include "selenode/foundation/tensor.h"

#include <string>

namespace selenode::model {

// KV 缓存只支持 F16 与 Q8_0；空串按 F16 处理（与模型清单的默认值一致）。
inline channel::Status parse_kv_type(const std::string& text, const char* label, DType* out) {
    if (out == nullptr) {
        return channel::Status::error(channel::StatusCode::InvalidArgument, "KV 类型输出为空");
    }
    if (text.empty() || text == "f16") {
        *out = DType::F16;
        return channel::Status::success();
    }
    if (text == "q8_0") {
        *out = DType::Q8_0;
        return channel::Status::success();
    }
    return channel::Status::error(
        channel::StatusCode::Unsupported,
        std::string(label) + " 不支持的类型: " + text + "（只支持 f16 / q8_0）");
}

// 权重类型白名单：GGUF 里的张量必须能参与 get_rows / mul_mat。
// 结构张量（norm、Hadamard 等）为 F32/F16/BF16，线性权重允许下列量化类型。
inline bool weight_type_allowed(sn_type type) {
    switch (type) {
        case SN_TYPE_F32:
        case SN_TYPE_F16:
        case SN_TYPE_BF16:
        case SN_TYPE_Q4_0:
        case SN_TYPE_Q4_1:
        case SN_TYPE_Q5_0:
        case SN_TYPE_Q5_1:
        case SN_TYPE_Q8_0:
        case SN_TYPE_Q2_K:
        case SN_TYPE_Q3_K:
        case SN_TYPE_Q4_K:
        case SN_TYPE_Q5_K:
        case SN_TYPE_Q6_K:
        case SN_TYPE_Q1_0:
        case SN_TYPE_Q2_0:
        case SN_TYPE_PTQ1_0:
        case SN_TYPE_IQ4_NL:
        case SN_TYPE_IQ4_XS:
        case SN_TYPE_MXFP4:
            return true;
        default:
            return false;
    }
}

} // namespace selenode::model
