package asciipath

// variable.go 外部程序 ASCII 路径的常量。
//
// 这里不做任何翻译：外部程序（sd-cli、ffmpeg、fluidsynth）在 Windows 上按
// ANSI 代码页解释路径，含中文的参数会读不到文件或把目录写坏。含中文的路径统一
// 换成由路径本身 crc32 派生的稳定 ASCII 名字，同一路径每次得到同一个别名。

const (
	// AliasDir 输入别名的落点（相对 LocalDir）：外部程序读这里
	AliasDir = "cache/ascii-alias"
	// OutputDir 输出暂存的落点（相对 LocalDir）：外部程序写这里，完成后搬回最终路径
	OutputDir = "cache/ascii-out"
)
