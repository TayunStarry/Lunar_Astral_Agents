package assets

import "LunarSubsystem/AssetsEmbed"

// ==== 内嵌图标名（相对 assets_embed 的 icons 域） ====
const (
	// IconDefault 月华头像：服务端 exe / 安卓 APK 的应用图标，同时用于所有 Web 应用窗口
	IconDefault = assets_embed.IconDefault
	// IconCrystal 琉璃头像：琉璃桌面窗口与桌面应用图标
	IconCrystal = assets_embed.IconCrystal
)

const (
	// iconCacheDir 解出图标在用户缓存目录下的子目录名
	iconCacheDir = "LunarHarness-icons"
)

// iconCache 已解出图标的路径缓存
var iconCache = iconCacheState{paths: map[string]string{}}
