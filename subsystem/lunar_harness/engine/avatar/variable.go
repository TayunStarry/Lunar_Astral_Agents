package avatar

// variable.go 头像映射的常量与进程级状态。

import "sync"

const (
	// FileName 用户名到头像地址的映射文件名（位于 local_data/config）。
	FileName = "user_avatars.yaml"
	// BookVersion 映射文件当前版本。
	BookVersion = 1
	// NameMaxRunes 用户名长度上限（字符数）。
	NameMaxRunes = 64
	// URLMaxRunes 头像地址长度上限（字符数）。
	URLMaxRunes = 2048
	// configDirName 配置目录名（与 general.yaml / painter.yaml 同级）。
	configDirName = "config"
	// imageDirName 头像图片专用目录名（位于 LocalDir 根，不属于内容仓库任何存储根）。
	imageDirName = "avatars"
	// ImagePrefix 头像图片相对 LocalDir 的路径前缀；前端上传头像时使用。
	ImagePrefix = imageDirName + "/"
	// fileReadPrefix 本地文件读取路由前缀（映射里保存的就是这种地址）。
	fileReadPrefix = "/file/read/"
	// imageHashLen 头像图片文件名保留的内容哈希位数（与内容仓库 sha16 命名一致）。
	imageHashLen = 16
	// imageMaxBytes 可迁入专用目录的单张头像体积上限。
	imageMaxBytes = 8 << 20
	// corruptMarker 损坏文件的备份后缀前缀。
	corruptMarker = ".corrupt-"
)

// imageExts 允许迁入头像专用目录的图片扩展名。
var imageExts = map[string]bool{
	".jpg": true, ".jpeg": true, ".png": true, ".webp": true, ".gif": true,
	".bmp": true, ".avif": true, ".ico": true,
}

var (
	// mu 串行化「读取 → 修改 → 写盘」，保证并发写入不丢条目、不写坏文件。
	mu sync.Mutex
	// dirOverride 测试用：覆盖配置目录。
	dirOverride string
)
