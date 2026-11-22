package assets

// ==== 内嵌图标名（相对 embed 文件系统的 icons 目录） ====
const (
	// IconDefault 月华头像：服务端 exe / 安卓 APK 的应用图标，同时用于所有 Web 应用窗口
	IconDefault = "icon.ico"
	// IconCrystal 琉璃头像：琉璃桌面窗口与桌面应用图标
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
