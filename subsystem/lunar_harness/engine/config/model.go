package config

var (
	// AgentEmbeddingModel 核心智能体文本/视觉嵌入能力统一使用的先验路由工具角色
	// 及当前嵌入空间指纹：切换工具槽权重（如 EmbeddingGemma 2，768 维）时同步
	// 改变该指纹，记忆库与情绪状态据此识别陈旧向量并全量重建。
	AgentEmbeddingModel = "default_tool:embeddinggemma-2-768"
	// AgentMultimodalModel 核心智能体多模态模型名称（本地部署固定值，不开放配置）
	AgentMultimodalModel = "default_reasoning"
	// AgentMultimodalURL 测试或外部模型服务端点的可选注入位；进程内推理为默认后端。
	AgentMultimodalURL = ""
	// AgentAlignerModel 歌词强制对齐模型名称（cpu_align 槽）
	AgentAlignerModel = "default_aligner"
)
