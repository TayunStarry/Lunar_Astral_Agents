// 媒体层唯一的 stb 实现单元。
//
// 解码与编码共用这里的实现，避免在多个 translation unit 里重复定义
// STB_IMAGE_IMPLEMENTATION 造成链接冲突。
#define STB_IMAGE_IMPLEMENTATION
#include "stb/stb_image.h"

#define STB_IMAGE_WRITE_IMPLEMENTATION
#include "stb_image_write.h"

#define STB_IMAGE_RESIZE_IMPLEMENTATION
#include "stb_image_resize.h"
