package config

var (
	// AgentEmbeddingModel 核心智能体文本/视觉嵌入能力统一使用的先验路由工具角色
	AgentEmbeddingModel = "priori_routing"
	// AgentMultimodalModel 核心智能体多模态模型名称（本地部署固定值，不开放配置）
	AgentMultimodalModel = "primary_reasoning"
	// AgentMultimodalURL 旧 HTTP 模型服务端点；进程内推理为唯一后端，保留空值供测试注入。
	AgentMultimodalURL = ""
	// AgentASRModel 核心智能体语音转写能力统一使用的先验路由工具角色
	AgentASRModel = "priori_routing"
	// AgentAlignerModel 歌词强制对齐模型名称（cpu_align 槽）
	AgentAlignerModel = "lyrics_aligner"
	// AgentSeparatorModel 人声分离与嵌入/转写共用先验路由工具角色
	AgentSeparatorModel = "priori_routing"
)
