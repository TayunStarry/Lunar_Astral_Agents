// 文本通道工厂：按 GGUF 架构选择实现，供 ABI 层使用。
#pragma once

#include "selenode/channel/text_channel.h"

#include <memory>
#include <string>

namespace selenode::model {

// 读取 model_path 的 general.architecture 并创建对应通道；失败返回 nullptr。
std::unique_ptr<channel::TextChannel> create_text_channel(const std::string& model_path,
                                                          std::string* error);

} // namespace selenode::model
