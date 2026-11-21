package activity

// title.go 运行时消息的统一标题构造。
//
// 四条业务链（观影 / 创作 / 演绎 / 论坛）的成功文案只有一个格式：
//
//	月华刚刚<动作>《<对象>》的<细节>，不记得了就回忆一下
//
// 详细上下文写在记忆库里，标题只保留对象与动作，便于运行时消息保持简洁。

import (
	"strings"

	"LunarSubsystem/LunarHarness/internal/textutil"
)

const (
	// ActionWatch 观看类动作。
	ActionWatch = "观看了"
	// ActionReply 回复类动作。
	ActionReply = "回复了"
	// ActionCreate 创作类动作。
	ActionCreate = "创作了"
	// ActionPerform 演绎类动作。
	ActionPerform = "演绎了"

	// DetailContent 内容类细节。
	DetailContent = "内容"
	// DetailWrite 编写类细节。
	DetailWrite = "编写"
	// DetailRefine 完善类细节。
	DetailRefine = "完善"
	// DetailUpgrade 升级类细节。
	DetailUpgrade = "升级"
	// DetailFollowUp 追评类细节。
	DetailFollowUp = "追评"

	// titleSuffix 统一提示语：细节在记忆库，需要时再检索。
	titleSuffix = "，不记得了就回忆一下"
	// subjectMaxRunes 标题里对象名的长度上限，避免状态字段被长标题撑满。
	subjectMaxRunes = 40
	// userMaxRunes 标题里用户名的长度上限。
	userMaxRunes = 12
)

// WatchTitle 观看类运行时标题。
func WatchTitle(subject string) string {
	return title(ActionWatch, subject, "这段视频", DetailContent)
}

// ReplyTitle 回复类运行时标题；user 为空时回退为「这位用户」。
func ReplyTitle(subject, user string) string {
	name := strings.TrimSpace(user)
	if name == "" {
		name = "这位用户"
	}
	name = textutil.TruncateRunes(name, userMaxRunes)
	return title(ActionReply, subject, "这段内容", name+"的消息")
}

// CreateTitle 创作类运行时标题。
func CreateTitle(subject, detail string) string {
	return title(ActionCreate, subject, "这次作品", detail)
}

// PerformTitle 演绎类运行时标题。
func PerformTitle(subject, detail string) string {
	return title(ActionPerform, subject, "这段故事", detail)
}

// title 统一拼接；details 为空时按动作给默认细节。
func title(action, subject, fallback, detail string) string {
	subject = strings.TrimSpace(subject)
	if subject == "" {
		subject = fallback
	}
	subject = textutil.TruncateRunes(subject, subjectMaxRunes)
	detail = strings.TrimSpace(detail)
	if detail == "" {
		detail = DetailContent
	}
	return "月华刚刚" + action + "《" + subject + "》的" + detail + titleSuffix
}
