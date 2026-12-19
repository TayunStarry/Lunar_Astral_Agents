package config

// ==== 文献解析智能体（config/general.yaml 的 document_reader 节） ====
//
// 仅用于「大文件段落号读取策略」：文档字数达到阈值且存在资源句柄段落表时，
// 强制按 §N 段落号逐段读取。

var (
	// DocumentSectionThreshold 启用强制资源句柄段落号读取的字符阈值（低于此值仍按常规方式读取）
	DocumentSectionThreshold = 24000
)