package imagefmt

// type.go 图片字节探测的公共类型。

// Info 一张图片的探测结果。
//
// Ext / MIME 由字节魔数决定（只有字节可信，扩展名与声明都不可信）；
// Format 为与扩展名无关的短名（jpeg / png / gif / webp / bmp / tiff），无法识别时为空。
type Info struct {
	Ext      string // 规范扩展名（含点，如 .png / .apng / .jpg）
	MIME     string // 规范 MIME（如 image/png / image/apng）
	Format   string // 格式短名（jpeg / png / gif / webp / bmp / tiff）
	Width    int    // 画幅宽（仅 ProbeFile 填充）
	Height   int    // 画幅高（仅 ProbeFile 填充）
	Animated bool   // 是否为多帧图（仅 IsAnimated / ProbeFile 填充）
}
