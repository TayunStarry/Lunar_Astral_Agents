package avatar

// variable.go 头像映射的常量与目录约定。
//
// 映射文件的路径与并发控制归 engine/userconfig 所有；这里只保留头像输入约束
// 与头像图片专用目录的命名。

const (
	// NameMaxRunes 用户名长度上限（字符数）。
	NameMaxRunes = 64
	// URLMaxRunes 头像地址长度上限（字符数）。
	URLMaxRunes = 2048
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
)

// imageExts 允许迁入头像专用目录的图片扩展名。
var imageExts = map[string]bool{
	".jpg": true, ".jpeg": true, ".png": true, ".webp": true, ".gif": true,
	".bmp": true, ".avif": true, ".ico": true,
}
