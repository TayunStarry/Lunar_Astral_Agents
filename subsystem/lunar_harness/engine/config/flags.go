package config

import "flag"

// RegisterFlags 注册全部命令行参数。
//
// 配置值统一以普通变量保存：flag 仅负责把命令行覆盖写回变量，
// 运行期读取不再需要解引用指针。必须在 flag.Parse 之前调用。
func RegisterFlags() {
	// ==== 运行开关 ====
	flag.BoolVar(&AllowBrowser, "allow-browser", AllowBrowser, "是否允许使用浏览器, 默认允许")

	// ==== 客户端显示 ====
	flag.StringVar(&CharacterRenderer, "client-character-renderer", CharacterRenderer, "客户端角色渲染器（atlas/bedrock/live2d/gif）")
	flag.StringVar(&Live2DModel, "client-live2d-model", Live2DModel, "Live2D 模型基址（空则用引擎层默认）")

	// ==== 引擎路径 ====
	flag.StringVar(&HolisticModelsPath, "holistic-models", HolisticModelsPath, "统一推理引擎模型清单路径")
	flag.StringVar(&HolisticEngineDir, "holistic-engine-dir", HolisticEngineDir, "统一推理引擎 DLL 目录")

	// ==== 目录与数据库 ====
	flag.StringVar(&LocalDir, "local-dir", LocalDir, "本地目录路径，用于存储资源文件")
	flag.StringVar(&CertFile, "cert-file", CertFile, "证书文件路径, 用于HTTPS加密通信")
	flag.StringVar(&KeyFile, "key-file", KeyFile, "私钥文件路径, 用于HTTPS加密通信")
	flag.StringVar(&KnowledgeDBPath, "knowledge-db", KnowledgeDBPath, "知识库文件路径")
	flag.StringVar(&ArchiveDBPath, "archive-db", ArchiveDBPath, "统一资源目录数据库路径")
	flag.StringVar(&TextDBPath, "text-db", TextDBPath, "文本内容索引数据库路径")
	flag.StringVar(&CharacterDBPath, "character-db", CharacterDBPath, "自定义角色库数据库路径")
	flag.IntVar(&ArchiveQuotaMB, "archive-quota-mb", ArchiveQuotaMB, "统一资源内容仓库容量上限(MB)")
	flag.IntVar(&ArchiveMaxBlobMB, "archive-max-blob-mb", ArchiveMaxBlobMB, "单个资源入仓体积上限(MB)")
	flag.IntVar(&ArchiveGCIntervalMin, "archive-gc-interval-min", ArchiveGCIntervalMin, "资源仓库回收周期(分钟)")
	flag.StringVar(&MemoryDBDir, "memory-db", MemoryDBDir, "记忆库文件夹路径")

	// ==== 端口 ====
	flag.IntVar(&BasicPort, "basic-port", BasicPort, "系统Web服务的监听端口, 用户可通过此端口访问客户端界面")
	flag.IntVar(&ProxyPort, "proxy-port", ProxyPort, "系统Web服务的代理监听口, 界定了系统Web服务的端口范围")

	// ==== 系统运行 ====
	flag.BoolVar(&Developer, "developer", Developer, "启用调试模式, 显示详细日志")
	flag.IntVar(&SyncFetchTimeout, "sync-fetch-timeout", SyncFetchTimeout, "内部模型请求超时时间(秒)")
	flag.BoolVar(&AllowLAN, "allow-lan", AllowLAN, "允许局域网访问引擎服务（默认仅本机回环可访问）")
	flag.BoolVar(&InsecureTLS, "insecure-tls", InsecureTLS, "插件网络请求跳过 TLS 证书校验（不推荐）")

	// ==== 图像与视觉 ====
	flag.IntVar(&MaxWidth, "max-width", MaxWidth, "最大宽度")
	flag.IntVar(&MaxHeight, "max-height", MaxHeight, "最大高度")
	flag.IntVar(&JPEGQuality, "jpeg-quality", JPEGQuality, "JPEG 压缩质量 (1-100)")
	flag.StringVar(&Format, "format", Format, "图片格式 (png, jpg, jpeg)")
	flag.StringVar(&FfmpegPath, "ffmpeg-path", FfmpegPath, "ffmpeg 可执行文件路径，若为空则使用系统 PATH 中的 ffmpeg")
	flag.StringVar(&ImageInputMode, "image-input", ImageInputMode, "静态图思维链形态: url/file-read 端点 / base64")
	flag.IntVar(&VisionMaxSide, "vision-max-side", VisionMaxSide, "视觉读取副本最大边长(像素)")
	flag.IntVar(&VisionCacheCapMB, "vision-cache-cap-mb", VisionCacheCapMB, "视觉副本缓存池容量上限(MB), 0=不限制")

	// ==== TTS ====
	flag.StringVar(&TTSRefText, "tts-ref-text", TTSRefText, "TTS 参考音频转写文本（OmniVoice）")
	flag.StringVar(&TTSLang, "tts-lang", TTSLang, "TTS 语言提示")
	flag.StringVar(&TTSInstruct, "tts-instruct", TTSInstruct, "TTS 音色属性关键词（OmniVoice）")
	flag.Uint64Var(&TTSSeed, "tts-seed", TTSSeed, "TTS 随机种子（OmniVoice）")
	flag.BoolVar(&TTSDisablePostproc, "tts-disable-postproc", TTSDisablePostproc, "关闭 TTS 输出后处理（OmniVoice）")

	// ==== WebView ====
	flag.StringVar(&WebViewTitle, "webview-title", WebViewTitle, "webview 窗口标题")
	flag.IntVar(&WebViewWidth, "webview-width", WebViewWidth, "webview 窗口宽度")
	flag.IntVar(&WebViewHeight, "webview-height", WebViewHeight, "webview 窗口高度")
	flag.IntVar(&WebViewMinWidth, "webview-min-width", WebViewMinWidth, "webview 窗口最小宽度")
	flag.IntVar(&WebViewMinHeight, "webview-min-height", WebViewMinHeight, "webview 窗口最小高度")
	flag.BoolVar(&WebViewResizable, "webview-resizable", WebViewResizable, "webview 窗口是否可调整大小")
	flag.StringVar(&WebViewIconPath, "webview-icon", WebViewIconPath, "webview 窗口图标 .ico 文件路径（空则使用内嵌默认图标）")
	flag.StringVar(&WebViewCaptionColor, "webview-caption-color", WebViewCaptionColor, "webview 标题栏背景色")
	flag.StringVar(&WebViewBorderColor, "webview-border-color", WebViewBorderColor, "webview 窗口边框色")
	flag.BoolVar(&WebViewDarkTitleBar, "webview-dark-titlebar", WebViewDarkTitleBar, "webview 标题栏使用深色模式")
}
