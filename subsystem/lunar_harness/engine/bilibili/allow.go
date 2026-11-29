package bilibili

// allow.go 发布权限开关：config/bilibili.yaml 的 allow_publish，默认关闭。
//
// 关闭时 B 站只允许观看：不发评论、不回评论、不发动态。
// 开关只作用于对外发布出口，看片、读视频与评论区的读取行为不受影响。

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"LunarSubsystem/LunarHarness/engine/config"
)

// ErrPublishDisabled 发布开关关闭时，所有对外发布接口返回的错误。
var ErrPublishDisabled = errors.New("B 站发布功能已关闭（config/bilibili.yaml 的 allow_publish=false），当前只允许观看")

// publishConfig config/bilibili.yaml 里与发布相关的字段。
type publishConfig struct {
	AllowPublish bool `json:"allow_publish"`
}

// AllowPublish 是否允许向 B 站发布内容（评论 / 回复 / 动态）。
//
// 默认 false；配置文件缺失、解析失败或字段缺省同样按关闭处理。
// 每次调用重新读盘，改配置不需要重启。
func AllowPublish() bool {
	raw, err := os.ReadFile(filepath.Join(config.ConfigDir(), "bilibili.yaml"))
	if err != nil {
		return false
	}
	doc, err := config.YAMLToJSON(raw)
	if err != nil {
		return false
	}
	var settings publishConfig
	if err := json.Unmarshal(doc, &settings); err != nil {
		return false
	}
	return settings.AllowPublish
}
