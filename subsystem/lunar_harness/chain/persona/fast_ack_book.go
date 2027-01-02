package persona

// fast_ack_book.go 快速应答词库：从 prompts/fastAck.md 按人格与工具名取词。
//
// 词库是数据：新增人格段落、工具段落或台词都只改这个 md，不需要改 Go 代码。
// 段落格式：`## 人格` → `### 开场 / 收尾` → `- 台词`；任务正文写在 `### 任务` 下的 `#### 工具名`。

import (
	"strings"
	"sync"

	"LunarSubsystem/LunarHarness/engine/logger"
	"LunarSubsystem/LunarHarness/prompts"
)

const (
	// ackBookFile 快速应答词库文件名（相对 prompts 虚拟目录）。
	ackBookFile = "fastAck.md"
	// ackSectionOpenings 开场段落标题。
	ackSectionOpenings = "开场"
	// ackSectionEndings 收尾段落标题。
	ackSectionEndings = "收尾"
	// ackSectionTasks 任务正文段落标题。
	ackSectionTasks = "任务"
)

// ackBook 解析后的快速应答词库。
type ackBook struct {
	// openings 人格 → 开场候选
	openings map[string][]string
	// endings 人格 → 收尾候选
	endings map[string][]string
	// actions 工具名 → 任务正文候选
	actions map[string][]string
	// personaActions 人格 → 工具名 → 任务正文候选；月华与琉璃同名任务各自维护，
	// 某一方没登记该任务时回落到 actions。
	personaActions map[string]map[string][]string
}

var (
	// ackBookOnce 词库只解析一次；提示词内嵌在二进制里，改动随版本生效。
	ackBookOnce sync.Once
	// ackBookData 解析结果；读取失败时为空词库（快速应答静默停用）。
	ackBookData *ackBook
)

// fastAckBook 返回全局词库；首次调用时读取并解析。
func fastAckBook() *ackBook {
	ackBookOnce.Do(func() {
		ackBookData = parseAckBook(readAckBookText())
	})
	if ackBookData == nil {
		return &ackBook{}
	}
	return ackBookData
}

// readAckBookText 读取词库原文；失败只记日志，按空词库继续。
func readAckBookText() string {
	raw, err := prompts.Read(ackBookFile)
	if err != nil {
		logger.Warn(lunarCoreModule, "[快速应答] 读取 %s 失败: %v", ackBookFile, err)
		return ""
	}
	return string(raw)
}

// parseAckBook 按标题层级解析词库；无法识别的段落与台词直接忽略。
func parseAckBook(text string) *ackBook {
	book := &ackBook{
		openings:       make(map[string][]string),
		endings:        make(map[string][]string),
		actions:        make(map[string][]string),
		personaActions: make(map[string]map[string][]string),
	}
	persona, section, tool := "", "", ""
	for _, raw := range strings.Split(text, "\n") {
		line := strings.TrimSpace(raw)
		switch {
		case strings.HasPrefix(line, "#### "):
			tool = strings.TrimSpace(strings.TrimPrefix(line, "#### "))
		case strings.HasPrefix(line, "### "):
			tool = ""
			section = ackSectionKey(strings.TrimSpace(strings.TrimPrefix(line, "### ")))
		case strings.HasPrefix(line, "## "):
			section, tool = "", ""
			persona = ackPersonaKey(strings.TrimSpace(strings.TrimPrefix(line, "## ")))
		case strings.HasPrefix(line, "- "):
			item := strings.TrimSpace(strings.TrimPrefix(line, "- "))
			if item == "" || persona == "" {
				continue
			}
			switch section {
			case ackSectionOpenings:
				book.openings[persona] = append(book.openings[persona], item)
			case ackSectionEndings:
				book.endings[persona] = append(book.endings[persona], item)
			case ackSectionTasks:
				if tool != "" {
					book.actions[tool] = append(book.actions[tool], item)
					if book.personaActions[persona] == nil {
						book.personaActions[persona] = make(map[string][]string)
					}
					book.personaActions[persona][tool] = append(book.personaActions[persona][tool], item)
				}
			}
		}
	}
	return book
}

// ackSectionKey 段落标题 → 内部标识；未登记标题返回空串。
func ackSectionKey(title string) string {
	switch title {
	case ackSectionOpenings:
		return ackSectionOpenings
	case ackSectionEndings:
		return ackSectionEndings
	case ackSectionTasks:
		return ackSectionTasks
	}
	return ""
}

// ackPersonaKey 人格段落标题 → 人格标识；未登记标题返回空串。
func ackPersonaKey(title string) string {
	switch title {
	case personaSpeaker(PersonaLunar):
		return PersonaLunar
	case personaSpeaker(PersonaCrystal):
		return PersonaCrystal
	}
	return ""
}
