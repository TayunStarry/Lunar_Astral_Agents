package imagefmt

// variable.go 图片探测的常量与魔数签名。

// pngSignature PNG 文件头魔数
var pngSignature = []byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A}

const (
	// maxProbeChunks chunk 扫描上限，避免损坏数据把扫描拖成死循环
	maxProbeChunks = 100
	// maxAnimatedBytes 动态图字节判定上限（超限按「非动图」处理，避免整读超大文件）
	maxAnimatedBytes = 50 * 1024 * 1024
	// defaultMIME 无法识别格式时 data URI 回退使用的 MIME
	defaultMIME = "image/png"
)
