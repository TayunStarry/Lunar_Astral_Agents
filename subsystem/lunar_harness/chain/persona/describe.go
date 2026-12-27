package persona

import (
	"strings"

	"LunarSubsystem/LunarHarness/agents/DocumentReader"
	"LunarSubsystem/LunarHarness/agents/Vision"
	"LunarSubsystem/LunarHarness/engine/agentstatus"
	"LunarSubsystem/LunarHarness/engine/logger"
)

// 资源解读能力实现：engine/resourcehub 不依赖任何 agents 包，
// 视觉 / 文献 / 归档 / 网页的实现由装配层（app）在启动时显式注入，
// 本包不在 init() 里改全局状态。

// ReadPage 指定网页的现场读取。
func ReadPage(rawURL, ask string) (string, string, error) {
	return readPageHook(rawURL, ask)
}

// DescribeMedia 生成影像资源的描述文本（视觉理解智能体的纯生成适配层）
//
// 缓存读取、跨哈希复用与描述写回均由 resourcehub.RenderHandle 统一调度，
// 这里不再维护第二套缓存与失败兜底逻辑。
func DescribeMedia(handle, question string) string {
	parsed := parseHandle(handle)
	if parsed == nil {
		return ""
	}
	if parsed.Kind != "I" && parsed.Kind != "G" {
		return ""
	}
	text, err := Vision.DescribeMedia(formatHandle(*parsed), question)
	if err != nil {
		logger.Warn(lunarCoreModule, "[视觉理解] 影像描述失败: %v", err)
		return ""
	}
	return strings.TrimSpace(text)
}

// DescribeVideoURL 本机视频地址（@U 背后的 /file/read/）→ 观看管线
func DescribeVideoURL(rawURL, question string) (string, error) {
	text, err := Vision.DescribeVideoURL(rawURL, question)
	if err != nil {
		logger.Warn(lunarCoreModule, "[视觉理解] 视频解读失败: %v", err)
		return "", err
	}
	return strings.TrimSpace(text), nil
}

// InspectTextResource 文本句柄探查（文献解析智能体）
func InspectTextResource(handle, request string) string {
	text, err := DocumentReader.InspectText(handle, request)
	// 文献解析结束，人格回到推理。
	agentstatus.Push(agentstatus.Thinking)
	if err != nil {
		logger.Warn(lunarCoreModule, "[文献解析] 文件探查失败: %v", err)
		return ""
	}
	return strings.TrimSpace(text)
}
