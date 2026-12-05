// 句柄文字叠印（媒体层内部实现）。
#pragma once

#include "selenode/media/media.h"

namespace selenode::media::detail {

// 在 RGB 图上叠印一段文字（右上角，半透明底衬 + 白字）。
Status DrawTag(Image* image, const std::string& tag);

} // namespace selenode::media::detail
