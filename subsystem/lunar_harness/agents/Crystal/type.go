package Crystal

// type.go 琉璃智能体的内部结构。

// configFileSpec 单个可调控配置文件的声明。
type configFileSpec struct {
	// Name 文件名（相对配置目录）
	Name string
	// Description 用途说明（进入提示词与 list 结果）
	Description string
	// Validate 结构校验；nil 表示只校验 JSON 合法性
	Validate func([]byte) error
}

// configChange 一次按路径的配置更新。
type configChange struct {
	// Path 点分路径（如 system.developer），只允许在对象内定位
	Path string
	// Value 新值（JSON 可表达的类型）
	Value any
}
