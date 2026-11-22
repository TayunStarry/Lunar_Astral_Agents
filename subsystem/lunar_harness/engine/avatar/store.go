package avatar

// store.go 用户名到头像地址映射的读写。
//
// 映射与用户信息、悬浮窗参数统一保存在 local_data/config/user.yaml 的 avatars 段，
// 文件读写与并发互斥由 engine/userconfig 统一持有；这里只负责头像特有的输入校验
// 与本地图片迁入专用目录。

import (
	"fmt"
	"strings"

	"LunarSubsystem/LunarHarness/engine/userconfig"
)

// EnsureReady 创建配置目录。
func EnsureReady() error {
	return userconfig.EnsureReady()
}

// List 返回全部「用户名 → 头像地址」映射（副本）。
func List() (map[string]string, error) {
	return userconfig.Avatars()
}

// Set 写入或覆盖单个用户名的头像地址；地址为空等价于删除该定义。
func Set(name, url string) error {
	name = strings.TrimSpace(name)
	url = strings.TrimSpace(url)
	if name == "" {
		return fmt.Errorf("用户名不能为空")
	}
	if len([]rune(name)) > NameMaxRunes {
		return fmt.Errorf("用户名过长（最多 %d 个字符）", NameMaxRunes)
	}
	if url == "" {
		return Remove(name)
	}
	// 本地图片一律先归入专用目录：前端上传与「让月华绘制」都只负责给出地址，
	// 是否落在可回收的内容仓库由这里纠正，避免头像被当成无引用媒体清理。
	if localized, moved := localizeImageURL(url); moved {
		url = localized
	}
	if len([]rune(url)) > URLMaxRunes {
		return fmt.Errorf("头像地址过长（最多 %d 个字符）", URLMaxRunes)
	}
	return userconfig.SetAvatar(name, url)
}

// Remove 删除单个用户名的头像定义；本就不存在时视为成功。
func Remove(name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return fmt.Errorf("用户名不能为空")
	}
	return userconfig.RemoveAvatar(name)
}
