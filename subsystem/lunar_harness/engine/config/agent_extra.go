package config

// 月华思维链（Go 原生实现）需要的补充配置。
//
// 这些字段原本由 TypeScript 侧直接读取 config/general.yaml 的原始 JSON；
// 迁移为 Go 原生链后统一在配置层解析并导出，避免运行期再各读一遍配置文件。

var (
	// AgentAppendSettings 追加到「月华 · 对话者」系统提示词末尾的逐行设定
	AgentAppendSettings []string
)
