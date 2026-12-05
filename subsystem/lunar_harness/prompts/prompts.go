// Package prompts 收纳月华（Lunar）与内部智能体的全部提示词，统一在此维护。
//
// 使用方包括：
//   - Go 原生月华人格层（lunar 包，经 prompts.Read 读取）；
//   - Go 侧内置智能体（agents/Vision 视觉理解、agents/DocumentReader 文献解析、
//     executors/ArchiveReader 归档解析、agents/SearchPlanner 搜索者-规划、
//     agents/SearchSummarizer 搜索者-摘要、agents/viewer 哔哩观影、agents/desktop 桌面操纵、
//     agents/DialogueBridging 通讯桥接、agents/MutualForum 互助论坛、
//     agents/file/ManipulateFiles 文件操纵、agents/file/ManipulateArchive 归档操纵、
//     agents/file/CodeExecution 代码执行、agents/file/ContentRollback 内容回滚、
//     agents/file/FileOperations 文件操作）。
//
// 提示词是数据而不是代码，集中到独立的 prompts/；运行期间提示词经 prompts.Read
// 以 "prompts/xxx.md" 的虚拟路径读取，调用方无需感知真实文件布局。
package prompts

import (
	"embed"
	"fmt"
	"strings"
	"time"

	"LunarSubsystem/LunarHarness/engine/netsource"
)

// files 内嵌的全部提示词（角色提示词、任务模板、外观提示词）。
//
//go:embed *.md
var files embed.FS

const (
	// BasePersonaPlaceholder 各链提示词引用基础人设的占位符。
	BasePersonaPlaceholder = "{base-persona}"
	// SharedResourcesPlaceholder 各处提示词引用共享资源句柄说明的占位符。
	SharedResourcesPlaceholder = "{shared-resources}"
	// PersonaSharedPlaceholder 两份人格提示词引用共享人格段落的占位符。
	PersonaSharedPlaceholder = "{persona-shared}"
)

// Read 读取内嵌提示词。
//
// name 为 prompts/ 下的文件名（如 "lunarRole.md"），也接受带 "prompts/"
// 前缀的写法——TypeScript 侧的调用形态正是 `fileView('prompts/lunarRole.md')`。
//
// 含 {base-persona} 时自动注入 lunarRole.md 的基础人设段落，
// 让生活 / 创作 / 演绎等链共用同一份人格描述，避免出现第二套人设；
// 含 {persona-shared} 时注入两个人格共用的行为约定。
func Read(name string) ([]byte, error) {
	if name == "" {
		return nil, fmt.Errorf("提示词名称为空")
	}
	base := strings.TrimPrefix(name, "prompts/")
	data, err := readEmbedded(base)
	if err != nil {
		return nil, err
	}
	if strings.Contains(string(data), BasePersonaPlaceholder) {
		data = []byte(strings.ReplaceAll(string(data), BasePersonaPlaceholder, BasePersona()))
	}
	if strings.Contains(string(data), SharedResourcesPlaceholder) {
		data = []byte(strings.ReplaceAll(string(data), SharedResourcesPlaceholder, SharedResources()))
	}
	if strings.Contains(string(data), PersonaSharedPlaceholder) {
		data = []byte(strings.ReplaceAll(string(data), PersonaSharedPlaceholder, PersonaShared()))
	}
	return data, nil
}

// PersonaShared 返回月华与琉璃共用的人格段落（被怎样对待、身份底线、工具通则、回复风格、输出前自检）。
func PersonaShared() string {
	data, err := readEmbedded("personaShared.md")
	if err != nil {
		return ""
	}
	return string(data)
}

// SharedResources 返回资源句柄体系与 fetch_resources 用法的共享说明。
func SharedResources() string {
	data, err := readEmbedded("sharedResources.md")
	if err != nil {
		return ""
	}
	return string(data)
}

// RuntimeStatus 渲染一轮运行时消息的状态行（时间与所在地）。
//
// 运行时信息按轮在代码里拼接，不写进共享提示词文件；双人格共用这一份文案。
func RuntimeStatus() string {
	return "## 当前状态\n- 现在的时间: " + time.Now().Format("2006-01-02 15:04:05") +
		"\n- 当前位置: " + strings.Join(netsource.ResolveAddress(), " ")
}

// ReadOr 读取提示词；读取失败时返回 fallback，供智能体在缺文件时保持可用。
func ReadOr(name, fallback string) string {
	data, err := Read(name)
	if err != nil {
		return fallback
	}
	return string(data)
}

// BasePersona 返回人格对话提示词中的基础人设（「我是谁」段落）。
//
// 只提取跨场景通用的名字、性格、家人与厌恶，供生活 / 创作 / 演绎提示词
// 通过 {base-persona} 引用；资源句柄说明由 sharedResources.md 单独提供。
func BasePersona() string {
	data, err := readEmbedded("lunarRole.md")
	if err != nil {
		return ""
	}
	lines := make([]string, 0)
	inSection := false
	for line := range strings.SplitSeq(string(data), "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "## ") {
			if inSection {
				break
			}
			inSection = trimmed == "## 我是谁"
			continue
		}
		if !inSection {
			continue
		}
		lines = append(lines, line)
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

// readEmbedded 读取内嵌提示词原文，不做占位符替换。
func readEmbedded(base string) ([]byte, error) {
	data, err := files.ReadFile(base)
	if err != nil {
		return nil, fmt.Errorf("读取内嵌提示词 %s 失败: %w", base, err)
	}
	if len(data) == 0 {
		return nil, fmt.Errorf("内嵌提示词 %s 为空", base)
	}
	return data, nil
}
