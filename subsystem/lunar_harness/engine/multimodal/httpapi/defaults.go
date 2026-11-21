package httpapi

// defaults.go 头像绘制的默认提示词端点。
//
// 默认词是数据而不是代码：正文放在 prompts/avatarPortrait.md，
// 前端弹窗按需读取并预填输入框，前后端不再各存一份。

import (
	"encoding/json"
	"net/http"
	"strings"

	"LunarSubsystem/LunarHarness/prompts"
)

const (
	// avatarPromptFile 头像绘制默认词所在提示词文件
	avatarPromptFile = "prompts/avatarPortrait.md"
	// avatarPositiveTitle 正面提示词段落标题
	avatarPositiveTitle = "## 正面提示词"
	// avatarNegativeTitle 负面提示词段落标题
	avatarNegativeTitle = "## 负面提示词"
)

// AvatarDefaultsHandler 输出头像绘制的默认正 / 负面提示词
func AvatarDefaultsHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "头像提示词服务 → 不允许的请求方法", http.StatusMethodNotAllowed)
		return
	}
	data, err := prompts.Read(avatarPromptFile)
	if err != nil {
		http.Error(w, "头像提示词服务 → "+err.Error(), http.StatusInternalServerError)
		return
	}
	positive, negative := splitAvatarPrompts(string(data))
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	json.NewEncoder(w).Encode(AvatarDefaults{Positive: positive, Negative: negative})
}

// splitAvatarPrompts 按二级标题提取正面 / 负面提示词正文
func splitAvatarPrompts(text string) (string, string) {
	var positive, negative []string
	section := 0
	for line := range strings.SplitSeq(text, "\n") {
		trimmed := strings.TrimSpace(line)
		switch trimmed {
		case avatarPositiveTitle:
			section = 1
			continue
		case avatarNegativeTitle:
			section = 2
			continue
		}
		if strings.HasPrefix(trimmed, "## ") {
			section = 0
			continue
		}
		switch section {
		case 1:
			positive = append(positive, line)
		case 2:
			negative = append(negative, line)
		}
	}
	return strings.TrimSpace(strings.Join(positive, "\n")), strings.TrimSpace(strings.Join(negative, "\n"))
}
