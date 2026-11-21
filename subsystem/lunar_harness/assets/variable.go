package assets

// ==== 内嵌图标名（相对 embed 文件系统的 icons 目录） ====
const (
	// IconDefault 通用窗口图标
	IconDefault = "icon.ico"
	// IconLunar 月华（前端群聊）窗口图标
	IconLunar = "icon_lunar.ico"
	// IconCrystal 琉璃桌面窗口图标
	IconCrystal = "icon_crystal.ico"
)

const (
	// iconsDir 内嵌图标在 embed 文件系统中的目录
	iconsDir = "icons/"
	// iconCacheDir 解出图标在用户缓存目录下的子目录名
	iconCacheDir = "LunarHarness-icons"
)

// iconCache 已解出图标的路径缓存
var iconCache = iconCacheState{paths: map[string]string{}}
