package Crystal

// variable.go 琉璃智能体的常量与工具名（业务逻辑不得写在本文件）。

import (
	"time"

	"LunarSubsystem/LunarHarness/protocol/agentinfo"
)

const (
	// AgentID 智能体稳定标识（与推理实况、数据导出一致）
	AgentID = "crystal"
	// Role 推理实况、工具目录与数据导出共用的显示名
	Role = agentinfo.NameCrystal
	// SpeakerName 琉璃发言使用的用户名（前缀与前端 Sender 都用它，区别于实况显示名 Role）
	SpeakerName = agentinfo.SpeakerCrystal
	// Module 日志模块名
	Module = agentinfo.NameCrystal
	// maxRounds 单条指令的工具循环上限
	maxRounds = 10
	// maxToolResultRunes 单条工具结果回填上限
	maxToolResultRunes = 6000
	// modelTimeout 单次模型调用超时
	modelTimeout = 3 * time.Minute
	// promptFile 琉璃的系统提示词文件名
	promptFile = "crystalRole.md"
	// programCallTimeout 扩展应用单次调用的整体超时
	programCallTimeout = 30 * time.Minute
)

// 工具名
const (
	// ToolConfigManage 配置调控工具
	ToolConfigManage = "config_manage"
	// ToolUseTheProgram 扩展应用聚合工具
	ToolUseTheProgram = "use_the_program"
	// ToolFetchResources 资源句柄查询工具（与月华共用实现）
	ToolFetchResources = "fetch_resources"
)

// 配置调控动作
const (
	// configActionList 列出可调控的配置文件
	configActionList = "list"
	// configActionRead 读取单个配置文件
	configActionRead = "read"
	// configActionUpdate 按路径更新单个配置文件
	configActionUpdate = "update"
)

// 配置文件目录约定
const (
	// configDirName 配置文件目录（相对 LocalDir）
	configDirName = "config"
	// configBackupDir 写回前副本目录（相对配置目录）
	configBackupDir = "backup"
	// configVersionFile 版本信标（只读）
	configVersionFile = "version.json"
	// configBackupSuffix 可回退副本后缀
	configBackupSuffix = ".bak"
)

// sensitiveConfigKeys 读取时脱敏的字段名（小写比较）；更新时仍可显式写入新值。
var sensitiveConfigKeys = map[string]bool{
	"token":          true,
	"bridging_token": true,
	"api_key":        true,
	"access_token":   true,
	"refresh_token":  true,
	"cookie":         true,
	"password":       true,
	"secret":         true,
}
