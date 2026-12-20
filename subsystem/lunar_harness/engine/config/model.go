package config

var (
	// AgentEmbeddingModel 核心智能体文本/视觉嵌入能力统一使用的先验路由工具角色
	AgentEmbeddingModel = "priori_routing"
	// AgentMultimodalModel 核心智能体多模态模型名称（本地部署固定值，不开放配置）
	AgentMultimodalModel = "primary_reasoning"
	// AgentMultimodalURL 测试或外部模型服务端点的可选注入位；进程内推理为默认后端。
	AgentMultimodalURL = ""
	// AgentAlignerModel 歌词强制对齐模型名称（cpu_align 槽）
	AgentAlignerModel = "lyrics_aligner"
)
